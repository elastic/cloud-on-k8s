// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package validation

import (
	"context"
	"errors"
	"fmt"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1alpha1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/autoscaling"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/defaults"
	common "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	volumevalidations "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/volume/validations"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/volume"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
)

func validPVCNaming(proposed esv1.Elasticsearch) field.ErrorList {
	var errs field.ErrorList
	for i, ns := range proposed.Spec.NodeSets {
		// do we have a claim at all and if so is it named correctly? OK
		if len(ns.VolumeClaimTemplates) == 0 || hasDefaultClaim(ns.VolumeClaimTemplates) {
			continue
		}
		// we have claims but they are using custom names, are all of them mounted as a volume?
		for _, m := range unmountedClaims(ns) {
			errs = append(errs, field.Invalid(
				field.NewPath("spec").Child("nodeSets").Index(i).Child("volumeClaimTemplates"),
				m.Name,
				pvcNotMountedStatefulErrMsg,
			))
		}
	}
	return errs
}

// validStopped rejects stopping a cluster if some of its data is not in a PersistentVolumeClaim: it would be lost with the Pods.
func validStopped(proposed esv1.Elasticsearch) field.ErrorList {
	if !proposed.Spec.Stopped {
		return nil
	}
	v, err := version.Parse(proposed.Spec.Version)
	if err != nil {
		return nil // already reported by the other validations, same for an invalid config below
	}
	var errs field.ErrorList
	for _, ns := range proposed.Spec.NodeSets {
		if ns.Count == 0 {
			continue // the nodes that still have to be removed are checked by the driver
		}
		cfg := esv1.ElasticsearchSettings{}
		if err := esv1.UnpackConfig(ns.Config, v, &cfg); err != nil {
			continue
		}
		// frozen nodes only hold a cache of the data stored in snapshots
		if !slices.ContainsFunc([]esv1.NodeRole{
			esv1.MasterRole, esv1.DataRole, esv1.DataContentRole, esv1.DataHotRole, esv1.DataWarmRole, esv1.DataColdRole,
		}, cfg.Node.IsConfiguredWithRole) {
			continue
		}
		var config *common.CanonicalConfig
		if ns.Config != nil {
			if config, err = common.NewCanonicalConfigFrom(ns.Config.Data); err != nil {
				continue
			}
		}
		claims := defaults.AppendDefaultPVCs(ns.VolumeClaimTemplates, ns.PodTemplate.Spec, volume.DefaultVolumeClaimTemplates...)
		if !volume.IsDataPersistent(claims, ns.PodTemplate.Spec, config) {
			errs = append(errs, field.Forbidden(field.NewPath("spec").Child("stopped"), fmt.Sprintf(stoppedDataNotPersistentMsg, ns.Name)))
		}
	}
	return errs
}

func unmountedClaims(ns esv1.NodeSet) []corev1.PersistentVolumeClaim {
	templates := ns.VolumeClaimTemplates
	for _, c := range ns.PodTemplate.Spec.Containers {
		for _, vm := range c.VolumeMounts {
			for i, template := range slices.Backward(templates) {
				if template.Name == vm.Name {
					templates = append(templates[:i], templates[i+1:]...)
				}
			}
		}
	}
	return templates
}

func hasDefaultClaim(templates []corev1.PersistentVolumeClaim) bool {
	for _, t := range templates {
		if t.Name == volume.ElasticsearchDataVolumeName {
			return true
		}
	}
	return false
}

