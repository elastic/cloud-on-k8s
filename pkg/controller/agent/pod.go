// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package agent

import (
	"context"
	"errors"
	"fmt"
	"hash"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode"

	pkgerrors "github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"

	agentv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/agent/v1alpha1"
	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/association"
	commonassociation "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/association"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/container"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/defaults"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/events"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/labels"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/tracing"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/volume"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/maps"
)

const (
	CAFileName = "ca.crt"

	// ContainerName is an alias for agentv1alpha1.AgentContainerName for backward compatibility
	// within the controller package; prefer the apis-level constant for new code.
	ContainerName = agentv1alpha1.AgentContainerName

	ConfigVolumeName = "config"
	ConfigMountPath  = "/etc/agent"
	// ConfigFileName is the name of config file projected into the agent pods.
	ConfigFileName = "elastic-agent.yml"
	// ConfigRefFileName is the name of the config file as documented in the ECK docs that users should use when relying on config refs.
	ConfigRefFileName = "agent.yml"

	FleetCertsVolumeName = "fleet-certs"
	FleetCertsMountPath  = "/usr/share/fleet-server/config/http-certs"

	DataVolumeName            = "agent-data"
	DataMountHostPathTemplate = "/var/lib/elastic-agent/%s/%s/state"
	DataMountPath             = "/usr/share/elastic-agent/state" // available since 7.13 functional since 7.15 without effect before that

	// ConfigHashAnnotationName is an annotation used to store the Agent config hash.
	ConfigHashAnnotationName = "agent.k8s.elastic.co/config-hash"

	// FleetOutputsAnnotationName is an annotation of the config Secret used to store the Fleet outputs looked up at a
	// revision of the agent policy.
	FleetOutputsAnnotationName = "agent.k8s.elastic.co/fleet-outputs"

	// VersionLabelName is a label used to track the version of a Agent Pod.
	VersionLabelName = "agent.k8s.elastic.co/version"

	// Below are the names of environment variables used to configure Elastic Agent to Fleet connection in Fleet mode.
	FleetEnroll             = "FLEET_ENROLL"
	FleetEnrollmentToken    = "FLEET_ENROLLMENT_TOKEN"
	FleetCA                 = "FLEET_CA"
	FleetURL                = "FLEET_URL"
	FleetInsecure           = "FLEET_INSECURE"
	FleetServerInsecureHTTP = "FLEET_SERVER_INSECURE_HTTP"
	// FleetServerHost is the environment variable defining the binding host for Fleet Server HTTP.
	FleetServerHost = "FLEET_SERVER_HOST"
	// FleetServerPortEnv is the environment variable defining the binding port for Fleet Server HTTP.
	// *note* that the trailing 'Env' is required as 'FleetServerPort' is previously declared as int32.
	FleetServerPortEnv = "FLEET_SERVER_PORT"

	// ElasticAgentCert and ElasticAgentCertKey configure the client certificate
	// that Elastic Agent presents to Fleet Server during enrollment and check-ins.
	// For Fleet Servers they configure the certificate the internal agent presents to its own listener.
	ElasticAgentCert    = "ELASTIC_AGENT_CERT"
	ElasticAgentCertKey = "ELASTIC_AGENT_CERT_KEY"

	// Below are the names of environment variables used to configure Fleet Server and its connection to Elasticsearch
	// in Fleet mode.
	FleetServerEnable                = "FLEET_SERVER_ENABLE"
	FleetServerCert                  = "FLEET_SERVER_CERT"
	FleetServerCertKey               = "FLEET_SERVER_CERT_KEY"
	FleetServerElasticsearchHost     = "FLEET_SERVER_ELASTICSEARCH_HOST"
	FleetServerElasticsearchUsername = "FLEET_SERVER_ELASTICSEARCH_USERNAME"
	FleetServerElasticsearchPassword = "FLEET_SERVER_ELASTICSEARCH_PASSWORD" //nolint:gosec
	FleetServerElasticsearchCA       = "FLEET_SERVER_ELASTICSEARCH_CA"
	FleetServerESCert                = "FLEET_SERVER_ES_CERT"
	FleetServerESCertKey             = "FLEET_SERVER_ES_CERT_KEY"
	FleetServerPolicyID              = "FLEET_SERVER_POLICY_ID"
	FleetServerServiceToken          = "FLEET_SERVER_SERVICE_TOKEN" //nolint:gosec

	// FleetServerClientAuth configures Fleet Server to require client certificates from connecting agents.
	FleetServerClientAuth         = "FLEET_SERVER_CLIENT_AUTH"
	FleetServerClientAuthRequired = "required"

	// FleetManagedAgentClientCertDir is the stable mount path for client certificates inside
	// fleet-managed Agent pods. Also used by the Kibana controller when injecting ssl paths into fleet outputs.
	// This is a flat path (no namespace/name components) because Fleet Server is constrained to a single
	// ES output, and the Kibana controller injects this path into fleet outputs without knowing the ES
	// namespace/name at that point.
	FleetManagedAgentClientCertDir = "/mnt/elastic-internal/elasticsearch-association/client-certs"

	// FleetServerClientTrustBundleVolumeName is the volume name for the Fleet Server client certificate trust bundle.
	FleetServerClientTrustBundleVolumeName = "fleet-server-client-trust-bundle"
	// FleetServerClientTrustBundleMountPath is the mount path for the client certificate trust bundle inside Fleet Server pods.
	FleetServerClientTrustBundleMountPath = "/mnt/elastic-internal/fleet-server/client-trust-bundle"

	// FleetServerInternalClientCertVolumeName is the volume name for the operator internal client certificate.
	FleetServerInternalClientCertVolumeName = "fleet-server-internal-client-cert"
	// FleetServerInternalClientCertMountPath is the mount path for the operator internal client certificate inside Fleet Server pods.
	FleetServerInternalClientCertMountPath = "/mnt/elastic-internal/fleet-server/internal-client-cert"

	ubiSharedCAPath    = "/etc/pki/ca-trust/source/anchors/"
	ubiUpdateCmd       = "/usr/bin/update-ca-trust"
	debianSharedCAPath = "/usr/local/share/ca-certificates/"
	debianUpdateCmd    = "/usr/sbin/update-ca-certificates"
)

