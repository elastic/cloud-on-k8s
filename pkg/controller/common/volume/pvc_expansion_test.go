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
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	toolsevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	logstashv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/logstash/v1alpha1"

	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/comparison"
	controllerscheme "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/scheme"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/label"
	lslabels "github.com/elastic/cloud-on-k8s/v3/pkg/controller/logstash/labels"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

var (
	sampleStorageClass = storagev1.StorageClass{
		Name: "sample-sc"}

	sampleClaim = corev1.PersistentVolumeClaim{
		Name: "sample-claim",
		Spec: corev1.PersistentVolumeClaimSpec{
			StorageClassName: new(sampleStorageClass.Name),
			Resources: corev1.VolumeResourceRequirements{Requests: map[corev1.ResourceName]resource.Quantity{
				corev1.ResourceStorage: resource.MustParse("1Gi"),
			}}}}
	sampleClaim2 = corev1.PersistentVolumeClaim{
		Name: "sample-claim-2",
		Spec: corev1.PersistentVolumeClaimSpec{
			StorageClassName: new(sampleStorageClass.Name),
			Resources: corev1.VolumeResourceRequirements{Requests: map[corev1.ResourceName]resource.Quantity{
				corev1.ResourceStorage: resource.MustParse("1Gi"),
			}}}}

	sampleSset = appsv1.StatefulSet{Namespace: "ns", Name: "sample-sset"}
)

func withVolumeExpansion(sc storagev1.StorageClass) *storagev1.StorageClass {
	sc.AllowVolumeExpansion = new(true)
	return &sc
}

func withClaims(sset appsv1.StatefulSet, claims ...corev1.PersistentVolumeClaim) appsv1.StatefulSet {
	s := sset.DeepCopy()
	s.Spec.VolumeClaimTemplates = append(s.Spec.VolumeClaimTemplates, claims...)
	return *s
}

func withStorageReq(claim corev1.PersistentVolumeClaim, size string) corev1.PersistentVolumeClaim {
	c := claim.DeepCopy()
	c.Spec.Resources.Requests[corev1.ResourceStorage] = resource.MustParse(size)
	return *c
}

func Test_handleVolumeExpansionElasticsearch(t *testing.T) {
	es := esv1.Elasticsearch{
		Namespace: "ns", Name: "es", UID: "es-uid",
		Kind: esv1.Kind,
	}
	sset := appsv1.StatefulSet{
		Namespace: "ns", Name: "sample-sset",
		Labels: map[string]string{label.ClusterNameLabelName: "es"},
		Spec: appsv1.StatefulSetSpec{
			Replicas:             new(int32(3)),
			VolumeClaimTemplates: []corev1.PersistentVolumeClaim{sampleClaim},
		},
	}
	require.NoError(t, controllerutil.SetControllerReference(&es, &sset, clientgoscheme.Scheme))
	resizedSset := *sset.DeepCopy()
	resizedSset.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests[corev1.ResourceStorage] = resource.MustParse("3Gi")
	// StatefulSet without controller reference
	uncontrolledSset := *sset.DeepCopy()
	uncontrolledSset.OwnerReferences = nil
	// StatefulSet controlled by a previous owner with the same name
	previouslyControlledSset := *sset.DeepCopy()
	previouslyControlledSset.OwnerReferences[0].UID = "previous-es-uid"
	// StatefulSet with a stale owner name label
	staleLabelSset := *sset.DeepCopy()
	staleLabelSset.Labels[label.ClusterNameLabelName] = "stale"
	ownership := StatefulSetOwnership{
		OwnerNameLabel:            label.ClusterNameLabelName,
		StatefulSetNameLabel:      label.StatefulSetNameLabelName,
		StatefulSetNameInSelector: true,
		IsOwnedName:               func(ssetName string) bool { return ssetName == sset.Name },
	}
	pvcsWithSize := func(size ...string) []corev1.PersistentVolumeClaim {
		pvcs := make([]corev1.PersistentVolumeClaim, 0, len(size))
		for i, s := range size {
			pvcs = append(pvcs, withStorageReq(corev1.PersistentVolumeClaim{
				Namespace: "ns", Name: fmt.Sprintf("sample-claim-sample-sset-%d", i),
				Spec: sampleClaim.Spec,
			}, s))
		}
		return pvcs
	}
	pvcPtrs := func(pvcs []corev1.PersistentVolumeClaim) []client.Object {
		ptrs := make([]client.Object, 0, len(pvcs))
		for i := range pvcs {
			ptrs = append(ptrs, &pvcs[i])
		}
		return ptrs
	}

	type args struct {
		expectedSset         appsv1.StatefulSet
		actualSset           appsv1.StatefulSet
		validateStorageClass bool
	}
	tests := []struct {
		name           string
		args           args
		runtimeObjs    []client.Object
		expectedPVCs   []corev1.PersistentVolumeClaim
		wantErr        bool
		wantRecreate   bool
		wantAnnotation bool
	}{
		{
			name: "no pvc to resize",
			args: args{
				expectedSset:         sset,
				actualSset:           sset,
				validateStorageClass: true,
			},
			runtimeObjs:  append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs: pvcsWithSize("1Gi", "1Gi", "1Gi"),
			wantRecreate: false,
		},
		{
			name: "all pvcs should be resized",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           sset,
				validateStorageClass: true,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi", "3Gi"),
			wantRecreate:   true,
			wantAnnotation: true,
		},
		{
			name: "StatefulSet with a stale owner name label: annotated with the owner labels",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           staleLabelSset,
				validateStorageClass: true,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi", "3Gi"),
			wantRecreate:   true,
			wantAnnotation: true,
		},
		{
			name: "StatefulSet without controller reference: set the controller reference before annotating",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           uncontrolledSset,
				validateStorageClass: true,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi", "3Gi"),
			wantRecreate:   true,
			wantAnnotation: false,
		},
		{
			name: "StatefulSet controlled by a previous owner: replace the controller reference before annotating",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           previouslyControlledSset,
				validateStorageClass: true,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi", "3Gi"),
			wantRecreate:   true,
			wantAnnotation: false,
		},
		{
			name: "2 pvcs left to resize",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           sset,
				validateStorageClass: true,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("3Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi", "3Gi"),
			wantRecreate:   true,
			wantAnnotation: true,
		},
		{
			name: "one pvc is missing: resize what's there, don't error out",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           sset,
				validateStorageClass: true,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("3Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi"),
			wantRecreate:   true,
			wantAnnotation: true,
		},
		{
			name: "storage decrease is not supported: error out",
			args: args{
				expectedSset:         sset,        // 1Gi
				actualSset:           resizedSset, // 3Gi
				validateStorageClass: true,
			},
			runtimeObjs:  append(pvcPtrs(pvcsWithSize("3Gi", "3Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs: pvcsWithSize("3Gi", "3Gi"),
			wantErr:      true,
		},
		{
			name: "volume expansion not supported: error out",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           sset,
				validateStorageClass: true,
			},
			runtimeObjs:  append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), &sampleStorageClass), // no expansion
			expectedPVCs: pvcsWithSize("1Gi", "1Gi", "1Gi"),                                       // not resized
			wantRecreate: false,
			wantErr:      true,
		},
		{
			name: "volume expansion not supported but no storage class validation: attempt to resize",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           sset,
				validateStorageClass: false,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), &sampleStorageClass), // no expansion
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi", "3Gi"),                                       // still resized
			wantRecreate:   true,
			wantAnnotation: true,
			wantErr:        false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := es.DeepCopy()
			k8sClient := k8s.NewFakeClient(append(tt.runtimeObjs, es, tt.args.actualSset.DeepCopy())...)
			var actualSset appsv1.StatefulSet
			require.NoError(t, k8sClient.Get(context.Background(), k8s.ExtractNamespacedName(&tt.args.actualSset), &actualSset))
			recreate, err := HandleVolumeExpansion(context.Background(), k8sClient, es, ownership,
				tt.args.expectedSset, actualSset, tt.args.validateStorageClass)
			if (err != nil) != tt.wantErr {
				t.Errorf("handleVolumeExpansion() error = %v, wantErr %v", err, tt.wantErr)
			}
			require.Equal(t, tt.wantRecreate, recreate)

			// all expected PVCs should exist in the apiserver
			var pvcs corev1.PersistentVolumeClaimList
			err = k8sClient.List(context.Background(), &pvcs)
			require.NoError(t, err)
			require.Len(t, pvcs.Items, len(tt.expectedPVCs))
			for i := range tt.expectedPVCs {
				comparison.RequireEqual(t, &tt.expectedPVCs[i], &pvcs.Items[i])
			}

			// the StatefulSet should be controlled by Elasticsearch
			var retrievedSset appsv1.StatefulSet
			require.NoError(t, k8sClient.Get(context.Background(), k8s.ExtractNamespacedName(&actualSset), &retrievedSset))
			require.True(t, metav1.IsControlledBy(&retrievedSset, es))
			require.Len(t, retrievedSset.OwnerReferences, 1)

			// Elasticsearch should be annotated with the sset to recreate, unless it was adopted first
			var retrievedES esv1.Elasticsearch
			err = k8sClient.Get(context.Background(), k8s.ExtractNamespacedName(es), &retrievedES)
			require.NoError(t, err)
			if tt.wantAnnotation {
				require.Len(t, retrievedES.Annotations, 1)
				wantUpdatedSset := actualSset.DeepCopy()
				// should have the expected claims
				wantUpdatedSset.Spec.VolumeClaimTemplates = tt.args.expectedSset.Spec.VolumeClaimTemplates
				// should have the owner labels
				setOwnerLabels(es, ownership, wantUpdatedSset)

				// the annotation written by the operator must be accepted when parsed back
				gvk, err := apiutil.GVKForObject(&retrievedES, clientgoscheme.Scheme)
				require.NoError(t, err)
				annotation := "elasticsearch.k8s.elastic.co/recreate-" + tt.args.actualSset.Name
				annotations, err := recreationAnnotations(&retrievedES, gvk.Kind)
				require.NoError(t, err)
				require.Len(t, annotations, 1)
				toRecreate, err := parseRecreation(&retrievedES, gvk.Kind, ownership, annotation, annotations[annotation])
				require.NoError(t, err)
				require.Equal(t, *wantUpdatedSset, toRecreate)
			} else {
				require.Empty(t, retrievedES.Annotations)
			}
		})
	}
}

