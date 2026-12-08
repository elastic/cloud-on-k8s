// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package stackmon

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	toolsevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/driver"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/stackmon/validations"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

// testModules are the modules the operator configures in the Beats of the tests.
var testModules = validations.ManagedModules{Metricbeat: []string{"elasticsearch"}, Filebeat: []string{"elasticsearch"}}

const invalidOutputMsg = "Only the `elasticsearch` output can be configured, the operator injects its connection settings"

func userConfigSecret(name, key, content string) *corev1.Secret {
	return &corev1.Secret{Namespace: "ns", Name: name, Data: map[string][]byte{key: []byte(content)}}
}

func TestReconcileUserConfigs(t *testing.T) {
	cfg := func(data map[string]any) *commonv1.Config { return &commonv1.Config{Data: data} }
	monitoringRefs := []commonv1.ObjectSelector{{Name: "mon"}}

	tests := []struct {
		name            string
		monitoring      commonv1.Monitoring
		runtimeObjs     []client.Object
		client          k8s.Client // defaults to a fake client holding runtimeObjs
		existingWatches []string
		wantErr         string
		wantWatches     []string
		// wantEvents are prefixes of the events, in the order they are emitted
		wantEvents []string
	}{
		{
			name:        "nothing set: no watches",
			wantWatches: []string{},
		},
		{
			name: "inline configs: no watches",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, Config: cfg(map[string]any{"logging.level": "debug"})},
				Logs:    commonv1.LogsMonitoring{ElasticsearchRefs: monitoringRefs, Config: cfg(map[string]any{"output.elasticsearch.index": "custom"})},
			},
			wantWatches: []string{},
		},
		{
			name: "monitoring not enabled: the configuration is ignored, no error and no watch, a stale watch is removed",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ConfigRef: &commonv1.ConfigSource{SecretName: "metrics-config"}},
				Logs:    commonv1.LogsMonitoring{Config: cfg(map[string]any{"output.kafka.hosts": []any{"kafka:9092"}})},
			},
			existingWatches: []string{"ns/resource/monitoring-metrics-configref"},
			wantWatches:     []string{},
		},
		{
			name: "monitoring enabled for one Beat only: the other Beat's configuration is ignored",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "metrics-config"}},
				Logs:    commonv1.LogsMonitoring{ConfigRef: &commonv1.ConfigSource{SecretName: "logs-config"}},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("metrics-config", commonv1.MetricbeatConfigFileName, "logging.level: debug\n"),
			},
			wantWatches: []string{"ns/resource/monitoring-metrics-configref"},
		},
		{
			name: "configRefs: one watch per beat",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "metrics-config"}},
				Logs:    commonv1.LogsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "logs-config"}},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("metrics-config", commonv1.MetricbeatConfigFileName, "logging.level: debug\n"),
				userConfigSecret("logs-config", commonv1.FilebeatConfigFileName, "output.elasticsearch.index: custom\n"),
			},
			wantWatches: []string{"ns/resource/monitoring-logs-configref", "ns/resource/monitoring-metrics-configref"},
		},
		{
			name: "config and configRef both set: configRef is ignored, its Secret is not read, a stale watch is removed",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{
					ElasticsearchRefs: monitoringRefs,
					Config:            cfg(map[string]any{"logging.level": "debug"}),
					ConfigRef:         &commonv1.ConfigSource{SecretName: "metrics-config"},
				},
			},
			existingWatches: []string{"ns/resource/monitoring-metrics-configref"},
			wantWatches:     []string{},
		},
		{
			name:            "configRefs cleared: existing watches are removed",
			existingWatches: []string{"ns/resource/monitoring-logs-configref", "ns/resource/monitoring-metrics-configref"},
			wantWatches:     []string{},
		},
		{
			name: "configRef to a missing secret: error, the secret is still watched",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "metrics-config"}},
			},
			wantErr:     "while parsing spec.monitoring.metrics.configRef: secrets \"metrics-config\" not found",
			wantWatches: []string{"ns/resource/monitoring-metrics-configref"},
			wantEvents:  []string{"Warning Unexpected unable to retrieve spec.monitoring.metrics.configRef secret ns/metrics-config: not found"},
		},
		{
			name: "metrics Secret missing: the logs watch is still registered and its Secret is read",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "metrics-config"}},
				Logs:    commonv1.LogsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "logs-config"}},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("logs-config", commonv1.FilebeatConfigFileName, "output.elasticsearch.index: custom\n"),
			},
			wantErr:     "while parsing spec.monitoring.metrics.configRef: secrets \"metrics-config\" not found",
			wantWatches: []string{"ns/resource/monitoring-metrics-configref", "ns/resource/monitoring-logs-configref"},
			wantEvents:  []string{"Warning Unexpected unable to retrieve spec.monitoring.metrics.configRef secret ns/metrics-config: not found"},
		},
		{
			name: "metrics Secret missing and logs configRef cleared: the stale logs watch is removed",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "metrics-config"}},
			},
			existingWatches: []string{"ns/resource/monitoring-logs-configref"},
			wantErr:         "while parsing spec.monitoring.metrics.configRef: secrets \"metrics-config\" not found",
			wantWatches:     []string{"ns/resource/monitoring-metrics-configref"},
			wantEvents:      []string{"Warning Unexpected unable to retrieve spec.monitoring.metrics.configRef secret ns/metrics-config: not found"},
		},
		{
			name: "both Secrets missing: both errors are reported",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "metrics-config"}},
				Logs:    commonv1.LogsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "logs-config"}},
			},
			wantErr:     "[while parsing spec.monitoring.metrics.configRef: secrets \"metrics-config\" not found, while parsing spec.monitoring.logs.configRef: secrets \"logs-config\" not found]",
			wantWatches: []string{"ns/resource/monitoring-metrics-configref", "ns/resource/monitoring-logs-configref"},
			wantEvents: []string{
				"Warning Unexpected unable to retrieve spec.monitoring.metrics.configRef secret ns/metrics-config: not found",
				"Warning Unexpected unable to retrieve spec.monitoring.logs.configRef secret ns/logs-config: not found",
			},
		},
		{
			name: "configRef with an output other than elasticsearch: error and event",
			monitoring: commonv1.Monitoring{
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "logs-config"}},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("logs-config", commonv1.FilebeatConfigFileName, "output.logstash.hosts: [\"ls:5044\"]\n"),
			},
			wantErr:     "filebeat.yml in configRef secret ns/logs-config: spec.monitoring.logs.configRef.output.logstash: Forbidden: " + invalidOutputMsg,
			wantWatches: []string{"ns/resource/monitoring-logs-configref"},
			wantEvents:  []string{"Warning Validation filebeat.yml in configRef secret ns/logs-config: spec.monitoring.logs.configRef.output.logstash: Forbidden: " + invalidOutputMsg},
		},
		{
			name: "inline config with an output other than elasticsearch: error and event",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, Config: cfg(map[string]any{"output.kafka.hosts": []any{"kafka:9092"}})},
			},
			wantErr:     "spec.monitoring.metrics.config.output.kafka: Forbidden: " + invalidOutputMsg,
			wantWatches: []string{},
			wantEvents:  []string{"Warning Validation spec.monitoring.metrics.config.output.kafka: Forbidden: " + invalidOutputMsg},
		},
		{
			name: "configRef to a secret missing the key of the beat: error and event",
			monitoring: commonv1.Monitoring{
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "logs-config"}},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("logs-config", commonv1.MetricbeatConfigFileName, "logging.level: debug\n"),
			},
			wantErr:     "while parsing spec.monitoring.logs.configRef: unable to retrieve configRef secret ns/logs-config: missing key filebeat.yml",
			wantWatches: []string{"ns/resource/monitoring-logs-configref"},
			wantEvents:  []string{"Warning Validation while parsing spec.monitoring.logs.configRef: unable to retrieve configRef secret ns/logs-config: missing key filebeat.yml"},
		},
		{
			name: "configRef to a secret that cannot be parsed: error and event",
			monitoring: commonv1.Monitoring{
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "logs-config"}},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("logs-config", commonv1.FilebeatConfigFileName, "a: b: c\n"),
			},
			wantErr:     "while parsing spec.monitoring.logs.configRef: unable to parse filebeat.yml in configRef secret ns/logs-config",
			wantWatches: []string{"ns/resource/monitoring-logs-configref"},
			wantEvents:  []string{"Warning Validation unable to parse filebeat.yml in spec.monitoring.logs.configRef secret ns/logs-config"},
		},
		{
			name: "configRef with several entries for a module the operator configures: error and event",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "metrics-config"}},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("metrics-config", commonv1.MetricbeatConfigFileName, "metricbeat.modules:\n- module: elasticsearch\n- module: elasticsearch\n"),
			},
			wantErr:     "spec.monitoring.metrics.configRef secret ns/metrics-config: metricbeat.modules: several entries for the module elasticsearch",
			wantWatches: []string{"ns/resource/monitoring-metrics-configref"},
			wantEvents:  []string{"Warning Validation spec.monitoring.metrics.configRef secret ns/metrics-config: metricbeat.modules: several entries for the module elasticsearch"},
		},
		{
			name: "inline config with connection settings in the entry of a module the operator configures: error and event",
			monitoring: commonv1.Monitoring{
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: monitoringRefs, Config: cfg(map[string]any{
					"filebeat.modules": []any{map[string]any{"module": "elasticsearch", "ssl.verification_mode": "none"}},
				})},
			},
			wantErr:     "spec.monitoring.logs.config: filebeat.modules: the entry for the module elasticsearch, which is already configured, cannot set ssl",
			wantWatches: []string{},
			wantEvents:  []string{"Warning Validation spec.monitoring.logs.config: filebeat.modules: the entry for the module elasticsearch, which is already configured, cannot set ssl"},
		},
		{
			name: "configRef whose modules are not a list: error and event",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "metrics-config"}},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("metrics-config", commonv1.MetricbeatConfigFileName, "metricbeat.modules:\n  module: elasticsearch\n"),
			},
			wantErr:     "spec.monitoring.metrics.configRef secret ns/metrics-config: metricbeat.modules: must be a list of modules",
			wantWatches: []string{"ns/resource/monitoring-metrics-configref"},
			wantEvents:  []string{"Warning Validation spec.monitoring.metrics.configRef secret ns/metrics-config: metricbeat.modules: must be a list of modules"},
		},
		{
			name: "configRef to a secret holding a list: error and event",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "metrics-config"}},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("metrics-config", commonv1.MetricbeatConfigFileName, "- module: elasticsearch\n  period: 30s\n"),
			},
			wantErr:     "metricbeat.yml in configRef secret ns/metrics-config must be a map of settings, not a list",
			wantWatches: []string{"ns/resource/monitoring-metrics-configref"},
			wantEvents:  []string{"Warning Validation spec.monitoring.metrics.configRef: Invalid value: \"\": metricbeat.yml in configRef secret ns/metrics-config must be a map of settings, not a list"},
		},
		{
			name: "configRef whose output is a list: error and event",
			monitoring: commonv1.Monitoring{
				Logs: commonv1.LogsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "logs-config"}},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("logs-config", commonv1.FilebeatConfigFileName, "output:\n- elasticsearch:\n    index: custom\n"),
			},
			wantErr:     "filebeat.yml in configRef secret ns/logs-config: spec.monitoring.logs.configRef.output: Invalid value: \"\": " + validations.NotAMapMsg,
			wantWatches: []string{"ns/resource/monitoring-logs-configref"},
			wantEvents:  []string{"Warning Validation filebeat.yml in configRef secret ns/logs-config: spec.monitoring.logs.configRef.output: Invalid value: \"\": " + validations.NotAMapMsg},
		},
		{
			name: "inline config that cannot be parsed: error and event",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, Config: cfg(map[string]any{"a": "x", "a.b": "y"})},
			},
			// the parsing error depends on the order in which the keys are visited, which is random
			wantErr:     "spec.monitoring.metrics.config: Invalid value: \"\": unable to parse the configuration: ",
			wantWatches: []string{},
			wantEvents:  []string{"Warning Validation spec.monitoring.metrics.config: Invalid value: \"\": unable to parse the configuration: "},
		},
		{
			name: "error that does not come from the API server reading the secret: error, no event",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "metrics-config"}},
			},
			client:      k8s.NewFailingClient(context.DeadlineExceeded),
			wantErr:     "while parsing spec.monitoring.metrics.configRef: context deadline exceeded",
			wantWatches: []string{"ns/resource/monitoring-metrics-configref"},
		},
		{
			name: "error reading the secret: error, the secret is still watched, no event",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: monitoringRefs, ConfigRef: &commonv1.ConfigSource{SecretName: "metrics-config"}},
			},
			client:      k8s.NewFailingClient(apierrors.NewServiceUnavailable("unavailable")),
			wantErr:     "while parsing spec.monitoring.metrics.configRef: unavailable",
			wantWatches: []string{"ns/resource/monitoring-metrics-configref"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := watches.NewDynamicWatches("testCtr")
			for _, existingWatch := range tt.existingWatches {
				require.NoError(t, w.Secrets.AddHandler(watches.NamedWatch[*corev1.Secret]{Name: existingWatch}))
			}
			recorder := toolsevents.NewFakeRecorder(10)
			c := tt.client
			if c == nil {
				c = k8s.NewFakeClient(tt.runtimeObjs...)
			}
			d := driver.TestDriver{Client: c, Watches: w, FakeRecorder: recorder}

			res := esv1.Elasticsearch{Namespace: "ns", Name: "resource", Spec: esv1.ElasticsearchSpec{Monitoring: tt.monitoring}}
			err := ReconcileUserConfigs(t.Context(), d, &res, testModules)

			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			require.Contains(t, gotErr, tt.wantErr)
			require.Equal(t, tt.wantErr == "", gotErr == "")
			require.ElementsMatch(t, tt.wantWatches, w.Secrets.Registrations())

			gotEvents := []string{}
			for len(recorder.Events) > 0 {
				gotEvents = append(gotEvents, <-recorder.Events)
			}
			require.Len(t, gotEvents, len(tt.wantEvents), "events: %v", gotEvents)
			for i, wantEvent := range tt.wantEvents {
				require.True(t, strings.HasPrefix(gotEvents[i], wantEvent), "event %d: got %q, want prefix %q", i, gotEvents[i], wantEvent)
			}
		})
	}
}

