// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package agent

import (
	"encoding/json"
	"hash/fnv"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	toolsevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	agentv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/agent/v1alpha1"
	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	kbv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/association"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	commonlicense "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/license"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/operator"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/scheme"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

func Test_certHotReload(t *testing.T) {
	const wantCAPath = "/mnt/elastic-internal/elasticsearch-association/es-ns/es/certs/ca.crt"

	sslReload := func(setting string, enabled bool) map[string]any {
		return map[string]any{"ssl": map[string]any{setting: map[string]any{"enabled": enabled}}}
	}
	reloadDisabled := func(key string) map[string]any {
		return map[string]any{key: sslReload("certificate_reload", false)}
	}

	tests := []struct {
		name string
		// version defaults to CertHotReloadMinVersion
		version string
		mode    agentv1alpha1.AgentMode
		// fleetManaged makes the Agent a Fleet-managed Agent enrolled to a Fleet Server instead of a Fleet Server.
		fleetManaged bool
		config       map[string]any
		caProvided   bool
		// caSecretWithoutCA gives the association a CA Secret without ca.crt, as for a publicly trusted certificate.
		caSecretWithoutCA bool
		// outputKeys are the keys of the outputs, resolved from the agent policy, that need the mounted CA.
		outputKeys    []string
		wantHotReload bool
		// wantOutputKeys are the keys of the outputs expected to be overridden in the config.
		wantOutputKeys []string
		// wantUserCAs are the CAs, set by the user config, expected unchanged on outputs that are not overridden.
		wantUserCAs map[string][]string
		// wantWarningEvent is true when a Warning event is expected to be emitted on the Agent.
		wantWarningEvent bool
	}{
		{name: "fleet server", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"}, wantHotReload: true, wantOutputKeys: []string{"default"}},
		{name: "fleet server below 9.5.8", version: "9.5.7", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"}},
		{
			name: "fleet server 9.5.8 prerelease", version: "9.5.8-SNAPSHOT", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			wantHotReload: true, wantOutputKeys: []string{"default"},
		},
		{name: "fleet server without CA", mode: agentv1alpha1.AgentFleetMode, outputKeys: []string{"default"}, wantHotReload: true},
		{name: "fleet server without an output needing the CA", mode: agentv1alpha1.AgentFleetMode, caProvided: true, wantHotReload: true},
		{name: "fleet server with a publicly trusted certificate", mode: agentv1alpha1.AgentFleetMode, caSecretWithoutCA: true, outputKeys: []string{"default"}, wantHotReload: true},
		{
			name: "fleet server with non-default and default outputs", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys: []string{"eck-output", "default"}, wantHotReload: true, wantOutputKeys: []string{"eck-output", "default"},
		},
		{
			name: "fleet server with reload disabled by user for the fleet connection", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			config: map[string]any{"fleet": sslReload("certificate_reload", false)},
		},
		{
			name: "fleet server with reload disabled by user in the OTel override of an output", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			config: map[string]any{"outputs": map[string]any{"default": map[string]any{"otel": map[string]any{"extensions": map[string]any{"beatsauth": sslReload("certificate_reload", false)}}}}},
		},
		{
			name: "fleet server with the exporter authenticator overridden by the user in the OTel override of an output", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			config: map[string]any{"outputs.default.otel.exporter.auth.authenticator": "custom_auth"},
		},
		{
			name: "fleet server with reload disabled by user for the Fleet Server listener", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			config: map[string]any{"fleet": map[string]any{"server": sslReload("certificate_reload", false)}},
		},
		{
			name: "fleet server with reload disabled by user for the Fleet Server bootstrap output", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			config: map[string]any{"fleet": map[string]any{"server": map[string]any{"output": map[string]any{"elasticsearch": sslReload("certificate_reload", false)}}}},
		},
		{
			name: "fleet server with reload disabled by user for the default output", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			config: map[string]any{"outputs": reloadDisabled("default")},
		},
		{
			name: "fleet server with reload disabled by user for another output", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			config: map[string]any{"outputs": reloadDisabled("other")},
		},
		{
			name: "fleet server with reload explicitly enabled", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			config:        map[string]any{"fleet": map[string]any{"ssl": map[string]any{"certificate_reload": map[string]any{"enabled": true}}}},
			wantHotReload: true, wantOutputKeys: []string{"default"},
		},
		{
			name: "fleet-managed agent", mode: agentv1alpha1.AgentFleetMode, fleetManaged: true, caProvided: true, outputKeys: []string{"default"},
			wantHotReload: true, wantOutputKeys: []string{"default"},
		},
		{
			name: "fleet-managed agent with a non-default output", mode: agentv1alpha1.AgentFleetMode, fleetManaged: true, caProvided: true, outputKeys: []string{"eck-output"},
			wantHotReload: true, wantOutputKeys: []string{"eck-output"},
		},
		{name: "fleet-managed agent below 9.5.8", version: "9.5.7", mode: agentv1alpha1.AgentFleetMode, fleetManaged: true, caProvided: true, outputKeys: []string{"default"}},
		{name: "fleet-managed agent without CA", mode: agentv1alpha1.AgentFleetMode, fleetManaged: true, outputKeys: []string{"default"}, wantHotReload: true},
		{name: "fleet-managed agent without an output needing the CA", mode: agentv1alpha1.AgentFleetMode, fleetManaged: true, caProvided: true, wantHotReload: true},
		{
			name: "fleet-managed agent with a publicly trusted certificate", mode: agentv1alpha1.AgentFleetMode, fleetManaged: true, caSecretWithoutCA: true,
			outputKeys: []string{"default"}, wantHotReload: true,
		},
		{
			// the beatsauth extension honors the deprecated ssl.restart_on_cert_change setting as a certificate_reload alias
			name: "fleet server with restart_on_cert_change disabled in the OTel override of an output", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			config: map[string]any{"outputs": map[string]any{"default": map[string]any{"otel": map[string]any{"extensions": map[string]any{"beatsauth": sslReload("restart_on_cert_change", false)}}}}},
		},
		{
			name: "fleet server with restart_on_cert_change disabled and reload enabled", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			config: map[string]any{"outputs": map[string]any{"default": map[string]any{"ssl": map[string]any{
				"certificate_reload":     map[string]any{"enabled": true},
				"restart_on_cert_change": map[string]any{"enabled": false},
			}}}},
			wantHotReload: true, wantOutputKeys: []string{"default"},
		},
		{
			// the user config is appended to the override: the mounted CA would widen the trust set by the user
			name: "fleet server with CAs set by the user on an output", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default", "es-output"},
			config:        map[string]any{"outputs": map[string]any{"default": map[string]any{"ssl": map[string]any{"certificate_authorities": []string{"/custom/ca.crt"}}}}},
			wantHotReload: true, wantOutputKeys: []string{"es-output"}, wantUserCAs: map[string][]string{"default": {"/custom/ca.crt"}},
		},
		{
			name: "fleet-managed agent with CAs set by the user on an output with a dotted key", mode: agentv1alpha1.AgentFleetMode, fleetManaged: true, caProvided: true, outputKeys: []string{"default"},
			config:        map[string]any{"outputs": map[string]any{"default": map[string]any{"ssl.certificate_authorities": []string{"/custom/ca.crt"}}}},
			wantHotReload: true, wantUserCAs: map[string][]string{"default": {"/custom/ca.crt"}},
		},
		{
			// the mounted CA would be trusted even if the fingerprint does not match
			name: "fleet server with a CA fingerprint set by the user on an output", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default", "es-output"},
			config:        map[string]any{"outputs": map[string]any{"default": map[string]any{"ssl.ca_trusted_fingerprint": "3b24d33844d1a2f2b4ad9c1d6c8f7e8a9b0c1d2e3f4a5b6c7d8e9f0a1b2c3d4e"}}},
			wantHotReload: true, wantOutputKeys: []string{"es-output"},
		},
		{
			// an empty fingerprint does not set the CAs to trust, like in the compiled agent policy
			name: "fleet server with an empty CA fingerprint set by the user on an output", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default", "es-output"},
			config:        map[string]any{"outputs": map[string]any{"default": map[string]any{"ssl.ca_trusted_fingerprint": ""}}},
			wantHotReload: true, wantOutputKeys: []string{"default", "es-output"},
		},
		{
			// the fingerprint is merged next to the mounted CA, which would be trusted even if the fingerprint does not match
			name: "fleet server with a CA fingerprint set by the user in the OTel override of an output", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default", "es-output"},
			config:        map[string]any{"outputs.default.otel.extensions.beatsauth.ssl.ca_trusted_fingerprint": "3b24d33844d1a2f2b4ad9c1d6c8f7e8a9b0c1d2e3f4a5b6c7d8e9f0a1b2c3d4e"},
			wantHotReload: true, wantOutputKeys: []string{"es-output"},
		},
		{
			name: "fleet server with CAs set by the user in the OTel override of an output", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default", "es-output"},
			config:        map[string]any{"outputs.default.otel.extensions.beatsauth.ssl.certificate_authorities": []string{"/custom/ca.crt"}},
			wantHotReload: true, wantOutputKeys: []string{"es-output"},
		},
		{
			name: "fleet server with hosts added by the user to an output, all targeting the related cluster", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default"},
			config:        map[string]any{"outputs.default.hosts": []string{"https://es:9200/"}},
			wantHotReload: true, wantOutputKeys: []string{"default"},
		},
		{
			// the hosts are appended to the Fleet ones: the mounted CA would replace the system CA roots for the added host
			name: "fleet server with a host added by the user to an output, targeting another endpoint", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default", "es-output"},
			config:        map[string]any{"outputs.default.hosts": []string{"https://es:9200", "https://es.example.com"}},
			wantHotReload: true, wantOutputKeys: []string{"es-output"},
		},
		{
			name: "fleet server with OTel exporter endpoints set by the user targeting the related cluster", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default"},
			config:        map[string]any{"outputs.default.otel.exporter.endpoints": []string{"https://es:9200/"}},
			wantHotReload: true, wantOutputKeys: []string{"default"},
		},
		{
			name: "fleet server with OTel exporter endpoints set by the user targeting another endpoint", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default", "es-output"},
			config:        map[string]any{"outputs.default.otel.exporter.endpoints": []string{"https://es.example.com"}},
			wantHotReload: true, wantOutputKeys: []string{"es-output"},
		},
		{
			name: "fleet server with unverified OTel exporter endpoints set by the user", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default", "es-output"},
			config:        map[string]any{"outputs.default.otel.exporter.endpoints": "${ES_ENDPOINTS}"},
			wantHotReload: true, wantOutputKeys: []string{"es-output"},
		},
		{
			name: "fleet server with OTel exporter endpoint set by the user targeting the related cluster", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default"},
			config:        map[string]any{"outputs.default.otel.exporter.endpoint": "https://es:9200/"},
			wantHotReload: true, wantOutputKeys: []string{"default"},
		},
		{
			name: "fleet server with OTel exporter endpoint set by the user targeting another endpoint", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default", "es-output"},
			config:        map[string]any{"outputs.default.otel.exporter.endpoint": "https://es.example.com"},
			wantHotReload: true, wantOutputKeys: []string{"es-output"},
		},
		{
			name: "fleet server with OTel exporter cloudid set by the user", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default", "es-output"},
			config:        map[string]any{"outputs.default.otel.exporter.cloudid": "cloud:dXMtZWFzdC0xLmF3cy5mb3VuZC5pbyQ="},
			wantHotReload: true, wantOutputKeys: []string{"es-output"},
		},
		{
			name: "fleet server with output-level cloud_id set by the user", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default", "es-output"},
			config:        map[string]any{"outputs.default.cloud_id": "cloud:dXMtZWFzdC0xLmF3cy5mb3VuZC5pbyQ="},
			wantHotReload: true, wantOutputKeys: []string{"es-output"},
		},
		{
			name: "fleet server with output-level cloud.id set by the user", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default", "es-output"},
			config:        map[string]any{"outputs.default.cloud.id": "cloud:dXMtZWFzdC0xLmF3cy5mb3VuZC5pbyQ="},
			wantHotReload: true, wantOutputKeys: []string{"es-output"},
		},
		{
			name: "fleet server with OTel beatsauth endpoints set by the user targeting another endpoint", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default", "es-output"},
			config:        map[string]any{"outputs.default.otel.extensions.beatsauth.endpoints": []string{"https://es.example.com"}},
			wantHotReload: true, wantOutputKeys: []string{"es-output"},
		},
		{
			name: "fleet server with unparseable OTel exporter endpoints in user config", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:       []string{"default", "es-output"},
			config:           map[string]any{"outputs.default.otel.exporter.endpoints": []any{map[string]any{"invalid": true}}},
			wantWarningEvent: true,
		},
		{
			name: "fleet server with an unparseable CA fingerprint in user config", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:       []string{"default", "es-output"},
			config:           map[string]any{"outputs.default.ssl.ca_trusted_fingerprint": []any{"a", "b"}},
			wantWarningEvent: true,
		},
		{
			name: "standalone with unparseable ssl in user config", mode: agentv1alpha1.AgentStandaloneMode, caProvided: true,
			config:           map[string]any{"outputs.default.ssl": "invalid"},
			wantWarningEvent: true,
		},
		{
			name: "fleet server with an empty host list set by the user on an output", mode: agentv1alpha1.AgentFleetMode, caProvided: true,
			outputKeys:    []string{"default"},
			config:        map[string]any{"outputs.default.hosts": []string{}},
			wantHotReload: true, wantOutputKeys: []string{"default"},
		},
		{
			// an empty list keeps the system CA roots, the mounted CA would replace them
			name: "fleet server with an empty CA list set by the user on an output", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			config:        map[string]any{"outputs": map[string]any{"default": map[string]any{"ssl": map[string]any{"certificate_authorities": []string{}}}}},
			wantHotReload: true,
		},
		{name: "standalone", mode: agentv1alpha1.AgentStandaloneMode, caProvided: true, wantHotReload: true},
		{name: "standalone below 9.5.8", version: "9.5.7", mode: agentv1alpha1.AgentStandaloneMode, caProvided: true},
		{
			name: "standalone with reload disabled on an output", mode: agentv1alpha1.AgentStandaloneMode, caProvided: true,
			config: map[string]any{"outputs": reloadDisabled("default")},
		},
		{
			name: "fleet server with a variable for the fleet connection", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			config: map[string]any{"fleet": map[string]any{"ssl": map[string]any{"certificate_reload": map[string]any{"enabled": "${RELOAD_ENABLED}"}}}},
		},
		{
			name: "standalone with a variable on an output", mode: agentv1alpha1.AgentStandaloneMode, caProvided: true,
			config: map[string]any{"outputs": map[string]any{"default": map[string]any{"ssl.certificate_reload.enabled": "${RELOAD_ENABLED:true}"}}},
		},
		{
			name: "standalone with top-level OTel exporters", mode: agentv1alpha1.AgentStandaloneMode, caProvided: true,
			config: map[string]any{"exporters": map[string]any{"elasticsearch": map[string]any{"endpoints": []string{"https://es:9200"}}}},
		},
		{
			name: "standalone with empty top-level OTel exporters", mode: agentv1alpha1.AgentStandaloneMode, caProvided: true,
			config:        map[string]any{"exporters": map[string]any{}},
			wantHotReload: true,
		},
		{
			name: "fleet server with top-level OTel exporters", mode: agentv1alpha1.AgentFleetMode, caProvided: true, outputKeys: []string{"default"},
			config: map[string]any{"exporters": map[string]any{"elasticsearch/default": map[string]any{"endpoints": []string{"https://es:9200"}}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.version == "" {
				tt.version = "9.5.8"
			}
			esRefs := []agentv1alpha1.Output{{Name: "es", Namespace: "es-ns"}}
			assocConf := &commonv1.AssociationConf{URL: "https://es:9200"}
			if tt.caProvided {
				assocConf.CACertProvided = true
				assocConf.CASecretName = "ca-secret"
			}
			if tt.caSecretWithoutCA {
				assocConf.CASecretName = "ca-secret"
			}

			// the Agent under test is either a Fleet Server or a Fleet-managed Agent enrolled to a Fleet Server
			fleetServer := &agentv1alpha1.Agent{
				Name: "agent", Namespace: "ns",
				Spec: agentv1alpha1.AgentSpec{
					Mode:               tt.mode,
					FleetServerEnabled: true,
					ElasticsearchRefs:  esRefs,
				},
			}
			agent := fleetServer
			objs := []client.Object{}
			if tt.fleetManaged {
				// the Fleet Server is read from the client: set its Elasticsearch association conf through its annotation
				confJSON, err := json.Marshal(assocConf)
				require.NoError(t, err)
				fleetServer.Name = "fs"
				fleetServer.Annotations = map[string]string{fleetServer.GetAssociations()[0].AssociationConfAnnotationName(): string(confJSON)}
				objs = append(objs, fleetServer)

				agent = &agentv1alpha1.Agent{
					Name: "agent", Namespace: "ns",
					Spec: agentv1alpha1.AgentSpec{
						Mode:           tt.mode,
						FleetServerRef: commonv1.FleetServerSelector{ObjectSelector: commonv1.ObjectSelector{Name: "fs", Namespace: "ns"}},
					},
				}
				transitiveRef := &commonv1.TransitiveESRef{}
				if tt.caProvided {
					transitiveRef.CASecretName = "ca-secret"
				}
				agent.GetAssociations()[0].SetAssociationConf(&commonv1.AssociationConf{URL: "https://fs:8220", TransitiveESRef: transitiveRef})
			} else {
				agent.GetAssociations()[0].SetAssociationConf(assocConf)
			}
			if tt.config != nil {
				agent.Spec.Config = &commonv1.Config{Data: tt.config}
			}

			recorder := toolsevents.NewFakeRecorder(10)
			params := Params{
				Context:       t.Context(),
				Agent:         *agent,
				Client:        k8s.NewFakeClient(objs...),
				Watches:       watches.NewDynamicWatches("testCtr"),
				EventRecorder: recorder,
				AgentVersion:  version.MustParse(tt.version),
			}

			userConfig, err := getUserConfig(params)
			require.NoError(t, err)
			gotHotReload := certHotReloadEnabled(params, userConfig)
			require.Equal(t, tt.wantHotReload, gotHotReload)
			if tt.wantWarningEvent {
				require.Len(t, recorder.Events, 1)
				require.Contains(t, <-recorder.Events, "Warning Validation")
			} else {
				require.Empty(t, recorder.Events)
			}

			params.certHotReload = gotHotReload
			params.fleetOutputs.CAKeys = tt.outputKeys
			params.fleetOutputs.ESURL = assocConf.URL

			esAssociation, err := getRelatedEsAssoc(params)
			require.NoError(t, err)
			gotCAPath, gotCAKeys, err := fleetOutputCAOverride(params, esAssociation, fleetManagedAgentTransitiveRef(params).GetCASecretName(), userConfig)
			require.NoError(t, err)
			require.ElementsMatch(t, tt.wantOutputKeys, gotCAKeys)
			params.fleetOutputCA, params.fleetOutputCAKeys = gotCAPath, gotCAKeys
			if len(tt.wantOutputKeys) == 0 {
				require.Empty(t, gotCAPath)
			} else {
				require.Equal(t, wantCAPath, gotCAPath)
			}

			if tt.mode == agentv1alpha1.AgentFleetMode {
				cfg, err := buildConfig(params, userConfig)
				require.NoError(t, err)
				var got struct {
					Outputs map[string]struct {
						SSL struct {
							CertificateAuthorities []string `json:"certificate_authorities"`
						} `json:"ssl"`
					} `json:"outputs"`
				}
				require.NoError(t, yaml.Unmarshal(cfg, &got))
				gotKeys := make([]string, 0, len(got.Outputs))
				gotUserCAs := make(map[string][]string)
				for key, output := range got.Outputs {
					// outputs set only by the user config are not expected to carry the mounted CA
					if slices.Contains(output.SSL.CertificateAuthorities, wantCAPath) {
						gotKeys = append(gotKeys, key)
					} else if len(output.SSL.CertificateAuthorities) > 0 {
						gotUserCAs[key] = output.SSL.CertificateAuthorities
					}
				}
				require.ElementsMatch(t, tt.wantOutputKeys, gotKeys)
				if tt.wantUserCAs == nil {
					tt.wantUserCAs = map[string][]string{}
				}
				require.Equal(t, tt.wantUserCAs, gotUserCAs)
			}
		})
	}
}

func Test_targetsURL(t *testing.T) {
	const esURL = "https://es:9200"
	tests := []struct {
		name  string
		hosts []string
		url   string
		want  bool
	}{
		{name: "same host", hosts: []string{esURL}, url: esURL, want: true},
		{name: "trailing slash on the host", hosts: []string{esURL + "/"}, url: esURL, want: true},
		{name: "trailing slash on the URL", hosts: []string{esURL}, url: esURL + "/", want: true},
		{name: "same host repeated", hosts: []string{esURL, esURL}, url: esURL, want: true},
		{name: "different host", hosts: []string{"https://external.example.com:9243"}, url: esURL},
		{name: "different port", hosts: []string{"https://es:9201"}, url: esURL},
		{name: "different scheme", hosts: []string{"http://es:9200"}, url: esURL},
		{name: "one host out of several is different", hosts: []string{esURL, "https://external.example.com:9243"}, url: esURL},
		{name: "default https port on the host", hosts: []string{"https://es.example.com:443"}, url: "https://es.example.com", want: true},
		{name: "default https port on the URL", hosts: []string{"https://es.example.com/"}, url: "https://es.example.com:443", want: true},
		{name: "default http port on the host", hosts: []string{"http://es.example.com:80"}, url: "http://es.example.com", want: true},
		{name: "default port of the other scheme", hosts: []string{"https://es.example.com:80"}, url: "https://es.example.com"},
		{name: "default port with a path", hosts: []string{"https://es.example.com:443/es"}, url: "https://es.example.com/es/", want: true},
		{name: "different path", hosts: []string{"https://es.example.com:443/es"}, url: "https://es.example.com/other", want: true},
		{name: "IPv6 host with the default port", hosts: []string{"https://[::1]:443"}, url: "https://[::1]", want: true},
		{name: "scheme and hostname case", hosts: []string{"HTTPS://ES.Example.com:443"}, url: "https://es.example.com", want: true},
		{name: "<name>.<namespace> of the Service", hosts: []string{"https://es-es-http.ns:9200"}, url: "https://es-es-http.ns.svc:9200", want: true},
		{name: "<name>.<namespace> and <name>.<namespace>.svc of the Service", hosts: []string{"https://es-es-http.ns:9200", "https://es-es-http.ns.svc:9200/"}, url: "https://es-es-http.ns.svc:9200", want: true},
		{name: "<name>.<namespace> of the Service with another host", hosts: []string{"https://es-es-http.ns:9200", "https://external.example.com:9243"}, url: "https://es-es-http.ns.svc:9200"},
		{name: "cluster domain name of the Service", hosts: []string{"https://es-es-http.ns.svc.cluster.local:9200"}, url: "https://es-es-http.ns.svc:9200"},
		{name: "no hosts", url: esURL},
		{name: "empty host", hosts: []string{""}, url: esURL},
		{name: "no URL", hosts: []string{esURL}},
		{name: "no hosts and no URL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, targetsURL(tt.hosts, tt.url))
		})
	}
}

func Test_fleetOutputESURL(t *testing.T) {
	const esURL = "https://es:9200"
	esRefs := []agentv1alpha1.Output{{Name: "es", Namespace: "es-ns"}}

	tests := []struct {
		name string
		spec agentv1alpha1.AgentSpec
		objs []client.Object
		want string
	}{
		{
			name: "fleet server with an Elasticsearch association",
			spec: agentv1alpha1.AgentSpec{FleetServerEnabled: true, ElasticsearchRefs: esRefs},
			want: esURL,
		},
		{
			name: "fleet server without an Elasticsearch reference",
			spec: agentv1alpha1.AgentSpec{FleetServerEnabled: true},
		},
		{
			name: "standalone agent without a Fleet Server",
			spec: agentv1alpha1.AgentSpec{ElasticsearchRefs: esRefs},
		},
		{
			name: "fleet-managed agent enrolled to an ECK-managed Fleet Server",
			spec: agentv1alpha1.AgentSpec{FleetServerRef: commonv1.FleetServerSelector{ObjectSelector: commonv1.ObjectSelector{Name: "fs", Namespace: "ns"}}},
			objs: []client.Object{&agentv1alpha1.Agent{
				Name: "fs", Namespace: "ns",
				Spec: agentv1alpha1.AgentSpec{FleetServerEnabled: true, ElasticsearchRefs: esRefs},
			}},
			want: esURL,
		},
		{
			name: "fleet-managed agent enrolled to an external Fleet Server",
			spec: agentv1alpha1.AgentSpec{FleetServerRef: commonv1.FleetServerSelector{ObjectSelector: commonv1.ObjectSelector{SecretName: "external-fs"}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := agentv1alpha1.Agent{Name: "agent", Namespace: "ns", Spec: tt.spec}
			objs := tt.objs
			// Elasticsearch associations are resolved through the annotation of the Agent holding them
			confJSON, err := json.Marshal(&commonv1.AssociationConf{URL: esURL})
			require.NoError(t, err)
			for i := range objs {
				fs, ok := objs[i].(*agentv1alpha1.Agent)
				require.True(t, ok)
				fs.Annotations = map[string]string{fs.GetAssociations()[0].AssociationConfAnnotationName(): string(confJSON)}
			}
			if len(agent.Spec.ElasticsearchRefs) > 0 {
				agent.GetAssociations()[0].SetAssociationConf(&commonv1.AssociationConf{URL: esURL})
			}
			params := Params{Context: t.Context(), Agent: agent, Client: k8s.NewFakeClient(objs...)}

			esAssociation, err := getRelatedEsAssoc(params)
			require.NoError(t, err)
			got, err := fleetOutputESURL(esAssociation)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func Test_cachedFleetOutputs(t *testing.T) {
	looked := fleetOutputs{PolicyID: "p", Revision: 3, ESURL: "https://es:9200", CAKeys: []string{"default", "es-output"}}
	tests := []struct {
		name string
		// fleetOutputs are the outputs of a second reconciliation, after a first one stored looked
		fleetOutputs fleetOutputs
		// existingAnnotation replaces the stored outputs on the config Secret before they are read, if set
		existingAnnotation string
		wantStored         bool
		want               fleetOutputs
	}{
		{
			name:         "outputs looked up",
			fleetOutputs: looked,
			wantStored:   true,
			want:         fleetOutputs{PolicyID: "p", Revision: 3, ESURL: "https://es:9200", CAKeys: []string{"default", "es-output"}},
		},
		{
			name:         "outputs looked up at a new revision with reloading disabled",
			fleetOutputs: fleetOutputs{PolicyID: "p", Revision: 4, ESURL: "https://es:9200", ReloadDisabled: true},
			wantStored:   true,
			want:         fleetOutputs{PolicyID: "p", Revision: 4, ESURL: "https://es:9200", ReloadDisabled: true},
		},
		{
			name:         "outputs no longer looked up",
			fleetOutputs: fleetOutputs{},
			wantStored:   false,
			want:         fleetOutputs{},
		},
		{
			name:               "stored outputs that cannot be parsed",
			fleetOutputs:       looked,
			existingAnnotation: "{",
			wantStored:         true,
			want:               fleetOutputs{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := agentv1alpha1.Agent{Name: "agent", Namespace: "ns"}
			userAnnotations := map[string]string{"user": "annotation"}
			params := Params{
				Context:      t.Context(),
				Client:       k8s.NewFakeClient(),
				Agent:        agent,
				Meta:         metadata.Metadata{Annotations: userAnnotations},
				fleetOutputs: looked,
			}
			require.False(t, reconcileConfig(params, nil, fnv.New32a()).HasError())
			params.fleetOutputs = tt.fleetOutputs
			require.False(t, reconcileConfig(params, nil, fnv.New32a()).HasError())
			// the annotations of the Agent metadata must not be mutated
			require.Equal(t, map[string]string{"user": "annotation"}, userAnnotations)

			var secret corev1.Secret
			require.NoError(t, params.Client.Get(t.Context(), types.NamespacedName{Namespace: "ns", Name: ConfigSecretName("agent")}, &secret))
			if tt.existingAnnotation != "" {
				secret.Annotations[FleetOutputsAnnotationName] = tt.existingAnnotation
				require.NoError(t, params.Client.Update(t.Context(), &secret))
			}
			require.Equal(t, "annotation", secret.Annotations["user"])
			_, stored := secret.Annotations[FleetOutputsAnnotationName]
			require.Equal(t, tt.wantStored, stored)
			require.Equal(t, tt.want, cachedFleetOutputs(params))
		})
	}
}

func Test_fleetOutputsLookupSupported(t *testing.T) {
	tests := []struct {
		name string
		// conf is the conf of the Kibana association, none if nil
		conf *commonv1.AssociationConf
		// containers are the containers of the pod template
		containers []corev1.Container
		want       bool
	}{
		{name: "no Kibana association"},
		{name: "Kibana 9.5.1", conf: &commonv1.AssociationConf{Version: "9.5.1"}},
		{name: "Kibana 9.5.2", conf: &commonv1.AssociationConf{Version: "9.5.2"}, want: true},
		{name: "Kibana 9.5.2 prerelease", conf: &commonv1.AssociationConf{Version: "9.5.2-SNAPSHOT"}, want: true},
		{name: "Kibana 9.6.0", conf: &commonv1.AssociationConf{Version: "9.6.0"}, want: true},
		{name: "serverless Kibana", conf: &commonv1.AssociationConf{Version: "8.0.0", Serverless: true}, want: true},
		{name: "unknown Kibana version", conf: &commonv1.AssociationConf{Version: association.UnknownVersion}},
		{
			name: "enrollment token set in the pod template", conf: &commonv1.AssociationConf{Version: "9.6.0"},
			containers: []corev1.Container{{Name: ContainerName, Env: []corev1.EnvVar{{Name: FleetEnrollmentToken, Value: "custom"}}}},
		},
		{
			name: "Fleet Server policy ID set in the pod template", conf: &commonv1.AssociationConf{Version: "9.6.0"},
			containers: []corev1.Container{{Name: ContainerName, Env: []corev1.EnvVar{{Name: FleetServerPolicyID, Value: "other"}}}},
		},
		{
			name: "enrollment token set on another container of the pod template", conf: &commonv1.AssociationConf{Version: "9.6.0"},
			containers: []corev1.Container{{Name: "sidecar", Env: []corev1.EnvVar{{Name: FleetEnrollmentToken, Value: "custom"}}}},
			want:       true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := agentv1alpha1.Agent{Name: "agent", Namespace: "ns", Spec: agentv1alpha1.AgentSpec{
				Mode:       agentv1alpha1.AgentFleetMode,
				Deployment: &agentv1alpha1.DeploymentSpec{PodTemplate: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: tt.containers}}},
			}}
			if tt.conf != nil {
				agent.Spec.KibanaRef = commonv1.ObjectSelector{Name: "kb"}
				for _, assoc := range agent.GetAssociations() {
					if assoc.AssociationType() == commonv1.KibanaAssociationType {
						assoc.SetAssociationConf(tt.conf)
					}
				}
			}
			got, err := fleetOutputsLookupSupported(Params{Agent: agent})
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

// fleetAPIHandler serves the Fleet API of a Kibana for the agent policy "p", at the revision and with the compiled
// outputs by revision returned by policy. A revision without outputs is not deployed.
func fleetAPIHandler(policy func() (revision int, outputs map[int]string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		policyRevision, policyOutputs := policy()
		switch r.URL.Path {
		case "/api/fleet/enrollment_api_keys/token":
			_, _ = io.WriteString(w, `{"item":{"id":"token","active":true,"api_key":"key","policy_id":"p"}}`)
		case "/api/fleet/agent_policies/p":
			_, _ = io.WriteString(w, `{"item":{"id":"p","revision":`+strconv.Itoa(policyRevision)+`}}`)
		case "/api/fleet/agent_policies/p/full":
			revision, err := strconv.Atoi(r.URL.Query().Get("revision"))
			output, deployed := policyOutputs[revision]
			if err != nil || !deployed {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, `{"item":{"id":"p","revision":`+strconv.Itoa(revision)+`,"outputs":{"default":`+output+`}}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

// relateToKibana relates the Agent to a healthy Kibana serving the Fleet API at kibanaURL, and returns that Kibana.
func relateToKibana(agent *agentv1alpha1.Agent, kibanaURL, kibanaVersion string) *kbv1.Kibana {
	agent.Annotations = map[string]string{FleetTokenAnnotation: "token"}
	agent.Spec.KibanaRef = commonv1.ObjectSelector{Name: "kb"}
	for _, assoc := range agent.GetAssociations() {
		if assoc.AssociationType() == commonv1.KibanaAssociationType {
			assoc.SetAssociationConf(&commonv1.AssociationConf{URL: kibanaURL, Version: kibanaVersion})
		}
	}
	return &kbv1.Kibana{
		Name: "kb", Namespace: "ns",
		Status: kbv1.KibanaStatus{DeploymentStatus: commonv1.DeploymentStatus{Health: commonv1.GreenHealth}},
	}
}

func Test_internalReconcile_certRotation(t *testing.T) {
	scheme.SetupScheme()
	const esURL = "https://es-es-http.ns.svc:9200"
	certRotation := certificates.RotationParams{Validity: 24 * time.Hour, RotateBefore: time.Hour}

	updateSecret := func(name, key string) func(t *testing.T, c k8s.Client) {
		t.Helper()
		return func(t *testing.T, c k8s.Client) {
			t.Helper()
			var secret corev1.Secret
			require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: "ns", Name: name}, &secret))
			secret.Data[key] = append(secret.Data[key], []byte("-rotated")...)
			require.NoError(t, c.Update(t.Context(), &secret))
		}
	}
	var (
		rotateESCA               = updateSecret("es-ca", certificates.CAFileName)
		rotateExternalESCA       = updateSecret("es-external", certificates.CAFileName)
		changeExternalESPassword = updateSecret("es-external", "password")
		rotateESClientCert       = updateSecret("es-client-cert", certificates.CertFileName)
		changeESPassword         = updateSecret("es-auth", "agent-user")
		deleteSecret             = func(name string) func(t *testing.T, c k8s.Client) {
			return func(t *testing.T, c k8s.Client) {
				t.Helper()
				require.NoError(t, c.Delete(t.Context(), &corev1.Secret{Namespace: "ns", Name: name}))
			}
		}
		// deleting the operator client certificate makes the operator issue a new one, which is part of the trust bundle
		rotateTrustBundle = deleteSecret(certificates.OperatorClientCertSecretName(Namer, "agent"))
		// deleting the Fleet Server HTTP certificate makes the operator issue a new one
		rotateFleetServerCert = deleteSecret(certificates.InternalCertsSecretName(Namer, "agent"))
	)
	reloadDisabled := map[string]any{"outputs": map[string]any{"default": map[string]any{
		"ssl": map[string]any{"certificate_reload": map[string]any{"enabled": false}},
	}}}
	listenerReloadDisabled := map[string]any{"fleet": map[string]any{"server": map[string]any{
		"ssl": map[string]any{"certificate_reload": map[string]any{"enabled": false}},
	}}}
	otelOutputReloadDisabled := map[string]any{"outputs.default.otel.extensions.beatsauth.ssl.certificate_reload.enabled": false}

	var (
		// policyRevision is the current revision of the agent policy served by the Fleet API.
		policyRevision int
		// policyOutputs are the default outputs of the compiled agent policy by revision, a missing revision is not deployed.
		policyOutputs map[int]string
	)
	// newPolicyRevision makes Fleet store a new revision of the agent policy, with output as its compiled default output,
	// or without deploying it if output is empty.
	newPolicyRevision := func(output string) func(t *testing.T, c k8s.Client) {
		return func(*testing.T, k8s.Client) {
			policyRevision++
			if output != "" {
				policyOutputs[policyRevision] = output
			}
		}
	}
	inSequence := func(steps ...func(t *testing.T, c k8s.Client)) func(t *testing.T, c k8s.Client) {
		return func(t *testing.T, c k8s.Client) {
			t.Helper()
			for _, step := range steps {
				step(t, c)
			}
		}
	}
	esPolicyOutput := `{"type":"elasticsearch","hosts":["` + esURL + `"]}`
	reloadDisabledPolicyOutput := `{"type":"elasticsearch","hosts":["` + esURL + `"],"ssl.certificate_reload.enabled":false}`
	caPolicyOutput := `{"type":"elasticsearch","hosts":["` + esURL + `"],"ssl.certificate_authorities":["/some/ca.crt"]}`
	bootstrapOutputReloadDisabled := map[string]any{"fleet.server.output.elasticsearch.ssl.certificate_reload.enabled": false}

	tests := []struct {
		name string
		// version defaults to CertHotReloadMinVersion
		version string
		// fleetServer makes the Agent a Fleet Server instead of a standalone Agent.
		fleetServer bool
		// fleetManaged makes the Agent a Fleet-managed Agent enrolled through Kibana to a Fleet Server related to
		// Elasticsearch, instead of a standalone Agent.
		fleetManaged bool
		// withoutKibanaRef leaves the Fleet Server without a kibanaRef, so its Fleet outputs cannot be looked up.
		withoutKibanaRef bool
		// kibanaVersion defaults to the Agent version
		kibanaVersion string
		// externalES references Elasticsearch through a Secret holding its connection settings, instead of a cluster
		// managed by ECK.
		externalES bool
		clientAuth bool
		config     map[string]any
		// env is set on the Agent container of the pod template.
		env []corev1.EnvVar
		// policyOutput is the default output of the compiled agent policy, defaults to one targeting the related cluster.
		policyOutput string
		rotate       func(t *testing.T, c k8s.Client)
		wantRollout  bool
		// wantRefresh is true when the Fleet outputs are looked up, which requeues the Agent to refresh them.
		wantRefresh bool
		// wantRevision is the revision of the agent policy the Fleet outputs stored on the config Secret are expected
		// at after the rotation, defaults to 1 when the Fleet outputs are looked up.
		wantRevision int
	}{
		{name: "standalone: Elasticsearch CA rotation", rotate: rotateESCA},
		{name: "standalone: Elasticsearch client certificate rotation", rotate: rotateESClientCert},
		{name: "standalone below 9.5.8: Elasticsearch CA rotation", version: "9.5.7", rotate: rotateESCA, wantRollout: true},
		{name: "standalone below 9.5.8: Elasticsearch client certificate rotation", version: "9.5.7", rotate: rotateESClientCert, wantRollout: true},
		{name: "standalone with reloading disabled: Elasticsearch CA rotation", config: reloadDisabled, rotate: rotateESCA, wantRollout: true},
		{name: "standalone with reloading disabled: Elasticsearch client certificate rotation", config: reloadDisabled, rotate: rotateESClientCert, wantRollout: true},
		{name: "standalone with reloading disabled in the OTel override of an output: Elasticsearch CA rotation", config: otelOutputReloadDisabled, rotate: rotateESCA, wantRollout: true},
		{name: "standalone: Elasticsearch credentials change", rotate: changeESPassword, wantRollout: true},
		{name: "standalone with an external Elasticsearch: CA rotation", externalES: true, rotate: rotateExternalESCA},
		{name: "standalone with an external Elasticsearch below 9.5.8: CA rotation", version: "9.5.7", externalES: true, rotate: rotateExternalESCA, wantRollout: true},
		{name: "standalone with an external Elasticsearch: credentials change", externalES: true, rotate: changeExternalESPassword, wantRollout: true},
		{name: "fleet server: Elasticsearch CA rotation", fleetServer: true, rotate: rotateESCA, wantRefresh: true},
		{name: "fleet server: Elasticsearch client certificate rotation", fleetServer: true, rotate: rotateESClientCert, wantRefresh: true},
		{name: "fleet server below 9.5.8: Elasticsearch CA rotation", version: "9.5.7", fleetServer: true, rotate: rotateESCA, wantRollout: true},
		{name: "fleet server with reloading disabled: Elasticsearch CA rotation", fleetServer: true, config: reloadDisabled, rotate: rotateESCA, wantRollout: true},
		{
			name: "fleet server with bootstrap output reloading disabled: Elasticsearch CA rotation", fleetServer: true, config: bootstrapOutputReloadDisabled,
			rotate: rotateESCA, wantRollout: true,
		},
		{
			name: "fleet server with reloading disabled in the agent policy: Elasticsearch CA rotation", fleetServer: true,
			policyOutput: reloadDisabledPolicyOutput, rotate: rotateESCA, wantRollout: true, wantRefresh: true,
		},
		{
			name: "fleet server: agent policy revision disabling reloading", fleetServer: true,
			rotate: newPolicyRevision(reloadDisabledPolicyOutput), wantRollout: true, wantRefresh: true, wantRevision: 2,
		},
		{
			name: "fleet server with reloading disabled in the agent policy: agent policy revision enabling reloading", fleetServer: true,
			policyOutput: reloadDisabledPolicyOutput, rotate: newPolicyRevision(esPolicyOutput), wantRollout: true, wantRefresh: true, wantRevision: 2,
		},
		{
			// the mounted CA is no longer set on the output
			name: "fleet server: agent policy revision setting the CAs of the output", fleetServer: true,
			rotate: newPolicyRevision(caPolicyOutput), wantRollout: true, wantRefresh: true, wantRevision: 2,
		},
		{
			name: "fleet server: agent policy revision without changes", fleetServer: true,
			rotate: newPolicyRevision(esPolicyOutput), wantRefresh: true, wantRevision: 2,
		},
		{
			// the agents still run the previous revision: its outputs are reused
			name: "fleet server: agent policy revision not deployed yet, then Elasticsearch CA rotation", fleetServer: true,
			rotate: inSequence(newPolicyRevision(""), rotateESCA), wantRefresh: true,
		},
		{
			name: "fleet-managed agent: agent policy revision disabling reloading", fleetManaged: true,
			rotate: newPolicyRevision(reloadDisabledPolicyOutput), wantRollout: true, wantRefresh: true, wantRevision: 2,
		},
		{name: "fleet server without a kibanaRef: Elasticsearch CA rotation", fleetServer: true, withoutKibanaRef: true, rotate: rotateESCA, wantRollout: true},
		{name: "fleet server without a kibanaRef: HTTP certificate rotation", fleetServer: true, withoutKibanaRef: true, rotate: rotateFleetServerCert, wantRollout: true},
		// Kibana before 9.5.2 does not return the revisions Fleet deploys only as version-specific policies
		{name: "fleet server with Kibana 9.5.1: Elasticsearch CA rotation", fleetServer: true, kibanaVersion: "9.5.1", rotate: rotateESCA, wantRollout: true},
		{name: "fleet server with Kibana 9.5.1: HTTP certificate rotation", fleetServer: true, kibanaVersion: "9.5.1", rotate: rotateFleetServerCert, wantRollout: true},
		{name: "fleet server with Kibana 9.5.2: Elasticsearch CA rotation", fleetServer: true, kibanaVersion: "9.5.2", rotate: rotateESCA, wantRefresh: true},
		{name: "fleet-managed agent with Kibana 9.5.1: Elasticsearch CA rotation", fleetManaged: true, kibanaVersion: "9.5.1", rotate: rotateESCA, wantRollout: true},
		{name: "fleet server with client authentication: trust bundle rotation", fleetServer: true, clientAuth: true, rotate: rotateTrustBundle, wantRefresh: true},
		{
			name: "fleet server with listener reloading disabled: trust bundle rotation", fleetServer: true, clientAuth: true, config: listenerReloadDisabled,
			rotate: rotateTrustBundle, wantRollout: true,
		},
		{name: "fleet server with client authentication below 9.5.8: trust bundle rotation", version: "9.5.7", fleetServer: true, clientAuth: true, rotate: rotateTrustBundle, wantRollout: true},
		{name: "fleet server: Elasticsearch credentials change", fleetServer: true, rotate: changeESPassword, wantRollout: true, wantRefresh: true},
		{name: "fleet server: HTTP certificate rotation", fleetServer: true, rotate: rotateFleetServerCert, wantRefresh: true},
		{name: "fleet server with listener reloading disabled: HTTP certificate rotation", fleetServer: true, config: listenerReloadDisabled, rotate: rotateFleetServerCert, wantRollout: true},
		{name: "fleet server below 9.5.8: HTTP certificate rotation", version: "9.5.7", fleetServer: true, rotate: rotateFleetServerCert, wantRollout: true},
		{name: "fleet server with client authentication: HTTP certificate rotation", fleetServer: true, clientAuth: true, rotate: rotateFleetServerCert, wantRefresh: true},
		{name: "fleet server with client authentication below 9.5.8: HTTP certificate rotation", version: "9.5.7", fleetServer: true, clientAuth: true, rotate: rotateFleetServerCert, wantRollout: true},
		{name: "fleet-managed agent: Elasticsearch CA rotation", fleetManaged: true, rotate: rotateESCA, wantRefresh: true},
		{name: "fleet-managed agent: Elasticsearch client certificate rotation", fleetManaged: true, rotate: rotateESClientCert, wantRefresh: true},
		{name: "fleet-managed agent below 9.5.8: Elasticsearch CA rotation", version: "9.5.7", fleetManaged: true, rotate: rotateESCA, wantRollout: true},
		{name: "fleet-managed agent below 9.5.8: Elasticsearch client certificate rotation", version: "9.5.7", fleetManaged: true, rotate: rotateESClientCert, wantRollout: true},
		{name: "fleet-managed agent with reloading disabled: Elasticsearch CA rotation", fleetManaged: true, config: reloadDisabled, rotate: rotateESCA, wantRollout: true},
		// the Pods can enroll in another agent policy than the one ECK looks up the outputs of
		{
			name: "fleet-managed agent with an enrollment token set by the user: Elasticsearch CA rotation", fleetManaged: true,
			env: []corev1.EnvVar{{Name: FleetEnrollmentToken, Value: "custom"}}, rotate: rotateESCA, wantRollout: true,
		},
		{
			name: "fleet server with a policy ID set by the user: Elasticsearch CA rotation", fleetServer: true,
			env: []corev1.EnvVar{{Name: FleetServerPolicyID, Value: "other"}}, rotate: rotateESCA, wantRollout: true,
		},
		{name: "fleet-managed agent: Elasticsearch credentials change", fleetManaged: true, rotate: changeESPassword, wantRollout: true, wantRefresh: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agentVersion := tt.version
			if agentVersion == "" {
				agentVersion = "9.5.8"
			}
			policyOutput := tt.policyOutput
			if policyOutput == "" {
				policyOutput = esPolicyOutput
			}
			policyRevision, policyOutputs = 1, map[int]string{1: policyOutput}
			wantRevision := tt.wantRevision
			if wantRevision == 0 && tt.wantRefresh {
				wantRevision = 1
			}

			esAssocConf := &commonv1.AssociationConf{
				URL: esURL, Version: agentVersion,
				AuthSecretName: "es-auth", AuthSecretKey: "agent-user",
				CACertProvided: true, CASecretName: "es-ca",
				ClientCertSecretName: "es-client-cert",
			}
			esRefs := []agentv1alpha1.Output{{Name: "es"}}
			if tt.externalES {
				esRefs = []agentv1alpha1.Output{{SecretName: "es-external"}}
				esAssocConf.AuthSecretName, esAssocConf.AuthSecretKey, esAssocConf.CASecretName = "es-external", "password", "es-external"
			}
			agent := &agentv1alpha1.Agent{
				Name: "agent", Namespace: "ns",
				Spec: agentv1alpha1.AgentSpec{
					Version: agentVersion,
					Deployment: &agentv1alpha1.DeploymentSpec{PodTemplate: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: ContainerName, Env: tt.env}},
					}}},
				},
			}
			if !tt.fleetManaged {
				agent.Spec.ElasticsearchRefs = esRefs
			}
			if tt.config != nil {
				agent.Spec.Config = &commonv1.Config{Data: tt.config}
			}
			objs := []client.Object{
				&corev1.Secret{Name: "es-auth", Namespace: "ns", Data: map[string][]byte{"agent-user": []byte("password")}},
				&corev1.Secret{Name: "es-ca", Namespace: "ns", Data: map[string][]byte{certificates.CAFileName: []byte("ca")}},
				&corev1.Secret{Name: "es-client-cert", Namespace: "ns", Data: map[string][]byte{
					certificates.CertFileName: []byte("cert"), certificates.KeyFileName: []byte("key"),
				}},
				&corev1.Secret{Name: "es-external", Namespace: "ns", Data: map[string][]byte{
					"url": []byte(esURL), "username": []byte("agent-user"), "password": []byte("password"), certificates.CAFileName: []byte("ca"),
				}},
			}

			if tt.fleetServer || tt.fleetManaged {
				srv := httptest.NewServer(fleetAPIHandler(func() (int, map[int]string) { return policyRevision, policyOutputs }))
				defer srv.Close()

				agent.Spec.Mode = agentv1alpha1.AgentFleetMode
				agent.Spec.FleetServerEnabled = tt.fleetServer
				agent.Spec.PolicyID = "p"
				agent.Spec.HTTP.TLS.Client.Authentication = tt.clientAuth
				if !tt.withoutKibanaRef {
					kibanaVersion := tt.kibanaVersion
					if kibanaVersion == "" {
						kibanaVersion = agentVersion
					}
					objs = append(objs, relateToKibana(agent, srv.URL, kibanaVersion))
				}
			}
			if tt.fleetManaged {
				// the Fleet Server holds the Elasticsearch association and is read from the client: set its conf through its annotation
				fleetServer := &agentv1alpha1.Agent{
					Name: "fs", Namespace: "ns",
					Spec: agentv1alpha1.AgentSpec{
						Version:            agentVersion,
						Mode:               agentv1alpha1.AgentFleetMode,
						FleetServerEnabled: true,
						ElasticsearchRefs:  esRefs,
					},
				}
				confJSON, err := json.Marshal(esAssocConf)
				require.NoError(t, err)
				fleetServer.Annotations = map[string]string{fleetServer.GetAssociations()[0].AssociationConfAnnotationName(): string(confJSON)}
				objs = append(objs, fleetServer)

				agent.Spec.FleetServerRef = commonv1.FleetServerSelector{Name: "fs"}
				for _, assoc := range agent.GetAssociations() {
					if assoc.AssociationType() == commonv1.FleetServerAssociationType {
						assoc.SetAssociationConf(&commonv1.AssociationConf{
							URL: "https://fs-agent-http.ns.svc:8220", Version: agentVersion,
							TransitiveESRef: &commonv1.TransitiveESRef{CASecretName: "es-ca", ClientCertSecretName: "es-client-cert"},
						})
					}
				}
			}
			for _, assoc := range agent.GetAssociations() {
				if assoc.AssociationType() == commonv1.ElasticsearchAssociationType {
					assoc.SetAssociationConf(esAssocConf)
				}
			}
			c := k8s.NewFakeClient(append(objs, agent)...)

			configHash := func() string {
				t.Helper()
				// pick up the metadata updated by the previous reconciliation, keeping the association confs set above
				var current agentv1alpha1.Agent
				require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: "ns", Name: "agent"}, &current))
				agent.ResourceVersion, agent.Annotations = current.ResourceVersion, current.Annotations
				results, _ := internalReconcile(Params{
					Context:        t.Context(),
					Client:         c,
					EventRecorder:  toolsevents.NewFakeRecorder(100),
					Watches:        watches.NewDynamicWatches("agent"),
					Agent:          *agent,
					AgentVersion:   version.MustParse(agentVersion),
					LicenseChecker: commonlicense.MockLicenseChecker{EnterpriseEnabled: true},
					OperatorParams: operator.Parameters{CACertRotation: certRotation, CertRotation: certRotation},
				})
				res, err := results.Aggregate()
				require.NoError(t, err)
				// the looked up Fleet outputs are refreshed periodically, without marking the reconciliation as incomplete
				require.Equal(t, tt.wantRefresh, res.RequeueAfter == fleetOutputsRefreshPeriod, "requeue after: %s", res.RequeueAfter)
				reconciled, reason := results.IsReconciled()
				require.True(t, reconciled, reason)
				var deployments appsv1.DeploymentList
				require.NoError(t, c.List(t.Context(), &deployments))
				require.Len(t, deployments.Items, 1)
				hash := deployments.Items[0].Spec.Template.Annotations[ConfigHashAnnotationName]
				require.NotEmpty(t, hash)
				return hash
			}

			before := configHash()
			// a reconciliation without any change keeps the Pods
			require.Equal(t, before, configHash())
			tt.rotate(t, c)
			after := configHash()
			require.Equal(t, tt.wantRollout, before != after, "config hash before: %s, after: %s", before, after)
			// the Fleet outputs stored on the config Secret are the ones of the revision the agents run
			require.Equal(t, wantRevision, cachedFleetOutputs(Params{Context: t.Context(), Client: c, Agent: *agent}).Revision)
		})
	}
}

// Test_internalReconcile_configHashBelowCertHotReload pins the config hash of Agents that do not reload certificates
// from disk to the values computed before certificate hot-reload was supported, so that an operator upgrade does not
// roll their Pods. Only Agents whose hash does not depend on certificates generated by the operator are covered: the
// HTTP certificate of a Fleet Server is issued with a random key.
func Test_internalReconcile_configHashBelowCertHotReload(t *testing.T) {
	scheme.SetupScheme()
	const (
		agentVersion = "9.5.7"
		esURL        = "https://es-es-http.ns.svc:9200"
	)
	certRotation := certificates.RotationParams{Validity: 24 * time.Hour, RotateBefore: time.Hour}

	tests := []struct {
		name string
		// fleetManaged makes the Agent a Fleet-managed Agent enrolled through Kibana to a Fleet Server related to
		// Elasticsearch, instead of a standalone Agent.
		fleetManaged bool
		// externalES references Elasticsearch through a Secret holding its connection settings, instead of a cluster
		// managed by ECK.
		externalES bool
		config     map[string]any
		// wantHash is the config hash computed before certificate hot-reload was supported
		wantHash string
	}{
		{name: "standalone", wantHash: "2464977758"},
		{name: "standalone with a config", config: map[string]any{"agent": map[string]any{"monitoring": map[string]any{"enabled": false}}}, wantHash: "3002818403"},
		{name: "standalone with an external Elasticsearch", externalES: true, wantHash: "2523573821"},
		{name: "fleet-managed agent", fleetManaged: true, wantHash: "1369661876"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			esAssocConf := &commonv1.AssociationConf{
				URL: esURL, Version: agentVersion,
				AuthSecretName: "es-auth", AuthSecretKey: "agent-user",
				CACertProvided: true, CASecretName: "es-ca",
				ClientCertSecretName: "es-client-cert",
			}
			esRefs := []agentv1alpha1.Output{{Name: "es"}}
			if tt.externalES {
				esRefs = []agentv1alpha1.Output{{SecretName: "es-external"}}
				esAssocConf.AuthSecretName, esAssocConf.AuthSecretKey, esAssocConf.CASecretName = "es-external", "password", "es-external"
			}
			agent := &agentv1alpha1.Agent{
				Name: "agent", Namespace: "ns",
				Spec: agentv1alpha1.AgentSpec{
					Version: agentVersion,
					Deployment: &agentv1alpha1.DeploymentSpec{PodTemplate: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: ContainerName}},
					}}},
				},
			}
			if tt.config != nil {
				agent.Spec.Config = &commonv1.Config{Data: tt.config}
			}
			objs := []client.Object{
				&corev1.Secret{Name: "es-auth", Namespace: "ns", Data: map[string][]byte{"agent-user": []byte("password")}},
				&corev1.Secret{Name: "es-ca", Namespace: "ns", Data: map[string][]byte{certificates.CAFileName: []byte("ca")}},
				&corev1.Secret{Name: "es-client-cert", Namespace: "ns", Data: map[string][]byte{
					certificates.CertFileName: []byte("cert"), certificates.KeyFileName: []byte("key"),
				}},
				&corev1.Secret{Name: "es-external", Namespace: "ns", Data: map[string][]byte{
					"url": []byte(esURL), "username": []byte("agent-user"), "password": []byte("password"), certificates.CAFileName: []byte("ca"),
				}},
			}

			if !tt.fleetManaged {
				agent.Spec.ElasticsearchRefs = esRefs
				for _, assoc := range agent.GetAssociations() {
					if assoc.AssociationType() == commonv1.ElasticsearchAssociationType {
						assoc.SetAssociationConf(esAssocConf)
					}
				}
			} else {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/api/fleet/enrollment_api_keys/token" {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					_, _ = io.WriteString(w, `{"item":{"id":"token","active":true,"api_key":"key","policy_id":"p"}}`)
				}))
				defer srv.Close()

				agent.Spec.Mode = agentv1alpha1.AgentFleetMode
				agent.Spec.PolicyID = "p"
				objs = append(objs, relateToKibana(agent, srv.URL, agentVersion))
				agent.Spec.FleetServerRef = commonv1.FleetServerSelector{Name: "fs"}
				for _, assoc := range agent.GetAssociations() {
					if assoc.AssociationType() == commonv1.FleetServerAssociationType {
						assoc.SetAssociationConf(&commonv1.AssociationConf{
							URL: "https://fs-agent-http.ns.svc:8220", Version: agentVersion,
							TransitiveESRef: &commonv1.TransitiveESRef{CASecretName: "es-ca", ClientCertSecretName: "es-client-cert"},
						})
					}
				}
				// the Fleet Server holds the Elasticsearch association and is read from the client: set its conf through its annotation
				fleetServer := &agentv1alpha1.Agent{
					Name: "fs", Namespace: "ns",
					Spec: agentv1alpha1.AgentSpec{
						Version:            agentVersion,
						Mode:               agentv1alpha1.AgentFleetMode,
						FleetServerEnabled: true,
						ElasticsearchRefs:  esRefs,
					},
				}
				confJSON, err := json.Marshal(esAssocConf)
				require.NoError(t, err)
				fleetServer.Annotations = map[string]string{fleetServer.GetAssociations()[0].AssociationConfAnnotationName(): string(confJSON)}
				objs = append(objs, fleetServer)
			}
			c := k8s.NewFakeClient(append(objs, agent)...)

			results, _ := internalReconcile(Params{
				Context:        t.Context(),
				Client:         c,
				EventRecorder:  toolsevents.NewFakeRecorder(100),
				Watches:        watches.NewDynamicWatches("agent"),
				Agent:          *agent,
				AgentVersion:   version.MustParse(agentVersion),
				LicenseChecker: commonlicense.MockLicenseChecker{EnterpriseEnabled: true},
				OperatorParams: operator.Parameters{CACertRotation: certRotation, CertRotation: certRotation},
			})
			_, err := results.Aggregate()
			require.NoError(t, err)
			var deployments appsv1.DeploymentList
			require.NoError(t, c.List(t.Context(), &deployments))
			require.Len(t, deployments.Items, 1)
			gotHash := deployments.Items[0].Spec.Template.Annotations[ConfigHashAnnotationName]
			require.Equal(t, tt.wantHash, gotHash)
		})
	}
}

func Test_internalReconcile_clientAuthWhileFleetUnavailable(t *testing.T) {
	scheme.SetupScheme()

	tests := []struct {
		name         string
		kibanaHealth commonv1.DeploymentHealth
	}{
		{name: "Kibana unavailable", kibanaHealth: commonv1.RedHealth},
		{name: "agent policy revision not deployed", kibanaHealth: commonv1.GreenHealth},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/fleet/enrollment_api_keys/token":
					_, _ = io.WriteString(w, `{"item":{"id":"token","active":true,"api_key":"key","policy_id":"p"}}`)
				case "/api/fleet/agent_policies/p":
					_, _ = io.WriteString(w, `{"item":{"id":"p","revision":1}}`)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			agent := &agentv1alpha1.Agent{
				Name: "agent", Namespace: "ns",
				Annotations: map[string]string{FleetTokenAnnotation: "token"},
				Spec: agentv1alpha1.AgentSpec{
					Version:            "9.5.8",
					Deployment:         &agentv1alpha1.DeploymentSpec{},
					Mode:               agentv1alpha1.AgentFleetMode,
					FleetServerEnabled: true,
					PolicyID:           "p",
					KibanaRef:          commonv1.ObjectSelector{Name: "kb"},
				},
			}
			agent.Spec.HTTP.TLS.Client.Authentication = true
			for _, assoc := range agent.GetAssociations() {
				if assoc.AssociationType() == commonv1.KibanaAssociationType {
					assoc.SetAssociationConf(&commonv1.AssociationConf{URL: srv.URL, Version: "9.5.8"})
				}
			}
			c := k8s.NewFakeClient(agent, &kbv1.Kibana{
				Name: "kb", Namespace: "ns",
				Status: kbv1.KibanaStatus{DeploymentStatus: commonv1.DeploymentStatus{Health: tt.kibanaHealth}},
			})
			certRotation := certificates.RotationParams{Validity: 24 * time.Hour, RotateBefore: time.Hour}

			results, _ := internalReconcile(Params{
				Context:        t.Context(),
				Client:         c,
				EventRecorder:  toolsevents.NewFakeRecorder(100),
				Watches:        watches.NewDynamicWatches("agent"),
				Agent:          *agent,
				AgentVersion:   version.MustParse("9.5.8"),
				LicenseChecker: commonlicense.MockLicenseChecker{EnterpriseEnabled: true},
				OperatorParams: operator.Parameters{CACertRotation: certRotation, CertRotation: certRotation},
			})
			require.True(t, results.HasRequeue())
			// the certificates Fleet Server reloads from disk are reconciled while the Fleet enrollment is pending
			for _, name := range []string{
				certificates.InternalCertsSecretName(Namer, "agent"),
				certificates.OperatorClientCertSecretName(Namer, "agent"),
				certificates.ClientCertTrustBundleSecretName(Namer, "agent"),
			} {
				require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: "ns", Name: name}, &corev1.Secret{}), name)
			}
			var deployments appsv1.DeploymentList
			require.NoError(t, c.List(t.Context(), &deployments))
			require.Empty(t, deployments.Items)
		})
	}
}
