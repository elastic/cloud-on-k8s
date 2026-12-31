// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/template"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/elastic/cloud-on-k8s/v3/hack/deployer/exec"
	"github.com/elastic/cloud-on-k8s/v3/hack/deployer/runner/bucket"
	"github.com/elastic/cloud-on-k8s/v3/hack/deployer/runner/env"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/set"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/vault"
)

const (
	OCPDriverID                   = "ocp"
	OCPVaultPath                  = "ci-ocp-k8s-operator"
	OCPPullSecretFieldName        = "pull-secret"
	OCPStateBucket                = "eck-deployer-ocp-clusters-state"
	gcloudADCSubPath              = ".config/gcloud/application_default_credentials.json"
	ocpCCOCTLNameFilename         = "ccoctl-name"
	ocpCredReqsDirName            = "credreqs"
	ocpTerraformPlatformVarsFile  = "terraform.platform.auto.tfvars.json"
	ocpInstallStateFile           = ".openshift_install_state.json"
	ocpInstallLogFile             = ".openshift_install.log"
	ocpLogBundlePattern           = "log-bundle-*.tar.gz" // log bundles the installer gathers when the bootstrap or control plane creation fails
	ocpTerraformVariablesStateKey = "*tfvars.TerraformVariables"
	DefaultOCPRunConfigTemplate   = `id: ocp-dev
overrides:
  clusterName: %s-dev-cluster
  ocp:
    gCloudProject: %s
`

	OcpInstallerConfigTemplate = `apiVersion: v1
baseDomain: {{.BaseDomain}}
credentialsMode: Manual
compute:
- hyperthreading: Enabled
  name: worker
  platform:
    gcp:
      type: {{.MachineType}}
  replicas: {{.NodeCount}}
controlPlane:
  hyperthreading: Enabled
  name: master
  platform:
    gcp:
      type: {{.MachineType}}
  replicas: {{.NodeCount}}
metadata:
  creationTimestamp: null
  name: {{.ClusterName}}
networking:
  clusterNetwork:
  - cidr: 10.128.0.0/14
    hostPrefix: 23
  machineCIDR: 10.0.0.0/16
  networkType: OVNKubernetes
  serviceNetwork:
  - 172.30.0.0/16
platform:
  gcp:
    projectID: {{.GCloudProject}}
    region: {{.Region}}
    userLabels:{{range $key, $value := .UserLabels}}
    - key: {{$key}}
      value: {{$value}}{{end}}
pullSecret: '{{.PullSecret}}'`
)

// ocpServiceAccountRE extracts the infra ID from an OCP service account email.
// OCP creates service accounts per cluster with a single-char role suffix:
//
//	{infraID}-m@{project}.iam.gserviceaccount.com  (master)
//	{infraID}-w@{project}.iam.gserviceaccount.com  (worker)
//	{infraID}-b@{project}.iam.gserviceaccount.com  (bootstrap)
//
// When the infra ID is too long (GCP enforces a 30-char limit on SA IDs),
// the role suffix is omitted and the SA name is the infra ID itself:
//
//	{infraID}@{project}.iam.gserviceaccount.com
var ocpServiceAccountRE = regexp.MustCompile(`^(.+?)(?:-[bmw])?@`)

// ocpInfraIDRE restricts infra IDs (also read back from the shared GCS state bucket) to characters
// that are safe to interpolate into shell commands.
var ocpInfraIDRE = regexp.MustCompile(`^[a-z0-9-]+$`)

// ocpReleaseImageRE restricts release image references (e.g. quay.io/org/repo@sha256:...) to characters
// that are safe to interpolate into shell commands.
var ocpReleaseImageRE = regexp.MustCompile(`^[a-zA-Z0-9_.:/@-]+$`)

func init() {
	drivers[OCPDriverID] = &OCPDriverFactory{}
}

type OCPDriverFactory struct{}

type runtimeState struct {
	// Authenticated tracks authentication against the GCloud API to avoid double authentication.
	Authenticated bool
	// SafeToDeleteWorkdir indicates that the installer state has been uploaded successfully to the storage bucket or is
	// otherwise not needed anymore.
	SafeToDeleteWorkdir bool
	// ClusterStateDir is the effective work dir containing the OCP installer state. Derived from plan.OCP.Workdir.
	ClusterStateDir string
	// ClientImage is the name of the installer client image.
	ClientImage string
	// CleanupOrphanedCCOCTL is set during Cleanup when an orphaned cluster was discovered via
	// its ccoctl OIDC bucket so delete() still runs ccoctl gcp delete even if GCS state is missing.
	CleanupOrphanedCCOCTL bool
}

type OCPDriver struct {
	plan               Plan
	runtimeState       runtimeState
	vaultClient        vault.Client
	vaultBucketManager *bucket.VaultManager
}

func (*OCPDriverFactory) Create(plan Plan) (Driver, error) {
	c, err := vault.NewClient()
	if err != nil {
		return nil, err
	}
	return &OCPDriver{
		plan:        plan,
		vaultClient: c,
	}, nil
}

func (d *OCPDriver) setup() []func() error {
	return []func() error{
		d.ensureWorkDir,
		d.authToGCP,
		d.ensurePullSecret,
		d.readBucketCredentials,
		d.downloadClusterState,
	}
}

// readBucketCredentials reads Vault bucket credentials early, before cluster creation,
// to avoid Vault token expiry during long-running OCP cluster provisioning.
// The VaultManager reads credentials eagerly at construction time.
func (d *OCPDriver) readBucketCredentials() error {
	if d.plan.Bucket == nil || !d.plan.Bucket.FromVault {
		return nil
	}
	mgr, err := newVaultBucketManager(OCPDriverID, d.vaultClient)
	if err != nil {
		return err
	}
	d.vaultBucketManager = mgr
	return nil
}

func (d *OCPDriver) Execute() error {
	// client image requires a plan which we don't have in GetCredentials
	setup := append(d.setup(), d.ensureClientImage)

	if err := run(setup); err != nil {
		return err
	}

	defer func() {
		_ = d.removeWorkDir()
	}()

	clusterStatus := d.currentStatus()

	switch d.plan.Operation {
	case DeleteAction:
		// Track bucket deletion errors separately: cluster deletion should proceed even if bucket
		// deletion fails, but the error must still be returned so the exit code is non-zero.
		bucketErr := deleteBucketIfConfigured(d.plan, d.newBucketManager)
		if bucketErr != nil {
			log.Printf("warning: bucket deletion failed, will continue with cluster deletion: %v", bucketErr)
		}
		if clusterStatus != NotFound {
			// always attempt a deletion
			if err := d.delete(); err != nil {
				return errors.Join(err, bucketErr)
			}
		} else {
			log.Printf("Not deleting as cluster doesn't exist")
		}
		if bucketErr != nil {
			return bucketErr
		}
	case CreateAction:
		if clusterStatus == Running {
			log.Printf("Not creating as cluster exists")
			// rsync sometimes get stuck this makes sure we retry upload on repeated create invocations
			if err := d.uploadClusterState(); err != nil {
				return err
			}
		} else if err := d.create(); err != nil {
			return err
		}

		if err := run([]func() error{
			d.copyKubeconfig,
			d.setupDisks,
			createStorageClass,
		}); err != nil {
			return err
		}
		if err := createBucketIfConfigured(d.plan, d.newBucketManager); err != nil {
			return err
		}
		return nil
	default:
		return fmt.Errorf("unknown operation %s", d.plan.Operation)
	}
	return nil
}

func (d *OCPDriver) renderInstallConfig() ([]byte, error) {
	params := map[string]any{
		GoogleCloudProjectCtxKey: d.plan.Ocp.GCloudProject,
		"ClusterName":            d.plan.ClusterName,
		"Region":                 d.plan.Ocp.Region,
		"AdminUsername":          d.plan.Ocp.AdminUsername,
		"KubernetesVersion":      d.plan.KubernetesVersion,
		"MachineType":            d.plan.MachineType,
		"LocalSsdCount":          d.plan.Ocp.LocalSsdCount,
		"NodeCount":              d.plan.Ocp.NodeCount,
		"BaseDomain":             d.baseDomain(),
		"OCPStateBucket":         OCPStateBucket,
		"PullSecret":             d.plan.Ocp.PullSecret,
		"UserLabels":             elasticTags,
	}
	var tpl bytes.Buffer
	if err := template.Must(template.New("").Parse(OcpInstallerConfigTemplate)).Execute(&tpl, params); err != nil {
		return nil, err
	}
	return tpl.Bytes(), nil
}