func TestBeatUserConfig(t *testing.T) {
	cfg := func(data map[string]any) *commonv1.Config { return &commonv1.Config{Data: data} }
	ref := func(name string) *commonv1.ConfigSource { return &commonv1.ConfigSource{SecretName: name} }

	tests := []struct {
		name           string
		monitoring     commonv1.Monitoring
		runtimeObjs    []client.Object
		wantMetricbeat *settings.CanonicalConfig
		wantFilebeat   *settings.CanonicalConfig
		wantErr        string
	}{
		{
			name: "nothing set: no configs, the sidecar configurations are built as without user configuration",
		},
		{
			name: "configRef without a secret name: no configs",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ConfigRef: ref("")},
			},
		},
		{
			name: "inline configs, each beat reads its own",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{Config: cfg(map[string]any{"logging.level": "debug"})},
				Logs:    commonv1.LogsMonitoring{Config: cfg(map[string]any{"output.elasticsearch.index": "custom"})},
			},
			wantMetricbeat: settings.MustCanonicalConfig(map[string]any{"logging.level": "debug"}),
			wantFilebeat:   settings.MustCanonicalConfig(map[string]any{"output.elasticsearch.index": "custom"}),
		},
		{
			name: "configRefs, each beat reads its own key",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ConfigRef: ref("metrics-config")},
				Logs:    commonv1.LogsMonitoring{ConfigRef: ref("logs-config")},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("metrics-config", commonv1.MetricbeatConfigFileName, "logging.level: debug\n"),
				userConfigSecret("logs-config", commonv1.FilebeatConfigFileName, "output.elasticsearch.index: custom\n"),
			},
			wantMetricbeat: settings.MustCanonicalConfig(map[string]any{"logging.level": "debug"}),
			wantFilebeat:   settings.MustCanonicalConfig(map[string]any{"output.elasticsearch.index": "custom"}),
		},
		{
			name: "config and configRef both set: config takes precedence",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{Config: cfg(map[string]any{"logging.level": "debug"}), ConfigRef: ref("metrics-config")},
				// the Secret is not read
				Logs: commonv1.LogsMonitoring{Config: cfg(map[string]any{"output.elasticsearch.index": "custom"}), ConfigRef: ref("missing")},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("metrics-config", commonv1.MetricbeatConfigFileName, "logging.level: info\nlogging.to_stderr: true\n"),
			},
			wantMetricbeat: settings.MustCanonicalConfig(map[string]any{"logging.level": "debug"}),
			wantFilebeat:   settings.MustCanonicalConfig(map[string]any{"output.elasticsearch.index": "custom"}),
		},
		{
			name: "configRef to a missing secret",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ConfigRef: ref("metrics-config")},
			},
			wantErr: "while parsing spec.monitoring.metrics.configRef: secrets \"metrics-config\" not found",
		},
		{
			name: "configRef to a secret missing the key of the beat",
			monitoring: commonv1.Monitoring{
				Logs: commonv1.LogsMonitoring{ConfigRef: ref("logs-config")},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("logs-config", commonv1.MetricbeatConfigFileName, "logging.level: debug\n"),
			},
			wantErr: "while parsing spec.monitoring.logs.configRef: unable to retrieve configRef secret ns/logs-config: missing key filebeat.yml",
		},
		{
			name: "configRef with invalid YAML: the parsing error, which may quote the secret, is not returned",
			monitoring: commonv1.Monitoring{
				Logs: commonv1.LogsMonitoring{ConfigRef: ref("logs-config")},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("logs-config", commonv1.FilebeatConfigFileName, "password: [s3cr3t\n"),
			},
			wantErr: "while parsing spec.monitoring.logs.configRef: unable to parse filebeat.yml in configRef secret ns/logs-config",
		},
		{
			name: "configRef with an output other than elasticsearch",
			monitoring: commonv1.Monitoring{
				Logs: commonv1.LogsMonitoring{ConfigRef: ref("logs-config")},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("logs-config", commonv1.FilebeatConfigFileName, "output.logstash.hosts: [\"ls:5044\"]\n"),
			},
			wantErr: "filebeat.yml in configRef secret ns/logs-config: spec.monitoring.logs.configRef.output.logstash: Forbidden: " + invalidOutputMsg,
		},
		{
			name: "configRef holding a list: rejected instead of ignored, the content of the secret is not returned",
			monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ConfigRef: ref("metrics-config")},
			},
			runtimeObjs: []client.Object{
				userConfigSecret("metrics-config", commonv1.MetricbeatConfigFileName, "- module: elasticsearch\n  password: s3cr3t\n"),
			},
			wantErr: "spec.monitoring.metrics.configRef: Invalid value: \"\": metricbeat.yml in configRef secret ns/metrics-config must be a map of settings, not a list",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := k8s.NewFakeClient(tt.runtimeObjs...)
			metricbeat, metricbeatErr := MetricbeatUserConfig(context.Background(), c, "ns", tt.monitoring)
			filebeat, filebeatErr := FilebeatUserConfig(context.Background(), c, "ns", tt.monitoring)

			// each case sets up an error for at most one beat
			gotErr := ""
			for _, err := range []error{metricbeatErr, filebeatErr} {
				if err != nil {
					gotErr = err.Error()
				}
			}
			require.Equal(t, tt.wantErr, gotErr)
			require.Equal(t, tt.wantMetricbeat, metricbeat)
			require.Equal(t, tt.wantFilebeat, filebeat)
		})
	}
}

