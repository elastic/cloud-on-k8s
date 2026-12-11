// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package stateful

import (
	"context"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	toolsevents "k8s.io/client-go/tools/events"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/volume"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/label"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

// recreateStatefulSets recreates the StatefulSets of the cluster stored in recreation annotations.
// es is updated with the removed annotations.
func recreateStatefulSets(ctx context.Context, k8sclient k8s.Client, recorder toolsevents.EventRecorder, es *esv1.Elasticsearch) (int, error) {
	return volume.RecreateStatefulSets(ctx, k8sclient, recorder, es, statefulSetOwnership(*es))
}

// statefulSetOwnership describes the StatefulSets of the cluster.
func statefulSetOwnership(es esv1.Elasticsearch) volume.StatefulSetOwnership {
	return volume.StatefulSetOwnership{
		OwnerNameLabel:            label.ClusterNameLabelName,
		StatefulSetNameLabel:      label.StatefulSetNameLabelName,
		StatefulSetNameInSelector: true,
		IsOwnedName:               isStatefulSetNameOf(es.Name),
	}
}

// isStatefulSetNameOf returns a predicate matching the StatefulSet names of the cluster: <cluster name>-es-<nodeSet name>.
// Any nodeSet name matches, so that a recreation in progress completes if its nodeSet is removed.
func isStatefulSetNameOf(esName string) func(string) bool {
	prefix := esv1.ESNamer.Suffix(esName) + "-"
	return func(ssetName string) bool {
		nodeSetName, ok := strings.CutPrefix(ssetName, prefix)
		return ok && nodeSetName != ""
	}
}

func handleVolumeExpansion(ctx context.Context, k8sClient k8s.Client, es esv1.Elasticsearch, expectedSset appsv1.StatefulSet,
	actualSset appsv1.StatefulSet, validateStorageClass bool) (bool, error) {
	return volume.HandleVolumeExpansion(ctx, k8sClient, &es, statefulSetOwnership(es), expectedSset, actualSset, validateStorageClass)
}