func (d *OCPDriver) readCCOCTLName() (string, bool, error) {
	data, err := os.ReadFile(filepath.Join(d.runtimeState.ClusterStateDir, ocpCCOCTLNameFilename))
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("reading %s: %w", ocpCCOCTLNameFilename, err)
	}
	return strings.TrimSpace(string(data)), true, nil
}

func (d *OCPDriver) checkNoExistingManualCredentials() error {
	existingID, exists, err := d.readCCOCTLName()
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	// The cluster may be running but unreachable (NotResponding), so do not tell the user to delete unconditionally.
	return fmt.Errorf(
		"found manual credentials state from an earlier create (%s=%q) in %s: "+
			"if the cluster is running, it did not respond, so check your connectivity to it; "+
			"otherwise run delete to clean up the Workload Identity resources before retrying create",
		ocpCCOCTLNameFilename, existingID, d.runtimeState.ClusterStateDir,
	)
}

// shouldUploadStateAfterPrepareFailure reports whether create must upload the cluster state after
// prepareManualCredentials failed: only once ccoctl-name is recorded, as ccoctl may have created GCP
// resources that delete must clean up. Without ccoctl-name or metadata.json, delete cannot remove the state.
func (d *OCPDriver) shouldUploadStateAfterPrepareFailure() bool {
	_, hasCCOCTLState, err := d.readCCOCTLName()
	return err != nil || hasCCOCTLState
}

func (d *OCPDriver) create() error {
	log.Println("Creating cluster...")
	if err := d.checkNoExistingManualCredentials(); err != nil {
		return err
	}
	installConfigBytes, err := d.renderInstallConfig()
	if err != nil {
		return err
	}

	installConfig := filepath.Join(d.runtimeState.ClusterStateDir, "install-config.yaml")
	if err = os.WriteFile(installConfig, installConfigBytes, 0o600); err != nil {
		return err
	}

	if err = d.prepareManualCredentials(); err != nil {
		if d.shouldUploadStateAfterPrepareFailure() {
			d.uploadClusterStateBestEffort()
		}
		return err
	}

	err = d.runInstallerCommand("create")

	// We want to *always* upload the state of the cluster
	// this way we can run a delete operation even on failed
	// deployments to clean all the resources on GCP.
	d.uploadClusterStateBestEffort()
	if err != nil {
		// The cleanup deletes the installer state, keep what is needed to debug the failure.
		d.collectDiagnosticsBestEffort()
	}
	return err
}

// collectDiagnosticsBestEffort copies the installer log and log bundles to the configured diagnostics directory, if any.
// Errors are only logged.
func (d *OCPDriver) collectDiagnosticsBestEffort() {
	dir := d.plan.Ocp.DiagnosticsDir
	if dir == "" {
		return
	}
	log.Printf("Collecting OCP diagnostics in %s", dir)
	if err := collectDiagnostics(d.runtimeState.ClusterStateDir, dir); err != nil {
		log.Printf("warning: failed to collect OCP diagnostics in %s: %v", dir, err)
	}
}

// collectDiagnostics copies the installer log and log bundles from stateDir to dir. The installer log is copied without
// its leading dot so that it is not hidden.
func collectDiagnostics(stateDir, dir string) error {
	bundles, err := filepath.Glob(filepath.Join(stateDir, ocpLogBundlePattern))
	if err != nil {
		return err
	}
	if len(bundles) == 0 {
		log.Printf("No installer log bundle found in %s", stateDir)
	}
	// World-readable: in CI the files are written by root in a container and uploaded by a non-root Buildkite agent.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	errs := []error{copyDiagnosticsFile(filepath.Join(stateDir, ocpInstallLogFile), filepath.Join(dir, strings.TrimPrefix(ocpInstallLogFile, ".")))}
	for _, bundle := range bundles {
		errs = append(errs, copyDiagnosticsFile(bundle, filepath.Join(dir, filepath.Base(bundle))))
	}
	return errors.Join(errs...)
}

// copyDiagnosticsFile streams src to a world-readable dst, see collectDiagnostics.
func copyDiagnosticsFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() {
		_ = in.Close()
	}()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func (d *OCPDriver) uploadClusterStateBestEffort() {
	if err := d.uploadClusterState(); err != nil {
		log.Printf("warning: failed to upload cluster state to gs://%s/%s, local state kept in %s: %v",
			OCPStateBucket, d.plan.ClusterName, d.runtimeState.ClusterStateDir, err)
	}
}

type ocpDeletePlan struct {
	runInstallerDestroy     bool
	deleteManualCredentials bool
}

func planOCPDelete(hasCCOCTLState, hasMetadataJSON bool) ocpDeletePlan {
	return ocpDeletePlan{
		runInstallerDestroy:     !hasCCOCTLState || hasMetadataJSON,
		deleteManualCredentials: hasCCOCTLState,
	}
}

func (d *OCPDriver) planDelete() (ocpDeletePlan, error) {
	_, hasCCOCTLState, err := d.readCCOCTLName()
	if err != nil {
		return ocpDeletePlan{}, err
	}
	return planOCPDelete(
		hasCCOCTLState || d.runtimeState.CleanupOrphanedCCOCTL,
		fileExists(filepath.Join(d.runtimeState.ClusterStateDir, "metadata.json")),
	), nil
}

func (d *OCPDriver) delete() error {
	log.Printf("Deleting cluster %s ...\n", d.plan.ClusterName)

	dp, err := d.planDelete()
	if err != nil {
		return err
	}
	var destroyErr error
	if dp.runInstallerDestroy {
		destroyErr = d.runInstallerCommand("destroy")
	} else {
		log.Printf("Skipping openshift-install destroy as metadata.json is not present")
	}

	var ccoctlErr error
	if dp.deleteManualCredentials {
		ccoctlErr = d.deleteManualCredentials()
	}

	if err = errors.Join(destroyErr, ccoctlErr); err != nil {
		return err
	}

	// No need to check whether this `rm` command succeeds
	_ = d.gcloudCommand("gcloud storage rm -r gs://{{.OCPStateBucket}}/{{.ClusterName}}").AsTemplate(d.bucketParams()).WithoutStreaming().Run()
	if err := removeManualCredentialsState(d.runtimeState.ClusterStateDir); err != nil {
		return err
	}
	d.runtimeState.SafeToDeleteWorkdir = true
	// Only remove kubeconfig when it was merged by this deployer (normal create/delete flow).
	// During cleanup the cluster was created by a different CI job, there is no local kubeconfig to remove.
	if d.plan.Ocp.InfraID == "" {
		return d.removeKubeconfig()
	}
	return nil
}

func (d *OCPDriver) GetCredentials() error {
	if err := run(d.setup()); err != nil {
		return err
	}

	defer func() {
		_ = d.removeWorkDir()
	}()

	return d.copyKubeconfig()
}

func run(steps []func() error) error {
	for _, fn := range steps {
		if err := fn(); err != nil {
			return err
		}
	}
	return nil
}

func (d *OCPDriver) setupDisks() error {
	return setupDisks(d.plan)
}

func (d *OCPDriver) ensureClientImage() error {
	image, err := ensureClientImage(OCPDriverID, vault.Provide(d.vaultClient), d.plan.ClientVersion, d.plan.ClientBuildDefDir)
	if err != nil {
		return err
	}
	d.runtimeState.ClientImage = image
	return nil
}

func (d *OCPDriver) ensurePullSecret() error {
	// install-config embeds it in a single-quoted YAML scalar; a trailing newline breaks it
	d.plan.Ocp.PullSecret = strings.TrimSpace(d.plan.Ocp.PullSecret)

	if d.plan.Ocp.PullSecret == "" {
		s, err := vault.Get(d.vaultClient, OCPVaultPath, OCPPullSecretFieldName)
		if err != nil {
			return err
		}
		d.plan.Ocp.PullSecret = strings.TrimSpace(s)
	}

	return nil
}

func (d *OCPDriver) ensureWorkDir() error {
	if d.runtimeState.ClusterStateDir != "" {
		// already initialised
		return nil
	}
	workDir := d.plan.Ocp.WorkDir
	if workDir == "" {
		// base work dir in HOME dir otherwise mounting to container won't work without further settings adjustment
		// in macOS in local mode. In CI mode we need the workdir to be in the volume shared between containers.
		// having the work dir in HOME also underlines the importance of the work dir contents. The work dir is the only
		// source to cleanly uninstall the cluster should the rsync fail.
		var err error
		workDir, err = os.MkdirTemp(os.Getenv("HOME"), d.plan.ClusterName)
		if err != nil {
			return err
		}
		log.Printf("Defaulting WorkDir: %s", workDir) //nolint:gosec
	}

	if err := os.MkdirAll(workDir, os.ModePerm); err != nil { //nolint:gosec
		return err
	}
	d.runtimeState.ClusterStateDir = workDir
	log.Printf("Using ClusterStateDir: %s", workDir) //nolint:gosec
	return nil
}

