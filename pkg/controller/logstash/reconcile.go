// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package logstash

import (
	"context"
	"fmt"
	"reflect"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/pkg/errors"

	logstashv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/logstash/v1alpha1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/statefulset"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/tracing"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/logstash/labels"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/logstash/sset"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/logstash/volume"

	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
)

func reconcileStatefulSet(params Params, podTemplate corev1.PodTemplateSpec) (*reconciler.Results, logstashv1alpha1.LogstashStatus) {
	defer tracing.Span(&params.Context)()
	results := reconciler.NewResult(params.Context)

	ok, _, err := params.expectationsSatisfied(params.Context)
	if err != nil {
		return results.WithError(err), params.Status
	}

	if !ok {
		return results.WithRequeue(), params.Status
	}

	expected := sset.New(sset.Params{
		Name:                 logstashv1alpha1.Name(params.Logstash.Name),
		Namespace:            params.Logstash.Namespace,
		ServiceName:          logstashv1alpha1.APIServiceName(params.Logstash.Name),
		Selector:             params.Logstash.GetIdentityLabels(),
		Meta:                 params.Meta,
		PodTemplateSpec:      podTemplate,
		Replicas:             params.Logstash.Spec.Count,
		RevisionHistoryLimit: params.Logstash.Spec.RevisionHistoryLimit,
		UpdateStrategy:       params.Logstash.Spec.UpdateStrategy,
		VolumeClaimTemplates: params.Logstash.Spec.VolumeClaimTemplates,
	})

	// actualStatefulSet is preemptively fetched as it is needed whether orchestration is paused or not, and needs to
	// maintain the appropriate scope to be available where needed. This removes duplicate code.
	actualStatefulSet, err := retrieveActualStatefulSet(params.Client, params.Logstash)
	notFound := apierrors.IsNotFound(err)
	if err != nil && !notFound {
		return results.WithError(err), params.Status
	}

	if !notFound {
		// volumeClaimTemplates are immutable and order-sensitive: keep the existing order when the set of claims is unchanged.
		expected.Spec.VolumeClaimTemplates = orderClaimsLike(expected.Spec.VolumeClaimTemplates, actualStatefulSet.Spec.VolumeClaimTemplates)
	}

	// Volume expansion is skipped while paused: spec changes (including PVC resizes) are held
	// until orchestration resumes.
	if !common.IsOrchestrationPaused(&params.Logstash) {
		recreations, err := volume.RecreateStatefulSets(params.Context, params.Client, params.Logstash)
		switch {
		case apierrors.IsConflict(err):
			ulog.FromContext(params.Context).V(1).Info("Conflict while recreating stateful set, requeueing", "message", err)
			return results.WithRequeue(), params.Status
		case err != nil:
			return results.WithError(fmt.Errorf("StatefulSet recreation: %w", err)), params.Status
		case recreations > 0:
			// Statefulset is in the process of being recreated to handle PVC expansion:
			// it is safer to requeue until the re-creation is done.
			// Otherwise, some operation could be performed with wrong assumptions:
			// the sset doesn't exist (was just deleted), but the Pods do actually exist.
			ulog.FromContext(params.Context).V(1).Info("StatefulSets recreation in progress, re-queueing after 30 seconds.", "namespace", params.Logstash.Namespace, "ls_name", params.Logstash.Name,
				"status", params.Status)
			return results.WithRequeue(30 * time.Second), params.Status
		case !notFound:
			recreateSset, err := volume.HandleVolumeExpansion(params.Context, params.Client, params.Logstash, expected, actualStatefulSet, true)
			if err != nil {
				return results.WithError(err), params.Status
			}
			if recreateSset {
				return results.WithRequeue(), params.Status
			}
		}
	}

	// When paused, wait for the StatefulSet to converge before computing pending changes.
	// A hash computed against a partially-updated sset would be unreliable.
	if common.IsOrchestrationPaused(&params.Logstash) && !notFound && !statefulset.IsSteady(actualStatefulSet) {
		common.ReportPausedWaitingCondition(&params.Logstash)
		params.Status.Conditions = params.Logstash.Status.Conditions
		return results.WithRequeue(), params.Status
	}

	if err := controllerutil.SetControllerReference(&params.Logstash, &expected, scheme.Scheme); err != nil {
		return results.WithError(err), params.Status
	}

	reconciled, err := common.ReconcilePauseAware(
		params.Context, params.Client, params.Recorder(),
		expected, &params.Logstash,
		func(ctx context.Context, c k8s.Client, expected appsv1.StatefulSet, _ client.Object) (appsv1.StatefulSet, error) {
			return sset.Reconcile(ctx, c, expected, params.Logstash, params.Expectations)
		},
	)
	if err != nil {
		return results.WithError(err), params.Status
	}

	// ReconcilePauseAware writes OrchestrationPaused conditions to params.Logstash; sync into
	// params.Status so common.UpdateStatus persists them.
	params.Status.Conditions = params.Logstash.Status.Conditions

	var status logstashv1alpha1.LogstashStatus
	if status, err = calculateStatus(&params, reconciled); err != nil {
		results.WithError(errors.Wrap(err, "while calculating status"))
	}
	return results, status
}

