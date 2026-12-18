// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package validation

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation/field"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/license"
	essettings "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

func Test_settingsWarningsAndErrors(t *testing.T) {
	tests := []struct {
		name         string
		es           esv1.Elasticsearch
		wantWarnings []string
		// wantErrorFields are the fields of the expected Invalid errors
		wantErrorFields []string
	}{

		{
			name: "no settings OK",
			es:   es("7.0.0"),
		},
		{
			name: "unsupported setting is a warning",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "7.0.0",
					NodeSets: []esv1.NodeSet{
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									esv1.ClusterInitialMasterNodes: "foo",
								},
							},
							Count: 1,
						},
					},
				},
			},
			wantWarnings: []string{
				"spec.nodeSets[0].config.cluster.initial_master_nodes: " + essettings.UnsupportedConfigMsg,
			},
		},
		{
			name: "unsupported settings in multiple nodes are warnings",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "7.0.0",
					NodeSets: []esv1.NodeSet{
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									esv1.ClusterInitialMasterNodes: "foo",
								},
							},
						},
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									esv1.XPackSecurityTransportSslVerificationMode: "bar",
								},
							},
						},
					},
				},
			},
			wantWarnings: []string{
				"spec.nodeSets[0].config.cluster.initial_master_nodes: " + essettings.UnsupportedConfigMsg,
				"spec.nodeSets[1].config.xpack.security.transport.ssl.verification_mode: " + essettings.UnsupportedConfigMsg,
			},
		},
		{
			name: "non unsupported setting OK",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "7.0.0",
					NodeSets: []esv1.NodeSet{
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									"node.attr.box_type": "foo",
								},
							},
						},
					},
				},
			},
		},
		{
			name: "supported settings with unsupported string prefix OK",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "7.0.0",
					NodeSets: []esv1.NodeSet{
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									esv1.XPackSecurityTransportSslCertificateAuthorities: "foo",
								},
							},
						},
					},
				},
			},
		},
		{
			name: "settings are canonicalized before validation",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "7.0.0",
					NodeSets: []esv1.NodeSet{
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									"cluster": map[string]any{
										"initial_master_nodes": []string{"foo", "bar"},
									},
									"node.attr.box_type": "foo",
								},
							},
						},
					},
				},
			},
			wantWarnings: []string{
				"spec.nodeSets[0].config.cluster.initial_master_nodes: " + essettings.UnsupportedConfigMsg,
			},
		},
		{
			name: "client auth setting optional OK",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "7.0.0",
					NodeSets: []esv1.NodeSet{
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									esv1.XPackSecurityHttpSslClientAuthentication: "optional",
								},
							},
						},
					},
				},
			},
		},
		{
			name: "client auth setting required is a warning",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "7.0.0",
					NodeSets: []esv1.NodeSet{
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									esv1.XPackSecurityHttpSslClientAuthentication: "required",
								},
							},
						},
					},
				},
			},
			wantWarnings: []string{
				"spec.nodeSets[0].config.xpack.security.http.ssl.client_authentication: " + essettings.UnsupportedClientAuthenticationMsg,
			},
		},
		{
			name: "reserved eck_managed_pki realm name (flat key) is rejected",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "9.6.0",
					Auth:    esv1.Auth{PKI: esv1.PKIRealm{Enabled: true}},
					NodeSets: []esv1.NodeSet{
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									esv1.XPackSecurityAuthcRealmsPKIECKPKIOrder: 1,
								},
							},
						},
					},
				},
			},
			wantErrorFields: []string{
				"spec.nodeSets[0].config.xpack.security.authc.realms.pki.eck_managed_pki",
			},
		},
		{
			name: "reserved eck_managed_pki realm name (nested key) is rejected",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "9.6.0",
					Auth:    esv1.Auth{PKI: esv1.PKIRealm{Enabled: true}},
					NodeSets: []esv1.NodeSet{
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									"xpack": map[string]any{
										"security": map[string]any{
											"authc": map[string]any{
												"realms": map[string]any{
													"pki": map[string]any{
														"eck_managed_pki": map[string]any{"order": 1},
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			wantErrorFields: []string{
				"spec.nodeSets[0].config.xpack.security.authc.realms.pki.eck_managed_pki",
			},
		},
		{
			name: "other pki realm name is allowed",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "9.6.0",
					Auth:    esv1.Auth{PKI: esv1.PKIRealm{Enabled: true}},
					NodeSets: []esv1.NodeSet{
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									"xpack.security.authc.realms.pki.my_pki.order": 2,
								},
							},
						},
					},
				},
			},
		},
		{
			name: "reserved eck_managed_pki realm order is rejected",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "9.6.0",
					Auth:    esv1.Auth{PKI: esv1.PKIRealm{Enabled: true}},
					NodeSets: []esv1.NodeSet{
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									"xpack.security.authc.realms.jwt.my_jwt.order": commonv1.ECKPKIRealmOrder,
								},
							},
						},
					},
				},
			},
			wantErrorFields: []string{
				"spec.nodeSets[0].config.xpack.security.authc.realms.jwt.my_jwt.order",
			},
		},
		{
			name: "eck_managed_pki realm name is allowed when PKI is disabled",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "9.6.0",
					NodeSets: []esv1.NodeSet{
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									esv1.XPackSecurityAuthcRealmsPKIECKPKIOrder: 1,
								},
							},
						},
					},
				},
			},
		},
		{
			name: "eck_managed_pki realm order is allowed when PKI is disabled",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "9.6.0",
					NodeSets: []esv1.NodeSet{
						{
							Config: &commonv1.Config{
								Data: map[string]any{
									"xpack.security.authc.realms.jwt.my_jwt.order": commonv1.ECKPKIRealmOrder,
								},
							},
						},
					},
				},
			},
		},
		{
			name: "unparseable config is rejected",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "9.6.0",
					NodeSets: []esv1.NodeSet{
						{Config: &commonv1.Config{Data: map[string]any{"a": "b", "a.c": "d"}}},
					},
				},
			},
			wantErrorFields: []string{"spec.nodeSets[0].config"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			admissionWarnings, errs := settingsWarningsAndErrors(tt.es)
			require.Equal(t, tt.wantWarnings, []string(admissionWarnings))
			var errorFields []string
			for _, e := range errs {
				require.Equal(t, field.ErrorTypeInvalid, e.Type, "error: %v", e)
				errorFields = append(errorFields, e.Field)
			}
			require.Equal(t, tt.wantErrorFields, errorFields)
		})
	}
}

