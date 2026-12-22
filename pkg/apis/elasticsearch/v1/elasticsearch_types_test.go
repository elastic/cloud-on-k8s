// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package v1

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/set"
)

func TestElasticsearchHealth_Less(t *testing.T) {
	tests := []struct {
		inputs []ElasticsearchHealth
		sorted bool
	}{
		{
			inputs: []ElasticsearchHealth{
				"",
				ElasticsearchYellowHealth,
				"",
			},
			sorted: true,
		},
		{
			inputs: []ElasticsearchHealth{
				ElasticsearchUnknownHealth,
				ElasticsearchYellowHealth,
				ElasticsearchUnknownHealth,
			},
			sorted: true,
		},
		{
			inputs: []ElasticsearchHealth{
				ElasticsearchRedHealth,
				ElasticsearchYellowHealth,
			},
			sorted: true,
		},
		{
			inputs: []ElasticsearchHealth{
				ElasticsearchRedHealth,
				ElasticsearchRedHealth,
			},
			sorted: true,
		},
		{
			inputs: []ElasticsearchHealth{
				ElasticsearchRedHealth,
				ElasticsearchGreenHealth,
			},
			sorted: true,
		},
		{
			inputs: []ElasticsearchHealth{
				ElasticsearchRedHealth,
				ElasticsearchYellowHealth,
				ElasticsearchGreenHealth,
			},
			sorted: true,
		},
		{
			inputs: []ElasticsearchHealth{
				ElasticsearchYellowHealth,
				ElasticsearchGreenHealth,
			},
			sorted: true,
		},
		{
			inputs: []ElasticsearchHealth{
				ElasticsearchGreenHealth,
				ElasticsearchYellowHealth,
			},
			sorted: false,
		},
	}

	for _, tt := range tests {
		assert.Equal(t, sort.SliceIsSorted(tt.inputs, func(i, j int) bool {
			return tt.inputs[i].Less(tt.inputs[j])
		}), tt.sorted, fmt.Sprintf("%v", tt.inputs))
	}
}

func TestElasticsearchCluster_IsMarkedForDeletion(t *testing.T) {
	zeroTime := metav1.NewTime(time.Time{})
	currentTime := metav1.NewTime(time.Now())
	tests := []struct {
		name              string
		deletionTimestamp *metav1.Time
		want              bool
	}{
		{
			name:              "deletion timestamp nil",
			deletionTimestamp: nil,
			want:              false,
		},
		{
			name:              "deletion timestamp set to its zero value",
			deletionTimestamp: &zeroTime,
			want:              false,
		},
		{
			name:              "deletion timestamp set to any non-zero value",
			deletionTimestamp: &currentTime,
			want:              true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := Elasticsearch{
				DeletionTimestamp: tt.deletionTimestamp,
			}
			require.Equal(t, tt.want, e.IsMarkedForDeletion())
		})
	}
}

func Test_GetMaxSurgeOrDefault(t *testing.T) {
	tests := []struct {
		name     string
		fromSpec *int32
		want     *int32
	}{
		{
			name:     "negative in spec results in unbounded",
			fromSpec: new(int32(-1)),
			want:     nil,
		},
		{
			name:     "nil in spec results in default, generic",
			fromSpec: nil,
			want:     DefaultChangeBudget.MaxSurge,
		},
		{
			name:     "nil in spec results in default, currently nil",
			fromSpec: nil,
			want:     nil,
		},
		{
			name:     "0 in spec results in 0",
			fromSpec: new(int32(0)),
			want:     new(int32(0)),
		},
		{
			name:     "1 in spec results in 1",
			fromSpec: new(int32(1)),
			want:     new(int32(1)),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ChangeBudget{MaxSurge: tt.fromSpec}.GetMaxSurgeOrDefault()
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("GetMaxSurgeOrDefault() want = %v, got = %v", tt.want, got)
			}
		})
	}
}

func Test_GetMaxUnavailableOrDefault(t *testing.T) {
	tests := []struct {
		name     string
		fromSpec *int32
		want     *int32
	}{
		{
			name:     "negative in spec results in unbounded",
			fromSpec: new(int32(-1)),
			want:     nil,
		},
		{
			name:     "nil in spec results in default, generic",
			fromSpec: nil,
			want:     DefaultChangeBudget.MaxUnavailable,
		},
		{
			name:     "nil in spec results in default, currently 1",
			fromSpec: nil,
			want:     new(int32(1)),
		},
		{
			name:     "0 in spec results in 0",
			fromSpec: new(int32(0)),
			want:     new(int32(0)),
		},
		{
			name:     "1 in spec results in 1",
			fromSpec: new(int32(1)),
			want:     new(int32(1)),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ChangeBudget{MaxUnavailable: tt.fromSpec}.GetMaxUnavailableOrDefault()
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("GetMaxUnavailableOrDefault() want = %v, got = %v", tt.want, got)
			}
		})
	}
}

