// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package runner

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/vault/api"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// fakeVaultClient is an in-memory vault.Client that returns the same data for any path and records the paths read.
type fakeVaultClient struct {
	data  map[string]any
	paths []string
}

func (c *fakeVaultClient) Read(path string) (*api.Secret, error) {
	c.paths = append(c.paths, path)
	return &api.Secret{Data: c.data}, nil
}

func TestOCPDriver_ensurePullSecret(t *testing.T) {
	const pullSecret = `{"auths":{"quay.io":{"auth":"Zm9v"}}}`
	vaultPath := "secret/ci/elastic-cloud-on-k8s/" + OCPVaultPath

	tests := []struct {
		name           string
		planPullSecret string
		vaultData      map[string]any
		want           string
		wantVaultPaths []string
		wantErr        string
	}{
		{
			name:           "pull secret from plan is used without reading vault",
			planPullSecret: pullSecret,
			vaultData:      map[string]any{OCPPullSecretFieldName: "from-vault"},
			want:           pullSecret,
		},
		{
			name:           "pull secret from plan is trimmed",
			planPullSecret: " \t" + pullSecret + "\n\n",
			want:           pullSecret,
		},
		{
			name:           "pull secret is read from vault when not in plan",
			vaultData:      map[string]any{OCPPullSecretFieldName: pullSecret},
			want:           pullSecret,
			wantVaultPaths: []string{vaultPath},
		},
		{
			name:           "pull secret from vault is trimmed",
			vaultData:      map[string]any{OCPPullSecretFieldName: pullSecret + "\n"},
			want:           pullSecret,
			wantVaultPaths: []string{vaultPath},
		},
		{
			name:           "whitespace-only pull secret in plan is replaced by vault",
			planPullSecret: " \n",
			vaultData:      map[string]any{OCPPullSecretFieldName: pullSecret},
			want:           pullSecret,
			wantVaultPaths: []string{vaultPath},
		},
		{
			name:           "error when field is missing in vault",
			vaultData:      map[string]any{"other-field": "value"},
			wantVaultPaths: []string{vaultPath},
			wantErr:        "field " + OCPPullSecretFieldName + " not found at " + vaultPath,
		},
		{
			name:           "error when field in vault is not a string",
			vaultData:      map[string]any{OCPPullSecretFieldName: 42},
			wantVaultPaths: []string{vaultPath},
			wantErr:        "is not a string",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("VAULT_ROOT_PATH", "")
			c := &fakeVaultClient{data: tt.vaultData}
			d := &OCPDriver{
				plan:        Plan{Ocp: &OCPSettings{PullSecret: tt.planPullSecret}},
				vaultClient: c,
			}

			err := d.ensurePullSecret()

			require.Equal(t, tt.wantVaultPaths, c.paths)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.Empty(t, d.plan.Ocp.PullSecret)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, d.plan.Ocp.PullSecret)
		})
	}
}

func Test_buildInfraIDRegexp(t *testing.T) {
	re := buildInfraIDRegexp("eck-e2e")
	tests := []struct {
		name        string
		input       string
		wantMatch   bool
		wantCluster string
	}{
		{
			name:        "standard CI infra ID with build number",
			input:       "eck-e2e-ocp-tfqh-4081-jkj45",
			wantMatch:   true,
			wantCluster: "eck-e2e-ocp-tfqh-4081",
		},
		{
			name:        "smoke test infra ID without build number",
			input:       "eck-e2e-ocp-testsmoke-gf6fg",
			wantMatch:   true,
			wantCluster: "eck-e2e-ocp-testsmoke",
		},
		{
			name:        "simple infra ID",
			input:       "eck-e2e-ocp-ci-ab1c2",
			wantMatch:   true,
			wantCluster: "eck-e2e-ocp-ci",
		},
		{
			name:      "internal OCP component SA (double dash)",
			input:     "eck-e2e-ocp--cloud-crede-lhtvg",
			wantMatch: false,
		},
		{
			name:      "internal OCP component SA (openshift-ingress)",
			input:     "eck-e2e-ocp--openshift-i-tn6nr",
			wantMatch: false,
		},
		{
			name:      "wrong prefix",
			input:     "ocp4-ci-1064-n78l5",
			wantMatch: false,
		},
		{
			name:      "suffix too short",
			input:     "eck-e2e-ocp-ci-ab1",
			wantMatch: false,
		},
		{
			name:      "suffix too long",
			input:     "eck-e2e-ocp-ci-ab1c2d",
			wantMatch: false,
		},
		{
			name:      "uppercase chars in suffix",
			input:     "eck-e2e-ocp-ci-AB1C2",
			wantMatch: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			matches := re.FindStringSubmatch(tt.input)
			if tt.wantMatch && len(matches) < 2 {
				t.Errorf("expected match for %q, got none", tt.input)
			}
			if !tt.wantMatch && len(matches) >= 2 {
				t.Errorf("expected no match for %q, got %v", tt.input, matches)
			}
			if tt.wantMatch && len(matches) >= 2 && matches[1] != tt.wantCluster {
				t.Errorf("cluster name: got %q, want %q", matches[1], tt.wantCluster)
			}
		})
	}
}

func Test_ocpServiceAccountRE(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		wantMatch   bool
		wantInfraID string
	}{
		{
			name:        "master SA",
			input:       "eck-e2e-ocp-tfqh-4081-jkj45-m@elastic-cloud-dev.iam.gserviceaccount.com",
			wantMatch:   true,
			wantInfraID: "eck-e2e-ocp-tfqh-4081-jkj45",
		},
		{
			name:        "worker SA",
			input:       "eck-e2e-ocp-tfqh-4081-jkj45-w@elastic-cloud-dev.iam.gserviceaccount.com",
			wantMatch:   true,
			wantInfraID: "eck-e2e-ocp-tfqh-4081-jkj45",
		},
		{
			name:        "bootstrap SA",
			input:       "eck-e2e-ocp-tfqh-4081-jkj45-b@elastic-cloud-dev.iam.gserviceaccount.com",
			wantMatch:   true,
			wantInfraID: "eck-e2e-ocp-tfqh-4081-jkj45",
		},
		{
			name:        "truncated SA (no role suffix, infra ID >30 chars)",
			input:       "eck-e2e-ocp-tfqh-4081-jkj45@elastic-cloud-dev.iam.gserviceaccount.com",
			wantMatch:   true,
			wantInfraID: "eck-e2e-ocp-tfqh-4081-jkj45",
		},
		{
			// Internal OCP component SAs (e.g. openshift-ingress) are matched by this regex,
			// capturing the full SA name as the "infra ID". They are filtered out downstream
			// by buildInfraIDRegexp, which rejects names containing double dashes.
			name:        "internal component SA (openshift-ingress)",
			input:       "eck-e2e-ocp-tfqh-4081-jkj45-openshift-ingre@elastic-cloud-dev.iam.gserviceaccount.com",
			wantMatch:   true,
			wantInfraID: "eck-e2e-ocp-tfqh-4081-jkj45-openshift-ingre",
		},
		{
			name:      "no @ sign",
			input:     "eck-e2e-ocp-tfqh-4081-jkj45-m",
			wantMatch: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			matches := ocpServiceAccountRE.FindStringSubmatch(tt.input)
			if tt.wantMatch && len(matches) < 2 {
				t.Errorf("expected match for %q, got none", tt.input)
			}
			if !tt.wantMatch && len(matches) >= 2 {
				t.Errorf("expected no match for %q, got %v", tt.input, matches)
			}
			if tt.wantMatch && len(matches) >= 2 && matches[1] != tt.wantInfraID {
				t.Errorf("infra ID: got %q, want %q", matches[1], tt.wantInfraID)
			}
		})
	}
}

