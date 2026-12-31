// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package license

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	commonlicense "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/license"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/client"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/chrono"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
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
	licenseInOtherNamespace := func() *corev1.Secret {
		sec := enterpriseLicense(t, client.ElasticsearchLicenseTypePlatinum, 1, false)
		sec.Namespace = "tenant"
		return sec
	}

	tests := []struct {
		name               string
		cluster            *esv1.Elasticsearch
		k8sResources       []crclient.Object
		wantErr            string
		wantClusterLicense bool
		wantRequeueAfter   bool
	}{
		{
			name:    "license outside the operator namespace is ignored: delete cluster license",
			cluster: cluster,
			k8sResources: []crclient.Object{
				licenseInOtherNamespace(),
				&corev1.Secret{
					Name:      esv1.LicenseSecretName("cluster"),
					Namespace: "namespace",
					Data:      map[string][]byte{commonlicense.FileName: []byte("{}")},
				},
				cluster,
			},
			wantErr:            "",
			wantClusterLicense: false,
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
			client := k8s.NewFakeClient(tt.k8sResources...)
			r := &ReconcileLicenses{
				Client:            client,
				OperatorNamespace: testOperatorNamespace,
				checker:           commonlicense.MockLicenseChecker{EnterpriseEnabled: true},
			}
			nsn := k8s.ExtractNamespacedName(tt.cluster)
			res, err := r.reconcileInternal(context.Background(), reconcile.Request{NamespacedName: nsn}).Aggregate()
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)

			if tt.wantRequeueAfter {
				require.NotZero(t, res.RequeueAfter)
			}
			// verify that a cluster license was created
			// following the es naming convention
			licenseNsn := nsn
			licenseNsn.Name = esv1.LicenseSecretName(licenseNsn.Name)
			var license corev1.Secret
			err = client.Get(context.Background(), licenseNsn, &license)
			if !tt.wantClusterLicense {
				require.True(t, apierrors.IsNotFound(err))
			} else {
				require.NoError(t, err)
				require.NotEmpty(t, license.Data)
			}
		})
	}
}

func Test_licenseSecretRequests(t *testing.T) {
	es := &esv1.Elasticsearch{Name: "es", Namespace: "ns"}
	operatorLicense := func(namespace string) *corev1.Secret {
		return &corev1.Secret{
			Namespace: namespace,
			Name:      "eck-license",
			Labels:    map[string]string{commonlicense.LicenseLabelScope: string(commonlicense.LicenseScopeOperator)},
		}
	}

	tests := []struct {
		name         string
		secret       *corev1.Secret
		wantRequests []reconcile.Request
	}{
		{
			name:         "operator license in the operator namespace: reconcile all clusters",
			secret:       operatorLicense(testOperatorNamespace),
			wantRequests: []reconcile.Request{{NamespacedName: k8s.ExtractNamespacedName(es)}},
		},
		{
			name:   "operator license outside the operator namespace: ignore it",
			secret: operatorLicense("tenant"),
		},
		{
			name:   "unrelated secret in the operator namespace: ignore it",
			secret: &corev1.Secret{Namespace: testOperatorNamespace, Name: "unrelated"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var clusterLists int
			c := k8s.NewFakeClientBuilder(es).WithInterceptorFuncs(interceptor.Funcs{
				List: func(ctx context.Context, c crclient.WithWatch, list crclient.ObjectList, opts ...crclient.ListOption) error {
					clusterLists++
					return c.List(ctx, list, opts...)
				},
			}).Build()

			got := licenseSecretRequests(c, testOperatorNamespace, logr.Discard())(t.Context(), tt.secret)

			require.ElementsMatch(t, tt.wantRequests, got)
			// clusters must only be listed for operator licenses in the operator namespace
			require.Equal(t, len(tt.wantRequests) > 0, clusterLists > 0)
		})
	}
}
