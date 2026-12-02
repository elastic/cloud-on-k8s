// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package stackmon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/blang/semver/v4"
	"github.com/gkampitakis/go-snaps/snaps"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	yaml "gopkg.in/yaml.v3"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/defaults"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/stackmon"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/stackmon/monitoring"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/stackmon/validations"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/volume"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/test"
)

func TestWithMonitoring(t *testing.T) {
	sampleEs := esv1.Elasticsearch{
		Name:      "sample",
		Namespace: "aerospace",
		Spec: esv1.ElasticsearchSpec{
			Version: "7.14.0",
		},
	}
	monitoringEsRef := []commonv1.ObjectSelector{{Name: "monitoring", Namespace: "observability"}}
	logsEsRef := []commonv1.ObjectSelector{{Name: "logs", Namespace: "observability"}}

	fakeElasticUserSecret := corev1.Secret{
		Name: "sample-es-internal-users", Namespace: "aerospace",
		Data: map[string][]byte{"elastic-internal-monitoring": []byte("1234567890")},
	}
	fakeMetricsBeatUserSecret := corev1.Secret{
		Name: "sample-observability-monitoring-beat-es-mon-user", Namespace: "aerospace",
		Data: map[string][]byte{"aerospace-sample-observability-monitoring-beat-es-mon-user": []byte("1234567890")},
	}
	fakeLogsBeatUserSecret := corev1.Secret{
		Name: "sample-observability-logs-beat-es-mon-user", Namespace: "aerospace",
		Data: map[string][]byte{"aerospace-sample-observability-logs-beat-es-mon-user": []byte("1234567890")},
	}
	fakeEsHTTPCertSecret := corev1.Secret{
		Name: "sample-es-http-certs-public", Namespace: "aerospace",
		Data: map[string][]byte{"ca.crt": []byte("7H1515N074r341C3r71F1C473")},
	}
	fakeClient := k8s.NewFakeClient(&fakeElasticUserSecret, &fakeMetricsBeatUserSecret, &fakeLogsBeatUserSecret, &fakeEsHTTPCertSecret)

	monitoringAssocConf := commonv1.AssociationConf{
		AuthSecretName: "sample-observability-monitoring-beat-es-mon-user",
		AuthSecretKey:  "aerospace-sample-observability-monitoring-beat-es-mon-user",
		CACertProvided: true,
		CASecretName:   "sample-es-monitoring-observability-monitoring-ca",
		URL:            "https://monitoring-es-http.observability.svc:9200",
		Version:        "7.14.0",
	}
	logsAssocConf := commonv1.AssociationConf{
		AuthSecretName: "sample-observability-logs-beat-es-mon-user",
		AuthSecretKey:  "aerospace-sample-observability-logs-beat-es-mon-user",
		CACertProvided: true,
		CASecretName:   "sample-es-logs-observability-monitoring-ca",
		URL:            "https://logs-es-http.observability.svc:9200",
		Version:        "7.14.0",
	}

	tests := []struct {
		name string
		es   func() esv1.Elasticsearch
	}{
		{
			name: "without monitoring",
			es: func() esv1.Elasticsearch {
				return sampleEs
			},
		},
		{
			name: "with metrics monitoring",
			es: func() esv1.Elasticsearch {
				sampleEs.Spec.Monitoring.Metrics.ElasticsearchRefs = monitoringEsRef
				monitoring.GetMetricsAssociation(&sampleEs)[0].SetAssociationConf(&monitoringAssocConf)
				return sampleEs
			},
		},
		{
			name: "with logs monitoring",
			es: func() esv1.Elasticsearch {
				sampleEs.Spec.Monitoring.Metrics.ElasticsearchRefs = nil
				sampleEs.Spec.Monitoring.Logs.ElasticsearchRefs = monitoringEsRef
				monitoring.GetLogsAssociation(&sampleEs)[0].SetAssociationConf(&monitoringAssocConf)
				return sampleEs
			},
		},
		{
			name: "with metrics and logs monitoring",
			es: func() esv1.Elasticsearch {
				sampleEs.Spec.Monitoring.Metrics.ElasticsearchRefs = monitoringEsRef
				monitoring.GetMetricsAssociation(&sampleEs)[0].SetAssociationConf(&monitoringAssocConf)
				sampleEs.Spec.Monitoring.Logs.ElasticsearchRefs = monitoringEsRef
				monitoring.GetLogsAssociation(&sampleEs)[0].SetAssociationConf(&logsAssocConf)
				return sampleEs
			},
		},
		{
			name: "with metrics and logs monitoring with different es ref",
			es: func() esv1.Elasticsearch {
				sampleEs.Spec.Monitoring.Metrics.ElasticsearchRefs = monitoringEsRef
				monitoring.GetMetricsAssociation(&sampleEs)[0].SetAssociationConf(&monitoringAssocConf)
				sampleEs.Spec.Monitoring.Logs.ElasticsearchRefs = logsEsRef
				monitoring.GetLogsAssociation(&sampleEs)[0].SetAssociationConf(&logsAssocConf)
				return sampleEs
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			es := tc.es()
			builder := defaults.NewPodTemplateBuilder(corev1.PodTemplateSpec{}, esv1.ElasticsearchContainerName)
			_, err := WithMonitoring(context.Background(), fakeClient, builder, es, metadata.Metadata{}, false)
			assert.NoError(t, err)

			actual, err := json.MarshalIndent(builder.PodTemplate, " ", "")
			assert.NoError(t, err)
			snaps.MatchJSON(t, actual)
		})
	}
}