func Test_parseReleaseImage(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{
			name: "valid openshift-install version output",
			input: `/openshift-install 5.0.2
built from commit abcdef123456
release image quay.io/openshift-release-dev/ocp-release@sha256:deadbeef
release architecture amd64`,
			want: "quay.io/openshift-release-dev/ocp-release@sha256:deadbeef",
		},
		{
			name:    "missing release image line",
			input:   "no release image here",
			wantErr: true,
		},
		{
			name:    "empty release image value",
			input:   "release image   \n",
			wantErr: true,
		},
		{
			name:    "release image with shell metacharacters",
			input:   "release image quay.io/ocp-release@sha256:abc;touch /tmp/pwned\n",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseReleaseImage(tt.input)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func Test_parseInfraID(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{
			name: "valid infrastructure config",
			input: `apiVersion: config.openshift.io/v1
kind: Infrastructure
metadata:
  name: cluster
status:
  infrastructureName: example-dev-cl-ab12c
`,
			want: "example-dev-cl-ab12c",
		},
		{
			name:    "missing infrastructureName",
			input:   "status: {}",
			wantErr: true,
		},
		{
			name:    "infrastructureName with shell metacharacters",
			input:   "status:\n  infrastructureName: \"dev-ab12c;touch /tmp/pwned\"\n",
			wantErr: true,
		},
		{
			name:    "invalid YAML",
			input:   ":\tinvalid",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseInfraID([]byte(tt.input))
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func Test_readADC(t *testing.T) {
	tests := []struct {
		name    string
		content string
		missing bool
		want    adcInfo
		wantErr bool
	}{
		{
			name:    "missing file",
			missing: true,
			wantErr: true,
		},
		{
			name:    "invalid JSON",
			content: "not-json",
			wantErr: true,
		},
		{
			name:    "valid authorized_user ADC",
			content: `{"type":"authorized_user","quota_project_id":"elastic-cloud-dev"}`,
			want:    adcInfo{Type: "authorized_user", QuotaProjectID: "elastic-cloud-dev"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "adc.json")
			if !tt.missing {
				require.NoError(t, os.WriteFile(p, []byte(tt.content), 0o600))
			}
			got, err := readADC(p)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func Test_adcNeedsQuotaProject(t *testing.T) {
	tests := []struct {
		name    string
		adc     adcInfo
		project string
		want    bool
	}{
		{
			name:    "authorized_user without quota_project_id",
			adc:     adcInfo{Type: "authorized_user"},
			project: "elastic-cloud-dev",
			want:    true,
		},
		{
			name:    "authorized_user with different quota_project_id",
			adc:     adcInfo{Type: "authorized_user", QuotaProjectID: "other-project"},
			project: "elastic-cloud-dev",
			want:    true,
		},
		{
			name:    "authorized_user with matching quota_project_id",
			adc:     adcInfo{Type: "authorized_user", QuotaProjectID: "elastic-cloud-dev"},
			project: "elastic-cloud-dev",
			want:    false,
		},
		{
			name:    "authorized_user with empty project",
			adc:     adcInfo{Type: "authorized_user"},
			project: "",
			want:    false,
		},
		{
			name:    "impersonated_service_account",
			adc:     adcInfo{Type: "impersonated_service_account"},
			project: "elastic-cloud-dev",
			want:    false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, adcNeedsQuotaProject(tt.adc, tt.project))
		})
	}
}

func Test_validateUserGCloudAccount(t *testing.T) {
	tests := []struct {
		name    string
		account string
		wantErr bool
	}{
		{
			name:    "personal user account",
			account: "user@elastic.co",
		},
		{
			name:    "service account rejected",
			account: "k8s-operator-ci@elastic-cloud-dev.iam.gserviceaccount.com",
			wantErr: true,
		},
		{
			name:    "no active account rejected",
			account: "",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateUserGCloudAccount(tt.account)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestOCPDriver_manualCredentials(t *testing.T) {
	tests := []struct {
		name           string
		serviceAccount bool
		wantUserAuth   bool
		wantContains   []string
	}{
		{
			name:           "serviceAccount false uses Manual credentialsMode and user auth",
			serviceAccount: false,
			wantUserAuth:   true,
			wantContains:   []string{"credentialsMode: Manual\n"},
		},
		{
			name:           "serviceAccount true uses Manual credentialsMode and CI WIF auth",
			serviceAccount: true,
			wantUserAuth:   false,
			wantContains:   []string{"credentialsMode: Manual\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &OCPDriver{
				plan: Plan{
					ServiceAccount: tt.serviceAccount,
					ClusterName:    "test-cluster",
					MachineType:    "e2-standard-8",
					Ocp: &OCPSettings{
						GCloudProject: "elastic-cloud-dev",
						Region:        "europe-west1",
						NodeCount:     3,
						PullSecret:    "{}",
					},
				},
			}
			require.Equal(t, tt.wantUserAuth, d.useUserAuth())

			rendered, err := d.renderInstallConfig()
			require.NoError(t, err)
			for _, s := range tt.wantContains {
				require.Contains(t, string(rendered), s)
			}
		})
	}
}

func Test_buildImpersonatedADC(t *testing.T) {
	const sa = "k8s-operator-ocp-dev@elastic-cloud-dev.iam.gserviceaccount.com"
	wantURL := "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/" + sa + ":generateAccessToken"

	tests := []struct {
		name           string
		input          string
		serviceAccount string
		quotaProject   string
		wantSrcType    string
		wantSrcToken   any
		wantSrcQuota   any
		wantErr        bool
	}{
		{
			name:           "wraps authorized_user ADC and keeps its own quota project",
			input:          `{"type":"authorized_user","client_id":"cid","client_secret":"csec","refresh_token":"rt","quota_project_id":"elastic-cloud-dev"}`,
			serviceAccount: sa,
			quotaProject:   "plan-project",
			wantSrcType:    "authorized_user",
			wantSrcToken:   "rt",
			wantSrcQuota:   "elastic-cloud-dev",
		},
		{
			name:           "sets plan quota project on authorized_user ADC without one",
			input:          `{"type":"authorized_user","refresh_token":"rt"}`,
			serviceAccount: sa,
			quotaProject:   "plan-project",
			wantSrcType:    "authorized_user",
			wantSrcToken:   "rt",
			wantSrcQuota:   "plan-project",
		},
		{
			name:           "leaves quota project unset when plan project is empty",
			input:          `{"type":"authorized_user","refresh_token":"rt"}`,
			serviceAccount: sa,
			wantSrcType:    "authorized_user",
			wantSrcToken:   "rt",
			wantSrcQuota:   nil,
		},
		{
			name:           "unwraps existing impersonated_service_account ADC and sets plan quota project",
			input:          `{"type":"impersonated_service_account","service_account_impersonation_url":"old","source_credentials":{"type":"authorized_user","refresh_token":"rt"}}`,
			serviceAccount: sa,
			quotaProject:   "plan-project",
			wantSrcType:    "authorized_user",
			wantSrcToken:   "rt",
			wantSrcQuota:   "plan-project",
		},
		{
			name:           "unwraps impersonated_service_account ADC and carries over outer quota project",
			input:          `{"type":"impersonated_service_account","quota_project_id":"outer-project","source_credentials":{"type":"authorized_user","refresh_token":"rt"}}`,
			serviceAccount: sa,
			quotaProject:   "plan-project",
			wantSrcType:    "authorized_user",
			wantSrcToken:   "rt",
			wantSrcQuota:   "outer-project",
		},
		{
			name:           "unwraps impersonated_service_account ADC and keeps inner quota project",
			input:          `{"type":"impersonated_service_account","quota_project_id":"outer-project","source_credentials":{"type":"authorized_user","refresh_token":"rt","quota_project_id":"inner-project"}}`,
			serviceAccount: sa,
			quotaProject:   "plan-project",
			wantSrcType:    "authorized_user",
			wantSrcToken:   "rt",
			wantSrcQuota:   "inner-project",
		},
		{
			name:           "does not set quota project on non authorized_user source credentials",
			input:          `{"type":"external_account","audience":"aud"}`,
			serviceAccount: sa,
			quotaProject:   "plan-project",
			wantSrcType:    "external_account",
			wantSrcToken:   nil,
			wantSrcQuota:   nil,
		},
		{
			name:           "rejects impersonated_service_account ADC without source_credentials",
			input:          `{"type":"impersonated_service_account","service_account_impersonation_url":"old"}`,
			serviceAccount: sa,
			wantErr:        true,
		},
		{
			name:           "rejects impersonated_service_account ADC with non-object source_credentials",
			input:          `{"type":"impersonated_service_account","source_credentials":"rt"}`,
			serviceAccount: sa,
			wantErr:        true,
		},
		{
			name:           "rejects empty service account",
			input:          `{}`,
			serviceAccount: "",
			wantErr:        true,
		},
		{
			name:           "rejects invalid JSON",
			input:          `not-json`,
			serviceAccount: sa,
			wantErr:        true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := buildImpersonatedADC([]byte(tt.input), tt.serviceAccount, tt.quotaProject)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			var parsed map[string]any
			require.NoError(t, json.Unmarshal(out, &parsed))
			require.Equal(t, "impersonated_service_account", parsed["type"])
			require.Equal(t, wantURL, parsed["service_account_impersonation_url"])
			require.Empty(t, parsed["delegates"])
			src, ok := parsed["source_credentials"].(map[string]any)
			require.True(t, ok)
			require.Equal(t, tt.wantSrcType, src["type"])
			require.Equal(t, tt.wantSrcToken, src["refresh_token"])
			require.Equal(t, tt.wantSrcQuota, src["quota_project_id"])
		})
	}
}

func Test_hostADCPath(t *testing.T) {
	tests := []struct {
		name           string
		home           string
		cloudSDKConfig string
		want           string
	}{
		{
			name: "defaults to HOME/.config/gcloud",
			home: "/tmp/home",
			want: "/tmp/home/.config/gcloud/application_default_credentials.json",
		},
		{
			name:           "honors CLOUDSDK_CONFIG when set",
			home:           "/tmp/home",
			cloudSDKConfig: "/tmp/custom-gcloud",
			want:           "/tmp/custom-gcloud/application_default_credentials.json",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", tt.home)
			t.Setenv("CLOUDSDK_CONFIG", tt.cloudSDKConfig)
			require.Equal(t, tt.want, hostADCPath())
		})
	}
}

func TestOCPDriver_prepareContainerGCPCreds(t *testing.T) {
	const (
		sa      = "k8s-operator-ocp-dev@elastic-cloud-dev.iam.gserviceaccount.com"
		userADC = `{"type":"authorized_user","refresh_token":"rt"}`
	)

	tests := []struct {
		name            string
		plan            Plan
		adcContent      string
		customConfigDir bool
		wantPathPattern string
		wantTempDirs    int
		wantInFile      []string
		wantErr         bool
	}{
		{
			name: "creates and cleans up temporary impersonated ADC in HOME",
			plan: Plan{
				ServiceAccount: false,
				Ocp:            &OCPSettings{ImpersonateServiceAccount: sa},
			},
			adcContent:      userADC,
			wantPathPattern: `^/home/\.eck-gcp-adc-[^/]+/adc\.json$`,
			wantTempDirs:    1,
			wantInFile:      []string{`"impersonated_service_account"`, sa},
		},
		{
			name: "wraps ADC from CLOUDSDK_CONFIG when impersonating",
			plan: Plan{
				ServiceAccount: false,
				Ocp:            &OCPSettings{ImpersonateServiceAccount: sa},
			},
			adcContent:      userADC,
			customConfigDir: true,
			wantPathPattern: `^/home/\.eck-gcp-adc-[^/]+/adc\.json$`,
			wantTempDirs:    1,
			wantInFile:      []string{`"impersonated_service_account"`, sa, `"rt"`},
		},
		{
			name: "uses local ADC path directly when no impersonation SA is set",
			plan: Plan{
				ServiceAccount: false,
				Ocp:            &OCPSettings{},
			},
			wantPathPattern: `^/home/\.config/gcloud/application_default_credentials\.json$`,
			wantTempDirs:    0,
		},
		{
			name: "stages a copy of ADC from CLOUDSDK_CONFIG when no impersonation SA is set",
			plan: Plan{
				ServiceAccount: false,
				Ocp:            &OCPSettings{},
			},
			adcContent:      userADC,
			customConfigDir: true,
			wantPathPattern: `^/home/\.eck-gcp-adc-[^/]+/adc\.json$`,
			wantTempDirs:    1,
			wantInFile:      []string{userADC},
		},
		{
			name: "fails when impersonating and the ADC file is missing",
			plan: Plan{
				ServiceAccount: false,
				Ocp:            &OCPSettings{ImpersonateServiceAccount: sa},
			},
			wantErr: true,
		},
		{
			name: "fails when impersonating and the ADC file is not valid JSON",
			plan: Plan{
				ServiceAccount: false,
				Ocp:            &OCPSettings{ImpersonateServiceAccount: sa},
			},
			adcContent: "not-json",
			wantErr:    true,
		},
		{
			name: "fails when the ADC file in CLOUDSDK_CONFIG is missing",
			plan: Plan{
				ServiceAccount: false,
				Ocp:            &OCPSettings{},
			},
			customConfigDir: true,
			wantErr:         true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("CLOUDSDK_CONFIG", "")
			t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
			if tt.customConfigDir {
				t.Setenv("CLOUDSDK_CONFIG", filepath.Join(t.TempDir(), "gcloud"))
			}
			if tt.adcContent != "" {
				adcPath := hostADCPath()
				require.NoError(t, os.MkdirAll(filepath.Dir(adcPath), 0o700))
				require.NoError(t, os.WriteFile(adcPath, []byte(tt.adcContent), 0o600))
			}

			d := &OCPDriver{plan: tt.plan}
			containerPath, cleanup, err := d.prepareContainerGCPCreds()
			if tt.wantErr {
				require.Error(t, err)
				// A failed call must not leave a temporary ADC directory behind.
				leftover, globErr := filepath.Glob(filepath.Join(home, ".eck-gcp-adc-*"))
				require.NoError(t, globErr)
				require.Empty(t, leftover)
				return
			}
			require.NoError(t, err)
			require.Regexp(t, tt.wantPathPattern, containerPath)

			tempDirs, err := filepath.Glob(filepath.Join(home, ".eck-gcp-adc-*"))
			require.NoError(t, err)
			require.Len(t, tempDirs, tt.wantTempDirs)

			if len(tt.wantInFile) > 0 {
				hostPath := filepath.Join(home, strings.TrimPrefix(containerPath, "/home/"))
				data, err := os.ReadFile(hostPath)
				require.NoError(t, err)
				for _, s := range tt.wantInFile {
					require.Contains(t, string(data), s)
				}
			}

			cleanup()
			remaining, err := filepath.Glob(filepath.Join(home, ".eck-gcp-adc-*"))
			require.NoError(t, err)
			require.Empty(t, remaining)
		})
	}
}

func TestOCPDriver_gcloudEnvVars(t *testing.T) {
	const sa = "k8s-operator-ocp-dev@elastic-cloud-dev.iam.gserviceaccount.com"

	tests := []struct {
		name     string
		plan     Plan
		wantVars map[string]string
	}{
		{
			name: "user auth sets project and impersonation SA",
			plan: Plan{
				ServiceAccount: false,
				Ocp:            &OCPSettings{ImpersonateServiceAccount: sa, GCloudProject: "elastic-cloud-dev"},
			},
			wantVars: map[string]string{
				"CLOUDSDK_CORE_PROJECT":                     "elastic-cloud-dev",
				"CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT": sa,
			},
		},
		{
			name: "user auth without project or impersonation SA sets no variables",
			plan: Plan{
				ServiceAccount: false,
				Ocp:            &OCPSettings{},
			},
			wantVars: map[string]string{},
		},
		{
			name: "service account mode ignores project and impersonation SA",
			plan: Plan{
				ServiceAccount: true,
				Ocp:            &OCPSettings{ImpersonateServiceAccount: sa, GCloudProject: "elastic-cloud-dev"},
			},
			wantVars: map[string]string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &OCPDriver{plan: tt.plan}
			require.Equal(t, tt.wantVars, d.gcloudEnvVars())
		})
	}
}

func Test_validateUserADCCredentials(t *testing.T) {
	const sa = "k8s-operator-ocp-dev@elastic-cloud-dev.iam.gserviceaccount.com"

	tests := []struct {
		name          string
		adc           adcInfo
		impersonateSA string
		wantErr       bool
	}{
		{
			name:    "authorized_user without impersonateSA fails",
			adc:     adcInfo{Type: "authorized_user"},
			wantErr: true,
		},
		{
			name:          "authorized_user with impersonateSA succeeds",
			adc:           adcInfo{Type: "authorized_user"},
			impersonateSA: sa,
		},
		{
			name: "impersonated_service_account ADC without impersonateSA succeeds",
			adc:  adcInfo{Type: "impersonated_service_account"},
		},
		{
			name: "external_account ADC without impersonateSA succeeds",
			adc:  adcInfo{Type: "external_account"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateUserADCCredentials(tt.adc, tt.impersonateSA)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestOCPDriver_clientContainerCmd(t *testing.T) {
	tests := []struct {
		name                  string
		serviceAccount        bool
		credsPath             string
		passGoogleCredentials bool
		args                  string
		wantContains          []string
		wantNotContains       []string
	}{
		{
			name:                  "CI mode omits -u and GOOGLE_CREDENTIALS",
			serviceAccount:        true,
			credsPath:             "/home/.gcp/osServiceAccount.json",
			passGoogleCredentials: false,
			args:                  "/openshift-install create cluster",
			wantContains:          []string{"-e GOOGLE_APPLICATION_CREDENTIALS=/home/.gcp/osServiceAccount.json"},
			wantNotContains:       []string{" -u ", "GOOGLE_CREDENTIALS="},
		},
		{
			name:                  "user auth adds -u and both credential env vars for ccoctl",
			serviceAccount:        false,
			credsPath:             "/home/.eck-gcp-adc-123/adc.json",
			passGoogleCredentials: true,
			args:                  "/ccoctl gcp delete",
			wantContains: []string{
				" -u " + dockerUser(),
				"-e GOOGLE_APPLICATION_CREDENTIALS=/home/.eck-gcp-adc-123/adc.json",
				"-e GOOGLE_CREDENTIALS=/home/.eck-gcp-adc-123/adc.json",
			},
		},
		{
			name:            "empty credsPath omits credential env vars",
			serviceAccount:  false,
			credsPath:       "",
			args:            "/oc adm release extract",
			wantContains:    []string{" -u " + dockerUser()},
			wantNotContains: []string{"GOOGLE_APPLICATION_CREDENTIALS=", "GOOGLE_CREDENTIALS="},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &OCPDriver{
				plan:         Plan{ServiceAccount: tt.serviceAccount},
				runtimeState: runtimeState{ClientImage: "deployer-ocp:5.0.2"},
			}
			got := d.clientContainerCmd(tt.credsPath, tt.passGoogleCredentials, tt.args)
			for _, s := range tt.wantContains {
				require.Contains(t, got, s)
			}
			for _, s := range tt.wantNotContains {
				require.NotContains(t, got, s)
			}
		})
	}
}

func TestOCPDriver_checkNoExistingManualCredentials(t *testing.T) {
	tests := []struct {
		name           string
		existingCCOCTL string
		wantErr        bool
	}{
		{
			name: "fresh state dir allows create",
		},
		{
			name:           "existing ccoctl-name blocks retry until delete is run",
			existingCCOCTL: "example-dev-cl-ab12c\n",
			wantErr:        true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.existingCCOCTL != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ocpCCOCTLNameFilename), []byte(tt.existingCCOCTL), 0o600))
			}
			d := &OCPDriver{runtimeState: runtimeState{ClusterStateDir: dir}}
			err := d.checkNoExistingManualCredentials()
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestOCPDriver_shouldUploadStateAfterPrepareFailure(t *testing.T) {
	tests := []struct {
		name       string
		setupState func(t *testing.T, dir string)
		wantUpload bool
	}{
		{
			name:       "failure before ccoctl-name is recorded does not upload",
			setupState: func(*testing.T, string) {},
			wantUpload: false,
		},
		{
			name: "failure after ccoctl-name is recorded uploads so delete can clean up",
			setupState: func(t *testing.T, dir string) {
				t.Helper()
				require.NoError(t, os.WriteFile(filepath.Join(dir, ocpCCOCTLNameFilename), []byte("example-dev-cl-ab12c"), 0o600))
			},
			wantUpload: true,
		},
		{
			name: "unreadable ccoctl-name uploads to be safe",
			setupState: func(t *testing.T, dir string) {
				t.Helper()
				// A directory in place of the file makes os.ReadFile fail with an error other than ErrNotExist.
				require.NoError(t, os.Mkdir(filepath.Join(dir, ocpCCOCTLNameFilename), 0o700))
			},
			wantUpload: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			tt.setupState(t, dir)
			d := &OCPDriver{runtimeState: runtimeState{ClusterStateDir: dir}}
			require.Equal(t, tt.wantUpload, d.shouldUploadStateAfterPrepareFailure())
		})
	}
}

func TestOCPDriver_deleteManualCredentials_rejectsUnsafeArgs(t *testing.T) {
	tests := []struct {
		name         string
		ccoctlName   string
		project      string
		wantErrMatch string
	}{
		{
			name:         "missing ccoctl-name",
			project:      "elastic-cloud-dev",
			wantErrMatch: "unable to determine infra ID",
		},
		{
			name:         "ccoctl-name with shell metacharacters",
			ccoctlName:   "dev-ab12c;touch /tmp/pwned",
			project:      "elastic-cloud-dev",
			wantErrMatch: "invalid ccoctl-name",
		},
		{
			name:         "project with shell metacharacters",
			ccoctlName:   "dev-ab12c",
			project:      "elastic-cloud-dev $(id)",
			wantErrMatch: "GCP project",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.ccoctlName != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ocpCCOCTLNameFilename), []byte(tt.ccoctlName), 0o600))
			}
			d := &OCPDriver{
				plan:         Plan{ServiceAccount: false, Ocp: &OCPSettings{GCloudProject: tt.project}},
				runtimeState: runtimeState{ClusterStateDir: dir},
			}
			err := d.deleteManualCredentials()
			require.ErrorContains(t, err, tt.wantErrMatch)
		})
	}
}

