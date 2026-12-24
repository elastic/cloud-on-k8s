// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package settings

import (
	"context"
	"fmt"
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

// resolveSeedHostMode returns the seed host mode of the cluster, see esv1.Elasticsearch.ResolveSeedHostMode.
// In addition to the Pod templates of the nodeSets, it inspects the existing Pods: they may not have been updated yet
// to match the current Pod template, in which case they may still not be able to resolve the DNS name of the master
// discovery service. As for the Pod templates, the mode set by the user with an annotation takes precedence.
// The mode is returned along with a short description of why it is selected, to be reported in the logs.
func resolveSeedHostMode(es esv1.Elasticsearch, pods []corev1.Pod) (esv1.SeedHostMode, string) {
	mode, reason := es.ResolveSeedHostModeWithReason()
	// a mode other than the default one is either set by the user or enforced: there is nothing more to inspect
	if _, isSet := es.SeedHostModeFromAnnotation(); isSet || mode != esv1.SeedHostModeDNS {
		return mode, reason
	}
	for _, pod := range pods {
		if !esv1.PodUsesClusterDNS(pod.Spec) {
			return esv1.SeedHostModeIPs, fmt.Sprintf(
				"the Pod %s may not resolve the DNS name of the master discovery service (hostNetwork: %t, dnsPolicy: %q)",
				pod.Name, pod.Spec.HostNetwork, pod.Spec.DNSPolicy,
			)
		}
	}
	return mode, reason
}

// UpdateSeedHostsConfigMap updates the config map that contains the seed hosts.
// Depending on the seed host mode of the cluster (see resolveSeedHostMode), the seed hosts are either the DNS name
// of the master discovery headless service, or the IPs of the current master-eligible Pods.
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

	mode, modeReason := resolveSeedHostMode(es, pods)
	if value, isSet := es.Annotations[esv1.SeedHostsModeAnnotation]; isSet {
		if _, isSupported := es.SeedHostModeFromAnnotation(); !isSupported {
			// Rejected by the validation of the Elasticsearch resource, which may however be disabled.
			log.Info("Ignoring unsupported seed hosts mode annotation value",
				"namespace", es.Namespace, "es_name", es.Name,
				"annotation", esv1.SeedHostsModeAnnotation, "value", value, "supported_values", esv1.SupportedSeedHostModes,
				"seed_hosts_mode", mode, "seed_hosts_mode_reason", modeReason)
		}
	}
	log.V(1).Info("Resolved seed hosts mode",
		"namespace", es.Namespace, "es_name", es.Name, "seed_hosts_mode", mode, "seed_hosts_mode_reason", modeReason)
	var seedHosts []string
	switch mode {
	case esv1.SeedHostModeDNS:
		// Kubernetes keeps the DNS records of the service up to date, so the master nodes can be discovered even if
		// the operator is not running.
		seedHosts = []string{masterDiscoveryServiceHost(es)}
	default:
		// Create an array with the pod IP of the current master nodes
		for _, p := range pods {
			// do not add pod with no IPs
			if label.IsMasterNode(p) && len(p.Status.PodIP) > 0 {
				seedHosts = append(seedHosts, net.JoinHostPort(p.Status.PodIP, strconv.Itoa(network.TransportPort)))
			}
		}
		// avoid unnecessary config map updates due to changing order of seed hosts
		sort.Strings(seedHosts)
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
				log.Info("Creating seed hosts", "namespace", es.Namespace, "es_name", es.Name, "hosts", seedHosts,
					"seed_hosts_mode", mode, "seed_hosts_mode_reason", modeReason)
				return nil
			},
			PostUpdate: func() {
				log.Info("Seed hosts updated", "namespace", es.Namespace, "es_name", es.Name, "hosts", seedHosts,
					"seed_hosts_mode", mode, "seed_hosts_mode_reason", modeReason)
				if mode == esv1.SeedHostModeDNS {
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
