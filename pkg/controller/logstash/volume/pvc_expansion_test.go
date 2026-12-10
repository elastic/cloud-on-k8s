// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package volume

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	toolsevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	logstashv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/logstash/v1alpha1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/comparison"
	controllerscheme "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/scheme"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/logstash/labels"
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
)

func withVolumeExpansion(sc storagev1.StorageClass) *storagev1.StorageClass {
	sc.AllowVolumeExpansion = new(true)
	return &sc
}

func withStorageReq(claim corev1.PersistentVolumeClaim, size string) corev1.PersistentVolumeClaim {
	c := claim.DeepCopy()
	c.Spec.Resources.Requests[corev1.ResourceStorage] = resource.MustParse(size)
	return *c
}

func Test_handleVolumeExpansion(t *testing.T) {
	controllerscheme.SetupScheme()
	ls := logstashv1alpha1.Logstash{
		Namespace: "ns", Name: "ls", UID: "ls-uid",
		Kind: logstashv1alpha1.Kind,
	}
	sset := appsv1.StatefulSet{
		Namespace: "ns", Name: "sample-sset",
		Spec: appsv1.StatefulSetSpec{
			Replicas:             new(int32(3)),
			VolumeClaimTemplates: []corev1.PersistentVolumeClaim{sampleClaim},
		},
	}
	require.NoError(t, controllerutil.SetControllerReference(&ls, &sset, clientgoscheme.Scheme))
	resizedSset := *sset.DeepCopy()
	resizedSset.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests[corev1.ResourceStorage] = resource.MustParse("3Gi")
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
		name         string
		args         args
		runtimeObjs  []client.Object
		expectedPVCs []corev1.PersistentVolumeClaim
		wantErr      bool
		wantRecreate bool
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
			runtimeObjs:  append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs: pvcsWithSize("3Gi", "3Gi", "3Gi"),
			wantRecreate: true,
		},
		{
			name: "2 pvcs left to resize",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           sset,
				validateStorageClass: true,
			},
			runtimeObjs:  append(pvcPtrs(pvcsWithSize("3Gi", "1Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs: pvcsWithSize("3Gi", "3Gi", "3Gi"),
			wantRecreate: true,
		},
		{
			name: "one pvc is missing: resize what's there, don't error out",
			args: args{
				expectedSset:         resizedSset,
				actualSset:           sset,
				validateStorageClass: true,
			},
			runtimeObjs:  append(pvcPtrs(pvcsWithSize("3Gi", "1Gi")), withVolumeExpansion(sampleStorageClass)),
			expectedPVCs: pvcsWithSize("3Gi", "3Gi"),
			wantRecreate: true,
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
			runtimeObjs:  append(pvcPtrs(pvcsWithSize("1Gi", "1Gi", "1Gi")), &sampleStorageClass), // no expansion
			expectedPVCs: pvcsWithSize("3Gi", "3Gi", "3Gi"),                                       // still resized
			wantRecreate: true,
			wantErr:      false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k8sClient := k8s.NewFakeClient(append(tt.runtimeObjs, ls.DeepCopy(), tt.args.actualSset.DeepCopy())...)
			var actualSset appsv1.StatefulSet
			require.NoError(t, k8sClient.Get(context.Background(), k8s.ExtractNamespacedName(&tt.args.actualSset), &actualSset))
			recreate, err := HandleVolumeExpansion(context.Background(), k8sClient, ls,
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

			// Logstash should be annotated with the sset to recreate
			var retrievedLS logstashv1alpha1.Logstash
			err = k8sClient.Get(context.Background(), k8s.ExtractNamespacedName(&ls), &retrievedLS)
			require.NoError(t, err)
			if tt.wantRecreate {
				require.Len(t, retrievedLS.Annotations, 1)
				wantUpdatedSset := tt.args.actualSset.DeepCopy()
				// should have the expected claims
				wantUpdatedSset.Spec.VolumeClaimTemplates = tt.args.expectedSset.Spec.VolumeClaimTemplates
			} else {
				require.Empty(t, retrievedLS.Annotations)
			}
		})
	}
}

