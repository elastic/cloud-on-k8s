// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package volume

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	toolsevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/events"
	sset "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/statefulset"
	volumevalidations "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/volume/validations"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
)

// HandleVolumeExpansion works around the immutability of VolumeClaimTemplates in StatefulSets by:
// 1. updating storage requests in PVCs whose storage class supports volume expansion
// 2. scheduling the StatefulSet for recreation with the new storage spec
// It returns a boolean indicating whether the StatefulSet needs to be recreated.
// Note that some storage drivers also require Pods to be deleted/recreated for the filesystem to be resized
// (as opposed to a hot resize while the Pod is running). This is left to the responsibility of the user.
// This should be handled differently once supported by the StatefulSet controller: https://github.com/kubernetes/kubernetes/issues/68737.
func HandleVolumeExpansion(
	ctx context.Context,
	k8sClient k8s.Client,
	owner client.Object,
	ownership StatefulSetOwnership,
	expectedSset appsv1.StatefulSet,
	actualSset appsv1.StatefulSet,
	validateStorageClass bool,
) (bool, error) {
	// ensure there are no incompatible storage size modification
	if err := volumevalidations.ValidateClaimsStorageUpdate(
		ctx,
		k8sClient,
		actualSset.Spec.VolumeClaimTemplates,
		expectedSset.Spec.VolumeClaimTemplates,
		validateStorageClass); err != nil {
		return false, err
	}

	// resize all PVCs that can be resized
	err := resizePVCs(ctx, k8sClient, owner, expectedSset, actualSset)
	if err != nil {
		return false, err
	}

	// schedule the StatefulSet for recreation if needed
	if needsRecreate(expectedSset, actualSset) {
		// only a StatefulSet controlled by the owner is recreated: adopt it first, annotate at the next reconciliation
		if !metav1.IsControlledBy(&actualSset, owner) {
			return true, adoptStatefulSet(ctx, k8sClient, owner, actualSset)
		}
		return true, annotateForRecreation(ctx, k8sClient, owner, ownership, actualSset, expectedSset.Spec.VolumeClaimTemplates)
	}

	return false, nil
}

// adoptStatefulSet sets the owner as the controller of the StatefulSet. Other owner references are kept.
func adoptStatefulSet(ctx context.Context, k8sClient k8s.Client, owner client.Object, actualSset appsv1.StatefulSet) error {
	gvk, err := apiutil.GVKForObject(owner, scheme.Scheme)
	if err != nil {
		return err
	}
	ulog.FromContext(ctx).Info("Setting the controller reference of the StatefulSet before its re-creation to account for PVC resize",
		"namespace", owner.GetNamespace(), "name", owner.GetName(), "statefulset_name", actualSset.Name)
	k8s.OverrideControllerReference(&actualSset, *metav1.NewControllerRef(owner, gvk))
	return k8sClient.Update(ctx, &actualSset)
}

// ResizePVCs updates the spec of all existing PVCs whose storage requests can be expanded,
// according to their storage class and what's specified in the expected claim.
// It returns an error if the requested storage size is incompatible with the PVC.
func resizePVCs(
	ctx context.Context,
	k8sClient k8s.Client,
	owner client.Object,
	expectedSset appsv1.StatefulSet,
	actualSset appsv1.StatefulSet,
) error {
	// match each existing PVC with an expected claim, and decide whether the PVC should be resized
	actualPVCs, err := sset.RetrieveActualPVCs(k8sClient, actualSset)
	if err != nil {
		return err
	}
	for claimName, pvcs := range actualPVCs {
		expectedClaim := sset.GetClaim(expectedSset.Spec.VolumeClaimTemplates, claimName)
		if expectedClaim == nil {
			continue
		}
		for _, pvc := range pvcs {
			storageCmp := k8s.CompareStorageRequests(pvc.Spec.Resources, expectedClaim.Spec.Resources)
			if !storageCmp.Increase {
				// not an increase, nothing to do
				continue
			}
			accessor := meta.NewAccessor()
			name, _ := accessor.Name(owner)

			newSize := expectedClaim.Spec.Resources.Requests.Storage()
			ulog.FromContext(ctx).Info("Resizing PVC storage requests. Depending on the volume provisioner, "+
				"Pods may need to be manually deleted for the filesystem to be resized.",
				"namespace", pvc.Namespace, "name", name, "pvc_name", pvc.Name,
				"old_value", pvc.Spec.Resources.Requests.Storage().String(), "new_value", newSize.String())

			pvc.Spec.Resources.Requests[corev1.ResourceStorage] = *newSize
			if err := k8sClient.Update(ctx, &pvc); err != nil {
				return err
			}
		}
	}
	return nil
}

