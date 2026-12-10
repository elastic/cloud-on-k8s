// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package nodespec

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"testing"

	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"

	"github.com/gkampitakis/go-snaps/snaps"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	policyv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/stackconfigpolicy/v1alpha1"
	commonannotation "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/annotation"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/hash"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/keystore"
	common "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/volume"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/initcontainer"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/label"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/stackconfig"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

type esSampleBuilder struct {
	userConfig              map[string]any
	esAdditionalAnnotations map[string]string
	keystoreResources       *keystore.Resources
	transportCertsDisabled  bool
	version                 string
}

func newEsSampleBuilder() *esSampleBuilder {
	return &esSampleBuilder{}
}

func (esb *esSampleBuilder) build() esv1.Elasticsearch {
	es := sampleES.DeepCopy()
	maps.Copy(es.Annotations, esb.esAdditionalAnnotations)
	if esb.userConfig != nil {
		es.Spec.NodeSets[0].Config = &commonv1.Config{Data: esb.userConfig}
	}
	if esb.version != "" {
		es.Spec.Version = esb.version
	}
	es.Spec.Transport.TLS.SelfSignedCertificates = &esv1.SelfSignedTransportCertificates{Disabled: esb.transportCertsDisabled}
	return *es
}

func (esb *esSampleBuilder) withVersion(version string) *esSampleBuilder {
	esb.version = version
	return esb
}

func (esb *esSampleBuilder) withUserConfig(userConfig map[string]any) *esSampleBuilder {
	esb.userConfig = userConfig
	return esb
}

func (esb *esSampleBuilder) addEsAnnotations(esAnnotations map[string]string) *esSampleBuilder {
	esb.esAdditionalAnnotations = esAnnotations
	return esb
}

func (esb *esSampleBuilder) withKeystoreResources(keystoreResources *keystore.Resources) *esSampleBuilder {
	esb.keystoreResources = keystoreResources
	return esb
}

func (esb *esSampleBuilder) withTransportCertsDisabled(disabled bool) *esSampleBuilder {
	esb.transportCertsDisabled = disabled
	return esb
}

var sampleES = esv1.Elasticsearch{
	Namespace: "namespace",
	Name:      "name",
	Labels: map[string]string{
		"cluster-label-name": "cluster-label-value",
	},
	Annotations: map[string]string{
		"cluster-annotation-name": "cluster-annotation-value",
	},
	Spec: esv1.ElasticsearchSpec{
		Version: "7.2.0",
		NodeSets: []esv1.NodeSet{
			{
				Name:  "nodeset-1",
				Count: 2,
				Config: &commonv1.Config{
					Data: map[string]any{
						"node.attr.foo": "bar",
						"node.master":   "true",
						"node.data":     "false",
					},
				},
				PodTemplate: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{
						Labels: map[string]string{
							"pod-template-label-name": "pod-template-label-value",
						},
						Annotations: map[string]string{
							"pod-template-annotation-name": "pod-template-annotation-value",
						},
					},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{
								Name: "additional-container",
							},
							{
								Name: "elasticsearch",
								Env: []corev1.EnvVar{
									{
										Name:  "my-env",
										Value: "my-value",
									},
								},
							},
						},
						InitContainers: []corev1.Container{
							{
								Name: "additional-init-container",
							},
						},
					},
				},
				VolumeClaimTemplates: []corev1.PersistentVolumeClaim{},
			},
			{
				Name:  "nodeset-1",
				Count: 2,
			},
		},
	},
}

