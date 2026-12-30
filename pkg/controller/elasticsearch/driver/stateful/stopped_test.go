// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package stateful

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/types"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/events"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/expectations"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/license"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/statefulset"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	esclient "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/client"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/driver/shared"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/label"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/nodespec"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/reconcile"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/settings"
	es_sset "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/sset"
	esvolume "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/volume"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

const (
	stoppedTestNamespace = "ns"
	stoppedTestCluster   = "es"
)

func newStoppedTestDriver(k8sClient k8s.Client, es esv1.Elasticsearch) *Driver {
	d := &Driver{}
	d.Client = k8sClient
	d.ES = es
	d.Version = version.MustParse(es.Spec.Version)
	d.LicenseChecker = license.MockLicenseChecker{}
	d.Parameters.DynamicWatches = watches.NewDynamicWatches("test")
	d.ReconcileState = reconcile.MustNewState(es)
	d.Expectations = expectations.NewExpectations(k8sClient, &appsv1.StatefulSet{})
	return d
}

func getStatefulSet(t *testing.T, k8sClient k8s.Client, name string) appsv1.StatefulSet {
	t.Helper()
	var statefulSet appsv1.StatefulSet
	require.NoError(t, k8sClient.Get(t.Context(), types.NamespacedName{Namespace: stoppedTestNamespace, Name: name}, &statefulSet))
	return statefulSet
}

func configSecret(statefulSetName, config string) *corev1.Secret {
	return &corev1.Secret{
		Namespace: stoppedTestNamespace, Name: esv1.ConfigSecret(statefulSetName),
		Data: map[string][]byte{settings.ConfigFileName: []byte(config)},
	}
}

// startedESClient is the client of a cluster in which all the given Pods have joined the cluster. Like after a restart of all
// the nodes, it reports that the shutdown of any node is complete right after it has been requested.
type startedESClient struct {
	*fakeESClient
}

func newStartedESClient(health esv1.ElasticsearchHealth, podNames ...string) startedESClient {
	c := &fakeESClient{version: version.MustParse("8.17.0"), health: esclient.Health{Status: health}}
	c.nodes.Nodes = make(map[string]esclient.Node, len(podNames))
	for _, name := range podNames {
		c.nodes.Nodes[name+"-id"] = esclient.Node{Name: name}
	}
	return startedESClient{fakeESClient: c}
}

func (startedESClient) IsDesiredNodesSupported() bool                                { return false }
func (startedESClient) ClusterBootstrappedForZen2(context.Context) (bool, error)     { return true, nil }
func (startedESClient) DeleteVotingConfigExclusions(_ context.Context, _ bool) error { return nil }
func (startedESClient) RemoveTransientAllocationSettings(context.Context) error      { return nil }

// reconcileUnreachable reconciles the nodes of a cluster that cannot be reached, as it is the case while it is stopped,
// and returns the results along with the phase reported at the end of the reconciliation.
func reconcileUnreachable(t *testing.T, k8sClient k8s.Client) (*reconciler.Results, esv1.ElasticsearchOrchestrationPhase) {
	t.Helper()
	// fails the test if Elasticsearch is called
	return reconcileStoppedTestCluster(t, k8sClient, fakeEsClient(t, "8.17.0", false, wantClient{}), false)
}

func reconcileStoppedTestCluster(
	t *testing.T, k8sClient k8s.Client, esClient esclient.Client, reachable bool,
) (*reconciler.Results, esv1.ElasticsearchOrchestrationPhase) {
	t.Helper()
	var es esv1.Elasticsearch
	require.NoError(t, k8sClient.Get(t.Context(), types.NamespacedName{Namespace: stoppedTestNamespace, Name: stoppedTestCluster}, &es))
	d := newStoppedTestDriver(k8sClient, es)
	resolvedConfig, err := ResolveConfig(t.Context(), k8sClient, es, corev1.IPv4Protocol, false)
	require.NoError(t, err)
	resourcesState, err := reconcile.NewResourcesStateFromAPI(k8sClient, es)
	require.NoError(t, err)

	results := d.reconcileWithSharedState(t.Context(), &shared.ReconcileState{
		Meta:           metadata.Metadata{},
		ResourcesState: resourcesState,
		ESClient:       esClient,
		ESReachable:    reachable,
	}, resolvedConfig)
	_, err = results.Aggregate()
	require.NoError(t, err)

	// same as at the end of the controller's reconciliation
	phase := esv1.ElasticsearchApplyingChangesPhase
	if reconciled, _ := results.IsReconciled(); reconciled {
		phase = esv1.ElasticsearchReadyPhase
	}
	d.ReconcileState.UpdateWithPhase(phase)
	_, updated := d.ReconcileState.Apply()
	require.NotNil(t, updated)
	return results, updated.Status.Phase
}

// runStatefulSetController creates and deletes Pods to match the replicas of the StatefulSets. The volumes are created
// along with the Pods, and like in Kubernetes they are not deleted with them.
func runStatefulSetController(t *testing.T, k8sClient k8s.Client) {
	t.Helper()
	var statefulSets appsv1.StatefulSetList
	require.NoError(t, k8sClient.List(t.Context(), &statefulSets))
	for _, statefulSet := range statefulSets.Items {
		require.NoError(t, k8sClient.DeleteAllOf(t.Context(), &corev1.Pod{}, crclient.InNamespace(statefulSet.Namespace),
			crclient.MatchingLabels{label.StatefulSetNameLabelName: statefulSet.Name}))
		for _, podName := range statefulset.PodNames(statefulSet) {
			pod := statefulset.TestPod{Namespace: statefulSet.Namespace, Name: podName, Ready: true}.Build()
			pod.Labels = statefulSet.Spec.Template.Labels
			require.NoError(t, k8sClient.Create(t.Context(), &pod))
			for _, claim := range statefulSet.Spec.VolumeClaimTemplates {
				require.NoError(t, crclient.IgnoreAlreadyExists(k8sClient.Create(t.Context(), &corev1.PersistentVolumeClaim{
					Namespace: statefulSet.Namespace, Name: claim.Name + "-" + podName,
					Labels: map[string]string{label.ClusterNameLabelName: stoppedTestCluster},
				})))
			}
		}
	}
}

func updateSpec(t *testing.T, k8sClient k8s.Client, update func(*esv1.ElasticsearchSpec)) {
	t.Helper()
	var es esv1.Elasticsearch
	require.NoError(t, k8sClient.Get(t.Context(), types.NamespacedName{Namespace: stoppedTestNamespace, Name: stoppedTestCluster}, &es))
	update(&es.Spec)
	require.NoError(t, k8sClient.Update(t.Context(), &es))
}

func volumeNames(t *testing.T, k8sClient k8s.Client) []string {
	t.Helper()
	var claims corev1.PersistentVolumeClaimList
	require.NoError(t, k8sClient.List(t.Context(), &claims))
	names := make([]string, 0, len(claims.Items))
	for _, claim := range claims.Items {
		names = append(names, claim.Name)
	}
	return names
}

