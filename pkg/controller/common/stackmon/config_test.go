// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package stackmon

import (
	"context"
	"testing"
	"text/template"

	"github.com/blang/semver/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	yaml "gopkg.in/yaml.v3"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/stackmon/monitoring"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

func Test_newBeatConfig(t *testing.T) {
	type args struct {
		initObjects []client.Object
		beatName    string
		baseConfig  string
		image       string
		associated  commonv1.Associated
	}
	tests := []struct {
		name    string
		args    args
		want    beatConfig
		wantErr bool
	}{
		{
			name: "Simple output config",
			args: args{
				baseConfig: `
param1: value1
param2: value2
`,
				initObjects: []client.Object{
					&corev1.Secret{
						Name:      "monitored-default-monitoring-beat-es-mon-user",
						Namespace: "default",
						Data: map[string][]byte{
							"default-monitored-default-monitoring-beat-es-mon-user": []byte("password"),
						},
					},
				},
				beatName: "metricbeat",
				image:    "8.8.0",
				associated: &esv1.Elasticsearch{
					Name:      "monitored",
					Namespace: "default",
					Annotations: map[string]string{
						commonv1.ElasticsearchConfigAnnotationName(commonv1.ObjectSelector{Name: "monitoring", Namespace: "default"}): `
{
	"authSecretName": "monitored-default-monitoring-beat-es-mon-user",
	"authSecretKey": "default-monitored-default-monitoring-beat-es-mon-user",
	"isServiceAccount": false,
	"caCertProvided": true,
	"caSecretName": "monitored-es-monitoring-default-monitoring-ca",
	"url": "https://monitoring-es-http.default.svc:9200",
	"version": "8.4.0"
}
`,
					},
					Spec: esv1.ElasticsearchSpec{
						Monitoring: commonv1.Monitoring{
							Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: []commonv1.ObjectSelector{{Name: "monitoring"}}},
						},
					},
				},
			},
			want: beatConfig{
				secret: corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name: "monitored-es-monitoring-metricbeat-config",
					},
					Data: map[string][]byte{
						"metricbeat.yml": []byte(`output:
    elasticsearch:
        hosts:
            - https://monitoring-es-http.default.svc:9200
        password: password
        ssl:
            certificate_authorities:
                - /mnt/elastic-internal/es-monitoring-association/default/monitoring/certs/ca.crt
            restart_on_cert_change:
                enabled: true
                period: 1m
            verification_mode: certificate
        username: default-monitored-default-monitoring-beat-es-mon-user
param1: value1
param2: value2
`),
					},
				},
			},
		},
		{
			name: "Output config with client certificate",
			args: args{
				baseConfig: `
param1: value1
`,
				initObjects: []client.Object{
					&corev1.Secret{
						Name:      "monitored-default-monitoring-beat-es-mon-user",
						Namespace: "default",
						Data: map[string][]byte{
							"default-monitored-default-monitoring-beat-es-mon-user": []byte("password"),
						},
					},
				},
				beatName: "metricbeat",
				image:    "8.8.0",
				associated: &esv1.Elasticsearch{
					Name:      "monitored",
					Namespace: "default",
					Annotations: map[string]string{
						commonv1.ElasticsearchConfigAnnotationName(commonv1.ObjectSelector{Name: "monitoring", Namespace: "default"}): `
{
	"authSecretName": "monitored-default-monitoring-beat-es-mon-user",
	"authSecretKey": "default-monitored-default-monitoring-beat-es-mon-user",
	"isServiceAccount": false,
	"caCertProvided": true,
	"caSecretName": "monitored-es-monitoring-default-monitoring-ca",
	"url": "https://monitoring-es-http.default.svc:9200",
	"version": "8.4.0",
	"clientCertSecretName": "monitored-es-monitoring-client-cert"
}
`,
					},
					Spec: esv1.ElasticsearchSpec{
						Monitoring: commonv1.Monitoring{
							Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: []commonv1.ObjectSelector{{Name: "monitoring"}}},
						},
					},
				},
			},
			want: beatConfig{
				secret: corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name: "monitored-es-monitoring-metricbeat-config",
					},
					Data: map[string][]byte{
						"metricbeat.yml": []byte(`output:
    elasticsearch:
        hosts:
            - https://monitoring-es-http.default.svc:9200
        password: password
        ssl:
            certificate: /mnt/elastic-internal/es-monitoring-association/default/monitoring/client-certs/tls.crt
            certificate_authorities:
                - /mnt/elastic-internal/es-monitoring-association/default/monitoring/certs/ca.crt
            key: /mnt/elastic-internal/es-monitoring-association/default/monitoring/client-certs/tls.key
            restart_on_cert_change:
                enabled: true
                period: 1m
            verification_mode: certificate
        username: default-monitored-default-monitoring-beat-es-mon-user
param1: value1
`),
					},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeClient := k8s.NewFakeClient(tt.args.initObjects...)
			hasMonitoring, ok := tt.args.associated.(monitoring.HasMonitoring)
			if !ok {
				t.Fatalf("associated is expected to implement monitoring.HasMonitoring")
			}
			got, err := newBeatConfig(
				context.Background(),
				fakeClient,
				tt.args.beatName,
				tt.args.image,
				hasMonitoring,
				tt.args.associated.GetAssociations(),
				tt.args.baseConfig,
				nil,
				metadata.Metadata{},
			)
			if (err != nil) != tt.wantErr {
				t.Errorf("newBeatConfig() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			// Compare Beat configuration
			assert.Equal(t, tt.want.secret.Name, got.secret.Name)
			assert.Equal(t, tt.want.secret.Data, got.secret.Data)
		})
	}
}