// AnnotateForRecreation stores the StatefulSet spec with updated storage requirements
// in an annotation of the owning resource, to be recreated at the next reconciliation.
// The owner labels are set on the stored StatefulSet: the actual one is not reconciled while its recreation is
// pending, so stale labels would fail the annotation validation at every reconciliation.
func annotateForRecreation(
	ctx context.Context,
	k8sClient k8s.Client,
	owner client.Object,
	ownership StatefulSetOwnership,
	actualSset appsv1.StatefulSet,
	expectedClaims []corev1.PersistentVolumeClaim,
) error {
	namespacedName := namespacedNameFromObject(owner)

	ulog.FromContext(ctx).Info("Preparing StatefulSet re-creation to account for PVC resize",
		"namespace", namespacedName.Namespace, "name", namespacedName.Name, "statefulset_name", actualSset.Name)

	actualSset.Spec.VolumeClaimTemplates = expectedClaims
	setOwnerLabels(owner, ownership, &actualSset)
	asJSON, err := json.Marshal(actualSset)
	if err != nil {
		return err
	}

	gvk, err := apiutil.GVKForObject(owner, scheme.Scheme)
	if err != nil {
		return err
	}
	ownerKind := gvk.Kind

	return k8s.PatchAnnotations(ctx, k8sClient, owner, map[string]string{getRecreateStatefulSetAnnotationKey(ownerKind, actualSset.Name): string(asJSON)})
}

// needsRecreate returns true if the StatefulSet needs to be re-created to account for volume expansion.
func needsRecreate(expectedSset appsv1.StatefulSet, actualSset appsv1.StatefulSet) bool {
	for _, expectedClaim := range expectedSset.Spec.VolumeClaimTemplates {
		actualClaim := sset.GetClaim(actualSset.Spec.VolumeClaimTemplates, expectedClaim.Name)
		if actualClaim == nil {
			continue
		}
		storageCmp := k8s.CompareStorageRequests(actualClaim.Spec.Resources, expectedClaim.Spec.Resources)
		if storageCmp.Increase {
			return true
		}
	}
	return false
}