func Test_handleVolumeExpansionLogstash(t *testing.T) {
	ls := logstashv1alpha1.Logstash{
		Namespace: "ns", Name: "ls", UID: "ls-uid",
		Kind: logstashv1alpha1.Kind,
	}
	sset := appsv1.StatefulSet{
		Namespace: "ns", Name: "sample-sset",
		Labels: map[string]string{lslabels.NameLabelName: "ls"},
		Spec: appsv1.StatefulSetSpec{
			Replicas:             new(int32(3)),
			VolumeClaimTemplates: []corev1.PersistentVolumeClaim{sampleClaim},
		},
	}
	require.NoError(t, controllerutil.SetControllerReference(&ls, &sset, clientgoscheme.Scheme))
	resizedSset := *sset.DeepCopy()
	resizedSset.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests[corev1.ResourceStorage] = resource.MustParse("3Gi")
	// StatefulSet without controller reference
	uncontrolledSset := *sset.DeepCopy()
	uncontrolledSset.OwnerReferences = nil
	// StatefulSet controlled by a previous owner with the same name
	previouslyControlledSset := *sset.DeepCopy()
	previouslyControlledSset.OwnerReferences[0].UID = "previous-ls-uid"
	// StatefulSet without the owner name label
	missingLabelSset := *sset.DeepCopy()
	missingLabelSset.Labels = nil
	ownership := StatefulSetOwnership{
		OwnerNameLabel:       lslabels.NameLabelName,
		StatefulSetNameLabel: lslabels.StatefulSetNameLabelName,
		IsOwnedName:          func(ssetName string) bool { return ssetName == sset.Name },
	}
	pvcsWithSize := func(size ...string) []corev1.PersistentVolumeClaim {
		pvcs := make([]corev1.PersistentVolumeClaim, 0, len(size))
		for i, s := range size {
			pvcs = append(pvcs, withStorageReq(corev1.PersistentVolumeClaim{
				Namespace: "ns", Name: fmt.Sprintf("sample-claim-sample-sset-%d", i),
				Spec: sampleClaim.Spec,
			}, s))
		}
		return pvcs
	}
	pvcPtrs := func(pvcs []corev1.PersistentVolumeClaim) []client.Object {
		ptrs := make([]client.Object, 0, len(pvcs))
		for i := range pvcs {
			ptrs = append(ptrs, &pvcs[i])
		}
		return ptrs
	}

	type args struct {
		expectedSset         appsv1.StatefulSet
		actualSset           appsv1.StatefulSet
		validateStorageClass bool
	}
	tests := []struct {
		name           string
		args           args
		runtimeObjs    []client.Object
		expectedPVCs   []corev1.PersistentVolumeClaim
		wantErr        bool
		wantRecreate   bool
		wantAnnotation bool
	}{
		{
			name: "no pvc to resize",
			args: args{
				expectedSset:         sset,
				actualSset:           sset,
				validateStorageClass: true,
			},
			runtimeObjs:  append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs: pvcsWithSize("1Gi", "1Gi", "1Gi"),
			wantRecreate: false,
		},
		{
			name: "all pvcs should be resized",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           sset,
				validateStorageClass: true,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi", "3Gi"),
			wantRecreate:   true,
			wantAnnotation: true,
		},
		{
			name: "StatefulSet without the owner name label: annotated with the owner labels",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           missingLabelSset,
				validateStorageClass: true,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi", "3Gi"),
			wantRecreate:   true,
			wantAnnotation: true,
		},
		{
			name: "StatefulSet without controller reference: set the controller reference before annotating",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           uncontrolledSset,
				validateStorageClass: true,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi", "3Gi"),
			wantRecreate:   true,
			wantAnnotation: false,
		},
		{
			name: "StatefulSet controlled by a previous owner: replace the controller reference before annotating",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           previouslyControlledSset,
				validateStorageClass: true,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi", "3Gi"),
			wantRecreate:   true,
			wantAnnotation: false,
		},
		{
			name: "2 pvcs left to resize",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           sset,
				validateStorageClass: true,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("3Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi", "3Gi"),
			wantRecreate:   true,
			wantAnnotation: true,
		},
		{
			name: "one pvc is missing: resize what's there, don't error out",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           sset,
				validateStorageClass: true,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("3Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi"),
			wantRecreate:   true,
			wantAnnotation: true,
		},
		{
			name: "storage decrease is not supported: error out",
			args: args{
				expectedSset:         sset,        // 1Gi
				actualSset:           resizedSset, // 3Gi
				validateStorageClass: true,
			},
			runtimeObjs:  append(pvcPtrs(pvcsWithSize("3Gi", "3Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs: pvcsWithSize("3Gi", "3Gi"),
			wantErr:      true,
		},
		{
			name: "volume expansion not supported: error out",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           sset,
				validateStorageClass: true,
			},
			runtimeObjs:  append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), &sampleStorageClass), // no expansion
			expectedPVCs: pvcsWithSize("1Gi", "1Gi", "1Gi"),                                       // not resized
			wantRecreate: false,
			wantErr:      true,
		},
		{
			name: "volume expansion not supported but no storage class validation: attempt to resize",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           sset,
				validateStorageClass: false,
			},
			runtimeObjs:    append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), &sampleStorageClass), // no expansion
			expectedPVCs:   pvcsWithSize("3Gi", "3Gi", "3Gi"),                                       // still resized
			wantRecreate:   true,
			wantAnnotation: true,
			wantErr:        false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ls := ls.DeepCopy()
			k8sClient := k8s.NewFakeClient(append(tt.runtimeObjs, ls, tt.args.actualSset.DeepCopy())...)
			var actualSset appsv1.StatefulSet
			require.NoError(t, k8sClient.Get(context.Background(), k8s.ExtractNamespacedName(&tt.args.actualSset), &actualSset))
			recreate, err := HandleVolumeExpansion(context.Background(), k8sClient, ls, ownership,
				tt.args.expectedSset, actualSset, tt.args.validateStorageClass)
			if (err != nil) != tt.wantErr {
				t.Errorf("handleVolumeExpansion() error = %v, wantErr %v", err, tt.wantErr)
			}
			require.Equal(t, tt.wantRecreate, recreate)

			// all expected PVCs should exist in the apiserver
			var pvcs corev1.PersistentVolumeClaimList
			err = k8sClient.List(context.Background(), &pvcs)
			require.NoError(t, err)
			require.Len(t, pvcs.Items, len(tt.expectedPVCs))
			for i := range tt.expectedPVCs {
				comparison.RequireEqual(t, &tt.expectedPVCs[i], &pvcs.Items[i])
			}

			// the StatefulSet should be controlled by Logstash
			var retrievedSset appsv1.StatefulSet
			require.NoError(t, k8sClient.Get(context.Background(), k8s.ExtractNamespacedName(&actualSset), &retrievedSset))
			require.True(t, metav1.IsControlledBy(&retrievedSset, ls))
			require.Len(t, retrievedSset.OwnerReferences, 1)

			// Logstash should be annotated with the sset to recreate, unless it was adopted first
			var retrievedLS logstashv1alpha1.Logstash
			err = k8sClient.Get(context.Background(), k8s.ExtractNamespacedName(ls), &retrievedLS)
			require.NoError(t, err)
			if tt.wantAnnotation {
				require.Len(t, retrievedLS.Annotations, 1)
				wantUpdatedSset := actualSset.DeepCopy()
				// should have the expected claims
				wantUpdatedSset.Spec.VolumeClaimTemplates = tt.args.expectedSset.Spec.VolumeClaimTemplates
				// should have the owner labels
				setOwnerLabels(ls, ownership, wantUpdatedSset)

				// the annotation written by the operator must be accepted when parsed back
				gvk, err := apiutil.GVKForObject(&retrievedLS, clientgoscheme.Scheme)
				require.NoError(t, err)
				annotation := "logstash.k8s.elastic.co/recreate-" + tt.args.actualSset.Name
				annotations, err := recreationAnnotations(&retrievedLS, gvk.Kind)
				require.NoError(t, err)
				require.Len(t, annotations, 1)
				toRecreate, err := parseRecreation(&retrievedLS, gvk.Kind, ownership, annotation, annotations[annotation])
				require.NoError(t, err)
				require.Equal(t, *wantUpdatedSset, toRecreate)
			} else {
				require.Empty(t, retrievedLS.Annotations)
			}
		})
	}
}