func TestBuildPodTemplateSpecWithDefaultSecurityContext(t *testing.T) {
	for _, tt := range []struct {
		name                string
		version             version.Version
		setDefaultFSGroup   bool
		userSecurityContext *corev1.PodSecurityContext
		wantSecurityContext *corev1.PodSecurityContext
	}{
		{
			name:                "pre-8.0, setting off, no user context",
			version:             version.MustParse("7.8.0"),
			setDefaultFSGroup:   false,
			userSecurityContext: nil,
			wantSecurityContext: nil,
		},
		{
			name:                "pre-8.0, setting off, user context",
			version:             version.MustParse("7.8.0"),
			setDefaultFSGroup:   false,
			userSecurityContext: &corev1.PodSecurityContext{FSGroup: new(int64(123))},
			wantSecurityContext: &corev1.PodSecurityContext{FSGroup: new(int64(123))},
		},
		{
			name:                "pre-8.0, setting on, no user context",
			version:             version.MustParse("7.8.0"),
			setDefaultFSGroup:   true,
			userSecurityContext: nil,
			wantSecurityContext: nil,
		},
		{
			name:                "pre-8.0, setting on, user context",
			version:             version.MustParse("7.8.0"),
			setDefaultFSGroup:   true,
			userSecurityContext: &corev1.PodSecurityContext{FSGroup: new(int64(123))},
			wantSecurityContext: &corev1.PodSecurityContext{FSGroup: new(int64(123))},
		},
		{
			name:                "8.0+, setting off, no user context",
			version:             version.MustParse("8.0.0"),
			setDefaultFSGroup:   false,
			userSecurityContext: nil,
			wantSecurityContext: nil,
		},
		{
			name:                "8.0+, setting off, user context",
			version:             version.MustParse("8.0.0"),
			setDefaultFSGroup:   false,
			userSecurityContext: &corev1.PodSecurityContext{FSGroup: new(int64(123))},
			wantSecurityContext: &corev1.PodSecurityContext{FSGroup: new(int64(123))},
		},
		{
			name:                "8.0+, setting on, no user context",
			version:             version.MustParse("8.0.0"),
			setDefaultFSGroup:   true,
			userSecurityContext: nil,
			wantSecurityContext: &corev1.PodSecurityContext{
				FSGroup: new(int64(1000)),
				SeccompProfile: &corev1.SeccompProfile{
					Type: corev1.SeccompProfileTypeRuntimeDefault,
				},
			},
		},
		{
			name:                "8.0+, setting on, user context",
			version:             version.MustParse("8.0.0"),
			setDefaultFSGroup:   true,
			userSecurityContext: &corev1.PodSecurityContext{FSGroup: new(int64(123))},
			wantSecurityContext: &corev1.PodSecurityContext{FSGroup: new(int64(123))},
		},
		{
			name:                "8.0+, setting on, empty user context",
			version:             version.MustParse("8.0.0"),
			setDefaultFSGroup:   true,
			userSecurityContext: &corev1.PodSecurityContext{},
			wantSecurityContext: &corev1.PodSecurityContext{},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			es := newEsSampleBuilder().build()
			es.Spec.Version = tt.version.String()
			es.Spec.NodeSets[0].PodTemplate.Spec.SecurityContext = tt.userSecurityContext

			cfg, err := settings.NewMergedESConfig(es.Name, tt.version, corev1.IPv4Protocol, es.Spec.HTTP, *es.Spec.NodeSets[0].Config, nil, false, false, false, false, false)
			require.NoError(t, err)

			client := k8s.NewFakeClient(&corev1.ConfigMap{Namespace: es.Namespace, Name: esv1.ScriptsConfigMap(es.Name)})
			actual, err := BuildPodTemplateSpec(context.Background(), client, es, es.Spec.NodeSets[0], cfg, nil, tt.setDefaultFSGroup, stackconfig.PolicyConfig{}, metadata.Metadata{}, "", false)
			require.NoError(t, err)
			require.Equal(t, tt.wantSecurityContext, actual.Spec.SecurityContext)
		})
	}
}

func TestBuildPodTemplateSpec(t *testing.T) {
	// 7.20 fixtures
	sampleES := newEsSampleBuilder().build()
	policyEsConfig := common.MustCanonicalConfig(map[string]any{
		"logger.org.elasticsearch.discovery": "DEBUG",
	})
	secretMounts := []policyv1alpha1.SecretMount{{
		SecretName: "test-es-secretname",
		MountPath:  "/usr/test",
	}}
	elasticsearchConfigAndMountsHash := hash.HashObject([]any{policyEsConfig, secretMounts})
	policyConfig := stackconfig.PolicyConfig{
		ElasticsearchConfig: policyEsConfig,
		AdditionalVolumes: []volume.VolumeLike{
			volume.NewSecretVolumeWithMountPath("test-es-secretname", "test-es-secretname", "/usr/test"),
		},
		PolicyAnnotations: map[string]string{
			commonannotation.ElasticsearchConfigAndSecretMountsHashAnnotation: elasticsearchConfigAndMountsHash,
		},
	}
	// shared fixture
	scriptsConfigMap := &corev1.ConfigMap{Namespace: sampleES.Namespace, Name: esv1.ScriptsConfigMap(sampleES.Name)}

	type args struct {
		client                    k8s.Client
		es                        esv1.Elasticsearch
		keystoreResources         *keystore.Resources
		setDefaultSecurityContext bool
		policyConfig              stackconfig.PolicyConfig
	}
	tests := []struct {
		name    string
		args    args
		wantErr bool
	}{
		{
			name: "v7.20",
			args: args{
				client:                    k8s.NewFakeClient(scriptsConfigMap),
				es:                        sampleES,
				keystoreResources:         &keystore.Resources{},
				setDefaultSecurityContext: false,
				policyConfig:              policyConfig,
			},
			wantErr: false,
		},
		{
			name: "v8.14.0",
			args: args{
				client: k8s.NewFakeClient(scriptsConfigMap),
				es:     newEsSampleBuilder().withVersion("8.14.0").build(),
			},
			wantErr: false,
		},
		{
			name: "failing client",
			args: args{
				client: k8s.NewFailingClient(errors.New("should fail")),
				es:     newEsSampleBuilder().withVersion("8.14.0").build(),
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := tt.args.es
			nodeSet := es.Spec.NodeSets[0]

			ver, err := version.Parse(es.Spec.Version)
			require.NoError(t, err)

			cfg, err := settings.NewMergedESConfig(es.Name, ver, corev1.IPv4Protocol, es.Spec.HTTP, *nodeSet.Config, tt.args.policyConfig.ElasticsearchConfig, false, false, nodeSet.ZoneAwareness != nil, false, false)
			require.NoError(t, err)

			actual, err := BuildPodTemplateSpec(context.Background(), tt.args.client, es, es.Spec.NodeSets[0], cfg, tt.args.keystoreResources, tt.args.setDefaultSecurityContext, tt.args.policyConfig, metadata.Metadata{}, "", false)
			if (err != nil) != tt.wantErr {
				t.Errorf("BuildPodTemplateSpec wantErr %v got %v", tt.wantErr, err)
			}

			// render as JSON for easier diff debugging
			gotJSON, err := json.MarshalIndent(&actual, " ", " ")
			require.NoError(t, err)
			snaps.MatchJSON(t, gotJSON)
		})
	}
}