// RecreateStatefulSets re-creates StatefulSets as specified in annotations, to account for
// resized volume claims.
// This function acts as a state machine that depends on the annotation and the UID of existing StatefulSets.
// A standard flow may span over multiple reconciliations like this:
//  1. No annotation set: nothing to do.
//  2. An annotation specifies StatefulSet Foo needs to be recreated. That StatefulSet actually exists: delete it.
//  3. An annotation specifies StatefulSet Foo needs to be recreated. That StatefulSet does not exist: create it.
//  4. An annotation specifies StatefulSet Foo needs to be recreated. That StatefulSet actually exists, but with
//     a different UID: the re-creation is over, remove the annotation.
//
// Annotations that do not describe a StatefulSet of the owner are removed and a Warning event is emitted.
func RecreateStatefulSets(
	ctx context.Context,
	k8sClient k8s.Client,
	recorder toolsevents.EventRecorder,
	owner client.Object,
	ownership StatefulSetOwnership,
) (int, error) {
	gvk, err := apiutil.GVKForObject(owner, scheme.Scheme)
	if err != nil {
		return 0, err
	}
	ownerKind := gvk.Kind
	log := ulog.FromContext(ctx)
	recreateList, err := recreationAnnotations(owner, ownerKind)
	if err != nil {
		return 0, err
	}
	recreations := len(recreateList)

	for annotation, value := range recreateList {
		namespacedName := namespacedNameFromObject(owner)

		toRecreate, err := parseRecreation(owner, ownerKind, ownership, annotation, value)
		if err != nil {
			if err := removeInvalidRecreation(ctx, k8sClient, recorder, owner, annotation, err); err != nil {
				return recreations, err
			}
			recreations--
			continue
		}

		var existing appsv1.StatefulSet
		err = k8sClient.Get(ctx, types.NamespacedName{Namespace: owner.GetNamespace(), Name: toRecreate.Name}, &existing)
		if err == nil && !metav1.IsControlledBy(&existing, owner) {
			if err := removeInvalidRecreation(ctx, k8sClient, recorder, owner, annotation,
				fmt.Errorf("StatefulSet %q is not controlled by the resource", existing.Name)); err != nil {
				return recreations, err
			}
			recreations--
			continue
		}

		switch {
		// error case
		case err != nil && !apierrors.IsNotFound(err):
			return recreations, err

		// already exists with the same UID: deletion case
		case existing.UID == toRecreate.UID && !apierrors.IsNotFound(err):

			log.Info("Deleting StatefulSet to account for resized PVCs, it will be recreated automatically",
				"namespace", namespacedName.Namespace, "name", namespacedName.Name, "statefulset_name", existing.Name)
			// mark the Pod as owned by the component resource while the StatefulSet is removed
			if err := updatePodOwners(ctx, k8sClient, owner, ownership, existing); err != nil {
				return recreations, err
			}
			if err := deleteStatefulSet(ctx, k8sClient, existing); err != nil {
				if apierrors.IsNotFound(err) {
					return recreations, nil
				}
				return recreations, err
			}

		// already deleted: creation case
		case err != nil && apierrors.IsNotFound(err):
			log.Info("Re-creating StatefulSet to account for resized PVCs",
				"namespace", namespacedName.Namespace, "name", namespacedName.Name, "statefulset_name", toRecreate.Name)
			if err := createStatefulSet(ctx, k8sClient, owner, ownership, toRecreate); err != nil {
				return recreations, err
			}

		// already recreated (existing.UID != toRecreate.UID): we're done
		default:
			// remove the temporary pod owner set before the StatefulSet was deleted
			if err := removePodOwner(ctx, k8sClient, owner, ownerKind, ownership, existing); err != nil {
				return recreations, err
			}
			// remove the annotation
			err := k8s.PatchAnnotations(ctx, k8sClient, owner, nil, annotation)
			if err != nil {
				return recreations, err
			}
			// one less recreation
			recreations--
		}
	}

	return recreations, nil
}

func deleteStatefulSet(ctx context.Context, k8sClient k8s.Client, sset appsv1.StatefulSet) error {
	opts := client.DeleteOptions{}
	// ensure we are not deleting the StatefulSet that was already recreated with a different UID
	opts.Preconditions = &metav1.Preconditions{UID: &sset.UID}
	// ensure Pods are not also deleted
	orphanPolicy := metav1.DeletePropagationOrphan
	opts.PropagationPolicy = &orphanPolicy
	ulog.FromContext(ctx).V(1).Info("Deleting stateful set", "statefulset_name", sset.Name, "namespace", sset.Namespace)

	return k8sClient.Delete(ctx, &sset, &opts)
}

func createStatefulSet(
	ctx context.Context,
	k8sClient k8s.Client,
	owner client.Object,
	ownership StatefulSetOwnership,
	sset appsv1.StatefulSet,
) error {
	// namespace and owner references come from the owner, not from the annotation
	newObjMeta := metav1.ObjectMeta{
		Name:        sset.Name,
		Namespace:   owner.GetNamespace(),
		Labels:      sset.Labels,
		Annotations: sset.Annotations,
		Finalizers:  sset.Finalizers,
	}
	sset.ObjectMeta = newObjMeta
	if err := controllerutil.SetControllerReference(owner, &sset, scheme.Scheme); err != nil {
		return err
	}
	setOwnerLabels(owner, ownership, &sset)
	return k8sClient.Create(ctx, &sset)
}

// setOwnerLabels sets the owner name and StatefulSet name labels on the StatefulSet, its selector and its Pod template,
// so that the StatefulSet only selects Pods of the owner and its Pods are attributed to it.
func setOwnerLabels(owner client.Object, ownership StatefulSetOwnership, sset *appsv1.StatefulSet) {
	ownerNameLabel := ownership.OwnerNameLabel
	ssetNameLabel := ownership.StatefulSetNameLabel

	if sset.Labels == nil {
		sset.Labels = map[string]string{}
	}
	sset.Labels[ownerNameLabel] = owner.GetName()
	if _, exists := sset.Labels[ssetNameLabel]; exists || ownership.StatefulSetNameInSelector {
		sset.Labels[ssetNameLabel] = sset.Name
	}

	if sset.Spec.Template.Labels == nil {
		sset.Spec.Template.Labels = map[string]string{}
	}
	sset.Spec.Template.Labels[ownerNameLabel] = owner.GetName()
	sset.Spec.Template.Labels[ssetNameLabel] = sset.Name

	// nothing to restrict: the API server rejects a StatefulSet without selector
	if sset.Spec.Selector == nil {
		return
	}
	if sset.Spec.Selector.MatchLabels == nil {
		sset.Spec.Selector.MatchLabels = map[string]string{}
	}
	sset.Spec.Selector.MatchLabels[ownerNameLabel] = owner.GetName()
	// where present, the value must match the Pod template label
	if _, exists := sset.Spec.Selector.MatchLabels[ssetNameLabel]; exists || ownership.StatefulSetNameInSelector {
		sset.Spec.Selector.MatchLabels[ssetNameLabel] = sset.Name
	}
}

