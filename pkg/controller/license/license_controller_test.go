// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package license

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	toolsevents "k8s.io/client-go/tools/events"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/events"
	commonlicense "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/license"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/client"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/chrono"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	cachemock "github.com/elastic/cloud-on-k8s/v3/pkg/utils/test/mock"
)

func Test_nextReconcileRelativeTo(t *testing.T) {
	now := chrono.MustParseTime("2019-02-01")
	type args struct {
		expiry time.Time
		safety time.Duration
	}
	tests := []struct {
		name string
		args args
		want time.Duration
	}{
		{
			name: "no expiry found, retry after",
			args: args{
				expiry: time.Time{},
				safety: 30 * 24 * time.Hour,
			},
			want: minimumRetryInterval,
		},
		{
			name: "remaining time too short: requeue after minimum retry interval",
			args: args{
				expiry: chrono.MustParseTime("2019-02-02"),
				safety: 30 * 24 * time.Hour,
			},
			want: minimumRetryInterval,
		},
		{
			name: "ECK managed trial without expiry (unix epoch): requeue after minimum retry interval",
			args: args{
				expiry: time.Unix(0, 0),
				safety: 30 * 24 * time.Hour,
			},
			want: minimumRetryInterval,
		},
		{
			name: "expiry exactly at now + safety/2: requeue after minimum retry interval",
			args: args{
				expiry: now.Add(24 * time.Hour),
				safety: 48 * time.Hour,
			},
			want: minimumRetryInterval,
		},
		{
			name: "default: requeue after expiry - safety/2",
			args: args{
				expiry: chrono.MustParseTime("2019-02-03"),
				safety: 48 * time.Hour,
			},
			want: 24 * time.Hour,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := nextReconcileRelativeTo(now, tt.args.expiry, tt.args.safety); got != tt.want {
				t.Errorf("nextReconcileRelativeTo() = %v, want %v", got, tt.want)
			}
		})
	}
}

var cluster = &esv1.Elasticsearch{
	Name:      "cluster",
	Namespace: "namespace",
	Spec: esv1.ElasticsearchSpec{
		Version: "8.0.0",
	},
}

func enterpriseLicense(t *testing.T, licenseType client.ElasticsearchLicenseType, maxNodes int, expired bool) *corev1.Secret {
	t.Helper()
	expiry := time.Now().Add(31 * 24 * time.Hour)
	if expired {
		expiry = time.Now().Add(-24 * time.Hour)
	}
	license := commonlicense.EnterpriseLicense{
		License: commonlicense.LicenseSpec{
			ExpiryDateInMillis: expiry.Unix() * 1000,
			StartDateInMillis:  time.Now().Add(-1*time.Minute).Unix() * 1000,
			Type:               "enterprise",
			ClusterLicenses: []commonlicense.ElasticsearchLicense{
				{
					License: client.License{
						ExpiryDateInMillis: expiry.Unix() * 1000,
						StartDateInMillis:  time.Now().Add(-1*time.Minute).Unix() * 1000,
						Type:               string(licenseType),
						MaxNodes:           maxNodes,
						Signature:          "blah",
					},
				},
			},
		},
	}
	bytes, err := json.Marshal(license)
	require.NoError(t, err)
	return &corev1.Secret{
		Namespace: testOperatorNamespace,
		Name:      "eck-license",
		Labels:    commonlicense.LabelsForOperatorScope(license.License.Type),
		Data: map[string][]byte{
			commonlicense.FileName: bytes,
		},
	}
}

const testOperatorNamespace = "elastic-system"