func Test_planOCPDelete(t *testing.T) {
	tests := []struct {
		name            string
		hasCCOCTLState  bool
		hasMetadataJSON bool
		want            ocpDeletePlan
	}{
		{
			name:            "no ccoctl state with metadata.json runs installer destroy only",
			hasMetadataJSON: true,
			want:            ocpDeletePlan{runInstallerDestroy: true, deleteManualCredentials: false},
		},
		{
			name: "no ccoctl state without metadata.json still attempts installer destroy",
			want: ocpDeletePlan{runInstallerDestroy: true, deleteManualCredentials: false},
		},
		{
			name:            "ccoctl state with metadata.json runs both",
			hasCCOCTLState:  true,
			hasMetadataJSON: true,
			want:            ocpDeletePlan{runInstallerDestroy: true, deleteManualCredentials: true},
		},
		{
			name:            "ccoctl state without metadata.json skips installer destroy",
			hasCCOCTLState:  true,
			hasMetadataJSON: false,
			want:            ocpDeletePlan{runInstallerDestroy: false, deleteManualCredentials: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := planOCPDelete(tt.hasCCOCTLState, tt.hasMetadataJSON)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestOCPDriver_planDelete(t *testing.T) {
	tests := []struct {
		name           string
		createCCOCTL   bool
		createMetadata bool
		wantDeletePlan ocpDeletePlan
	}{
		{
			name:           "detects ccoctl-name without metadata.json",
			createCCOCTL:   true,
			wantDeletePlan: ocpDeletePlan{runInstallerDestroy: false, deleteManualCredentials: true},
		},
		{
			name:           "detects both ccoctl-name and metadata.json",
			createCCOCTL:   true,
			createMetadata: true,
			wantDeletePlan: ocpDeletePlan{runInstallerDestroy: true, deleteManualCredentials: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.createCCOCTL {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ocpCCOCTLNameFilename), []byte("cluster-abcde"), 0o600))
			}
			if tt.createMetadata {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "metadata.json"), []byte(`{}`), 0o600))
			}
			d := &OCPDriver{
				plan:         Plan{ServiceAccount: false, Ocp: &OCPSettings{}},
				runtimeState: runtimeState{ClusterStateDir: dir},
			}
			got, err := d.planDelete()
			require.NoError(t, err)
			require.Equal(t, tt.wantDeletePlan, got)
		})
	}
}