func ownedVolumeCount(t *testing.T, k8sClient k8s.Client) int {
	t.Helper()
	var claims corev1.PersistentVolumeClaimList
	require.NoError(t, k8sClient.List(t.Context(), &claims))
	owned := 0
	for _, claim := range claims.Items {
		owned += len(claim.OwnerReferences)
	}
	return owned
}

func podCount(t *testing.T, k8sClient k8s.Client) int {
	t.Helper()
	var pods corev1.PodList
	require.NoError(t, k8sClient.List(t.Context(), &pods))
	return len(pods.Items)
}

// Test_Driver_stopAndStart goes through the whole life of a cluster that is stopped, modified, and started again.
func Test_Driver_stopAndStart(t *testing.T) {
	es := esv1.Elasticsearch{
		Namespace: stoppedTestNamespace, Name: stoppedTestCluster,
		Spec: esv1.ElasticsearchSpec{
			Version:  "8.17.0",
			NodeSets: []esv1.NodeSet{{Name: "a", Count: 3}, {Name: "b", Count: 2}},
		},
		// the last known health, it does not change right away when the cluster is stopped
		Status: esv1.ElasticsearchStatus{Health: esv1.ElasticsearchGreenHealth},
	}
	k8sClient := k8s.NewFakeClient(&es, &corev1.ConfigMap{Namespace: es.Namespace, Name: esv1.ScriptsConfigMap(es.Name)})
	allVolumes := []string{
		"elasticsearch-data-es-es-a-0", "elasticsearch-data-es-es-a-1", "elasticsearch-data-es-es-a-2",
		"elasticsearch-data-es-es-b-0", "elasticsearch-data-es-es-b-1",
	}

	// create the cluster
	reconcileUnreachable(t, k8sClient)
	runStatefulSetController(t, k8sClient)
	require.Equal(t, 5, podCount(t, k8sClient))
	require.ElementsMatch(t, allVolumes, volumeNames(t, k8sClient))

	// stop it: the StatefulSets are scaled down right away, but the cluster is not stopped until the Pods are gone
	updateSpec(t, k8sClient, func(spec *esv1.ElasticsearchSpec) { spec.Stopped = true })
	results, phase := reconcileUnreachable(t, k8sClient)
	require.True(t, results.HasRequeue())
	require.Equal(t, esv1.ElasticsearchApplyingChangesPhase, phase)
	for name, replicas := range map[string]string{"es-es-a": "3", "es-es-b": "2"} {
		statefulSet := getStatefulSet(t, k8sClient, name)
		require.Zero(t, statefulset.GetReplicas(statefulSet))
		require.Equal(t, replicas, statefulSet.Annotations[es_sset.ReplicasBeforeStopAnnotation])
	}

	runStatefulSetController(t, k8sClient)
	require.Zero(t, podCount(t, k8sClient))
	results, phase = reconcileUnreachable(t, k8sClient)
	require.False(t, results.HasRequeue())
	require.Equal(t, esv1.ElasticsearchStoppedPhase, phase)

	// the disruption budget must not expect any Pod
	var pdb policyv1.PodDisruptionBudget
	require.NoError(t, k8sClient.Get(t.Context(), types.NamespacedName{Namespace: es.Namespace, Name: esv1.DefaultPodDisruptionBudget(es.Name)}, &pdb))
	require.Equal(t, int32(0), pdb.Spec.MinAvailable.IntVal)

	// remove nodes from one node set, remove another one, and add a third one: nothing happens for now
	updateSpec(t, k8sClient, func(spec *esv1.ElasticsearchSpec) {
		spec.NodeSets = []esv1.NodeSet{{Name: "a", Count: 1}, {Name: "c", Count: 1}}
	})
	results, phase = reconcileUnreachable(t, k8sClient)
	require.False(t, results.HasRequeue())
	require.Equal(t, esv1.ElasticsearchStoppedPhase, phase)
	runStatefulSetController(t, k8sClient)
	require.Zero(t, podCount(t, k8sClient))
	require.ElementsMatch(t, allVolumes, volumeNames(t, k8sClient))

	// the policy for the volumes applies right away though, the cluster may be deleted before it is started again
	require.Equal(t, len(allVolumes), ownedVolumeCount(t, k8sClient))
	updateSpec(t, k8sClient, func(spec *esv1.ElasticsearchSpec) { spec.VolumeClaimDeletePolicy = esv1.DeleteOnScaledownOnlyPolicy })
	reconcileUnreachable(t, k8sClient)
	require.Zero(t, ownedVolumeCount(t, k8sClient))

	// start it: the nodes that were stopped come first, including the ones that are not in the spec anymore
	updateSpec(t, k8sClient, func(spec *esv1.ElasticsearchSpec) { spec.Stopped = false })
	results, phase = reconcileUnreachable(t, k8sClient)
	require.True(t, results.HasRequeue())
	require.Equal(t, esv1.ElasticsearchApplyingChangesPhase, phase)
	runStatefulSetController(t, k8sClient)
	require.Equal(t, 5, podCount(t, k8sClient))

	// then the spec is applied as usual: the additional node set is created, but no node is removed, and no volume is
	// deleted, as long as Elasticsearch cannot be reached to move the data away
	reconcileUnreachable(t, k8sClient)
	runStatefulSetController(t, k8sClient)
	reconcileUnreachable(t, k8sClient)
	requireAllNodes := func() {
		t.Helper()
		for name, replicas := range map[string]int32{"es-es-a": 3, "es-es-b": 2, "es-es-c": 1} {
			require.Equal(t, replicas, statefulset.GetReplicas(getStatefulSet(t, k8sClient, name)), name)
		}
		require.Subset(t, volumeNames(t, k8sClient), allVolumes)
	}
	requireAllNodes()

	// a wrong specification may have been fixed in the meantime: the Pods that cannot start with the former one are replaced,
	// they must not wait for Elasticsearch
	statefulSet := getStatefulSet(t, k8sClient, "es-es-a")
	statefulSet.Status.UpdateRevision = "fixed"
	require.NoError(t, k8sClient.Status().Update(t.Context(), &statefulSet))
	for _, podName := range statefulset.PodNames(statefulSet) {
		var pod corev1.Pod
		require.NoError(t, k8sClient.Get(t.Context(), types.NamespacedName{Namespace: es.Namespace, Name: podName}, &pod))
		pod.Status = corev1.PodStatus{Phase: corev1.PodPending}
		require.NoError(t, k8sClient.Status().Update(t.Context(), &pod))
	}
	require.Equal(t, 6, podCount(t, k8sClient))
	reconcileUnreachable(t, k8sClient)
	require.Equal(t, 3, podCount(t, k8sClient))
	requireAllNodes()
	statefulSet = getStatefulSet(t, k8sClient, "es-es-a")
	statefulSet.Status.UpdateRevision = ""
	require.NoError(t, k8sClient.Status().Update(t.Context(), &statefulSet))
	runStatefulSetController(t, k8sClient)

	// all the nodes are back, but some primary shards are not active yet: their data may be on the nodes to remove,
	// although Elasticsearch reports that these can be shut down
	esClient := newStartedESClient(esv1.ElasticsearchRedHealth, "es-es-a-0", "es-es-a-1", "es-es-a-2", "es-es-b-0", "es-es-b-1", "es-es-c-0")
	for range 2 {
		results, phase = reconcileStoppedTestCluster(t, k8sClient, esClient, true)
		require.True(t, results.HasRequeue())
		require.Equal(t, esv1.ElasticsearchApplyingChangesPhase, phase)
		requireAllNodes()
		require.Empty(t, esClient.PutShutdownCalls)
	}

	// the data is available again: the nodes that are not in the spec anymore are removed as usual, one master at a time
	esClient.health.Status = esv1.ElasticsearchYellowHealth
	reconcileStoppedTestCluster(t, k8sClient, esClient, true)
	require.Len(t, esClient.PutShutdownCalls, 1)
	nodes := int32(0)
	for _, name := range []string{"es-es-a", "es-es-b", "es-es-c"} {
		statefulSet := getStatefulSet(t, k8sClient, name)
		nodes += statefulset.GetReplicas(statefulSet)
		require.NotContains(t, statefulSet.Annotations, es_sset.ReplicasBeforeStopAnnotation)
	}
	require.Equal(t, int32(5), nodes)
}