func Test_validateReservedPKIRealmInPolicyConfig(t *testing.T) {
	policyConfigSecret := func(config string) *corev1.Secret {
		return &corev1.Secret{
			Name:      esv1.StackConfigElasticsearchConfigSecretName("es"),
			Namespace: "ns",
			Data:      map[string][]byte{esv1.StackConfigElasticsearchConfigKey: []byte(config)},
		}
	}
	mkES := func(pkiEnabled bool) esv1.Elasticsearch {
		return esv1.Elasticsearch{
			Name:      "es",
			Namespace: "ns",
			Spec: esv1.ElasticsearchSpec{
				Version:  "9.6.0",
				HTTP:     commonv1.HTTPConfigWithClientOptions{TLS: commonv1.TLSWithClientOptions{Client: commonv1.ClientOptions{Authentication: true}}},
				Auth:     esv1.Auth{PKI: esv1.PKIRealm{Enabled: pkiEnabled}},
				NodeSets: []esv1.NodeSet{{Name: "default", Count: 1}},
			},
		}
	}
	reservedOrder := policyConfigSecret(`{"xpack.security.authc.realms.jwt.my_jwt.order":2147483647}`)

	tests := []struct {
		name     string
		es       esv1.Elasticsearch
		secret   *corev1.Secret
		wantErrs []string
	}{
		{
			name: "PKI enabled without policy config",
			es:   mkES(true),
		},
		{
			name:   "PKI enabled with policy config not clashing with the realm",
			es:     mkES(true),
			secret: policyConfigSecret(`{"xpack.security.authc.realms.jwt.my_jwt.order":1}`),
		},
		{
			name:     "PKI enabled with policy config using the reserved realm order",
			es:       mkES(true),
			secret:   reservedOrder,
			wantErrs: []string{"realm order 2147483647 is reserved for the ECK-managed PKI realm eck_managed_pki"},
		},
		{
			name:     "PKI enabled with policy config under the reserved realm name",
			es:       mkES(true),
			secret:   policyConfigSecret(`{"xpack.security.authc.realms.pki.eck_managed_pki.order":1}`),
			wantErrs: []string{"realm name eck_managed_pki is reserved for ECK-managed PKI authentication"},
		},
		{
			name:   "PKI disabled with policy config using the reserved realm order",
			es:     mkES(false),
			secret: reservedOrder,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := k8s.NewFakeClient()
			if tt.secret != nil {
				c = k8s.NewFakeClient(tt.secret)
			}
			errs, err := validateReservedPKIRealmInPolicyConfig(t.Context(), c, tt.es)
			require.NoError(t, err)
			require.Len(t, errs, len(tt.wantErrs), "unexpected errors: %v", errs)
			for i, wantErr := range tt.wantErrs {
				require.Equal(t, "spec.auth.pki.enabled", errs[i].Field)
				require.Contains(t, errs[i].Detail, wantErr)
			}

			// ValidateElasticsearch must deny the resource with the same errors.
			_, err = ValidateElasticsearch(t.Context(), c, tt.es, &license.MockLicenseChecker{EnterpriseEnabled: true}, nil)
			var errMsg string
			if err != nil {
				errMsg = err.Error()
			}
			require.Equal(t, len(tt.wantErrs) > 0, err != nil, "unexpected error state: %v", err)
			for _, wantErr := range tt.wantErrs {
				require.Contains(t, errMsg, wantErr)
			}
		})
	}
}

