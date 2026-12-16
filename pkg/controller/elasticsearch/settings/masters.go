// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package settings

import (
	"context"
	"net"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/maps"

	"go.elastic.co/apm/v2"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/annotation"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/tracing"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/label"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/network"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/volume"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
)

// Quorum computes the quorum of a cluster given the number of masters.
func Quorum(nMasters int) int {
	if nMasters == 0 {
		return 0
	}
	return (nMasters / 2) + 1
}

// masterDiscoveryServiceHost returns the hostname and the port that resolve to the transport endpoints of the
// master-eligible nodes of the given cluster, through the master discovery headless service.
// It is not built in the services package, which cannot be imported from here without an import cycle.
func masterDiscoveryServiceHost(es esv1.Elasticsearch) string {
	return net.JoinHostPort(
		esv1.MasterDiscoveryService(es.Name)+"."+es.Namespace+".svc",
		strconv.Itoa(network.TransportPort),
	)
}

// usesClusterDNS returns false if a Pod with the given spec may not be able to resolve the names of Kubernetes
// services, because it does not use the DNS service of the Kubernetes cluster.
func usesClusterDNS(spec corev1.PodSpec) bool {
	switch spec.DNSPolicy {
	case corev1.DNSClusterFirstWithHostNet:
		return true
	case corev1.DNSDefault:
		// the Pod inherits the DNS configuration of the Kubernetes node
		return false
	case corev1.DNSNone:
		// The Pod only uses the DNS configuration provided by the user in dnsConfig. The operator cannot tell
		// if it points to the DNS service of the Kubernetes cluster, assume it does not.
		return false
	default:
		// ClusterFirst, which is also the default value: Kubernetes falls back to the DNS configuration of the
		// Kubernetes node for the Pods which use the host network.
		return !spec.HostNetwork
	}
}

// seedHostsRequirePodIPs returns true if the seed hosts must include the IPs of the master-eligible Pods, in addition
// to the DNS name of the master discovery service. This is the case if the user asked for it with an annotation,
// or if at least one Elasticsearch Pod may not be able to resolve the DNS name of the service. Both the Pod templates
// of the nodeSets and the existing Pods are checked: all of them read the same seed hosts file, and existing Pods may
// not have been updated yet to match the current Pod template.
func seedHostsRequirePodIPs(es esv1.Elasticsearch, pods []corev1.Pod) bool {
	if strings.EqualFold(es.Annotations[esv1.SeedHostsPodIPsAnnotation], "true") {
		return true
	}
	for _, nodeSet := range es.Spec.NodeSets {
		if !usesClusterDNS(nodeSet.PodTemplate.Spec) {
			return true
		}
	}
	for _, pod := range pods {
		if !usesClusterDNS(pod.Spec) {
			return true
		}
	}
	return false
}

// UpdateSeedHostsConfigMap updates the config map that contains the seed hosts.
// The seed hosts are the DNS name of the master discovery headless service and, only if required
// (see seedHostsRequirePodIPs), the IPs of the current master-eligible Pods.
func UpdateSeedHostsConfigMap(
	ctx context.Context,
	c k8s.Client,
	es esv1.Elasticsearch,
	pods []corev1.Pod,
	meta metadata.Metadata,
) error {
	span, ctx := apm.StartSpan(ctx, "update_seed_hosts", tracing.SpanTypeApp)
	defer span.End()
	log := ulog.FromContext(ctx)

	// The first seed host is the DNS name of the master discovery headless service. Kubernetes keeps its records
	// up to date, so master nodes can be discovered even if the operator is not running.
	seedHosts := []string{masterDiscoveryServiceHost(es)}

	// The IPs of the master nodes are only added for Pods which may not be able to resolve that DNS name.
	withPodIPs := seedHostsRequirePodIPs(es, pods)
	if withPodIPs {
		var masterIPs []string
		for _, p := range pods {
			// do not add pod with no IPs
			if label.IsMasterNode(p) && len(p.Status.PodIP) > 0 {
				masterIPs = append(masterIPs, net.JoinHostPort(p.Status.PodIP, strconv.Itoa(network.TransportPort)))
			}
		}
		// avoid unnecessary config map updates due to changing order of seed hosts
		sort.Strings(masterIPs)
		seedHosts = append(seedHosts, masterIPs...)
	}
	hosts := strings.Join(seedHosts, "\n")

	cmMeta := meta.CloneWithLabel(commonv1.RestrictWatchedResourcesLabelName, commonv1.RestrictWatchedResourcesLabelValue)

	expected := corev1.ConfigMap{
		Name:        esv1.UnicastHostsConfigMap(es.Name),
		Namespace:   es.Namespace,
		Labels:      cmMeta.Labels,
		Annotations: cmMeta.Annotations,
		Data: map[string]string{
			volume.UnicastHostsFile: hosts,
		},
	}

	reconciled := &corev1.ConfigMap{}
	return reconciler.ReconcileResource(
		reconciler.Params{
			Context:    ctx,
			Client:     c,
			Owner:      &es,
			Expected:   &expected,
			Reconciled: reconciled,
			NeedsUpdate: func() bool {
				return !reflect.DeepEqual(expected.Data, reconciled.Data) ||
					// expected labels are not there
					!maps.IsSubset(expected.Labels, reconciled.Labels) ||
					// expected annotations are not there
					!maps.IsSubset(expected.Annotations, reconciled.Annotations)
			},
			UpdateReconciled: func() {
				reconciled.Labels = maps.Merge(reconciled.Labels, expected.Labels)
				reconciled.Annotations = maps.Merge(reconciled.Annotations, expected.Annotations)
				reconciled.Data = expected.Data
			},
			PreCreate: func() error {
				log.Info("Creating seed hosts", "namespace", es.Namespace, "es_name", es.Name, "hosts", seedHosts)
				return nil
			},
			PostUpdate: func() {
				log.Info("Seed hosts updated", "namespace", es.Namespace, "es_name", es.Name, "hosts", seedHosts)
				if !withPodIPs {
					// The DNS name does not change: there is no new IP to propagate quickly to the Pods.
					return
				}
				annotation.MarkPodsAsUpdated(ctx, c,
					client.InNamespace(es.Namespace),
					label.NewLabelSelectorForElasticsearch(es))
			},
		},
	)
}
