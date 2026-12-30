// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

//go:build es || e2e

package es

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/elasticsearch"
)

// TestESStopAndStart stops a cluster and starts it again. It must be the same cluster afterwards, with the same volumes
// and the same data.
func TestESStopAndStart(t *testing.T) {
	b := elasticsearch.NewBuilder("test-stop-start").
		WithESMasterDataNodes(3, elasticsearch.DefaultResources)

	var clusterUUID string
	var dataCheck *elasticsearch.DataIntegrityCheck
	var volumesBeforeStop map[string]types.UID

	stepsFn := func(k *test.K8sClient) test.StepList {
		setStopped := func(stopped bool) func(*testing.T) {
			return test.Eventually(func() error {
				var es esv1.Elasticsearch
				if err := k.Client.Get(context.Background(), k8s.ExtractNamespacedName(&b.Elasticsearch), &es); err != nil {
					return err
				}
				es.Spec.Stopped = stopped
				return k.Client.Update(context.Background(), &es)
			})
		}
		volumes := func() (map[string]types.UID, error) {
			var pvcs corev1.PersistentVolumeClaimList
			if err := k.Client.List(context.Background(), &pvcs, test.ESPodListOptions(b.Elasticsearch.Namespace, b.Elasticsearch.Name)...); err != nil {
				return nil, err
			}
			uids := make(map[string]types.UID, len(pvcs.Items))
			for _, pvc := range pvcs.Items {
				uids[pvc.Name] = pvc.UID
			}
			return uids, nil
		}

		return test.StepList{
			elasticsearch.RetrieveClusterUUIDStep(b.Elasticsearch, k, &clusterUUID),
			{
				Name: "Add some data to the cluster before it is stopped",
				Test: func(t *testing.T) {
					dataCheck = elasticsearch.NewDataIntegrityCheck(k, b)
					require.NoError(t, dataCheck.Init())
					var err error
					volumesBeforeStop, err = volumes()
					require.NoError(t, err)
					require.Len(t, volumesBeforeStop, int(b.Elasticsearch.Spec.NodeCount()))
				},
			},
			{
				Name: "Stop the cluster",
				Test: setStopped(true),
			},
			{
				Name: "Cluster should be stopped without any Pod left",
				Test: test.Eventually(func() error {
					var es esv1.Elasticsearch
					if err := k.Client.Get(context.Background(), k8s.ExtractNamespacedName(&b.Elasticsearch), &es); err != nil {
						return err
					}
					if es.Status.Phase != esv1.ElasticsearchStoppedPhase {
						return fmt.Errorf("expected phase %s but got %s", esv1.ElasticsearchStoppedPhase, es.Status.Phase)
					}
					pods, err := k.GetPods(test.ESPodListOptions(b.Elasticsearch.Namespace, b.Elasticsearch.Name)...)
					if err != nil {
						return err
					}
					if len(pods) > 0 {
						return fmt.Errorf("expected no Pod but got %d", len(pods))
					}
					return nil
				}),
			},
			{
				Name: "Start the cluster",
				Test: setStopped(false),
			},
		}.
			WithSteps(test.CheckTestSteps(b, k)).
			WithSteps(test.StepList{
				elasticsearch.CompareClusterUUIDStep(b.Elasticsearch, k, &clusterUUID),
				{
					Name: "Volumes and data should be the same as before",
					Test: test.Eventually(func() error {
						volumesAfterStart, err := volumes()
						if err != nil {
							return err
						}
						if fmt.Sprint(volumesAfterStart) != fmt.Sprint(volumesBeforeStop) {
							return fmt.Errorf("expected volumes %v but got %v", volumesBeforeStop, volumesAfterStart)
						}
						return dataCheck.Verify()
					}),
				},
			})
	}

	test.Sequence(nil, stepsFn, b).RunSequential(t)
}
