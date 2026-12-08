// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package stateful

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	toolsevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/comparison"
	controllerscheme "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/scheme"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/label"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

func Test_isStatefulSetNameOf(t *testing.T) {
	tests := []struct {
		name     string
		ssetName string
		want     bool
	}{
		{name: "StatefulSet of a nodeSet", ssetName: "es-es-default", want: true},
		{name: "StatefulSet of a nodeSet removed from the specification", ssetName: "es-es-removed", want: true},
		{name: "prefix without nodeSet name", ssetName: "es-es-", want: false},
		{name: "cluster name and suffix only", ssetName: "es-es", want: false},
		{name: "StatefulSet of another cluster", ssetName: "other-es-es-default", want: false},
		{name: "StatefulSet of another cluster sharing the name start", ssetName: "es-other-es-default", want: false},
		{name: "name outside of the naming scheme", ssetName: "default", want: false},
		{name: "empty name", ssetName: "", want: false},
	}
	isOwnedName := isStatefulSetNameOf("es")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, isOwnedName(tt.ssetName))
		})
	}
}

func Test_recreateStatefulSets(t *testing.T) {
	controllerscheme.SetupScheme()
	es := func() *esv1.Elasticsearch {
		return &esv1.Elasticsearch{Namespace: "ns", Name: "es", UID: "es-uid", Kind: esv1.Kind}
	}
	withAnnotation := func(es *esv1.Elasticsearch, key, value string) *esv1.Elasticsearch {
		es.Annotations = map[string]string{key: value}
		return es
	}
	// StatefulSet with the labels set by the operator
	ssetOf := func(esName, ssetName string) appsv1.StatefulSet {
		nsn := k8s.ExtractNamespacedName(&esv1.Elasticsearch{Namespace: "ns", Name: esName})
		return appsv1.StatefulSet{Namespace: "ns", Name: ssetName, Labels: label.NewStatefulSetLabels(nsn, ssetName),
			Spec: appsv1.StatefulSetSpec{
				Selector: &metav1.LabelSelector{MatchLabels: label.NewStatefulSetLabels(nsn, ssetName)},
				Template: corev1.PodTemplateSpec{
					Labels: label.NewPodLabels(nsn, ssetName, version.From(9, 1, 0), nil, "https"),
				},
			}}
	}
	toJSON := func(sset appsv1.StatefulSet) string {
		b, err := json.Marshal(sset)
		require.NoError(t, err)
		return string(b)
	}

	// recreated with the same labels
	recreated := ssetOf("es", "es-es-default")
	require.NoError(t, controllerutil.SetControllerReference(es(), &recreated, clientgoscheme.Scheme))

	// StatefulSet without the StatefulSet name label on the StatefulSet and its selector
	withoutSsetNameLabel := ssetOf("es", "es-es-default")
	delete(withoutSsetNameLabel.Labels, label.StatefulSetNameLabelName)
	delete(withoutSsetNameLabel.Spec.Selector.MatchLabels, label.StatefulSetNameLabelName)

	tests := []struct {
		name            string
		es              *esv1.Elasticsearch
		wantES          *esv1.Elasticsearch
		wantSsets       []appsv1.StatefulSet
		wantRecreations int
		wantEvents      []string
	}{
		{
			name:            "StatefulSet of the cluster: recreated unchanged",
			es:              withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-es-es-default", toJSON(ssetOf("es", "es-es-default"))),
			wantES:          withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-es-es-default", toJSON(ssetOf("es", "es-es-default"))),
			wantSsets:       []appsv1.StatefulSet{recreated},
			wantRecreations: 1,
		},
		{
			name:            "StatefulSet name label missing from the StatefulSet and its selector: label added",
			es:              withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-es-es-default", toJSON(withoutSsetNameLabel)),
			wantES:          withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-es-es-default", toJSON(withoutSsetNameLabel)),
			wantSsets:       []appsv1.StatefulSet{recreated},
			wantRecreations: 1,
		},
		{
			name:   "StatefulSet name of another cluster: annotation removed, nothing created",
			es:     withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-other-es-default", toJSON(ssetOf("es", "other-es-default"))),
			wantES: es(),
			wantEvents: []string{"Warning Validation Removing invalid StatefulSet recreation annotation " +
				"elasticsearch.k8s.elastic.co/recreate-other-es-default: StatefulSet name does not follow the naming scheme of the resource"},
		},
		{
			name:   "StatefulSet labelled with another cluster: annotation removed, nothing created",
			es:     withAnnotation(es(), "elasticsearch.k8s.elastic.co/recreate-es-es-default", toJSON(ssetOf("other", "es-es-default"))),
			wantES: es(),
			wantEvents: []string{"Warning Validation Removing invalid StatefulSet recreation annotation " +
				"elasticsearch.k8s.elastic.co/recreate-es-es-default: StatefulSet label elasticsearch.k8s.elastic.co/cluster-name " +
				"does not match the name of the resource"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k8sClient := k8s.NewFakeClient(tt.es)
			recorder := toolsevents.NewFakeRecorder(10)

			es := tt.es.DeepCopy()
			got, err := recreateStatefulSets(t.Context(), k8sClient, recorder, es)
			require.NoError(t, err)
			require.Equal(t, tt.wantRecreations, got)
			events := make([]string, 0, len(recorder.Events))
			for len(recorder.Events) > 0 {
				events = append(events, <-recorder.Events)
			}
			require.ElementsMatch(t, tt.wantEvents, events)

			var retrievedES esv1.Elasticsearch
			require.NoError(t, k8sClient.Get(t.Context(), k8s.ExtractNamespacedName(tt.es), &retrievedES))
			comparison.RequireEqual(t, tt.wantES, &retrievedES)
			// the resource passed in is updated, so that later patches in the reconciliation do not conflict
			require.Equal(t, retrievedES.ResourceVersion, es.ResourceVersion)
			require.Equal(t, retrievedES.Annotations, es.Annotations)

			var retrievedSsets appsv1.StatefulSetList
			require.NoError(t, k8sClient.List(t.Context(), &retrievedSsets))
			require.Len(t, retrievedSsets.Items, len(tt.wantSsets))
			for i := range tt.wantSsets {
				comparison.RequireEqual(t, &tt.wantSsets[i], &retrievedSsets.Items[i])
			}
		})
	}
}