func Test_validZoneAwarenessAffinityWarnings(t *testing.T) {
	requiredAffinityWithExpression := func(key string, operator corev1.NodeSelectorOperator) *corev1.Affinity {
		return &corev1.Affinity{
			NodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{Key: key, Operator: operator, Values: []string{"a"}},
							},
						},
					},
				},
			},
		}
	}

	topologyExprPath := func(nodeSetIndex int) string {
		return field.NewPath("spec").Child("nodeSets").Index(nodeSetIndex).Child("podTemplate", "spec", "affinity", "nodeAffinity", "requiredDuringSchedulingIgnoredDuringExecution", "nodeSelectorTerms").Index(0).Child("matchExpressions").Index(0).String()
	}

	tests := []struct {
		name           string
		es             esv1.Elasticsearch
		expectedFields []string
	}{
		{
			name: "warns on not-in for zone-aware nodeset topology key",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					NodeSets: []esv1.NodeSet{
						{
							Name:          "za",
							ZoneAwareness: &esv1.ZoneAwareness{},
							PodTemplate: corev1.PodTemplateSpec{
								Spec: corev1.PodSpec{
									Affinity: requiredAffinityWithExpression(esv1.DefaultZoneAwarenessTopologyKey, corev1.NodeSelectorOpNotIn),
								},
							},
						},
					},
				},
			},
			expectedFields: []string{topologyExprPath(0)},
		},
		{
			name: "warns on not-in for non-zone-aware nodeset in zone-aware cluster",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					NodeSets: []esv1.NodeSet{
						{
							Name: "za",
							ZoneAwareness: &esv1.ZoneAwareness{
								TopologyKey: "topology.custom.io/rack",
							},
						},
						{
							Name: "plain",
							PodTemplate: corev1.PodTemplateSpec{
								Spec: corev1.PodSpec{
									Affinity: requiredAffinityWithExpression("topology.custom.io/rack", corev1.NodeSelectorOpNotIn),
								},
							},
						},
					},
				},
			},
			expectedFields: []string{topologyExprPath(1)},
		},
		{
			name: "does not warn when no nodeset enables zone awareness",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					NodeSets: []esv1.NodeSet{
						{
							Name: "plain",
							PodTemplate: corev1.PodTemplateSpec{
								Spec: corev1.PodSpec{
									Affinity: requiredAffinityWithExpression(esv1.DefaultZoneAwarenessTopologyKey, corev1.NodeSelectorOpNotIn),
								},
							},
						},
					},
				},
			},
		},
		{
			name: "does not warn on unrelated key",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					NodeSets: []esv1.NodeSet{
						{
							Name:          "za",
							ZoneAwareness: &esv1.ZoneAwareness{},
							PodTemplate: corev1.PodTemplateSpec{
								Spec: corev1.PodSpec{
									Affinity: requiredAffinityWithExpression("nodepool", corev1.NodeSelectorOpNotIn),
								},
							},
						},
					},
				},
			},
		},
		{
			name: "warns on does-not-exist on default zone-awareness topology key",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					NodeSets: []esv1.NodeSet{
						{
							Name:          "za",
							ZoneAwareness: &esv1.ZoneAwareness{},
							PodTemplate: corev1.PodTemplateSpec{
								Spec: corev1.PodSpec{
									Affinity: requiredAffinityWithExpression(esv1.DefaultZoneAwarenessTopologyKey, corev1.NodeSelectorOpDoesNotExist),
								},
							},
						},
					},
				},
			},
			expectedFields: []string{topologyExprPath(0)},
		},
		{
			name: "warns on does-not-exist on non-zone-aware nodeset in zone-aware cluster",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					NodeSets: []esv1.NodeSet{
						{
							Name: "za",
							ZoneAwareness: &esv1.ZoneAwareness{
								TopologyKey: "topology.custom.io/rack",
							},
						},
						{
							Name: "plain",
							PodTemplate: corev1.PodTemplateSpec{
								Spec: corev1.PodSpec{
									Affinity: requiredAffinityWithExpression("topology.custom.io/rack", corev1.NodeSelectorOpDoesNotExist),
								},
							},
						},
					},
				},
			},
			expectedFields: []string{topologyExprPath(1)},
		},
		{
			name: "does not warn on does-not-exist when no nodeset enables zone awareness",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					NodeSets: []esv1.NodeSet{
						{
							Name: "plain",
							PodTemplate: corev1.PodTemplateSpec{
								Spec: corev1.PodSpec{
									Affinity: requiredAffinityWithExpression(esv1.DefaultZoneAwarenessTopologyKey, corev1.NodeSelectorOpDoesNotExist),
								},
							},
						},
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			warnings := validZoneAwarenessAffinityWarnings(tt.es)
			actualFields := make([]string, len(warnings))
			for i, warning := range warnings {
				actualFields[i] = warning.Field
			}
			assert.ElementsMatch(t, tt.expectedFields, actualFields)
		})
	}
}