func Test_buildAnnotations(t *testing.T) {
	type args struct {
		cfg                          map[string]any
		esAnnotations                map[string]string
		keystoreResources            *keystore.Resources
		scriptsContent               string
		policyAnnotations            map[string]string
		transportCertsDisabled       bool
		podsRestartTriggerAnnotation string
	}
	tests := []struct {
		name                   string
		args                   args
		expectedAnnotations    map[string]string
		notExpectedAnnotations []string
		wantErr                bool
	}{
		{
			name: "Sample Elasticsearch resource",
			expectedAnnotations: map[string]string{
				"elasticsearch.k8s.elastic.co/config-hash": "3089472956",
			},
		},
		{
			name: "Updated configuration",
			args: args{
				cfg: map[string]any{
					"node.attr.foo": "bar",
					"node.master":   "false",
					"node.data":     "true",
				},
			},
			expectedAnnotations: map[string]string{
				"elasticsearch.k8s.elastic.co/config-hash": "1067885408",
			},
		},
		{
			name: "Simple Elasticsearch resource, with downward node labels",
			args: args{
				esAnnotations: map[string]string{"eck.k8s.elastic.co/downward-node-labels": "topology.kubernetes.io/zone"},
			},
			expectedAnnotations: map[string]string{
				"elasticsearch.k8s.elastic.co/config-hash": "3370858576",
			},
		},
		{
			name: "Simple Elasticsearch resource, with other downward node labels",
			args: args{
				esAnnotations: map[string]string{"eck.k8s.elastic.co/downward-node-labels": "topology.kubernetes.io/zone,topology.kubernetes.io/region"},
			},
			expectedAnnotations: map[string]string{
				"elasticsearch.k8s.elastic.co/config-hash": "909392898",
			},
		},
		{
			name: "hash stable with rendered script and non-alphabetical downward node labels",
			args: args{
				esAnnotations: map[string]string{"eck.k8s.elastic.co/downward-node-labels": "topology.kubernetes.io/zone,topology.kubernetes.io/region"},
				scriptsContent: func() string {
					es := newEsSampleBuilder().addEsAnnotations(map[string]string{
						"eck.k8s.elastic.co/downward-node-labels": "topology.kubernetes.io/zone,topology.kubernetes.io/region",
					}).build()
					script, err := initcontainer.RenderPrepareFsScript(es.DownwardNodeLabels(), es.HasPlugins())
					if err != nil {
						panic(err)
					}
					return script
				}(),
			},
			expectedAnnotations: map[string]string{
				"elasticsearch.k8s.elastic.co/config-hash": "3933275242",
			},
		},
		{
			name: "With keystore and scripts content",
			args: args{
				keystoreResources: &keystore.Resources{
					Hash: "42",
				},
				scriptsContent: "scripts content",
			},
			expectedAnnotations: map[string]string{
				"elasticsearch.k8s.elastic.co/config-hash": "4033676039",
			},
		},
		{
			name: "With another keystore version",
			args: args{
				keystoreResources: &keystore.Resources{
					Hash: "43",
				},
				scriptsContent: "scripts content",
			},
			expectedAnnotations: map[string]string{
				"elasticsearch.k8s.elastic.co/config-hash": "4016898420",
			},
		},
		{
			name: "With another script version",
			args: args{
				keystoreResources: &keystore.Resources{
					Hash: "42",
				},
				scriptsContent: "another scripts content",
			},
			expectedAnnotations: map[string]string{
				"elasticsearch.k8s.elastic.co/config-hash": "3413674748",
			},
		},
		{
			name: "With keystore password secret hash",
			args: args{
				keystoreResources: &keystore.Resources{
					Hash:                       "42",
					KeystorePasswordSecretHash: "100",
				},
				scriptsContent: "scripts content",
			},
			expectedAnnotations: map[string]string{
				"elasticsearch.k8s.elastic.co/config-hash": "2418629362",
			},
		},
		{
			name: "With another keystore password secret hash",
			args: args{
				keystoreResources: &keystore.Resources{
					Hash:                       "42",
					KeystorePasswordSecretHash: "101",
				},
				scriptsContent: "scripts content",
			},
			expectedAnnotations: map[string]string{
				"elasticsearch.k8s.elastic.co/config-hash": "2435406981",
			},
		},
		{
			name: "With policy annotations",
			args: args{
				policyAnnotations: map[string]string{
					commonannotation.ElasticsearchConfigAndSecretMountsHashAnnotation: "testhash",
				},
			},
			expectedAnnotations: map[string]string{
				commonannotation.ElasticsearchConfigAndSecretMountsHashAnnotation: "testhash",
			},
		},
		{
			name: "with transport certs disabled",
			args: args{
				transportCertsDisabled: true,
			},
			expectedAnnotations: map[string]string{
				"elasticsearch.k8s.elastic.co/self-signed-transport-cert-disabled": "true",
			},
			wantErr: false,
		},
		{
			name: "with restart-trigger annotation",
			args: args{
				esAnnotations: map[string]string{esv1.RestartTriggerAnnotation: "2026-01-14T12:00:00Z"},
			},
			expectedAnnotations: map[string]string{
				esv1.RestartTriggerAnnotation: "2026-01-14T12:00:00Z",
			},
		},
		{
			name: "restart-trigger annotation not set",
			args: args{
				esAnnotations: map[string]string{},
			},
			expectedAnnotations:    map[string]string{},
			notExpectedAnnotations: []string{esv1.RestartTriggerAnnotation},
		},
		{
			name: "restart-trigger annotation set to empty string",
			args: args{
				esAnnotations: map[string]string{esv1.RestartTriggerAnnotation: ""},
			},
			expectedAnnotations:    map[string]string{},
			notExpectedAnnotations: []string{esv1.RestartTriggerAnnotation},
		},
		{
			name: "restart-trigger preserved from currentPods when missing on ES",
			args: args{
				esAnnotations:                map[string]string{},
				podsRestartTriggerAnnotation: "2026-01-14T12:00:00Z",
			},
			expectedAnnotations: map[string]string{
				esv1.RestartTriggerAnnotation: "2026-01-14T12:00:00Z",
			},
		},
		{
			name: "restart-trigger preserved from currentPods when empty on ES",
			args: args{
				esAnnotations:                map[string]string{esv1.RestartTriggerAnnotation: ""},
				podsRestartTriggerAnnotation: "preserved-from-pod",
			},
			expectedAnnotations: map[string]string{
				esv1.RestartTriggerAnnotation: "preserved-from-pod",
			},
		},
		{
			name: "restart-trigger from ES takes precedence over currentPods",
			args: args{
				esAnnotations:                map[string]string{esv1.RestartTriggerAnnotation: "from-es"},
				podsRestartTriggerAnnotation: "from-pod",
			},
			expectedAnnotations: map[string]string{
				esv1.RestartTriggerAnnotation: "from-es",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := newEsSampleBuilder().
				withKeystoreResources(tt.args.keystoreResources).
				withUserConfig(tt.args.cfg).
				addEsAnnotations(tt.args.esAnnotations).
				withTransportCertsDisabled(tt.args.transportCertsDisabled).
				build()
			ver, err := version.Parse(sampleES.Spec.Version)
			require.NoError(t, err)
			cfg, err := settings.NewMergedESConfig(es.Name, ver, corev1.IPv4Protocol, es.Spec.HTTP, *es.Spec.NodeSets[0].Config, nil, false, false, es.Spec.NodeSets[0].ZoneAwareness != nil, false, false)
			require.NoError(t, err)
			got := buildAnnotations(es, cfg, tt.args.keystoreResources, tt.args.scriptsContent, nil, tt.args.policyAnnotations, tt.args.podsRestartTriggerAnnotation)

			for expectedAnnotation, expectedValue := range tt.expectedAnnotations {
				actualValue, exists := got[expectedAnnotation]
				assert.True(t, exists, "expected annotation: %s", expectedAnnotation)
				assert.Equal(t, expectedValue, actualValue, "expected value for annotation %s: %s, got %s", expectedAnnotation, expectedValue, actualValue)
			}
			for _, notExpected := range tt.notExpectedAnnotations {
				_, exists := got[notExpected]
				assert.False(t, exists, "annotation should not be present: %s", notExpected)
			}
		})
	}
}