var (
	// TODO: Decrease back to 350Mi once https://github.com/elastic/elastic-agent/issues/4730 is addressed
	defaultResources = corev1.ResourceRequirements{
		Limits: map[corev1.ResourceName]resource.Quantity{
			corev1.ResourceMemory: resource.MustParse("400Mi"),
			corev1.ResourceCPU:    resource.MustParse("200m"),
		},
		Requests: map[corev1.ResourceName]resource.Quantity{
			corev1.ResourceMemory: resource.MustParse("400Mi"),
			corev1.ResourceCPU:    resource.MustParse("200m"),
		},
	}

	// DefaultFleetMemoryLimits are the default memory limits applied to the Agent container in fleet mode,
	// including when it runs Fleet Server.
	DefaultFleetMemoryLimits = resource.MustParse("1Gi")

	// defaultFleetResources defines default resources to use in case fleet mode is enabled.
	// System+Kubernetes integrations takes Elastic Agent to 70%, Fleet Server to 60% memory
	// usage of the below as of 7.14.0.
	defaultFleetResources = corev1.ResourceRequirements{
		Limits: map[corev1.ResourceName]resource.Quantity{
			corev1.ResourceMemory: DefaultFleetMemoryLimits,
			corev1.ResourceCPU:    resource.MustParse("200m"),
		},
		Requests: map[corev1.ResourceName]resource.Quantity{
			corev1.ResourceMemory: DefaultFleetMemoryLimits,
			corev1.ResourceCPU:    resource.MustParse("200m"),
		},
	}

	secretEnvVarNames = map[string]struct{}{
		FleetEnrollmentToken:             {},
		FleetServerElasticsearchUsername: {},
		FleetServerElasticsearchPassword: {},
		FleetServerServiceToken:          {},
	}
)

// fleetPodParams holds the inputs of the Pod template that only matter in Fleet mode.
type fleetPodParams struct {
	certs *certificates.CertificatesSecret
	token EnrollmentAPIKey
	// esAssociation is the association to Elasticsearch, through the Fleet Server for a fleet-managed Agent.
	esAssociation commonv1.Association
	// esCASecretName and esClientCertSecretName are the Secrets of the transitive Elasticsearch CA and client
	// certificate of a fleet-managed Agent, if any.
	esCASecretName         string
	esClientCertSecretName string
	// clientAuthRequired is true when the Fleet Server requires client authentication.
	clientAuthRequired bool
}