func Test_shorthandResourcesOverrideWarning(t *testing.T) {
	cpu := resource.MustParse("500m")
	memory := resource.MustParse("1Gi")

	// nodeSet is a small helper to build a NodeSet with a main container carrying the given resources.
	nodeSet := func(name string, shorthand commonv1.Resources, containerName string, containerResources corev1.ResourceRequirements) esv1.NodeSet {
		return esv1.NodeSet{
			Name:      name,
			Resources: esv1.NodeSetResources{Resources: shorthand},
			PodTemplate: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: containerName, Resources: containerResources},
					},
				},
			},
		}
	}

	tests := []struct {
		name     string
		es       esv1.Elasticsearch
		warnings int
	}{
		{
			name: "no warning when shorthand resources do not overlap pod template",
			es: esv1.Elasticsearch{Spec: esv1.ElasticsearchSpec{NodeSets: []esv1.NodeSet{
				nodeSet(
					"default",
					commonv1.Resources{Requests: commonv1.ResourceAllocations{CPU: &cpu}},
					esv1.ElasticsearchContainerName,
					corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceMemory: memory}},
				),
			}}},
			warnings: 0,
		},
		{
			name: "warning when shorthand requests.cpu overlaps pod template",
			es: esv1.Elasticsearch{Spec: esv1.ElasticsearchSpec{NodeSets: []esv1.NodeSet{
				nodeSet(
					"default",
					commonv1.Resources{Requests: commonv1.ResourceAllocations{CPU: &cpu}},
					esv1.ElasticsearchContainerName,
					corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: cpu}},
				),
			}}},
			warnings: 1,
		},
		{
			name: "warning when shorthand requests.memory overlaps pod template",
			es: esv1.Elasticsearch{Spec: esv1.ElasticsearchSpec{NodeSets: []esv1.NodeSet{
				nodeSet(
					"default",
					commonv1.Resources{Requests: commonv1.ResourceAllocations{Memory: &memory}},
					esv1.ElasticsearchContainerName,
					corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceMemory: memory}},
				),
			}}},
			warnings: 1,
		},
		{
			name: "warning when shorthand limits.cpu overlaps pod template",
			es: esv1.Elasticsearch{Spec: esv1.ElasticsearchSpec{NodeSets: []esv1.NodeSet{
				nodeSet(
					"default",
					commonv1.Resources{Limits: commonv1.ResourceAllocations{CPU: &cpu}},
					esv1.ElasticsearchContainerName,
					corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceCPU: cpu}},
				),
			}}},
			warnings: 1,
		},
		{
			name: "warning when shorthand limits.memory overlaps pod template",
			es: esv1.Elasticsearch{Spec: esv1.ElasticsearchSpec{NodeSets: []esv1.NodeSet{
				nodeSet(
					"default",
					commonv1.Resources{Limits: commonv1.ResourceAllocations{Memory: &memory}},
					esv1.ElasticsearchContainerName,
					corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: memory}},
				),
			}}},
			warnings: 1,
		},
		{
			name: "no warning when main container is absent from pod template",
			es: esv1.Elasticsearch{Spec: esv1.ElasticsearchSpec{NodeSets: []esv1.NodeSet{
				nodeSet(
					"default",
					commonv1.Resources{Requests: commonv1.ResourceAllocations{CPU: &cpu}},
					"not-"+esv1.ElasticsearchContainerName,
					corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: cpu}},
				),
			}}},
			warnings: 0,
		},
		{
			name: "multiple NodeSets - warning only emitted for overlapping one",
			es: esv1.Elasticsearch{Spec: esv1.ElasticsearchSpec{NodeSets: []esv1.NodeSet{
				nodeSet(
					"clean",
					commonv1.Resources{Requests: commonv1.ResourceAllocations{CPU: &cpu}},
					esv1.ElasticsearchContainerName,
					corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceMemory: memory}},
				),
				nodeSet(
					"overlapping",
					commonv1.Resources{Requests: commonv1.ResourceAllocations{Memory: &memory}},
					esv1.ElasticsearchContainerName,
					corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceMemory: memory}},
				),
			}}},
			warnings: 1,
		},
		{
			name: "multiple NodeSets - warning emitted for every overlapping NodeSet",
			es: esv1.Elasticsearch{Spec: esv1.ElasticsearchSpec{NodeSets: []esv1.NodeSet{
				nodeSet(
					"cpu-overlap",
					commonv1.Resources{Requests: commonv1.ResourceAllocations{CPU: &cpu}},
					esv1.ElasticsearchContainerName,
					corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: cpu}},
				),
				nodeSet(
					"limits-memory-overlap",
					commonv1.Resources{Limits: commonv1.ResourceAllocations{Memory: &memory}},
					esv1.ElasticsearchContainerName,
					corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: memory}},
				),
			}}},
			warnings: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actualWarnings := shorthandResourcesOverrideWarning(tt.es)
			require.Len(t, actualWarnings, tt.warnings)
			for _, w := range actualWarnings {
				assert.Contains(t, w.Detail, "overrides")
			}
		})
	}
}

