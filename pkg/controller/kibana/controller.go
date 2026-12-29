// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package kibana

import (
	"context"
	"reflect"
	"sync/atomic"

	"github.com/pkg/errors"
	"go.elastic.co/apm/v2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	toolsevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kbv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/events"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/finalizer"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/keystore"
	commonlicense "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/license"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/operator"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	commonstackmon "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/stackmon"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/tracing"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	kblabel "github.com/elastic/cloud-on-k8s/v3/pkg/controller/kibana/label"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
)

const (
	controllerName           = "kibana-controller"
	configHashAnnotationName = "kibana.k8s.elastic.co/config-hash"
	replicasAnnotationName   = "kibana.k8s.elastic.co/prev-replicas"
)

// Add creates a new Kibana Controller and adds it to the Manager with default RBAC. The Manager will set fields on the Controller
// and Start it when the Manager is Started.
func Add(mgr manager.Manager, params operator.Parameters) error {
	reconciler := newReconciler(mgr, params)
	c, err := common.NewNamespacedController(
		mgr, controllerName, reconciler, params,
		watches.ReconcileObjectsInNamespace(
			mgr.GetCache(),
			func() client.ObjectList { return &kbv1.KibanaList{} },
		),
	)
	if err != nil {
		return err
	}
	return addWatches(mgr, c, reconciler)
}

// newReconciler returns a new reconcile.Reconciler
func newReconciler(mgr manager.Manager, params operator.Parameters) *ReconcileKibana {
	return &ReconcileKibana{
		Client:         mgr.GetClient(),
		recorder:       mgr.GetEventRecorder(controllerName),
		dynamicWatches: watches.NewDynamicWatches(controllerName),
		params:         params,
		licenseChecker: commonlicense.NewLicenseChecker(mgr.GetClient(), params.OperatorNamespace),
	}
}

func addWatches(mgr manager.Manager, c controller.Controller, r *ReconcileKibana) error {
	m := r.params.NamespaceMatcher
	// Watch for changes to Kibana
	if err := c.Watch(watches.NamespacedKind(m, mgr.GetCache(), &kbv1.Kibana{}, &handler.TypedEnqueueRequestForObject[*kbv1.Kibana]{})); err != nil {
		return err
	}

	// Watch deployments
	if err := c.Watch(watches.NamespacedKind(m, mgr.GetCache(), &appsv1.Deployment{}, handler.TypedEnqueueRequestForOwner[*appsv1.Deployment](
		mgr.GetScheme(), mgr.GetRESTMapper(),
		&kbv1.Kibana{}, handler.OnlyControllerOwner(),
	))); err != nil {
		return err
	}

	// Watch Pods, to ensure `status.version` and version upgrades are correctly reconciled on any change.
	// Watching Deployments only may lead to missing some events.
	if err := watches.WatchPods(mgr, c, m, kblabel.KibanaNameLabelName); err != nil {
		return err
	}

	// Watch services
	if err := c.Watch(watches.NamespacedKind(m, mgr.GetCache(), &corev1.Service{}, handler.TypedEnqueueRequestForOwner[*corev1.Service](
		mgr.GetScheme(), mgr.GetRESTMapper(),
		&kbv1.Kibana{}, handler.OnlyControllerOwner(),
	))); err != nil {
		return err
	}
	// Watch owned and soft-owned secrets
	if err := c.Watch(watches.NamespacedKind(m, mgr.GetCache(), &corev1.Secret{}, handler.TypedEnqueueRequestForOwner[*corev1.Secret](
		mgr.GetScheme(), mgr.GetRESTMapper(),
		&kbv1.Kibana{}, handler.OnlyControllerOwner(),
	))); err != nil {
		return err
	}
	if err := watches.WatchSoftOwnedSecrets(mgr, c, m, kbv1.Kind); err != nil {
		return err
	}

	// Watch configmaps
	if err := c.Watch(watches.NamespacedKind(m, mgr.GetCache(), &corev1.ConfigMap{}, handler.TypedEnqueueRequestForOwner[*corev1.ConfigMap](
		mgr.GetScheme(), mgr.GetRESTMapper(),
		&kbv1.Kibana{}, handler.OnlyControllerOwner(),
	))); err != nil {
		return err
	}

	// dynamically watch referenced secrets to connect to Elasticsearch
	if err := c.Watch(watches.NamespacedKind(m, mgr.GetCache(), &corev1.Secret{}, r.dynamicWatches.Secrets)); err != nil {
		return err
	}
	// Watch ConfigMaps referenced dynamically (additional HTTP certificate authorities)
	return c.Watch(watches.NamespacedKind(m, mgr.GetCache(), &corev1.ConfigMap{}, r.dynamicWatches.ConfigMaps))
}