func Test_newBeatConfig_userConfig(t *testing.T) {
	const baseConfig = `
metricbeat:
  modules:
    - module: elasticsearch
      period: 10s
      hosts:
        - https://localhost:9200
      username: monitoring
      password: secret
processors:
  - add_fields:
      target: t
param1: value1
`
	// output generated by the operator for the monitored resource below
	const operatorOutput = `
    hosts:
      - https://monitoring-es-http.default.svc:9200
    password: password
    username: default-monitored-default-monitoring-beat-es-mon-user
    ssl:
      certificate_authorities:
        - /mnt/elastic-internal/es-monitoring-association/default/monitoring/certs/ca.crt
      restart_on_cert_change:
        enabled: true
        period: 1m
      verification_mode: certificate
`
	monitored := &esv1.Elasticsearch{
		Name:      "monitored",
		Namespace: "default",
		Annotations: map[string]string{
			commonv1.ElasticsearchConfigAnnotationName(commonv1.ObjectSelector{Name: "monitoring", Namespace: "default"}): `
{
	"authSecretName": "monitored-default-monitoring-beat-es-mon-user",
	"authSecretKey": "default-monitored-default-monitoring-beat-es-mon-user",
	"isServiceAccount": false,
	"caCertProvided": true,
	"caSecretName": "monitored-es-monitoring-default-monitoring-ca",
	"url": "https://monitoring-es-http.default.svc:9200",
	"version": "8.4.0"
}
`,
		},
		Spec: esv1.ElasticsearchSpec{
			Monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: []commonv1.ObjectSelector{{Name: "monitoring"}}},
			},
		},
	}
	secret := &corev1.Secret{
		Name:      "monitored-default-monitoring-beat-es-mon-user",
		Namespace: "default",
		Data: map[string][]byte{
			"default-monitored-default-monitoring-beat-es-mon-user": []byte("password"),
		},
	}

	tests := []struct {
		name       string
		userConfig map[string]any
		want       string // YAML
		wantErr    string
	}{
		{
			name:       "no user config",
			userConfig: nil,
			want: `
metricbeat:
  modules:
    - module: elasticsearch
      period: 10s
      hosts:
        - https://localhost:9200
      username: monitoring
      password: secret
processors:
  - add_fields:
      target: t
param1: value1
output:
  elasticsearch:` + operatorOutput,
		},
		{
			name: "nested and dotted settings are merged into the base config, output settings are kept",
			userConfig: map[string]any{
				"output.elasticsearch.index": "custom-%{[agent.version]}",
				"logging":                    map[string]any{"metrics": map[string]any{"enabled": false}},
				"setup.template.settings.index.number_of_replicas": 0,
				"param1": "overridden",
			},
			want: `
metricbeat:
  modules:
    - module: elasticsearch
      period: 10s
      hosts:
        - https://localhost:9200
      username: monitoring
      password: secret
processors:
  - add_fields:
      target: t
param1: overridden
logging:
  metrics:
    enabled: false
setup:
  template:
    settings:
      index:
        number_of_replicas: 0
output:
  elasticsearch:
    index: custom-%{[agent.version]}` + operatorOutput,
		},
		{
			name: "self-monitoring and Kibana settings are passed through, connection settings included",
			userConfig: map[string]any{
				"monitoring.enabled":                      true,
				"monitoring.elasticsearch.metrics.period": "30s",
				"monitoring.elasticsearch.bulk_max_size":  100,
				"monitoring.elasticsearch.backoff.init":   "2s",
				"monitoring.elasticsearch.hosts":          []any{"https://other:9200"},
				"monitoring.elasticsearch.username":       "other",
				"setup.kibana.host":                       "kibana:5601",
			},
			want: `
metricbeat:
  modules:
    - module: elasticsearch
      period: 10s
      hosts:
        - https://localhost:9200
      username: monitoring
      password: secret
processors:
  - add_fields:
      target: t
param1: value1
monitoring:
  enabled: true
  elasticsearch:
    metrics:
      period: 30s
    bulk_max_size: 100
    backoff:
      init: 2s
    hosts:
      - https://other:9200
    username: other
setup:
  kibana:
    host: kibana:5601
output:
  elasticsearch:` + operatorOutput,
		},
		{
			name: "user module is merged into the built-in module",
			userConfig: map[string]any{
				"metricbeat": map[string]any{"modules": []any{
					map[string]any{"module": "elasticsearch", "period": "1m", "metricsets": []any{"node"}},
				}},
			},
			want: `
metricbeat:
  modules:
    - module: elasticsearch
      period: 1m
      metricsets:
        - node
      hosts:
        - https://localhost:9200
      username: monitoring
      password: secret
processors:
  - add_fields:
      target: t
param1: value1
output:
  elasticsearch:` + operatorOutput,
		},
		{
			name: "user module merged into the built-in module cannot set its connection settings",
			userConfig: map[string]any{
				"metricbeat": map[string]any{"modules": []any{
					map[string]any{"module": "elasticsearch", "period": "1m", "hosts": []any{"https://other:9200"}, "password": "other"},
				}},
			},
			wantErr: "while merging the user configuration of metricbeat: metricbeat.modules: the entry for the module elasticsearch, which is already configured, cannot set hosts, password",
		},
		{
			name: "user module with another name is appended to the built-in modules",
			userConfig: map[string]any{
				"metricbeat": map[string]any{"modules": []any{map[string]any{"module": "system", "period": "30s"}}},
			},
			want: `
metricbeat:
  modules:
    - module: elasticsearch
      period: 10s
      hosts:
        - https://localhost:9200
      username: monitoring
      password: secret
    - module: system
      period: 30s
processors:
  - add_fields:
      target: t
param1: value1
output:
  elasticsearch:` + operatorOutput,
		},
		{
			name: "other lists are appended to the base lists",
			userConfig: map[string]any{
				"processors": []any{map[string]any{"drop_event": map[string]any{"when": map[string]any{"equals": map[string]any{"a": "b"}}}}},
			},
			want: `
metricbeat:
  modules:
    - module: elasticsearch
      period: 10s
      hosts:
        - https://localhost:9200
      username: monitoring
      password: secret
processors:
  - add_fields:
      target: t
  - drop_event:
      when:
        equals:
          a: b
param1: value1
output:
  elasticsearch:` + operatorOutput,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var userConfig *settings.CanonicalConfig
			if tt.userConfig != nil {
				userConfig = settings.MustCanonicalConfig(tt.userConfig)
			}
			got, err := newBeatConfig(
				context.Background(),
				k8s.NewFakeClient(secret),
				"metricbeat",
				"8.8.0",
				monitored,
				monitored.GetAssociations(),
				baseConfig,
				userConfig,
				metadata.Metadata{},
			)
			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			require.Contains(t, gotErr, tt.wantErr)
			require.Equal(t, tt.wantErr == "", gotErr == "")
			if err != nil {
				return
			}

			var gotYAML, wantYAML map[string]any
			require.NoError(t, yaml.Unmarshal(got.secret.Data["metricbeat.yml"], &gotYAML))
			require.NoError(t, yaml.Unmarshal([]byte(tt.want), &wantYAML))
			assert.Equal(t, wantYAML, gotYAML)
		})
	}
}

