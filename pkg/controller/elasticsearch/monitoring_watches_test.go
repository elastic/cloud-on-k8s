// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package elasticsearch

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/observer"
)

// The Secret watches registered for the user-provided monitoring configuration of a resource are removed when the
// resource is deleted or its namespace goes out of scope, and only the ones of that resource.
func TestReconcileElasticsearch_OnNamespaceOutOfScope_removesMonitoringConfigWatches(t *testing.T) {
	w := watches.NewDynamicWatches("testCtr")
	for _, name := range []string{
		"ns/res/monitoring-metrics-configref",
		"ns/res/monitoring-logs-configref",
		"ns/other/monitoring-metrics-configref",
	} {
		require.NoError(t, w.Secrets.AddHandler(watches.NamedWatch[*corev1.Secret]{Name: name}))
	}
	r := &ReconcileElasticsearch{dynamicWatches: w, esObservers: observer.NewManager(time.Second, nil)}

	r.OnNamespaceOutOfScope(types.NamespacedName{Namespace: "ns", Name: "res"})

	require.Equal(t, []string{"ns/other/monitoring-metrics-configref"}, w.Secrets.Registrations())
}