// Test_Driver_rolesChangedWhileStopped moves the master role to other nodes while the cluster is stopped. The cluster cannot
// elect a master without its former master nodes: they must keep their role until it is started.
func Test_Driver_rolesChangedWhileStopped(t *testing.T) {
	nodeSet := func(name, attribute string, roles ...esv1.NodeRole) esv1.NodeSet {
		return esv1.NodeSet{Name: name, Count: 1, Config: &commonv1.Config{Data: map[string]any{esv1.NodeRoles: roles, "node.attr.test": attribute}}}
	}
	es := esv1.Elasticsearch{
		Namespace: stoppedTestNamespace, Name: stoppedTestCluster,
		Spec: esv1.ElasticsearchSpec{Version: "8.17.0", NodeSets: []esv1.NodeSet{
			nodeSet("a", "before", esv1.MasterRole, esv1.DataRole), nodeSet("b", "before", esv1.MasterRole),
			nodeSet("c", "before", esv1.DataRole), nodeSet("d", "before", esv1.DataRole),
		}},
	}
	k8sClient := k8s.NewFakeClient(&es, &corev1.ConfigMap{Namespace: es.Namespace, Name: esv1.ScriptsConfigMap(es.Name)})
	config := func(statefulSetName string) string {
		var secret corev1.Secret
		require.NoError(t, k8sClient.Get(t.Context(), types.NamespacedName{Namespace: es.Namespace, Name: esv1.ConfigSecret(statefulSetName)}, &secret))
		return string(secret.Data["elasticsearch.yml"])
	}

	reconcileUnreachable(t, k8sClient)
	runStatefulSetController(t, k8sClient)
	formerConfigs := map[string]string{"es-es-a": config("es-es-a"), "es-es-d": config("es-es-d")}
	updateSpec(t, k8sClient, func(spec *esv1.ElasticsearchSpec) { spec.Stopped = true })
	reconcileUnreachable(t, k8sClient)
	runStatefulSetController(t, k8sClient)
	updateSpec(t, k8sClient, func(spec *esv1.ElasticsearchSpec) {
		spec.Stopped = false
		spec.NodeSets = []esv1.NodeSet{
			nodeSet("a", "after", esv1.DataRole), nodeSet("b", "after", esv1.MasterRole),
			nodeSet("c", "after", esv1.DataRole), nodeSet("d", "after", esv1.MasterRole, esv1.DataRole), nodeSet("m", "after", esv1.MasterRole),
		}
	})
	reconcileUnreachable(t, k8sClient)
	runStatefulSetController(t, k8sClient)

	// the nodes that lose or get the master role are not modified yet, neither their Pods nor the configuration they read. The
	// other changes do not wait: they may be needed to start the cluster.
	esClient := newStartedESClient(esv1.ElasticsearchRedHealth, "es-es-a-0", "es-es-b-0", "es-es-c-0", "es-es-d-0", "es-es-m-0")
	for _, reachable := range []bool{false, true, true} {
		results, phase := reconcileStoppedTestCluster(t, k8sClient, esClient, reachable)
		runStatefulSetController(t, k8sClient)
		require.True(t, results.HasRequeue())
		require.Equal(t, esv1.ElasticsearchApplyingChangesPhase, phase)
		require.True(t, label.IsMasterNodeSet(getStatefulSet(t, k8sClient, "es-es-a")))
		require.False(t, label.IsMasterNodeSet(getStatefulSet(t, k8sClient, "es-es-d")))
		for name, formerConfig := range formerConfigs {
			require.Equal(t, formerConfig, config(name), name)
		}
		for _, name := range []string{"es-es-b", "es-es-c", "es-es-m"} {
			require.Equal(t, int32(1), statefulset.GetReplicas(getStatefulSet(t, k8sClient, name)), name)
			require.Contains(t, config(name), "after", name)
		}
	}

	// a master has been elected: the change can be applied from the next reconciliation on, there is still something to do
	esClient.health.Status = esv1.ElasticsearchYellowHealth
	results, phase := reconcileStoppedTestCluster(t, k8sClient, esClient, true)
	require.True(t, results.HasRequeue())
	require.Equal(t, esv1.ElasticsearchApplyingChangesPhase, phase)
	reconcileStoppedTestCluster(t, k8sClient, esClient, true)
	require.False(t, label.IsMasterNodeSet(getStatefulSet(t, k8sClient, "es-es-a")))
	require.True(t, label.IsMasterNodeSet(getStatefulSet(t, k8sClient, "es-es-d")))
	require.Contains(t, config("es-es-a"), "after")
	require.Contains(t, config("es-es-d"), "after")

	// the cluster can be stopped again, but not before the Pod that still has the master role has been replaced
	updateSpec(t, k8sClient, func(spec *esv1.ElasticsearchSpec) { spec.Stopped = true })
	reconcileUnreachable(t, k8sClient)
	require.Equal(t, int32(1), statefulset.GetReplicas(getStatefulSet(t, k8sClient, "es-es-a")))
	runStatefulSetController(t, k8sClient)
	reconcileUnreachable(t, k8sClient)
	require.Zero(t, statefulset.GetReplicas(getStatefulSet(t, k8sClient, "es-es-a")))
}