// monitoredEsFixture returns an Elasticsearch with metrics and logs monitoring configured, and a client holding the
// secrets needed to build the Beats sidecars.
func monitoredEsFixture() (esv1.Elasticsearch, k8s.Client) {
	es := esv1.Elasticsearch{
		Name:      "sample",
		Namespace: "aerospace",
		Spec: esv1.ElasticsearchSpec{
			Version: "9.4.0",
			Monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ElasticsearchRefs: []commonv1.ObjectSelector{{Name: "monitoring", Namespace: "observability"}}},
				Logs:    commonv1.LogsMonitoring{ElasticsearchRefs: []commonv1.ObjectSelector{{Name: "monitoring", Namespace: "observability"}}},
			},
		},
	}
	assocConf := commonv1.AssociationConf{
		AuthSecretName: "sample-observability-monitoring-beat-es-mon-user",
		AuthSecretKey:  "aerospace-sample-observability-monitoring-beat-es-mon-user",
		CACertProvided: true,
		CASecretName:   "sample-es-monitoring-observability-monitoring-ca",
		URL:            "https://monitoring-es-http.observability.svc:9200",
		Version:        "9.4.0",
	}
	monitoring.GetMetricsAssociation(&es)[0].SetAssociationConf(&assocConf)
	monitoring.GetLogsAssociation(&es)[0].SetAssociationConf(&assocConf)

	fakeClient := k8s.NewFakeClient(
		&corev1.Secret{
			Name: "sample-es-internal-users", Namespace: "aerospace",
			Data: map[string][]byte{"elastic-internal-monitoring": []byte("1234567890")},
		},
		&corev1.Secret{
			Name: "sample-observability-monitoring-beat-es-mon-user", Namespace: "aerospace",
			Data: map[string][]byte{"aerospace-sample-observability-monitoring-beat-es-mon-user": []byte("1234567890")},
		},
		&corev1.Secret{
			Name: "sample-es-http-certs-public", Namespace: "aerospace",
			Data: map[string][]byte{"ca.crt": []byte("7H1515N074r341C3r71F1C473")},
		},
	)
	return es, fakeClient
}

