// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package logstash

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	logstashv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/logstash/v1alpha1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/logstash/labels"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

// unusedMonitoringConfig returns a Logstash that has a monitoring configuration, but no monitoring enabled.
func unusedMonitoringConfig() *logstashv1alpha1.Logstash {
	return &logstashv1alpha1.Logstash{
		Name:       "testLogstash",
		Namespace:  "test",
		Generation: 1,
		Spec: logstashv1alpha1.LogstashSpec{
			Version: "8.12.0",
			Count:   1,
			Monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{ConfigRef: &commonv1.ConfigSource{SecretName: "missing"}},
			},
		},
	}
}

// The validations that the controller runs when the webhook is disabled reject a monitoring configuration that would
// never be used.
func TestReconcileLogstash_unusedMonitoringConfigIsRejected(t *testing.T) {
	ls := unusedMonitoringConfig()
	r := newReconcileLogstash(ls)

	_, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ls)})

	require.ErrorContains(t, err, "spec.monitoring.metrics.configRef: Forbidden")
	var statefulSets appsv1.StatefulSetList
	require.NoError(t, r.Client.List(context.Background(), &statefulSets))
	require.Empty(t, statefulSets.Items)
}

// When the validations are bypassed, the configuration of a monitoring that is not enabled is ignored: no error,
// no watch, and Logstash is reconciled.
func TestInternalReconcile_unusedMonitoringConfigIsIgnored(t *testing.T) {
	ls := unusedMonitoringConfig()
	r := newReconcileLogstash(ls)
	params := Params{
		Context:        context.Background(),
		Meta:           metadata.Propagate(ls, metadata.Metadata{Labels: labels.NewLabels(*ls)}),
		Client:         r.Client,
		EventRecorder:  r.recorder,
		Watches:        r.dynamicWatches,
		Logstash:       *ls,
		Version:        version.MustParse(ls.Spec.Version),
		OperatorParams: r.Parameters,
		Expectations:   r.expectations.ForCluster(k8s.ExtractNamespacedName(ls)),
	}

	results, _ := internalReconcile(params)

	_, err := results.Aggregate()
	require.NoError(t, err)
	var statefulSets appsv1.StatefulSetList
	require.NoError(t, r.Client.List(context.Background(), &statefulSets))
	require.Len(t, statefulSets.Items, 1)
	require.Empty(t, params.Watches.Secrets.Registrations(), "no watch for a configuration that is not used")
}