func buildPodTemplate(params Params, configHash uint32, fleet fleetPodParams) (corev1.PodTemplateSpec, error) {
	defer tracing.Span(&params.Context)()
	spec := &params.Agent.Spec
	builder := defaults.NewPodTemplateBuilder(params.GetPodTemplate(), ContainerName)
	vols := []volume.VolumeLike{
		// volume with agent configuration file
		volume.NewSecretVolume(
			ConfigSecretName(params.Agent.Name),
			ConfigVolumeName,
			path.Join(ConfigMountPath, ConfigFileName),
			ConfigFileName,
			0444, // need to give public read access here. See https://github.com/elastic/elastic-agent/issues/16644
		),
	}

	// fleet mode requires some special treatment
	if spec.FleetModeEnabled() {
		var err error
		if builder, err = amendBuilderForFleetMode(params, fleet, builder); err != nil {
			return corev1.PodTemplateSpec{}, err
		}
		if params.AgentVersion.GTE(agentv1alpha1.FleetAdvancedConfigMinVersion) {
			// Point agent to static config file mounted from a secret to /etc/agent/elastic-agent.yml for versions that support advanced configuration to be used in addition to the config coming from Fleet.
			builder = builder.WithArgs("-e", "-c", path.Join(ConfigMountPath, ConfigFileName))
		}
	} else if spec.StandaloneModeEnabled() {
		// cleanup secret used in Fleet mode
		if err := cleanupEnvVarsSecret(params); err != nil {
			return corev1.PodTemplateSpec{}, err
		}

		builder = builder.
			WithResourcesAndOverrides(defaultResources, spec.Resources).
			WithEnv(corev1.EnvVar{Name: "STATE_PATH", Value: DataMountPath}).
			// Point agent to static config file mounted from a secret to /etc/agent/elastic-agent.yml
			WithArgs("-e", "-c", path.Join(ConfigMountPath, ConfigFileName))
	}

	// volume with agent data path if version > 7.15 (available since 7.13 but non-functional as agent tries to fork child
	// processes in data path directory and hostPath volumes are always mounted non-exec)
	if params.AgentVersion.GTE(version.MinFor(7, 15, 0)) {
		vols = append(vols, createDataVolume(params))
	}

	// all volumes with CAs of direct associations
	caAssocVols, err := getVolumesFromAssociations(params.Agent.GetAssociations(), spec.FleetModeEnabled())
	if err != nil {
		return corev1.PodTemplateSpec{}, err
	}
	vols = append(vols, caAssocVols...)

	podMeta := params.Meta.Merge(metadata.Metadata{
		Labels:      map[string]string{VersionLabelName: spec.Version},
		Annotations: map[string]string{ConfigHashAnnotationName: fmt.Sprint(configHash)},
	})
	builder = builder.
		WithLabels(podMeta.Labels).
		WithAnnotations(podMeta.Annotations).
		WithDockerImage(spec.Image, container.ImageRepository(container.AgentImageFor(params.AgentVersion), params.AgentVersion)).
		WithAutomountServiceAccountToken().
		WithVolumeLikes(vols...).
		WithEnv(
			corev1.EnvVar{Name: "NODE_NAME", ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{
					FieldPath: "spec.nodeName",
				},
			}},
		)

	return builder.PodTemplate, nil
}

func fleetConfigPath(v version.Version) string {
	if v.LT(agentv1alpha1.FleetAdvancedConfigMinVersion) {
		// default to the in-container config directory for older versions of Elastic Agent
		// that still try to rewrite the config file in Fleet mode during enrollment.
		return "/usr/share/elastic-agent"
	}
	return DataMountPath
}

func amendBuilderForFleetMode(params Params, fleet fleetPodParams, builder *defaults.PodTemplateBuilder) (*defaults.PodTemplateBuilder, error) {
	builder, err := applyRelatedEsAssoc(params.Agent, fleet.esAssociation, fleet.esCASecretName, fleet.esClientCertSecretName, params.certHotReload, builder)
	if err != nil {
		return nil, err
	}

	// ES, Kibana and FleetServer connection info are injected using environment variables
	builder, err = applyEnvVars(params, fleet.token, fleet.certs, builder, fleet.clientAuthRequired)
	if err != nil {
		return nil, err
	}

	if params.Agent.Spec.FleetServerEnabled {
		builder = builder.WithPorts([]corev1.ContainerPort{{Name: params.Agent.Spec.HTTP.Protocol(), ContainerPort: FleetServerPort, Protocol: corev1.ProtocolTCP}})

		// Only add certificate volumes if TLS is enabled.
		if params.Agent.Spec.HTTP.TLS.Enabled() {
			// ECK creates CA and a certificate for Fleet Server to use. This volume contains those.
			builder = builder.WithVolumeLikes(
				volume.NewSecretVolumeWithMountPath(
					fleet.certs.Name,
					FleetCertsVolumeName,
					FleetCertsMountPath,
				))
		}

		// Mount the client certificate trust bundle and operator internal client cert
		// when client authentication is required.
		if fleet.clientAuthRequired {
			trustBundleSecretName := certificates.ClientCertTrustBundleSecretName(Namer, params.Agent.Name)
			internalClientCertSecretName := certificates.OperatorClientCertSecretName(Namer, params.Agent.Name)
			builder = builder.WithVolumeLikes(
				volume.NewSecretVolumeWithMountPath(
					trustBundleSecretName,
					FleetServerClientTrustBundleVolumeName,
					FleetServerClientTrustBundleMountPath,
				),
				volume.NewSecretVolumeWithMountPath(
					internalClientCertSecretName,
					FleetServerInternalClientCertVolumeName,
					FleetServerInternalClientCertMountPath,
				))
		}
	}

	builder = builder.
		WithResourcesAndOverrides(defaultFleetResources, params.Agent.Spec.Resources).
		WithEnv(
			corev1.EnvVar{Name: "STATE_PATH", Value: DataMountPath},
			corev1.EnvVar{Name: "CONFIG_PATH", Value: fleetConfigPath(params.AgentVersion)},
		)

	return builder, nil
}

