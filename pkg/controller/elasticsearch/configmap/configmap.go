// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package configmap

import (
	"context"
	"reflect"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/maps"

	"go.elastic.co/apm/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/tracing"
	esclient "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/client"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/initcontainer"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/nodespec"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/services"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/shutdown"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
)

// ReconcileScriptsConfigMap reconciles a configmap containing scripts and related configuration used by
// init containers and readiness probe. The scripts ConfigMap content feeds into the pod-template config
// hash, so any change to the rendered scripts (including label ordering) will trigger a rolling restart.
func ReconcileScriptsConfigMap(ctx context.Context, c k8s.Client, es esv1.Elasticsearch, meta metadata.Metadata) error {
	span, ctx := apm.StartSpan(ctx, "reconcile_scripts", tracing.SpanTypeApp)
	defer span.End()

	fsScript, err := initcontainer.RenderPrepareFsScript(es.DownwardNodeLabels(), es.HasPlugins())
	if err != nil {
		return err
	}

	preStopScript, err := nodespec.RenderPreStopHookScript(services.InternalServiceURL(es))
	if err != nil {
		return err
	}

	// a malformed annotation is admitted with a warning by the webhook: ignore it here, like the operator-driven restarts do.
	// This runs on every reconcile, so only log at debug level.
	allocationDelay := shutdown.AllocationDelayFromAnnotations(es.Annotations, ulog.FromContext(ctx).V(1))
	allocationDelayValue := ""
	if allocationDelay != nil {
		allocationDelayValue = esclient.FormatTimeValue(*allocationDelay)
	}

	// merge into a copy of meta: the caller reuses meta.Labels for other resources (eg. the StatefulSets),
	// which must not inherit the watched label
	cmMeta := meta.CloneWithLabel(commonv1.RestrictWatchedResourcesLabelName, commonv1.RestrictWatchedResourcesLabelValue)

	nsn := types.NamespacedName{Name: esv1.ScriptsConfigMap(es.Name), Namespace: es.Namespace}
	scriptsConfigMap := corev1.ConfigMap{
		Name:        nsn.Name,
		Namespace:   nsn.Namespace,
		Labels:      cmMeta.Labels,
		Annotations: cmMeta.Annotations,
		Data: map[string]string{
			nodespec.LegacyReadinessProbeScriptConfigKey: nodespec.LegacyReadinessProbeScript,
			nodespec.ReadinessPortProbeScriptConfigKey:   nodespec.ReadinessPortProbeScript,
			nodespec.PreStopHookScriptConfigKey:          preStopScript,
			nodespec.PreStopAllocationDelayConfigKey:     allocationDelayValue,
			initcontainer.PrepareFsScriptConfigKey:       fsScript,
			initcontainer.SuspendScriptConfigKey:         initcontainer.SuspendScript,
			initcontainer.SuspendedHostsFile:             initcontainer.RenderSuspendConfiguration(es),
		},
	}

	return reconcileConfigMap(ctx, c, es, scriptsConfigMap)
}

// ReconcileConfigMap checks for an existing config map and updates it or creates one if it does not exist.
func reconcileConfigMap(
	ctx context.Context,
	c k8s.Client,
	es esv1.Elasticsearch,
	expected corev1.ConfigMap,
) error {
	reconciled := &corev1.ConfigMap{}
	return reconciler.ReconcileResource(
		reconciler.Params{
			Context:    ctx,
			Client:     c,
			Owner:      &es,
			Expected:   &expected,
			Reconciled: reconciled,
			NeedsUpdate: func() bool {
				return !maps.IsSubset(expected.Labels, reconciled.Labels) ||
					!maps.IsSubset(expected.Annotations, reconciled.Annotations) ||
					!reflect.DeepEqual(expected.Data, reconciled.Data)
			},
			UpdateReconciled: func() {
				reconciled.Labels = maps.Merge(reconciled.Labels, expected.Labels)
				reconciled.Annotations = maps.Merge(reconciled.Annotations, expected.Annotations)
				reconciled.Data = expected.Data
			},
		},
	)
}
