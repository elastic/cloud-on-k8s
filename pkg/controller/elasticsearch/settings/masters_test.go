// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package settings

import (
	"context"
	"testing"

	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"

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
	// by default, the seed hosts only contain the DNS name of the master discovery service
	es := esv1.Elasticsearch{
		Name:      "es1",
		Namespace: "ns1",
	}
	// the user explicitly asks to keep the IPs of the master nodes
	esWithPodIPs := esv1.Elasticsearch{
		Name:        "es1",
		Namespace:   "ns1",
		Annotations: map[string]string{esv1.SeedHostsPodIPsAnnotation: "true"},
	}
	// one of the nodeSets cannot resolve the DNS name of the master discovery service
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
				es: esWithPodIPs,
			},
			wantErr:         false,
			expectedContent: svcHost,
		},
		{
			name: "Do not fail if there's no master at all",
			args: args{
				pods: []corev1.Pod{
					newPodWithIP("node1", "", false),
					newPodWithIP("node2", "10.0.2.8", false),
				},
				c:  k8s.NewFakeClient(),
				es: esWithPodIPs,
			},
			wantErr:         false,
			expectedContent: svcHost,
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
				es: esWithPodIPs,
			},
			wantErr:         false,
			expectedContent: svcHost + "\n10.0.3.3:9300\n10.0.9.2:9300",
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
				es: esWithPodIPs,
			},
			wantErr:         false,
			expectedContent: svcHost + "\n10.0.3.3:9300\n10.0.6.5:9300\n10.0.9.2:9300",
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
				es: esWithPodIPs,
			},
			wantErr:         false,
			expectedContent: svcHost + "\n10.0.3.3:9300\n10.0.6.5:9300\n10.0.9.2:9300",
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
				es: esWithPodIPs,
			},
			wantErr:         false,
			expectedContent: svcHost + "\n[fd00:10:244:0:2::2]:9300\n[fd00:10:244:0:2::3]:9300\n[fd00:10:244:0:2::5]:9300",
		},
		{
			name: "Only the DNS name of the master discovery service by default",
			args: args{
				pods: []corev1.Pod{
					newPodWithIP("master1", "10.0.9.2", true),
					newPodWithIP("master2", "10.0.6.5", true),
					newPodWithIP("master3", "10.0.3.3", true),
					newPodWithIP("node1", "10.0.2.8", false),
				},
				c:  k8s.NewFakeClient(),
				es: es,
			},
			wantErr:         false,
			expectedContent: svcHost,
		},
		{
			name: "Only the DNS name of the master discovery service if there is no Pod yet",
			args: args{
				c:  k8s.NewFakeClient(),
				es: es,
			},
			wantErr:         false,
			expectedContent: svcHost,
		},
		{
			name: "Keep the IPs if a nodeSet may not resolve the DNS name, even if it has no master",
			args: args{
				pods: []corev1.Pod{
					newPodWithIP("master1", "10.0.9.2", true),
					newPodWithIP("master2", "10.0.6.5", true),
					newPodWithIP("node1", "10.0.2.8", false),
				},
				c:  k8s.NewFakeClient(),
				es: esWithHostNetwork,
			},
			wantErr:         false,
			expectedContent: svcHost + "\n10.0.6.5:9300\n10.0.9.2:9300",
		},
		{
			name: "Keep the IPs if an existing Pod may not resolve the DNS name, even if the spec was updated",
			args: args{
				pods: []corev1.Pod{
					newPodWithIP("master1", "10.0.9.2", true),
					newPodWithIP("master2", "10.0.6.5", true),
					hostNetworkPod,
				},
				c:  k8s.NewFakeClient(),
				es: es,
			},
			wantErr:         false,
			expectedContent: svcHost + "\n10.0.6.5:9300\n10.0.9.2:9300",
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
			name:            "Pods are not annotated if the seed hosts only contain the DNS name",
			es:              newES(nil),
			expectedContent: "es1-es-master-discovery.ns1.svc:9300",
			wantAnnotated:   false,
		},
		{
			name:            "Pods are annotated if the seed hosts contain the IPs of the master nodes",
			es:              newES(map[string]string{esv1.SeedHostsPodIPsAnnotation: "true"}),
			expectedContent: "es1-es-master-discovery.ns1.svc:9300\n10.0.9.2:9300",
			wantAnnotated:   true,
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

func Test_usesClusterDNS(t *testing.T) {
	tests := []struct {
		name string
		spec corev1.PodSpec
		want bool
	}{
		{
			name: "default Pod spec",
			spec: corev1.PodSpec{},
			want: true,
		},
		{
			name: "ClusterFirst",
			spec: corev1.PodSpec{DNSPolicy: corev1.DNSClusterFirst},
			want: true,
		},
		{
			name: "host network without DNS policy falls back to the DNS configuration of the node",
			spec: corev1.PodSpec{HostNetwork: true},
			want: false,
		},
		{
			name: "host network with ClusterFirst falls back to the DNS configuration of the node",
			spec: corev1.PodSpec{HostNetwork: true, DNSPolicy: corev1.DNSClusterFirst},
			want: false,
		},
		{
			name: "host network with ClusterFirstWithHostNet",
			spec: corev1.PodSpec{HostNetwork: true, DNSPolicy: corev1.DNSClusterFirstWithHostNet},
			want: true,
		},
		{
			name: "ClusterFirstWithHostNet without host network",
			spec: corev1.PodSpec{DNSPolicy: corev1.DNSClusterFirstWithHostNet},
			want: true,
		},
		{
			name: "Default uses the DNS configuration of the node",
			spec: corev1.PodSpec{DNSPolicy: corev1.DNSDefault},
			want: false,
		},
		{
			name: "None is assumed not to use the cluster DNS, whatever the DNS config",
			spec: corev1.PodSpec{
				DNSPolicy: corev1.DNSNone,
				DNSConfig: &corev1.PodDNSConfig{Nameservers: []string{"10.96.0.10"}},
			},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, usesClusterDNS(tt.spec))
		})
	}
}

