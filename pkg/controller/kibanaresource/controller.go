// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package kibanaresource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	kbv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1"
	kbv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1alpha1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/hash"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/operator"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
)

const (
	controllerName    = "kibanaresource-controller"
	cleanupFinalizer  = "finalizer.kibana.k8s.elastic.co/resource-cleanup"
	notReadyRequeue   = 15 * time.Second
)

// Add registers the KibanaResource controller with the manager.
func Add(mgr manager.Manager, params operator.Parameters) error {
	r := &Reconciler{
		Client:         mgr.GetClient(),
		ClientProvider: NewHTTPKibanaClient,
	}
	c, err := common.NewNamespacedController(mgr, controllerName, r, params, nil)
	if err != nil {
		return err
	}
	m := params.NamespaceMatcher
	if err := c.Watch(watches.NamespacedKind(
		m,
		mgr.GetCache(),
		&kbv1alpha1.KibanaResource{},
		&handler.TypedEnqueueRequestForObject[*kbv1alpha1.KibanaResource]{},
	)); err != nil {
		return err
	}
	return c.Watch(watches.NamespacedKind(
		m,
		mgr.GetCache(),
		&corev1.ConfigMap{},
		enqueueForConfigMap(r.Client),
	))
}

// Reconciler reconciles KibanaResource CRs against Kibana's stateless ResourceKind HTTP API.
// ECK remains completely schema-agnostic: spec.body / ConfigMap content is forwarded opaquely.
type Reconciler struct {
	Client         k8s.Client
	ClientProvider ClientProvider
}

// OnNamespaceOutOfScope satisfies common.NamespacedReconciler (no controller-local state to release).
func (r *Reconciler) OnNamespaceOutOfScope(_ types.NamespacedName) {}

// Reconcile converges a single KibanaResource CR.
func (r *Reconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	log := ulog.FromContext(ctx)

	var res kbv1alpha1.KibanaResource
	if err := r.Client.Get(ctx, req.NamespacedName, &res); err != nil {
		if apierrors.IsNotFound(err) {
			return reconcile.Result{}, nil
		}
		return reconcile.Result{}, err
	}

	// 1. Handle deletion via Kubernetes finalizer (no in-Kibana ledger needed for pruning).
	if !res.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, &res)
	}

	// 2. Ensure cleanup finalizer is present before applying.
	if !controllerutil.ContainsFinalizer(&res, cleanupFinalizer) {
		controllerutil.AddFinalizer(&res, cleanupFinalizer)
		if err := r.Client.Update(ctx, &res); err != nil {
			return reconcile.Result{}, err
		}
	}

	// 3. Resolve target Kibana and wait until it is healthy.
	kb, ready, err := r.getReadyKibana(ctx, &res)
	if err != nil {
		return r.recordFailure(ctx, &res, "KibanaLookupFailed", err.Error(), true)
	}
	if !ready {
		log.Info("Target Kibana is not ready yet, requeuing", "kibana", kb.Name)
		return r.recordPending(ctx, &res, "KibanaNotReady", "Waiting for target Kibana instance to become green")
	}

	// 4. Resolve opaque JSON body (inline spec.body or spec.configMapRef).
	rawBody, err := r.resolveBody(ctx, &res)
	if err != nil {
		return r.recordFailure(ctx, &res, "InvalidSpec", err.Error(), false)
	}

	managed := true
	if res.Spec.Managed != nil {
		managed = *res.Spec.Managed
	}

	payload := ApplyRequest{
		Spaces:  res.Spec.Spaces,
		Managed: managed,
		Body:    rawBody,
	}
	desiredHash := hash.HashObject(struct {
		Kind    string
		ID      string
		Payload ApplyRequest
	}{res.Spec.Kind, res.Spec.ID, payload})

	// 5. Skip no-op applies when hash matches (unless a periodic resync is requested).
	if res.Status.Phase == kbv1alpha1.KibanaResourcePhaseApplied && res.Status.AppliedHash == desiredHash {
		if res.Spec.ResyncPeriod == nil || res.Spec.ResyncPeriod.Duration <= 0 {
			return reconcile.Result{}, nil
		}
		return reconcile.Result{RequeueAfter: res.Spec.ResyncPeriod.Duration}, nil
	}

	// 6. Push opaque payload to Kibana's stateless PUT /internal/resources/{kind}/{id}.
	kbClient, err := r.ClientProvider(ctx, r.Client, kb, res.Spec.AuthSecretRef, res.Namespace)
	if err != nil {
		return r.recordFailure(ctx, &res, "ClientInitFailed", err.Error(), true)
	}

	if err := kbClient.Apply(ctx, res.Spec.Kind, res.Spec.ID, payload); err != nil {
		var apiErr *APIError
		requeue := !errors.As(err, &apiErr) || !apiErr.IsPermanent()
		return r.recordFailure(ctx, &res, "ApplyFailed", err.Error(), requeue)
	}

	// 7. Record applied state in CRD status.
	res.Status.ObservedGeneration = res.Generation
	res.Status.AppliedHash = desiredHash
	res.Status.Phase = kbv1alpha1.KibanaResourcePhaseApplied
	meta.SetStatusCondition(&res.Status.Conditions, metav1.Condition{
		Type:               kbv1alpha1.ConditionTypeApplied,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: res.Generation,
		Reason:             "Applied",
		Message:            fmt.Sprintf("Applied %s %q to Kibana %s/%s", res.Spec.Kind, res.Spec.ID, kb.Namespace, kb.Name),
	})
	if err := r.Client.Status().Update(ctx, &res); err != nil {
		return reconcile.Result{}, err
	}

	if res.Spec.ResyncPeriod != nil && res.Spec.ResyncPeriod.Duration > 0 {
		return reconcile.Result{RequeueAfter: res.Spec.ResyncPeriod.Duration}, nil
	}
	return reconcile.Result{}, nil
}