func Test_buildAnnotations_KeystorePasswordSecretHash_changesConfigHash(t *testing.T) {
	es := newEsSampleBuilder().build()
	ver, err := version.Parse(sampleES.Spec.Version)
	require.NoError(t, err)
	cfg, err := settings.NewMergedESConfig(es.Name, ver, corev1.IPv4Protocol, es.Spec.HTTP, *es.Spec.NodeSets[0].Config, nil, false, false, es.Spec.NodeSets[0].ZoneAwareness != nil, false, false)
	require.NoError(t, err)

	const scriptsContent = "scripts content"
	baseKeystore := &keystore.Resources{Hash: "42"}

	gotA := buildAnnotations(es, cfg, &keystore.Resources{
		Hash:                       baseKeystore.Hash,
		KeystorePasswordSecretHash: "100",
	}, scriptsContent, nil, nil, "")
	gotB := buildAnnotations(es, cfg, &keystore.Resources{
		Hash:                       baseKeystore.Hash,
		KeystorePasswordSecretHash: "101",
	}, scriptsContent, nil, nil, "")

	hashA := gotA[ConfigHashAnnotationName]
	hashB := gotB[ConfigHashAnnotationName]
	require.NotEmpty(t, hashA)
	require.NotEmpty(t, hashB)
	require.NotEqual(t, hashA, hashB, "config hash must change when keystore password secret data hash changes")
}

