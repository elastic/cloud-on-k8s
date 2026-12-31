// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package license

import (
	"context"
	"crypto/x509"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/chrono"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

const testNS = "test-system"

func TestChecker_EnterpriseFeaturesEnabled(t *testing.T) {
	ctx := t.Context()
	privKey, err := x509.ParsePKCS1PrivateKey(privateKeyFixture)
	require.NoError(t, err)

	validLicenseFixture := licenseFixtureV3
	validLicenseFixture.License.ExpiryDateInMillis = chrono.ToMillis(time.Now().Add(1 * time.Hour))

	signatureBytes, err := NewSigner(privKey).Sign(validLicenseFixture)
	require.NoError(t, err)

	trialState, err := NewTrialState()
	require.NoError(t, err)
	validTrialLicenseFixture := emptyTrialLicenseFixture
	require.NoError(t, trialState.InitTrialLicense(ctx, &validTrialLicenseFixture))

	validLegacyTrialFixture := EnterpriseLicense{
		License: LicenseSpec{
			Type: LicenseTypeLegacyTrial,
		},
	}
	require.NoError(t, trialState.InitTrialLicense(ctx, &validLegacyTrialFixture))

	expiredTrialLicense := validTrialLicenseFixture
	expiredTrialLicense.License.ExpiryDateInMillis = chrono.ToMillis(time.Now().Add(-1 * time.Hour))
	expiredTrialSignatureBytes, err := NewSigner(trialState.privateKey).Sign(expiredTrialLicense)
	require.NoError(t, err)

	statusSecret, err := ExpectedTrialStatus(testNS, types.NamespacedName{}, trialState)
	require.NoError(t, err)

	type fields struct {
		initialObjects []client.Object
		publicKey      []byte
	}
	tests := []struct {
		name    string
		fields  fields
		want    bool
		wantErr bool
	}{
		{
			name: "valid license: OK",
			fields: fields{
				initialObjects: asClientObjects(validLicenseFixture, signatureBytes),
				publicKey:      publicKeyBytesFixture(t),
			},
			want: true,
		},
		{
			name: "valid trial: OK",
			fields: fields{
				initialObjects: []client.Object{asClientObject(validTrialLicenseFixture), &statusSecret},
			},
			want:    true,
			wantErr: false,
		},
		{
			name: "valid legacy trial: OK",
			fields: fields{
				initialObjects: []client.Object{asClientObject(validTrialLicenseFixture), &statusSecret},
			},
			want:    true,
			wantErr: false,
		},
		{
			name: "invalid trial: FAIL",
			fields: fields{
				initialObjects: []client.Object{asClientObject(emptyTrialLicenseFixture), &statusSecret},
			},
			want:    false,
			wantErr: false,
		},
		{
			name: "expired trial: FAIL",
			fields: fields{
				initialObjects: append(asClientObjects(expiredTrialLicense, expiredTrialSignatureBytes), &statusSecret),
			},
			want:    false,
			wantErr: false,
		},
		{
			name: "invalid signature: FAIL",
			fields: fields{
				initialObjects: asClientObjects(validLicenseFixture, []byte{}),
				publicKey:      publicKeyBytesFixture(t),
			},
			want:    false,
			wantErr: false,
		},
		{
			name: "no public key: FAIL",
			fields: fields{
				initialObjects: asClientObjects(validLicenseFixture, signatureBytes),
			},
			want:    false,
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lc := &checker{
				k8sClient:         k8s.NewFakeClient(tt.fields.initialObjects...),
				operatorNamespace: testNS,
				publicKey:         tt.fields.publicKey,
			}
			got, err := lc.EnterpriseFeaturesEnabled(t.Context())
			if (err != nil) != tt.wantErr {
				t.Errorf("Checker.EnterpriseFeaturesEnabled() err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("Checker.EnterpriseFeaturesEnabled() = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_CurrentEnterpriseLicense(t *testing.T) {
	privKey, err := x509.ParsePKCS1PrivateKey(privateKeyFixture)
	require.NoError(t, err)

	validLicenseFixture := licenseFixtureV3
	validLicenseFixture.License.ExpiryDateInMillis = chrono.ToMillis(time.Now().Add(1 * time.Hour))
	signatureBytes, err := NewSigner(privKey).Sign(validLicenseFixture)
	require.NoError(t, err)
	validLicense := asClientObjects(validLicenseFixture, signatureBytes)

	trialState, err := NewTrialState()
	require.NoError(t, err)
	validTrialLicenseFixture := emptyTrialLicenseFixture
	require.NoError(t, trialState.InitTrialLicense(t.Context(), &validTrialLicenseFixture))
	validTrialLicense := asClientObject(validTrialLicenseFixture)
	// an expired ECK managed trial: rejected on its validity period before the trial status secret is read
	expiredTrialLicenseFixture := validTrialLicenseFixture
	expiredTrialLicenseFixture.License.ExpiryDateInMillis = chrono.ToMillis(time.Now().Add(-1 * time.Hour))
	expiredTrialLicense := asClientObject(expiredTrialLicenseFixture)

	statusSecret, err := ExpectedTrialStatus(testNS, types.NamespacedName{}, trialState)
	require.NoError(t, err)

	// a license that is not managed by ECK but uses the legacy trial type: validated with the operator public key
	legacyTrialFixture := validLicenseFixture
	legacyTrialFixture.License.Type = LicenseTypeLegacyTrial
	legacyTrialSignature, err := NewSigner(privKey).Sign(legacyTrialFixture)
	require.NoError(t, err)
	validLegacyTrialLicense := asClientObject(withSignature(legacyTrialFixture, legacyTrialSignature))

	failSecretList := &interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*corev1.SecretList); ok {
				return errors.New("simulated list failure")
			}
			return c.List(ctx, list, opts...)
		},
	}

	// an unparseable license secret in the operator namespace
	invalidLicense := &corev1.Secret{
		Namespace: "test-system",
		Name:      "malformed-license",
		Labels:    map[string]string{LicenseLabelScope: string(LicenseScopeOperator)},
		Data:      map[string][]byte{FileName: []byte("this is not a license")},
	}

	type fields struct {
		initialObjects    []client.Object
		interceptorFuncs  *interceptor.Funcs
		operatorNamespace string
		publicKey         []byte
	}

	tests := []struct {
		name     string
		fields   fields
		want     bool
		wantErr  bool
		wantType OperatorLicenseType
	}{
		{
			name: "error listing license secrets: FAIL",
			fields: fields{
				initialObjects:    validLicense,
				interceptorFuncs:  failSecretList,
				operatorNamespace: "test-system",
				publicKey:         publicKeyBytesFixture(t),
			},
			want:    false,
			wantErr: true,
		},
		{
			name: "validation error does not prevent a lower ranked valid license from being used: OK",
			fields: fields{
				// the ECK managed trial ranks first but cannot be validated without the trial status secret
				initialObjects:    []client.Object{validTrialLicense, validLegacyTrialLicense},
				operatorNamespace: "test-system",
				publicKey:         publicKeyBytesFixture(t),
			},
			want:     true,
			wantType: LicenseTypeLegacyTrial,
			wantErr:  false,
		},
		{
			name: "validation error without any valid license: FAIL",
			fields: fields{
				initialObjects:    []client.Object{validTrialLicense},
				operatorNamespace: "test-system",
				publicKey:         publicKeyBytesFixture(t),
			},
			want:    false,
			wantErr: true,
		},
		{
			name: "expired ECK managed trial without trial status secret: OK",
			fields: fields{
				initialObjects:    []client.Object{expiredTrialLicense},
				operatorNamespace: "test-system",
				publicKey:         publicKeyBytesFixture(t),
			},
			want:    false,
			wantErr: false,
		},
		{
			name: "get valid enterprise license: OK",
			fields: fields{
				initialObjects:    validLicense,
				operatorNamespace: "test-system",
				publicKey:         publicKeyBytesFixture(t),
			},
			want:     true,
			wantType: LicenseTypeEnterprise,
			wantErr:  false,
		},
		{
			name: "get valid trial enterprise license: OK",
			fields: fields{
				initialObjects:    []client.Object{validTrialLicense, &statusSecret},
				operatorNamespace: "test-system",
				publicKey:         publicKeyBytesFixture(t),
			},
			want:     true,
			wantType: LicenseTypeEnterpriseTrial,
			wantErr:  false,
		},
		{
			name: "get valid enterprise license among two licenses: OK",
			fields: fields{
				initialObjects:    []client.Object{validLicense[0], validTrialLicense},
				operatorNamespace: "test-system",
				publicKey:         publicKeyBytesFixture(t),
			},
			want:     true,
			wantType: LicenseTypeEnterprise,
			wantErr:  false,
		},
		{
			name: "no license: OK",
			fields: fields{
				initialObjects:    []client.Object{},
				operatorNamespace: "test-system",
			},
			want:    false,
			wantErr: false,
		},
		{
			name: "invalid public key: FAIL",
			fields: fields{
				initialObjects:    validLicense,
				operatorNamespace: "test-system",
				publicKey:         []byte("not a public key"),
			},
			want:    false,
			wantErr: true,
		},
		{
			name: "malformed license next to a valid enterprise license is ignored: OK",
			fields: fields{
				initialObjects:    []client.Object{validLicense[0], invalidLicense},
				operatorNamespace: "test-system",
				publicKey:         publicKeyBytesFixture(t),
			},
			want:     true,
			wantType: LicenseTypeEnterprise,
			wantErr:  false,
		},
		{
			name: "malformed license only: OK",
			fields: fields{
				initialObjects:    []client.Object{invalidLicense},
				operatorNamespace: "test-system",
				publicKey:         publicKeyBytesFixture(t),
			},
			want:    false,
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder := k8s.NewFakeClientBuilder(tt.fields.initialObjects...)
			if tt.fields.interceptorFuncs != nil {
				builder = builder.WithInterceptorFuncs(*tt.fields.interceptorFuncs)
			}
			lc := &checker{
				k8sClient:         builder.Build(),
				operatorNamespace: tt.fields.operatorNamespace,
				publicKey:         tt.fields.publicKey,
			}
			got, err := lc.CurrentEnterpriseLicense(t.Context())
			if (err != nil) != tt.wantErr {
				t.Errorf("Checker.CurrentEnterpriseLicense() err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.want != (got != nil) {
				t.Errorf("Checker.CurrentEnterpriseLicense() = %v, want %v", got, tt.want)
			}
			if got != nil {
				require.Equal(t, tt.wantType, got.License.Type)
			}
		})
	}
}

func Test_ValidOperatorLicenseKey(t *testing.T) {
	privKey, err := x509.ParsePKCS1PrivateKey(privateKeyFixture)
	require.NoError(t, err)

	validLicenseFixture := licenseFixtureV3
	validLicenseFixture.License.ExpiryDateInMillis = chrono.ToMillis(time.Now().Add(1 * time.Hour))
	signatureBytes, err := NewSigner(privKey).Sign(validLicenseFixture)
	require.NoError(t, err)
	validLicense := asClientObjects(validLicenseFixture, signatureBytes)

	trialState, err := NewTrialState()
	require.NoError(t, err)
	validTrialLicenseFixture := emptyTrialLicenseFixture
	require.NoError(t, trialState.InitTrialLicense(t.Context(), &validTrialLicenseFixture))
	validTrialLicense := asClientObject(validTrialLicenseFixture)

	statusSecret, err := ExpectedTrialStatus(testNS, types.NamespacedName{}, trialState)
	require.NoError(t, err)

	type fields struct {
		initialObjects    []client.Object
		operatorNamespace string
		publicKey         []byte
	}

	tests := []struct {
		name     string
		fields   fields
		wantErr  bool
		wantType OperatorLicenseType
	}{
		{
			name: "get valid basic license: OK",
			fields: fields{
				initialObjects:    []client.Object{},
				operatorNamespace: "test-system",
			},
			wantType: LicenseTypeBasic,
			wantErr:  false,
		},
		{
			name: "get valid enterprise license: OK",
			fields: fields{
				initialObjects:    validLicense,
				operatorNamespace: "test-system",
				publicKey:         publicKeyBytesFixture(t),
			},
			wantType: LicenseTypeEnterprise,
			wantErr:  false,
		},
		{
			name: "get valid trial enterprise license: OK",
			fields: fields{
				initialObjects:    []client.Object{validTrialLicense, &statusSecret},
				operatorNamespace: "test-system",
				publicKey:         publicKeyBytesFixture(t),
			},
			wantType: LicenseTypeEnterpriseTrial,
			wantErr:  false,
		},
		{
			name: "get valid enterprise license among two licenses: OK",
			fields: fields{
				initialObjects:    []client.Object{validLicense[0], validTrialLicense},
				operatorNamespace: "test-system",
				publicKey:         publicKeyBytesFixture(t),
			},
			wantType: LicenseTypeEnterprise,
			wantErr:  false,
		},
		{
			name: "invalid public key: fallback to basic",
			fields: fields{
				initialObjects:    validLicense,
				operatorNamespace: "test-system",
				publicKey:         []byte("not a public key"),
			},
			wantType: LicenseTypeBasic,
			wantErr:  false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lc := &checker{
				k8sClient:         k8s.NewFakeClient(tt.fields.initialObjects...),
				operatorNamespace: tt.fields.operatorNamespace,
				publicKey:         tt.fields.publicKey,
			}
			licenseType, err := lc.ValidOperatorLicenseKeyType(t.Context())
			if (err != nil) != tt.wantErr {
				t.Errorf("Checker.ValidOperatorLicenseKeyType() err = %v, wantErr %v", err, tt.wantErr)
			}
			if licenseType != tt.wantType {
				t.Errorf("Checker.ValidOperatorLicenseKeyType() licenseType = %v, wantType %v", licenseType, tt.wantType)
			}
		})
	}
}

// Test_CurrentEnterpriseLicense_Renewal checks that a renewal replaces the current license only when it can be used,
// so that the expiry of the current license keeps signaling a failed renewal.
func Test_CurrentEnterpriseLicense_Renewal(t *testing.T) {
	privKey, err := x509.ParsePKCS1PrivateKey(privateKeyFixture)
	require.NoError(t, err)
	now := time.Now()

	signed := func(uid string, start, expiry time.Time, tamper bool) client.Object {
		l := licenseFixtureV3
		l.License.UID = uid
		l.License.StartDateInMillis = chrono.ToMillis(start)
		l.License.ExpiryDateInMillis = chrono.ToMillis(expiry)
		sig, err := NewSigner(privKey).Sign(l)
		require.NoError(t, err)
		if tamper {
			l.License.ExpiryDateInMillis += 1000
		}
		obj := asClientObject(withSignature(l, sig))
		obj.SetName(uid)
		return obj
	}
	current := func() client.Object {
		return signed("current", now.Add(-time.Hour), now.Add(24*time.Hour), false)
	}
	nextYear := now.Add(365 * 24 * time.Hour)

	tests := []struct {
		name    string
		renewal client.Object
		wantUID string
	}{
		{
			name:    "valid renewal replaces the current license",
			renewal: signed("renewal", now.Add(-time.Minute), nextYear, false),
			wantUID: "renewal",
		},
		{
			name:    "renewal with a bad signature keeps the current license",
			renewal: signed("renewal", now.Add(-time.Minute), nextYear, true),
			wantUID: "current",
		},
		{
			name:    "renewal that has not started keeps the current license",
			renewal: signed("renewal", now.Add(time.Hour), nextYear, false),
			wantUID: "current",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lc := &checker{
				k8sClient:         k8s.NewFakeClient(current(), tt.renewal),
				operatorNamespace: testNS,
				publicKey:         publicKeyBytesFixture(t),
			}
			got, err := lc.CurrentEnterpriseLicense(t.Context())
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, tt.wantUID, got.License.UID)
		})
	}
}
