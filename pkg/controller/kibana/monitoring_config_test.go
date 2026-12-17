// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package kibana

import (
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	toolsevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	kbv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/operator"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/stackmon/monitoring"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

func TestDriverReconcile_monitoringConfig(t *testing.T) {
	logsRefs := []commonv1.ObjectSelector{{Name: "monitoring"}}
	missingRef := &commonv1.ConfigSource{SecretName: "missing"}
	// URL and version only: the version check of the associations passes, but the association is not configured
	// enough for the sidecars to be built
	unconfigured := &commonv1.AssociationConf{URL: "https://monitoring-es-http.default.svc:9200", Version: "9.4.0"}
	configured := &commonv1.AssociationConf{
		URL:            "https://monitoring-es-http.default.svc:9200",
		Version:        "9.4.0",
		AuthSecretName: "monitoring-auth",
		AuthSecretKey:  "elastic",
	}
	tests := []struct {
		name       string
		monitoring commonv1.Monitoring
		// configuration of the association with the monitoring cluster
		assocConf *commonv1.AssociationConf
		wantErr   string
		// whether the Deployment is created
		wantDeployment bool
		wantWatches    []string
	}{
		{
			name:           "monitoring not enabled: a configRef to a missing Secret is ignored",
			monitoring:     commonv1.Monitoring{Logs: commonv1.LogsMonitoring{ConfigRef: missingRef}},
			wantDeployment: true,
			wantWatches:    []string{},
		},
		{
			name:        "monitoring enabled: a configRef to a missing Secret fails the sidecar build",
			monitoring:  commonv1.Monitoring{Logs: commonv1.LogsMonitoring{ElasticsearchRefs: logsRefs, ConfigRef: missingRef}},
			assocConf:   configured,
			wantErr:     "spec.monitoring.logs.configRef",
			wantWatches: []string{"default/test/monitoring-logs-configref"},
		},
		{
			name:           "monitoring association not configured: no sidecar is built, the configRef error is reported on return",
			monitoring:     commonv1.Monitoring{Logs: commonv1.LogsMonitoring{ElasticsearchRefs: logsRefs, ConfigRef: missingRef}},
			assocConf:      unconfigured,
			wantErr:        "spec.monitoring.logs.configRef",
			wantDeployment: true,
			wantWatches:    []string{"default/test/monitoring-logs-configref"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kb := &kbv1.Kibana{
				Name:      "test",
				Namespace: "default",
				Spec: kbv1.KibanaSpec{
					Version:    "9.4.0",
					Count:      1,
					Monitoring: tt.monitoring,
				},
			}
			for _, association := range monitoring.GetLogsAssociation(kb) {
				association.SetAssociationConf(tt.assocConf)
			}
			c := k8s.NewFakeClient(kb)
			w := watches.NewDynamicWatches("testCtr")
			d, err := newDriver(c, w, toolsevents.NewFakeRecorder(100), kb, corev1.IPv4Protocol)
			require.NoError(t, err)
			state := NewState(reconcile.Request{NamespacedName: client.ObjectKeyFromObject(kb)}, kb)

			results := d.Reconcile(t.Context(), &state, kb, operator.Parameters{})

			_, err = results.Aggregate()
			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			require.Contains(t, gotErr, tt.wantErr)
			require.Equal(t, tt.wantErr == "", gotErr == "")

			var deployments appsv1.DeploymentList
			require.NoError(t, c.List(t.Context(), &deployments))
			wantDeployments := 0
			if tt.wantDeployment {
				wantDeployments = 1
			}
			require.Len(t, deployments.Items, wantDeployments)
			require.ElementsMatch(t, tt.wantWatches, w.Secrets.Registrations())
		})
	}
}