func Test_mergeConfig_moduleConnectionSettings(t *testing.T) {
	// of the connection settings, the base module only has hosts, as the one the operator generates for Beats
	const baseConfig = `
metricbeat:
  modules:
    - module: beat
      period: 10s
      metricsets:
        - stats
        - state
      xpack.enabled: true
      hosts:
        - http+unix:///var/shared/beat.sock
`
	tests := []struct {
		name       string
		userConfig map[string]any
		want       string // YAML
		wantErr    string
	}{
		{
			name: "user module is merged into the operator one: other settings follow the operator",
			userConfig: map[string]any{
				"metricbeat.modules": []any{
					map[string]any{"module": "beat", "period": "1m", "metricsets": []any{"stats"}},
				},
			},
			want: `
metricbeat:
  modules:
    - module: beat
      period: 1m
      metricsets:
        - stats
      xpack:
        enabled: true
      hosts:
        - http+unix:///var/shared/beat.sock
`,
		},
		{
			name: "connection settings of a module the operator configures are rejected",
			userConfig: map[string]any{
				"metricbeat.modules": []any{
					map[string]any{
						"module":            "beat",
						"period":            "1m",
						"hosts":             []any{"http://other:5066"},
						"username":          "other",
						"password":          "other",
						"ssl":               map[string]any{"certificate": "/tmp/user-client.crt"},
						"basepath":          "/other",
						"path":              "/other",
						"proxy_url":         "http://proxy:3128",
						"proxy_headers":     map[string]any{"X-Custom": "1"},
						"proxy_disable":     false,
						"headers":           map[string]any{"Authorization": "ApiKey other"},
						"auth":              map[string]any{"api_key": "id:key"},
						"bearer_token_file": "/tmp/token",
						"api_key":           "id:key",
					},
				},
			},
			wantErr: "metricbeat.modules: the entry for the module beat, which is already configured, cannot set api_key, auth, basepath, bearer_token_file, headers, hosts, password, path, proxy_disable, proxy_headers, proxy_url, ssl, username",
		},
		{
			name: "connection settings written in dotted form are rejected too",
			userConfig: map[string]any{
				"metricbeat.modules": []any{
					map[string]any{"module": "beat", "ssl.verification_mode": "none", "auth.api_key": "id:key"},
				},
			},
			wantErr: "cannot set auth, ssl",
		},
		{
			name: "several user entries for a module the operator configures are rejected",
			userConfig: map[string]any{
				"metricbeat.modules": []any{
					map[string]any{"module": "beat", "metricsets": []any{"stats"}},
					map[string]any{"module": "beat", "metricsets": []any{"state"}, "period": "1h"},
				},
			},
			wantErr: "while merging the user configuration of metricbeat: metricbeat.modules: several entries for the module beat",
		},
		{
			name: "several user entries for a module the operator does not configure are all added",
			userConfig: map[string]any{
				"metricbeat.modules": []any{
					map[string]any{"module": "system", "period": "10s", "metricsets": []any{"cpu"}},
					map[string]any{"module": "system", "period": "1m", "metricsets": []any{"memory"}},
				},
			},
			want: `
metricbeat:
  modules:
    - module: beat
      period: 10s
      metricsets:
        - stats
        - state
      xpack:
        enabled: true
      hosts:
        - http+unix:///var/shared/beat.sock
    - module: system
      period: 10s
      metricsets:
        - cpu
    - module: system
      period: 1m
      metricsets:
        - memory
`,
		},
		{
			name: "module the user does not define is untouched",
			userConfig: map[string]any{
				"metricbeat.modules": []any{map[string]any{"module": "system", "period": "30s", "username": "kept"}},
			},
			want: `
metricbeat:
  modules:
    - module: beat
      period: 10s
      metricsets:
        - stats
        - state
      xpack:
        enabled: true
      hosts:
        - http+unix:///var/shared/beat.sock
    - module: system
      period: 30s
      username: kept
`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := mergeConfig("metricbeat", baseConfig, settings.MustCanonicalConfig(tt.userConfig), map[string]any{})

			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			require.Contains(t, gotErr, tt.wantErr)
			require.Equal(t, tt.wantErr == "", gotErr == "")
			if err != nil {
				return
			}

			var gotYAML, wantYAML map[string]any
			require.NoError(t, yaml.Unmarshal(got, &gotYAML))
			require.NoError(t, yaml.Unmarshal([]byte(tt.want), &wantYAML))
			assert.Equal(t, wantYAML, gotYAML)
		})
	}
}