func Test_needsRecreate(t *testing.T) {
	type args struct {
		expectedSset appsv1.StatefulSet
		actualSset   appsv1.StatefulSet
	}
	tests := []struct {
		name string
		args args
		want bool
	}{
		{
			name: "requested storage increase in the 2nd claim: recreate",
			args: args{
				expectedSset: withClaims(sampleSset, sampleClaim, withStorageReq(sampleClaim2, "3Gi")),
				actualSset:   withClaims(sampleSset, sampleClaim, sampleClaim2),
			},
			want: true,
		},
		{
			name: "no claim in the StatefulSet",
			args: args{
				expectedSset: sampleSset,
				actualSset:   sampleSset,
			},
			want: false,
		},
		{
			name: "no change in the claim",
			args: args{
				expectedSset: withClaims(sampleSset, sampleClaim),
				actualSset:   withClaims(sampleSset, sampleClaim),
			},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := needsRecreate(tt.args.expectedSset, tt.args.actualSset)
			if got != tt.want {
				t.Errorf("needsRecreate() got = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_recreateStatefulSets(t *testing.T) {
	controllerscheme.SetupScheme()
	es := func() *esv1.Elasticsearch {
		return &esv1.Elasticsearch{Namespace: "ns", Name: "es", UID: "es-uid", Kind: esv1.Kind}
	}
	withAnnotation := func(es *esv1.Elasticsearch, key, value string) *esv1.Elasticsearch {
		if es.Annotations == nil {
			es.Annotations = map[string]string{}
		}
		es.Annotations[key] = value
		return es
	}

	invalidEvent := func(annotation, reason string) string {
		return fmt.Sprintf("Warning Validation Removed invalid StatefulSet recreation annotation %s: %s", annotation, reason)
	}
	toJSON := func(sset *appsv1.StatefulSet) string {
		b, err := json.Marshal(sset)
		require.NoError(t, err)
		return string(b)
	}
	controlledByES := func(sset *appsv1.StatefulSet) *appsv1.StatefulSet {
		require.NoError(t, controllerutil.SetControllerReference(es(), sset, clientgoscheme.Scheme))
		return sset
	}

	// in this test, StatefulSets of the ES resource are named sset*
	ownership := StatefulSetOwnership{
		OwnerNameLabel:            label.ClusterNameLabelName,
		StatefulSetNameLabel:      label.StatefulSetNameLabelName,
		StatefulSetNameInSelector: true,
		IsOwnedName:               func(ssetName string) bool { return strings.HasPrefix(ssetName, "sset") },
	}
	esNameLabels := func() map[string]string { return map[string]string{label.ClusterNameLabelName: "es"} }

	sset1 := controlledByES(&appsv1.StatefulSet{Namespace: "ns", Name: "sset1", UID: "sset1-uid", Labels: esNameLabels()})
	sset1JSON := toJSON(sset1)
	sset1DifferentUID := controlledByES(&appsv1.StatefulSet{Namespace: "ns", Name: "sset1", UID: "sset1-differentuid", Labels: esNameLabels()})
	pod1 := &corev1.Pod{Namespace: "ns", Name: "sset1-0", Labels: map[string]string{
		label.ClusterNameLabelName:     "es",
		label.StatefulSetNameLabelName: sset1.Name,
	}}
	pod1WithOwnerRef := pod1.DeepCopy()
	require.NoError(t, controllerutil.SetOwnerReference(es(), pod1WithOwnerRef, clientgoscheme.Scheme))
	// Pod of another cluster in the namespace, whose StatefulSet has the same name
	otherClusterPod := &corev1.Pod{Namespace: "ns", Name: "sset1-1", Labels: map[string]string{
		label.ClusterNameLabelName:     "other-es",
		label.StatefulSetNameLabelName: sset1.Name,
	}}

	sset2 := controlledByES(&appsv1.StatefulSet{Namespace: "ns", Name: "sset2", UID: "sset2-uid", Labels: esNameLabels()})
	sset2JSON := toJSON(sset2)

	// sset1 once recreated
	sset1Recreated := *controlledByES(&appsv1.StatefulSet{Namespace: "ns", Name: "sset1",
		Labels: map[string]string{label.ClusterNameLabelName: "es", label.StatefulSetNameLabelName: "sset1"},
		Spec: appsv1.StatefulSetSpec{Template: corev1.PodTemplateSpec{Labels: map[string]string{
			label.ClusterNameLabelName:     "es",
			label.StatefulSetNameLabelName: "sset1",
		}}}})

	// StatefulSet in the same namespace, labelled but not controlled by the ES resource
	foreignSset := &appsv1.StatefulSet{Namespace: "ns", Name: "sset-foreign", UID: "foreign-uid", Labels: esNameLabels()}
	foreignPod := &corev1.Pod{Namespace: "ns", Name: "sset-foreign-0", Labels: map[string]string{
		label.StatefulSetNameLabelName: foreignSset.Name,
	}}

	// StatefulSet in the same namespace, with a non-controller owner reference to the ES resource
	ownedNotControlledSset := &appsv1.StatefulSet{Namespace: "ns", Name: "sset-owned", UID: "owned-uid", Labels: esNameLabels()}
	require.NoError(t, controllerutil.SetOwnerReference(es(), ownedNotControlledSset, clientgoscheme.Scheme))
	ownedNotControlledPod := &corev1.Pod{Namespace: "ns", Name: "sset-owned-0", Labels: map[string]string{
		label.ClusterNameLabelName:     "es",
		label.StatefulSetNameLabelName: ownedNotControlledSset.Name,
	}}

	// StatefulSet in another namespace
	otherNamespaceSset := &appsv1.StatefulSet{Namespace: "other-ns", Name: "other-sset", UID: "other-sset-uid"}
	otherNamespacePod := &corev1.Pod{Namespace: "other-ns", Name: "other-sset-0", Labels: map[string]string{
		label.StatefulSetNameLabelName: otherNamespaceSset.Name,
	}}
	otherNamespaceJSON := toJSON(&appsv1.StatefulSet{Namespace: "other-ns", Name: "sset1", Labels: esNameLabels()})
	otherNamespaceSsetJSON := toJSON(otherNamespaceSset)
	foreignSsetJSON := toJSON(foreignSset)
	ownedNotControlledSsetJSON := toJSON(ownedNotControlledSset)
	mismatchedNameJSON := toJSON(&appsv1.StatefulSet{Namespace: "ns", Name: "sset2", Labels: esNameLabels()})
	outsideNamingSchemeJSON := toJSON(&appsv1.StatefulSet{Namespace: "ns", Name: "other", Labels: esNameLabels()})
	otherOwnerLabelJSON := toJSON(&appsv1.StatefulSet{Namespace: "ns", Name: "sset1",
		Labels: map[string]string{label.ClusterNameLabelName: "other-es"}})
	// selector and labels matching Pods of another cluster and another StatefulSet
	otherSsetLabels := func() map[string]string {
		return map[string]string{"app": "other", label.StatefulSetNameLabelName: "other-es-es-default"}
	}
	otherESExpression := metav1.LabelSelectorRequirement{
		Key: label.ClusterNameLabelName, Operator: metav1.LabelSelectorOpIn, Values: []string{"es", "other-es"},
	}
	unrestrictedSelectorJSON := toJSON(&appsv1.StatefulSet{Namespace: "ns", Name: "sset1",
		Labels: map[string]string{label.ClusterNameLabelName: "es", label.StatefulSetNameLabelName: "other-es-es-default"},
		Spec: appsv1.StatefulSetSpec{
			Selector: &metav1.LabelSelector{
				MatchLabels:      otherSsetLabels(),
				MatchExpressions: []metav1.LabelSelectorRequirement{otherESExpression},
			},
			Template: corev1.PodTemplateSpec{Labels: otherSsetLabels()},
		}})
	sset1LabelsWithOther := func() map[string]string {
		return map[string]string{"app": "other", label.ClusterNameLabelName: "es", label.StatefulSetNameLabelName: "sset1"}
	}
	sset1RecreatedFromUnrestrictedSelector := *controlledByES(&appsv1.StatefulSet{Namespace: "ns", Name: "sset1",
		Labels: map[string]string{label.ClusterNameLabelName: "es", label.StatefulSetNameLabelName: "sset1"},
		Spec: appsv1.StatefulSetSpec{
			Selector: &metav1.LabelSelector{
				MatchLabels:      sset1LabelsWithOther(),
				MatchExpressions: []metav1.LabelSelectorRequirement{otherESExpression},
			},
			Template: corev1.PodTemplateSpec{Labels: sset1LabelsWithOther()},
		}})
	// selector and Pod template with the owner name label of another resource
	otherESLabels := func() map[string]string { return map[string]string{label.ClusterNameLabelName: "other-es"} }
	otherOwnerSelectorJSON := toJSON(&appsv1.StatefulSet{Namespace: "ns", Name: "sset1", Labels: esNameLabels(),
		Spec: appsv1.StatefulSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: otherESLabels()},
			Template: corev1.PodTemplateSpec{Labels: otherESLabels()},
		}})
	sset1RecreatedWithSelector := sset1Recreated.DeepCopy()
	sset1RecreatedWithSelector.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{
		label.ClusterNameLabelName: "es", label.StatefulSetNameLabelName: "sset1",
	}}
	malformedJSON := "{not a StatefulSet"
	otherOwnerRefsJSON := toJSON(&appsv1.StatefulSet{Namespace: "ns", Name: "sset1", Labels: esNameLabels(),
		OwnerReferences: []metav1.OwnerReference{
			{APIVersion: "v1", Kind: "ConfigMap", Name: "other", UID: "other-uid", Controller: new(true)},
		}})

	type args struct {
		runtimeObjs []client.Object
		es          esv1.Elasticsearch
	}
	tests := []struct {
		name string
		args
		wantES          esv1.Elasticsearch
		wantSsets       []appsv1.StatefulSet
		wantPods        []corev1.Pod
		wantRecreations int
		wantEvents      []string
	}{
		{
			name:            "no annotation: nothing to do",
			runtimeObjs:     []client.Object{sset1, pod1},
			es:              *es(),
			wantES:          *es(),
			wantSsets:       []appsv1.StatefulSet{*sset1},
			wantPods:        []corev1.Pod{*pod1},
			wantRecreations: 0,
		},
		{
			name:            "StatefulSet to delete",
			runtimeObjs:     []client.Object{sset1, pod1}, // sset exists with the same UID
			es:              *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", sset1JSON),
			wantES:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", sset1JSON),
			wantSsets:       nil,                             // deleted
			wantPods:        []corev1.Pod{*pod1WithOwnerRef}, // owner ref set to the ES resource
			wantRecreations: 1,
		},
		{
			name:            "StatefulSet to delete: Pods of another resource with the same StatefulSet name untouched",
			runtimeObjs:     []client.Object{sset1, pod1, otherClusterPod},
			es:              *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", sset1JSON),
			wantES:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", sset1JSON),
			wantSsets:       nil,
			wantPods:        []corev1.Pod{*pod1WithOwnerRef, *otherClusterPod},
			wantRecreations: 1,
		},
		{
			name:        "StatefulSet to create",
			runtimeObjs: []client.Object{pod1}, // sset doesn't exist
			es:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", sset1JSON),
			wantES:      *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", sset1JSON),
			// created, no UUID due to how the fake client creates objects
			wantSsets:       []appsv1.StatefulSet{sset1Recreated},
			wantPods:        []corev1.Pod{*pod1}, // unmodified
			wantRecreations: 1,
		},
		{
			name:            "StatefulSet already recreated: remove the annotation",
			runtimeObjs:     []client.Object{sset1DifferentUID, pod1WithOwnerRef}, // sset recreated
			es:              *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", sset1JSON),
			wantES:          *es(),                                    // annotation removed
			wantSsets:       []appsv1.StatefulSet{*sset1DifferentUID}, // same
			wantPods:        []corev1.Pod{*pod1},                      // ownerRef removed
			wantRecreations: 0,
		},
		{
			name:        "multiple statefulsets to handle",
			runtimeObjs: []client.Object{sset1, sset2, pod1},
			es: *withAnnotation(withAnnotation(es(),
				"elasticsearch.k8s.elastic.co/recreate-sset1", sset1JSON),
				"elasticsearch.k8s.elastic.co/recreate-sset2", sset2JSON),
			wantES: *withAnnotation(withAnnotation(es(),
				"elasticsearch.k8s.elastic.co/recreate-sset1", sset1JSON),
				"elasticsearch.k8s.elastic.co/recreate-sset2", sset2JSON),
			wantSsets:       nil,
			wantPods:        []corev1.Pod{*pod1WithOwnerRef}, // owner ref set to the ES resource
			wantRecreations: 2,
		},
		{
			name:        "additional annotations are ignored",
			runtimeObjs: []client.Object{sset1DifferentUID, pod1}, // sset recreated
			es: *withAnnotation(withAnnotation(es(),
				"elasticsearch.k8s.elastic.co/recreate-sset1", sset1JSON),
				"another-annotation-key", sset2JSON),
			// sset annotation removed, other annotation preserved
			wantES:          *withAnnotation(es(), "another-annotation-key", sset2JSON),
			wantSsets:       []appsv1.StatefulSet{*sset1DifferentUID},
			wantPods:        []corev1.Pod{*pod1},
			wantRecreations: 0,
		},
		{
			name:        "StatefulSet in another namespace: annotation removed, nothing created",
			runtimeObjs: []client.Object{pod1},
			es:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", otherNamespaceJSON),
			wantES:      *es(),
			wantPods:    []corev1.Pod{*pod1},
			wantEvents: []string{invalidEvent("elasticsearch.k8s.elastic.co/recreate-sset1",
				`StatefulSet namespace does not match the namespace "ns" of the resource`)},
		},
		{
			name:        "existing StatefulSet in another namespace: annotation removed, StatefulSet and Pods untouched",
			runtimeObjs: []client.Object{otherNamespaceSset, otherNamespacePod},
			es:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-other-sset", otherNamespaceSsetJSON),
			wantES:      *es(),
			wantSsets:   []appsv1.StatefulSet{*otherNamespaceSset},
			wantPods:    []corev1.Pod{*otherNamespacePod},
			wantEvents: []string{invalidEvent("elasticsearch.k8s.elastic.co/recreate-other-sset",
				`StatefulSet namespace does not match the namespace "ns" of the resource`)},
		},
		{
			name:        "existing StatefulSet not controlled by the resource: annotation removed, StatefulSet and Pods untouched",
			runtimeObjs: []client.Object{foreignSset, foreignPod},
			es:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset-foreign", foreignSsetJSON),
			wantES:      *es(),
			wantSsets:   []appsv1.StatefulSet{*foreignSset},
			wantPods:    []corev1.Pod{*foreignPod},
			wantEvents: []string{invalidEvent("elasticsearch.k8s.elastic.co/recreate-sset-foreign",
				`StatefulSet "sset-foreign" is not controlled by the resource`)},
		},
		{
			name:        "existing StatefulSet with a non-controller owner reference to the resource: annotation removed, StatefulSet and Pods untouched",
			runtimeObjs: []client.Object{ownedNotControlledSset, ownedNotControlledPod},
			es:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset-owned", ownedNotControlledSsetJSON),
			wantES:      *es(),
			wantSsets:   []appsv1.StatefulSet{*ownedNotControlledSset},
			wantPods:    []corev1.Pod{*ownedNotControlledPod},
			wantEvents: []string{invalidEvent("elasticsearch.k8s.elastic.co/recreate-sset-owned",
				`StatefulSet "sset-owned" is not controlled by the resource`)},
		},
		{
			name:        "StatefulSet name not matching the annotation key: annotation removed, nothing created",
			runtimeObjs: []client.Object{pod1},
			es:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", mismatchedNameJSON),
			wantES:      *es(),
			wantPods:    []corev1.Pod{*pod1},
			wantEvents: []string{invalidEvent("elasticsearch.k8s.elastic.co/recreate-sset1",
				"StatefulSet name does not match the annotation key")},
		},
		{
			name:        "StatefulSet name not following the naming scheme of the resource: annotation removed, nothing created",
			runtimeObjs: []client.Object{pod1},
			es:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-other", outsideNamingSchemeJSON),
			wantES:      *es(),
			wantPods:    []corev1.Pod{*pod1},
			wantEvents: []string{invalidEvent("elasticsearch.k8s.elastic.co/recreate-other",
				"StatefulSet name does not follow the naming scheme of the resource")},
		},
		{
			name:        "annotation key without StatefulSet name: annotation removed, nothing created",
			runtimeObjs: []client.Object{pod1},
			es:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-", toJSON(&appsv1.StatefulSet{Namespace: "ns"})),
			wantES:      *es(),
			wantPods:    []corev1.Pod{*pod1},
			wantEvents:  []string{invalidEvent("elasticsearch.k8s.elastic.co/recreate-", "annotation key has no StatefulSet name")},
		},
		{
			name:        "malformed annotation: annotation removed, nothing created",
			runtimeObjs: []client.Object{pod1},
			es:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", malformedJSON),
			wantES:      *es(),
			wantPods:    []corev1.Pod{*pod1},
			wantEvents: []string{invalidEvent("elasticsearch.k8s.elastic.co/recreate-sset1",
				"annotation value is not a valid StatefulSet")},
		},
		{
			name:        "StatefulSet labelled with another resource name: annotation removed, nothing created",
			runtimeObjs: []client.Object{pod1},
			es:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", otherOwnerLabelJSON),
			wantES:      *es(),
			wantPods:    []corev1.Pod{*pod1},
			wantEvents: []string{invalidEvent("elasticsearch.k8s.elastic.co/recreate-sset1",
				"StatefulSet label elasticsearch.k8s.elastic.co/cluster-name does not match the name of the resource")},
		},
		{
			name:            "selector and Pod template labels are restricted to the resource and the StatefulSet",
			runtimeObjs:     []client.Object{pod1},
			es:              *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", unrestrictedSelectorJSON),
			wantES:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", unrestrictedSelectorJSON),
			wantSsets:       []appsv1.StatefulSet{sset1RecreatedFromUnrestrictedSelector},
			wantPods:        []corev1.Pod{*pod1},
			wantRecreations: 1,
		},
		{
			name:            "owner name label of another resource in the selector and Pod template is replaced",
			runtimeObjs:     []client.Object{pod1},
			es:              *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", otherOwnerSelectorJSON),
			wantES:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", otherOwnerSelectorJSON),
			wantSsets:       []appsv1.StatefulSet{*sset1RecreatedWithSelector},
			wantPods:        []corev1.Pod{*pod1},
			wantRecreations: 1,
		},
		{
			name:        "invalid annotation does not prevent valid ones from being handled",
			runtimeObjs: []client.Object{pod1},
			es: *withAnnotation(withAnnotation(es(),
				"elasticsearch.k8s.elastic.co/recreate-sset1", sset1JSON),
				"elasticsearch.k8s.elastic.co/recreate-x", otherNamespaceJSON),
			wantES:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", sset1JSON),
			wantSsets:       []appsv1.StatefulSet{sset1Recreated},
			wantPods:        []corev1.Pod{*pod1},
			wantRecreations: 1,
			wantEvents: []string{invalidEvent("elasticsearch.k8s.elastic.co/recreate-x",
				`StatefulSet namespace does not match the namespace "ns" of the resource`)},
		},
		{
			name:        "multiple invalid annotations: all removed, one event each",
			runtimeObjs: []client.Object{pod1},
			es: *withAnnotation(withAnnotation(es(),
				"elasticsearch.k8s.elastic.co/recreate-sset1", malformedJSON),
				"elasticsearch.k8s.elastic.co/recreate-x", otherNamespaceJSON),
			wantES:   *es(),
			wantPods: []corev1.Pod{*pod1},
			wantEvents: []string{
				invalidEvent("elasticsearch.k8s.elastic.co/recreate-sset1", "annotation value is not a valid StatefulSet"),
				invalidEvent("elasticsearch.k8s.elastic.co/recreate-x",
					`StatefulSet namespace does not match the namespace "ns" of the resource`),
			},
		},
		{
			name:            "owner references from the annotation are replaced by the resource controller reference",
			runtimeObjs:     []client.Object{pod1},
			es:              *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", otherOwnerRefsJSON),
			wantES:          *withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-sset1", otherOwnerRefsJSON),
			wantSsets:       []appsv1.StatefulSet{sset1Recreated},
			wantPods:        []corev1.Pod{*pod1},
			wantRecreations: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := tt.args.es
			k8sClient := k8s.NewFakeClient(append(tt.args.runtimeObjs, &es)...)

			recorder := toolsevents.NewFakeRecorder(10)

			got, err := RecreateStatefulSets(context.Background(), k8sClient, recorder, &es, ownership)
			require.NoError(t, err)
			require.Equal(t, tt.wantRecreations, got)
			events := make([]string, 0, len(recorder.Events))
			for len(recorder.Events) > 0 {
				events = append(events, <-recorder.Events)
			}
			require.ElementsMatch(t, tt.wantEvents, events)

			var retrievedES esv1.Elasticsearch
			err = k8sClient.Get(context.Background(), k8s.ExtractNamespacedName(&es), &retrievedES)
			require.NoError(t, err)
			comparison.RequireEqual(t, &tt.wantES, &retrievedES)

			var retrievedSsets appsv1.StatefulSetList
			err = k8sClient.List(context.Background(), &retrievedSsets)
			require.NoError(t, err)
			require.Len(t, retrievedSsets.Items, len(tt.wantSsets))
			for i := range tt.wantSsets {
				comparison.RequireEqual(t, &tt.wantSsets[i], &retrievedSsets.Items[i])
			}

			var retrievedPods corev1.PodList
			err = k8sClient.List(context.Background(), &retrievedPods)
			require.NoError(t, err)
			require.Len(t, retrievedPods.Items, len(tt.wantPods))
			for i := range tt.wantPods {
				comparison.RequireEqual(t, &tt.wantPods[i], &retrievedPods.Items[i])
			}
		})
	}
}

