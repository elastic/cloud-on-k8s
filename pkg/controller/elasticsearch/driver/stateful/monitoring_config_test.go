// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package stateful

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	toolsevents "k8s.io/client-go/tools/events"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/expectations"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/license"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/password/fixtures"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/stackmon/monitoring"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	esclient "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/client"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/observer"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/reconcile"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/cryptutil"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

func TestDriverReconcile_monitoringConfig(t *testing.T) {
	logsRefs := []commonv1.ObjectSelector{{Name: "monitoring"}}
	missingRef := &commonv1.ConfigSource{SecretName: "missing"}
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
		// whether the StatefulSet is created
		wantStatefulSet bool
		wantWatches     []string
	}{
		{
			name:            "monitoring not enabled: a configRef to a missing Secret is ignored",
			monitoring:      commonv1.Monitoring{Logs: commonv1.LogsMonitoring{ConfigRef: missingRef}},
			wantStatefulSet: true,
			wantWatches:     []string{},
		},
		{
			name:        "monitoring enabled: a configRef to a missing Secret fails the sidecar build, the nodes are not reconciled",
			monitoring:  commonv1.Monitoring{Logs: commonv1.LogsMonitoring{ElasticsearchRefs: logsRefs, ConfigRef: missingRef}},
			assocConf:   configured,
			wantErr:     "spec.monitoring.logs.configRef",
			wantWatches: []string{"default/es/monitoring-logs-configref"},
		},
		{
			name:            "monitoring association not configured: no sidecar is built, the configRef error is reported on return",
			monitoring:      commonv1.Monitoring{Logs: commonv1.LogsMonitoring{ElasticsearchRefs: logsRefs, ConfigRef: missingRef}},
			wantErr:         "spec.monitoring.logs.configRef",
			wantStatefulSet: true,
			wantWatches:     []string{"default/es/monitoring-logs-configref"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := esv1.Elasticsearch{
				Name:      "es",
				Namespace: "default",
				Spec: esv1.ElasticsearchSpec{
					Version:    "9.4.0",
					NodeSets:   []esv1.NodeSet{{Name: "default", Count: 1}},
					Monitoring: tt.monitoring,
				},
			}
			for _, association := range monitoring.GetLogsAssociation(&es) {
				association.SetAssociationConf(tt.assocConf)
			}
			passwordHasher, err := cryptutil.NewPasswordHasher(10)
			require.NoError(t, err)
			k8sClient := k8s.NewFakeClient(&es)
			w := watches.NewDynamicWatches("testCtr")

			d := &Driver{}
			d.Client = k8sClient
			d.ES = es
			d.Version = version.MustParse(es.Spec.Version)
			d.LicenseChecker = license.MockLicenseChecker{}
			d.Parameters.DynamicWatches = w
			d.Parameters.Recorder = toolsevents.NewFakeRecorder(100)
			d.ReconcileState = reconcile.MustNewState(es)
			d.Expectations = expectations.NewExpectations(k8sClient, &appsv1.StatefulSet{})
			// Elasticsearch is not reachable
			d.URLProvider = esclient.NewStaticURLProvider("https://127.0.0.1:1")
			d.Observers = observer.NewManager(10*time.Nanosecond, nil)
			d.OperatorParameters.IPFamily = corev1.IPv4Protocol
			d.OperatorParameters.PasswordGenerator = fixtures.MustTestRandomGenerator(24)
			d.OperatorParameters.PasswordHasher = passwordHasher
			d.OperatorParameters.CACertRotation = certificates.RotationParams{Validity: 120 * time.Hour, RotateBefore: time.Hour}
			d.OperatorParameters.CertRotation = certificates.RotationParams{Validity: 120 * time.Hour, RotateBefore: time.Hour}

			results := d.Reconcile(t.Context())

			_, err = results.Aggregate()
			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			require.Contains(t, gotErr, tt.wantErr)
			require.Equal(t, tt.wantErr == "", gotErr == "", "unexpected error: %v", err)

			var statefulSets appsv1.StatefulSetList
			require.NoError(t, k8sClient.List(t.Context(), &statefulSets))
			require.Equal(t, tt.wantStatefulSet, len(statefulSets.Items) == 1)
			require.ElementsMatch(t, tt.wantWatches, w.Secrets.Registrations())
		})
	}
}