func TestBeatsUserConfig(t *testing.T) {
	es, fakeClient := monitoredEsFixture()

	tests := []struct {
		name       string
		metricbeat map[string]any
		filebeat   map[string]any
	}{
		{
			name: "no user config",
		},
		{
			name: "settings, output index and extra input",
			metricbeat: map[string]any{
				"logging.metrics.enabled": false,
			},
			filebeat: map[string]any{
				"output.elasticsearch.index": "audit-%{[agent.version]}",
				"filebeat.inputs": []any{
					map[string]any{"type": "filestream", "id": "custom", "paths": []any{"/usr/share/elasticsearch/logs/custom.json"}},
				},
			},
		},
		{
			name: "user module is merged into the built-in module",
			metricbeat: map[string]any{
				"metricbeat.modules": []any{
					map[string]any{"module": "elasticsearch", "period": "30s", "metricsets": []any{"node_stats"}},
				},
			},
			filebeat: map[string]any{
				"filebeat.modules": []any{
					map[string]any{
						"module": "elasticsearch",
						"audit":  map[string]any{"input": map[string]any{"index": "audit-%{[agent.version]}"}},
						"gc":     map[string]any{"enabled": false},
					},
				},
				"setup.ilm.enabled":      false,
				"setup.template.name":    "audit",
				"setup.template.pattern": "audit-*",
			},
		},
	}
	config := func(data map[string]any) *commonv1.Config {
		if data == nil {
			return nil
		}
		return &commonv1.Config{Data: data}
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			es := es
			es.Spec.Monitoring.Metrics.Config = config(tc.metricbeat)
			es.Spec.Monitoring.Logs.Config = config(tc.filebeat)

			metricbeat, err := Metricbeat(context.Background(), fakeClient, es, metadata.Metadata{}, false)
			require.NoError(t, err)
			filebeat, err := Filebeat(context.Background(), fakeClient, es, metadata.Metadata{})
			require.NoError(t, err)

			snaps.MatchSnapshot(t, "metricbeat.yml:\n"+string(metricbeat.ConfigSecret.Data["metricbeat.yml"])+"\nfilebeat.yml:\n"+string(filebeat.ConfigSecret.Data["filebeat.yml"]))
		})
	}
}