func (d *OCPDriver) removeWorkDir() error {
	if !d.runtimeState.SafeToDeleteWorkdir {
		log.Printf("Not deleting work dir as rsync backup of installer state not successful")
		return nil
	}
	// keep workdir around useful for debugging or when running in non-CI mode
	if d.plan.Ocp.StickyWorkDir {
		log.Printf("Not deleting work dir as requested via StickyWorkDir option")
		return nil
	}
	return os.RemoveAll(d.plan.Ocp.WorkDir)
}

func (d *OCPDriver) authToGCP() error {
	// avoid double authentication
	if d.runtimeState.Authenticated {
		return nil
	}

	if err := authToGCP(
		d.vaultClient, OCPVaultPath,
		d.plan.ServiceAccount, false, d.plan.Ocp.GCloudProject,
	); err != nil {
		return err
	}

	if d.useUserAuth() {
		if err := d.authUserADC(); err != nil {
			return err
		}
	}

	d.runtimeState.Authenticated = true
	return nil
}

func hostADCPath() string {
	if cfgDir := os.Getenv("CLOUDSDK_CONFIG"); cfgDir != "" {
		return filepath.Join(cfgDir, "application_default_credentials.json")
	}
	return defaultHostADCPath()
}

// defaultHostADCPath is the default ADC location under $HOME, which the client container mounts at /home in local mode.
func defaultHostADCPath() string {
	return filepath.Join(os.Getenv("HOME"), gcloudADCSubPath)
}

func (d *OCPDriver) authUserADC() error {
	// Validate early: the project is interpolated into shell commands (set-quota-project, ccoctl).
	if err := bucket.ValidateShellArg(d.plan.Ocp.GCloudProject, "GCP project"); err != nil {
		return err
	}
	if err := validateActiveUserGCloudAccount(); err != nil {
		return err
	}
	adcPath := hostADCPath()
	adc, err := ensureGCloudADC(adcPath, d.plan.Ocp.GCloudProject)
	if err != nil {
		return err
	}
	sa := d.impersonateServiceAccount()
	if err := validateUserADCCredentials(adc, sa); err != nil {
		return err
	}
	if sa == "" {
		return nil
	}
	log.Printf("Verifying impersonation of service account %s...", sa)
	if err := d.gcloudCommand("gcloud auth print-access-token >/dev/null").WithoutStreaming().Run(); err != nil {
		return fmt.Errorf("failed to impersonate service account %s with active gcloud account (ensure you have roles/iam.serviceAccountTokenCreator on it): %w", sa, err)
	}
	if err := d.gcloudCommand("gcloud auth application-default print-access-token >/dev/null").
		WithVariable("GOOGLE_APPLICATION_CREDENTIALS", adcPath).
		WithoutStreaming().
		Run(); err != nil {
		return fmt.Errorf("failed to impersonate service account %s with ADC credentials (ensure your ADC account has roles/iam.serviceAccountTokenCreator on it): %w", sa, err)
	}
	return nil
}

type ClusterStatus string

var (
	PartiallyDeployed ClusterStatus = "PartiallyDeployed"
	NotFound          ClusterStatus = "NotFound"
	NotResponding     ClusterStatus = "NotResponding"
	Running           ClusterStatus = "Running"
)

func (d *OCPDriver) currentStatus() ClusterStatus {
	log.Println("Checking if cluster exists...")

	kubeConfig := filepath.Join(d.runtimeState.ClusterStateDir, "auth", "kubeconfig")
	if _, err := os.Stat(kubeConfig); os.IsNotExist(err) {
		if empty, err := isEmpty(d.runtimeState.ClusterStateDir); empty && err == nil {
			return NotFound
		}
		return PartiallyDeployed
	}

	log.Println("Cluster state synced: Testing that the OpenShift cluster is alive... ")
	cmd := "kubectl version"
	alive, err := exec.NewCommand(cmd).WithoutStreaming().WithVariable("KUBECONFIG", kubeConfig).OutputContainsAny("Server Version")

	if !alive || err != nil { // error will be typically not nil when alive is false but let's be explicit here to avoid returning Running on a non-nil error
		log.Printf("a cluster state dir was found in %s but the cluster is not responding to `kubectl version`: %v", d.runtimeState.ClusterStateDir, err)
		return NotResponding
	}

	return Running
}

func isEmpty(dir string) (bool, error) {
	// https://stackoverflow.com/questions/30697324/how-to-check-if-directory-on-path-is-empty
	f, err := os.Open(dir)
	if err != nil {
		return false, err
	}
	defer func() {
		_ = f.Close()
	}()

	_, err = f.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	return false, err
}

func (d *OCPDriver) uploadClusterState() error {
	// Let's check that the cluster dir exists
	// before we attempt an upload.
	if _, err := os.Stat(d.runtimeState.ClusterStateDir); os.IsNotExist(err) {
		log.Printf("clusterStateDir %s not present", d.runtimeState.ClusterStateDir)
		return nil
	}

	if err := sanitizeClusterStateDir(d.runtimeState.ClusterStateDir); err != nil {
		return err
	}

	bucketNotFound, err := d.gcloudCommand("gcloud storage ls gs://{{.OCPStateBucket}}").
		AsTemplate(d.bucketParams()).
		WithoutStreaming().
		OutputContainsAny("BucketNotFoundException", "not found: 404")
	if err != nil {
		return fmt.Errorf("while checking state bucket existence %w", err)
	}
	if bucketNotFound {
		if err := d.gcloudCommand("gcloud storage buckets create gs://{{.OCPStateBucket}}").AsTemplate(d.bucketParams()).Run(); err != nil {
			return fmt.Errorf("while creating storage bucket: %w", err)
		}
	}

	// rsync seems to get stuck at least in local mode every now and then let's retry a few times
	err = d.gcloudCommand("gcloud storage rsync {{.ClusterStateDir}} gs://{{.OCPStateBucket}}/{{.ClusterName}} -r --delete-unmatched-destination-objects").
		WithLog("Uploading cluster state").
		AsTemplate(d.bucketParams()).
		WithoutStreaming().
		RunWithRetries(3, 15*time.Minute)
	if err == nil {
		d.runtimeState.SafeToDeleteWorkdir = true
	}
	return err
}

// removeClusterStateEntries deletes the given files or subdirectories from stateDir (ignoring missing ones).
func removeClusterStateEntries(stateDir string, names ...string) error {
	for _, name := range names {
		if err := os.RemoveAll(filepath.Join(stateDir, name)); err != nil {
			return fmt.Errorf("removing %s from cluster state dir: %w", name, err)
		}
	}
	return nil
}

// removeManualCredentialsState deletes local manual-credentials artifacts (ccoctl-name and credreqs)
// after cleanup succeeds so reusing a stickyWorkDir does not carry stale state into a future create.
func removeManualCredentialsState(stateDir string) error {
	return removeClusterStateEntries(stateDir, ocpCCOCTLNameFilename, ocpCredReqsDirName)
}

// sanitizeClusterStateDir removes GCP credentials from the installer state directory before upload:
// deletes terraform.platform.auto.tfvars.json and strips *tfvars.TerraformVariables from
// .openshift_install_state.json while keeping the rest of the state cache intact for destroy and retries.
func sanitizeClusterStateDir(stateDir string) error {
	if err := removeClusterStateEntries(stateDir, ocpTerraformPlatformVarsFile); err != nil {
		return err
	}
	return scrubInstallStateFile(filepath.Join(stateDir, ocpInstallStateFile))
}

func scrubInstallStateFile(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading %s: %w", ocpInstallStateFile, err)
	}
	assets := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &assets); err != nil {
		return fmt.Errorf("parsing %s: %w", ocpInstallStateFile, err)
	}
	if _, ok := assets[ocpTerraformVariablesStateKey]; !ok {
		return nil
	}
	delete(assets, ocpTerraformVariablesStateKey)
	out, err := json.MarshalIndent(assets, "", "    ")
	if err != nil {
		return fmt.Errorf("marshalling %s: %w", ocpInstallStateFile, err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		return fmt.Errorf("writing %s: %w", ocpInstallStateFile, err)
	}
	return nil
}

