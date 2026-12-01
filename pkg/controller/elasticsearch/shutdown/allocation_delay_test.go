// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package shutdown

import (
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
)

func TestAllocationDelayFromAnnotations(t *testing.T) {
	tenMinutes := 10 * time.Minute
	tests := []struct {
		name        string
		annotations map[string]string
		want        *time.Duration
	}{
		{name: "unset"},
		{name: "valid", annotations: map[string]string{esv1.RestartAllocationDelayAnnotation: "10m"}, want: &tenMinutes},
		{name: "invalid is ignored", annotations: map[string]string{esv1.RestartAllocationDelayAnnotation: "nope"}},
		{name: "negative is ignored", annotations: map[string]string{esv1.RestartAllocationDelayAnnotation: "-1m"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, AllocationDelayFromAnnotations(tt.annotations, logr.Discard()))
		})
	}
}