// The connection settings of the output and of the modules the operator configures are rejected, for both Beats.
func TestBeatsUserConfig_connectionSettings(t *testing.T) {
	es, fakeClient := monitoredEsFixture()
	tests := []struct {
		name       string
		metricbeat map[string]any
		filebeat   map[string]any
		wantErr    string
	}{
		{
			name:       "Metricbeat output",
			metricbeat: map[string]any{"output.elasticsearch.hosts": []any{"https://other:9200"}, "output.elasticsearch.ssl.verification_mode": "none"},
			wantErr:    "[spec.monitoring.metrics.config.output.elasticsearch.hosts: Forbidden: " + validations.OutputOwnedSettingMsg + ", spec.monitoring.metrics.config.output.elasticsearch.ssl: Forbidden: " + validations.OutputOwnedSettingMsg + "]",
		},
		{
			name:     "Filebeat cloud settings",
			filebeat: map[string]any{"cloud.id": "other:ZXhhbXBsZS5jb20kMTIzNA==", "cloud.auth": "user:pass"},
			wantErr:  "spec.monitoring.logs.config.cloud: Forbidden: " + validations.CloudSettingsMsg,
		},
		{
			name: "Metricbeat Elasticsearch module",
			metricbeat: map[string]any{"metricbeat.modules": []any{
				map[string]any{"module": "elasticsearch", "hosts": []any{"https://other:9200"}, "ssl.verification_mode": "none"},
			}},
			wantErr: "metricbeat.modules: the entry for the module elasticsearch, which is already configured, cannot set hosts, ssl",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			es := es
			if tc.metricbeat != nil {
				es.Spec.Monitoring.Metrics.Config = &commonv1.Config{Data: tc.metricbeat}
			}
			if tc.filebeat != nil {
				es.Spec.Monitoring.Logs.Config = &commonv1.Config{Data: tc.filebeat}
			}

			_, metricbeatErr := Metricbeat(t.Context(), fakeClient, es, metadata.Metadata{}, false)
			_, filebeatErr := Filebeat(t.Context(), fakeClient, es, metadata.Metadata{})

			// each case sets up an error for one Beat
			err := errors.Join(metricbeatErr, filebeatErr)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// Several user entries for a module the operator configures cannot be merged into the same entry: they are rejected,
// for both Beats. Entries for other modules are not concerned.
func TestBeatsUserConfig_severalEntriesForTheSameModule(t *testing.T) {
	es, fakeClient := monitoredEsFixture()
	entries := func(module string, count int) []any {
		modules := make([]any, 0, count)
		for i := range count {
			modules = append(modules, map[string]any{"module": module, "period": fmt.Sprintf("%dm", i+1)})
		}
		return modules
	}
	tests := []struct {
		name       string
		metricbeat []any
		filebeat   []any
		wantErr    string
	}{
		{
			name:       "two Metricbeat entries for the Elasticsearch module",
			metricbeat: entries("elasticsearch", 2),
			wantErr:    "metricbeat.modules: several entries for the module elasticsearch",
		},
		{
			name:     "two Filebeat entries for the Elasticsearch module",
			filebeat: entries("elasticsearch", 2),
			wantErr:  "filebeat.modules: several entries for the module elasticsearch",
		},
		{
			name:       "two entries for another module",
			metricbeat: entries("system", 2),
			filebeat:   entries("system", 2),
		},
		{
			name:       "one entry for the Elasticsearch module",
			metricbeat: entries("elasticsearch", 1),
			filebeat:   entries("elasticsearch", 1),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			es := es
			es.Spec.Monitoring.Metrics.Config = &commonv1.Config{Data: map[string]any{"metricbeat.modules": tc.metricbeat}}
			es.Spec.Monitoring.Logs.Config = &commonv1.Config{Data: map[string]any{"filebeat.modules": tc.filebeat}}

			_, metricbeatErr := Metricbeat(t.Context(), fakeClient, es, metadata.Metadata{}, false)
			_, filebeatErr := Filebeat(t.Context(), fakeClient, es, metadata.Metadata{})

			gotErr := ""
			for _, err := range []error{metricbeatErr, filebeatErr} {
				if err != nil {
					gotErr = err.Error()
				}
			}
			require.Contains(t, gotErr, tc.wantErr)
			require.Equal(t, tc.wantErr == "", gotErr == "")
		})
	}
}

// TestFilebeatUserModuleFilesets checks which filesets of the Elasticsearch Filebeat module are enabled once a user
// module entry is merged into the operator one: the filesets the user does not mention keep being collected.
func TestFilebeatUserModuleFilesets(t *testing.T) {
	allFilesets := []string{"server", "gc", "audit", "slowlog", "deprecation", "querylog"}
	enabledExcept := func(disabled ...string) map[string]bool {
		enabled := make(map[string]bool, len(allFilesets))
		for _, fileset := range allFilesets {
			enabled[fileset] = !slices.Contains(disabled, fileset)
		}
		return enabled
	}

	const operatorServerPath = "/usr/share/elasticsearch/logs/*_server.json"

	tests := []struct {
		name            string
		module          map[string]any
		want            map[string]bool
		wantServerPaths []any
	}{
		{
			name:            "no user module",
			want:            enabledExcept(),
			wantServerPaths: []any{operatorServerPath},
		},
		{
			name:            "user changes the audit fileset only",
			module:          map[string]any{"module": "elasticsearch", "audit": map[string]any{"input": map[string]any{"index": "audit"}}},
			want:            enabledExcept(),
			wantServerPaths: []any{operatorServerPath},
		},
		{
			name:            "user disables a fileset",
			module:          map[string]any{"module": "elasticsearch", "gc": map[string]any{"enabled": false}},
			want:            enabledExcept("gc"),
			wantServerPaths: []any{operatorServerPath},
		},
		{
			name: "user disables several filesets and changes another",
			module: map[string]any{
				"module":   "elasticsearch",
				"gc":       map[string]any{"enabled": false},
				"slowlog":  map[string]any{"enabled": false},
				"server":   map[string]any{"var": map[string]any{"paths": []any{"/usr/share/elasticsearch/logs/custom_server.json"}}},
				"querylog": map[string]any{"close_timeout": "1h"},
			},
			want: enabledExcept("gc", "slowlog"),
			// the user paths replace the operator's, they are not appended
			wantServerPaths: []any{"/usr/share/elasticsearch/logs/custom_server.json"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			es, fakeClient := monitoredEsFixture()
			if tc.module != nil {
				es.Spec.Monitoring.Logs.Config = &commonv1.Config{Data: map[string]any{"filebeat.modules": []any{tc.module}}}
			}

			filebeat, err := Filebeat(context.Background(), fakeClient, es, metadata.Metadata{})
			require.NoError(t, err)

			var cfg struct {
				Filebeat struct {
					Modules []map[string]any `yaml:"modules"`
				} `yaml:"filebeat"`
			}
			require.NoError(t, yaml.Unmarshal(filebeat.ConfigSecret.Data["filebeat.yml"], &cfg))
			require.Len(t, cfg.Filebeat.Modules, 1, "the user entry must not be added next to the operator one")

			got := make(map[string]bool, len(allFilesets))
			for _, fileset := range allFilesets {
				settings, ok := cfg.Filebeat.Modules[0][fileset].(map[string]any)
				require.True(t, ok, "fileset %s is missing", fileset)
				got[fileset], _ = settings["enabled"].(bool)
			}
			require.Equal(t, tc.want, got)

			server, _ := cfg.Filebeat.Modules[0]["server"].(map[string]any)
			serverVar, _ := server["var"].(map[string]any)
			require.Equal(t, tc.wantServerPaths, serverVar["paths"])
		})
	}
}

// TestWithMonitoring_secretDrivenRollout checks that changing a Secret referenced in `configRef` changes the
// configuration of the sidecars and the hash that rolls the pods, and that nothing changes while the Secrets do not.
func TestWithMonitoring_secretDrivenRollout(t *testing.T) {
	es, fakeClient := monitoredEsFixture()
	es.Spec.Monitoring.Metrics.ConfigRef = &commonv1.ConfigSource{SecretName: "user-metricbeat"}
	es.Spec.Monitoring.Logs.ConfigRef = &commonv1.ConfigSource{SecretName: "user-filebeat"}

	setSecret := func(t *testing.T, name, key, content string) {
		t.Helper()
		secret := corev1.Secret{}
		err := fakeClient.Get(t.Context(), types.NamespacedName{Namespace: "aerospace", Name: name}, &secret)
		secret.Namespace, secret.Name, secret.Data = "aerospace", name, map[string][]byte{key: []byte(content)}
		if err == nil {
			require.NoError(t, fakeClient.Update(t.Context(), &secret))
			return
		}
		require.NoError(t, fakeClient.Create(t.Context(), &secret))
	}
	// build returns the config hash annotation of the pod template, and the configurations of the sidecars
	build := func(t *testing.T) (hash, metricbeatCfg, filebeatCfg string) {
		t.Helper()
		builder := defaults.NewPodTemplateBuilder(corev1.PodTemplateSpec{}, esv1.ElasticsearchContainerName)
		_, err := WithMonitoring(t.Context(), fakeClient, builder, es, metadata.Metadata{}, false)
		require.NoError(t, err)
		metricbeat, err := Metricbeat(t.Context(), fakeClient, es, metadata.Metadata{}, false)
		require.NoError(t, err)
		filebeat, err := Filebeat(t.Context(), fakeClient, es, metadata.Metadata{})
		require.NoError(t, err)
		return builder.PodTemplate.Annotations[cfgHashAnnotation],
			string(metricbeat.ConfigSecret.Data["metricbeat.yml"]),
			string(filebeat.ConfigSecret.Data["filebeat.yml"])
	}

	steps := []struct {
		name            string
		update          func(t *testing.T)
		wantHashChanged bool
		wantMetricbeat  string
		wantFilebeat    string
	}{
		{
			name: "initial Secrets",
			update: func(t *testing.T) {
				t.Helper()
				setSecret(t, "user-metricbeat", "metricbeat.yml", "logging.level: info\n")
				setSecret(t, "user-filebeat", "filebeat.yml", "output.elasticsearch.index: filebeat-first\n")
			},
			wantHashChanged: true,
			wantMetricbeat:  "level: info",
			wantFilebeat:    "index: filebeat-first",
		},
		{
			name:            "Secrets untouched: nothing changes",
			update:          func(*testing.T) {},
			wantHashChanged: false,
			wantMetricbeat:  "level: info",
			wantFilebeat:    "index: filebeat-first",
		},
		{
			name: "Metricbeat Secret changed",
			update: func(t *testing.T) {
				t.Helper()
				setSecret(t, "user-metricbeat", "metricbeat.yml", "logging.level: debug\n")
			},
			wantHashChanged: true,
			wantMetricbeat:  "level: debug",
			wantFilebeat:    "index: filebeat-first",
		},
		{
			name: "Filebeat Secret changed",
			update: func(t *testing.T) {
				t.Helper()
				setSecret(t, "user-filebeat", "filebeat.yml", "output.elasticsearch.index: filebeat-second\n")
			},
			wantHashChanged: true,
			wantMetricbeat:  "level: debug",
			wantFilebeat:    "index: filebeat-second",
		},
	}
	previousHash := ""
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			step.update(t)

			hash, metricbeatCfg, filebeatCfg := build(t)

			require.Equal(t, step.wantHashChanged, hash != previousHash)
			require.Contains(t, metricbeatCfg, step.wantMetricbeat)
			require.Contains(t, filebeatCfg, step.wantFilebeat)
			previousHash = hash
		})
	}
}

