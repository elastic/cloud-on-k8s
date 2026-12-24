// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package volume

import (
	"context"

	appsv1 "k8s.io/api/apps/v1"
	toolsevents "k8s.io/client-go/tools/events"

	logstashv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/logstash/v1alpha1"
	commonvolume "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/volume"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/logstash/labels"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

// RecreateStatefulSets recreates the StatefulSet of the Logstash resource stored in recreation annotations.
// ls is updated with the removed annotations.
func RecreateStatefulSets(ctx context.Context, k8sclient k8s.Client, recorder toolsevents.EventRecorder, ls *logstashv1alpha1.Logstash) (int, error) {
	return commonvolume.RecreateStatefulSets(ctx, k8sclient, recorder, ls, statefulSetOwnership(*ls))
}

// statefulSetOwnership describes the StatefulSet of the Logstash resource.
func statefulSetOwnership(ls logstashv1alpha1.Logstash) commonvolume.StatefulSetOwnership {
	return commonvolume.StatefulSetOwnership{
		OwnerNameLabel:       labels.NameLabelName,
		StatefulSetNameLabel: labels.StatefulSetNameLabelName,
		// the Logstash StatefulSet and its selector do not have the StatefulSet name label
		StatefulSetNameInSelector: false,
		// a Logstash resource has a single StatefulSet
		IsOwnedName: func(ssetName string) bool { return ssetName == logstashv1alpha1.Name(ls.Name) },
	}
}

func HandleVolumeExpansion(ctx context.Context, k8sClient k8s.Client, ls logstashv1alpha1.Logstash,
	expectedSset appsv1.StatefulSet, actualSset appsv1.StatefulSet,
	validateStorageClass bool) (bool, error) {
	return commonvolume.HandleVolumeExpansion(ctx, k8sClient, &ls, statefulSetOwnership(ls), expectedSset, actualSset, validateStorageClass)
}