func applyEnvVars(params Params, fleetToken EnrollmentAPIKey, certs *certificates.CertificatesSecret, builder *defaults.PodTemplateBuilder, clientAuthRequired bool) (*defaults.PodTemplateBuilder, error) {
	fleetModeEnvVars, err := getFleetModeEnvVars(params.Context, params.Agent, params.Client, fleetToken, certs, clientAuthRequired)
	if err != nil {
		return nil, err
	}

	if clientAuthRequired {
		trustBundlePath := path.Join(FleetServerClientTrustBundleMountPath, certificates.ClientCertificatesTrustBundleFileName)
		if !appendClientTrustBundleToUserFleetCA(builder.MainContainer(), trustBundlePath) {
			k8s.EmitEvent(params.EventRecorder, &params.Agent, corev1.EventTypeWarning, events.EventReasonValidation, events.EventActionValidation,
				"FLEET_CA is set via valueFrom in the pod template and cannot be extended with the client certificate trust bundle: "+
					"use spec.http.tls.client.certificateAuthorities instead, or set FLEET_CA as a literal value, so Fleet Server trusts ECK-managed client certificates")
		}
	}

	type tuple struct{ k, v string }
	sortedVars := make([]tuple, 0, len(fleetModeEnvVars))
	for k, v := range fleetModeEnvVars {
		sortedVars = append(sortedVars, tuple{k: k, v: v})
	}
	sort.Slice(sortedVars, func(i, j int) bool {
		return sortedVars[i].k < sortedVars[j].k
	})

	envVarsSecret := corev1.Secret{
		Name:      EnvVarsSecretName(params.Agent.Name),
		Namespace: params.Agent.Namespace,
		Labels:    labels.AddCredentialsLabel(params.Agent.GetIdentityLabels()),
		Data:      map[string][]byte{},
	}
	for _, kv := range sortedVars {
		k, v := kv.k, kv.v
		if _, ok := secretEnvVarNames[k]; !ok {
			builder = builder.WithEnv(corev1.EnvVar{Name: k, Value: v})
			continue
		}

		// Checking if we really provide an env var to the container or it's already specified by the user. This is done
		// to allow for a proper cleanup and to prevent abandoning working credentials (user/pass) in a Secret that is
		// not used by the container.
		var isNew bool
		if builder, isNew = builder.WithNewEnv(corev1.EnvVar{Name: k, ValueFrom: secretSource(params.Agent.Name, k)}); isNew {
			envVarsSecret.Data[k] = []byte(v)
		}
	}

	// cleanup and don't reconcile if there are no env vars provided from a secret
	if len(envVarsSecret.Data) == 0 {
		if err := cleanupEnvVarsSecret(params); err != nil {
			return nil, err
		}
	} else if _, err := reconciler.ReconcileSecret(params.Context, params.Client, envVarsSecret, &params.Agent); err != nil {
		return nil, err
	}

	return builder, nil
}

// appendClientTrustBundleToUserFleetCA appends the client trust bundle path to a user-provided FLEET_CA, which otherwise
// takes precedence over the ECK default and stops Fleet Server from trusting ECK-managed client certificates.
// An empty or whitespace-only FLEET_CA is set to the bundle path alone, same as the ECK default.
// It returns false if FLEET_CA is set via ValueFrom and cannot be extended.
func appendClientTrustBundleToUserFleetCA(c *corev1.Container, bundlePath string) bool {
	// Iterate backwards: with duplicate env var names the kubelet applies the last one.
	for i := len(c.Env) - 1; i >= 0; i-- {
		if c.Env[i].Name != FleetCA {
			continue
		}
		env := &c.Env[i]
		if env.ValueFrom != nil {
			return false
		}
		// Elastic Agent trims whitespace around each entry.
		if slices.ContainsFunc(strings.Split(env.Value, ","), func(ca string) bool {
			return strings.TrimSpace(ca) == bundlePath
		}) {
			return true
		}
		// Drop trailing separators and whitespace to not produce empty entries.
		trimmed := strings.TrimRightFunc(env.Value, func(r rune) bool {
			return r == ',' || unicode.IsSpace(r)
		})
		if trimmed == "" {
			env.Value = bundlePath
		} else {
			env.Value = trimmed + "," + bundlePath
		}
		return true
	}
	return true
}