func Test_seedHostsRequirePodIPs(t *testing.T) {
	nodeSetWithSpec := func(name string, spec corev1.PodSpec) esv1.NodeSet {
		return esv1.NodeSet{Name: name, PodTemplate: corev1.PodTemplateSpec{Spec: spec}}
	}
	podWithSpec := func(spec corev1.PodSpec) corev1.Pod {
		return corev1.Pod{Spec: spec}
	}
	tests := []struct {
		name        string
		annotations map[string]string
		nodeSets    []esv1.NodeSet
		pods        []corev1.Pod
		want        bool
	}{
		{
			name: "no nodeSet, no Pod",
			want: false,
		},
		{
			name: "all nodeSets and Pods use the cluster DNS",
			nodeSets: []esv1.NodeSet{
				nodeSetWithSpec("masters", corev1.PodSpec{}),
				nodeSetWithSpec("data", corev1.PodSpec{HostNetwork: true, DNSPolicy: corev1.DNSClusterFirstWithHostNet}),
			},
			pods: []corev1.Pod{podWithSpec(corev1.PodSpec{DNSPolicy: corev1.DNSClusterFirst})},
			want: false,
		},
		{
			name:        "annotation set to true",
			annotations: map[string]string{esv1.SeedHostsPodIPsAnnotation: "true"},
			want:        true,
		},
		{
			name:        "annotation value is not case sensitive",
			annotations: map[string]string{esv1.SeedHostsPodIPsAnnotation: "True"},
			want:        true,
		},
		{
			name:        "annotation set to false",
			annotations: map[string]string{esv1.SeedHostsPodIPsAnnotation: "false"},
			want:        false,
		},
		{
			name:        "annotation set to an unexpected value",
			annotations: map[string]string{esv1.SeedHostsPodIPsAnnotation: "yes"},
			want:        false,
		},
		{
			name: "one nodeSet does not use the cluster DNS",
			nodeSets: []esv1.NodeSet{
				nodeSetWithSpec("masters", corev1.PodSpec{}),
				nodeSetWithSpec("data", corev1.PodSpec{DNSPolicy: corev1.DNSDefault}),
			},
			want: true,
		},
		{
			name:     "one existing Pod does not use the cluster DNS",
			nodeSets: []esv1.NodeSet{nodeSetWithSpec("masters", corev1.PodSpec{})},
			pods: []corev1.Pod{
				podWithSpec(corev1.PodSpec{DNSPolicy: corev1.DNSClusterFirst}),
				podWithSpec(corev1.PodSpec{DNSPolicy: corev1.DNSNone}),
			},
			want: true,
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
			assert.Equal(t, tt.want, seedHostsRequirePodIPs(es, tt.pods))
		})
	}
}
