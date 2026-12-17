// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package validations

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
)

func TestValidate(t *testing.T) {
	tests := []struct {
		name  string
		es    esv1.Elasticsearch
		isErr bool
	}{
		{
			name: "without monitoring",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "7.13.1",
				},
			},
			isErr: false,
		},
		{
			name: "with monitoring",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "7.14.0",
					Monitoring: commonv1.Monitoring{
						Metrics: commonv1.MetricsMonitoring{
							ElasticsearchRefs: []commonv1.ObjectSelector{{Name: "m1", Namespace: "b"}},
						},
						Logs: commonv1.LogsMonitoring{
							ElasticsearchRefs: []commonv1.ObjectSelector{{Name: "m1", Namespace: "b"}},
						},
					},
				},
			},
			isErr: false,
		},
		{
			name: "with not supported version",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "7.13.1",
					Monitoring: commonv1.Monitoring{
						Metrics: commonv1.MetricsMonitoring{
							ElasticsearchRefs: []commonv1.ObjectSelector{{Name: "m1", Namespace: "b"}},
						},
					},
				},
			},
			isErr: true,
		},
		{
			name: "with not only one elasticsearch ref for metrics",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "7.14.0",
					Monitoring: commonv1.Monitoring{
						Metrics: commonv1.MetricsMonitoring{
							ElasticsearchRefs: []commonv1.ObjectSelector{
								{Name: "m1", Namespace: "b"},
								{Name: "m2", Namespace: "c"},
							},
						},
					},
				},
			},
			isErr: true,
		},
		{
			name: "with not only one elasticsearch ref for logs",
			es: esv1.Elasticsearch{
				Spec: esv1.ElasticsearchSpec{
					Version: "7.14.0",
					Monitoring: commonv1.Monitoring{
						Logs: commonv1.LogsMonitoring{
							ElasticsearchRefs: []commonv1.ObjectSelector{
								{Name: "m1", Namespace: "b"},
								{Name: "m2", Namespace: "c"},
							},
						},
					},
				},
			},
			isErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(&tc.es, tc.es.Spec.Version, MinStackVersion)
			if len(err) > 0 {
				require.True(t, tc.isErr)
			} else {
				require.False(t, tc.isErr)
			}
		})
	}
}