func Test_buildAnnotations_Plugins_configHash(t *testing.T) {
	es := newEsSampleBuilder().build()
	ver, err := version.Parse(sampleES.Spec.Version)
	require.NoError(t, err)
	cfg, err := settings.NewMergedESConfig(es.Name, ver, corev1.IPv4Protocol, es.Spec.HTTP, *es.Spec.NodeSets[0].Config, nil, false, false, es.Spec.NodeSets[0].ZoneAwareness != nil, false, false)
	require.NoError(t, err)

	hashFor := func(plugins *esv1.PluginsSpec) string {
		withPlugins := *es.DeepCopy()
		withPlugins.Spec.Plugins = plugins
		pluginsConfig, err := settings.RenderPluginsConfig(withPlugins)
		require.NoError(t, err)
		return buildAnnotations(withPlugins, cfg, nil, "scripts content", pluginsConfig, nil, "")[ConfigHashAnnotationName]
	}
	noPlugins := hashFor(nil)
	icu := hashFor(&esv1.PluginsSpec{Items: []esv1.Plugin{{ID: "analysis-icu"}}})

	tests := []struct {
		name    string
		plugins *esv1.PluginsSpec
		// exactly one of sameAs and differsFrom is set
		sameAs      string
		differsFrom string
	}{
		{
			name:    "empty plugins do not change the hash",
			plugins: &esv1.PluginsSpec{},
			sameAs:  noPlugins,
		},
		{
			name:    "same plugins produce the same hash",
			plugins: &esv1.PluginsSpec{Items: []esv1.Plugin{{ID: "analysis-icu"}}},
			sameAs:  icu,
		},
		{
			name:        "plugins change the hash",
			plugins:     &esv1.PluginsSpec{Items: []esv1.Plugin{{ID: "analysis-icu"}}},
			differsFrom: noPlugins,
		},
		{
			name:        "another plugin changes the hash",
			plugins:     &esv1.PluginsSpec{Items: []esv1.Plugin{{ID: "analysis-icu"}, {ID: "analysis-kuromoji"}}},
			differsFrom: icu,
		},
		{
			name:        "a location changes the hash",
			plugins:     &esv1.PluginsSpec{Items: []esv1.Plugin{{ID: "analysis-icu", Location: "https://repo.corp/analysis-icu.zip"}}},
			differsFrom: icu,
		},
		{
			name:        "a proxy changes the hash",
			plugins:     &esv1.PluginsSpec{Items: []esv1.Plugin{{ID: "analysis-icu"}}, Proxy: "proxy.corp:3128"},
			differsFrom: icu,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := hashFor(tt.plugins)
			require.NotEmpty(t, got)
			require.Equal(t, tt.sameAs != "", got == tt.sameAs, "hash must equal sameAs when set")
			require.NotEqual(t, tt.differsFrom, got)
		})
	}
}

func TestElasticsearch_DownwardNodeLabelsHashInput(t *testing.T) {
	tests := []struct {
		name string
		es   esv1.Elasticsearch
		want string
	}{
		{
			name: "preserves annotation order and formatting",
			es: esv1.Elasticsearch{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						esv1.DownwardNodeLabelsAnnotation: "topology.kubernetes.io/zone, topology.kubernetes.io/region",
					},
				},
			},
			want: "topology.kubernetes.io/zone, topology.kubernetes.io/region",
		},
		{
			name: "appends zone awareness label when not in annotation",
			es: esv1.Elasticsearch{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						esv1.DownwardNodeLabelsAnnotation: "topology.kubernetes.io/region",
					},
				},
				Spec: esv1.ElasticsearchSpec{
					NodeSets: []esv1.NodeSet{
						{
							Name:          "with-za",
							ZoneAwareness: &esv1.ZoneAwareness{},
						},
					},
				},
			},
			want: "topology.kubernetes.io/region,topology.kubernetes.io/zone",
		},
		{
			name: "zone awareness key matching annotation does not change hash",
			es: esv1.Elasticsearch{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						esv1.DownwardNodeLabelsAnnotation: "topology.kubernetes.io/zone",
					},
				},
				Spec: esv1.ElasticsearchSpec{
					NodeSets: []esv1.NodeSet{
						{
							Name:          "default",
							ZoneAwareness: &esv1.ZoneAwareness{},
						},
					},
				},
			},
			want: "topology.kubernetes.io/zone",
		},
		{
			name: "uses derived labels when annotation is absent",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					NodeSets: []esv1.NodeSet{
						{
							Name: "with-za",
							ZoneAwareness: &esv1.ZoneAwareness{
								TopologyKey: "topology.custom.io/rack",
							},
						},
					},
				},
			},
			want: "topology.custom.io/rack",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.es.DownwardNodeLabelsHashInput())
		})
	}
}

func Test_getDefaultContainerPorts(t *testing.T) {
	tt := []struct {
		name string
		es   esv1.Elasticsearch
		want []corev1.ContainerPort
	}{
		{
			name: "https",
			es:   sampleES,
			want: []corev1.ContainerPort{
				{Name: "https", HostPort: 0, ContainerPort: 9200, Protocol: "TCP", HostIP: ""},
				{Name: "transport", HostPort: 0, ContainerPort: 9300, Protocol: "TCP", HostIP: ""},
			},
		},
		{
			name: "http",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					HTTP: commonv1.HTTPConfigWithClientOptions{
						TLS: commonv1.TLSWithClientOptions{
							TLSOptions: commonv1.TLSOptions{
								SelfSignedCertificate: &commonv1.SelfSignedCertificate{
									Disabled: true,
								},
							},
						},
					},
				},
			},
			want: []corev1.ContainerPort{
				{Name: "http", HostPort: 0, ContainerPort: 9200, Protocol: "TCP", HostIP: ""},
				{Name: "transport", HostPort: 0, ContainerPort: 9300, Protocol: "TCP", HostIP: ""},
			},
		},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, getDefaultContainerPorts(tc.es), tc.want)
		})
	}
}

