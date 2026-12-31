// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package stateful

import (
	"context"
	"errors"
	"fmt"

	"go.elastic.co/apm/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/sets"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/events"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/keystore"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	sset "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/statefulset"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/tracing"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/certificates/transport"
	esclient "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/client"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/driver/shared"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/hints"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/keystorepassword"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/nodespec"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/pdb"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/reconcile"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/shutdown"
	es_sset "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/sset"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/version/zen2"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/optional"
)

func (d *Driver) reconcileNodeSpecs(
	ctx context.Context,
	esReachable bool,
	esClient esclient.Client,
	reconcileState *reconcile.State,
	resourcesState reconcile.ResourcesState,
	keystoreResources *keystore.Resources,
	meta metadata.Metadata,
	resolvedConfig nodespec.ResolvedConfig,
) *reconciler.Results {
	span, ctx := apm.StartSpan(ctx, "reconcile_node_spec", tracing.SpanTypeApp)
	defer span.End()
	log := ulog.FromContext(ctx)

	results := &reconciler.Results{}

	// If some nodeSets are managed by the autoscaler, wait for them to be updated.
	if ok, err := d.autoscaledResourcesSynced(ctx, d.ES); err != nil {
		return results.WithError(fmt.Errorf("StatefulSet recreation: %w", err))
	} else if !ok {
		return results.WithReconciliationState(shared.DefaultRequeue.WithReason("Waiting for autoscaling controller to sync node sets"))
	}

	// check if actual StatefulSets and corresponding pods match our expectations before applying any change
	ok, reason, err := d.expectationsSatisfied(ctx)
	if err != nil {
		return results.WithError(err)
	}
	if !ok {
		return results.WithReconciliationState(shared.DefaultRequeue.WithReason(reason))
	}

	// recreate any StatefulSet that needs to account for PVC expansion
	recreations, err := recreateStatefulSets(ctx, d.K8sClient(), d.ES)
	if err != nil {
		return results.WithError(fmt.Errorf("StatefulSet recreation: %w", err))
	}
	if recreations > 0 {
		// Some StatefulSets are in the process of being recreated to handle PVC expansion:
		// it is safer to requeue until the re-creation is done.
		// Otherwise, some operation could be performed with wrong assumptions:
		// the sset doesn't exist (was just deleted), but the Pods do actually exist.
		log.V(1).Info("StatefulSets recreation in progress, re-queueing.",
			"namespace", d.ES.Namespace, "es_name", d.ES.Name, "recreations", recreations)
		return results.WithReconciliationState(shared.DefaultRequeue.WithReason("StatefulSets recreation in progress"))
	}

	actualStatefulSets, err := es_sset.RetrieveActualStatefulSets(d.Client, k8s.ExtractNamespacedName(&d.ES))
	if err != nil {
		return results.WithError(err)
	}

	// Build expected resources using pre-computed configs from ResolvedConfig.
	expectedResources, err := nodespec.BuildExpectedResources(ctx, d.Client, d.ES, keystoreResources, actualStatefulSets, d.OperatorParameters.SetDefaultSecurityContext, meta, resolvedConfig)
	if err != nil {
		return results.WithError(err)
	}

	if esClient.IsDesiredNodesSupported() {
		results.WithResults(d.updateDesiredNodes(ctx, esClient, esReachable, expectedResources))
		if results.HasError() {
			return results
		}
	}

	// The Pods the downscale wants to remove, regardless of the downscale budget and invariants. Neither upgrade restarts
	// the ones that are draining, as it would disrupt the shutdown that is migrating their shards away, and the rolling
	// upgrade leaves to the downscale all the ones that are members of the cluster. The master upgrade only waits for the
	// ones that run an older version.
	desiredLeaving := desiredLeavingNodeNames(ctx, expectedResources.StatefulSets(), actualStatefulSets)

	// Phase 1: apply expected StatefulSets resources and scale up.
	upscaleCtx := upscaleCtx{
		parentCtx:            ctx,
		k8sClient:            d.K8sClient(),
		es:                   d.ES,
		expectations:         d.Expectations,
		validateStorageClass: d.OperatorParameters.ValidateStorageClass,
		upscaleReporter:      reconcileState.UpscaleReporter,
		meta:                 meta,
		desiredLeaving:       desiredLeaving,
	}
	resourcesToApply, err := d.withoutDelayedChanges(expectedResources, actualStatefulSets)
	if err != nil {
		return results.WithError(err)
	}
	upscaleResults, err := HandleUpscaleAndSpecChanges(upscaleCtx, actualStatefulSets, resourcesToApply)
	if err != nil {
		reconcileState.AddEvent(corev1.EventTypeWarning, events.EventReconciliationError, events.EventActionUpscale, fmt.Sprintf("Failed to apply spec change: %v", err))
		if _, ok := errors.AsType[*sset.PodTemplateError](err); ok {
			// An error has been detected in one of the pod templates, let's update the phase to "invalid"
			reconcileState.UpdateElasticsearchInvalidWithEvent(events.EventActionUpscale, err.Error())
		}
		return results.WithError(err)
	}

	if upscaleResults.Requeue {
		return results.WithReconciliationState(shared.DefaultRequeue.WithReason("StatefulSet is scheduled for recreation"))
	}
	if reconcileState.HasPendingNewNodes() {
		results.WithReconciliationState(shared.DefaultRequeue.WithReason("Upscale in progress"))
	}
	if reconcileState.HasPendingNonMasterSTSUpgrades() {
		results.WithReconciliationState(shared.DefaultRequeue.WithReason("Non-master StatefulSets are still upgrading"))
	}
	if len(resourcesToApply) < len(expectedResources) {
		results.WithReconciliationState(shared.DefaultRequeue.WithReason("Waiting for all the primary shards to be active before changing the master nodes"))
	}
	actualStatefulSets = upscaleResults.ActualStatefulSets

	// Once all the StatefulSets have been updated we can ensure that the former version of the transport certificates Secret is deleted.
	if err := transport.DeleteLegacyTransportCertificate(ctx, d.Client, d.ES); err != nil {
		results.WithError(err)
	}

	// Update PDB to account for new replicas.
	if err := pdb.Reconcile(ctx, d.Client, d.ES, d.OperatorParameters.OperatorNamespace, actualStatefulSets, meta); err != nil {
		return results.WithError(err)
	}

	if err := reconcilePVCOwnerRefs(ctx, d.K8sClient(), d.ES); err != nil {
		return results.WithError(err)
	}

	if err := GarbageCollectPVCs(ctx, d.K8sClient(), d.ES, actualStatefulSets, expectedResources.StatefulSets()); err != nil {
		return results.WithError(err)
	}

	if err := keystorepassword.MaybeGarbageCollectKeystorePasswordSecret(ctx, d.Client, d.ES, d.Version, resolvedConfig.PolicyConfig.ElasticsearchConfig); err != nil {
		return results.WithError(err)
	}

	// To be checked before the shutdowns of the leaving nodes are retrieved: these are not reliable until then.
	startCompleted, err := d.maybeCompleteStart(ctx, esReachable, esClient, actualStatefulSets)
	if err != nil {
		return results.WithError(err)
	}

	esState := NewMemoizingESState(ctx, esClient)
	// Phase 2: if there is any Pending or bootlooping Pod to upgrade, do it. Only the leaving Pods that are draining are
	// protected, the others may need it to recover.
	leaving, leavingErr := d.prepareLeavingNodes(ctx, esReachable, esClient, esState, reconcileState, desiredLeaving)
	// the leaving error is only returned after the forced upgrade, which must not wait for the nodes to be retrieved
	attempted, err := d.MaybeForceUpgrade(ctx, actualStatefulSets, leaving)
	if err != nil || attempted {
		// If attempted, we're in a transient state where it's safer to requeue.
		// We don't want to re-upgrade in a regular way the pods we just force-upgraded.
		// Next reconciliation will check expectations again.
		reconcileState.UpdateWithPhase(esv1.ElasticsearchApplyingChangesPhase)
		return results.WithError(err)
	}
	if leavingErr != nil {
		return results.WithError(leavingErr)
	}

	// Next operations require the Elasticsearch API to be available.
	if !esReachable {
		msg := "Elasticsearch cannot be reached yet, re-queuing"
		log.Info(msg, "namespace", d.ES.Namespace, "es_name", d.ES.Name)
		reconcileState.UpdateWithPhase(esv1.ElasticsearchApplyingChangesPhase)
		return results.WithReconciliationState(shared.DefaultRequeue.WithReason(msg))
	}

	// Remove the zen2 bootstrap annotation if bootstrap is over.
	requeue, err := zen2.RemoveZen2BootstrapAnnotation(ctx, d.Client, d.ES, esClient)
	if err != nil {
		return results.WithError(err)
	}
	if requeue {
		results.WithReconciliationState(shared.DefaultRequeue.WithReason("Initial cluster bootstrap is not complete"))
	}
	// Maybe clear zen2 voting config exclusions.
	requeue, err = zen2.ClearVotingConfigExclusions(ctx, d.ES, d.Client, esClient, actualStatefulSets)
	if err != nil {
		return results.WithError(fmt.Errorf("when clearing voting exclusions: %w", err))
	}
	if requeue {
		results.WithReconciliationState(shared.DefaultRequeue.WithReason("Cannot clear voting exclusions yet"))
	}
	// Phase 2: handle sset scale down.
	// We want to safely remove nodes from the cluster, either because the sset requires less replicas,
	// or because it should be removed entirely.
	downscaleCtx := newDownscaleContext(
		ctx,
		d.Client,
		esClient,
		resourcesState,
		reconcileState,
		d.Expectations,
		d.ES,
		leaving.nodeShutdown,
	)

	if !startCompleted && desiredLeaving.Len() > 0 {
		results.WithReconciliationState(shared.DefaultRequeue.WithReason("Waiting for all the primary shards to be active before removing nodes"))
	} else {
		downscaleRes := HandleDownscale(downscaleCtx, expectedResources.StatefulSets(), actualStatefulSets, leaving)
		results.WithResults(downscaleRes)
		if downscaleRes.HasError() {
			return results
		}
	}

	// Phase 3: handle rolling upgrades.
	rollingUpgradesRes := d.handleUpgrades(ctx, esClient, esState, expectedResources, leaving)
	results.WithResults(rollingUpgradesRes)
	if rollingUpgradesRes.HasError() {
		return results
	}

	isNodeSpecsReconciled := d.isNodeSpecsReconciled(ctx, actualStatefulSets, d.Client, results, leaving)
	// as of 7.15.2 with node shutdown we do not need transient settings anymore and in fact want to remove any left-overs.
	if esReachable && isNodeSpecsReconciled {
		if err := d.maybeRemoveTransientSettings(ctx, esClient); err != nil {
			return results.WithError(err)
		}

		if !resolvedConfig.ClientAuthenticationRequired {
			if err := certificates.DeleteClientCertResources(ctx, d.Client, &d.ES, esv1.ESNamer); err != nil {
				return results.WithError(err)
			}
		}
	}

	// Set or update an orchestration hint to let the association controller know of service account are supported.
	if isNodeSpecsReconciled {
		allNodesRunningServiceAccounts, err := esv1.AreServiceAccountsSupported(d.ES.Spec.Version)
		if err != nil {
			return results.WithError(err)
		}
		// All the nodes are now running with a reconciled node specification. Consequently, we know that all the nodes have now a symbolic
		// link in the Elasticsearch configuration directory that allows them to read the service account tokens generated by the operator.
		// Depending on the Elasticsearch version we can surface the capability of the operator to handle (or not) service account tokens.
		d.ReconcileState.UpdateOrchestrationHints(
			d.ReconcileState.OrchestrationHints().Merge(hints.OrchestrationsHints{ServiceAccounts: optional.NewBool(allNodesRunningServiceAccounts)}),
		)
	}

	return results
}