var _ reconcile.Reconciler = (*ReconcileKibana)(nil)

// ReconcileKibana reconciles a Kibana object
type ReconcileKibana struct {
	k8s.Client
	recorder toolsevents.EventRecorder

	dynamicWatches watches.DynamicWatches

	params operator.Parameters

	licenseChecker commonlicense.Checker

	// iteration is the number of times this controller has run its Reconcile method
	iteration uint64
}

// Reconcile reads that state of the cluster for a Kibana object and makes changes based on the state read and what is
// in the Kibana.Spec
func (r *ReconcileKibana) Reconcile(ctx context.Context, request reconcile.Request) (reconcile.Result, error) {
	ctx = common.NewReconciliationContext(ctx, &r.iteration, r.params.Tracer, controllerName, "kibana_name", request)
	defer common.LogReconciliationRun(ulog.FromContext(ctx))()
	defer tracing.EndContextTransaction(ctx)

	// retrieve the kibana object
	var kb kbv1.Kibana
	err := r.Client.Get(ctx, request.NamespacedName, &kb)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return reconcile.Result{}, r.onDelete(ctx,
				types.NamespacedName{
					Namespace: request.Namespace,
					Name:      request.Name,
				})
		}
		return reconcile.Result{}, tracing.CaptureError(ctx, err)
	}

	if common.IsUnmanaged(ctx, &kb) {
		ulog.FromContext(ctx).Info("Object is currently not managed by this controller. Skipping reconciliation", "namespace", kb.Namespace, "kibana_name", kb.Name)
		return reconcile.Result{}, nil
	}

	// Remove any previous Finalizers
	if err := finalizer.RemoveAll(ctx, r.Client, &kb); err != nil {
		return reconcile.Result{}, tracing.CaptureError(ctx, err)
	}

	// Kibana will be deleted nothing to do other than remove the watches
	if kb.IsMarkedForDeletion() {
		return reconcile.Result{}, r.onDelete(ctx, k8s.ExtractNamespacedName(&kb))
	}

	// main reconciliation logic
	return r.doReconcile(ctx, request, &kb)
}

func (r *ReconcileKibana) doReconcile(ctx context.Context, request reconcile.Request, kb *kbv1.Kibana) (result reconcile.Result, err error) {
	state := NewState(request, kb)
	log := ulog.FromContext(ctx)
	// defer the updating of status to ensure that the status is updated regardless of the outcome of the reconciliation.
	// note that this deferred function is modifying the return values, which are named return values, which allows this
	// to function properly.
	defer func() {
		statusErr := r.updateStatus(ctx, state)
		if statusErr != nil && apierrors.IsConflict(statusErr) {
			log.V(1).Info("Conflict while updating status", "namespace", kb.Namespace, "kibana_name", kb.Name)
			result = reconcile.Result{RequeueAfter: reconciler.DefaultRequeue}
		} else if statusErr != nil {
			finalError := statusErr
			if err != nil {
				finalError = errors.Wrapf(err, "while updating status: %s", statusErr)
			}
			log.Error(finalError, "Error while updating status", "namespace", kb.Namespace, "kibana_name", kb.Name)
			err = finalError
		}
	}()

	// Run validation in case the webhook is disabled
	if err = r.validate(ctx, kb); err != nil {
		return result, err
	}

	var admitted bool
	admitted, err = r.gateBackgroundTasksOnLicense(ctx, kb)
	if err != nil {
		// fail closed
		return reconcile.Result{}, tracing.CaptureError(ctx, err)
	}
	if !admitted {
		// nothing was applied: do not report the current generation as observed
		state.Kibana.Status.ObservedGeneration = state.originalKibana.Status.ObservedGeneration
		// no watch on license changes: requeue with a long delay
		return reconcile.Result{RequeueAfter: common.DefaultRequeueInterval}, nil
	}

	var driver *driver
	driver, err = newDriver(r, r.dynamicWatches, r.recorder, kb, r.params.IPFamily)
	if err != nil {
		return reconcile.Result{}, tracing.CaptureError(ctx, err)
	}

	results := driver.Reconcile(ctx, &state, kb, r.params)

	result, err = results.WithError(err).Aggregate()
	k8s.MaybeEmitErrorEventf(r.recorder, err, kb, events.EventReconciliationError, events.EventActionReconciliation, "Reconciliation error: %v", err)
	return result, err
}