func TestBuildPodTemplateSpec_ZoneAwarenessScenarios(t *testing.T) {
	tests := []struct {
		name    string
		buildES func() esv1.Elasticsearch
	}{
		{
			name: "zones add spread constraint and affinity",
			buildES: func() esv1.Elasticsearch {
				es := newEsSampleBuilder().withVersion("8.14.0").build()
				es.Spec.NodeSets[0].ZoneAwareness = &esv1.ZoneAwareness{
					Zones: []string{"us-east-1a", "us-east-1b"},
				}
				return es
			},
		},
		{
			name: "existing user spread constraint is preserved",
			buildES: func() esv1.Elasticsearch {
				es := newEsSampleBuilder().withVersion("8.14.0").build()
				es.Spec.NodeSets[0].ZoneAwareness = &esv1.ZoneAwareness{}
				es.Spec.NodeSets[0].PodTemplate.Spec.TopologySpreadConstraints = []corev1.TopologySpreadConstraint{
					{
						MaxSkew:           9,
						TopologyKey:       "topology.kubernetes.io/zone",
						WhenUnsatisfiable: corev1.DoNotSchedule,
					},
				}
				return es
			},
		},
		{
			name: "cluster level zone awareness injects env for nodeset without zone awareness",
			buildES: func() esv1.Elasticsearch {
				es := newEsSampleBuilder().withVersion("8.14.0").build()
				es.Spec.NodeSets = []esv1.NodeSet{
					{
						Name:  "without-za",
						Count: 1,
						Config: &commonv1.Config{
							Data: map[string]any{
								"node.roles": []esv1.NodeRole{esv1.MasterRole},
							},
						},
					},
					{
						Name:          "with-za",
						Count:         1,
						ZoneAwareness: &esv1.ZoneAwareness{},
						Config: &commonv1.Config{
							Data: map[string]any{
								"node.roles": []esv1.NodeRole{esv1.DataRole},
							},
						},
					},
				}
				return es
			},
		},
		{
			name: "cluster level custom topology key injects env for nodeset without zone awareness",
			buildES: func() esv1.Elasticsearch {
				es := newEsSampleBuilder().withVersion("8.14.0").build()
				es.Spec.NodeSets = []esv1.NodeSet{
					{
						Name:  "without-za",
						Count: 1,
						Config: &commonv1.Config{
							Data: map[string]any{
								"node.roles": []esv1.NodeRole{esv1.MasterRole},
							},
						},
					},
					{
						Name:  "with-za",
						Count: 1,
						ZoneAwareness: &esv1.ZoneAwareness{
							TopologyKey: "topology.custom.io/rack",
						},
						Config: &commonv1.Config{
							Data: map[string]any{
								"node.roles": []esv1.NodeRole{esv1.DataRole},
							},
						},
					},
				}
				return es
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := tt.buildES()
			nodeSet := es.Spec.NodeSets[0]

			ver, err := version.Parse(es.Spec.Version)
			require.NoError(t, err)
			cfg, err := settings.NewMergedESConfig(
				es.Name,
				ver,
				corev1.IPv4Protocol,
				es.Spec.HTTP,
				*nodeSet.Config,
				nil,
				false,
				false,
				esv1.NodeSetList(es.Spec.NodeSets).HasZoneAwareness(),
				false, false,
			)
			require.NoError(t, err)

			client := k8s.NewFakeClient(&corev1.ConfigMap{Namespace: es.Namespace, Name: esv1.ScriptsConfigMap(es.Name)})
			actual, err := BuildPodTemplateSpec(context.Background(), client, es, nodeSet, cfg, nil, false, stackconfig.PolicyConfig{}, metadata.Metadata{}, "", false)
			require.NoError(t, err)

			gotJSON, err := json.MarshalIndent(&actual, " ", " ")
			require.NoError(t, err)
			snaps.MatchJSON(t, gotJSON)
		})
	}
}

func Test_zoneAwarenessEnv(t *testing.T) {
	tests := []struct {
		name                    string
		nodeSet                 esv1.NodeSet
		clusterHasZoneAwareness bool
		clusterTopologyKey      string
		expectedEnv             []corev1.EnvVar
	}{
		{
			name:                    "returns nil when cluster has no zone awareness",
			clusterHasZoneAwareness: false,
			clusterTopologyKey:      "",
			expectedEnv:             nil,
		},
		{
			name: "returns nil when cluster has no zone awareness even if nodeset has zone awareness",
			nodeSet: esv1.NodeSet{
				ZoneAwareness: &esv1.ZoneAwareness{
					TopologyKey: "topology.custom.io/rack",
				},
			},
			clusterHasZoneAwareness: false,
			clusterTopologyKey:      "",
			expectedEnv:             nil,
		},
		{
			name:                    "uses default topology key when cluster has zone awareness and nodeset has none",
			clusterHasZoneAwareness: true,
			clusterTopologyKey:      esv1.DefaultZoneAwarenessTopologyKey,
			expectedEnv: []corev1.EnvVar{
				{
					Name: settings.EnvZone,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							APIVersion: "v1",
							FieldPath:  "metadata.annotations['topology.kubernetes.io/zone']",
						},
					},
				},
			},
		},
		{
			name: "uses default topology key when nodeset zone awareness has empty topology key",
			nodeSet: esv1.NodeSet{
				ZoneAwareness: &esv1.ZoneAwareness{},
			},
			clusterHasZoneAwareness: true,
			clusterTopologyKey:      esv1.DefaultZoneAwarenessTopologyKey,
			expectedEnv: []corev1.EnvVar{
				{
					Name: settings.EnvZone,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							APIVersion: "v1",
							FieldPath:  "metadata.annotations['topology.kubernetes.io/zone']",
						},
					},
				},
			},
		},
		{
			name: "uses custom topology key when provided in nodeset zone awareness",
			nodeSet: esv1.NodeSet{
				ZoneAwareness: &esv1.ZoneAwareness{
					TopologyKey: "topology.custom.io/rack",
				},
			},
			clusterHasZoneAwareness: true,
			clusterTopologyKey:      esv1.DefaultZoneAwarenessTopologyKey,
			expectedEnv: []corev1.EnvVar{
				{
					Name: settings.EnvZone,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							APIVersion: "v1",
							FieldPath:  "metadata.annotations['topology.custom.io/rack']",
						},
					},
				},
			},
		},
		{
			name:                    "uses cluster topology key when nodeset has no zone awareness",
			clusterHasZoneAwareness: true,
			clusterTopologyKey:      "topology.custom.io/rack",
			expectedEnv: []corev1.EnvVar{
				{
					Name: settings.EnvZone,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							APIVersion: "v1",
							FieldPath:  "metadata.annotations['topology.custom.io/rack']",
						},
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := zoneAwarenessEnv(tt.nodeSet, tt.clusterHasZoneAwareness, tt.clusterTopologyKey)
			assert.Equal(t, tt.expectedEnv, env)
		})
	}
}