func TestDriver_withoutDelayedChanges(t *testing.T) {
	const former, newer = "8.17.0", "8.18.0"
	statefulSet := func(name, version string, master bool) appsv1.StatefulSet {
		return statefulset.TestSset{
			Namespace: stoppedTestNamespace, Name: name, ClusterName: stoppedTestCluster, Version: version, Replicas: 1, Master: master, Data: true,
		}.Build()
	}
	started := func(statefulSets ...appsv1.StatefulSet) es_sset.StatefulSetList {
		for i := range statefulSets {
			statefulSets[i].Annotations = map[string]string{es_sset.ReplicasBeforeStopAnnotation: "1"}
		}
		return statefulSets
	}
	const master, data = "node.roles: [master, data]", "node.roles: [data]"

	tests := []struct {
		name     string
		actual   es_sset.StatefulSetList
		configs  map[string]string // of the actual StatefulSets
		expected es_sset.StatefulSetList
		want     []string // StatefulSets that do not have to wait
	}{
		{
			name:     "new cluster",
			expected: es_sset.StatefulSetList{statefulSet("a", former, true)},
			want:     []string{"a"},
		},
		{
			name:     "running cluster: no change has to wait",
			actual:   es_sset.StatefulSetList{statefulSet("a", former, true), statefulSet("b", former, false), statefulSet("c", former, true)},
			configs:  map[string]string{"a": master, "b": data, "c": master},
			expected: es_sset.StatefulSetList{statefulSet("a", newer, false), statefulSet("b", newer, true)},
			want:     []string{"a", "b"},
		},
		{
			name:     "master role moved to other nodes",
			actual:   started(statefulSet("a", former, true), statefulSet("b", former, false), statefulSet("c", former, true), statefulSet("d", former, false)),
			configs:  map[string]string{"a": master, "b": data, "c": master, "d": data},
			expected: es_sset.StatefulSetList{statefulSet("a", former, false), statefulSet("b", former, true), statefulSet("c", former, true), statefulSet("d", former, false), statefulSet("e", former, true)},
			want:     []string{"c", "d", "e"},
		},
		{
			name:     "the labels are not up-to-date: the configuration decides",
			actual:   started(statefulSet("a", former, false), statefulSet("b", former, true), statefulSet("c", former, true)),
			configs:  map[string]string{"a": master, "b": data, "c": data},
			expected: es_sset.StatefulSetList{statefulSet("a", former, false), statefulSet("b", former, false), statefulSet("c", former, true)},
			want:     []string{"b"},
		},
		{
			name:     "the configuration has to be created again: the nodes cannot be started without it",
			actual:   started(statefulSet("a", former, true), statefulSet("b", former, true)),
			expected: es_sset.StatefulSetList{statefulSet("a", former, true), statefulSet("b", former, false)},
			want:     []string{"a", "b"},
		},
		{
			name:     "newer version",
			actual:   started(statefulSet("a", former, true), statefulSet("b", former, true), statefulSet("c", former, false)),
			configs:  map[string]string{"a": master, "b": master, "c": data},
			expected: es_sset.StatefulSetList{statefulSet("a", newer, true), statefulSet("b", newer, true), statefulSet("c", newer, false)},
			want:     []string{"a", "b", "c"},
		},
		{
			name:     "newer version, but some nodes to remove have the former one: they could not join newer master nodes",
			actual:   started(statefulSet("a", former, true), statefulSet("b", former, true), statefulSet("c", former, false)),
			configs:  map[string]string{"a": master, "b": master, "c": data},
			expected: es_sset.StatefulSetList{statefulSet("b", newer, true), statefulSet("c", newer, false), statefulSet("d", newer, true), statefulSet("e", newer, false)},
			want:     []string{"c", "e"},
		},
		{
			name:     "newer version, all the nodes get it: new master nodes do not have to wait either",
			actual:   started(statefulSet("a", former, true)),
			configs:  map[string]string{"a": master},
			expected: es_sset.StatefulSetList{statefulSet("a", newer, true), statefulSet("b", newer, true)},
			want:     []string{"a", "b"},
		},
		{
			name:     "stopped during an upgrade, the nodes to remove have the newer version already: the master nodes do not have to wait",
			actual:   started(statefulSet("a", former, true), statefulSet("b", newer, false)),
			configs:  map[string]string{"a": master, "b": data},
			expected: es_sset.StatefulSetList{statefulSet("a", newer, true)},
			want:     []string{"a"},
		},
		{
			name:     "newer version, the nodes have been replaced: the former ones could not join the new master nodes",
			actual:   started(statefulSet("a", former, true)),
			configs:  map[string]string{"a": master},
			expected: es_sset.StatefulSetList{statefulSet("b", newer, true)},
		},
		{
			name:     "nodes that have been created during the start get the master role: they have to wait like the other ones",
			actual:   append(started(statefulSet("a", former, true)), statefulSet("b", former, false)),
			configs:  map[string]string{"a": master, "b": data},
			expected: es_sset.StatefulSetList{statefulSet("a", former, true), statefulSet("b", former, true)},
			want:     []string{"a"},
		},
		{
			name:     "newer version, but nodes that have been created during the start have the former one: they could not join newer master nodes",
			actual:   append(started(statefulSet("a", former, true)), statefulSet("b", former, false)),
			configs:  map[string]string{"a": master, "b": data},
			expected: es_sset.StatefulSetList{statefulSet("a", newer, true)},
		},
		{
			name:     "newer version, but some nodes have to wait with the former one: they could not join newer master nodes",
			actual:   started(statefulSet("a", former, false), statefulSet("b", former, true), statefulSet("c", former, false)),
			configs:  map[string]string{"a": data, "b": master, "c": data},
			expected: es_sset.StatefulSetList{statefulSet("a", newer, true), statefulSet("b", newer, true), statefulSet("c", newer, false)},
			want:     []string{"c"},
		},
		{
			name:     "same version, some nodes have to be removed: the other changes may be needed to start the cluster",
			actual:   started(statefulSet("a", former, true), statefulSet("b", former, true)),
			configs:  map[string]string{"a": master, "b": master},
			expected: es_sset.StatefulSetList{statefulSet("b", former, true)},
			want:     []string{"b"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var secrets []crclient.Object
			for name, config := range tt.configs {
				secrets = append(secrets, configSecret(name, config))
			}
			var expected nodespec.ResourcesList
			for _, statefulSet := range tt.expected {
				expected = append(expected, nodespec.Resources{StatefulSet: statefulSet})
			}
			d := newStoppedTestDriver(k8s.NewFakeClient(secrets...), esv1.Elasticsearch{Spec: esv1.ElasticsearchSpec{Version: newer}})

			got, err := d.withoutDelayedChanges(expected, tt.actual)
			require.NoError(t, err)
			assert.ElementsMatch(t, tt.want, got.StatefulSets().Names().AsSlice())
		})
	}
}

