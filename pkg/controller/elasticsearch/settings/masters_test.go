// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package settings

import (
	"context"
	"strings"
	"testing"

	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"

	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/annotation"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/label"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/volume"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
)

// newPodWithIP creates a new Pod potentially labeled as master with a given podIP
func newPodWithIP(name, ip string, master bool) corev1.Pod {
	p := corev1.Pod{
		Name:   name,
		Labels: make(map[string]string),
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{}},
		},
		Status: corev1.PodStatus{
			PodIP: ip,
		},
	}
	label.NodeTypesMasterLabelName.Set(master, p.Labels)
	return p
}

func TestUpdateSeedHostsConfigMap(t *testing.T) {
	es := esv1.Elasticsearch{
		Name:      "es1",
		Namespace: "ns1",
	}
	withMode := func(mode string) esv1.Elasticsearch {
		es := *es.DeepCopy()
		es.Annotations = map[string]string{esv1.SeedHostsModeAnnotation: mode}
		return es
	}
	// one of the nodeSets may not resolve the DNS name of the master discovery service
	esWithHostNetwork := esv1.Elasticsearch{
		Name:      "es1",
		Namespace: "ns1",
		Spec: esv1.ElasticsearchSpec{
			NodeSets: []esv1.NodeSet{
				{Name: "masters"},
				{Name: "data", PodTemplate: corev1.PodTemplateSpec{Spec: corev1.PodSpec{HostNetwork: true}}},
			},
		},
	}
	hostNetworkPod := newPodWithIP("node3", "10.0.2.9", false)
	hostNetworkPod.Spec.HostNetwork = true

	const svcHost = "es1-es-master-discovery.ns1.svc:9300"
	masterPods := []corev1.Pod{
		newPodWithIP("master1", "10.0.9.2", true),
		newPodWithIP("master2", "10.0.6.5", true),
		newPodWithIP("master3", "10.0.3.3", true),
		newPodWithIP("node1", "10.0.2.8", false),
	}

	type args struct {
		c    k8s.Client
		es   esv1.Elasticsearch
		pods []corev1.Pod
	}
	tests := []struct {
		name            string
		args            args
		wantErr         bool
		expectedContent string
	}{
		{
			name: "Do not fail if no master has an IP",
			args: args{
				pods: []corev1.Pod{
					newPodWithIP("master1", "", true),
					newPodWithIP("master2", "", true),
					newPodWithIP("master3", "", true),
					newPodWithIP("node1", "", false),
					newPodWithIP("node2", "10.0.2.8", false),
				},
				c:  k8s.NewFakeClient(),
				es: withMode("ips"),
			},
			wantErr:         false,
			expectedContent: "",
		},
		{
			name: "Do not fail if there's no master at all",
			args: args{
				pods: []corev1.Pod{
					newPodWithIP("node1", "", false),
					newPodWithIP("node2", "10.0.2.8", false),
				},
				c:  k8s.NewFakeClient(),
				es: withMode("ips"),
			},
			wantErr:         false,
			expectedContent: "",
		},
		{
			name: "One of the master doesn't have an IP",
			args: args{
				pods: []corev1.Pod{ //
					newPodWithIP("master1", "10.0.9.2", true),
					newPodWithIP("master2", "", true),
					newPodWithIP("master3", "10.0.3.3", true),
					newPodWithIP("node1", "10.0.9.3", false),
					newPodWithIP("node2", "10.0.2.8", false),
				},
				c:  k8s.NewFakeClient(),
				es: withMode("ips"),
			},
			wantErr:         false,
			expectedContent: "10.0.3.3:9300\n10.0.9.2:9300",
		},
		{
			name: "All masters have IPs, some nodes don't",
			args: args{
				pods: []corev1.Pod{ //
					newPodWithIP("master1", "10.0.9.2", true),
					newPodWithIP("master2", "10.0.6.5", true),
					newPodWithIP("master3", "10.0.3.3", true),
					newPodWithIP("node1", "", false),
					newPodWithIP("node2", "10.0.2.8", false),
				},
				c:  k8s.NewFakeClient(),
				es: withMode("ips"),
			},
			wantErr:         false,
			expectedContent: "10.0.3.3:9300\n10.0.6.5:9300\n10.0.9.2:9300",
		},
		{
			name: "Ordering of pods should not matter",
			args: args{
				pods: []corev1.Pod{ //
					newPodWithIP("master2", "10.0.6.5", true),
					newPodWithIP("master3", "10.0.3.3", true),
					newPodWithIP("master1", "10.0.9.2", true),
				},
				c:  k8s.NewFakeClient(),
				es: withMode("ips"),
			},
			wantErr:         false,
			expectedContent: "10.0.3.3:9300\n10.0.6.5:9300\n10.0.9.2:9300",
		},
		{
			name: "Can handle IPv6 addresses",
			args: args{
				pods: []corev1.Pod{ //
					newPodWithIP("master2", "fd00:10:244:0:2::3", true),
					newPodWithIP("master3", "fd00:10:244:0:2::5", true),
					newPodWithIP("master1", "fd00:10:244:0:2::2", true),
				},
				c:  k8s.NewFakeClient(),
				es: withMode("ips"),
			},
			wantErr:         false,
			expectedContent: "[fd00:10:244:0:2::2]:9300\n[fd00:10:244:0:2::3]:9300\n[fd00:10:244:0:2::5]:9300",
		},
		{
			name: "ips mode: only the IPs of the master nodes",
			args: args{
				pods: masterPods,
				c:    k8s.NewFakeClient(),
				es:   withMode("ips"),
			},
			wantErr:         false,
			expectedContent: "10.0.3.3:9300\n10.0.6.5:9300\n10.0.9.2:9300",
		},
		{
			name: "no mode: defaults to the DNS name of the master discovery service",
			args: args{
				pods: masterPods,
				c:    k8s.NewFakeClient(),
				es:   es,
			},
			wantErr:         false,
			expectedContent: svcHost,
		},
		{
			name: "unknown mode: defaults to the DNS name of the master discovery service",
			args: args{
				pods: masterPods,
				c:    k8s.NewFakeClient(),
				es:   withMode("unknown"),
			},
			wantErr:         false,
			expectedContent: svcHost,
		},
		{
			name: "no mode: the IPs of the master nodes if a nodeSet may not resolve the DNS name, even if it has no master",
			args: args{
				pods: masterPods,
				c:    k8s.NewFakeClient(),
				es:   esWithHostNetwork,
			},
			wantErr:         false,
			expectedContent: "10.0.3.3:9300\n10.0.6.5:9300\n10.0.9.2:9300",
		},
		{
			name: "no mode: the IPs of the master nodes if an existing Pod may not resolve the DNS name",
			args: args{
				pods: append([]corev1.Pod{hostNetworkPod}, masterPods...),
				c:    k8s.NewFakeClient(),
				es:   es,
			},
			wantErr:         false,
			expectedContent: "10.0.3.3:9300\n10.0.6.5:9300\n10.0.9.2:9300",
		},
		{
			name: "dns mode: the DNS name even if a nodeSet or a Pod may not resolve it",
			args: args{
				pods: append([]corev1.Pod{hostNetworkPod}, masterPods...),
				c:    k8s.NewFakeClient(),
				es: func() esv1.Elasticsearch {
					es := *esWithHostNetwork.DeepCopy()
					es.Annotations = map[string]string{esv1.SeedHostsModeAnnotation: "dns"}
					return es
				}(),
			},
			wantErr:         false,
			expectedContent: svcHost,
		},
		{
			name: "dns mode: only the DNS name of the master discovery service",
			args: args{
				pods: masterPods,
				c:    k8s.NewFakeClient(),
				es:   withMode("dns"),
			},
			wantErr:         false,
			expectedContent: svcHost,
		},
		{
			name: "dns mode: the DNS name of the master discovery service even if there is no Pod yet",
			args: args{
				c:  k8s.NewFakeClient(),
				es: withMode("dns"),
			},
			wantErr:         false,
			expectedContent: svcHost,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := UpdateSeedHostsConfigMap(context.Background(), tt.args.c, tt.args.es, tt.args.pods, metadata.Metadata{})
			if (err != nil) != tt.wantErr {
				t.Errorf("UpdateSeedHostsConfigMap() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			// Check the resulting confimap
			file := &corev1.ConfigMap{}
			if err := tt.args.c.Get(context.Background(),
				types.NamespacedName{
					Namespace: "ns1",
					Name:      esv1.UnicastHostsConfigMap(es.Name),
				}, file); err != nil {
				t.Errorf("Error while getting the seed hosts configmap: %v", err)
			}
			assert.Equal(t, len(file.Data), 1)
			assert.Equal(t, tt.expectedContent, file.Data[volume.UnicastHostsFile])
			assert.Equal(t, map[string]string{
				commonv1.RestrictWatchedResourcesLabelName: commonv1.RestrictWatchedResourcesLabelValue,
			}, file.Labels)
		})
	}
}

func TestUpdateSeedHostsConfigMap_PodsAnnotation(t *testing.T) {
	newES := func(annotations map[string]string) esv1.Elasticsearch {
		return esv1.Elasticsearch{Name: "es1", Namespace: "ns1", Annotations: annotations}
	}
	newPod := func() *corev1.Pod {
		pod := newPodWithIP("master1", "10.0.9.2", true)
		pod.Namespace = "ns1"
		pod.Labels[label.ClusterNameLabelName] = "es1"
		return &pod
	}
	// an existing seed hosts config map with an outdated content, to trigger an update
	newOutdatedConfigMap := func() *corev1.ConfigMap {
		return &corev1.ConfigMap{
			Name:      esv1.UnicastHostsConfigMap("es1"),
			Namespace: "ns1",
			Data:      map[string]string{volume.UnicastHostsFile: "10.0.1.1:9300"},
		}
	}
	tests := []struct {
		name            string
		es              esv1.Elasticsearch
		expectedContent string
		wantAnnotated   bool
	}{
		{
			name:            "Pods are not annotated in the default mode",
			es:              newES(nil),
			expectedContent: "es1-es-master-discovery.ns1.svc:9300",
			wantAnnotated:   false,
		},
		{
			name:            "Pods are annotated in the ips mode, to propagate the new IPs quickly",
			es:              newES(map[string]string{esv1.SeedHostsModeAnnotation: "ips"}),
			expectedContent: "10.0.9.2:9300",
			wantAnnotated:   true,
		},
		{
			name:            "Pods are not annotated in the dns mode",
			es:              newES(map[string]string{esv1.SeedHostsModeAnnotation: "dns"}),
			expectedContent: "es1-es-master-discovery.ns1.svc:9300",
			wantAnnotated:   false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := newPod()
			c := k8s.NewFakeClient(pod, newOutdatedConfigMap())

			err := UpdateSeedHostsConfigMap(context.Background(), c, tt.es, []corev1.Pod{*pod}, metadata.Metadata{})
			require.NoError(t, err)

			var cm corev1.ConfigMap
			require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "ns1", Name: esv1.UnicastHostsConfigMap("es1")}, &cm))
			assert.Equal(t, tt.expectedContent, cm.Data[volume.UnicastHostsFile])

			var updatedPod corev1.Pod
			require.NoError(t, c.Get(context.Background(), k8s.ExtractNamespacedName(pod), &updatedPod))
			_, annotated := updatedPod.Annotations[annotation.UpdateAnnotation]
			assert.Equal(t, tt.wantAnnotated, annotated)
		})
	}
}

