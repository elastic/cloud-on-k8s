// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package shutdown

import (
	"time"

	"github.com/go-logr/logr"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
)

// AllocationDelayFromAnnotations returns the allocation delay configured through the restart-allocation-delay
// annotation, or nil if it is unset or invalid. Invalid values are logged with the given logger and ignored: the webhook
// only warns about them. It is shared by the operator-driven restarts and the pre-stop hook configuration, so that both
// apply the same delay.
func AllocationDelayFromAnnotations(annotations map[string]string, log logr.Logger) *time.Duration {
	allocationDelay, err := esv1.GetRestartAllocationDelayAnnotation(annotations)
	if err != nil {
		log.Error(err, "ignoring restart-allocation-delay annotation due to error")
		return nil
	}
	return allocationDelay
}