func TestElasticsearch_SuspendedPodNames(t *testing.T) {
	tests := []struct {
		name       string
		ObjectMeta metav1.ObjectMeta
		want       set.StringSet
	}{
		{
			name:       "no annotation",
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{}},
			want:       nil,
		},
		{
			name: "single value",
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				SuspendAnnotation: "a",
			}},
			want: set.Make("a"),
		},
		{
			name: "multi value",
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				SuspendAnnotation: "a,b,c",
			}},
			want: set.Make("a", "b", "c"),
		},
		{
			name: "multi value with whitespace",
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				SuspendAnnotation: "a , b , c",
			}},
			want: set.Make("a", "b", "c"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := Elasticsearch{
				ObjectMeta: tt.ObjectMeta,
			}
			if got := es.SuspendedPodNames(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("SuspendedPodNames() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestElasticsearch_DownwardNodeLabels(t *testing.T) {
	tests := []struct {
		name string
		es   Elasticsearch
		want []string
	}{
		{
			name: "no annotations and no zone awareness",
			es: Elasticsearch{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: nil,
				},
			},
			want: nil,
		},
		{
			name: "annotation with only empty entries",
			es: Elasticsearch{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						DownwardNodeLabelsAnnotation: " , , ",
					},
				},
			},
			want: nil,
		},
		{
			name: "annotation labels are trimmed deduplicated and sorted",
			es: Elasticsearch{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						DownwardNodeLabelsAnnotation: " zeta.io/rack ,alpha.io/zone,alpha.io/zone, ",
					},
				},
			},
			want: []string{"alpha.io/zone", "zeta.io/rack"},
		},
		{
			name: "zone awareness adds default topology key",
			es: Elasticsearch{
				Spec: ElasticsearchSpec{
					NodeSets: []NodeSet{
						{
							Name:          "default",
							ZoneAwareness: &ZoneAwareness{},
						},
					},
				},
			},
			want: []string{DefaultZoneAwarenessTopologyKey},
		},
		{
			name: "zone awareness with blank topology key falls back to default",
			es: Elasticsearch{
				Spec: ElasticsearchSpec{
					NodeSets: []NodeSet{
						{
							Name: "default",
							ZoneAwareness: &ZoneAwareness{
								TopologyKey: "  ",
							},
						},
					},
				},
			},
			want: []string{DefaultZoneAwarenessTopologyKey},
		},
		{
			name: "annotation and zone awareness are merged deduplicated and sorted",
			es: Elasticsearch{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						DownwardNodeLabelsAnnotation: "custom.io/rack,topology.kubernetes.io/zone",
					},
				},
				Spec: ElasticsearchSpec{
					NodeSets: []NodeSet{
						{
							Name: "default",
							ZoneAwareness: &ZoneAwareness{
								TopologyKey: "custom.io/rack",
							},
						},
						{
							Name: "za-default",
							ZoneAwareness: &ZoneAwareness{
								TopologyKey: DefaultZoneAwarenessTopologyKey,
							},
						},
					},
				},
			},
			want: []string{"custom.io/rack", "topology.kubernetes.io/zone"},
		},
		{
			name: "single key from annotation and zone awareness is deduplicated",
			es: Elasticsearch{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						DownwardNodeLabelsAnnotation: DefaultZoneAwarenessTopologyKey,
					},
				},
				Spec: ElasticsearchSpec{
					NodeSets: []NodeSet{
						{
							Name:          "default",
							ZoneAwareness: &ZoneAwareness{},
						},
					},
				},
			},
			want: []string{DefaultZoneAwarenessTopologyKey},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.es.DownwardNodeLabels())
		})
	}
}

