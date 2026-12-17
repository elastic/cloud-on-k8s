// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package common

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	toolsevents "k8s.io/client-go/tools/events"

	beatv1beta1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/beat/v1beta1"
	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/container"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/stackmon/monitoring"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

func TestReconcile_monitoringConfig(t *testing.T) {
	tests := []struct {
		name       string
		monitoring commonv1.Monitoring
		wantErr    string
		// whether the Deployment is created
		wantDeployment bool
		wantWatches    []string
	}{
		{
			name: "monitoring not enabled: a configRef to a missing Secret is ignored",
			monitoring: commonv1.Monitoring{
				Logs: commonv1.LogsMonitoring{ConfigRef: &commonv1.ConfigSource{SecretName: "missing"}},
			},
			wantDeployment: true,
			wantWatches:    []string{},
		},
		{
			name: "monitoring enabled: a configRef to a missing Secret is reported",
			monitoring: commonv1.Monitoring{
				Logs: commonv1.LogsMonitoring{
					ElasticsearchRefs: []commonv1.ObjectSelector{{Name: "monitoring"}},
					ConfigRef:         &commonv1.ConfigSource{SecretName: "missing"},
				},
			},
			wantErr:     "spec.monitoring.logs.configRef",
			wantWatches: []string{"default/beat-test/monitoring-logs-configref"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			beat := beatv1beta1.Beat{
				Name:      "beat-test",
				Namespace: "default",
				Spec: beatv1beta1.BeatSpec{
					Type:       "filebeat",
					Version:    "9.4.0",
					Monitoring: tt.monitoring,
					Deployment: &beatv1beta1.DeploymentSpec{},
				},
			}
			// the reconciliation waits for the associations to be configured
			for _, association := range monitoring.GetLogsAssociation(&beat) {
				association.SetAssociationConf(&commonv1.AssociationConf{URL: "https://monitoring-es-http.default.svc:9200", Version: "9.4.0"})
			}
			params := DriverParams{
				Context:       context.Background(),
				Client:        k8s.NewFakeClient(),
				EventRecorder: toolsevents.NewFakeRecorder(10),
				Watches:       watches.NewDynamicWatches("testCtr"),
				Beat:          beat,
				Status:        &beatv1beta1.BeatStatus{},
			}

			results, _ := Reconcile(params, settings.NewCanonicalConfig(), container.FilebeatImage)

			_, err := results.Aggregate()
			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			require.Contains(t, gotErr, tt.wantErr)
			require.Equal(t, tt.wantErr == "", gotErr == "")

			var deployments appsv1.DeploymentList
			require.NoError(t, params.Client.List(context.Background(), &deployments))
			wantDeployments := 0
			if tt.wantDeployment {
				wantDeployments = 1
			}
			require.Len(t, deployments.Items, wantDeployments)
			require.ElementsMatch(t, tt.wantWatches, params.Watches.Secrets.Registrations())
		})
	}
}