func Test_sanitizeClusterStateDir(t *testing.T) {
	dir := t.TempDir()
	tfvars := filepath.Join(dir, ocpTerraformPlatformVarsFile)
	installState := filepath.Join(dir, ocpInstallStateFile)
	metadata := filepath.Join(dir, "metadata.json")
	require.NoError(t, os.WriteFile(tfvars, []byte(`{"gcp_service_account":"secret"}`), 0o600))
	require.NoError(t, os.WriteFile(installState, []byte(`{
		"*installconfig.ClusterID": {"UUID": "test-uuid", "InfraID": "example-ab12c"},
		"*tfvars.TerraformVariables": {"FileList": [{"Filename": "terraform.platform.auto.tfvars.json", "Data": "c2VjcmV0"}]}
	}`), 0o600))
	require.NoError(t, os.WriteFile(metadata, []byte(`{"infraID":"abc"}`), 0o600))

	require.NoError(t, sanitizeClusterStateDir(dir))
	require.False(t, fileExists(tfvars))
	require.True(t, fileExists(installState))
	require.True(t, fileExists(metadata))

	scrubbedBytes, err := os.ReadFile(installState)
	require.NoError(t, err)
	var scrubbed map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(scrubbedBytes, &scrubbed))
	require.NotContains(t, scrubbed, ocpTerraformVariablesStateKey)
	require.Contains(t, scrubbed, "*installconfig.ClusterID")

	// Idempotent when tfvars is absent and state is already scrubbed.
	require.NoError(t, sanitizeClusterStateDir(dir))

	// Fails safe if state file is corrupt JSON.
	require.NoError(t, os.WriteFile(installState, []byte(`{not-json`), 0o600))
	require.Error(t, sanitizeClusterStateDir(dir))
}