// Test_shorthandResourcesOverrideWarning_autoscaled checks that NodeSets driven by an autoscaling
// policy are NOT exempt from the warning. The shorthand there is written by the autoscaling
// controller, so the values being shadowed are the user's own, and this is precisely the case the
// autoscaling contract asks charts to avoid. Removing the container resources from the manifest
// clears the warning without turning autoscaling off.
//
// The warning is deliberately blind to autoscaling: it reports the overlap wherever it finds it,
// which is why no client is needed to compute it.
func Test_shorthandResourcesOverrideWarning_autoscaled(t *testing.T) {
	cpu := resource.MustParse("500m")
	es := esv1.Elasticsearch{
		Name: "es", Namespace: "ns",
		Spec: esv1.ElasticsearchSpec{
			Version: "8.16.0",
			// "data" is the tier a policy would target; "master" stands in for a hand-managed one.
			NodeSets: []esv1.NodeSet{
				nodeSetWithShorthandAndContainer("autoscaled", "data", cpu),
				nodeSetWithShorthandAndContainer("manual", "master", cpu),
			},
		},
	}

	got := shorthandResourcesOverrideWarning(es)
	require.Len(t, got, 2, "an autoscaled NodeSet must warn just like a hand-managed one")
	assert.Contains(t, got[0].Field, "nodeSets[0]")
	assert.Contains(t, got[1].Field, "nodeSets[1]")
}