// calculateStatus will calculate a new status from the state of the pods within the k8s cluster
// and will return any error encountered.
func calculateStatus(params *Params, sset appsv1.StatefulSet) (logstashv1alpha1.LogstashStatus, error) {
	logstash := params.Logstash
	status := params.Status
	pods, err := k8s.PodsMatchingLabels(params.Client, logstash.Namespace, map[string]string{labels.NameLabelName: logstash.Name})
	if err != nil {
		return status, err
	}

	if sset.Spec.Selector != nil {
		selector, err := metav1.LabelSelectorAsSelector(sset.Spec.Selector)
		if err != nil {
			return logstashv1alpha1.LogstashStatus{}, err
		}
		status.Selector = selector.String()
	}
	status.Version = common.LowestVersionFromPods(params.Context, status.Version, pods, VersionLabelName)
	status.AvailableNodes = sset.Status.ReadyReplicas
	status.ExpectedNodes = sset.Status.Replicas

	health, err := CalculateHealth(logstash.GetAssociations(), status.AvailableNodes, status.ExpectedNodes)
	if err != nil {
		return status, err
	}
	status.Health = health

	return status, nil
}

// updateStatus will update the Elastic Logstash's status within the k8s cluster, using the given Elastic Logstash and status.
func updateStatus(ctx context.Context, logstash logstashv1alpha1.Logstash, client client.Client, status logstashv1alpha1.LogstashStatus) error {
	if reflect.DeepEqual(logstash.Status, status) {
		return nil
	}
	logstash.Status = status
	return common.UpdateStatus(ctx, client, &logstash)
}

// retrieveActualStatefulSet returns the StatefulSet for the given ls cluster.
func retrieveActualStatefulSet(c k8s.Client, ls logstashv1alpha1.Logstash) (appsv1.StatefulSet, error) {
	var sset appsv1.StatefulSet
	err := c.Get(context.Background(), types.NamespacedName{Name: logstashv1alpha1.Name(ls.Name), Namespace: ls.Namespace}, &sset)
	if err != nil {
		return appsv1.StatefulSet{}, err
	}

	return sset, nil
}

// orderClaimsLike returns the expected claims in the order of the actual claims, provided both contain the same claim names.
// Otherwise the expected claims are returned unchanged.
func orderClaimsLike(expected, actual []corev1.PersistentVolumeClaim) []corev1.PersistentVolumeClaim {
	if len(expected) != len(actual) {
		return expected
	}
	byName := make(map[string]corev1.PersistentVolumeClaim, len(expected))
	for _, c := range expected {
		byName[c.Name] = c
	}
	if len(byName) != len(expected) {
		return expected
	}
	ordered := make([]corev1.PersistentVolumeClaim, 0, len(actual))
	for _, a := range actual {
		c, ok := byName[a.Name]
		if !ok {
			return expected
		}
		ordered = append(ordered, c)
	}
	return ordered
}
