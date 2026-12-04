// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package k8s

import (
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// OverrideControllerReference overrides the controller owner reference with the given owner reference.
// Owner references are keyed by UID: an existing reference to the same owner is replaced rather than duplicated,
// for example to promote a non-controller reference to the controller one. If there is neither a controller owner
// reference nor a reference to the same owner, the given one is appended to the existing owner references.
func OverrideControllerReference(obj metav1.Object, newOwner metav1.OwnerReference) {
	owners := obj.GetOwnerReferences()
	updated := make([]metav1.OwnerReference, 0, len(owners)+1)
	replaced := false
	for _, owner := range owners {
		if (owner.Controller != nil && *owner.Controller) || owner.UID == newOwner.UID {
			// keep the new owner at the position of the first reference it replaces
			if !replaced {
				updated = append(updated, newOwner)
				replaced = true
			}
			continue
		}
		updated = append(updated, owner)
	}
	if !replaced {
		updated = append(updated, newOwner)
	}
	obj.SetOwnerReferences(updated)
}

// ControllerReference returns the controller owner reference (the one with the controller field set to true) of the given
// object, if any.
func ControllerReference(obj metav1.Object) (metav1.OwnerReference, bool) {
	owners := obj.GetOwnerReferences()
	idx := indexOfCtrlRef(owners)
	if idx == -1 {
		return metav1.OwnerReference{}, false
	}
	return owners[idx], true
}

// NeedsControllerReferenceUpdate returns true if the expected object has a controller owner reference which is missing
// or different on the reconciled object. Other owner references, for example set by a user, are ignored.
func NeedsControllerReferenceUpdate(reconciled, expected metav1.Object) bool {
	if reconciled == nil || expected == nil {
		return false
	}
	expectedCtrlRef, found := ControllerReference(expected)
	if !found {
		// no controller owner reference expected
		return false
	}
	reconciledCtrlRef, found := ControllerReference(reconciled)
	if !found {
		return true
	}
	return !equality.Semantic.DeepEqual(reconciledCtrlRef, expectedCtrlRef)
}

func HasOwner(resource, owner metav1.Object) bool {
	if owner == nil || resource == nil {
		return false
	}
	found, _ := FindOwner(resource, owner)
	return found
}

func RemoveOwner(resource, owner metav1.Object) {
	if resource == nil || owner == nil {
		return
	}
	found, index := FindOwner(resource, owner)
	if !found {
		return
	}
	owners := resource.GetOwnerReferences()
	// remove the owner at index i from the slice
	owners = append(owners[:index], owners[index+1:]...)
	resource.SetOwnerReferences(owners)
}

func FindOwner(resource, owner metav1.Object) (found bool, index int) {
	if owner == nil || resource == nil {
		return false, 0
	}
	ownerRefs := resource.GetOwnerReferences()
	for i := range ownerRefs {
		if ownerRefs[i].Name == owner.GetName() && ownerRefs[i].UID == owner.GetUID() {
			return true, i
		}
	}
	return false, 0
}