func nodeSetWithShorthandAndContainer(name, role string, cpu resource.Quantity) esv1.NodeSet {
	return esv1.NodeSet{
		Name:   name,
		Config: &commonv1.Config{Data: map[string]any{"node.roles": []string{role}}},
		Resources: esv1.NodeSetResources{Resources: commonv1.Resources{
			Requests: commonv1.ResourceAllocations{CPU: &cpu},
		}},
		PodTemplate: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name:      esv1.ElasticsearchContainerName,
			Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: cpu}},
		}}}},
	}
}

func Test_pluginsWarnings(t *testing.T) {
	icu := &esv1.PluginsSpec{Items: []esv1.Plugin{{ID: "analysis-icu"}}}
	withInitContainers := func(containers ...corev1.Container) esv1.NodeSet {
		return esv1.NodeSet{
			Name: "default",
			PodTemplate: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{InitContainers: containers},
			},
		}
	}
	installPlugins := corev1.Container{
		Name:    "install-plugins",
		Command: []string{"sh", "-c", "bin/elasticsearch-plugin remove --purge analysis-icu; bin/elasticsearch-plugin install --batch analysis-icu"},
	}
	installPluginsArgs := corev1.Container{
		Name:    "install-plugins-args",
		Command: []string{"sh", "-c"},
		Args:    []string{"bin/elasticsearch-plugin install --batch analysis-icu"},
	}
	sysctl := corev1.Container{
		Name:    "sysctl",
		Command: []string{"sh", "-c", "sysctl -w vm.max_map_count=262144"},
	}
	tests := []struct {
		name       string
		spec       esv1.ElasticsearchSpec
		wantFields []string
	}{
		{
			name: "no plugins: no warnings",
			spec: esv1.ElasticsearchSpec{
				NodeSets: []esv1.NodeSet{withInitContainers(installPlugins)},
			},
			wantFields: nil,
		},
		{
			name: "plugins without conflicts",
			spec: esv1.ElasticsearchSpec{
				Plugins:  icu,
				Image:    "my-registry/elasticsearch:9.2.0",
				NodeSets: []esv1.NodeSet{withInitContainers(sysctl)},
			},
			wantFields: nil,
		},
		{
			name: "plugins with init containers running elasticsearch-plugin",
			spec: esv1.ElasticsearchSpec{
				Plugins: icu,
				NodeSets: []esv1.NodeSet{
					withInitContainers(sysctl, installPlugins),
					withInitContainers(installPluginsArgs),
				},
			},
			wantFields: []string{
				"spec.nodeSets[0].podTemplate.spec.initContainers[1]",
				"spec.nodeSets[1].podTemplate.spec.initContainers[0]",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotFields []string
			for _, err := range pluginsWarnings(esv1.Elasticsearch{Spec: tt.spec}) {
				gotFields = append(gotFields, err.Field)
			}
			require.Equal(t, tt.wantFields, gotFields)
		})
	}
}

func Test_masterDiscoveryNodeSetNameWarning(t *testing.T) {
	tests := []struct {
		name      string
		nodeSets  []esv1.NodeSet
		wantField string
	}{
		{name: "no conflict: no warning", nodeSets: []esv1.NodeSet{{Name: "masters"}, {Name: "data"}}},
		{
			name:      "a nodeSet has the name of the master discovery service: warning",
			nodeSets:  []esv1.NodeSet{{Name: "masters"}, {Name: "master-discovery"}},
			wantField: "spec.nodeSets[1].name",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := esv1.Elasticsearch{Name: "es", Namespace: "ns", Spec: esv1.ElasticsearchSpec{NodeSets: tt.nodeSets}}
			warnings := masterDiscoveryNodeSetNameWarning(es)
			if tt.wantField == "" {
				require.Empty(t, warnings)
				return
			}
			require.Len(t, warnings, 1)
			require.Equal(t, tt.wantField, warnings[0].Field)
			require.Equal(t, masterDiscoveryNodeSetNameWarningMsg, warnings[0].Detail)
		})
	}
}