func TestReconcileLicenses_reconcileInternal(t *testing.T) {
	existingClusterLicense := func() *corev1.Secret {
		return &corev1.Secret{
			Name:      esv1.LicenseSecretName("cluster"),
			Namespace: "namespace",
			Data:      map[string][]byte{commonlicense.FileName: []byte("{}")},
		}
	}
	malformedLicense := func() *corev1.Secret {
		return &corev1.Secret{
			Namespace: testOperatorNamespace,
			Name:      "malformed-license",
			Labels:    map[string]string{commonlicense.LicenseLabelScope: string(commonlicense.LicenseScopeOperator)},
			Data:      map[string][]byte{commonlicense.FileName: []byte("this is not a license")},
		}
	}
	failSecretList := &interceptor.Funcs{
		List: func(ctx context.Context, c crclient.WithWatch, list crclient.ObjectList, opts ...crclient.ListOption) error {
			if _, ok := list.(*corev1.SecretList); ok {
				return errors.New("simulated list failure")
			}
			return c.List(ctx, list, opts...)
		},
	}

	tests := []struct {
		name               string
		cluster            *esv1.Elasticsearch
		k8sResources       []crclient.Object
		interceptorFuncs   *interceptor.Funcs
		checkerErr         error
		wantErr            string
		wantClusterLicense bool
		wantRequeueAfter   bool
		// wantInvalidLicenseEvents is the number of InvalidLicense warning events expected
		wantInvalidLicenseEvents int
	}{
		{
			name:    "malformed license next to a valid license: report it and apply the cluster license",
			cluster: cluster,
			k8sResources: []crclient.Object{
				enterpriseLicense(t, client.ElasticsearchLicenseTypePlatinum, 1, false),
				malformedLicense(),
				cluster,
			},
			wantErr:                  "",
			wantClusterLicense:       true,
			wantRequeueAfter:         true,
			wantInvalidLicenseEvents: 1,
		},
		{
			name:    "error checking license validity: keep cluster license",
			cluster: cluster,
			k8sResources: []crclient.Object{
				enterpriseLicense(t, client.ElasticsearchLicenseTypePlatinum, 1, false),
				existingClusterLicense(),
				cluster,
			},
			checkerErr:         errors.New("simulated validity check failure"),
			wantErr:            "simulated validity check failure",
			wantClusterLicense: true,
			wantRequeueAfter:   false,
		},
		{
			name:    "error listing license secrets: keep cluster license",
			cluster: cluster,
			k8sResources: []crclient.Object{
				enterpriseLicense(t, client.ElasticsearchLicenseTypePlatinum, 1, false),
				existingClusterLicense(),
				cluster,
			},
			interceptorFuncs:   failSecretList,
			wantErr:            "simulated list failure",
			wantClusterLicense: true,
			wantRequeueAfter:   false,
		},
		{
			name:               "no existing license: nothing to do",
			cluster:            cluster,
			k8sResources:       []crclient.Object{cluster},
			wantErr:            "",
			wantClusterLicense: false,
			wantRequeueAfter:   false,
		},
		{
			name:    "no existing license but cluster license exists: delete cluster license",
			cluster: cluster,
			k8sResources: []crclient.Object{cluster, &corev1.Secret{
				Name:      esv1.LicenseSecretName("cluster"),
				Namespace: "namespace"}},
			wantErr:            "",
			wantClusterLicense: false,
			wantRequeueAfter:   false,
		},
		{
			name:    "existing gold matching license",
			cluster: cluster,
			k8sResources: []crclient.Object{
				enterpriseLicense(t, client.ElasticsearchLicenseTypeGold, 1, false),
				cluster,
			},
			wantErr:            "",
			wantClusterLicense: true,
			wantRequeueAfter:   true,
		},
		{
			name:    "existing platinum matching license",
			cluster: cluster,
			k8sResources: []crclient.Object{
				enterpriseLicense(t, client.ElasticsearchLicenseTypePlatinum, 1, false),
				cluster,
			},
			wantErr:            "",
			wantClusterLicense: true,
			wantRequeueAfter:   true,
		},
		{
			name:    "existing license expired",
			cluster: cluster,
			k8sResources: []crclient.Object{
				enterpriseLicense(t, client.ElasticsearchLicenseTypePlatinum, 1, true),
				cluster,
			},
			wantErr:            "",
			wantClusterLicense: false,
			wantRequeueAfter:   false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder := k8s.NewFakeClientBuilder(tt.k8sResources...)
			if tt.interceptorFuncs != nil {
				builder = builder.WithInterceptorFuncs(*tt.interceptorFuncs)
			}
			client := builder.Build()
			recorder := toolsevents.NewFakeRecorder(10)
			r := &ReconcileLicenses{
				Client:   client,
				checker:  commonlicense.MockLicenseChecker{EnterpriseEnabled: true, Err: tt.checkerErr},
				recorder: recorder,
			}
			nsn := k8s.ExtractNamespacedName(tt.cluster)
			res, err := r.reconcileInternal(t.Context(), reconcile.Request{NamespacedName: nsn}).Aggregate()
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}

			if tt.wantRequeueAfter {
				require.NotZero(t, res.RequeueAfter)
			}
			// verify that a cluster license was created
			// following the es naming convention
			licenseNsn := nsn
			licenseNsn.Name = esv1.LicenseSecretName(licenseNsn.Name)
			var license corev1.Secret
			err = client.Get(t.Context(), licenseNsn, &license)
			if !tt.wantClusterLicense {
				require.True(t, apierrors.IsNotFound(err))
			} else {
				require.NoError(t, err)
				require.NotEmpty(t, license.Data)
			}

			close(recorder.Events)
			var invalidLicenseEvents int
			for event := range recorder.Events {
				if strings.HasPrefix(event, corev1.EventTypeWarning+" "+events.EventReasonInvalidLicense) {
					invalidLicenseEvents++
				}
			}
			require.Equal(t, tt.wantInvalidLicenseEvents, invalidLicenseEvents)
		})
	}
}