func getRelatedEsAssoc(params Params) (commonv1.Association, error) {
	var esAssociation commonv1.Association
	//nolint:nestif
	if params.Agent.Spec.FleetServerEnabled {
		// As the reference chain is: Fleet Server ---> Elasticsearch,
		// we just grab the reference to Elasticsearch from the current agent (Fleet Server).
		var err error
		esAssociation, err = association.SingleAssociationOfType(params.Agent.GetAssociations(), commonv1.ElasticsearchAssociationType)
		if err != nil {
			return nil, err
		}
	} else if params.Agent.Spec.FleetServerRef.IsSet() {
		// As the reference chain is: Elastic Agent ---> Fleet Server ---> Elasticsearch,
		// we need first to identify the Fleet Server and then identify its reference to Elasticsearch.
		fsAssociation, err := association.SingleAssociationOfType(params.Agent.GetAssociations(), commonv1.FleetServerAssociationType)
		if err != nil {
			return nil, err
		}

		fsRef := fsAssociation.AssociationRef()
		if fsRef.IsExternal() {
			// the Fleet Server is not managed by ECK, no transitive ES association to get to apply
			return nil, nil
		}

		fs := agentv1alpha1.Agent{}
		if err := params.Client.Get(params.Context, fsRef.NamespacedName(), &fs); err != nil {
			return nil, pkgerrors.Wrap(err, "while fetching associated fleet server")
		}

		esAssociation, err = association.SingleAssociationOfType(fs.GetAssociations(), commonv1.ElasticsearchAssociationType)
		if err != nil {
			return nil, err
		}
	}
	return esAssociation, nil
}

func applyRelatedEsAssoc(agent agentv1alpha1.Agent, esAssociation commonv1.Association, esCASecretName, esClientCertSecretName string, certHotReload bool, builder *defaults.PodTemplateBuilder) (*defaults.PodTemplateBuilder, error) {
	if esAssociation == nil {
		return builder, nil
	}

	assocConf, err := esAssociation.AssociationConf()
	if err != nil {
		return nil, err
	}
	// Mount the Elasticsearch CA for TLS verification. For fleet-managed agents esCASecretName
	// is set to the CA copy reconciled in the agent's namespace (same name for same-namespace
	// deployments, hashed name for cross-namespace). For Fleet Server it falls back to the CA
	// from its own ES association conf.
	caSecret := esCASecretName
	if caSecret == "" && assocConf.CAIsConfigured() {
		caSecret = assocConf.GetCASecretName()
	}
	if caSecret != "" {
		builder = builder.WithVolumeLikes(volume.NewSecretVolumeWithMountPath(
			caSecret,
			fmt.Sprintf("%s-certs", esAssociation.AssociationType()),
			CertificatesDir(esAssociation),
		))

		// If agent is set to run as root, then we will add the Elasticsearch CA to the
		// pod's trusted CA store as both FLEET_CA and ELASTICSEARCH_CA environment variables
		// are not respected by Agent in fleet mode. If we're not running as root, then we'll document the procedure
		// to add the Elasticsearch CA to the Kibana's xpack output configuration pertaining to Fleet.
		//
		// For historic purposes (https://github.com/elastic/beats/pull/26529). Agent didn't respect
		// FLEET_CA until 7.14.0, which is the lowest valid version we support of Agent + Fleet.
		//
		// With certificate hot-reload, the Fleet outputs targeting this Elasticsearch trust the mounted CA file instead:
		// Kibana sets it on the outputs of its config, and ECK overrides it in the Agent config for the other outputs
		// without a CA list or CA fingerprint of their own (see fleetOutputCAOverride).
		if runningAsRoot(agent) && !certHotReload {
			cmd := trustCAScript(path.Join(CertificatesDir(esAssociation), CAFileName))
			builder = builder.WithCommand([]string{"/usr/bin/env", "bash", "-c", cmd})
		}
	}

	// Mount the client certificate for mTLS with Elasticsearch at the same path that
	// Kibana injects into fleet outputs. This covers both fleet-managed agents (where
	// esClientCertSecretName is set) and Fleet Server (where the cert comes from its
	// own ES association conf). Fleet Server needs this because its monitoring output
	// config comes from Fleet/Kibana and uses this flat path.
	clientCertSecret := esClientCertSecretName
	if clientCertSecret == "" && assocConf.ClientCertIsConfigured() {
		clientCertSecret = assocConf.GetClientCertSecretName()
	}
	if clientCertSecret != "" {
		builder = builder.WithVolumeLikes(volume.NewSecretVolumeWithMountPath(
			clientCertSecret,
			fmt.Sprintf("%s-client-certs", esAssociation.AssociationType()),
			FleetManagedAgentClientCertDir,
		))
	}
	return builder, nil
}

