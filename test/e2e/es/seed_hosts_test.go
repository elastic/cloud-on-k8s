// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

//go:build es || e2e

package es

import (
	"testing"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/elasticsearch"
)

// TestSeedHostModeIPs creates a cluster which discovers its master nodes with the DNS name of the master discovery
// service, which is the default, then switches it to the IPs of the master nodes.
// The content of the seed hosts is checked by elasticsearch.CheckSeedHosts, as for any other cluster.
func TestSeedHostModeIPs(t *testing.T) {
	b := elasticsearch.NewBuilder("test-seed-host-mode-ips").
		WithESMasterNodes(1, elasticsearch.DefaultResources).
		WithESDataNodes(1, elasticsearch.DefaultResources)

	RunESMutation(t, b, b.WithSeedHostMode(esv1.SeedHostModeIPs))
}