func TestNodeSetListZoneAwarenessTopologyKey(t *testing.T) {
	tests := []struct {
		name     string
		nodeSets []esv1.NodeSet
		expected string
	}{
		{
			name:     "defaults when no nodeset has zone awareness",
			nodeSets: []esv1.NodeSet{{Name: "default"}},
			expected: esv1.DefaultZoneAwarenessTopologyKey,
		},
		{
			name: "returns topology key from first nodeset enabling zone awareness",
			nodeSets: []esv1.NodeSet{
				{Name: "a"},
				{
					Name: "b",
					ZoneAwareness: &esv1.ZoneAwareness{
						TopologyKey: "topology.custom.io/rack",
					},
				},
				{
					Name: "c",
					ZoneAwareness: &esv1.ZoneAwareness{
						TopologyKey: "topology.custom.io/rack",
					},
				},
			},
			expected: "topology.custom.io/rack",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, esv1.NodeSetList(tt.nodeSets).ZoneAwarenessTopologyKey())
		})
	}
}

func Test_zoneAwarenessSchedulingDirectives(t *testing.T) {
	tests := []struct {
		name                     string
		nodeSet                  esv1.NodeSet
		clusterHasZoneAwareness  bool
		clusterTopologyKey       string
		expectedSpreads          []corev1.TopologySpreadConstraint
		expectedMatchExpressions []corev1.NodeSelectorRequirement
	}{
		{
			name:                    "returns no directives when nodeset has no zone awareness and cluster awareness is disabled",
			nodeSet:                 esv1.NodeSet{},
			clusterHasZoneAwareness: false,
		},
		{
			name:                    "adds required topology exists affinity for non-zoneAware nodeset when cluster awareness is enabled",
			nodeSet:                 esv1.NodeSet{},
			clusterHasZoneAwareness: true,
			clusterTopologyKey:      "custom.io/rack",
			expectedMatchExpressions: []corev1.NodeSelectorRequirement{
				{
					Key: "custom.io/rack", Operator: corev1.NodeSelectorOpExists,
				},
			},
		},
		{
			name: "adds spread and affinity from zone awareness",
			nodeSet: esv1.NodeSet{
				ZoneAwareness: &esv1.ZoneAwareness{
					Zones: []string{"us-east-1a", "us-east-1b"},
				},
			},
			clusterHasZoneAwareness: true,
			expectedSpreads: []corev1.TopologySpreadConstraint{
				{
					MaxSkew:           1,
					TopologyKey:       esv1.DefaultZoneAwarenessTopologyKey,
					WhenUnsatisfiable: corev1.DoNotSchedule,
					LabelSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							label.ClusterNameLabelName:     "cluster",
							label.StatefulSetNameLabelName: "sset",
						},
					},
				},
			},
			expectedMatchExpressions: []corev1.NodeSelectorRequirement{
				{
					Key:      esv1.DefaultZoneAwarenessTopologyKey,
					Operator: corev1.NodeSelectorOpIn,
					Values:   []string{"us-east-1a", "us-east-1b"},
				},
			},
		},
		{
			name: "zone-aware nodeset without zones adds spread and required topology exists affinity",
			nodeSet: esv1.NodeSet{
				ZoneAwareness: &esv1.ZoneAwareness{},
			},
			clusterHasZoneAwareness: true,
			expectedSpreads: []corev1.TopologySpreadConstraint{
				{
					MaxSkew:           1,
					TopologyKey:       esv1.DefaultZoneAwarenessTopologyKey,
					WhenUnsatisfiable: corev1.DoNotSchedule,
					LabelSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							label.ClusterNameLabelName:     "cluster",
							label.StatefulSetNameLabelName: "sset",
						},
					},
				},
			},
			expectedMatchExpressions: []corev1.NodeSelectorRequirement{
				{
					Key:      esv1.DefaultZoneAwarenessTopologyKey,
					Operator: corev1.NodeSelectorOpExists,
				},
			},
		},
		{
			name: "zone-aware nodeset with custom topology key and no zones adds exists affinity for custom key",
			nodeSet: esv1.NodeSet{
				ZoneAwareness: &esv1.ZoneAwareness{
					TopologyKey: "topology.custom.io/rack",
				},
			},
			clusterHasZoneAwareness: true,
			expectedSpreads: []corev1.TopologySpreadConstraint{
				{
					MaxSkew:           1,
					TopologyKey:       "topology.custom.io/rack",
					WhenUnsatisfiable: corev1.DoNotSchedule,
					LabelSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							label.ClusterNameLabelName:     "cluster",
							label.StatefulSetNameLabelName: "sset",
						},
					},
				},
			},
			expectedMatchExpressions: []corev1.NodeSelectorRequirement{
				{
					Key:      "topology.custom.io/rack",
					Operator: corev1.NodeSelectorOpExists,
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotSpreads, gotMatchExpressions := zoneAwarenessSchedulingDirectives(
				tt.nodeSet,
				"cluster",
				"sset",
				tt.clusterHasZoneAwareness,
				tt.clusterTopologyKey,
			)
			assert.Equal(t, tt.expectedSpreads, gotSpreads)
			assert.Equal(t, tt.expectedMatchExpressions, gotMatchExpressions)
		})
	}
}