// removeInvalidRecreation removes an invalid recreation annotation and emits a Warning event.
func removeInvalidRecreation(
	ctx context.Context,
	k8sClient k8s.Client,
	recorder toolsevents.EventRecorder,
	owner client.Object,
	annotation string,
	reason error,
) error {
	if err := k8s.PatchAnnotations(ctx, k8sClient, owner, nil, annotation); err != nil {
		return err
	}
	msg := fmt.Sprintf("Removed invalid StatefulSet recreation annotation %s: %s", annotation, reason.Error())
	ulog.FromContext(ctx).Info(msg, "namespace", owner.GetNamespace(), "name", owner.GetName())
	k8s.EmitEvent(recorder, owner, corev1.EventTypeWarning, events.EventReasonValidation, events.EventActionValidation, msg)
	return nil
}

// StatefulSetOwnership describes the StatefulSets of an owner resource.
type StatefulSetOwnership struct {
	// OwnerNameLabel is the label set to the owner name on the StatefulSets of the owner, their selector and their
	// Pod template.
	OwnerNameLabel string
	// StatefulSetNameLabel is the label set to the StatefulSet name on the Pod template of the StatefulSets of the owner.
	StatefulSetNameLabel string
	// StatefulSetNameInSelector is true if the StatefulSets of the owner and their selector also have the
	// StatefulSetNameLabel label.
	StatefulSetNameInSelector bool
	// IsOwnedName returns true if a StatefulSet name follows the naming scheme of the StatefulSets of the owner.
	IsOwnedName func(ssetName string) bool
}

// parseRecreation returns the StatefulSet stored in the annotation, after checking that it is in the owner namespace,
// that its name matches the annotation key and the naming scheme of the owner, and that its labels identify the owner.
// Errors do not include values from the annotation, as they are used in events and logs.
func parseRecreation(
	owner client.Object,
	ownerKind string,
	ownership StatefulSetOwnership,
	annotation string,
	value string,
) (appsv1.StatefulSet, error) {
	var toRecreate appsv1.StatefulSet
	if err := json.Unmarshal([]byte(value), &toRecreate); err != nil {
		return appsv1.StatefulSet{}, errors.New("annotation value is not a valid StatefulSet")
	}
	if toRecreate.Namespace != owner.GetNamespace() {
		return appsv1.StatefulSet{}, fmt.Errorf("StatefulSet namespace does not match the namespace %q of the resource", owner.GetNamespace())
	}
	expectedName, ok := strings.CutPrefix(annotation, getRecreateStatefulSetAnnotationPrefix(ownerKind))
	if !ok || expectedName == "" {
		return appsv1.StatefulSet{}, errors.New("annotation key has no StatefulSet name")
	}
	if toRecreate.Name != expectedName {
		return appsv1.StatefulSet{}, errors.New("StatefulSet name does not match the annotation key")
	}
	if !ownership.IsOwnedName(expectedName) {
		return appsv1.StatefulSet{}, errors.New("StatefulSet name does not follow the naming scheme of the resource")
	}
	if toRecreate.Labels[ownership.OwnerNameLabel] != owner.GetName() {
		return appsv1.StatefulSet{}, fmt.Errorf("StatefulSet label %s does not match the name of the resource", ownership.OwnerNameLabel)
	}
	return toRecreate, nil
}