var (
	sampleEs = esv1.Elasticsearch{Namespace: "ns", Name: "es", UID: "es-uid", Kind: esv1.Kind}
	sset1    = appsv1.StatefulSet{Namespace: "ns", Name: "sset1", UID: "sset1-uid"}
	pod1     = corev1.Pod{Namespace: "ns", Name: "sset1-0", Labels: map[string]string{
		label.ClusterNameLabelName:     sampleEs.Name,
		label.StatefulSetNameLabelName: sset1.Name,
	}}
	pod2 = corev1.Pod{Namespace: "ns", Name: "sset1-1", Labels: map[string]string{
		label.ClusterNameLabelName:     sampleEs.Name,
		label.StatefulSetNameLabelName: sset1.Name,
	}}
	// Pod of another cluster in the namespace, whose StatefulSet has the same name
	otherClusterPod = corev1.Pod{Namespace: "ns", Name: "sset1-2", Labels: map[string]string{
		label.ClusterNameLabelName:     "other-es",
		label.StatefulSetNameLabelName: sset1.Name,
	}}
	sampleOwnership = StatefulSetOwnership{
		OwnerNameLabel:            label.ClusterNameLabelName,
		StatefulSetNameLabel:      label.StatefulSetNameLabelName,
		StatefulSetNameInSelector: true,
	}
	pod1WithOwnerRef = *pod1.DeepCopy()
	pod2WithOwnerRef = *pod2.DeepCopy()
)

