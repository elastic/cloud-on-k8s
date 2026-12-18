// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package kibanaresource

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	kbv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1"
	kbv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1alpha1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/scheme"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

type recordedCall struct {
	Method string
	Path   string
	Query  string
	Auth   string
	Body   ApplyRequest
}

type mockKibanaServer struct {
	mu      sync.Mutex
	calls   []recordedCall
	handler func(w http.ResponseWriter, r *http.Request)
	server  *httptest.Server
}

func newMockKibanaServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *mockKibanaServer {
	t.Helper()
	m := &mockKibanaServer{handler: handler}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload ApplyRequest
		if r.Body != nil && r.Method == http.MethodPut {
			_ = json.NewDecoder(r.Body).Decode(&payload)
		}
		m.mu.Lock()
		m.calls = append(m.calls, recordedCall{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Auth:   r.Header.Get("Authorization"),
			Body:   payload,
		})
		m.mu.Unlock()
		if m.handler != nil {
			m.handler(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockKibanaServer) Calls() []recordedCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]recordedCall, len(m.calls))
	copy(out, m.calls)
	return out
}

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme.SetupScheme()
	s := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(s))
	require.NoError(t, kbv1.AddToScheme(s))
	require.NoError(t, kbv1alpha1.AddToScheme(s))
	return s
}

func greenKibana(ns, name string) *kbv1.Kibana {
	return &kbv1.Kibana{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Status: kbv1.KibanaStatus{
			DeploymentStatus: commonv1.DeploymentStatus{Health: commonv1.GreenHealth},
		},
	}
}

func newTestReconciler(t *testing.T, srv *mockKibanaServer, objs ...runtime.Object) (*Reconciler, k8s.Client) {
	t.Helper()
	fakeClient := fake.NewClientBuilder().
		WithScheme(testScheme(t)).
		WithRuntimeObjects(objs...).
		WithStatusSubresource(&kbv1alpha1.KibanaResource{}).
		Build()

	rec := &Reconciler{
		Client: fakeClient,
		ClientProvider: func(ctx context.Context, c k8s.Client, kb kbv1.Kibana, authSecretRef *kbv1alpha1.SecretKeyRef, resourceNamespace string) (KibanaClient, error) {
			authHeader := "Basic ZG9teTp0ZXN0"
			if authSecretRef != nil {
				var err error
				authHeader, err = resolveAuthHeader(ctx, c, kb, authSecretRef, resourceNamespace)
				if err != nil {
					return nil, err
				}
			}
			return NewHTTPKibanaClientWithURL(srv.server.URL, authHeader, srv.server.Client()), nil
		},
	}
	return rec, fakeClient
}

func TestReconcile_ApplySkipUpdateAndDelete(t *testing.T) {
	ctx := context.Background()
	srv := newMockKibanaServer(t, nil)

	res := &kbv1alpha1.KibanaResource{
		ObjectMeta: metav1.ObjectMeta{Namespace: "marketing", Name: "overview"},
		Spec: kbv1alpha1.KibanaResourceSpec{
			KibanaRef: kbv1alpha1.KibanaRef{Name: "prod-kb"},
			Kind:      "dashboard",
			ID:        "marketing-overview",
			Spaces:    []string{"marketing"},
			Body:      &runtime.RawExtension{Raw: []byte(`{"title":"Marketing Overview"}`)},
		},
	}

	rec, c := newTestReconciler(t, srv, greenKibana("marketing", "prod-kb"), res)
	req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "marketing", Name: "overview"}}

	// 1. Initial apply adds finalizer, calls PUT, sets AppliedHash and Phase=Applied.
	_, err := rec.Reconcile(ctx, req)
	require.NoError(t, err)
	require.Len(t, srv.Calls(), 1)
	assert.Equal(t, http.MethodPut, srv.Calls()[0].Method)
	assert.Equal(t, "/internal/resources/dashboard/marketing-overview", srv.Calls()[0].Path)
	assert.Equal(t, []string{"marketing"}, srv.Calls()[0].Body.Spaces)
	assert.True(t, srv.Calls()[0].Body.Managed)

	var updated kbv1alpha1.KibanaResource
	require.NoError(t, c.Get(ctx, req.NamespacedName, &updated))
	assert.Equal(t, kbv1alpha1.KibanaResourcePhaseApplied, updated.Status.Phase)
	assert.NotEmpty(t, updated.Status.AppliedHash)
	assert.Contains(t, updated.Finalizers, cleanupFinalizer)

	// 2. Reconciling unchanged resource is a no-op (no second HTTP call).
	_, err = rec.Reconcile(ctx, req)
	require.NoError(t, err)
	assert.Len(t, srv.Calls(), 1)

	// 3. Updating body triggers a new PUT and updates AppliedHash.
	oldHash := updated.Status.AppliedHash
	updated.Spec.Body = &runtime.RawExtension{Raw: []byte(`{"title":"Marketing Overview v2"}`)}
	require.NoError(t, c.Update(ctx, &updated))
	_, err = rec.Reconcile(ctx, req)
	require.NoError(t, err)
	assert.Len(t, srv.Calls(), 2)
	require.NoError(t, c.Get(ctx, req.NamespacedName, &updated))
	assert.NotEqual(t, oldHash, updated.Status.AppliedHash)

	// 4. Deleting the CR invokes finalizer → DELETE /internal/resources/dashboard/marketing-overview?spaces=marketing.
	require.NoError(t, c.Delete(ctx, &updated))
	_, err = rec.Reconcile(ctx, req)
	require.NoError(t, err)
	require.Len(t, srv.Calls(), 3)
	assert.Equal(t, http.MethodDelete, srv.Calls()[2].Method)
	assert.Equal(t, "/internal/resources/dashboard/marketing-overview", srv.Calls()[2].Path)
	assert.Equal(t, "spaces=marketing", srv.Calls()[2].Query)
}