func runningAsRoot(agent agentv1alpha1.Agent) bool {
	switch {
	case agent.Spec.DaemonSet != nil:
		return runningContainerAsRoot(agent.Spec.DaemonSet.PodTemplate)
	case agent.Spec.Deployment != nil:
		return runningContainerAsRoot(agent.Spec.Deployment.PodTemplate)
	case agent.Spec.StatefulSet != nil:
		return runningContainerAsRoot(agent.Spec.StatefulSet.PodTemplate)
	default:
		return false
	}
}

func runningContainerAsRoot(podTemplate corev1.PodTemplateSpec) bool {
	if podTemplate.Spec.SecurityContext != nil &&
		podTemplate.Spec.SecurityContext.RunAsUser != nil &&
		*podTemplate.Spec.SecurityContext.RunAsUser == 0 {
		return true
	}
	for _, podContainer := range podTemplate.Spec.Containers {
		if podContainer.SecurityContext != nil && podContainer.SecurityContext.RunAsUser != nil {
			if *podContainer.SecurityContext.RunAsUser == 0 {
				return true
			}
		}
	}
	return false
}

func writeEsAssocToConfigHash(params Params, esAssociation commonv1.Association, configHash hash.Hash) error {
	if esAssociation == nil || params.Agent.Spec.FleetServerEnabled {
		return nil
	}

	// Because of the reference chain (Elastic Agent ---> Fleet Server ---> Elasticsearch), we are going to get
	// notified when CA of Elasticsearch changes as Fleet Server resource will get updated as well. But what we
	// also need to do is to roll Elastic Agent Pods to pick up the update CA. To be able to do that, we are
	// adding Fleet Server associations (which includes Elasticsearch) to config hash attached to Elastic Agent
	// Pods. When certificates are hot-reloaded from disk the Pods are not rolled on CA or client cert changes.
	return commonassociation.WriteAssocsToConfigHash(
		params.Client,
		[]commonv1.Association{esAssociation},
		configHash,
		certHashAssocOptions(params.certHotReload)...,
	)
}

// shouldSkipVolumeMount centralises association-type skip decisions for getVolumesFromAssociations.
// Adding a new association type that needs special-cased volume handling belongs here.
func shouldSkipVolumeMount(assocType commonv1.AssociationType, fleetModeEnabled bool) bool {
	switch assocType {
	case commonv1.KibanaAssociationType:
		// Kibana is operator-only; no cert mount needed in agent pods.
		return true
	case commonv1.ElasticsearchAssociationType:
		// For fleet mode, applyRelatedEsAssoc already mounts both the CA and the client cert
		// (CA as a plain secret volume, client cert at FleetManagedAgentClientCertDir).
		return fleetModeEnabled
	default:
		return false
	}
}

func getVolumesFromAssociations(associations []commonv1.Association, fleetModeEnabled bool) ([]volume.VolumeLike, error) {
	var vols []volume.VolumeLike
	for i, assoc := range associations {
		if shouldSkipVolumeMount(assoc.AssociationType(), fleetModeEnabled) {
			continue
		}
		assocConf, err := assoc.AssociationConf()
		if err != nil {
			return nil, err
		}
		if assocConf.CAIsConfigured() {
			vols = append(vols, volume.NewSecretVolumeWithMountPath(
				assocConf.GetCASecretName(),
				fmt.Sprintf("%s-certs-%d", assoc.AssociationType(), i),
				CertificatesDir(assoc),
			))
		}
		if assocConf.ClientCertIsConfigured() {
			vols = append(vols, volume.NewSecretVolumeWithMountPath(
				assocConf.GetClientCertSecretName(),
				fmt.Sprintf("%s-client-certs-%d", assoc.AssociationType(), i),
				associationClientCertificatesDir(assoc),
			))
		}
	}
	return vols, nil
}

func trustCAScript(caPath string) string {
	return fmt.Sprintf(`#!/usr/bin/env bash
set -e
if [[ -f %[1]s ]]; then
  if [[ -f %[3]s ]]; then
    cp %[1]s %[2]s
    %[3]s
  elif [[ -f %[5]s ]]; then
    cp %[1]s %[4]s
    %[5]s
  fi
fi
/usr/bin/tini -- /usr/local/bin/docker-entrypoint -e "$@"
`, caPath, ubiSharedCAPath, ubiUpdateCmd, debianSharedCAPath, debianUpdateCmd)
}

