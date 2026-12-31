// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package stateful

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/events"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	sset "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/statefulset"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/tracing"
	esclient "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/client"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/driver/shared"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/label"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/nodespec"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/pdb"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/settings"
	es_sset "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/sset"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/volume"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
)

// reconcileStopped stops the cluster if requested in the spec, and starts it again once it is not requested anymore.
// The cluster is stopped by scaling the StatefulSets down to 0 without moving any data, since the volumes are kept.
// It returns true if the reconciliation of the nodes must be skipped.
func (d *Driver) reconcileStopped(ctx context.Context, meta metadata.Metadata) (bool, *reconciler.Results) {
	defer tracing.Span(&ctx)()
	results := reconciler.NewResult(ctx)

	statefulSets, err := es_sset.RetrieveActualStatefulSets(d.Client, k8s.ExtractNamespacedName(&d.ES))
	if err != nil {
		return true, results.WithError(err)
	}
	if !d.ES.Spec.Stopped && !d.isStopped(statefulSets) {
		return false, results
	}

	// Make sure the cache is up-to-date with the last update of the StatefulSets. Do not wait for their Pods at this
	// point, a cluster can also be stopped if some of them cannot be created.
	satisfied, reason, err := d.Expectations.Satisfied()
	if err != nil {
		return true, results.WithError(err)
	}
	if !satisfied {
		return true, results.WithReconciliationState(shared.DefaultRequeue.WithReason(reason))
	}

	if !d.ES.Spec.Stopped {
		if err := d.startNodes(ctx, statefulSets); err != nil {
			return true, results.WithError(err)
		}
		return true, results.WithReconciliationState(shared.DefaultRequeue.WithReason("Starting the cluster"))
	}

	// A StatefulSet that is recreated to expand its volumes does not exist for a while, unlike its Pods.
	recreations, err := recreateStatefulSets(ctx, d.K8sClient(), d.ES)
	if err != nil {
		return true, results.WithError(fmt.Errorf("StatefulSet recreation: %w", err))
	}
	if recreations > 0 {
		return true, results.WithReconciliationState(shared.DefaultRequeue.WithReason("StatefulSets recreation in progress"))
	}

	// Once some nodes are stopped, the nodes must not be reconciled as usual anymore: volumes of the stopped ones could be deleted.
	if !slices.ContainsFunc(statefulSets, hasStoppedNodes) {
		reason, err := d.reasonNotToStop(statefulSets)
		if err != nil {
			return true, results.WithError(err)
		}
		if reason != "" {
			msg := "Cannot stop the cluster yet: " + reason
			d.ReconcileState.AddEvent(corev1.EventTypeWarning, events.EventReasonDelayed, events.EventActionReconciliation, msg)
			return false, results.WithReconciliationState(shared.DefaultRequeue.WithReason(msg))
		}
	}

	if err := d.stopNodes(ctx, statefulSets); err != nil {
		return true, results.WithError(err)
	}
	if err := pdb.Reconcile(ctx, d.Client, d.ES, d.OperatorParameters.OperatorNamespace, statefulSets, meta); err != nil {
		return true, results.WithError(err)
	}
	if err := reconcilePVCOwnerRefs(ctx, d.K8sClient(), d.ES); err != nil {
		return true, results.WithError(err)
	}

	satisfied, reason, err = d.expectationsSatisfied(ctx)
	if err != nil {
		return true, results.WithError(err)
	}
	if !satisfied {
		return true, results.WithReconciliationState(shared.DefaultRequeue.WithReason("Stopping the cluster: " + reason))
	}
	d.reportStopped()
	return true, results
}