func TestMetricbeatConfig(t *testing.T) {
	volumeFixture := volume.NewSecretVolumeWithMountPath(
		"secret-name",
		"es-ca",
		"/mount",
	)
	type args struct {
		URL              string
		Username         string
		Password         string
		IsSSL            bool
		CAVolume         volume.VolumeLike
		ClientCertVolume volume.VolumeLike
		Version          semver.Version
	}
	tests := []struct {
		name string
		args args
	}{
		{
			name: "default",
			args: args{
				URL:      "https://localhost:9200",
				Username: "elastic",
				Password: "secret",
				IsSSL:    true,
				Version:  version.From(8, 0, 0),
				CAVolume: volumeFixture,
			},
		},
		{
			name: "no CA",
			args: args{
				URL:      "https://localhost:9200",
				Username: "elastic",
				Password: "secret",
				IsSSL:    true,
				Version:  version.From(8, 0, 0),
			},
		},
		{
			name: "post 8.7.0 with ingest",
			args: args{
				URL:      "https://localhost:9200",
				Username: "elastic",
				Password: "secret",
				IsSSL:    true,
				Version:  version.From(8, 16, 0),
				CAVolume: volumeFixture,
			},
		},
		{
			name: "no TLS",
			args: args{
				URL:      "https://localhost:9200",
				Username: "elastic",
				Password: "secret",
				IsSSL:    false,
				Version:  version.From(8, 0, 0),
			},
		},
		{
			name: "latest ES versions: higher field limit",
			args: args{
				URL:      "https://localhost:9200",
				Username: "elastic",
				Password: "secret",
				IsSSL:    true,
				Version:  version.From(8, 17, 0),
				CAVolume: volumeFixture,
			},
		},
		{
			name: "with client certificate",
			args: args{
				URL:      "https://localhost:9200",
				Username: "elastic",
				Password: "secret",
				IsSSL:    true,
				Version:  version.From(8, 16, 0),
				CAVolume: volumeFixture,
				ClientCertVolume: volume.NewSecretVolumeWithMountPath(
					"client-cert-secret",
					"es-client-cert",
					"/mnt/elastic-internal/es-monitoring-client-certs",
				),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := stackmon.RenderTemplate(tt.args.Version, metricbeatConfigTemplate, tt.args)
			require.NoError(t, err)
			snaps.MatchSnapshot(t, cfg)
		})
	}
}

func TestFilebeatConfig(t *testing.T) {
	tests := []struct {
		name    string
		version semver.Version
	}{
		{
			name:    "pre 9.4.0",
			version: version.From(8, 17, 0),
		},
		{
			name:    "post 9.4.0 with querylog",
			version: version.From(9, 4, 0),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := stackmon.RenderTemplate(tt.version, filebeatConfigTemplate, nil)
			require.NoError(t, err)
			snaps.MatchSnapshot(t, cfg)
		})
	}
}

func TestManagedModules(t *testing.T) {
	require.Equal(t, validations.ElasticsearchModules, validations.ManagedModules{
		Metricbeat: test.BeatModules(metricbeatConfigTemplate),
		Filebeat:   test.BeatModules(filebeatConfigTemplate),
	})
}