func TestValidateConfigs(t *testing.T) {
	cfg := func(data map[string]any) *commonv1.Config { return &commonv1.Config{Data: data} }
	ref := &commonv1.ConfigSource{SecretName: "user-config"}
	refs := []commonv1.ObjectSelector{{Name: "monitoring"}}

	tests := []struct {
		name       string
		monitoring commonv1.Monitoring
		want       []string
	}{
		{
			name: "no config",
		},
		{
			name: "inline config with the elasticsearch output only",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"output":     map[string]any{"elasticsearch": map[string]any{"index": "custom-%{[agent.version]}"}},
					"processors": []any{map[string]any{"add_host_metadata": map[string]any{}}},
				})},
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"output.elasticsearch.index": "custom"})},
			},
		},
		{
			name: "configRef only",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, ConfigRef: ref},
				Logs:    commonv1.LogsMonitoring{ElasticsearchRefs: refs, ConfigRef: ref},
			},
		},
		{
			name: "empty inline config",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(nil)},
			},
		},
		{
			name: "config and configRef without elasticsearchRefs: the Beat would not be deployed",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{Config: cfg(map[string]any{"logging.level": "debug"})},
				Logs:    commonv1.LogsMonitoring{ConfigRef: ref},
			},
			want: []string{
				"Forbidden spec.monitoring.metrics.config",
				"Forbidden spec.monitoring.logs.configRef",
			},
		},
		{
			name: "elasticsearchRefs on one Beat only: the configuration of the other is rejected",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"logging.level": "debug"})},
				Logs:    commonv1.LogsMonitoring{Config: cfg(map[string]any{"logging.level": "debug"})},
			},
			want: []string{"Forbidden spec.monitoring.logs.config"},
		},
		{
			name: "empty elasticsearchRef: the Beat would not be deployed",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: []commonv1.ObjectSelector{{}}, Config: cfg(map[string]any{"logging.level": "debug"})},
			},
			want: []string{"Forbidden spec.monitoring.metrics.config"},
		},
		{
			name: "configRef without a secret name",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, ConfigRef: &commonv1.ConfigSource{}},
				Logs:    commonv1.LogsMonitoring{ElasticsearchRefs: refs, ConfigRef: &commonv1.ConfigSource{}},
			},
			want: []string{
				"Required value spec.monitoring.metrics.configRef.secretName",
				"Required value spec.monitoring.logs.configRef.secretName",
			},
		},
		{
			name: "config and configRef on metrics",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"logging.level": "debug"}), ConfigRef: ref},
			},
			want: []string{
				"Forbidden spec.monitoring.metrics.config",
				"Forbidden spec.monitoring.metrics.configRef",
			},
		},
		{
			name: "config and configRef on logs",
			monitoring: commonv1.Monitoring{
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"logging.level": "debug"}), ConfigRef: ref},
			},
			want: []string{
				"Forbidden spec.monitoring.logs.config",
				"Forbidden spec.monitoring.logs.configRef",
			},
		},
		{
			name: "other output, nested form",
			monitoring: commonv1.Monitoring{
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"output": map[string]any{"logstash": map[string]any{"hosts": []any{"ls:5044"}}},
				})},
			},
			want: []string{"Forbidden spec.monitoring.logs.config.output.logstash"},
		},
		{
			name: "other output, dotted form",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"output.kafka.hosts": []any{"kafka:9092"}})},
			},
			want: []string{"Forbidden spec.monitoring.metrics.config.output.kafka"},
		},
		{
			name: "elasticsearch and other outputs",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"output.elasticsearch.index": "custom",
					"output.logstash.hosts":      []any{"ls:5044"},
					"output.console.enabled":     true,
				})},
			},
			want: []string{
				"Forbidden spec.monitoring.metrics.config.output.console",
				"Forbidden spec.monitoring.metrics.config.output.logstash",
			},
		},
		{
			name: "elasticsearch output enabled setting, in any form: the operator owns it",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"output.elasticsearch.enabled": false})},
				Logs:    commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"output.elasticsearch.enabled": "false"})},
			},
			want: []string{
				"Forbidden spec.monitoring.metrics.config.output.elasticsearch.enabled",
				"Forbidden spec.monitoring.logs.config.output.elasticsearch.enabled",
			},
		},
		{
			name: "elasticsearch output enabled setting, numeric and true",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"output.elasticsearch.enabled": 0})},
				Logs:    commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"output.elasticsearch.enabled": true})},
			},
			want: []string{
				"Forbidden spec.monitoring.metrics.config.output.elasticsearch.enabled",
				"Forbidden spec.monitoring.logs.config.output.elasticsearch.enabled",
			},
		},
		{
			name: "elasticsearch output connection settings, nested or dotted: the operator owns them, other settings are allowed",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"output.elasticsearch": map[string]any{
						"index":    "custom",
						"hosts":    []any{"https://other:9200"},
						"password": "other",
						"ssl":      map[string]any{"verification_mode": "none"},
					},
				})},
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"output.elasticsearch.bulk_max_size":         100,
					"output.elasticsearch.ssl.verification_mode": "none",
					"output.elasticsearch.auth.api_key":          "id:key",
					"output.elasticsearch.headers.X-Custom":      "1",
				})},
			},
			want: []string{
				"Forbidden spec.monitoring.metrics.config.output.elasticsearch.hosts",
				"Forbidden spec.monitoring.metrics.config.output.elasticsearch.password",
				"Forbidden spec.monitoring.metrics.config.output.elasticsearch.ssl",
				"Forbidden spec.monitoring.logs.config.output.elasticsearch.auth",
				"Forbidden spec.monitoring.logs.config.output.elasticsearch.headers",
				"Forbidden spec.monitoring.logs.config.output.elasticsearch.ssl",
			},
		},
		{
			name: "output that is not a map: it would be merged into an output section with several outputs",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"output": []any{map[string]any{"elasticsearch": map[string]any{"index": "custom"}}},
				})},
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"output": "elasticsearch"})},
			},
			want: []string{
				"Invalid value spec.monitoring.metrics.config.output",
				"Invalid value spec.monitoring.logs.config.output",
			},
		},
		{
			name: "elasticsearch output that is not a map: its settings would be ignored or replaced",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"output.elasticsearch": []any{map[string]any{"index": "custom"}},
				})},
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"output.elasticsearch": "custom"})},
			},
			want: []string{
				"Invalid value spec.monitoring.metrics.config.output.elasticsearch",
				"Invalid value spec.monitoring.logs.config.output.elasticsearch",
			},
		},
		{
			name: "null output and elasticsearch output: ignored when merging",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"output": nil})},
				Logs:    commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"output.elasticsearch": nil})},
			},
		},
		{
			name: "cloud settings: they would overwrite the output",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"cloud.id": "other:ZXhhbXBsZS5jb20kMTIzNA=="})},
				Logs:    commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"cloud": map[string]any{"auth": "user:pass"}})},
			},
			want: []string{
				"Forbidden spec.monitoring.metrics.config.cloud",
				"Forbidden spec.monitoring.logs.config.cloud",
			},
		},
		{
			name: "entry for a module the operator configures, without connection settings",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"metricbeat.modules": []any{map[string]any{"module": "elasticsearch", "period": "1m"}},
				})},
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"filebeat.modules": []any{map[string]any{"module": "elasticsearch", "gc.enabled": false}},
				})},
			},
		},
		{
			name: "connection settings in the entry of a module the operator configures, nested or dotted",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"metricbeat": map[string]any{"modules": []any{map[string]any{"module": "elasticsearch", "hosts": []any{"https://other:9200"}}}},
				})},
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"filebeat.modules": []any{map[string]any{"module": "elasticsearch", "ssl.verification_mode": "none"}},
				})},
			},
			want: []string{
				"Forbidden spec.monitoring.metrics.config",
				"Forbidden spec.monitoring.logs.config",
			},
		},
		{
			name: "several entries for a module the operator configures",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"metricbeat.modules": []any{
						map[string]any{"module": "elasticsearch", "period": "1m"},
						map[string]any{"module": "elasticsearch", "period": "1h"},
					},
				})},
			},
			want: []string{"Forbidden spec.monitoring.metrics.config"},
		},
		{
			name: "modules is not a list, or its parent is not a map",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"metricbeat.modules": map[string]any{"module": "elasticsearch", "period": "1m"},
				})},
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"filebeat": "oops"})},
			},
			want: []string{
				"Invalid value spec.monitoring.metrics.config",
				"Invalid value spec.monitoring.logs.config",
			},
		},
		{
			name: "connection settings and several entries for a module the operator does not configure",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{
					"metricbeat.modules": []any{
						map[string]any{"module": "http", "hosts": []any{"https://other:8080"}},
						map[string]any{"module": "http", "hosts": []any{"https://another:8080"}},
					},
				})},
			},
		},
		{
			name: "errors on both beats",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"output.logstash.hosts": []any{"ls:5044"}})},
				Logs:    commonv1.LogsMonitoring{ElasticsearchRefs: refs, Config: cfg(map[string]any{"output.logstash.hosts": []any{"ls:5044"}})},
			},
			want: []string{
				"Forbidden spec.monitoring.metrics.config.output.logstash",
				"Forbidden spec.monitoring.logs.config.output.logstash",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, err := range ValidateConfigs(tt.monitoring, ElasticsearchModules) {
				got = append(got, fmt.Sprintf("%s %s", err.Type, err.Field))
			}
			require.Equal(t, tt.want, got)
		})
	}
}