func TestReconcile_ConfigMapRefAndAuthSecretRef(t *testing.T) {
	ctx := context.Background()
	srv := newMockKibanaServer(t, nil)

	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "dv-cm"},
		Data:       map[string]string{"logs.json": `{"title":"logs-*","name":"Logs"}`},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "team-a-apikey"},
		Data:       map[string][]byte{"apiKey": []byte("dGVhbS1hLWtleQ==")},
	}
	res := &kbv1alpha1.KibanaResource{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "logs-dv"},
		Spec: kbv1alpha1.KibanaResourceSpec{
			KibanaRef:     kbv1alpha1.KibanaRef{Name: "prod-kb"},
			Kind:          "data_view",
			ID:            "logs-dv",
			ConfigMapRef:  &kbv1alpha1.ConfigMapKeyRef{Name: "dv-cm", Key: "logs.json"},
			AuthSecretRef: &kbv1alpha1.SecretKeyRef{Name: "team-a-apikey"},
		},
	}

	rec, _ := newTestReconciler(t, srv, greenKibana("team-a", "prod-kb"), cm, secret, res)
	_, err := rec.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "team-a", Name: "logs-dv"}})
	require.NoError(t, err)
	require.Len(t, srv.Calls(), 1)
	assert.Equal(t, "ApiKey dGVhbS1hLWtleQ==", srv.Calls()[0].Auth)
	assert.JSONEq(t, `{"title":"logs-*","name":"Logs"}`, string(srv.Calls()[0].Body.Body))
}

func TestReconcile_PermanentVsTransientErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("400 validation error marks Failed without error requeue", func(t *testing.T) {
		srv := newMockKibanaServer(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "invalid dashboard schema", http.StatusBadRequest)
		})
		res := &kbv1alpha1.KibanaResource{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "bad-dash"},
			Spec: kbv1alpha1.KibanaResourceSpec{
				KibanaRef: kbv1alpha1.KibanaRef{Name: "kb"},
				Kind:      "dashboard",
				ID:        "bad",
				Body:      &runtime.RawExtension{Raw: []byte(`{"invalid":true}`)},
			},
		}
		rec, c := newTestReconciler(t, srv, greenKibana("default", "kb"), res)
		_, err := rec.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "bad-dash"}})
		require.NoError(t, err)

		var got kbv1alpha1.KibanaResource
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "default", Name: "bad-dash"}, &got))
		assert.Equal(t, kbv1alpha1.KibanaResourcePhaseFailed, got.Status.Phase)
		require.Len(t, got.Status.Conditions, 1)
		assert.Contains(t, got.Status.Conditions[0].Message, "invalid dashboard schema")
	})

	t.Run("503 transient error marks Failed and returns error for backoff requeue", func(t *testing.T) {
		srv := newMockKibanaServer(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "kibana starting up", http.StatusServiceUnavailable)
		})
		res := &kbv1alpha1.KibanaResource{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "retry-dash"},
			Spec: kbv1alpha1.KibanaResourceSpec{
				KibanaRef: kbv1alpha1.KibanaRef{Name: "kb"},
				Kind:      "dashboard",
				ID:        "retry",
				Body:      &runtime.RawExtension{Raw: []byte(`{"title":"ok"}`)},
			},
		}
		rec, _ := newTestReconciler(t, srv, greenKibana("default", "kb"), res)
		_, err := rec.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "retry-dash"}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "503")
	})
}