func Test_resolveSeedHostMode(t *testing.T) {
	hostNetworkPod := corev1.Pod{Name: "es1-es-data-0", Spec: corev1.PodSpec{HostNetwork: true}}
	clusterDNSPod := corev1.Pod{Name: "es1-es-masters-0", Spec: corev1.PodSpec{DNSPolicy: corev1.DNSClusterFirst}}
	hostNetworkNodeSet := esv1.NodeSet{Name: "data", PodTemplate: corev1.PodTemplateSpec{Spec: corev1.PodSpec{HostNetwork: true}}}
	tests := []struct {
		name        string
		annotations map[string]string
		nodeSets    []esv1.NodeSet
		pods        []corev1.Pod
		want        esv1.SeedHostMode
		// wantReason is a part of the reason reported in the logs
		wantReason string
	}{
		{
			name:       "no annotation, no Pod: default mode",
			want:       esv1.SeedHostModeDNS,
			wantReason: "default",
		},
		{
			name:       "no annotation, all Pods use the cluster DNS: default mode",
			pods:       []corev1.Pod{clusterDNSPod, clusterDNSPod},
			want:       esv1.SeedHostModeDNS,
			wantReason: "default",
		},
		{
			name:       "no annotation, an existing Pod does not use the cluster DNS: ips",
			pods:       []corev1.Pod{clusterDNSPod, hostNetworkPod},
			want:       esv1.SeedHostModeIPs,
			wantReason: "the Pod es1-es-data-0 may not resolve",
		},
		{
			name:       "no annotation, a nodeSet does not use the cluster DNS: ips",
			nodeSets:   []esv1.NodeSet{{Name: "masters"}, hostNetworkNodeSet},
			pods:       []corev1.Pod{clusterDNSPod},
			want:       esv1.SeedHostModeIPs,
			wantReason: "the Pods of the nodeSet data may not resolve",
		},
		{
			name:        "unknown annotation value, an existing Pod does not use the cluster DNS: ips",
			annotations: map[string]string{esv1.SeedHostsModeAnnotation: "unknown"},
			pods:        []corev1.Pod{hostNetworkPod},
			want:        esv1.SeedHostModeIPs,
			wantReason:  "the Pod es1-es-data-0 may not resolve",
		},
		{
			name:        "a nodeSet has the name of the master discovery service: ips, even with the dns annotation",
			annotations: map[string]string{esv1.SeedHostsModeAnnotation: "dns"},
			nodeSets:    []esv1.NodeSet{{Name: "masters"}, {Name: "master-discovery"}},
			pods:        []corev1.Pod{clusterDNSPod},
			want:        esv1.SeedHostModeIPs,
			wantReason:  "the master discovery service cannot be created",
		},
		{
			name:        "dns annotation takes precedence over the existing Pods and the nodeSets",
			annotations: map[string]string{esv1.SeedHostsModeAnnotation: "dns"},
			nodeSets:    []esv1.NodeSet{hostNetworkNodeSet},
			pods:        []corev1.Pod{hostNetworkPod},
			want:        esv1.SeedHostModeDNS,
			wantReason:  "set with the annotation eck.k8s.elastic.co/seed-hosts-mode",
		},
		{
			name:        "ips annotation takes precedence over the default mode",
			annotations: map[string]string{esv1.SeedHostsModeAnnotation: "ips"},
			pods:        []corev1.Pod{clusterDNSPod},
			want:        esv1.SeedHostModeIPs,
			wantReason:  "set with the annotation eck.k8s.elastic.co/seed-hosts-mode",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := esv1.Elasticsearch{
				Name:        "es1",
				Namespace:   "ns1",
				Annotations: tt.annotations,
				Spec:        esv1.ElasticsearchSpec{NodeSets: tt.nodeSets},
			}
			mode, reason := resolveSeedHostMode(es, tt.pods)
			assert.Equal(t, tt.want, mode)
			assert.Contains(t, reason, tt.wantReason)
		})
	}
}