func Test_removeManualCredentialsState(t *testing.T) {
	dir := t.TempDir()
	ccoctlName := filepath.Join(dir, ocpCCOCTLNameFilename)
	credReqsDir := filepath.Join(dir, ocpCredReqsDirName)
	logFile := filepath.Join(dir, ".openshift_install.log")

	require.NoError(t, os.WriteFile(ccoctlName, []byte("example-dev-cl-ab12c"), 0o600))
	require.NoError(t, os.MkdirAll(credReqsDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(credReqsDir, "0000_credreq.yaml"), []byte("kind: CredentialsRequest"), 0o600))
	require.NoError(t, os.WriteFile(logFile, []byte("log"), 0o600))

	require.NoError(t, removeManualCredentialsState(dir))
	require.False(t, fileExists(ccoctlName))
	require.False(t, fileExists(credReqsDir))
	require.True(t, fileExists(logFile))

	d := &OCPDriver{runtimeState: runtimeState{ClusterStateDir: dir}}
	require.NoError(t, d.checkNoExistingManualCredentials())

	// Idempotent when entries are already absent.
	require.NoError(t, removeManualCredentialsState(dir))
}

func Test_checkCCOCTLDeleteOutput(t *testing.T) {
	tests := []struct {
		name      string
		out       string
		wantErr   bool
		errSubstr string
	}{
		{
			name: "clean deletion",
			out: strings.Join([]string{
				`2026/12/09 12:00:00 Credentials loaded from environment variable "GOOGLE_CREDENTIALS"`,
				"2026/12/09 12:00:01 Deleted object keys.json from bucket example-ab12c-oidc",
				"2026/12/09 12:00:02 OIDC bucket example-ab12c-oidc deleted",
				"2026/12/09 12:00:03 IAM service account example-ab12c-openshift-ingress deleted",
				"2026/12/09 12:00:04 Workload identity pool example-ab12c deleted",
			}, "\n"),
			wantErr: false,
		},
		{
			name: "404 not-found errors ignored for idempotent retry",
			out: strings.Join([]string{
				"2026/12/09 12:00:01 Failed to list objects from bucket example-ab12c-oidc: googleapi: Error 404: The specified bucket does not exist., notFound",
				"2026/12/09 12:00:02 Failed to delete the OIDC bucket example-ab12c-oidc: googleapi: Error 404: The specified bucket does not exist., notFound",
				"2026/12/09 12:00:03 Failed to delete workload identity pool example-ab12c: googleapi: Error 404: Requested entity was not found., notFound",
			}, "\n"),
			wantErr: false,
		},
		{
			name:      "403 permission denied fails",
			out:       "2026/12/09 12:00:01 Failed to delete workload identity pool example-ab12c: googleapi: Error 403: Permission denied, forbidden\n",
			wantErr:   true,
			errSubstr: "Error 403",
		},
		{
			name:      "concurrent IAM policy timeout fails",
			out:       "2026/12/09 12:00:01 timed out removing project policy bindings for service account due to concurrent policy changes, please retry\n",
			wantErr:   true,
			errSubstr: "timed out removing project policy bindings",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkCCOCTLDeleteOutput(tt.out)
			if tt.wantErr {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.errSubstr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func Test_copyDirFiles(t *testing.T) {
	tests := []struct {
		name      string
		srcFiles  map[string]string
		srcSubdir bool
		noSrcDir  bool
		wantErr   bool
		wantFiles map[string]string
	}{
		{
			name:      "copies files and creates destination directory",
			srcFiles:  map[string]string{"a.yaml": "a", "b.key": "b"},
			wantFiles: map[string]string{"a.yaml": "a", "b.key": "b"},
		},
		{
			name:      "skips subdirectories",
			srcFiles:  map[string]string{"a.yaml": "a"},
			srcSubdir: true,
			wantFiles: map[string]string{"a.yaml": "a"},
		},
		{
			name:      "empty source directory creates empty destination",
			wantFiles: map[string]string{},
		},
		{
			name:      "missing source directory returns an error and creates nothing",
			noSrcDir:  true,
			wantErr:   true,
			wantFiles: map[string]string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srcDir := filepath.Join(t.TempDir(), "src")
			dstDir := filepath.Join(t.TempDir(), "nested", "dst")
			if !tt.noSrcDir {
				require.NoError(t, os.MkdirAll(srcDir, 0o700))
			}
			for name, content := range tt.srcFiles {
				require.NoError(t, os.WriteFile(filepath.Join(srcDir, name), []byte(content), 0o600))
			}
			if tt.srcSubdir {
				require.NoError(t, os.MkdirAll(filepath.Join(srcDir, "subdir"), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(srcDir, "subdir", "nested.yaml"), []byte("n"), 0o600))
			}

			err := copyDirFiles(srcDir, dstDir)
			require.Equal(t, tt.wantErr, err != nil, "unexpected error: %v", err)

			got := map[string]string{}
			entries, readErr := os.ReadDir(dstDir)
			require.True(t, readErr == nil || os.IsNotExist(readErr), "unexpected error reading dstDir: %v", readErr)
			for _, entry := range entries {
				require.False(t, entry.IsDir(), "unexpected directory %s in dstDir", entry.Name())
				data, err := os.ReadFile(filepath.Join(dstDir, entry.Name()))
				require.NoError(t, err)
				got[entry.Name()] = string(data)
			}
			require.Equal(t, tt.wantFiles, got)
		})
	}
}

func TestOCPDriver_writeMetadataJSON(t *testing.T) {
	tests := []struct {
		name                 string
		existingCCOCTLName   string
		wantCCOCTLNameExists bool
		wantDeletePlan       ocpDeletePlan
	}{
		{
			name:           "fresh state dir",
			wantDeletePlan: ocpDeletePlan{runInstallerDestroy: true, deleteManualCredentials: false},
		},
		{
			name:               "removes stale ccoctl-name left by a previous Cleanup iteration",
			existingCCOCTLName: "other-cluster-zzzzz",
			wantDeletePlan:     ocpDeletePlan{runInstallerDestroy: true, deleteManualCredentials: false},
		},
		{
			name:                 "preserves matching ccoctl-name for the same cluster",
			existingCCOCTLName:   "eck-e2e-ocp-abc-x1y2z",
			wantCCOCTLNameExists: true,
			wantDeletePlan:       ocpDeletePlan{runInstallerDestroy: true, deleteManualCredentials: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.existingCCOCTLName != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ocpCCOCTLNameFilename), []byte(tt.existingCCOCTLName), 0o600))
			}
			d := &OCPDriver{
				plan: Plan{
					ClusterName: "eck-e2e-ocp-abc",
					Ocp: &OCPSettings{
						InfraID:       "eck-e2e-ocp-abc-x1y2z",
						Region:        "europe-west6",
						GCloudProject: "elastic-cloud-dev",
					},
				},
				runtimeState: runtimeState{ClusterStateDir: dir},
			}

			require.NoError(t, d.writeMetadataJSON())

			require.Equal(t, tt.wantCCOCTLNameExists, fileExists(filepath.Join(dir, ocpCCOCTLNameFilename)))
			data, err := os.ReadFile(filepath.Join(dir, "metadata.json"))
			require.NoError(t, err)
			var got ocpMetadata
			require.NoError(t, json.Unmarshal(data, &got))
			require.Equal(t, ocpMetadata{
				ClusterName: "eck-e2e-ocp-abc",
				InfraID:     "eck-e2e-ocp-abc-x1y2z",
				GCP:         &gcpMetadata{Region: "europe-west6", ProjectID: "elastic-cloud-dev"},
			}, got)

			dp, err := d.planDelete()
			require.NoError(t, err)
			require.Equal(t, tt.wantDeletePlan, dp)
		})
	}
}

