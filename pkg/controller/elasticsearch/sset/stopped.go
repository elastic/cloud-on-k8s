// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package sset

import (
	"fmt"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"

	sset "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/statefulset"
)

// ReplicasBeforeStopAnnotation holds the number of replicas a StatefulSet had before the cluster was stopped.
//
// These replicas are restored on start, before the spec is applied, because the spec may have changed in the meantime:
// Elasticsearch needs its former master nodes to form the cluster again, and the nodes that are not in the spec anymore
// may still hold data. They are then removed the usual way, once their data has been moved to other nodes.
//
// The annotation is kept until the data is available again.
const ReplicasBeforeStopAnnotation = "elasticsearch.k8s.elastic.co/replicas-before-stop"

// ReplicasToStart returns the replicas to restore when the cluster is started. No node must be left behind, not even if
// the StatefulSet has been scaled up by somebody else in the meantime.
func ReplicasToStart(statefulSet appsv1.StatefulSet) (int32, error) {
	replicas := sset.GetReplicas(statefulSet)
	if value, exists := statefulSet.Annotations[ReplicasBeforeStopAnnotation]; exists {
		beforeStop, err := strconv.ParseInt(value, 10, 32)
		if err != nil {
			return 0, fmt.Errorf("invalid annotation %s on StatefulSet %s: %w", ReplicasBeforeStopAnnotation, statefulSet.Name, err)
		}
		replicas = max(replicas, int32(beforeStop))
	}
	return replicas, nil
}