// prepareLeavingNodes creates the shutdown interface and the leavingNodes of the given desired leaving Pods used by the
// next phases. The shutdown interface is dependent on Elasticsearch version. It requires Elasticsearch to be reachable,
// and the nodes and their shutdowns to be retrieved: otherwise the returned leavingNodes have no shutdown interface, so
// that the forced upgrade relies on the shutdowns reported in the downscale status, and the error that prevented it is
// returned along with them. The leavingNodes are always returned.
func (d *Driver) prepareLeavingNodes(
	ctx context.Context,
	esReachable bool,
	esClient esclient.Client,
	esState ESState,
	reconcileState *reconcile.State,
	desiredLeaving sets.Set[string],
) (*leavingNodes, error) {
	var nodeShutdowns shutdown.Interface
	var nodeShutdownsErr error
	if esReachable {
		nodeShutdowns, nodeShutdownsErr = newShutdownInterface(ctx, d.ES, esClient, esState, reconcileState.StatusReporter)
	}
	if nodeShutdowns != nil && desiredLeaving.Len() > 0 {
		// retrieve the shutdowns up front, as the downscale does in any case: if they cannot be retrieved, the forced
		// upgrade relies on the reported ones, and the error stops the reconciliation before the downscale
		if _, err := nodeShutdowns.NodesWithShutdown(ctx, nil); err != nil {
			nodeShutdowns, nodeShutdownsErr = nil, err
		}
	}
	return newLeavingNodes(desiredLeaving, esState, nodeShutdowns, d.ES.Status.DownscaleOperation), nodeShutdownsErr
}

func (d *Driver) isNodeSpecsReconciled(ctx context.Context, actualStatefulSets es_sset.StatefulSetList, client k8s.Client, result *reconciler.Results, leaving *leavingNodes) bool {
	if isReconciled, _ := result.IsReconciled(); !isReconciled {
		return false
	}
	if satisfied, _, err := d.Expectations.Satisfied(); err != nil || !satisfied {
		return false
	}

	// all pods should have been upgraded
	pods, err := podsToRollingUpgrade(client, actualStatefulSets, leaving)
	if err != nil {
		return false
	}
	if len(pods) > 0 {
		ulog.FromContext(ctx).V(1).Info("Statefulset not reconciled", "reason", "pod not upgraded")
		return false
	}

	return true
}