// reasonNotToStop returns the reason why the cluster could not be started again if its nodes were stopped now, if any.
func (d *Driver) reasonNotToStop(statefulSets es_sset.StatefulSetList) (string, error) {
	var masterVersion string
	for _, statefulSet := range statefulSets {
		pods, err := es_sset.GetActualPodsForStatefulSet(d.Client, k8s.ExtractNamespacedName(&statefulSet))
		if err != nil {
			return "", err
		}
		// The other nodes have a copy of the data of a node that is being removed. It would be outdated if they were stopped first,
		// whereas the volume of that node is deleted.
		podNames := sset.PodNames(statefulSet)
		if slices.ContainsFunc(pods, func(pod corev1.Pod) bool { return !slices.Contains(podNames, pod.Name) }) {
			return fmt.Sprintf("the nodes removed from StatefulSet %s are still terminating", statefulSet.Name), nil
		}
		if sset.GetReplicas(statefulSet) == 0 {
			continue
		}
		config, startedAsMaster, err := d.podConfig(statefulSet)
		if err != nil {
			return "", err
		}
		// The spec has been validated, but there may be a StatefulSet that is not in the spec anymore, or Pods that still have the
		// roles and the volumes from before a change.
		templates := []corev1.PodTemplateSpec{statefulSet.Spec.Template}
		for _, pod := range pods {
			templates = append(templates, corev1.PodTemplateSpec{ObjectMeta: pod.ObjectMeta, Spec: pod.Spec})
		}
		for _, template := range templates {
			nodes := appsv1.StatefulSet{Spec: appsv1.StatefulSetSpec{Template: template}}
			if (label.IsMasterNodeSet(nodes) || label.IsDataNodeSet(nodes)) &&
				!volume.IsDataPersistent(statefulSet.Spec.VolumeClaimTemplates, template.Spec, config.CanonicalConfig) {
				return fmt.Sprintf("the data of StatefulSet %s is not stored in a PersistentVolumeClaim, or its location depends on a variable", statefulSet.Name), nil
			}
		}
		// The nodes would all be started without the master role, whereas the cluster may still need them to elect a master. If only
		// the configuration has been updated yet, they would be started with a role that does not match their labels.
		if startedAsMaster != label.IsMasterNodeSet(statefulSet) || (!startedAsMaster && slices.ContainsFunc(pods, label.IsMasterNode)) {
			return fmt.Sprintf("the change of the master role of the nodes of StatefulSet %s has to be completed or reverted first", statefulSet.Name), nil
		}
		// Nodes cannot join a cluster anymore once it only has nodes with a newer version. This does not concern an ordinary upgrade:
		// the master nodes are the last ones that get the new version, all at once except the ones that are not in the spec anymore.
		if label.IsMasterNodeSet(statefulSet) {
			version := versionLabel(statefulSet)
			if masterVersion != "" && version != masterVersion {
				return "the master nodes with a former version have to be removed or upgraded first", nil
			}
			masterVersion = version
		}
	}
	return "", nil
}

func (d *Driver) reportStopped() {
	// the last observed health may date from before the stop
	d.ReconcileState.UpdateClusterHealth(esv1.ElasticsearchUnknownHealth).UpdateWithPhase(esv1.ElasticsearchStoppedPhase)
}

// isStopped returns true if the StatefulSets are scaled down because the cluster is stopped, whatever the spec requests now.
func (d *Driver) isStopped(statefulSets es_sset.StatefulSetList) bool {
	if d.ES.Spec.Stopped {
		return statefulSets.ExpectedNodeCount() == 0
	}
	return slices.ContainsFunc(statefulSets, hasStoppedNodes)
}

// hasStoppedNodes returns true if some nodes of the given StatefulSet have been stopped, and not started again yet.
func hasStoppedNodes(statefulSet appsv1.StatefulSet) bool {
	replicas, err := es_sset.ReplicasToStart(statefulSet)
	return err != nil || replicas > sset.GetReplicas(statefulSet)
}

// podConfig returns the configuration that new Pods of the given StatefulSet read, nil if it does not exist, and whether it gives
// them the master role. The labels of the StatefulSet are updated afterwards, and are out-of-date if that update has failed.
func (d *Driver) podConfig(statefulSet appsv1.StatefulSet) (settings.CanonicalConfig, bool, error) {
	config, err := settings.GetESConfigContent(d.Client, statefulSet.Namespace, statefulSet.Name)
	if err != nil {
		return config, false, crclient.IgnoreNotFound(err)
	}
	cfg, err := config.Unpack(d.Version)
	return config, cfg.Node.IsConfiguredWithRole(esv1.MasterRole), err
}

func versionLabel(statefulSet appsv1.StatefulSet) string {
	return statefulSet.Spec.Template.Labels[label.VersionLabelName]
}

// withoutDelayedChanges returns the given expected resources, minus the ones that have to wait while the cluster is being started:
//   - changes of the master role: the cluster cannot elect a master without its former master nodes. This also applies to nodes
//     that get the role: their Pods, created with the former labels, could already read the new configuration.
//   - master nodes with a new version, including additional ones, if some nodes come back with the former version because they have
//     to wait, or because they are not in the spec anymore: nodes cannot join a cluster that only has nodes with a newer version.
func (d *Driver) withoutDelayedChanges(expectedResources nodespec.ResourcesList, actualStatefulSets es_sset.StatefulSetList) (nodespec.ResourcesList, error) {
	if !slices.ContainsFunc(actualStatefulSets, hasReplicasBeforeStop) {
		return expectedResources, nil
	}
	expectedStatefulSets := expectedResources.StatefulSets()
	var unchanged es_sset.StatefulSetList
	for _, actual := range actualStatefulSets {
		if expected, exists := expectedStatefulSets.GetByName(actual.Name); exists {
			config, startedAsMaster, err := d.podConfig(actual)
			if err != nil {
				return nil, err
			}
			if config.CanonicalConfig == nil || startedAsMaster == label.IsMasterNodeSet(expected) {
				continue
			}
		}
		unchanged = append(unchanged, actual)
	}
	return slices.DeleteFunc(slices.Clone(expectedResources), func(expected nodespec.Resources) bool {
		return slices.ContainsFunc(unchanged, func(actual appsv1.StatefulSet) bool {
			return actual.Name == expected.StatefulSet.Name ||
				label.IsMasterNodeSet(expected.StatefulSet) && versionLabel(actual) != versionLabel(expected.StatefulSet)
		})
	}), nil
}

