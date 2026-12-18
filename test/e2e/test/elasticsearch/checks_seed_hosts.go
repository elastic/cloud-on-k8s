// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package elasticsearch

import (
	"context"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/label"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test"
)

// WithSeedHostMode sets the kind of seed hosts the Elasticsearch nodes use to discover the master nodes: either the
// DNS name of the master discovery service, or the IPs of the master nodes. CheckSeedHosts expects the seed hosts
// file to match this mode. The builders which do not call this function get the mode resolved by the operator: the
// DNS name, unless the Pod template of a nodeSet may prevent its Pods from resolving it.
func (b Builder) WithSeedHostMode(mode esv1.SeedHostMode) Builder {
	// do not share the annotations with the builder this one is derived from
	annotations := make(map[string]string, len(b.Elasticsearch.Annotations)+1)
	maps.Copy(annotations, b.Elasticsearch.Annotations)
	annotations[esv1.SeedHostsModeAnnotation] = string(mode)
	b.Elasticsearch.Annotations = annotations
	return b
}

// CheckSeedHosts checks the seed hosts used by the Elasticsearch nodes to discover the master nodes:
//   - the master discovery headless service resolves to the IPs of the master nodes, whatever the seed host mode
//   - the seed hosts file only contains the DNS name of this service in the "dns" seed host mode
//   - the seed hosts file only contains the IPs of the master nodes in the "ips" seed host mode
//
// The expected mode is the one set with Builder.WithSeedHostMode, or else the one resolved by the operator: "dns",
// unless the Pod template of a nodeSet may prevent its Pods from resolving the DNS name.
func CheckSeedHosts(b Builder, k *test.K8sClient) test.Step {
	return test.Step{
		Name: "ES seed hosts should match the seed host mode",
		Test: test.Eventually(func() error {
			es := b.Elasticsearch
			// we intentionally hardcode the names here to catch any accidental breaking change
			svcName := es.Name + "-es-master-discovery"
			configMapName := es.Name + "-es-unicast-hosts"
			const seedHostsFile = "unicast_hosts.txt"
			const transportPort = "9300"

			pods, err := k.GetPods(test.ESPodListOptions(es.Namespace, es.Name)...)
			if err != nil {
				return err
			}
			var masterIPs []string
			for _, pod := range pods {
				if !label.IsMasterNode(pod) {
					continue
				}
				if pod.Status.PodIP == "" {
					return fmt.Errorf("master node %s has no IP yet", pod.Name)
				}
				masterIPs = append(masterIPs, pod.Status.PodIP)
			}
			slices.Sort(masterIPs)

			// the DNS name must resolve to the master nodes: its records are built from the endpoints of the service
			svc, err := k.GetService(es.Namespace, svcName)
			if err != nil {
				return err
			}
			if svc.Spec.ClusterIP != corev1.ClusterIPNone {
				return fmt.Errorf("service %s is not headless, clusterIP is [%s]", svcName, svc.Spec.ClusterIP)
			}
			endpoints, err := k.GetReadyEndpoints(es.Namespace, svcName)
			if err != nil {
				return err
			}
			var endpointIPs []string
			for _, endpoint := range endpoints {
				endpointIPs = append(endpointIPs, endpoint.Addresses...)
			}
			slices.Sort(endpointIPs)
			if !slices.Equal(masterIPs, endpointIPs) {
				return fmt.Errorf("service %s resolves to %v, expected the IPs of the master nodes %v", svcName, endpointIPs, masterIPs)
			}

			// the seed hosts file must only contain the seed hosts of the expected mode
			mode := b.GetExpectedElasticsearch().ResolveSeedHostMode()
			var expected []string
			switch mode {
			case esv1.SeedHostModeDNS:
				expected = []string{net.JoinHostPort(svcName+"."+es.Namespace+".svc", transportPort)}
			default:
				for _, ip := range masterIPs {
					expected = append(expected, net.JoinHostPort(ip, transportPort))
				}
				// the operator sorts the seed hosts as "ip:port" strings
				slices.Sort(expected)
			}
			var configMap corev1.ConfigMap
			if err := k.Client.Get(context.Background(), types.NamespacedName{Namespace: es.Namespace, Name: configMapName}, &configMap); err != nil {
				return err
			}
			actual := strings.Split(configMap.Data[seedHostsFile], "\n")
			if !slices.Equal(actual, expected) {
				return fmt.Errorf("seed hosts are %v, expected %v in the [%s] seed host mode", actual, expected, mode)
			}
			return nil
		}),
	}
}