func TestDriver_maybeCompleteStart(t *testing.T) {
	tests := []struct {
		name        string
		recorded    string
		terminating bool // a Pod of the other StatefulSet
		unreachable bool
		health      esclient.Health
		healthErr   error
		want        bool
		wantCalls   int
	}{
		{name: "not being started: do not ask Elasticsearch", health: esclient.Health{Status: esv1.ElasticsearchRedHealth}, want: true},
		{name: "Pods from before the stop are still in the cluster", recorded: "3", terminating: true, health: esclient.Health{Status: esv1.ElasticsearchGreenHealth}},
		{name: "not reachable yet", recorded: "3", unreachable: true},
		{name: "unknown health", recorded: "3", healthErr: errors.New("timeout"), wantCalls: 1},
		{name: "empty health", recorded: "3", wantCalls: 1},
		{name: "some primary shards are not active", recorded: "3", health: esclient.Health{Status: esv1.ElasticsearchRedHealth}, wantCalls: 1},
		{name: "all the primary shards are active", recorded: "3", health: esclient.Health{Status: esv1.ElasticsearchYellowHealth}, want: true, wantCalls: 1},
		{name: "all the shards are active", recorded: "3", health: esclient.Health{Status: esv1.ElasticsearchGreenHealth}, want: true, wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			statefulSets := es_sset.StatefulSetList{
				statefulset.TestSset{Namespace: stoppedTestNamespace, Name: "a", ClusterName: stoppedTestCluster, Replicas: 3}.Build(),
				statefulset.TestSset{Namespace: stoppedTestNamespace, Name: "b", ClusterName: stoppedTestCluster, Replicas: 3}.Build(),
			}
			if tt.recorded != "" {
				statefulSets[1].Annotations = map[string]string{"other": "annotation", es_sset.ReplicasBeforeStopAnnotation: tt.recorded}
			}
			es := esv1.Elasticsearch{Namespace: stoppedTestNamespace, Name: stoppedTestCluster, Spec: esv1.ElasticsearchSpec{Version: "8.17.0"}}
			d := newStoppedTestDriver(k8s.NewFakeClient(&statefulSets[0], &statefulSets[1]), es)
			if tt.terminating {
				pod := statefulset.TestPod{Namespace: es.Namespace, Name: "a-0", ClusterName: es.Name, StatefulSetName: "a"}.Build()
				pod.Finalizers = []string{"test/keep"}
				require.NoError(t, d.Client.Create(t.Context(), &pod))
				require.NoError(t, d.Client.Delete(t.Context(), &pod))
			}
			esClient := &fakeESClient{health: tt.health, GetClusterHealthErr: tt.healthErr}

			got, err := d.maybeCompleteStart(t.Context(), !tt.unreachable, esClient, statefulSets)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantCalls, esClient.GetClusterHealthCalledCount)

			// the annotation is removed as soon as it is not needed anymore
			annotations := getStatefulSet(t, d.Client, "b").Annotations
			if tt.want {
				assert.NotContains(t, annotations, es_sset.ReplicasBeforeStopAnnotation)
			} else {
				assert.Equal(t, tt.recorded, annotations[es_sset.ReplicasBeforeStopAnnotation])
			}
			assert.Equal(t, tt.recorded != "", annotations["other"] == "annotation")
		})
	}
}