func TestIsVersionGTE(t *testing.T) {
	tests := []struct {
		name    string
		version semver.Version
		minVer  string
		want    bool
	}{
		{
			name:    "release equal to min",
			version: semver.MustParse("9.4.0"),
			minVer:  "9.4.0",
			want:    true,
		},
		{
			name:    "release above min",
			version: semver.MustParse("9.5.0"),
			minVer:  "9.4.0",
			want:    true,
		},
		{
			name:    "release below min",
			version: semver.MustParse("9.3.0"),
			minVer:  "9.4.0",
			want:    false,
		},
		{
			name:    "SNAPSHOT equal to min",
			version: semver.MustParse("9.4.0-SNAPSHOT"),
			minVer:  "9.4.0",
			want:    true,
		},
		{
			name:    "SNAPSHOT below min",
			version: semver.MustParse("9.3.0-SNAPSHOT"),
			minVer:  "9.4.0",
			want:    false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			funcs := TemplateFuncs(tt.version)
			isGTE, ok := funcs["isVersionGTE"].(func(string) (bool, error))
			require.True(t, ok, "isVersionGTE should be func(string) (bool, error)")
			got, err := isGTE(tt.minVer)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestRenderTemplateWithSnapshot(t *testing.T) {
	tpl := `{{- if isVersionGTE "9.4.0" }}querylog: true{{- end }}`
	got, err := RenderTemplate(semver.MustParse("9.4.0-SNAPSHOT"), tpl, nil)
	require.NoError(t, err)
	assert.Equal(t, "querylog: true", got)
}

// Verify the isVersionGTE template function signature matches what template.FuncMap expects.
func TestTemplateFuncsSignature(t *testing.T) {
	funcs := TemplateFuncs(semver.MustParse("8.0.0"))
	_, err := template.New("").Funcs(funcs).Parse(`{{ isVersionGTE "8.0.0" }}`)
	require.NoError(t, err)
}

func Test_buildOutputConfig_withClientCert(t *testing.T) {
	authSecret := &corev1.Secret{
		Name:      "monitored-default-monitoring-beat-es-mon-user",
		Namespace: "default",
		Data: map[string][]byte{
			"default-monitored-default-monitoring-beat-es-mon-user": []byte("password"),
		},
	}
	fakeClient := k8s.NewFakeClient(authSecret)

	associated := &esv1.Elasticsearch{
		Name:      "monitored",
		Namespace: "default",
		Annotations: map[string]string{
			commonv1.ElasticsearchConfigAnnotationName(commonv1.ObjectSelector{Name: "monitoring", Namespace: "default"}): `
{
	"authSecretName": "monitored-default-monitoring-beat-es-mon-user",
	"authSecretKey": "default-monitored-default-monitoring-beat-es-mon-user",
	"isServiceAccount": false,
	"caCertProvided": true,
	"caSecretName": "monitored-es-monitoring-default-monitoring-ca",
	"url": "https://monitoring-es-http.default.svc:9200",
	"version": "8.4.0",
	"clientCertSecretName": "monitored-es-monitoring-client-cert"
}
`,
		},
		Spec: esv1.ElasticsearchSpec{
			Monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: []commonv1.ObjectSelector{{Name: "monitoring"}}},
			},
		},
	}

	assocs := associated.GetAssociations()
	require.Len(t, assocs, 1)

	outputCfg, _, clientCertVolume, err := buildOutputConfig(context.Background(), fakeClient, assocs[0], "8.8.0")
	require.NoError(t, err)

	// Verify ssl.certificate and ssl.key are set in the output config
	certPath, ok := outputCfg["ssl.certificate"]
	require.True(t, ok, "ssl.certificate should be set in the output config")
	assert.Contains(t, certPath, certificates.CertFileName)

	keyPath, ok := outputCfg["ssl.key"]
	require.True(t, ok, "ssl.key should be set in the output config")
	assert.Contains(t, keyPath, certificates.KeyFileName)

	// Verify the client cert volume is returned
	require.NotNil(t, clientCertVolume, "client cert volume should be returned when clientCertSecretName is set")
	assert.Equal(t, "monitored-es-monitoring-client-cert", clientCertVolume.Volume().VolumeSource.Secret.SecretName)
}