// gateBackgroundTasksOnLicense gates spec.backgroundTasks behind an Enterprise license and reports whether the
// Kibana is admitted to reconciliation. It is independent of the validating webhook, which may be disabled. Whether
// background tasks were already enabled is read from the cluster state: the background tasks Deployment of this
// Kibana exists.
//   - already enabled: a warning is logged, a warning event is emitted and the Kibana is admitted, so the existing
//     pools keep being managed.
//   - being enabled for the first time, or the Kibana is new: an error is logged, a warning event is emitted and
//     the Kibana is not admitted. The caller requeues to check the license again later.
//
// A license check or lookup error is returned as is so that the caller fails closed.
func (r *ReconcileKibana) gateBackgroundTasksOnLicense(ctx context.Context, kb *kbv1.Kibana) (admitted bool, err error) {
	state, err := backgroundTasksStateOf(ctx, r.Client, kb, r.licenseChecker)
	if err != nil {
		return false, err
	}
	log := ulog.FromContext(ctx)
	switch state {
	case backgroundTasksAlreadyEnabledUnlicensed:
		log.Info(backgroundTasksLicenseRejectMsg, "namespace", kb.Namespace, "kibana_name", kb.Name)
		k8s.EmitEvent(r.recorder, kb, corev1.EventTypeWarning, events.EventReasonInvalidLicense, events.EventActionLicenseCheck, backgroundTasksLicenseRejectMsg)
		return true, nil
	case backgroundTasksNewlyEnabledUnlicensed:
		const msg = backgroundTasksLicenseRejectMsg + ". Enterprise features are disabled, skipping reconciliation"
		log.Error(errors.New(msg), msg, "namespace", kb.Namespace, "kibana_name", kb.Name)
		k8s.EmitEvent(r.recorder, kb, corev1.EventTypeWarning, events.EventReconciliationError, events.EventActionLicenseCheck, msg)
		return false, nil
	default:
		return true, nil
	}
}

func (r *ReconcileKibana) validate(ctx context.Context, kb *kbv1.Kibana) error {
	span, vctx := apm.StartSpan(ctx, "validate", tracing.SpanTypeApp)
	defer span.End()

	warnings, err := kbv1.Validate(kb, nil)
	if err != nil {
		ulog.FromContext(ctx).Error(err, "Validation failed")
		k8s.MaybeEmitErrorEvent(r.recorder, err, kb, events.EventReasonValidation, events.EventActionValidation, err.Error())
		return tracing.CaptureError(vctx, err)
	}
	for _, warning := range warnings {
		k8s.EmitEvent(r.recorder, kb, corev1.EventTypeWarning, events.EventReasonValidation, events.EventActionValidation, warning)
	}

	return nil
}

func (r *ReconcileKibana) updateStatus(ctx context.Context, state State) error {
	span, _ := apm.StartSpan(ctx, "update_status", tracing.SpanTypeApp)
	defer span.End()

	current := state.originalKibana
	if reflect.DeepEqual(current.Status, state.Kibana.Status) {
		return nil
	}
	if state.Kibana.Status.DeploymentStatus.IsDegraded(current.Status.DeploymentStatus) {
		k8s.EmitEvent(r.recorder, current, corev1.EventTypeWarning, events.EventReasonUnhealthy, events.EventActionStatusUpdate, "Kibana health degraded")
	}
	ulog.FromContext(ctx).V(1).Info(
		"Updating status",
		"iteration", atomic.LoadUint64(&r.iteration),
		"namespace", state.Kibana.Namespace,
		"kibana_name", state.Kibana.Name,
		"status", state.Kibana.Status,
	)
	return common.UpdateStatus(ctx, r.Client, state.Kibana)
}

// OnNamespaceOutOfScope releases all controller-local state associated with the given Kibana
// resource when its namespace no longer matches the operator's namespace selector.
func (r *ReconcileKibana) OnNamespaceOutOfScope(obj types.NamespacedName) {
	r.dynamicWatches.Secrets.RemoveHandlerForKey(keystore.SecureSettingsWatchName(obj))
	certificates.RemoveHTTPCertWatches(r.dynamicWatches, kbv1.KBNamer, obj)
	commonstackmon.RemoveUserConfigWatches(r.dynamicWatches, obj)
}

func (r *ReconcileKibana) onDelete(ctx context.Context, obj types.NamespacedName) error {
	r.OnNamespaceOutOfScope(obj)
	return reconciler.GarbageCollectSoftOwnedSecrets(ctx, r.Client, obj, kbv1.Kind)
}

// State holds the accumulated state during the reconcile loop including the response and a pointer to a Kibana
// resource for status updates.
type State struct {
	Kibana  *kbv1.Kibana
	Request reconcile.Request

	originalKibana *kbv1.Kibana
}

// NewState creates a new reconcile state based on the given request and Kibana resource with the resource
// state reset to empty.
func NewState(request reconcile.Request, kb *kbv1.Kibana) State {
	newState := State{Request: request, Kibana: kb, originalKibana: kb.DeepCopy()}
	newState.Kibana.Status.ObservedGeneration = kb.Generation
	return newState
}