func TestDriver_reconcileStopped(t *testing.T) {
	statefulSet := func(name string, replicas int32, mutations ...func(*appsv1.StatefulSet)) appsv1.StatefulSet {
		s := statefulset.TestSset{
			Namespace: stoppedTestNamespace, Name: name, ClusterName: stoppedTestCluster, Version: "8.17.0",
			Replicas: replicas, Master: true, Data: true,
		}.Build()
		s.Spec.VolumeClaimTemplates = esvolume.DefaultVolumeClaimTemplates
		for _, mutate := range mutations {
			mutate(&s)
		}
		return s
	}
	recorded := func(replicas string) func(*appsv1.StatefulSet) {
		return func(s *appsv1.StatefulSet) {
			s.Annotations = map[string]string{es_sset.ReplicasBeforeStopAnnotation: replicas}
		}
	}
	withoutClaims := func(s *appsv1.StatefulSet) { s.Spec.VolumeClaimTemplates = nil }
	withoutMasterRole := func(s *appsv1.StatefulSet) { label.NodeTypesMasterLabelName.Set(false, s.Spec.Template.Labels) }
	withoutDataRole := func(s *appsv1.StatefulSet) { label.NodeTypesDataLabelName.Set(false, s.Spec.Template.Labels) }
	withOtherClaim := func(s *appsv1.StatefulSet) {
		s.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{{Name: "other"}}
		s.Spec.Template.Spec.Containers = []corev1.Container{{
			Name: esv1.ElasticsearchContainerName, VolumeMounts: []corev1.VolumeMount{{Name: "other", MountPath: "/other"}},
		}}
	}
	withFormerVersion := func(s *appsv1.StatefulSet) { s.Spec.Template.Labels[label.VersionLabelName] = "8.16.0" }
	deletedOnScaleDown := func(s *appsv1.StatefulSet) {
		s.Spec.PersistentVolumeClaimRetentionPolicy = &appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy{
			WhenDeleted: appsv1.DeletePersistentVolumeClaimRetentionPolicyType,
			WhenScaled:  appsv1.DeletePersistentVolumeClaimRetentionPolicyType,
		}
	}
	type want struct {
		replicas int32
		recorded string
	}

	tests := []struct {
		name         string
		stopped      bool
		statefulSets []appsv1.StatefulSet
		config       string // of the StatefulSet "a", if it does not match the labels
		pods         int    // Pods that exist for the StatefulSet "a", they have the master role
		staleCache   bool   // the last update of the StatefulSet "a" is not visible yet
		wantDone     bool
		wantRequeue  bool
		wantPhase    esv1.ElasticsearchOrchestrationPhase
		wantEvent    string // reason why the cluster cannot be stopped
		want         map[string]want
	}{
		{
			name:         "running cluster: nothing to do",
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3), statefulSet("b", 0)},
			pods:         3,
			want:         map[string]want{"a": {replicas: 3}, "b": {}},
		},
		{
			name: "cluster that does not exist yet: nothing to do",
		},
		{
			name:      "cluster created stopped: no StatefulSet needed",
			stopped:   true,
			wantDone:  true,
			wantPhase: esv1.ElasticsearchStoppedPhase,
		},
		{
			name:         "stop",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3), statefulSet("b", 0)},
			pods:         3,
			wantDone:     true,
			wantRequeue:  true,
			want:         map[string]want{"a": {recorded: "3"}, "b": {}},
		},
		{
			name:         "stop: do not wait for Pods that cannot be created",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3)},
			pods:         1,
			wantDone:     true,
			wantRequeue:  true,
			want:         map[string]want{"a": {recorded: "3"}},
		},
		{
			name:         "stop: volumes would be deleted by Kubernetes on scale down",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3, deletedOnScaleDown)},
			pods:         3,
			wantDone:     true,
			wantRequeue:  true,
			want:         map[string]want{"a": {recorded: "3"}},
		},
		{
			name:         "stop: do not rely on a stale cache",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3)},
			pods:         3,
			staleCache:   true,
			wantDone:     true,
			wantRequeue:  true,
			want:         map[string]want{"a": {replicas: 3}},
		},
		{
			name:         "stopped, some Pods are still terminating",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 0, recorded("3"))},
			pods:         1,
			wantDone:     true,
			wantRequeue:  true,
			want:         map[string]want{"a": {recorded: "3"}},
		},
		{
			name:         "stopped, no Pod left",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 0, recorded("3"))},
			wantDone:     true,
			wantPhase:    esv1.ElasticsearchStoppedPhase,
			want:         map[string]want{"a": {recorded: "3"}},
		},
		{
			name:         "stopped, but scaled up by somebody else: do not forget any node",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 2, recorded("3")), statefulSet("b", 4, recorded("3"))},
			pods:         2,
			wantDone:     true,
			wantRequeue:  true,
			want:         map[string]want{"a": {recorded: "3"}, "b": {recorded: "4"}},
		},
		{
			name:         "stop: data outside of a PersistentVolumeClaim, reconcile the nodes as usual",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3), statefulSet("b", 1, withoutClaims, withoutMasterRole)},
			pods:         3,
			wantRequeue:  true,
			wantEvent:    "StatefulSet b",
			want:         map[string]want{"a": {replicas: 3}, "b": {replicas: 1}},
		},
		{
			name:         "stop: cluster state outside of a PersistentVolumeClaim, reconcile the nodes as usual",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3), statefulSet("b", 1, withoutClaims, withoutDataRole)},
			pods:         3,
			wantRequeue:  true,
			wantEvent:    "StatefulSet b",
			want:         map[string]want{"a": {replicas: 3}, "b": {replicas: 1}},
		},
		{
			name:         "stop: the master role is being removed from running nodes, reconcile the nodes as usual",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3), statefulSet("b", 3)}, // the labels are updated after the configuration
			config:       "node.roles: [data]",
			pods:         3,
			wantRequeue:  true,
			wantEvent:    "StatefulSet a",
			want:         map[string]want{"a": {replicas: 3}, "b": {replicas: 3}},
		},
		{
			name:         "stop: a node that is being removed still runs, reconcile the nodes as usual",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 2)},
			pods:         3,
			wantRequeue:  true,
			wantEvent:    "StatefulSet a",
			want:         map[string]want{"a": {replicas: 2}},
		},
		{
			name:         "stop: the last node of a StatefulSet that is being removed still runs, reconcile the nodes as usual",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 0), statefulSet("b", 3)},
			pods:         1,
			wantRequeue:  true,
			wantEvent:    "StatefulSet a",
			want:         map[string]want{"a": {}, "b": {replicas: 3}},
		},
		{
			name:         "stop: the master role has only been given to the configuration yet, reconcile the nodes as usual",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3, withoutMasterRole)},
			config:       "node.roles: [master, data]",
			pods:         3,
			wantRequeue:  true,
			wantEvent:    "StatefulSet a",
			want:         map[string]want{"a": {replicas: 3}},
		},
		{
			name:         "stop: data in another PersistentVolumeClaim",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3, withOtherClaim)},
			config:       "path.data: /other",
			pods:         3,
			wantDone:     true,
			wantRequeue:  true,
			want:         map[string]want{"a": {recorded: "3"}},
		},
		{
			name:         "stop: data outside of the default PersistentVolumeClaim, reconcile the nodes as usual",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3)},
			config:       "path.data: /other",
			pods:         3,
			wantRequeue:  true,
			wantEvent:    "StatefulSet a",
			want:         map[string]want{"a": {replicas: 3}},
		},
		{
			name:         "stop: some master nodes are not in the spec anymore and have the former version, reconcile the nodes as usual",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3), statefulSet("b", 1, withFormerVersion)},
			pods:         3,
			wantRequeue:  true,
			wantEvent:    "master nodes with a former version",
			want:         map[string]want{"a": {replicas: 3}, "b": {replicas: 1}},
		},
		{
			name:    "stop during an upgrade: the master nodes are the last ones to be upgraded",
			stopped: true,
			statefulSets: []appsv1.StatefulSet{
				statefulSet("a", 3, withFormerVersion), statefulSet("b", 1, withoutMasterRole), statefulSet("c", 0),
			},
			pods:        3,
			wantDone:    true,
			wantRequeue: true,
			want:        map[string]want{"a": {recorded: "3"}, "b": {recorded: "1"}, "c": {}},
		},
		{
			name:         "stop: do not reconcile the nodes as usual if some of them are stopped already",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 0, recorded("3")), statefulSet("b", 1, withoutClaims)},
			pods:         1,
			wantDone:     true,
			wantRequeue:  true,
			want:         map[string]want{"a": {recorded: "3"}, "b": {recorded: "1"}},
		},
		{
			name:    "stop: nodes that do not hold any data do not need a PersistentVolumeClaim",
			stopped: true,
			statefulSets: []appsv1.StatefulSet{
				statefulSet("a", 3), statefulSet("b", 1, withoutClaims, withoutMasterRole, withoutDataRole), statefulSet("c", 0, withoutClaims),
			},
			pods:        3,
			wantDone:    true,
			wantRequeue: true,
			want:        map[string]want{"a": {recorded: "3"}, "b": {recorded: "1"}, "c": {}},
		},
		{
			name:         "start",
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 0, recorded("3")), statefulSet("b", 0)},
			wantDone:     true,
			wantRequeue:  true,
			want:         map[string]want{"a": {replicas: 3, recorded: "3"}, "b": {}},
		},
		{
			name:         "start: some of the StatefulSets have been scaled up already",
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3, recorded("3")), statefulSet("b", 0, recorded("2"))},
			pods:         3,
			wantDone:     true,
			wantRequeue:  true,
			want:         map[string]want{"a": {replicas: 3, recorded: "3"}, "b": {replicas: 2, recorded: "2"}},
		},
		{
			name:         "started: reconcile the nodes as usual",
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3, recorded("3")), statefulSet("b", 4, recorded("2"))},
			pods:         3,
			want:         map[string]want{"a": {replicas: 3, recorded: "3"}, "b": {replicas: 4, recorded: "2"}},
		},
		{
			name:         "stopped again right after the start",
			stopped:      true,
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 3, recorded("3"))},
			pods:         3,
			wantDone:     true,
			wantRequeue:  true,
			want:         map[string]want{"a": {recorded: "3"}},
		},
		{
			name:         "start: do not rely on a stale cache",
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 0, recorded("3"))},
			staleCache:   true,
			wantDone:     true,
			wantRequeue:  true,
			want:         map[string]want{"a": {recorded: "3"}},
		},
		{
			name:         "start before the last Pods are gone",
			statefulSets: []appsv1.StatefulSet{statefulSet("a", 0, recorded("3"))},
			pods:         2,
			wantDone:     true,
			wantRequeue:  true,
			want:         map[string]want{"a": {replicas: 3, recorded: "3"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := esv1.Elasticsearch{
				Namespace: stoppedTestNamespace, Name: stoppedTestCluster,
				Spec: esv1.ElasticsearchSpec{Version: "8.17.0", Stopped: tt.stopped},
			}
			objects := []crclient.Object{&es}
			for i, statefulSet := range tt.statefulSets {
				config := "node.roles: [data]"
				if statefulSet.Name == "a" && tt.config != "" {
					config = tt.config
				} else if label.IsMasterNodeSet(statefulSet) {
					config = "node.roles: [master, data]"
				}
				objects = append(objects, &tt.statefulSets[i], configSecret(statefulSet.Name, config))
			}
			podOwner := statefulset.TestSset{Namespace: es.Namespace, Name: "a", ClusterName: es.Name, Version: "8.17.0", Replicas: int32(tt.pods), Master: true}
			for _, pod := range podOwner.Pods() {
				pod.(*corev1.Pod).Spec = tt.statefulSets[0].Spec.Template.Spec //nolint:forcetypeassert
				objects = append(objects, pod)
			}
			d := newStoppedTestDriver(k8s.NewFakeClient(objects...), es)
			d.ReconcileState.UpdateClusterHealth(esv1.ElasticsearchGreenHealth) // as observed before the stop
			if tt.staleCache {
				lastUpdate := tt.statefulSets[0].DeepCopy()
				lastUpdate.Generation++
				d.Expectations.ExpectGeneration(lastUpdate)
			}

			done, results := d.reconcileStopped(t.Context(), metadata.Metadata{})
			require.False(t, results.HasError())
			assert.Equal(t, tt.wantDone, done)
			assert.Equal(t, tt.wantRequeue, results.HasRequeue())

			recordedEvents := d.ReconcileState.Events()
			assert.Equal(t, tt.wantEvent != "", len(recordedEvents) == 1)
			for _, event := range recordedEvents {
				assert.Equal(t, corev1.EventTypeWarning, event.EventType)
				assert.Equal(t, events.EventReasonDelayed, event.Reason)
				assert.Contains(t, event.Message, tt.wantEvent)
			}
			// the version and the generation are always updated
			_, updated := d.ReconcileState.Apply()
			if tt.wantPhase != "" {
				require.NotNil(t, updated)
				assert.Equal(t, tt.wantPhase, updated.Status.Phase)
				assert.Equal(t, esv1.ElasticsearchUnknownHealth, updated.Status.Health, "a stopped cluster is not green")
			} else if updated != nil {
				assert.Empty(t, updated.Status.Phase)
				assert.Equal(t, esv1.ElasticsearchGreenHealth, updated.Status.Health)
			}

			if tt.wantDone && !tt.stopped {
				assert.Len(t, d.Expectations.GetGenerations(), 1, "the next reconciliation must wait for the updated StatefulSet")
			}

			for name, want := range tt.want {
				statefulSet := getStatefulSet(t, d.Client, name)
				assert.Equal(t, want.replicas, statefulset.GetReplicas(statefulSet), name)
				assert.Equal(t, want.recorded, statefulSet.Annotations[es_sset.ReplicasBeforeStopAnnotation], name)
				if want.recorded != "" && tt.wantRequeue && statefulSet.Spec.PersistentVolumeClaimRetentionPolicy != nil {
					assert.Equal(t, appsv1.RetainPersistentVolumeClaimRetentionPolicyType, statefulSet.Spec.PersistentVolumeClaimRetentionPolicy.WhenScaled, name)
				}
			}
		})
	}
}