// downloadClusterState syncs the OCP installer state from the GCS bucket to the local work directory.
// If the remote state does not exist, the error is swallowed and nil is returned, leaving the work
// directory empty. An empty work directory causes currentStatus() to return NotFound — the expected
// state for a new cluster creation or when the state was lost after a failed create.
//
// During cleanup (delete operation) this is problematic: an empty work directory causes Execute to
// skip deletion ("cluster doesn't exist"), leaving orphaned GCP resources behind. As a last resort,
// when the operation is a delete and an InfraID has been set on the plan (only done by Cleanup,
// which extracts it from running instance names), a synthetic metadata.json is written to the work
// directory instead. This is the minimum required for openshift-install destroy to locate and delete
// all GCP resources associated with the infra ID.
func (d *OCPDriver) downloadClusterState() error {
	cmd := "gcloud storage rsync gs://{{.OCPStateBucket}}/{{.ClusterName}} {{.ClusterStateDir}} -r --delete-unmatched-destination-objects"
	doesNotExist, err := d.gcloudCommand(cmd).
		AsTemplate(d.bucketParams()).
		WithLog("Synching cluster state").
		WithoutStreaming().
		OutputContainsAny("BucketNotFoundException", "does not name a directory, bucket, or bucket subdir", "Did not find existing container")
	if doesNotExist {
		log.Printf("No remote cluster state found")
		// During cleanup (delete with an infra ID), write a synthetic metadata.json as a
		// last resort so that openshift-install destroy can still locate and delete GCP resources.
		if d.plan.Operation == DeleteAction && d.plan.Ocp.InfraID != "" {
			log.Printf("Infra ID %s available, generating synthetic metadata.json as fallback", d.plan.Ocp.InfraID)
			return d.writeMetadataJSON()
		}
		return nil // swallow this error as it is expected if no cluster has been created yet
	}
	return err
}

func (d *OCPDriver) copyKubeconfig() error {
	log.Printf("Copying credentials")
	kubeConfig := filepath.Join(d.runtimeState.ClusterStateDir, "auth", "kubeconfig")

	// 1. merge or create kubeconfig
	if err := mergeKubeconfig(kubeConfig); err != nil {
		return err
	}
	// 2. after merging make sure that the ocp context is in use, which is always called `admin`
	return exec.NewCommand("kubectl config use-context admin").Run()
}

func (d *OCPDriver) removeKubeconfig() error {
	return removeKubeconfig("admin", d.plan.ClusterName, "admin")
}

func (d *OCPDriver) bucketParams() map[string]any {
	return map[string]any{
		"OCPStateBucket":  OCPStateBucket,
		"ClusterName":     d.plan.ClusterName,
		"ClusterStateDir": d.runtimeState.ClusterStateDir,
	}
}

// useUserAuth reports whether the deployer authenticates with personal developer gcloud/ADC
// credentials (serviceAccount: false) rather than CI Workload Identity Federation.
func (d *OCPDriver) useUserAuth() bool {
	return !d.plan.ServiceAccount
}

func (d *OCPDriver) impersonateServiceAccount() string {
	if d.plan.Ocp == nil || d.plan.ServiceAccount {
		return ""
	}
	return strings.TrimSpace(d.plan.Ocp.ImpersonateServiceAccount)
}

// gcloudEnvVars returns the environment variables, keyed by name, to set on every gcloud command.
func (d *OCPDriver) gcloudEnvVars() map[string]string {
	envs := map[string]string{}
	if d.useUserAuth() && d.plan.Ocp != nil && d.plan.Ocp.GCloudProject != "" {
		envs["CLOUDSDK_CORE_PROJECT"] = d.plan.Ocp.GCloudProject
	}
	if sa := d.impersonateServiceAccount(); sa != "" {
		envs["CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT"] = sa
	}
	return envs
}

func (d *OCPDriver) gcloudCommand(command string) *exec.Command {
	cmd := exec.NewCommand(command)
	for name, value := range d.gcloudEnvVars() {
		cmd = cmd.WithVariable(name, value)
	}
	return cmd
}

// prepareContainerGCPCreds returns the container path of the GCP credentials for openshift-install and ccoctl,
// and a cleanup function.
//   - In CI / serviceAccount mode it requires an external_account WIF credential file from
//     GOOGLE_APPLICATION_CREDENTIALS (mounted into the container via /tmp:/tmp).
//   - In user-auth mode it stages a temporary ADC file under $HOME, outside ClusterStateDir so
//     it is never uploaded, when impersonating (a wrapped ADC) or when the ADC is not at its default location.
func (d *OCPDriver) prepareContainerGCPCreds() (string, func(), error) {
	if !d.useUserAuth() {
		credsFile, err := externalAccountCredsFile()
		if err != nil {
			return "", nil, err
		}
		return credsFile, func() {}, nil
	}
	sa := d.impersonateServiceAccount()
	adcPath := hostADCPath()
	if sa == "" && adcPath == defaultHostADCPath() {
		return filepath.Join("/home", gcloudADCSubPath), func() {}, nil
	}

	adcData, err := os.ReadFile(adcPath)
	if err != nil {
		return "", nil, fmt.Errorf("reading GCP ADC file %s: %w", adcPath, err)
	}
	if sa != "" {
		if adcData, err = buildImpersonatedADC(adcData, sa, d.plan.Ocp.GCloudProject); err != nil {
			return "", nil, err
		}
	}

	tmpDir, err := os.MkdirTemp(os.Getenv("HOME"), ".eck-gcp-adc-")
	if err != nil {
		return "", nil, fmt.Errorf("creating temporary ADC directory: %w", err)
	}
	cleanup := func() {
		_ = os.RemoveAll(tmpDir) //nolint:gosec
	}

	stagedPath := filepath.Join(tmpDir, "adc.json")
	if err := os.WriteFile(stagedPath, adcData, 0o600); err != nil { //nolint:gosec
		cleanup()
		return "", nil, fmt.Errorf("writing temporary ADC file: %w", err)
	}

	return filepath.Join("/home", filepath.Base(tmpDir), "adc.json"), cleanup, nil
}

// buildImpersonatedADC wraps adcData in an impersonated_service_account ADC targeting serviceAccount.
// quotaProject is set on authorized_user source credentials that have no quota project.
func buildImpersonatedADC(adcData []byte, serviceAccount, quotaProject string) ([]byte, error) {
	if serviceAccount == "" {
		return nil, errors.New("impersonate service account must not be empty")
	}
	var src map[string]any
	if err := json.Unmarshal(adcData, &src); err != nil {
		return nil, fmt.Errorf("parsing GCP ADC JSON: %w", err)
	}
	if src["type"] == "impersonated_service_account" {
		inner, ok := src["source_credentials"].(map[string]any)
		if !ok {
			return nil, errors.New("impersonated_service_account ADC has missing or invalid source_credentials")
		}
		// gcloud may set quota_project_id only on the outer object, but the source credentials need it.
		if q, _ := src["quota_project_id"].(string); q != "" {
			if innerQ, _ := inner["quota_project_id"].(string); innerQ == "" {
				inner["quota_project_id"] = q
			}
		}
		src = inner
	}
	if srcQ, _ := src["quota_project_id"].(string); src["type"] == "authorized_user" && srcQ == "" && quotaProject != "" {
		src["quota_project_id"] = quotaProject
	}
	impersonated := map[string]any{
		"type":                              "impersonated_service_account",
		"service_account_impersonation_url": fmt.Sprintf("https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/%s:generateAccessToken", serviceAccount),
		"delegates":                         []string{},
		"source_credentials":                src,
	}
	out, err := json.MarshalIndent(impersonated, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshalling impersonated ADC JSON: %w", err)
	}
	return out, nil
}

func dockerUser() string {
	return fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
}

// clientContainerCmd builds the docker run command for the OCP client container. The shared volume is mounted
// as /home so the GCP tooling finds credentials, and /tmp as scratch space. In user-auth (local dev) mode the
// container runs as the host user so the deployer can remove the files it creates.
func (d *OCPDriver) clientContainerCmd(credsPath string, passGoogleCredentials bool, args string) string {
	parts := []string{"docker run --rm"}
	if d.useUserAuth() {
		parts = append(parts, "-u "+dockerUser())
	}
	parts = append(parts,
		fmt.Sprintf("-v %s:/home", env.SharedVolumeName()),
		"-v /tmp:/tmp",
	)
	if credsPath != "" {
		parts = append(parts, "-e GOOGLE_APPLICATION_CREDENTIALS="+credsPath)
		if passGoogleCredentials {
			// ccoctl checks GOOGLE_CREDENTIALS before ~/.gcp/osServiceAccount.json and ADC defaults.
			parts = append(parts, "-e GOOGLE_CREDENTIALS="+credsPath)
		}
	}
	parts = append(parts, "-e HOME=/home", d.runtimeState.ClientImage, args)
	return strings.Join(parts, " ")
}