func Test_namespaceFlipRequests(t *testing.T) {
	// the namespace whose selector match state just changed
	changedNS := &corev1.Namespace{Name: "ns-a"}

	operatorLicense := corev1.Secret{
		Name:      "eck-license",
		Namespace: changedNS.Name,
		Labels:    map[string]string{commonlicense.LicenseLabelScope: string(commonlicense.LicenseScopeOperator)},
	}
	esA := esv1.Elasticsearch{Name: "es-a", Namespace: "ns-a"}
	esB := esv1.Elasticsearch{Name: "es-b", Namespace: "ns-b"}

	tests := []struct {
		name           string
		licenseSecrets []corev1.Secret // license secrets in the changed namespace, listed from the cache
		secretListErr  error
		clusters       []esv1.Elasticsearch // clusters in the changed namespace, listed from the cache
		clusterListErr error
		clientClusters []crclient.Object // clusters visible to the filtering client
		want           []reconcile.Request
	}{
		{
			name:           "license in the changed namespace: reconcile all clusters visible to the client",
			licenseSecrets: []corev1.Secret{operatorLicense},
			clientClusters: []crclient.Object{esA.DeepCopy(), esB.DeepCopy()},
			want: []reconcile.Request{
				{Namespace: "ns-a", Name: "es-a"},
				{Namespace: "ns-b", Name: "es-b"},
			},
		},
		{
			name:     "no license in the changed namespace: reconcile only its clusters",
			clusters: []esv1.Elasticsearch{esA},
			// the filtering client must not be consulted here: this cluster must not show up
			clientClusters: []crclient.Object{esB.DeepCopy()},
			want: []reconcile.Request{
				{Namespace: "ns-a", Name: "es-a"},
			},
		},
		{
			name:          "error listing license secrets: drop the event",
			secretListErr: errors.New("cache not started"),
		},
		{
			name:           "error listing clusters: drop the event",
			clusterListErr: errors.New("cache not started"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ch := cachemock.NewCache(t)
			ch.On("List", mock.Anything, mock.AnythingOfType("*v1.SecretList"), mock.Anything).
				Run(func(args mock.Arguments) {
					// the license secret lookup must be scoped to the changed namespace and the operator license scope
					require.Contains(t, args.Get(2), crclient.InNamespace(changedNS.Name))
					require.Contains(t, args.Get(2), commonlicense.NewLicenseByScopeSelector(commonlicense.LicenseScopeOperator))
					args.Get(1).(*corev1.SecretList).Items = tt.licenseSecrets //nolint:forcetypeassert
				}).
				Return(tt.secretListErr)
			// the cluster list from the cache only happens when no license secret was found
			if tt.secretListErr == nil && len(tt.licenseSecrets) == 0 {
				ch.On("List", mock.Anything, mock.AnythingOfType("*v1.ElasticsearchList"), mock.Anything).
					Run(func(args mock.Arguments) {
						require.Contains(t, args.Get(2), crclient.InNamespace(changedNS.Name))
						args.Get(1).(*esv1.ElasticsearchList).Items = tt.clusters //nolint:forcetypeassert
					}).
					Return(tt.clusterListErr)
			}

			reqs := namespaceFlipRequests(ch, k8s.NewFakeClient(tt.clientClusters...), logr.Discard())(context.Background(), changedNS)

			require.ElementsMatch(t, tt.want, reqs)
		})
	}
}