func TestElasticsearch_DisabledPredicates(t *testing.T) {
	tests := []struct {
		name string
		es   Elasticsearch
		want set.StringSet
	}{
		{
			name: "no annotations",
			es: Elasticsearch{ObjectMeta: metav1.ObjectMeta{
				Annotations: nil,
			}},
			want: nil,
		},
		{
			name: "no annotation",
			es: Elasticsearch{ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{},
			}},
			want: nil,
		},
		{
			name: "1 disabled predicate",
			es: Elasticsearch{ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{
					DisableUpgradePredicatesAnnotation: "foo",
				},
			}},
			want: set.Make("foo"),
		},
		{
			name: "2 disabled predicates",
			es: Elasticsearch{ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{
					DisableUpgradePredicatesAnnotation: "foo,bar",
				},
			}},
			want: set.Make("foo", "bar"),
		},
		{
			name: "all predicates disabled",
			es: Elasticsearch{ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{
					DisableUpgradePredicatesAnnotation: "*",
				},
			}},
			want: set.Make("*"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.es.DisabledPredicates(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Elasticsearch.DisabledPredicates() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGetRestartAllocationDelayAnnotation(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
		want        *time.Duration
		wantErr     bool
	}{
		{
			name:        "annotation not present",
			annotations: map[string]string{},
			want:        nil,
		},
		{
			name:        "annotation empty string",
			annotations: map[string]string{RestartAllocationDelayAnnotation: ""},
			want:        nil,
		},
		{
			name:        "valid duration",
			annotations: map[string]string{RestartAllocationDelayAnnotation: "5m"},
			want:        new(5 * time.Minute),
		},
		{
			name:        "zero duration",
			annotations: map[string]string{RestartAllocationDelayAnnotation: "0s"},
			want:        new(0 * time.Second),
		},
		{
			name:        "negative duration",
			annotations: map[string]string{RestartAllocationDelayAnnotation: "-1m"},
			wantErr:     true,
		},
		{
			name:        "invalid duration",
			annotations: map[string]string{RestartAllocationDelayAnnotation: "not-a-duration"},
			wantErr:     true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := GetRestartAllocationDelayAnnotation(tt.annotations)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// Test_AssociationConfs tests that if the association configuration map in an associated object is cleared, then
// AssociationConf() is rebuilt from the annotation.
func Test_AssociationConfs(t *testing.T) {
	// simple es without associations
	es := &Elasticsearch{
		Name:      "es",
		Namespace: "default",
	}
	assert.Equal(t, 0, len(es.GetAssociations()))
	assert.Equal(t, 0, len(es.AssocConfs))

	// es with associations
	metricsEsRef := commonv1.ObjectSelector{
		Name:      "metrics",
		Namespace: "default",
	}
	esMon := &Elasticsearch{
		Name:      "esmon",
		Namespace: "default",
		Annotations: map[string]string{
			"association.k8s.elastic.co/es-conf-4154131866": `{"authSecretName":"es-default-metrics-beat-es-mon-user","authSecretKey":"default-es-default-esmon-beat-es-mon-user","caCertProvided":true,"caSecretName":"es-es-monitoring-default-metrics-ca","url":"https://metrics-es-http.default.svc:9200","version":"8.0.0"}`,
			"association.k8s.elastic.co/es-conf-611214426":  `{"authSecretName":"es-default-logs-beat-es-mon-user","authSecretKey":"default-es-default-esmon-beat-es-mon-user","caCertProvided":true,"caSecretName":"es-es-monitoring-default-logs-ca","url":"https://logs-es-http.default.svc:9200","version":"8.0.0"}`,
		},
		Spec: ElasticsearchSpec{
			Monitoring: commonv1.Monitoring{
				Metrics: commonv1.MetricsMonitoring{
					ElasticsearchRefs: []commonv1.ObjectSelector{metricsEsRef},
				},
				Logs: commonv1.LogsMonitoring{
					ElasticsearchRefs: []commonv1.ObjectSelector{
						{
							Name:      "logs",
							Namespace: "default",
						},
					},
				},
			},
		},
	}
	assert.Equal(t, 2, len(esMon.GetAssociations()))

	// map should be initially empty
	assert.Equal(t, 0, len(esMon.AssocConfs))

	// get and set assoc conf
	for _, assoc := range esMon.GetAssociations() {
		assocConf, err := assoc.AssociationConf()
		assert.NotNil(t, assocConf)
		assert.NoError(t, err)
	}
	// map should have been populated by the call to AssociationConf()
	assert.Equal(t, 2, len(esMon.AssocConfs))

	// simulate the case where the assocConfs map is reset, which can happen if the resource is updated
	esMon.AssocConfs = nil
	assert.Equal(t, 0, len(esMon.AssocConfs))

	// get and set assoc conf
	for _, assoc := range esMon.GetAssociations() {
		assocConf, err := assoc.AssociationConf()
		assert.NotNil(t, assocConf)
		assert.NoError(t, err)
	}
	// checks that all map entries are set again
	assert.Equal(t, 2, len(esMon.AssocConfs))

	// delete just one entry in the map
	delete(esMon.AssocConfs, metricsEsRef)
	assert.Equal(t, 1, len(esMon.AssocConfs))

	// checks that the missing entry is set again
	for _, assoc := range esMon.GetAssociations() {
		assocConf, err := assoc.AssociationConf()
		assert.NotNil(t, assocConf)
		assert.NoError(t, err)
	}
	assert.Equal(t, 2, len(esMon.AssocConfs))
}

func TestElasticsearch_ResolveSeedHostMode(t *testing.T) {
	nodeSetWithSpec := func(name string, spec corev1.PodSpec) NodeSet {
		return NodeSet{Name: name, PodTemplate: corev1.PodTemplateSpec{Spec: spec}}
	}
	tests := []struct {
		name        string
		annotations map[string]string
		nodeSets    []NodeSet
		want        SeedHostMode
		wantIsSet   bool
	}{
		{
			name: "no annotation: default mode",
			want: SeedHostModeDNS,
		},
		{
			name:        "another annotation: default mode",
			annotations: map[string]string{"foo": "bar"},
			want:        SeedHostModeDNS,
		},
		{
			name:        "dns",
			annotations: map[string]string{SeedHostsModeAnnotation: "dns"},
			want:        SeedHostModeDNS,
			wantIsSet:   true,
		},
		{
			name:        "ips",
			annotations: map[string]string{SeedHostsModeAnnotation: "ips"},
			want:        SeedHostModeIPs,
			wantIsSet:   true,
		},
		{
			name:        "empty value: default mode",
			annotations: map[string]string{SeedHostsModeAnnotation: ""},
			want:        SeedHostModeDNS,
		},
		{
			name:        "unknown value: default mode",
			annotations: map[string]string{SeedHostsModeAnnotation: "hostnames"},
			want:        SeedHostModeDNS,
		},
		{
			name:        "values are case sensitive: default mode",
			annotations: map[string]string{SeedHostsModeAnnotation: "IPS"},
			want:        SeedHostModeDNS,
		},
		{
			name: "no annotation, all the nodeSets use the cluster DNS: default mode",
			nodeSets: []NodeSet{
				nodeSetWithSpec("masters", corev1.PodSpec{}),
				nodeSetWithSpec("data", corev1.PodSpec{HostNetwork: true, DNSPolicy: corev1.DNSClusterFirstWithHostNet}),
			},
			want: SeedHostModeDNS,
		},
		{
			name: "no annotation, the master nodeSet does not use the cluster DNS: ips",
			nodeSets: []NodeSet{
				nodeSetWithSpec("masters", corev1.PodSpec{HostNetwork: true}),
				nodeSetWithSpec("data", corev1.PodSpec{}),
			},
			want: SeedHostModeIPs,
		},
		{
			name: "no annotation, a non-master nodeSet does not use the cluster DNS: ips",
			nodeSets: []NodeSet{
				nodeSetWithSpec("masters", corev1.PodSpec{}),
				nodeSetWithSpec("data", corev1.PodSpec{DNSPolicy: corev1.DNSDefault}),
			},
			want: SeedHostModeIPs,
		},
		{
			name:        "unknown value, a nodeSet does not use the cluster DNS: ips",
			annotations: map[string]string{SeedHostsModeAnnotation: "hostnames"},
			nodeSets:    []NodeSet{nodeSetWithSpec("masters", corev1.PodSpec{DNSPolicy: corev1.DNSNone})},
			want:        SeedHostModeIPs,
		},
		{
			name:        "dns takes precedence over the nodeSets which do not use the cluster DNS",
			annotations: map[string]string{SeedHostsModeAnnotation: "dns"},
			nodeSets:    []NodeSet{nodeSetWithSpec("masters", corev1.PodSpec{HostNetwork: true})},
			want:        SeedHostModeDNS,
			wantIsSet:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := Elasticsearch{
				Annotations: tt.annotations,
				Spec:        ElasticsearchSpec{NodeSets: tt.nodeSets},
			}
			assert.Equal(t, tt.want, es.ResolveSeedHostMode())

			fromAnnotation, isSet := es.SeedHostModeFromAnnotation()
			assert.Equal(t, tt.wantIsSet, isSet)
			if isSet {
				assert.Equal(t, tt.want, fromAnnotation)
			}
		})
	}
}

func TestPodUsesClusterDNS(t *testing.T) {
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
			assert.Equal(t, tt.want, PodUsesClusterDNS(tt.spec))
		})
	}
}