func (r *Reconciler) reconcileDelete(ctx context.Context, res *kbv1alpha1.KibanaResource) (reconcile.Result, error) {
	if !controllerutil.ContainsFinalizer(res, cleanupFinalizer) {
		return reconcile.Result{}, nil
	}

	kb, _, err := r.getReadyKibana(ctx, res)
	if err == nil {
		kbClient, clientErr := r.ClientProvider(ctx, r.Client, kb, res.Spec.AuthSecretRef, res.Namespace)
		if clientErr != nil {
			return reconcile.Result{}, clientErr
		}
		if delErr := kbClient.Delete(ctx, res.Spec.Kind, res.Spec.ID, res.Spec.Spaces); delErr != nil {
			var apiErr *APIError
			if !errors.As(delErr, &apiErr) || !apiErr.IsPermanent() {
				return reconcile.Result{}, delErr
			}
			// Permanent 4xx (e.g. kind does not allow deletion, such as "space"): log and proceed with finalizer removal.
			ulog.FromContext(ctx).Info("Kibana declined delete; removing finalizer anyway", "kind", res.Spec.Kind, "id", res.Spec.ID, "error", delErr.Error())
		}
	} else if !apierrors.IsNotFound(err) {
		return reconcile.Result{}, err
	}

	controllerutil.RemoveFinalizer(res, cleanupFinalizer)
	return reconcile.Result{}, r.Client.Update(ctx, res)
}

func (r *Reconciler) getReadyKibana(ctx context.Context, res *kbv1alpha1.KibanaResource) (kbv1.Kibana, bool, error) {
	ns := res.Spec.KibanaRef.Namespace
	if ns == "" {
		ns = res.Namespace
	}
	var kb kbv1.Kibana
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: res.Spec.KibanaRef.Name}, &kb); err != nil {
		return kb, false, err
	}
	return kb, kb.Status.Health == commonv1.GreenHealth, nil
}

func (r *Reconciler) resolveBody(ctx context.Context, res *kbv1alpha1.KibanaResource) (json.RawMessage, error) {
	hasBody := res.Spec.Body != nil && len(res.Spec.Body.Raw) > 0
	hasCM := res.Spec.ConfigMapRef != nil
	if hasBody == hasCM {
		return nil, errors.New("exactly one of spec.body or spec.configMapRef must be set")
	}
	if hasBody {
		if !json.Valid(res.Spec.Body.Raw) {
			return nil, errors.New("spec.body must contain valid JSON")
		}
		return json.RawMessage(res.Spec.Body.Raw), nil
	}

	var cm corev1.ConfigMap
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: res.Namespace, Name: res.Spec.ConfigMapRef.Name}, &cm); err != nil {
		return nil, fmt.Errorf("failed to read configMapRef %s/%s: %w", res.Namespace, res.Spec.ConfigMapRef.Name, err)
	}
	raw, ok := cm.Data[res.Spec.ConfigMapRef.Key]
	if !ok {
		return nil, fmt.Errorf("key %q not found in ConfigMap %s/%s", res.Spec.ConfigMapRef.Key, res.Namespace, res.Spec.ConfigMapRef.Name)
	}
	if !json.Valid([]byte(raw)) {
		return nil, fmt.Errorf("key %q in ConfigMap %s/%s does not contain valid JSON", res.Spec.ConfigMapRef.Key, res.Namespace, res.Spec.ConfigMapRef.Name)
	}
	return json.RawMessage(raw), nil
}

func (r *Reconciler) recordPending(ctx context.Context, res *kbv1alpha1.KibanaResource, reason, msg string) (reconcile.Result, error) {
	res.Status.ObservedGeneration = res.Generation
	res.Status.Phase = kbv1alpha1.KibanaResourcePhasePending
	meta.SetStatusCondition(&res.Status.Conditions, metav1.Condition{
		Type:               kbv1alpha1.ConditionTypeApplied,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: res.Generation,
		Reason:             reason,
		Message:            msg,
	})
	if err := r.Client.Status().Update(ctx, res); err != nil {
		return reconcile.Result{}, err
	}
	return reconcile.Result{RequeueAfter: notReadyRequeue}, nil
}

func (r *Reconciler) recordFailure(ctx context.Context, res *kbv1alpha1.KibanaResource, reason, msg string, requeue bool) (reconcile.Result, error) {
	res.Status.ObservedGeneration = res.Generation
	res.Status.Phase = kbv1alpha1.KibanaResourcePhaseFailed
	meta.SetStatusCondition(&res.Status.Conditions, metav1.Condition{
		Type:               kbv1alpha1.ConditionTypeApplied,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: res.Generation,
		Reason:             reason,
		Message:            msg,
	})
	if err := r.Client.Status().Update(ctx, res); err != nil {
		return reconcile.Result{}, err
	}
	if requeue {
		return reconcile.Result{}, errors.New(msg)
	}
	return reconcile.Result{}, nil
}

func enqueueForConfigMap(c k8s.Client) handler.TypedEventHandler[*corev1.ConfigMap, reconcile.Request] {
	return handler.TypedEnqueueRequestsFromMapFunc(func(ctx context.Context, cm *corev1.ConfigMap) []reconcile.Request {
		var list kbv1alpha1.KibanaResourceList
		if err := c.List(ctx, &list, client.InNamespace(cm.Namespace)); err != nil {
			return nil
		}
		var reqs []reconcile.Request
		for i := range list.Items {
			item := &list.Items[i]
			if item.Spec.ConfigMapRef != nil && item.Spec.ConfigMapRef.Name == cm.Name {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: item.Namespace, Name: item.Name}})
			}
		}
		return reqs
	})
}