// TestDriver_reasonNotToStop_runningPods covers changes that are being rolled out: the Pods do not match their StatefulSet yet.
func TestDriver_reasonNotToStop_runningPods(t *testing.T) {
	withEmptyDir := func(podSpec *corev1.PodSpec) {
		podSpec.Volumes = []corev1.Volume{{Name: "scratch", EmptyDir: &corev1.EmptyDirVolumeSource{}}}
		podSpec.Containers = []corev1.Container{{
			Name:         esv1.ElasticsearchContainerName,
			VolumeMounts: []corev1.VolumeMount{{Name: "scratch", MountPath: esvolume.ElasticsearchDataMountPath}},
		}}
	}
	tests := []struct {
		name                string
		statefulSet         statefulset.TestSset
		pod                 statefulset.TestPod // with an emptyDir
		statefulSetEmptyDir bool
		wantReason          bool
	}{
		{
			name:        "the Pods still use an emptyDir, but not their StatefulSet anymore",
			statefulSet: statefulset.TestSset{Data: true},
			pod:         statefulset.TestPod{Data: true},
			wantReason:  true,
		},
		{
			name:                "the Pods still have a data role, but not their StatefulSet anymore",
			statefulSet:         statefulset.TestSset{Ingest: true},
			pod:                 statefulset.TestPod{DataHot: true},
			statefulSetEmptyDir: true,
			wantReason:          true,
		},
		{
			name:                "neither the Pods nor their StatefulSet have a data role",
			statefulSet:         statefulset.TestSset{Ingest: true},
			pod:                 statefulset.TestPod{Ingest: true},
			statefulSetEmptyDir: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.statefulSet.Namespace, tt.statefulSet.Name, tt.statefulSet.Replicas = stoppedTestNamespace, "a", 1
			statefulSet := tt.statefulSet.Build()
			statefulSet.Spec.VolumeClaimTemplates = esvolume.DefaultVolumeClaimTemplates
			if tt.statefulSetEmptyDir {
				statefulSet.Spec.VolumeClaimTemplates = nil
				withEmptyDir(&statefulSet.Spec.Template.Spec)
			}
			tt.pod.Namespace, tt.pod.Name, tt.pod.StatefulSetName = stoppedTestNamespace, "a-0", "a"
			pod := tt.pod.BuildPtr()
			withEmptyDir(&pod.Spec)
			es := esv1.Elasticsearch{Namespace: stoppedTestNamespace, Name: stoppedTestCluster, Spec: esv1.ElasticsearchSpec{Version: "8.17.0", Stopped: true}}
			d := newStoppedTestDriver(k8s.NewFakeClient(pod, configSecret("a", "node.roles: [data]")), es)

			reason, err := d.reasonNotToStop(es_sset.StatefulSetList{statefulSet})
			require.NoError(t, err)
			if tt.wantReason {
				require.Contains(t, reason, "the data of StatefulSet a is not stored in a PersistentVolumeClaim")
			} else {
				require.Empty(t, reason)
			}
		})
	}
}