// TestUpdateSeedHostsConfigMap_Logs checks that the seed host mode and the reason why it is selected are reported in
// the logs, so that the user can tell which mode is applied, in particular when it is not the one they expect.
func TestUpdateSeedHostsConfigMap_Logs(t *testing.T) {
	hostNetworkPod := newPodWithIP("es1-es-masters-0", "10.0.3.2", true)
	hostNetworkPod.Spec.HostNetwork = true
	tests := []struct {
		name        string
		annotations map[string]string
		pods        []corev1.Pod
		wantLogs    []string
		// wantNoLogs must not be found in the logs
		wantNoLogs []string
	}{
		{
			name: "default mode",
			pods: []corev1.Pod{newPodWithIP("es1-es-masters-0", "10.0.3.2", true)},
			wantLogs: []string{
				`"msg"="Creating seed hosts"`,
				`"seed_hosts_mode"="dns"`,
				`"seed_hosts_mode_reason"="default"`,
			},
			wantNoLogs: []string{"Ignoring unsupported seed hosts mode annotation value"},
		},
		{
			name:        "mode set with the annotation",
			annotations: map[string]string{esv1.SeedHostsModeAnnotation: "ips"},
			pods:        []corev1.Pod{newPodWithIP("es1-es-masters-0", "10.0.3.2", true)},
			wantLogs: []string{
				`"seed_hosts_mode"="ips"`,
				`"seed_hosts_mode_reason"="set with the annotation eck.k8s.elastic.co/seed-hosts-mode"`,
			},
			wantNoLogs: []string{"Ignoring unsupported seed hosts mode annotation value"},
		},
		{
			name: "automatic fallback to the ips mode",
			pods: []corev1.Pod{hostNetworkPod},
			wantLogs: []string{
				`"seed_hosts_mode"="ips"`,
				"the Pod es1-es-masters-0 may not resolve the DNS name of the master discovery service (hostNetwork: true",
			},
		},
		{
			name:        "unsupported annotation value",
			annotations: map[string]string{esv1.SeedHostsModeAnnotation: "IPs"},
			pods:        []corev1.Pod{newPodWithIP("es1-es-masters-0", "10.0.3.2", true)},
			wantLogs: []string{
				`"msg"="Ignoring unsupported seed hosts mode annotation value"`,
				`"value"="IPs"`,
				`"seed_hosts_mode"="dns"`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs strings.Builder
			logger := funcr.New(func(prefix, args string) { logs.WriteString(args + "\n") }, funcr.Options{Verbosity: 1})
			ctx := ulog.AddToContext(context.Background(), logger)
			es := esv1.Elasticsearch{Name: "es1", Namespace: "ns1", Annotations: tt.annotations}

			require.NoError(t, UpdateSeedHostsConfigMap(ctx, k8s.NewFakeClient(), es, tt.pods, metadata.Metadata{}))

			for _, want := range tt.wantLogs {
				assert.Contains(t, logs.String(), want)
			}
			for _, wantNo := range tt.wantNoLogs {
				assert.NotContains(t, logs.String(), wantNo)
			}
		})
	}
}