func init() {
	controllerscheme.SetupScheme()
	if err := controllerutil.SetOwnerReference(&sampleEs, &pod1WithOwnerRef, clientgoscheme.Scheme); err != nil {
		panic(err)
	}
	if err := controllerutil.SetOwnerReference(&sampleEs, &pod2WithOwnerRef, clientgoscheme.Scheme); err != nil {
		panic(err)
	}
}

func Test_removeInvalidRecreation(t *testing.T) {
	annotation := "elasticsearch.k8s.elastic.co/recreate-sset1"
	es := esv1.Elasticsearch{Namespace: "ns", Name: "es", Kind: esv1.Kind,
		Annotations: map[string]string{annotation: "{}"}}
	tests := []struct {
		name            string
		patchErr        error
		wantErr         bool
		wantAnnotations map[string]string
		wantEvents      []string
	}{
		{
			name:            "annotation removed: Warning event emitted",
			wantAnnotations: nil,
			wantEvents: []string{"Warning Validation Removed invalid StatefulSet recreation annotation " +
				annotation + ": invalid"},
		},
		{
			name:            "annotation not removed: no event",
			patchErr:        apierrors.NewConflict(schema.GroupResource{}, es.Name, errors.New("conflict")),
			wantErr:         true,
			wantAnnotations: es.Annotations,
			wantEvents:      []string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k8sClient := k8s.NewFakeClientBuilder(es.DeepCopy()).WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
					if tt.patchErr != nil {
						return tt.patchErr
					}
					return c.Patch(ctx, obj, patch, opts...)
				},
			}).Build()
			recorder := toolsevents.NewFakeRecorder(10)

			owner := &esv1.Elasticsearch{}
			require.NoError(t, k8sClient.Get(t.Context(), k8s.ExtractNamespacedName(&es), owner))
			err := removeInvalidRecreation(t.Context(), k8sClient, recorder, owner, annotation, errors.New("invalid"))
			require.Equal(t, tt.wantErr, err != nil)

			var retrievedES esv1.Elasticsearch
			require.NoError(t, k8sClient.Get(t.Context(), k8s.ExtractNamespacedName(&es), &retrievedES))
			require.Equal(t, tt.wantAnnotations, retrievedES.Annotations)
			events := make([]string, 0, len(recorder.Events))
			for len(recorder.Events) > 0 {
				events = append(events, <-recorder.Events)
			}
			require.Equal(t, tt.wantEvents, events)
		})
	}
}