// validPVCModification ensures the only part of volume claim templates that can be changed is storage requests.
// Storage increase is allowed as long as the storage class supports volume expansion.
// Storage decrease is not supported if the corresponding StatefulSet has been resized already.
func validPVCModification(ctx context.Context, current esv1.Elasticsearch, proposed esv1.Elasticsearch, k8sClient k8s.Client, validateStorageClass bool) field.ErrorList {
	log := ulog.FromContext(ctx)
	var errs field.ErrorList

	autoscalingLookupErr := false
	autoscalingResource, err := autoscaling.GetAssociatedAutoscalingResource(ctx, k8sClient, proposed)
	if err != nil {
		log.Error(
			err,
			"Could not determine whether an autoscaler manages this cluster, skipping volume size validation",
			"namespace", proposed.Namespace,
			"es_name", proposed.Name,
		)
		autoscalingLookupErr = true
	}

	var autoscalingResourceSpecs v1alpha1.AutoscalingPolicySpecs
	if autoscalingResource != nil {
		autoscalingResourceSpecs, err = autoscalingResource.GetAutoscalingPolicySpecs()
		if err != nil {
			log.Error(
				err,
				"Could not get autoscaling policy specifications, skipping volume size validation",
				"namespace", proposed.Namespace,
				"es_name", proposed.Name,
			)
			autoscalingLookupErr = true
		}
	}
	for i, proposedNodeSet := range proposed.Spec.NodeSets {
		currentNodeSet := getNodeSet(proposedNodeSet.Name, current)
		// Mirror BuildStatefulSet (AppendDefaultPVCs): a nodeSet that omits volumeClaimTemplates gets the
		// default elasticsearch-data claim injected at build time. Resolve defaults on both sides so that an
		// explicit claim equivalent to the default is not seen as a modification.
		proposedVCTs := defaults.AppendDefaultPVCs(
			proposedNodeSet.VolumeClaimTemplates,
			proposedNodeSet.PodTemplate.Spec,
			volume.DefaultVolumeClaimTemplates...,
		)
		if currentNodeSet != nil {
			currentVCTs := defaults.AppendDefaultPVCs(
				currentNodeSet.VolumeClaimTemplates,
				currentNodeSet.PodTemplate.Spec,
				volume.DefaultVolumeClaimTemplates...,
			)
			// Check that no modification was made to the claims, except on storage requests.
			// This runs regardless of whether autoscaling is active: storage class, access modes,
			// and claim identity are immutable even for autoscaler-managed NodeSets.
			if !apiequality.Semantic.DeepEqual(
				claimsWithoutStorageReq(currentVCTs),
				claimsWithoutStorageReq(proposedVCTs),
			) {
				errs = append(errs, field.Invalid(
					field.NewPath("spec").Child("nodeSets").Index(i).Child("volumeClaimTemplates"),
					proposedNodeSet.VolumeClaimTemplates,
					pvcClaimChangedErrMsg,
				))
				continue
			}
		}

		// Allow storage increase to go through if the storage class supports volume expansion.
		// Reject storage decrease, unless the matching StatefulSet still has the "old" storage:
		// we want to cover the case where the user upgrades storage from 1GB to 2GB, then realizes the reconciliation
		// errors out for some reasons, then reverts the storage size to a correct 1GB. In that case the StatefulSet
		// claim is still configured with 1GB even though the current Elasticsearch specifies 2GB.
		// Hence here we compare proposed claims with **current StatefulSet** claims.
		matchingSsetName := esv1.StatefulSet(proposed.Name, proposedNodeSet.Name)
		var matchingSset appsv1.StatefulSet
		err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: proposed.Namespace, Name: matchingSsetName}, &matchingSset)
		if err != nil && apierrors.IsNotFound(err) {
			// matching StatefulSet does not exist, this is likely the initial creation
			continue
		} else if err != nil {
			// k8s client error - unlikely to happen since we used a cached client, but if it does happen
			// we don't want to return an admission error here.
			// In doubt, validate the request. Validation is performed again during the reconciliation.
			log.Error(err, "error while validating pvc modification, skipping validation")
			continue
		}

		if currentNodeSet == nil {
			// this means that there is a StatefulSet with matchingSsetName but no nodeSet with this name in the current Elasticsearch.
			// This can happen by quick renames of nodeSets in the Elasticsearch resource.
			errs = append(errs, field.Invalid(
				field.NewPath("spec").Child("nodeSets").Index(i).Child("name"),
				proposedNodeSet.Name,
				"cannot reuse nodeSet name while a StatefulSet with that name still exists from a previous configuration",
			))
			continue
		}

		if autoscalingLookupErr {
			continue
		}
		// Only skip the STS storage-size comparison when this specific NodeSet is covered by a
		// storage policy. A mixed cluster may have autoscaled data NodeSets alongside manually
		// managed master NodeSets.
		if autoscalingResource != nil {
			nodeSetSpec, err := proposedNodeSet.GetAutoscalingSpec(autoscalingResourceSpecs)
			if err != nil && !errors.Is(err, esv1.ErrNodeRolesNotSet) {
				log.Error(err, "Could not get the autoscaling policy for the NodeSet, skipping volume size validation",
					"namespace", proposed.Namespace, "es_name", proposed.Name, "node_set", proposedNodeSet.Name)
				continue
			}
			if nodeSetSpec != nil && nodeSetSpec.IsStorageDefined() {
				log.V(1).Info(
					"NodeSet is covered by a storage autoscaling policy, skipping volume size validation",
					"namespace", proposed.Namespace,
					"es_name", proposed.Name,
					"node_set", proposedNodeSet.Name,
				)
				continue
			}
		}

		// Mirror BuildStatefulSet (AppendDefaultPVCs → ApplyStorageOverride) using the defaulted claims
		// computed above, or the comparison would silently miss storage-decrease checks on the default claim.
		proposedClaims := volume.ApplyStorageOverride(proposedVCTs, proposedNodeSet.Resources.Storage)
		if err := volumevalidations.ValidateClaimsStorageUpdate(ctx, k8sClient, matchingSset.Spec.VolumeClaimTemplates, proposedClaims, validateStorageClass); err != nil {
			errs = append(errs, field.Invalid(
				field.NewPath("spec").Child("nodeSets").Index(i).Child("volumeClaimTemplates"),
				proposedNodeSet.VolumeClaimTemplates,
				err.Error(),
			))
		}
	}
	return errs
}

func getNodeSet(name string, es esv1.Elasticsearch) *esv1.NodeSet {
	for i := range es.Spec.NodeSets {
		if es.Spec.NodeSets[i].Name == name {
			return &es.Spec.NodeSets[i]
		}
	}
	return nil
}

// claimsWithoutStorageReq returns a copy of the given claims, with all storage requests set to the empty quantity.
//
// A claim may legitimately carry no resource requests at all: that is what a nodeSet looks like once
// the storage size moves to spec.nodeSets[].resources.storage and the claim is left declaring only
// the storage class and access modes. Normalising a nil map to an explicit empty storage request is
// also what makes such a claim compare equal to the same claim with a size, which is the point of
// this function.
func claimsWithoutStorageReq(claims []corev1.PersistentVolumeClaim) []corev1.PersistentVolumeClaim {
	result := make([]corev1.PersistentVolumeClaim, 0, len(claims))
	for _, claim := range claims {
		patchedClaim := *claim.DeepCopy()
		if patchedClaim.Spec.Resources.Requests == nil {
			patchedClaim.Spec.Resources.Requests = corev1.ResourceList{}
		}
		patchedClaim.Spec.Resources.Requests[corev1.ResourceStorage] = resource.Quantity{}
		result = append(result, patchedClaim)
	}
	return result
}