func TestOCPPlans(t *testing.T) {
	const devSA = "k8s-operator-ocp-dev@elastic-cloud-dev.iam.gserviceaccount.com"

	plansYAML, err := os.ReadFile("../config/plans.yml")
	require.NoError(t, err)

	tests := []struct {
		name                 string
		runConfig            string
		wantServiceAccount   bool
		wantRawImpersonateSA string
		wantUserAuth         bool
		wantImpersonateSA    string
		wantRegion           string
		wantDiagnosticsDir   string
	}{
		{
			name:               "ocp-ci uses Manual mode with CI serviceAccount/WIF auth",
			runConfig:          "id: ocp-ci\n",
			wantServiceAccount: true,
			wantUserAuth:       false,
			wantRegion:         "europe-west6",
		},
		{
			name:                 "ocp-dev defaults to user auth impersonating the dev service account",
			runConfig:            "id: ocp-dev\n",
			wantServiceAccount:   false,
			wantRawImpersonateSA: devSA,
			wantUserAuth:         true,
			wantImpersonateSA:    devSA,
			wantRegion:           "europe-west1",
		},
		{
			name: "ocp-dev impersonateServiceAccount can be overridden",
			runConfig: `id: ocp-dev
overrides:
  ocp:
    impersonateServiceAccount: other@elastic-cloud-dev.iam.gserviceaccount.com
`,
			wantServiceAccount:   false,
			wantRawImpersonateSA: "other@elastic-cloud-dev.iam.gserviceaccount.com",
			wantUserAuth:         true,
			wantImpersonateSA:    "other@elastic-cloud-dev.iam.gserviceaccount.com",
			wantRegion:           "europe-west1",
		},
		{
			name: "ocp-dev serviceAccount override disables user auth and impersonation while keeping manual mode",
			runConfig: `id: ocp-dev
overrides:
  serviceAccount: true
`,
			wantServiceAccount:   true,
			wantRawImpersonateSA: devSA,
			wantUserAuth:         false,
			wantImpersonateSA:    "",
			wantRegion:           "europe-west1",
		},
		{
			name: "ocp-ci serviceAccount override enables user auth without impersonation",
			runConfig: `id: ocp-ci
overrides:
  serviceAccount: false
`,
			wantServiceAccount: false,
			wantUserAuth:       true,
			wantRegion:         "europe-west6",
		},
		{
			name: "ocp-ci diagnosticsDir override enables diagnostics collection",
			runConfig: `id: ocp-ci
overrides:
  ocp:
    diagnosticsDir: ocp-diagnostics
`,
			wantServiceAccount: true,
			wantUserAuth:       false,
			wantRegion:         "europe-west6",
			wantDiagnosticsDir: "ocp-diagnostics",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Parse plans per case: GetPlan merges overrides through the shared *OCPSettings pointer.
			var plans Plans
			require.NoError(t, yaml.Unmarshal(plansYAML, &plans))
			var runConfig RunConfig
			require.NoError(t, yaml.Unmarshal([]byte(tt.runConfig), &runConfig))

			plan, err := GetPlan(plans.Plans, runConfig, "")
			require.NoError(t, err)
			require.Equal(t, OCPDriverID, plan.Provider)
			require.Equal(t, tt.wantServiceAccount, plan.ServiceAccount)
			require.Equal(t, tt.wantRawImpersonateSA, plan.Ocp.ImpersonateServiceAccount)
			require.Equal(t, tt.wantRegion, plan.Ocp.Region)
			require.Equal(t, tt.wantDiagnosticsDir, plan.Ocp.DiagnosticsDir)

			d := &OCPDriver{plan: plan}
			require.Equal(t, tt.wantUserAuth, d.useUserAuth())
			require.Equal(t, tt.wantImpersonateSA, d.impersonateServiceAccount())
		})
	}
}

func TestOCPDriver_prepareContainerGCPCreds_WIF(t *testing.T) {
	wifDir := t.TempDir()
	wifCredsPath := filepath.Join(wifDir, "credentials.json")
	require.NoError(t, os.WriteFile(wifCredsPath, []byte(`{"type":"external_account"}`), 0o600))

	saCredsPath := filepath.Join(wifDir, "sa.json")
	require.NoError(t, os.WriteFile(saCredsPath, []byte(`{"type":"service_account"}`), 0o600))

	tests := []struct {
		name     string
		envVal   string
		wantPath string
		wantErr  string
	}{
		{
			name:     "uses external_account file and ignores ImpersonateServiceAccount",
			envVal:   wifCredsPath,
			wantPath: wifCredsPath,
		},
		{
			name:    "fails when GOOGLE_APPLICATION_CREDENTIALS is unset",
			envVal:  "",
			wantErr: "GOOGLE_APPLICATION_CREDENTIALS must be set",
		},
		{
			name:    "fails when GOOGLE_APPLICATION_CREDENTIALS is not external_account",
			envVal:  saCredsPath,
			wantErr: "expected external_account",
		},
	}

	d := &OCPDriver{
		plan: Plan{
			ServiceAccount: true,
			Ocp: &OCPSettings{
				GCloudProject:             "elastic-cloud-dev",
				ImpersonateServiceAccount: "k8s-operator-ocp-dev@elastic-cloud-dev.iam.gserviceaccount.com",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", tt.envVal)

			credsPath, cleanup, err := d.prepareContainerGCPCreds()
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			defer cleanup()
			require.Equal(t, tt.wantPath, credsPath)

			tempDirs, err := filepath.Glob(filepath.Join(home, ".eck-gcp-adc-*"))
			require.NoError(t, err)
			require.Empty(t, tempDirs)
		})
	}
}

func TestParseOIDCBucketInfraIDs(t *testing.T) {
	cutoff := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		data    string
		prefix  string
		want    []string
		wantErr bool
	}{
		{
			name:   "empty output returns nil",
			data:   "   \n",
			prefix: "eck-e2e",
			want:   nil,
		},
		{
			name:   "empty json array returns nil",
			data:   "[]",
			prefix: "eck-e2e",
			want:   nil,
		},
		{
			name: "filters by prefix, -oidc suffix, and cutoff timestamp",
			data: `[
				{"name": "eck-e2e-ocp-4-22-abc12-oidc", "timeCreated": "2026-12-10T10:00:00.000Z"},
				{"name": "eck-e2e-ocp-5-0-def34-oidc", "timeCreated": "2026-12-10T12:00:00Z"},
				{"name": "eck-e2e-ocp-fresh-ghi56-oidc", "timeCreated": "2026-12-10T13:00:00Z"},
				{"name": "eck-e2e-ocp-badtime-stu12-oidc", "timeCreated": "not-a-timestamp"},
				{"name": "eck-e2e-ocp-notime-vwx34-oidc"},
				{"name": "eck-deployer-ocp", "timeCreated": "2025-01-01T00:00:00Z"},
				{"name": "other-ocp-4-22-jkl78-oidc", "timeCreated": "2026-12-10T01:00:00Z"},
				{"name": "eck-e2e-ocp-4-22-mno90", "timeCreated": "2026-12-10T01:00:00Z"}
			]`,
			prefix: "eck-e2e",
			want:   []string{"eck-e2e-ocp-4-22-abc12", "eck-e2e-ocp-5-0-def34"},
		},
		{
			name:   "skips entry with malformed timeCreated",
			data:   `[{"name": "eck-e2e-ocp-4-22-abc12-oidc", "timeCreated": "not-a-timestamp"}]`,
			prefix: "eck-e2e",
			want:   nil,
		},
		{
			name:   "skips entry with missing timeCreated",
			data:   `[{"name": "eck-e2e-ocp-4-22-abc12-oidc"}]`,
			prefix: "eck-e2e",
			want:   nil,
		},
		{
			name:   "skips bucket newer than cutoff",
			data:   `[{"name": "eck-e2e-ocp-4-22-abc12-oidc", "timeCreated": "2026-12-10T12:00:01Z"}]`,
			prefix: "eck-e2e",
			want:   nil,
		},
		{
			name:   "skips bucket with prefix mismatch",
			data:   `[{"name": "other-ocp-4-22-abc12-oidc", "timeCreated": "2026-12-10T01:00:00Z"}]`,
			prefix: "eck-e2e",
			want:   nil,
		},
		{
			name:   "skips bucket matching prefix and -oidc without -ocp",
			data:   `[{"name": "eck-e2e-gke-4-22-abc12-oidc", "timeCreated": "2026-12-10T01:00:00Z"}]`,
			prefix: "eck-e2e",
			want:   nil,
		},
		{
			name:   "skips -ocp bucket without -oidc suffix",
			data:   `[{"name": "eck-e2e-ocp-4-22-abc12", "timeCreated": "2026-12-10T01:00:00Z"}]`,
			prefix: "eck-e2e",
			want:   nil,
		},
		{
			name:    "invalid json returns error",
			data:    "not-json",
			prefix:  "eck-e2e",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseOIDCBucketInfraIDs([]byte(tt.data), tt.prefix, cutoff)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.ElementsMatch(t, tt.want, got)
		})
	}
}

