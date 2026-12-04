// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package logstash

import (
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func Test_orderClaimsLike(t *testing.T) {
	pvc := func(name string) corev1.PersistentVolumeClaim {
		return corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: name}}
	}
	names := func(cs []corev1.PersistentVolumeClaim) []string {
		var out []string
		for _, c := range cs {
			out = append(out, c.Name)
		}
		return out
	}
	// effective claims [pq, logstash-data] -> [logstash-data, pq]: existing order kept
	got := orderClaimsLike([]corev1.PersistentVolumeClaim{pvc("logstash-data"), pvc("pq")}, []corev1.PersistentVolumeClaim{pvc("pq"), pvc("logstash-data")})
	require.Equal(t, []string{"pq", "logstash-data"}, names(got))
	// different sets: unchanged
	got = orderClaimsLike([]corev1.PersistentVolumeClaim{pvc("a"), pvc("b")}, []corev1.PersistentVolumeClaim{pvc("b"), pvc("c")})
	require.Equal(t, []string{"a", "b"}, names(got))
	// length mismatch: unchanged
	got = orderClaimsLike([]corev1.PersistentVolumeClaim{pvc("a")}, nil)
	require.Equal(t, []string{"a"}, names(got))
}