func TestElasticsearch_ResolveSeedHostModeWithReason(t *testing.T) {
	hostNetworkNodeSet := NodeSet{Name: "data", PodTemplate: corev1.PodTemplateSpec{Spec: corev1.PodSpec{HostNetwork: true}}}
	userProvidedCerts := TransportConfig{TLS: TransportTLSOptions{SelfSignedCertificates: &SelfSignedTransportCertificates{Disabled: true}}}
	tests := []struct {
		name        string
		annotations map[string]string
		nodeSets    []NodeSet
		transport   TransportConfig
		wantMode    SeedHostMode
		wantReason  string
	}{
		{
			name:       "default mode",
			nodeSets:   []NodeSet{{Name: "masters"}},
			wantMode:   SeedHostModeDNS,
			wantReason: "default",
		},
		{
			name:        "mode set with the annotation",
			annotations: map[string]string{SeedHostsModeAnnotation: "ips"},
			nodeSets:    []NodeSet{{Name: "masters"}},
			wantMode:    SeedHostModeIPs,
			wantReason:  "set with the annotation eck.k8s.elastic.co/seed-hosts-mode",
		},
		{
			name:       "automatic fallback to the ips mode names the nodeSet and its DNS configuration",
			nodeSets:   []NodeSet{{Name: "masters"}, hostNetworkNodeSet},
			wantMode:   SeedHostModeIPs,
			wantReason: `the Pods of the nodeSet data may not resolve the DNS name of the master discovery service (hostNetwork: true, dnsPolicy: "")`,
		},
		{
			name:        "a nodeSet named as the suffix of the master discovery service does not change the mode",
			annotations: map[string]string{SeedHostsModeAnnotation: "dns"},
			nodeSets:    []NodeSet{{Name: "master-discovery"}},
			wantMode:    SeedHostModeDNS,
			wantReason:  "set with the annotation eck.k8s.elastic.co/seed-hosts-mode",
		},
		{
			name:       "user-provided transport certificates: ips",
			nodeSets:   []NodeSet{{Name: "masters"}},
			transport:  userProvidedCerts,
			wantMode:   SeedHostModeIPs,
			wantReason: "the transport certificates are not issued by the operator, they may not have the DNS name of the master discovery service in their SANs",
		},
		{
			name:        "dns annotation takes precedence over user-provided transport certificates",
			annotations: map[string]string{SeedHostsModeAnnotation: "dns"},
			nodeSets:    []NodeSet{{Name: "masters"}},
			transport:   userProvidedCerts,
			wantMode:    SeedHostModeDNS,
			wantReason:  "set with the annotation eck.k8s.elastic.co/seed-hosts-mode",
		},
		{
			name:       "self-signed transport certificates explicitly enabled: default mode",
			nodeSets:   []NodeSet{{Name: "masters"}},
			transport:  TransportConfig{TLS: TransportTLSOptions{SelfSignedCertificates: &SelfSignedTransportCertificates{}}},
			wantMode:   SeedHostModeDNS,
			wantReason: "default",
		},
		{
			name:        "unsupported annotation value is not reported as set with the annotation",
			annotations: map[string]string{SeedHostsModeAnnotation: "IPs"},
			nodeSets:    []NodeSet{{Name: "masters"}},
			wantMode:    SeedHostModeDNS,
			wantReason:  "default",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := Elasticsearch{
				Annotations: tt.annotations,
				Spec:        ElasticsearchSpec{NodeSets: tt.nodeSets, Transport: tt.transport},
			}
			mode, reason := es.ResolveSeedHostModeWithReason()
			assert.Equal(t, tt.wantMode, mode)
			assert.Equal(t, tt.wantReason, reason)
		})
	}
}

// TestMasterDiscoveryService_NoNodeSetNameConflict checks that the master discovery service cannot have the name of
// a StatefulSet, which is also the name of the headless service of a nodeSet, whatever the name of the nodeSet.
func TestMasterDiscoveryService_NoNodeSetNameConflict(t *testing.T) {
	const esName = "es"
	svcName := MasterDiscoveryService(esName)
	assert.Equal(t, "es-master-discovery", svcName)
	// all the StatefulSets of the cluster share this prefix
	assert.False(t, strings.HasPrefix(svcName, StatefulSet(esName, "")))
	for _, nodeSetName := range []string{"master-discovery", "discovery", "master", "es-master-discovery"} {
		assert.NotEqual(t, svcName, StatefulSet(esName, nodeSetName))
	}
}