func Test_updatePodOwners(t *testing.T) {
	type args struct {
		k8sClient   k8s.Client
		es          esv1.Elasticsearch
		statefulSet appsv1.StatefulSet
	}
	tests := []struct {
		name     string
		args     args
		wantPods []corev1.Pod
	}{
		{
			name: "happy path: set an owner ref to the ES resource on all Pods for that StatefulSet",
			args: args{
				k8sClient:   k8s.NewFakeClient(&pod1, &pod2),
				es:          sampleEs,
				statefulSet: sset1,
			},
			wantPods: []corev1.Pod{pod1WithOwnerRef, pod2WithOwnerRef},
		},
		{
			name: "Pods of another resource with the same StatefulSet name: untouched",
			args: args{
				k8sClient:   k8s.NewFakeClient(&pod1, &otherClusterPod),
				es:          sampleEs,
				statefulSet: sset1,
			},
			wantPods: []corev1.Pod{pod1WithOwnerRef, otherClusterPod},
		},
		{
			name: "owner ref already set: the function is idempotent",
			args: args{
				k8sClient:   k8s.NewFakeClient(&pod1WithOwnerRef, &pod2WithOwnerRef),
				es:          sampleEs,
				statefulSet: sset1,
			},
			wantPods: []corev1.Pod{pod1WithOwnerRef, pod2WithOwnerRef},
		},
		{
			name: "one owner ref already set, one missing",
			args: args{
				k8sClient:   k8s.NewFakeClient(&pod1WithOwnerRef, &pod2),
				es:          sampleEs,
				statefulSet: sset1,
			},
			wantPods: []corev1.Pod{pod1WithOwnerRef, pod2WithOwnerRef},
		},
		{
			name: "no Pods: nothing to do",
			args: args{
				k8sClient:   k8s.NewFakeClient(),
				es:          sampleEs,
				statefulSet: sset1,
			},
			wantPods: []corev1.Pod{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := tt.args.es
			err := updatePodOwners(context.Background(), tt.args.k8sClient, &es, sampleOwnership, tt.args.statefulSet)
			require.NoError(t, err)

			var retrievedPods corev1.PodList
			err = tt.args.k8sClient.List(context.Background(), &retrievedPods)
			require.NoError(t, err)
			require.Len(t, retrievedPods.Items, len(tt.wantPods))
			for i := range tt.wantPods {
				comparison.RequireEqual(t, &tt.wantPods[i], &retrievedPods.Items[i])
			}
		})
	}
}