// updatePodOwners marks all Pods managed by the given StatefulSet as owned by the parent resource.
// Pods are already owned by the StatefulSet resource, but when we'll (temporarily) delete that StatefulSet
// they won't be owned anymore. At this point if the resource is deleted (before the StatefulSet
// is re-created), we also want the Pods to be deleted automatically.
func updatePodOwners(ctx context.Context, k8sClient k8s.Client, owner client.Object, ownership StatefulSetOwnership, statefulSet appsv1.StatefulSet) error {
	namespacedName := namespacedNameFromObject(owner)

	ulog.FromContext(ctx).V(1).Info("Setting an owner ref to the component resource on the future orphan Pods",
		"namespace", namespacedName.Namespace, "name", namespacedName.Name, "statefulset_name", statefulSet.Name)
	return updatePods(ctx, k8sClient, owner, ownership, statefulSet, func(p *corev1.Pod) error {
		return controllerutil.SetOwnerReference(owner, p, scheme.Scheme)
	})
}

// removePodOwner removes any reference to the resource from the Pods, that was set in updatePodOwners.
func removePodOwner(
	ctx context.Context,
	k8sClient k8s.Client,
	owner client.Object,
	ownerKind string,
	ownership StatefulSetOwnership,
	statefulSet appsv1.StatefulSet,
) error {
	accessor := meta.NewAccessor()
	name, _ := accessor.Name(owner)
	namespace, _ := accessor.Namespace(owner)
	UID, err := accessor.UID(owner)

	if err != nil {
		return err
	}

	ulog.FromContext(ctx).V(1).Info("Removing any Pod owner ref set to the component resource after StatefulSet re-creation",
		"namespace", namespace, "name", name, "statefulset_name", statefulSet.Name)
	updateFunc := func(p *corev1.Pod) error {
		for i, ownerRef := range p.OwnerReferences {
			if ownerRef.UID == UID && ownerRef.Name == name && ownerRef.Kind == ownerKind {
				// remove from the owner ref slice
				p.OwnerReferences = append(p.OwnerReferences[:i], p.OwnerReferences[i+1:]...)
				return nil
			}
		}
		return nil
	}
	return updatePods(ctx, k8sClient, owner, ownership, statefulSet, updateFunc)
}

// updatePods applies updateFunc on all existing Pods from the StatefulSet, then update those Pods.
// Only Pods labelled with the owner name are considered: the StatefulSet name alone can match Pods of another owner
// whose StatefulSet has the same name.
func updatePods(
	ctx context.Context,
	k8sClient k8s.Client,
	owner client.Object,
	ownership StatefulSetOwnership,
	statefulSet appsv1.StatefulSet,
	updateFunc func(p *corev1.Pod) error,
) error {
	var pods corev1.PodList
	if err := k8sClient.List(ctx, &pods, client.InNamespace(owner.GetNamespace()), client.MatchingLabels{
		ownership.OwnerNameLabel:       owner.GetName(),
		ownership.StatefulSetNameLabel: statefulSet.Name,
	}); err != nil {
		return err
	}
	for i := range pods.Items {
		if err := updateFunc(&pods.Items[i]); err != nil {
			return err
		}
		if err := k8sClient.Update(ctx, &pods.Items[i]); err != nil {
			return err
		}
	}
	return nil
}

func namespacedNameFromObject(owner client.Object) types.NamespacedName {
	accessor := meta.NewAccessor()
	name, err := accessor.Name(owner)
	if err != nil {
		name = "-"
	}

	namespace, _ := accessor.Namespace(owner)

	if err != nil {
		namespace = "-"
	}
	return types.NamespacedName{Name: name, Namespace: namespace}
}

// recreationAnnotations returns the StatefulSet recreation annotations of the parent component resource.
func recreationAnnotations(owner client.Object, ownerKind string) (map[string]string, error) {
	accessor := meta.NewAccessor()
	annotations, err := accessor.Annotations(owner)
	if err != nil {
		return nil, err
	}

	annotationPrefix := getRecreateStatefulSetAnnotationPrefix(ownerKind)

	recreations := map[string]string{}
	for key, value := range annotations {
		if strings.HasPrefix(key, annotationPrefix) {
			recreations[key] = value
		}
	}
	return recreations, nil
}

func getRecreateStatefulSetAnnotationPrefix(ownerKind string) string {
	return fmt.Sprintf("%s.k8s.elastic.co/recreate-", strings.ToLower(ownerKind))
}

func getRecreateStatefulSetAnnotationKey(ownerKind string, ssetName string) string {
	return fmt.Sprintf("%s%s", getRecreateStatefulSetAnnotationPrefix(ownerKind), ssetName)
}