// TestDriver_reconcileStopped_recreation stops a cluster while one of its StatefulSets is being recreated to expand the
// volumes. The Pods run without any StatefulSet at that time: the cluster is not stopped.
func TestDriver_reconcileStopped_recreation(t *testing.T) {
	statefulSet := statefulset.TestSset{
		Namespace: stoppedTestNamespace, Name: "a", ClusterName: stoppedTestCluster, Version: "8.17.0", Replicas: 3, Master: true, Data: true,
	}
	toRecreate := statefulSet.Build()
	toRecreate.UID = "former-uid"
	toRecreate.Spec.VolumeClaimTemplates = esvolume.DefaultVolumeClaimTemplates
	toRecreateJSON, err := json.Marshal(toRecreate)
	require.NoError(t, err)
	es := esv1.Elasticsearch{
		Namespace: stoppedTestNamespace, Name: stoppedTestCluster,
		Annotations: map[string]string{"elasticsearch.k8s.elastic.co/recreate-a": string(toRecreateJSON)},
		Spec:        esv1.ElasticsearchSpec{Version: "8.17.0", Stopped: true},
	}
	k8sClient := k8s.NewFakeClient(append(statefulSet.Pods(), &es, configSecret("a", "node.roles: [master, data]"))...)

	for _, wantReplicas := range []int32{3, 0} { // recreated first, then scaled down
		require.NoError(t, k8sClient.Get(t.Context(), k8s.ExtractNamespacedName(&es), &es))
		d := newStoppedTestDriver(k8sClient, es)
		done, results := d.reconcileStopped(t.Context(), metadata.Metadata{})
		require.True(t, done)
		require.False(t, results.HasError())
		require.True(t, results.HasRequeue())
		_, updated := d.ReconcileState.Apply()
		require.NotNil(t, updated)
		require.Empty(t, updated.Status.Phase)
		require.Equal(t, wantReplicas, statefulset.GetReplicas(getStatefulSet(t, k8sClient, "a")))
	}
	require.Equal(t, "3", getStatefulSet(t, k8sClient, "a").Annotations[es_sset.ReplicasBeforeStopAnnotation])
}

// TestDriver_stoppedWhilePaused makes sure that the pause wins, and that a stopped cluster can be paused.
func TestDriver_stoppedWhilePaused(t *testing.T) {
	tests := []struct {
		name         string
		stopped      bool
		replicas     int32
		recorded     string
		others       int32 // replicas of another StatefulSet
		recreated    bool  // the StatefulSet does not exist, unlike its Pods
		wantESCalled bool
		wantMessage  string
		wantPhase    esv1.ElasticsearchOrchestrationPhase
	}{
		{
			name:         "stop requested while paused: the cluster still runs",
			stopped:      true,
			replicas:     1,
			wantESCalled: true,
			wantMessage:  common.PausedWithPendingChangesMessage,
		},
		{
			name:         "stop requested while paused, the StatefulSet is being recreated to expand the volumes: the cluster still runs",
			stopped:      true,
			replicas:     1,
			recreated:    true,
			wantESCalled: true,
			wantMessage:  common.PausedWithPendingChangesMessage,
		},
		{
			name:        "paused while stopped",
			stopped:     true,
			recorded:    "1",
			wantMessage: common.PausedNoChangesMessage,
			wantPhase:   esv1.ElasticsearchStoppedPhase,
		},
		{
			name:        "start requested while paused: the cluster is still stopped",
			recorded:    "1",
			wantMessage: common.PausedWithPendingChangesMessage,
			wantPhase:   esv1.ElasticsearchStoppedPhase,
		},
		{
			name:         "paused before the first node is created: not stopped",
			wantESCalled: true,
			wantMessage:  common.PausedWithPendingChangesMessage,
		},
		{
			name:        "paused during the start: some nodes run already",
			recorded:    "1",
			others:      1,
			wantMessage: common.PausedWithPendingChangesMessage,
		},
		{
			name:         "paused right after the start: the cluster runs",
			replicas:     1,
			recorded:     "1",
			wantESCalled: true,
			wantMessage:  common.PausedWithPendingChangesMessage, // the StatefulSet of this test does not match the spec
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := esv1.Elasticsearch{
				Namespace: stoppedTestNamespace, Name: stoppedTestCluster,
				Annotations: map[string]string{commonv1.PauseOrchestrationAnnotation: "true"},
				Spec: esv1.ElasticsearchSpec{
					Version: "8.17.0", Stopped: tt.stopped, NodeSets: []esv1.NodeSet{{Name: "a", Count: 1}},
				},
			}
			testSset := statefulset.TestSset{
				Namespace: es.Namespace, Name: "es-es-a", ClusterName: es.Name, Version: "8.17.0", Replicas: tt.replicas, Master: true, Data: true,
				Status: appsv1.StatefulSetStatus{ReadyReplicas: tt.replicas},
			}
			statefulSet := testSset.Build()
			if tt.recorded != "" {
				statefulSet.Annotations = map[string]string{es_sset.ReplicasBeforeStopAnnotation: tt.recorded}
			}
			others := testSset
			others.Name, others.Replicas, others.Status.ReadyReplicas = "es-es-b", tt.others, tt.others
			objects := append(testSset.Pods(), &es, &corev1.ConfigMap{Namespace: es.Namespace, Name: esv1.ScriptsConfigMap(es.Name)})
			if !tt.recreated {
				objects = append(objects, &statefulSet)
			}
			if tt.others > 0 {
				objects = append(append(objects, others.BuildPtr()), others.Pods()...)
			}
			k8sClient := k8s.NewFakeClient(objects...)

			d := newStoppedTestDriver(k8sClient, es)
			d.ReconcileState.UpdateClusterHealth(esv1.ElasticsearchGreenHealth) // as observed before the stop
			resolvedConfig, err := ResolveConfig(t.Context(), k8sClient, es, corev1.IPv4Protocol, false)
			require.NoError(t, err)
			resourcesState, err := reconcile.NewResourcesStateFromAPI(k8sClient, es)
			require.NoError(t, err)
			esClient := &fakeESShutdownClient{restartedNodeIDs: []string{"restarted"}}

			results := d.reconcileWithSharedState(t.Context(), &shared.ReconcileState{
				ResourcesState: resourcesState, ESClient: esClient,
			}, resolvedConfig)
			require.False(t, results.HasError())

			// neither stopped nor started
			if !tt.recreated {
				after := getStatefulSet(t, k8sClient, statefulSet.Name)
				assert.Equal(t, tt.replicas, statefulset.GetReplicas(after))
				assert.Equal(t, tt.recorded, after.Annotations[es_sset.ReplicasBeforeStopAnnotation])
			}
			assert.Equal(t, tt.wantESCalled, len(esClient.shutdownDeletedNodeIDs) > 0)

			_, updated := d.ReconcileState.Apply()
			require.NotNil(t, updated)
			idx := updated.Status.Conditions.Index(commonv1.OrchestrationPaused)
			require.GreaterOrEqual(t, idx, 0)
			assert.Equal(t, corev1.ConditionTrue, updated.Status.Conditions[idx].Status)
			assert.Equal(t, tt.wantMessage, updated.Status.Conditions[idx].Message)
			assert.Equal(t, tt.wantPhase, updated.Status.Phase)
			assert.Equal(t, tt.wantPhase == "", updated.Status.Health == esv1.ElasticsearchGreenHealth, "a stopped cluster is not green")
		})
	}
}