// maybeCompleteStart returns true if the cluster is not being started, or if its data is available again after the start,
// that is all its primary shards are active. No node must be removed until then: Elasticsearch does not remember where the
// unassigned shards were once all the nodes have been restarted. It reports that the shutdown of a node is complete, although
// this node may have the only copy of some data. A cluster that still has Pods from before the stop has not been restarted yet.
func (d *Driver) maybeCompleteStart(ctx context.Context, esReachable bool, esClient esclient.Client, statefulSets es_sset.StatefulSetList) (bool, error) {
	if !slices.ContainsFunc(statefulSets, hasReplicasBeforeStop) {
		return true, nil
	}
	pods, err := es_sset.GetActualPodsForCluster(d.Client, d.ES)
	if err != nil {
		return false, err
	}
	if !esReachable || len(k8s.TerminatingPods(pods)) > 0 {
		return false, nil
	}
	health, err := esClient.GetClusterHealth(ctx)
	if err != nil {
		// not returned, the other changes do not have to wait
		ulog.FromContext(ctx).Error(err, "Cannot retrieve the cluster health to complete the start", "namespace", d.ES.Namespace, "es_name", d.ES.Name)
		return false, nil
	}
	if health.Status != esv1.ElasticsearchGreenHealth && health.Status != esv1.ElasticsearchYellowHealth {
		return false, nil
	}
	for i := range statefulSets {
		if !hasReplicasBeforeStop(statefulSets[i]) {
			continue
		}
		delete(statefulSets[i].Annotations, es_sset.ReplicasBeforeStopAnnotation)
		if err := d.Client.Update(ctx, &statefulSets[i]); err != nil {
			return false, err
		}
	}
	return true, nil
}

func hasReplicasBeforeStop(statefulSet appsv1.StatefulSet) bool {
	_, exists := statefulSet.Annotations[es_sset.ReplicasBeforeStopAnnotation]
	return exists
}

// stopNodes scales the StatefulSets down to 0. The given StatefulSets are updated in place.
func (d *Driver) stopNodes(ctx context.Context, statefulSets es_sset.StatefulSetList) error {
	for i := range statefulSets {
		statefulSet := &statefulSets[i]
		if sset.GetReplicas(*statefulSet) == 0 {
			continue
		}
		replicas, err := es_sset.ReplicasToStart(*statefulSet)
		if err != nil {
			return err
		}
		if statefulSet.Annotations == nil {
			statefulSet.Annotations = map[string]string{}
		}
		statefulSet.Annotations[es_sset.ReplicasBeforeStopAnnotation] = strconv.Itoa(int(replicas))
		// the volumes must be kept, whatever the policy for the nodes that are removed from the cluster
		if statefulSet.Spec.PersistentVolumeClaimRetentionPolicy == nil {
			statefulSet.Spec.PersistentVolumeClaimRetentionPolicy = &appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy{}
		}
		statefulSet.Spec.PersistentVolumeClaimRetentionPolicy.WhenScaled = appsv1.RetainPersistentVolumeClaimRetentionPolicyType
		if err := d.scaleStatefulSet(ctx, statefulSet, 0); err != nil {
			return err
		}
	}
	return nil
}

// startNodes restores the replicas the StatefulSets had before the cluster was stopped.
func (d *Driver) startNodes(ctx context.Context, statefulSets es_sset.StatefulSetList) error {
	for i := range statefulSets {
		replicas, err := es_sset.ReplicasToStart(statefulSets[i])
		if err != nil {
			return err
		}
		if replicas == sset.GetReplicas(statefulSets[i]) {
			continue
		}
		if err := d.scaleStatefulSet(ctx, &statefulSets[i], replicas); err != nil {
			return err
		}
	}
	return nil
}

func (d *Driver) scaleStatefulSet(ctx context.Context, statefulSet *appsv1.StatefulSet, replicas int32) error {
	ssetLogger(ctx, *statefulSet).Info("Scaling replicas to stop or start the cluster",
		"es_name", d.ES.Name, "from", sset.GetReplicas(*statefulSet), "to", replicas)
	nodespec.UpdateReplicas(statefulSet, &replicas)
	if err := d.Client.Update(ctx, statefulSet); err != nil {
		return err
	}
	// Expect the updated statefulset in the cache for next reconciliation.
	d.Expectations.ExpectGeneration(statefulSet)
	return nil
}