func TestOCPDriver_planDelete_CleanupOrphanedCCOCTL(t *testing.T) {
	tests := []struct {
		name                  string
		hasMetadata           bool
		cleanupOrphanedCCOCTL bool
		wantRunDestroy        bool
		wantDeleteManualCreds bool
	}{
		{
			name:                  "orphan cleanup schedules ccoctl delete even without ccoctl-name",
			hasMetadata:           true,
			cleanupOrphanedCCOCTL: true,
			wantRunDestroy:        true,
			wantDeleteManualCreds: true,
		},
		{
			name:                  "normal delete skips ccoctl delete when ccoctl-name is absent",
			hasMetadata:           true,
			cleanupOrphanedCCOCTL: false,
			wantRunDestroy:        true,
			wantDeleteManualCreds: false,
		},
		{
			name:                  "orphan cleanup without metadata still schedules ccoctl delete",
			hasMetadata:           false,
			cleanupOrphanedCCOCTL: true,
			wantRunDestroy:        false,
			wantDeleteManualCreds: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateDir := t.TempDir()
			if tt.hasMetadata {
				require.NoError(t, os.WriteFile(filepath.Join(stateDir, "metadata.json"), []byte(`{}`), 0o600))
			}

			d := &OCPDriver{
				runtimeState: runtimeState{
					ClusterStateDir:       stateDir,
					CleanupOrphanedCCOCTL: tt.cleanupOrphanedCCOCTL,
				},
			}
			dp, err := d.planDelete()
			require.NoError(t, err)
			require.Equal(t, tt.wantRunDestroy, dp.runInstallerDestroy)
			require.Equal(t, tt.wantDeleteManualCreds, dp.deleteManualCredentials)
		})
	}
}

func TestOCPDriver_resolveCCOCTLDeleteInfraID(t *testing.T) {
	tests := []struct {
		name           string
		ccoctlFile     string
		planInfraID    string
		orphanCleanup  bool
		wantInfraID    string
		wantErrContain string
	}{
		{
			name:        "reads infra ID from ccoctl-name file",
			ccoctlFile:  "eck-e2e-ocp-abc12\n",
			wantInfraID: "eck-e2e-ocp-abc12",
		},
		{
			name:          "falls back to plan InfraID during orphan cleanup when ccoctl-name is missing",
			planInfraID:   "eck-e2e-ocp-def34",
			orphanCleanup: true,
			wantInfraID:   "eck-e2e-ocp-def34",
		},
		{
			name:          "prefers ccoctl-name over plan InfraID during orphan cleanup",
			ccoctlFile:    "eck-e2e-ocp-fromfile",
			planInfraID:   "eck-e2e-ocp-fromplan",
			orphanCleanup: true,
			wantInfraID:   "eck-e2e-ocp-fromfile",
		},
		{
			name:           "fails when ccoctl-name is missing outside orphan cleanup",
			planInfraID:    "eck-e2e-ocp-def34",
			orphanCleanup:  false,
			wantErrContain: "missing or empty",
		},
		{
			name:           "rejects invalid fallback infra ID",
			planInfraID:    "bad;rm -rf /",
			orphanCleanup:  true,
			wantErrContain: "invalid ccoctl-name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateDir := t.TempDir()
			if tt.ccoctlFile != "" {
				require.NoError(t, os.WriteFile(filepath.Join(stateDir, ocpCCOCTLNameFilename), []byte(tt.ccoctlFile), 0o600))
			}
			d := &OCPDriver{
				plan: Plan{Ocp: &OCPSettings{InfraID: tt.planInfraID}},
				runtimeState: runtimeState{
					ClusterStateDir:       stateDir,
					CleanupOrphanedCCOCTL: tt.orphanCleanup,
				},
			}
			got, err := d.resolveCCOCTLDeleteInfraID()
			if tt.wantErrContain != "" {
				require.ErrorContains(t, err, tt.wantErrContain)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantInfraID, got)
		})
	}
}

func TestOCPDriver_prepareCredReqsContainerDir(t *testing.T) {
	tests := []struct {
		name              string
		stateDirName      string
		createCredReqsDir bool
		wantPathPattern   string
		wantTempDirsCount int
	}{
		{
			name:              "uses existing credreqs directory when present",
			stateDirName:      "eck-e2e-ocp-state",
			createCredReqsDir: true,
			wantPathPattern:   `^/home/eck-e2e-ocp-state/` + ocpCredReqsDirName + `$`,
			wantTempDirsCount: 0,
		},
		{
			name:              "creates and cleans up empty temp directory when credreqs is missing",
			stateDirName:      "eck-e2e-ocp-orphan",
			createCredReqsDir: false,
			wantPathPattern:   `^/home/\.eck-empty-credreqs-[^/]+$`,
			wantTempDirsCount: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			stateDir := filepath.Join(home, tt.stateDirName)
			require.NoError(t, os.MkdirAll(stateDir, 0o700))

			credReqsDir := filepath.Join(stateDir, ocpCredReqsDirName)
			if tt.createCredReqsDir {
				require.NoError(t, os.MkdirAll(credReqsDir, 0o700))
			}

			d := &OCPDriver{runtimeState: runtimeState{ClusterStateDir: stateDir}}
			containerDir, cleanup, err := d.prepareCredReqsContainerDir("eck-e2e-ocp-abc12")
			require.NoError(t, err)
			require.Regexp(t, tt.wantPathPattern, containerDir)

			tempDirs, err := filepath.Glob(filepath.Join(home, ".eck-empty-credreqs-*"))
			require.NoError(t, err)
			require.Len(t, tempDirs, tt.wantTempDirsCount)
			for _, td := range tempDirs {
				entries, readErr := os.ReadDir(td)
				require.NoError(t, readErr)
				require.Empty(t, entries)
			}

			cleanup()
			remaining, err := filepath.Glob(filepath.Join(home, ".eck-empty-credreqs-*"))
			require.NoError(t, err)
			require.Empty(t, remaining)
			if tt.createCredReqsDir {
				require.DirExists(t, credReqsDir)
			}
		})
	}
}

func TestOCPDriver_Cleanup_validatesPrefix(t *testing.T) {
	tests := []struct {
		name           string
		prefix         string
		wantErrContain string
	}{
		{
			name:           "empty prefix rejected",
			prefix:         "",
			wantErrContain: "cluster prefix must not be empty",
		},
		{
			name:           "whitespace prefix rejected",
			prefix:         "   ",
			wantErrContain: "invalid characters",
		},
		{
			name:           "shell metacharacters rejected",
			prefix:         "eck-e2e;rm -rf /",
			wantErrContain: "invalid characters",
		},
	}

	d := &OCPDriver{
		plan: Plan{Ocp: &OCPSettings{GCloudProject: "elastic-cloud-dev"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.ErrorContains(t, d.Cleanup(tt.prefix, 24*time.Hour), tt.wantErrContain)
		})
	}
}

func Test_runCCOCTLWithRetry(t *testing.T) {
	const conflictOut = "2026/12/22 21:50:28 Failed to create IAM service accounts: Failed while processing each CredentialsRequest: " +
		"Failed to add predefined roles for IAM service account example-ab12c-openshift-ingress-gcp: error setting project policy: " +
		"googleapi: Error 409: There were concurrent policy changes. Please retry the whole read-modify-write with exponential backoff."
	const deniedOut = "2026/12/22 21:50:28 Failed to create workload identity pool: googleapi: Error 403: Permission denied"
	errExit := errors.New("exit status 1")
	errDenied := errors.New("exit status 1: permission denied")

	type result struct {
		out string
		err error
	}
	tests := []struct {
		name         string
		results      []result
		wantErr      error
		wantAttempts int
	}{
		{
			name:         "success on first attempt",
			results:      []result{{out: "ok"}},
			wantAttempts: 1,
		},
		{
			name:         "retries concurrent policy changes until success",
			results:      []result{{out: conflictOut, err: errExit}, {out: conflictOut, err: errExit}, {out: "ok"}},
			wantAttempts: 3,
		},
		{
			name:         "does not retry other errors",
			results:      []result{{out: deniedOut, err: errDenied}},
			wantErr:      errDenied,
			wantAttempts: 1,
		},
		{
			name:         "returns a different error that follows a retry",
			results:      []result{{out: conflictOut, err: errExit}, {out: deniedOut, err: errDenied}},
			wantErr:      errDenied,
			wantAttempts: 2,
		},
		{
			name:         "gives up after max attempts",
			results:      slices.Repeat([]result{{out: conflictOut, err: errExit}}, ccoctlMaxAttempts),
			wantErr:      errExit,
			wantAttempts: ccoctlMaxAttempts,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			attempts := 0
			var sleeps []time.Duration
			run := func() (string, error) {
				require.Less(t, attempts, len(tt.results), "unexpected ccoctl run")
				r := tt.results[attempts]
				attempts++
				return r.out, r.err
			}
			err := runCCOCTLWithRetry("ccoctl gcp create-all", run, func(d time.Duration) { sleeps = append(sleeps, d) })
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tt.wantAttempts, attempts)
			require.Len(t, sleeps, tt.wantAttempts-1)
			// The wait after attempt i+1 is in [base, 2*base) for base = ccoctlRetryBaseDelay << i, up to the cap.
			for i, d := range sleeps {
				base := min(ccoctlRetryBaseDelay<<i, ccoctlRetryMaxBackoff)
				require.GreaterOrEqual(t, d, base, "wait after attempt %d", i+1)
				require.Less(t, d, 2*base, "wait after attempt %d", i+1)
			}
		})
	}
}