func Test_enableLog4JFormatMsgNoLookups(t *testing.T) {
	tt := []struct {
		name                       string
		version                    string
		userEnv                    []corev1.EnvVar
		expectedEsJavaOptsEnvValue string
	}{
		{
			name:                       "before 7.2.0, JVM log4j2.formatMsgNoLookups parameter is set by default",
			version:                    "7.0.0",
			userEnv:                    []corev1.EnvVar{{Name: "YO", Value: "LO"}},
			expectedEsJavaOptsEnvValue: "-Dlog4j2.formatMsgNoLookups=true",
		},
		{
			name:                       "before 7.2.0, JVM log4j2.formatMsgNoLookups parameter is merged with user-provided JVM parameters",
			version:                    "7.1.0",
			userEnv:                    []corev1.EnvVar{{Name: "ES_JAVA_OPTS", Value: "-Xms=42000 -Xmx=42000"}},
			expectedEsJavaOptsEnvValue: "-Dlog4j2.formatMsgNoLookups=true -Xms=42000 -Xmx=42000",
		},
		{
			name:                       "before 7.2.0, JVM log4j2.formatMsgNoLookups user-provided parameter is not overridden by us",
			version:                    "7.1.0",
			userEnv:                    []corev1.EnvVar{{Name: "ES_JAVA_OPTS", Value: "-Xms=42000 -Dlog4j2.formatMsgNoLookups=false -Xmx=42000"}},
			expectedEsJavaOptsEnvValue: "-Xms=42000 -Dlog4j2.formatMsgNoLookups=false -Xmx=42000",
		},
		{
			name:                       "since 7.2.0, JVM log4j2.formatMsgNoLookups parameter is not set by default",
			version:                    "7.2.0",
			userEnv:                    []corev1.EnvVar{{Name: "ES_JAVA_OPTS", Value: "-Xms=42000 -Xmx=42000"}},
			expectedEsJavaOptsEnvValue: "-Xms=42000 -Xmx=42000",
		},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			sampleES := newEsSampleBuilder().build()
			// set version
			sampleES.Spec.Version = tc.version
			// set user env
			sampleES.Spec.NodeSets[0].PodTemplate.Spec.Containers[1].Env = tc.userEnv

			ver, err := version.Parse(sampleES.Spec.Version)
			require.NoError(t, err)
			cfg, err := settings.NewMergedESConfig(sampleES.Name, ver, corev1.IPv4Protocol, sampleES.Spec.HTTP, *sampleES.Spec.NodeSets[0].Config, nil, false, false, sampleES.Spec.NodeSets[0].ZoneAwareness != nil, false, false)
			require.NoError(t, err)
			client := k8s.NewFakeClient(&corev1.ConfigMap{Namespace: sampleES.Namespace, Name: esv1.ScriptsConfigMap(sampleES.Name)})
			actual, err := BuildPodTemplateSpec(context.Background(), client, sampleES, sampleES.Spec.NodeSets[0], cfg, nil, false, stackconfig.PolicyConfig{}, metadata.Metadata{}, "", false)
			require.NoError(t, err)

			env := actual.Spec.Containers[1].Env
			envMap := make(map[string]string)
			for _, e := range env {
				envMap[e.Name] = e.Value
			}
			assert.Equal(t, len(env), len(envMap))
			assert.Equal(t, tc.expectedEsJavaOptsEnvValue, envMap[settings.EnvEsJavaOpts])
		})
	}
}

func Test_getScriptsConfigMapContent(t *testing.T) {
	cm := &corev1.ConfigMap{
		Data: map[string]string{
			PreStopHookScriptConfigKey:             "value1#",
			initcontainer.PrepareFsScriptConfigKey: "value2#",
			LegacyReadinessProbeScriptConfigKey:    "value3#",
			initcontainer.SuspendScriptConfigKey:   "value4#",
			initcontainer.SuspendedHostsFile:       "value5#",
			PreStopAllocationDelayConfigKey:        "10m",
		},
	}
	assert.Equal(t, "value1#value2#value3#value4#", getScriptsConfigMapContent(cm))
}