func (d *OCPDriver) runClientContainer(credsPath string, passGoogleCredentials bool, args string) error {
	return exec.NewCommand(d.clientContainerCmd(credsPath, passGoogleCredentials, args)).Run()
}

func (d *OCPDriver) runInstallerCommand(action string) error {
	credsPath, cleanupCreds, err := d.prepareContainerGCPCreds()
	if err != nil {
		return err
	}
	defer cleanupCreds()

	// Use warn level for create (cluster credentials are logged at info level),
	// info level for destroy (useful to see which resources are being deleted).
	logLevel := "warn"
	if action == "destroy" {
		logLevel = "info"
	}
	args := fmt.Sprintf("/openshift-install %s cluster --log-level %s --dir /home/%s",
		action, logLevel, filepath.Base(d.runtimeState.ClusterStateDir))
	return d.runClientContainer(credsPath, false, args)
}

// prepareManualCredentials runs ccoctl to create the GCP Workload Identity resources for credentialsMode: Manual
// and adds the generated manifests and TLS files to the installer directory.
func (d *OCPDriver) prepareManualCredentials() error {
	log.Println("Preparing manual credentials with ccoctl (GCP Workload Identity)...")

	if err := bucket.ValidateShellArg(d.plan.Ocp.GCloudProject, "GCP project"); err != nil {
		return err
	}
	if err := bucket.ValidateShellArg(d.plan.Ocp.Region, "GCP region"); err != nil {
		return err
	}

	credsPath, cleanupCreds, err := d.prepareContainerGCPCreds()
	if err != nil {
		return err
	}
	defer cleanupCreds()

	clusterStateBase := filepath.Base(d.runtimeState.ClusterStateDir)

	// Extract CredentialsRequests while install-config.yaml still exists (create manifests consumes it).
	if err := d.extractCredReqs(clusterStateBase); err != nil {
		return err
	}

	manifestsArgs := fmt.Sprintf("/openshift-install create manifests --log-level warn --dir /home/%s", clusterStateBase)
	if err := d.runClientContainer(credsPath, false, manifestsArgs); err != nil {
		return fmt.Errorf("creating OpenShift manifests: %w", err)
	}

	infraConfigPath := filepath.Join(d.runtimeState.ClusterStateDir, "manifests", "cluster-infrastructure-02-config.yml")
	infraConfigYAML, err := os.ReadFile(infraConfigPath)
	if err != nil {
		return fmt.Errorf("reading %s: %w", infraConfigPath, err)
	}
	infraID, err := parseInfraID(infraConfigYAML)
	if err != nil {
		return err
	}
	log.Printf("Using infra ID %q for ccoctl GCP Workload Identity resources", infraID)

	tmpDir, err := os.MkdirTemp(os.Getenv("HOME"), ".eck-ccoctl-")
	if err != nil {
		return fmt.Errorf("creating temporary ccoctl directory: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(tmpDir) //nolint:gosec
	}()

	ccoctlOutDir := filepath.Join(tmpDir, "ccoctl-out")
	if err := os.MkdirAll(ccoctlOutDir, 0o700); err != nil { //nolint:gosec
		return fmt.Errorf("creating ccoctl output directory: %w", err)
	}

	ccoctlCreateArgs := fmt.Sprintf(
		"/ccoctl gcp create-all --name=%s --region=%s --project=%s --credentials-requests-dir=/home/%s/%s --output-dir=/home/%s/ccoctl-out",
		infraID, d.plan.Ocp.Region, d.plan.Ocp.GCloudProject, clusterStateBase, ocpCredReqsDirName, filepath.Base(tmpDir),
	)

	// Record the ccoctl name right before ccoctl runs: from here on GCP resources may exist and delete must clean them up.
	if err := os.WriteFile(filepath.Join(d.runtimeState.ClusterStateDir, ocpCCOCTLNameFilename), []byte(infraID), 0o600); err != nil {
		return fmt.Errorf("writing %s: %w", ocpCCOCTLNameFilename, err)
	}

	// A new run of create-all with the same --name and --output-dir is safe: ccoctl uses the keypair in the
	// output directory again, and the resources and service accounts that already exist.
	runCCOCTLCreate := func() (string, error) {
		return exec.NewCommand(d.clientContainerCmd(credsPath, true, ccoctlCreateArgs)).Output()
	}
	if err := runCCOCTLWithRetry("ccoctl gcp create-all", runCCOCTLCreate, time.Sleep); err != nil {
		return fmt.Errorf("running ccoctl gcp create-all: %w", err)
	}

	if err := copyDirFiles(filepath.Join(ccoctlOutDir, "manifests"), filepath.Join(d.runtimeState.ClusterStateDir, "manifests")); err != nil {
		return fmt.Errorf("copying ccoctl manifests: %w", err)
	}
	if err := copyDirFiles(filepath.Join(ccoctlOutDir, "tls"), filepath.Join(d.runtimeState.ClusterStateDir, "tls")); err != nil {
		return fmt.Errorf("copying ccoctl tls files: %w", err)
	}

	return nil
}

const (
	ccoctlMaxAttempts    = 12
	ccoctlRetryBaseDelay = 10 * time.Second
	// ccoctlRetryMaxBackoff caps the backoff (jitter excluded): a retry keeps the progress of the previous runs and
	// has few bindings left to write, so a long wait only slows the job down.
	ccoctlRetryMaxBackoff = 40 * time.Second
)

// runCCOCTLWithRetry runs a ccoctl command again when it fails because of concurrent changes to the project IAM
// policy (HTTP 409). Clusters created or deleted at the same time in one project update that policy at the same time,
// and ccoctl 4.22.x does not retry this error (OCPBUGS-82165). A new run of the command must be safe.
func runCCOCTLWithRetry(op string, run func() (string, error), sleep func(time.Duration)) error {
	for attempt := 1; ; attempt++ {
		out, err := run()
		if err == nil {
			return nil
		}
		if attempt >= ccoctlMaxAttempts || !isCCOCTLConcurrentPolicyChange(out) {
			return err
		}
		delay := ccoctlRetryDelay(attempt, rand.N[time.Duration])
		log.Printf("%s failed because of concurrent project IAM policy changes, retrying in %s (attempt %d/%d)",
			op, delay.Round(time.Second), attempt+1, ccoctlMaxAttempts)
		sleep(delay)
	}
}

// isCCOCTLConcurrentPolicyChange reports whether the ccoctl output contains, on one line, a project IAM policy update
// that failed because of concurrent changes: the HTTP 409 from ccoctl 4.22.x ("error setting project policy: ...
// concurrent policy changes"), or the ccoctl 5.x messages when its own retries run out during create or delete.
// The same GCP error on other IAM policies does not match: for example, ccoctl gcp create-all makes the OIDC bucket
// public only when it creates the bucket, so a new run after a failed bucket IAM policy update would skip that step.
func isCCOCTLConcurrentPolicyChange(out string) bool {
	for line := range strings.SplitSeq(strings.ToLower(out), "\n") {
		if !strings.Contains(line, "concurrent policy changes") {
			continue
		}
		if strings.Contains(line, "error setting project policy") ||
			strings.Contains(line, "timed out adding predefined roles to iam service account") ||
			strings.Contains(line, "timed out removing project policy bindings for service account") {
			return true
		}
	}
	return false
}

// ccoctlRetryDelay returns an exponential backoff, capped at ccoctlRetryMaxBackoff, plus a random jitter of up to the
// same length, so that jobs that failed at the same time do not retry at the same time. jitter returns a duration in [0, n).
func ccoctlRetryDelay(attempt int, jitter func(n time.Duration) time.Duration) time.Duration {
	base := min(ccoctlRetryBaseDelay<<(attempt-1), ccoctlRetryMaxBackoff)
	return base + jitter(base)
}

func (d *OCPDriver) resolveCCOCTLDeleteInfraID() (string, error) {
	infraID, exists, err := d.readCCOCTLName()
	if err != nil {
		return "", err
	}
	if (!exists || infraID == "") && d.runtimeState.CleanupOrphanedCCOCTL && d.plan.Ocp != nil && d.plan.Ocp.InfraID != "" {
		infraID = d.plan.Ocp.InfraID
		exists = true
	}
	if !exists || infraID == "" {
		return "", fmt.Errorf("unable to determine infra ID for ccoctl delete (%s missing or empty)", ocpCCOCTLNameFilename)
	}
	// ccoctl-name comes from the shared GCS state bucket: validate it before it reaches a shell command.
	if err := validateInfraID(infraID); err != nil {
		return "", fmt.Errorf("invalid %s: %w", ocpCCOCTLNameFilename, err)
	}
	return infraID, nil
}

func (d *OCPDriver) deleteManualCredentials() error {
	infraID, err := d.resolveCCOCTLDeleteInfraID()
	if err != nil {
		return err
	}
	if err := bucket.ValidateShellArg(d.plan.Ocp.GCloudProject, "GCP project"); err != nil {
		return err
	}

	log.Printf("Deleting ccoctl GCP Workload Identity resources for %q...", infraID)

	credsPath, cleanupCreds, err := d.prepareContainerGCPCreds()
	if err != nil {
		return err
	}
	defer cleanupCreds()

	credReqsContainerDir, cleanupCredReqs, err := d.prepareCredReqsContainerDir(infraID)
	if err != nil {
		return err
	}
	defer cleanupCredReqs()

	// Do not pass --force-delete-custom-roles: the custom roles are project-scoped and shared by all OCP clusters in the project.
	ccoctlDeleteArgs := fmt.Sprintf(
		"/ccoctl gcp delete --name=%s --project=%s --credentials-requests-dir=%s",
		infraID, d.plan.Ocp.GCloudProject, credReqsContainerDir,
	)
	// ccoctl gcp delete logs per-resource deletion errors and still exits 0; fail if it reported
	// any non-404 error so delete() keeps cluster state intact for retry.
	// A new run of delete is safe: ccoctl only deletes the service accounts that still exist, and the 404
	// errors for the OIDC bucket and pool that are already deleted are ignored.
	runCCOCTLDelete := func() (string, error) {
		out, err := exec.NewCommand(d.clientContainerCmd(credsPath, true, ccoctlDeleteArgs)).Output()
		if err != nil {
			return out, fmt.Errorf("running ccoctl gcp delete: %w", err)
		}
		return out, checkCCOCTLDeleteOutput(out)
	}
	return runCCOCTLWithRetry("ccoctl gcp delete", runCCOCTLDelete, time.Sleep)
}

// prepareCredReqsContainerDir returns the container path for --credentials-requests-dir during ccoctl delete
// and a cleanup function. When credreqs is missing (orphan cleanup without GCS state), it creates a temporary
// empty directory under $HOME so ccoctl can still delete the OIDC bucket and Workload Identity Pool.
func (d *OCPDriver) prepareCredReqsContainerDir(infraID string) (string, func(), error) {
	credReqsHostDir := filepath.Join(d.runtimeState.ClusterStateDir, ocpCredReqsDirName)
	if fileExists(credReqsHostDir) {
		return fmt.Sprintf("/home/%s/%s", filepath.Base(d.runtimeState.ClusterStateDir), ocpCredReqsDirName), func() {}, nil
	}
	log.Printf(
		"warning: %s not found; deleting OIDC bucket and Workload Identity Pool for %q without CredentialsRequests "+
			"(per-CredentialsRequest keyless service accounts will not be removed by ccoctl, though deleting the pool revokes their federation trust)",
		credReqsHostDir, infraID,
	)
	emptyDir, err := os.MkdirTemp(os.Getenv("HOME"), ".eck-empty-credreqs-")
	if err != nil {
		return "", nil, fmt.Errorf("creating temporary empty credreqs directory: %w", err)
	}
	cleanup := func() {
		_ = os.RemoveAll(emptyDir) //nolint:gosec
	}
	return filepath.Join("/home", filepath.Base(emptyDir)), cleanup, nil
}

func checkCCOCTLDeleteOutput(out string) error {
	var errs error
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		lower := strings.ToLower(line)
		if !strings.Contains(lower, "failed ") && !strings.Contains(lower, "timed out ") {
			continue
		}
		if strings.Contains(lower, "error 404") || strings.Contains(lower, "notfound") || strings.Contains(lower, "not_found") {
			continue
		}
		errs = errors.Join(errs, errors.New(line))
	}
	return errs
}