func withOwnerRef(pod corev1.Pod, ownerRef metav1.OwnerReference) *corev1.Pod {
	pod = *pod.DeepCopy()
	pod.OwnerReferences = append(pod.OwnerReferences, ownerRef)
	return &pod
}

func Test_removePodOwner(t *testing.T) {
	type args struct {
		k8sClient   k8s.Client
		es          esv1.Elasticsearch
		statefulSet appsv1.StatefulSet
	}
	tests := []struct {
		name     string
		args     args
		wantPods []corev1.Pod
	}{
		{
			name: "happy path: remove the owner ref from all Pods",
			args: args{
				k8sClient:   k8s.NewFakeClient(&pod1WithOwnerRef, &pod2WithOwnerRef),
				es:          sampleEs,
				statefulSet: sset1,
			},
			wantPods: []corev1.Pod{pod1, pod2},
		},
		{
			name: "Pods of another resource with the same StatefulSet name: untouched",
			args: args{
				k8sClient:   k8s.NewFakeClient(&pod1WithOwnerRef, withOwnerRef(otherClusterPod, pod1WithOwnerRef.OwnerReferences[0])),
				es:          sampleEs,
				statefulSet: sset1,
			},
			wantPods: []corev1.Pod{pod1, *withOwnerRef(otherClusterPod, pod1WithOwnerRef.OwnerReferences[0])},
		},
		{
			name: "owner refs already removed: function is idempotent",
			args: args{
				k8sClient:   k8s.NewFakeClient(&pod1, &pod2),
				es:          sampleEs,
				statefulSet: sset1,
			},
			wantPods: []corev1.Pod{pod1, pod2},
		},
		{
			name: "one owner ref already removed, the other not yet removed",
			args: args{
				k8sClient:   k8s.NewFakeClient(&pod1WithOwnerRef, &pod2),
				es:          sampleEs,
				statefulSet: sset1,
			},
			wantPods: []corev1.Pod{pod1, pod2},
		},
		{
			name: "no Pods: nothing to do",
			args: args{
				k8sClient:   k8s.NewFakeClient(),
				es:          sampleEs,
				statefulSet: sset1,
			},
			wantPods: []corev1.Pod{},
		},
		{
			name: "preserve existing unrelated owner refs",
			args: args{
				k8sClient: k8s.NewFakeClient(&pod1WithOwnerRef, withOwnerRef(pod2WithOwnerRef, metav1.OwnerReference{
					Kind: "kind",
					Name: "name",
					UID:  "uid",
				})),
				es:          sampleEs,
				statefulSet: sset1,
			},
			wantPods: []corev1.Pod{pod1, *withOwnerRef(pod2, metav1.OwnerReference{
				Kind: "kind",
				Name: "name",
				UID:  "uid",
			})},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es := tt.args.es
			err := removePodOwner(context.Background(), tt.args.k8sClient, &es, es.Kind, sampleOwnership, tt.args.statefulSet)
			require.NoError(t, err)

			var retrievedPods corev1.PodList
			err = tt.args.k8sClient.List(context.Background(), &retrievedPods)
			require.NoError(t, err)
			require.Len(t, retrievedPods.Items, len(tt.wantPods))
			for i := range tt.wantPods {
				comparison.RequireEqual(t, &tt.wantPods[i], &retrievedPods.Items[i])
			}
		})
	}
}