func TestRemoveUserConfigWatches(t *testing.T) {
	monitoring := commonv1.Monitoring{
		Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: []commonv1.ObjectSelector{{Name: "mon"}}, ConfigRef: &commonv1.ConfigSource{SecretName: "metrics-config"}},
		Logs:    commonv1.LogsMonitoring{ElasticsearchRefs: []commonv1.ObjectSelector{{Name: "mon"}}, ConfigRef: &commonv1.ConfigSource{SecretName: "logs-config"}},
	}
	w := watches.NewDynamicWatches("testCtr")
	// another watch of the same resource, and the watches of another resource, must be left alone
	for _, other := range []string{"ns-resource-configref", "ns/other/monitoring-metrics-configref"} {
		require.NoError(t, w.Secrets.AddHandler(watches.NamedWatch[*corev1.Secret]{Name: other}))
	}
	d := driver.TestDriver{
		Client: k8s.NewFakeClient(
			userConfigSecret("metrics-config", commonv1.MetricbeatConfigFileName, "logging.level: debug\n"),
			userConfigSecret("logs-config", commonv1.FilebeatConfigFileName, "output.elasticsearch.index: custom\n"),
		),
		Watches:      w,
		FakeRecorder: toolsevents.NewFakeRecorder(10),
	}
	res := esv1.Elasticsearch{Namespace: "ns", Name: "resource", Spec: esv1.ElasticsearchSpec{Monitoring: monitoring}}
	require.NoError(t, ReconcileUserConfigs(t.Context(), d, &res, testModules))
	require.ElementsMatch(t,
		[]string{"ns-resource-configref", "ns/other/monitoring-metrics-configref", "ns/resource/monitoring-metrics-configref", "ns/resource/monitoring-logs-configref"},
		w.Secrets.Registrations(),
	)

	RemoveUserConfigWatches(w, types.NamespacedName{Namespace: "ns", Name: "resource"})

	require.ElementsMatch(t, []string{"ns-resource-configref", "ns/other/monitoring-metrics-configref"}, w.Secrets.Registrations())
}