// extractCredReqs extracts included CredentialsRequests from the OCP release image
// into the cluster state directory using install-config.yaml.
func (d *OCPDriver) extractCredReqs(clusterStateBase string) error {
	tmpDir, err := os.MkdirTemp(os.Getenv("HOME"), ".eck-pullsecret-")
	if err != nil {
		return fmt.Errorf("creating temporary pull secret directory: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(tmpDir) //nolint:gosec
	}()

	pullSecretPath := filepath.Join(tmpDir, "pull-secret.json")
	if err := os.WriteFile(pullSecretPath, []byte(d.plan.Ocp.PullSecret), 0o600); err != nil { //nolint:gosec
		return fmt.Errorf("writing temporary pull secret: %w", err)
	}

	releaseImage, err := d.getReleaseImage()
	if err != nil {
		return err
	}

	credReqsDir := filepath.Join(d.runtimeState.ClusterStateDir, ocpCredReqsDirName)
	if err := os.MkdirAll(credReqsDir, 0o700); err != nil {
		return fmt.Errorf("creating credreqs directory: %w", err)
	}

	args := fmt.Sprintf(
		"/oc adm release extract --from=%s --credentials-requests --included --install-config=/home/%s/install-config.yaml -a /home/%s/pull-secret.json --to=/home/%s/%s",
		releaseImage, clusterStateBase, filepath.Base(tmpDir), clusterStateBase, ocpCredReqsDirName,
	)
	if err := d.runClientContainer("", false, args); err != nil {
		return fmt.Errorf("extracting CredentialsRequests from release image: %w", err)
	}
	return nil
}

func (d *OCPDriver) getReleaseImage() (string, error) {
	out, err := exec.NewCommand(`docker run --rm {{.OCPToolsDockerImage}} /openshift-install version`).
		AsTemplate(map[string]any{"OCPToolsDockerImage": d.runtimeState.ClientImage}).
		StdoutOnly().
		WithoutStreaming().
		Output()
	if err != nil {
		return "", fmt.Errorf("getting openshift-install version: %w", err)
	}
	return parseReleaseImage(out)
}

func parseReleaseImage(versionOutput string) (string, error) {
	for line := range strings.SplitSeq(versionOutput, "\n") {
		line = strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(line, "release image "); ok {
			ref := strings.TrimSpace(after)
			if ref == "" {
				continue
			}
			if !ocpReleaseImageRE.MatchString(ref) {
				return "", fmt.Errorf("release image %q contains invalid characters", ref)
			}
			return ref, nil
		}
	}
	return "", fmt.Errorf("release image not found in openshift-install version output: %q", versionOutput)
}

func parseInfraID(infraConfigYAML []byte) (string, error) {
	var cfg struct {
		Status struct {
			InfrastructureName string `yaml:"infrastructureName"`
		} `yaml:"status"`
	}
	if err := yaml.Unmarshal(infraConfigYAML, &cfg); err != nil {
		return "", fmt.Errorf("parsing infrastructure config YAML: %w", err)
	}
	if cfg.Status.InfrastructureName == "" {
		return "", errors.New("status.infrastructureName not found in cluster-infrastructure-02-config.yml")
	}
	if err := validateInfraID(cfg.Status.InfrastructureName); err != nil {
		return "", err
	}
	return cfg.Status.InfrastructureName, nil
}

func validateInfraID(infraID string) error {
	if !ocpInfraIDRE.MatchString(infraID) {
		return fmt.Errorf("infra ID %q contains invalid characters: only lowercase alphanumerics and hyphens are allowed", infraID)
	}
	return nil
}

type adcInfo struct {
	Type           string `json:"type"`
	QuotaProjectID string `json:"quota_project_id"`
}

func readADC(adcPath string) (adcInfo, error) {
	data, err := os.ReadFile(adcPath)
	if err != nil {
		return adcInfo{}, fmt.Errorf("reading GCP ADC file %s: %w", adcPath, err)
	}
	var adc adcInfo
	if err := json.Unmarshal(data, &adc); err != nil {
		return adcInfo{}, fmt.Errorf("failed to parse GCP ADC file %s: %w", adcPath, err)
	}
	return adc, nil
}

func ensureGCloudADC(adcPath string, project string) (adcInfo, error) {
	needsLogin := !fileExists(adcPath)
	if !needsLogin {
		// Pin GOOGLE_APPLICATION_CREDENTIALS so the check validates the exact file read below and staged for the containers.
		if err := exec.NewCommand("gcloud auth application-default print-access-token >/dev/null").
			WithVariable("GOOGLE_APPLICATION_CREDENTIALS", adcPath).
			WithoutStreaming().
			Run(); err != nil {
			log.Println("GCP Application Default Credentials expired or invalid; refreshing...")
			needsLogin = true
		}
	}
	if needsLogin {
		log.Println("Running gcloud auth application-default login...")
		if err := exec.NewCommand("gcloud auth application-default login").Run(); err != nil {
			return adcInfo{}, fmt.Errorf("running gcloud auth application-default login: %w", err)
		}
	}

	adc, err := readADC(adcPath)
	if err != nil {
		return adcInfo{}, err
	}
	if adcNeedsQuotaProject(adc, project) {
		log.Printf("Setting GCP ADC quota project to %s...", project)
		if err := exec.NewCommand(fmt.Sprintf("gcloud auth application-default set-quota-project %s", project)).Run(); err != nil {
			return adcInfo{}, fmt.Errorf("setting ADC quota project: %w", err)
		}
		adc.QuotaProjectID = project
	}
	return adc, nil
}

func validateActiveUserGCloudAccount() error {
	activeAccount, err := exec.NewCommand(`gcloud auth list --filter=status:ACTIVE "--format=value(account)"`).StdoutOnly().WithoutStreaming().Output()
	if err != nil {
		return err
	}
	return validateUserGCloudAccount(strings.TrimSpace(activeAccount))
}

func validateUserGCloudAccount(account string) error {
	if account == "" {
		return errors.New(
			"no active gcloud account, but this plan requires user authentication; " +
				"select your personal account with `gcloud config set account <your-email>` or run `gcloud auth login`",
		)
	}
	if strings.HasSuffix(account, ".gserviceaccount.com") {
		return fmt.Errorf(
			"active gcloud account is service account %q, but this plan requires user authentication; "+
				"switch to your personal account (`gcloud config set account <your-email>` or `gcloud auth login`) "+
				"and optionally revoke the service account (`gcloud auth revoke %s`)",
			account, account,
		)
	}
	return nil
}

// validateUserADCCredentials verifies upfront that openshift-install will receive credentials
// capable of signing GCS URLs (impersonated_service_account, external_account, or service_account).
func validateUserADCCredentials(adc adcInfo, impersonateSA string) error {
	if impersonateSA != "" {
		return nil
	}
	if adc.Type == "authorized_user" {
		return errors.New("user-auth mode requires ocp.impersonateServiceAccount (or an impersonated_service_account/external_account ADC) because openshift-install cannot sign GCS URLs with authorized_user credentials")
	}
	return nil
}

func adcNeedsQuotaProject(adc adcInfo, project string) bool {
	return adc.Type == "authorized_user" && project != "" && adc.QuotaProjectID != project
}

func copyDirFiles(srcDir, dstDir string) error {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(srcDir, entry.Name())) //nolint:gosec
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dstDir, entry.Name()), data, 0o600); err != nil { //nolint:gosec
			return err
		}
	}
	return nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (d *OCPDriver) baseDomain() string {
	baseDomain := d.plan.Ocp.BaseDomain
	// Domains used for the OCP deployment must be
	// pre-configured on the destination cloud. A zone
	// for these domains must exist and it has to be
	// reachable from the internet as `openshift-installer`
	// interacts with the deployed OCP cluster to monitor
	// and complete the deployment.
	//
	// The default `eck-ocp.elastic.dev` subdomain is configured
	// on AWS as an NS record and points to a zone configured in
	// the `elastic-cloud-dev` project on GCP.
	if baseDomain == "" {
		baseDomain = "eck-ocp.elastic.dev"
	}
	return baseDomain
}