func Test_isCCOCTLConcurrentPolicyChange(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want bool
	}{
		{
			name: "ccoctl 4.22.x project IAM policy conflict",
			out: "2026/12/22 21:50:27 Existing IAM custom role elastic-cloud-dev-openshift-ingress-gcp found, updating permissions\n" +
				"2026/12/22 21:50:28 Failed to create IAM service accounts: Failed while processing each CredentialsRequest: " +
				"Failed to add predefined roles for IAM service account example-ab12c-openshift-ingress-gcp: error setting project policy: " +
				"googleapi: Error 409: There were concurrent policy changes. Please retry the whole read-modify-write with exponential backoff.\n",
			want: true,
		},
		{
			name: "ccoctl 4.22.x project IAM policy conflict during delete",
			out: "2026/12/21 21:53:42 Failed to remove project policy bindings for service account: error updating policy: " +
				"error setting project policy: googleapi: Error 409: There were concurrent policy changes. Please retry the whole read-modify-write with exponential backoff.\n",
			want: true,
		},
		{
			name: "ccoctl 5.x delete timeout after its own retries",
			out:  "2026/12/21 21:55:00 timed out removing project policy bindings for service account due to concurrent policy changes, please retry\n",
			want: true,
		},
		{
			name: "ccoctl 5.x timeout after its own retries",
			out:  "2026/12/22 21:55:00 Timed out adding predefined roles to IAM service account due to concurrent policy changes, please retry\n",
			want: true,
		},
		{
			name: "match is case insensitive",
			out:  "ERROR SETTING PROJECT POLICY: googleapi: Error 409: There Were Concurrent Policy Changes.",
			want: true,
		},
		{
			// ccoctl 5.x logs the conflicts that it retries itself with "change" (singular), and the errors
			// that it returns with "changes" (plural). A later different failure must not be retried.
			name: "ccoctl 5.x internal retry message followed by a different failure",
			out: "2026/12/21 21:50:10 Concurrent policy change detected while adding predefined roles to IAM service account, retrying...\n" +
				"2026/12/21 21:50:30 Failed to create IAM service accounts: Failed while processing each CredentialsRequest: " +
				"Failed to add predefined roles for IAM service account example-ab12c-openshift-ingress-gcp: error setting project policy: " +
				"googleapi: Error 403: Permission denied, forbidden\n",
			want: false,
		},
		{
			name: "bucket IAM policy conflict is not retried",
			out:  "2026/12/22 21:50:28 Bucket(\"example-ab12c-oidc\").IAM().SetPolicy: googleapi: Error 409: There were concurrent policy changes.\n",
			want: false,
		},
		{
			name: "project policy and conflict messages on different lines",
			out:  "2026/12/22 21:50:28 error setting project policy: googleapi: Error 400: bad request\nError 409: There were concurrent policy changes.\n",
			want: false,
		},
		{
			name: "service account replication delay timeout",
			out:  "Timed out adding predefined roles to IAM service account, this is most likely due to a replication delay following creation of the service account, please retry",
			want: false,
		},
		{
			name: "empty output",
			out:  "",
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, isCCOCTLConcurrentPolicyChange(tt.out))
		})
	}
}

func Test_ccoctlRetryDelay(t *testing.T) {
	noJitter := func(time.Duration) time.Duration { return 0 }
	maxJitter := func(n time.Duration) time.Duration { return n - 1 }
	for attempt, base := range map[int]time.Duration{1: 10 * time.Second, 2: 20 * time.Second, 3: 40 * time.Second, 4: 40 * time.Second, 7: 40 * time.Second} {
		// The jitter window is as large as the backoff of the attempt, and the backoff stops growing at the cap.
		require.Equal(t, base, ccoctlRetryDelay(attempt, noJitter))
		require.Equal(t, 2*base-1, ccoctlRetryDelay(attempt, maxJitter))
	}
}

// ccoctl gcp delete exits 0 when it fails to remove project policy bindings: the error comes from
// checkCCOCTLDeleteOutput, and it must be retried like an exit code error.
func Test_runCCOCTLWithRetry_deleteExitZero(t *testing.T) {
	outputs := []string{
		"2026/12/21 21:53:42 Failed to remove project policy bindings for service account: error updating policy: " +
			"error setting project policy: googleapi: Error 409: There were concurrent policy changes. Please retry the whole read-modify-write with exponential backoff.\n" +
			"2026/12/21 21:53:43 Workload identity pool example-ab12c deleted\n",
		"2026/12/21 21:54:10 IAM service account example-ab12c-openshift-ingress-gcp deleted\n" +
			"2026/12/21 21:54:11 Failed to delete workload identity pool example-ab12c: googleapi: Error 404: Requested entity was not found., notFound\n",
	}
	attempts := 0
	run := func() (string, error) {
		out := outputs[attempts]
		attempts++
		return out, checkCCOCTLDeleteOutput(out)
	}
	sleeps := 0
	err := runCCOCTLWithRetry("ccoctl gcp delete", run, func(time.Duration) { sleeps++ })
	require.NoError(t, err)
	require.Equal(t, 2, attempts)
	require.Equal(t, 1, sleeps)
}

func Test_collectDiagnostics(t *testing.T) {
	tests := []struct {
		name      string
		stateDir  map[string]string
		wantFiles map[string]string
		wantErr   bool
	}{
		{
			name: "copies the installer log and log bundles",
			stateDir: map[string]string{
				".openshift_install.log":            "level=error msg=Bootstrap failed to complete\n",
				"log-bundle-20261224221450.tar.gz":  "bundle",
				"log-bundle-20261224223010.tar.gz":  "second bundle",
				"metadata.json":                     "{}",
				"serial-log-bundle-20261224.tar.gz": "partial",
			},
			wantFiles: map[string]string{
				"openshift_install.log":            "level=error msg=Bootstrap failed to complete\n",
				"log-bundle-20261224221450.tar.gz": "bundle",
				"log-bundle-20261224223010.tar.gz": "second bundle",
			},
		},
		{
			name: "copies the installer log without log bundle",
			stateDir: map[string]string{
				".openshift_install.log": "level=error msg=failed\n",
			},
			wantFiles: map[string]string{
				"openshift_install.log": "level=error msg=failed\n",
			},
		},
		{
			name: "copies the log bundles without installer log",
			stateDir: map[string]string{
				"log-bundle-20261224221450.tar.gz": "bundle",
			},
			wantFiles: map[string]string{
				"log-bundle-20261224221450.tar.gz": "bundle",
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateDir := t.TempDir()
			for name, content := range tt.stateDir {
				require.NoError(t, os.WriteFile(filepath.Join(stateDir, name), []byte(content), 0o600))
			}
			dir := filepath.Join(t.TempDir(), "ocp-diagnostics")

			err := collectDiagnostics(stateDir, dir)
			require.Equal(t, tt.wantErr, err != nil, "unexpected error: %v", err)

			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			got := map[string]string{}
			for _, entry := range entries {
				data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
				require.NoError(t, err)
				got[entry.Name()] = string(data)
				// the Buildkite agent uploads the files as a non-root user
				info, err := entry.Info()
				require.NoError(t, err)
				require.Equal(t, os.FileMode(0o644), info.Mode().Perm(), entry.Name())
			}
			require.Equal(t, tt.wantFiles, got)
		})
	}
}