func TestReportUserConfigError(t *testing.T) {
	configErr := errors.New("bad monitoring config")
	otherErr := errors.New("sidecar build failed")

	tests := []struct {
		name    string
		results func() *reconciler.Results
		err     error
		want    []string
	}{
		{
			name:    "no error: results untouched",
			results: func() *reconciler.Results { return reconciler.NewResult(context.Background()) },
			want:    []string{},
		},
		{
			name:    "error is added to clean results",
			results: func() *reconciler.Results { return reconciler.NewResult(context.Background()) },
			err:     configErr,
			want:    []string{"bad monitoring config"},
		},
		{
			name: "results already holding an error: not duplicated",
			results: func() *reconciler.Results {
				return reconciler.NewResult(context.Background()).WithError(otherErr)
			},
			err:  configErr,
			want: []string{"sidecar build failed"},
		},
		{
			name: "results holding an error and no config error: untouched",
			results: func() *reconciler.Results {
				return reconciler.NewResult(context.Background()).WithError(otherErr)
			},
			want: []string{"sidecar build failed"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results := tt.results()

			ReportUserConfigError(results, tt.err)

			_, aggregated := results.Aggregate()
			got := []string{}
			if aggregated != nil {
				got = []string{aggregated.Error()}
			}
			require.Equal(t, tt.want, got)
		})
	}
}

// The Beat and Logstash controllers register the watch of their own `configRef`, named by common.ConfigRefWatchName, in
// the same watches. A resource named after the monitoring watch of another one must not share its watch name.
func TestUserConfigWatchName_doesNotCollideWithConfigRefWatchName(t *testing.T) {
	foo := types.NamespacedName{Namespace: "ns", Name: "foo"}
	other := types.NamespacedName{Namespace: "ns", Name: "foo-monitoring-metrics"}
	require.NotEqual(t, common.ConfigRefWatchName(other), userConfigWatchName(foo, validations.MetricsKind))

	w := watches.NewDynamicWatches("testCtr")
	for _, name := range []string{common.ConfigRefWatchName(other), userConfigWatchName(foo, validations.MetricsKind)} {
		require.NoError(t, w.Secrets.AddHandler(watches.NamedWatch[*corev1.Secret]{Name: name}))
	}
	require.Len(t, w.Secrets.Registrations(), 2, "one watch replaced the other")

	RemoveUserConfigWatches(w, foo)

	require.Equal(t, []string{common.ConfigRefWatchName(other)}, w.Secrets.Registrations(), "the watch of the other resource is gone")
}