func (d *OCPDriver) newBucketManager() (bucket.Manager, error) {
	// Use pre-read VaultManager if credentials were read during setup (avoids Vault token expiry).
	if d.vaultBucketManager != nil {
		return d.vaultBucketManager, nil
	}
	// Should not happen: readBucketCredentials in setup() always caches when FromVault is set.
	if d.plan.Bucket.FromVault {
		return nil, fmt.Errorf("bucket.fromVault is set but credentials were not pre-read during setup")
	}

	// Use GCSManager for dynamic bucket creation
	if err := bucket.ValidateShellArg(d.plan.Ocp.GCloudProject, "GCP project"); err != nil {
		return nil, err
	}
	if d.plan.Bucket.StorageClass != "" {
		if err := bucket.ValidateShellArg(d.plan.Bucket.StorageClass, "storage class"); err != nil {
			return nil, err
		}
	}
	ctx := map[string]any{
		"ClusterName": d.plan.ClusterName,
		"PlanId":      d.plan.Id,
	}
	cfg, err := newBucketConfig(d.plan, ctx, d.plan.Ocp.Region)
	if err != nil {
		return nil, err
	}
	mgr := bucket.NewGCSManager(cfg, d.plan.Ocp.GCloudProject, d.plan.Bucket.StorageClass)
	for name, value := range d.gcloudEnvVars() {
		mgr = mgr.WithVariable(name, value)
	}
	return mgr, nil
}

func (d *OCPDriver) Cleanup(prefix string, olderThan time.Duration) error {
	if err := bucket.ValidateShellArg(prefix, "cluster prefix"); err != nil {
		return err
	}
	// Resolve the project before authenticating: user auth uses it for the ADC quota project
	// and CLOUDSDK_CORE_PROJECT.
	if d.plan.Ocp.GCloudProject == "" {
		gCloudProject, err := vault.Get(d.vaultClient, OCPVaultPath, GKEProjectVaultFieldName)
		if err != nil {
			return err
		}
		d.plan.Ocp.GCloudProject = gCloudProject
	}
	if err := bucket.ValidateShellArg(d.plan.Ocp.GCloudProject, "GCP project"); err != nil {
		return err
	}
	if err := d.authToGCP(); err != nil {
		return err
	}
	sinceDate := time.Now().Add(-olderThan)

	params := d.bucketParams()
	params["Date"] = sinceDate.Format(time.RFC3339)
	params["E2EClusterNamePrefix"] = prefix
	params["Region"] = d.plan.Ocp.Region
	params["GCloudProject"] = d.plan.Ocp.GCloudProject

	zonesCmd := `gcloud compute zones list --verbosity error ` +
		`--filter='region:https://www.googleapis.com/compute/v1/projects/{{.GCloudProject}}/regions/{{.Region}}' ` +
		`--format="value(selfLink.name())"`
	zones, err := d.gcloudCommand(zonesCmd).AsTemplate(params).WithoutStreaming().OutputList()
	if err != nil {
		return err
	}
	params["Zones"] = strings.Join(zones, ",")

	// Discover orphaned infra IDs from multiple GCP resource types.
	// Each source returns infra IDs filtered by the cutoff date.
	fromInstances, err := d.listInfraIDsFromInstances(params)
	if err != nil {
		return err
	}
	fromNetworks, err := d.listInfraIDsFromNetworks(params)
	if err != nil {
		return err
	}
	fromSAs, err := d.listInfraIDsFromServiceAccounts(params)
	if err != nil {
		return err
	}
	fromOIDCBuckets, err := d.listInfraIDsFromOIDCBuckets(prefix, sinceDate)
	if err != nil {
		return err
	}
	oidcInfraIDs := set.Make(fromOIDCBuckets...)

	// Merge all discovered infra IDs, deduplicating.
	allInfraIDs := set.Make(slices.Concat(fromInstances, fromNetworks, fromSAs, fromOIDCBuckets)...)
	if allInfraIDs.Count() == 0 {
		log.Printf("No orphaned OCP clusters found")
		return nil
	}
	infraIDSlice := allInfraIDs.AsSlice()
	log.Printf("Found %d orphaned infra ID(s) to clean up: %v", len(infraIDSlice), infraIDSlice)

	// Map each infra ID back to a cluster name and run destroy.
	// The infra ID is {clusterName}-{5alphanumChars}. We extract the cluster name by matching
	// the full infra ID pattern and capturing everything before the 5-char suffix. Internal OCP
	// component SAs (e.g. eck-e2e-ocp--cloud-crede-lhtvg) are filtered out because the regex
	// requires at least one alphanumeric char between each dash ([a-z0-9]+), rejecting the
	// double dash ("--") present in their names.
	infraIDRE := buildInfraIDRegexp(prefix)
	var deleted, failed, skipped int
	var errs error
	for _, infraID := range infraIDSlice {
		matches := infraIDRE.FindStringSubmatch(infraID)
		if len(matches) < 2 {
			log.Printf("Skipping %s: internal OCP component, will be cleaned up with its parent cluster", infraID)
			skipped++
			continue
		}
		clusterName := matches[1]
		d.plan.ClusterName = clusterName
		d.plan.Ocp.InfraID = infraID
		d.plan.Operation = DeleteAction
		d.runtimeState.CleanupOrphanedCCOCTL = oidcInfraIDs.Has(infraID)
		err = d.Execute()
		d.runtimeState.CleanupOrphanedCCOCTL = false
		if err != nil {
			log.Printf("while deleting cluster %s (infra ID %s): %v", clusterName, infraID, err)
			errs = errors.Join(errs, fmt.Errorf("delete cluster %s (infra ID %s): %w", clusterName, infraID, err))
			failed++
			continue
		}
		deleted++
	}
	log.Printf("Cleanup complete: %d deleted, %d failed, %d skipped", deleted, failed, skipped)
	return errs
}