func Test_RecreateStatefulSets(t *testing.T) {
	controllerscheme.SetupScheme()
	ls := func() *logstashv1alpha1.Logstash {
		return &logstashv1alpha1.Logstash{Namespace: "ns", Name: "ls", UID: "ls-uid", Kind: logstashv1alpha1.Kind}
	}
	withAnnotation := func(ls *logstashv1alpha1.Logstash, key, value string) *logstashv1alpha1.Logstash {
		ls.Annotations = map[string]string{key: value}
		return ls
	}
	toJSON := func(sset appsv1.StatefulSet) string {
		b, err := json.Marshal(sset)
		require.NoError(t, err)
		return string(b)
	}
	lsLabels := func() map[string]string { return map[string]string{labels.NameLabelName: "ls"} }

	recreated := appsv1.StatefulSet{Namespace: "ns", Name: "ls-ls", Labels: lsLabels(),
		Spec: appsv1.StatefulSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: lsLabels()},
			Template: corev1.PodTemplateSpec{Labels: map[string]string{
				labels.NameLabelName:            "ls",
				labels.StatefulSetNameLabelName: "ls-ls",
			}},
		}}
	require.NoError(t, controllerutil.SetControllerReference(ls(), &recreated, clientgoscheme.Scheme))

	// StatefulSet with the labels set by the operator
	ssetOf := func(owner *logstashv1alpha1.Logstash) appsv1.StatefulSet {
		return appsv1.StatefulSet{Namespace: "ns", Name: "ls-ls", Labels: labels.NewLabels(*owner),
			Spec: appsv1.StatefulSetSpec{
				Selector: &metav1.LabelSelector{MatchLabels: owner.GetIdentityLabels()},
				Template: corev1.PodTemplateSpec{Labels: owner.GetPodIdentityLabels()},
			}}
	}
	// recreated with the same labels
	recreatedUnchanged := ssetOf(ls())
	require.NoError(t, controllerutil.SetControllerReference(ls(), &recreatedUnchanged, clientgoscheme.Scheme))
	otherLS := &logstashv1alpha1.Logstash{Namespace: "ns", Name: "other"}

	tests := []struct {
		name            string
		ls              *logstashv1alpha1.Logstash
		wantLS          *logstashv1alpha1.Logstash
		wantSsets       []appsv1.StatefulSet
		wantRecreations int
		wantEvents      []string
	}{
		{
			name: "StatefulSet of the Logstash resource with an empty selector: Logstash labels added",
			ls: withAnnotation(ls(), "logstash.k8s.elastic.co/recreate-ls-ls", toJSON(appsv1.StatefulSet{
				Namespace: "ns", Name: "ls-ls", Labels: lsLabels(),
				Spec: appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{}},
			})),
			wantLS: withAnnotation(ls(), "logstash.k8s.elastic.co/recreate-ls-ls", toJSON(appsv1.StatefulSet{
				Namespace: "ns", Name: "ls-ls", Labels: lsLabels(),
				Spec: appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{}},
			})),
			wantSsets:       []appsv1.StatefulSet{recreated},
			wantRecreations: 1,
		},
		{
			name:            "StatefulSet of the Logstash resource with the operator labels: recreated unchanged",
			ls:              withAnnotation(ls(), "logstash.k8s.elastic.co/recreate-ls-ls", toJSON(ssetOf(ls()))),
			wantLS:          withAnnotation(ls(), "logstash.k8s.elastic.co/recreate-ls-ls", toJSON(ssetOf(ls()))),
			wantSsets:       []appsv1.StatefulSet{recreatedUnchanged},
			wantRecreations: 1,
		},
		{
			name:   "StatefulSet labelled with another Logstash resource: annotation removed, nothing created",
			ls:     withAnnotation(ls(), "logstash.k8s.elastic.co/recreate-ls-ls", toJSON(ssetOf(otherLS))),
			wantLS: ls(),
			wantEvents: []string{"Warning Validation Removing invalid StatefulSet recreation annotation " +
				"logstash.k8s.elastic.co/recreate-ls-ls: StatefulSet label logstash.k8s.elastic.co/name does not match the name of the resource"},
		},
		{
			name: "StatefulSet name other than the Logstash StatefulSet: annotation removed, nothing created",
			ls: withAnnotation(ls(), "logstash.k8s.elastic.co/recreate-other-ls", toJSON(appsv1.StatefulSet{
				Namespace: "ns", Name: "other-ls", Labels: lsLabels(),
			})),
			wantLS: ls(),
			wantEvents: []string{"Warning Validation Removing invalid StatefulSet recreation annotation " +
				"logstash.k8s.elastic.co/recreate-other-ls: StatefulSet name does not follow the naming scheme of the resource"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k8sClient := k8s.NewFakeClient(tt.ls)
			recorder := toolsevents.NewFakeRecorder(10)

			ls := tt.ls.DeepCopy()
			got, err := RecreateStatefulSets(t.Context(), k8sClient, recorder, ls)
			require.NoError(t, err)
			require.Equal(t, tt.wantRecreations, got)
			events := make([]string, 0, len(recorder.Events))
			for len(recorder.Events) > 0 {
				events = append(events, <-recorder.Events)
			}
			require.ElementsMatch(t, tt.wantEvents, events)

			var retrievedLS logstashv1alpha1.Logstash
			require.NoError(t, k8sClient.Get(t.Context(), k8s.ExtractNamespacedName(tt.ls), &retrievedLS))
			comparison.RequireEqual(t, tt.wantLS, &retrievedLS)
			// the resource passed in is updated, so that later patches in the reconciliation do not conflict
			require.Equal(t, retrievedLS.ResourceVersion, ls.ResourceVersion)
			require.Equal(t, retrievedLS.Annotations, ls.Annotations)

			var retrievedSsets appsv1.StatefulSetList
			require.NoError(t, k8sClient.List(t.Context(), &retrievedSsets))
			require.Len(t, retrievedSsets.Items, len(tt.wantSsets))
			for i := range tt.wantSsets {
				comparison.RequireEqual(t, &tt.wantSsets[i], &retrievedSsets.Items[i])
			}
		})
	}
}