func createDataVolume(params Params) volume.VolumeLike {
	dataMountHostPath := fmt.Sprintf(DataMountHostPathTemplate, params.Agent.Namespace, params.Agent.Name)

	return volume.NewHostVolume(
		DataVolumeName,
		dataMountHostPath,
		DataMountPath,
		false,
		corev1.HostPathDirectoryOrCreate)
}

func CertificatesDir(association commonv1.Association) string {
	ref := association.AssociationRef()
	return fmt.Sprintf(
		"/mnt/elastic-internal/%s-association/%s/%s/certs",
		association.AssociationType(),
		ref.GetNamespace(),
		ref.NameOrSecretName(),
	)
}

func associationClientCertificatesDir(association commonv1.Association) string {
	ref := association.AssociationRef()
	return fmt.Sprintf(
		"/mnt/elastic-internal/%s-association/%s/%s/client-certs",
		association.AssociationType(),
		ref.GetNamespace(),
		ref.NameOrSecretName(),
	)
}

func getFleetModeEnvVars(
	ctx context.Context,
	agent agentv1alpha1.Agent,
	client k8s.Client,
	fleetToken EnrollmentAPIKey,
	certs *certificates.CertificatesSecret,
	clientAuthRequired bool,
) (map[string]string, error) {
	result := map[string]string{}

	for _, f := range []func(agentv1alpha1.Agent) (map[string]string, error){
		getFleetSetupKibanaEnvVars(fleetToken),
		getFleetSetupFleetEnvVars(client, fleetToken, certs),
		getFleetSetupFleetServerEnvVars(ctx, client, clientAuthRequired),
	} {
		envVars, err := f(agent)
		if err != nil {
			return nil, err
		}
		result = maps.Merge(result, envVars)
	}

	return result, nil
}

func getFleetSetupKibanaEnvVars(fleetToken EnrollmentAPIKey) func(agent agentv1alpha1.Agent) (map[string]string, error) {
	return func(agent agentv1alpha1.Agent) (map[string]string, error) {
		if !agent.Spec.KibanaRef.IsSet() {
			return map[string]string{}, nil
		}

		if fleetToken.isEmpty() {
			return nil, errors.New("fleet enrollment token must not be empty, potential programmer error")
		}

		envVars := map[string]string{
			FleetEnrollmentToken: fleetToken.APIKey,
		}

		return envVars, nil
	}
}

func getFleetSetupFleetEnvVars(client k8s.Client, fleetToken EnrollmentAPIKey, fleetCerts *certificates.CertificatesSecret) func(agent agentv1alpha1.Agent) (map[string]string, error) {
	return func(agent agentv1alpha1.Agent) (map[string]string, error) {
		fleetCfg := map[string]string{}

		if agent.Spec.KibanaRef.IsSet() {
			fleetCfg[FleetEnroll] = "true"
		}

		// Agent in Fleet mode can run as a Fleet Server or as an Elastic Agent that connects to Fleet Server.
		// Both cases are handled below and the presence of FleetServerRef indicates the latter case.
		if agent.Spec.FleetServerEnabled { //nolint:nestif
			fleetURL, err := association.ServiceURL(
				client,
				types.NamespacedName{Namespace: agent.Namespace, Name: HTTPServiceName(agent.Name)},
				agent.Spec.HTTP.Protocol(),
				"",
			)
			if err != nil {
				return nil, err
			}

			fleetCfg[FleetURL] = fleetURL
			if agent.Spec.HTTP.TLS.Enabled() && fleetCerts.HasCA() {
				fleetCfg[FleetCA] = path.Join(FleetCertsMountPath, certificates.CAFileName)
			}
			// Fleet Server needs a policy ID to bootstrap itself unless a policy marked as default is used.
			if agent.Spec.KibanaRef.IsSet() && !fleetToken.isEmpty() {
				fleetCfg[FleetServerPolicyID] = fleetToken.PolicyID
			}
		} else if agent.Spec.FleetServerRef.IsSet() {
			assoc, err := association.SingleAssociationOfType(agent.GetAssociations(), commonv1.FleetServerAssociationType)
			if err != nil {
				return nil, err
			}
			if assoc == nil {
				return fleetCfg, nil
			}
			assocConf, err := assoc.AssociationConf()
			if err != nil {
				return nil, err
			}
			fleetURL := assocConf.GetURL()
			fleetCfg[FleetURL] = fleetURL

			if !strings.HasPrefix(fleetURL, "https://") {
				fleetCfg[FleetInsecure] = "true"
			}

			if assocConf.GetCACertProvided() {
				fleetCfg[FleetCA] = path.Join(CertificatesDir(assoc), CAFileName)
			}

			if assocConf.ClientCertIsConfigured() {
				clientCertDir := associationClientCertificatesDir(assoc)
				fleetCfg[ElasticAgentCert] = path.Join(clientCertDir, certificates.CertFileName)
				fleetCfg[ElasticAgentCertKey] = path.Join(clientCertDir, certificates.KeyFileName)
			}
		}

		return fleetCfg, nil
	}
}