// listInfraIDsFromInstances returns infra IDs extracted from running GCP instances
// that are older than the cutoff date and match the cluster name prefix.
func (d *OCPDriver) listInfraIDsFromInstances(params map[string]any) ([]string, error) {
	cmd := `gcloud compute instances list --verbosity error ` +
		`--zones={{.Zones}} ` +
		`--filter="name~'^{{.E2EClusterNamePrefix}}-ocp' AND status=RUNNING AND creationTimestamp<='{{.Date}}'" ` +
		`--format="value(name)" ` +
		`| sed -E 's/-(master-[0-9]+|bootstrap|worker-.*)$//' | sort | uniq`
	return d.gcloudCommand(cmd).AsTemplate(params).WithoutStreaming().OutputList()
}

// listInfraIDsFromNetworks returns infra IDs extracted from GCP networks
// that are older than the cutoff date and match the cluster name prefix.
// Networks are created early during OCP installation and deleted last,
// making them a reliable signal for orphaned clusters.
func (d *OCPDriver) listInfraIDsFromNetworks(params map[string]any) ([]string, error) {
	cmd := `gcloud compute networks list --verbosity error ` +
		`--filter="name~'^{{.E2EClusterNamePrefix}}-ocp' AND creationTimestamp<='{{.Date}}'" ` +
		`--format="value(name)" ` +
		`| sed 's/-network$//' | sort | uniq`
	return d.gcloudCommand(cmd).AsTemplate(params).WithoutStreaming().OutputList()
}

// listInfraIDsFromServiceAccounts returns infra IDs extracted from GCP service accounts
// that match the cluster name prefix and have at least one key older than the cutoff date.
// Service accounts don't expose a creation timestamp in the IAM API, so we use the oldest
// key's validAfterTime as a proxy.
func (d *OCPDriver) listInfraIDsFromServiceAccounts(params map[string]any) ([]string, error) {
	// List all service accounts matching the prefix.
	listCmd := `gcloud iam service-accounts list --verbosity error ` +
		`--filter="email~'{{.E2EClusterNamePrefix}}-ocp'" ` +
		`--format="value(email)" ` +
		`--project={{.GCloudProject}}`
	emails, err := d.gcloudCommand(listCmd).AsTemplate(params).WithoutStreaming().OutputList()
	if err != nil {
		return nil, err
	}

	// Multiple SAs share the same infra ID (master, worker, bootstrap). We only need to check
	// keys for one of them since they are all created at the same time.
	seen := set.Make()
	for i, email := range emails {
		matches := ocpServiceAccountRE.FindStringSubmatch(email)
		if len(matches) < 2 {
			log.Printf("warning: could not extract infra ID from service account %s", email)
			continue
		}
		infraID := matches[1]

		if seen.Has(infraID) {
			continue
		}

		log.Printf("Checking keys for service account %s (%d/%d)", email, i+1, len(emails))
		keysCmd := fmt.Sprintf(
			`gcloud iam service-accounts keys list --verbosity error `+
				`--iam-account=%s `+
				`--filter="validAfterTime<='{{.Date}}'" `+
				`--format="value(name)" `+
				`--managed-by=user `+
				`--project={{.GCloudProject}}`,
			email,
		)
		keys, err := d.gcloudCommand(keysCmd).AsTemplate(params).WithoutStreaming().OutputList()
		if err != nil {
			log.Printf("warning: could not list keys for %s: %v", email, err)
			continue
		}
		if len(keys) > 0 {
			seen.Add(infraID)
		}
	}
	return seen.AsSlice(), nil
}

// listInfraIDsFromOIDCBuckets returns infra IDs extracted from ccoctl OIDC GCS buckets
// ({infraID}-oidc) that match the cluster name prefix and are older than the cutoff date.
// Keyless manual-mode clusters have no user-managed service account keys, so this catches
// orphaned Workload Identity resources even after VMs and networks have been deleted.
func (d *OCPDriver) listInfraIDsFromOIDCBuckets(prefix string, cutoff time.Time) ([]string, error) {
	cmd := `gcloud storage buckets list --raw --verbosity error ` +
		`--project={{.GCloudProject}} ` +
		`--format="json(name,timeCreated)"`
	out, err := d.gcloudCommand(cmd).AsTemplate(map[string]any{
		"GCloudProject": d.plan.Ocp.GCloudProject,
	}).StdoutOnly().WithoutStreaming().Output()
	if err != nil {
		return nil, err
	}
	return parseOIDCBucketInfraIDs([]byte(out), prefix, cutoff)
}

func parseOIDCBucketInfraIDs(data []byte, prefix string, cutoff time.Time) ([]string, error) {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil, nil
	}
	var buckets []struct {
		Name        string `json:"name"`
		TimeCreated string `json:"timeCreated"`
	}
	if err := json.Unmarshal([]byte(trimmed), &buckets); err != nil {
		return nil, fmt.Errorf("parsing OIDC bucket list: %w", err)
	}
	namePrefix := prefix + "-ocp"
	seen := set.Make()
	for _, b := range buckets {
		if !strings.HasPrefix(b.Name, namePrefix) || !strings.HasSuffix(b.Name, "-oidc") {
			continue
		}
		if b.TimeCreated == "" {
			continue
		}
		created, err := time.Parse(time.RFC3339Nano, b.TimeCreated)
		if err != nil {
			log.Printf("warning: could not parse timeCreated %q for bucket %s: %v", b.TimeCreated, b.Name, err)
			continue
		}
		if !created.After(cutoff) {
			seen.Add(strings.TrimSuffix(b.Name, "-oidc"))
		}
	}
	return seen.AsSlice(), nil
}

// buildInfraIDRegexp returns a compiled regexp that matches an OCP infra ID and captures
// the cluster name in group 1. The infra ID format is {clusterName}-{5alphanumChars}.
func buildInfraIDRegexp(prefix string) *regexp.Regexp {
	return regexp.MustCompile(`^(` + regexp.QuoteMeta(prefix) + `-ocp-[a-z0-9]+(?:-[a-z0-9]+)*)-[a-z0-9]{5}$`)
}

// ocpMetadata is the minimal metadata.json structure required by openshift-install destroy.
type ocpMetadata struct {
	ClusterName string `json:"clusterName"`
	// ClusterID is a UUID assigned during creation. It is only used for telemetry, not for
	// resource lookup, so it is left empty in synthetic metadata. The field is kept (without
	// omitempty) to match the schema that openshift-install expects.
	ClusterID string       `json:"clusterID"`
	InfraID   string       `json:"infraID"`
	GCP       *gcpMetadata `json:"gcp,omitempty"`
}

type gcpMetadata struct {
	Region    string `json:"region"`
	ProjectID string `json:"projectID"`
}

// writeMetadataJSON creates a synthetic metadata.json in the cluster state directory
// so that openshift-install destroy can locate and delete GCP resources by infra ID,
// even when the original installer state is missing from the GCS bucket.
func (d *OCPDriver) writeMetadataJSON() error {
	// Only remove a stale ccoctl-name belonging to a different cluster (e.g. an earlier Cleanup iteration).
	// Preserve a marker matching d.plan.Ocp.InfraID so manual-mode resources for this cluster are still cleaned up.
	existingID, exists, err := d.readCCOCTLName()
	if err != nil {
		return err
	}
	if exists && existingID != d.plan.Ocp.InfraID {
		if err := removeClusterStateEntries(d.runtimeState.ClusterStateDir, ocpCCOCTLNameFilename); err != nil {
			return err
		}
	}
	meta := ocpMetadata{
		ClusterName: d.plan.ClusterName,
		InfraID:     d.plan.Ocp.InfraID,
		GCP: &gcpMetadata{
			Region:    d.plan.Ocp.Region,
			ProjectID: d.plan.Ocp.GCloudProject,
		},
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("while marshalling metadata.json: %w", err)
	}
	metadataPath := filepath.Join(d.runtimeState.ClusterStateDir, "metadata.json")
	log.Printf("Writing synthetic metadata.json for infra ID %s to %s", d.plan.Ocp.InfraID, metadataPath)
	return os.WriteFile(metadataPath, data, 0o600)
}