func getFleetSetupFleetServerEnvVars(ctx context.Context, client k8s.Client, clientAuthRequired bool) func(agent agentv1alpha1.Agent) (map[string]string, error) {
	return func(agent agentv1alpha1.Agent) (map[string]string, error) {
		if !agent.Spec.FleetServerEnabled {
			return map[string]string{}, nil
		}

		fleetServerCfg := map[string]string{
			FleetServerEnable: "true",
		}

		if agent.Spec.HTTP.TLS.Enabled() {
			fleetServerCfg[FleetServerCert] = path.Join(FleetCertsMountPath, certificates.CertFileName)
			fleetServerCfg[FleetServerCertKey] = path.Join(FleetCertsMountPath, certificates.KeyFileName)
		} else {
			fleetServerCfg[FleetServerInsecureHTTP] = "true"
			fleetServerCfg[FleetServerHost] = "0.0.0.0"
			fleetServerCfg[FleetServerPortEnv] = fmt.Sprintf("%d", FleetServerPort)
		}

		if clientAuthRequired {
			// FLEET_CA is passed as --certificate-authorities to enrollment, which populates
			// Server.TLS.CAs for client cert verification. Point it to the trust bundle so
			// fleet-server can verify connecting agents' client certificates.
			fleetServerCfg[FleetCA] = path.Join(FleetServerClientTrustBundleMountPath, certificates.ClientCertificatesTrustBundleFileName)
			fleetServerCfg[FleetServerClientAuth] = FleetServerClientAuthRequired
			// Fleet Server's internal agent also needs a client certificate to connect to its own listener.
			fleetServerCfg[ElasticAgentCert] = path.Join(FleetServerInternalClientCertMountPath, certificates.CertFileName)
			fleetServerCfg[ElasticAgentCertKey] = path.Join(FleetServerInternalClientCertMountPath, certificates.KeyFileName)
		}

		esExpected := len(agent.Spec.ElasticsearchRefs) > 0 && agent.Spec.ElasticsearchRefs[0].IsSet()
		if esExpected {
			if err := populateFleetServerESConfig(ctx, agent, client, fleetServerCfg); err != nil {
				return nil, err
			}
		}

		return fleetServerCfg, nil
	}
}

func populateFleetServerESConfig(ctx context.Context, agent agentv1alpha1.Agent, client k8s.Client, fleetServerCfg map[string]string) error {
	esConnectionSettings, esAssocConf, err := extractPodConnectionSettings(ctx, agent, client, commonv1.ElasticsearchAssociationType)
	if err != nil {
		return err
	}

	fleetServerCfg[FleetServerElasticsearchHost] = esConnectionSettings.host

	if esConnectionSettings.credentials.HasServiceAccountToken() {
		fleetServerCfg[FleetServerServiceToken] = esConnectionSettings.credentials.ServiceAccountToken
	} else {
		// NoAuthRequired() (PKI) is unreachable here: Fleet mode rejects PKI at admission and at runtime.
		fleetServerCfg[FleetServerElasticsearchUsername] = esConnectionSettings.credentials.Username
		fleetServerCfg[FleetServerElasticsearchPassword] = esConnectionSettings.credentials.Password
	}

	// don't set ca key if ca is not available
	if esConnectionSettings.caFileName != "" {
		fleetServerCfg[FleetServerElasticsearchCA] = esConnectionSettings.caFileName
	}

	if esAssocConf.ClientCertIsConfigured() {
		// FleetManagedAgentClientCertDir is mounted by applyRelatedEsAssoc; reuse
		// the same path.
		fleetServerCfg[FleetServerESCert] = path.Join(FleetManagedAgentClientCertDir, certificates.CertFileName)
		fleetServerCfg[FleetServerESCertKey] = path.Join(FleetManagedAgentClientCertDir, certificates.KeyFileName)
	}

	return nil
}

func secretSource(name, key string) *corev1.EnvVarSource {
	f := false
	return &corev1.EnvVarSource{
		SecretKeyRef: &corev1.SecretKeySelector{
			Name:     EnvVarsSecretName(name),
			Key:      key,
			Optional: &f,
		},
	}
}

func cleanupEnvVarsSecret(params Params) error {
	return k8s.DeleteSecretIfExists(params.Context, params.Client,
		types.NamespacedName{Name: EnvVarsSecretName(params.Agent.Name), Namespace: params.Agent.Namespace})
}
