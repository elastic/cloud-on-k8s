// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package certificates

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"net"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/comparison"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/name"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

const (
	testPemPrivateKey = `
-----BEGIN RSA PRIVATE KEY-----
MIICXAIBAAKBgQCxoeCUW5KJxNPxMp+KmCxKLc1Zv9Ny+4CFqcUXVUYH69L3mQ7v
IWrJ9GBfcaA7BPQqUlWxWM+OCEQZH1EZNIuqRMNQVuIGCbz5UQ8w6tS0gcgdeGX7
J7jgCQ4RK3F/PuCM38QBLaHx988qG8NMc6VKErBjctCXFHQt14lerd5KpQIDAQAB
AoGAYrf6Hbk+mT5AI33k2Jt1kcweodBP7UkExkPxeuQzRVe0KVJw0EkcFhywKpr1
V5eLMrILWcJnpyHE5slWwtFHBG6a5fLaNtsBBtcAIfqTQ0Vfj5c6SzVaJv0Z5rOd
7gQF6isy3t3w9IF3We9wXQKzT6q5ypPGdm6fciKQ8RnzREkCQQDZwppKATqQ41/R
vhSj90fFifrGE6aVKC1hgSpxGQa4oIdsYYHwMzyhBmWW9Xv/R+fPyr8ZwPxp2c12
33QwOLPLAkEA0NNUb+z4ebVVHyvSwF5jhfJxigim+s49KuzJ1+A2RaSApGyBZiwS
rWvWkB471POAKUYt5ykIWVZ83zcceQiNTwJBAMJUFQZX5GDqWFc/zwGoKkeR49Yi
MTXIvf7Wmv6E++eFcnT461FlGAUHRV+bQQXGsItR/opIG7mGogIkVXa3E1MCQARX
AAA7eoZ9AEHflUeuLn9QJI/r0hyQQLEtrpwv6rDT1GCWaLII5HJ6NUFVf4TTcqxo
6vdM4QGKTJoO+SaCyP0CQFdpcxSAuzpFcKv0IlJ8XzS/cy+mweCMwyJ1PFEc4FX6
wg/HcAJWY60xZTJDFN+Qfx8ZQvBEin6c2/h+zZi5IVY=
-----END RSA PRIVATE KEY-----
`
)

// fixtures
var (
	testCA            *CA
	testRSAPrivateKey *rsa.PrivateKey
	cert, pemTLS      []byte
	testES            = esv1.Elasticsearch{Name: "test-es-name", Namespace: "test-namespace"}
	testSvc           = corev1.Service{
		Name:      "test-service",
		Namespace: "default",
		Spec: corev1.ServiceSpec{
			ClusterIP: "2.2.3.3",
		},
	}
)

func init() {
	var err error
	block, _ := pem.Decode([]byte(testPemPrivateKey))
	if testRSAPrivateKey, err = x509.ParsePKCS1PrivateKey(block.Bytes); err != nil {
		panic("Failed to parse private key: " + err.Error())
	}

	if testCA, err = NewSelfSignedCA(CABuilderOptions{
		Subject:    pkix.Name{CommonName: "test-common-name"},
		PrivateKey: testRSAPrivateKey,
	}); err != nil {
		panic("Failed to create new self signed CA: " + err.Error())
	}

	testCSRBytes, err := x509.CreateCertificateRequest(cryptorand.Reader, &x509.CertificateRequest{}, testRSAPrivateKey)
	if err != nil {
		panic("Failed to create CSR:" + err.Error())
	}
	testCSR, _ := x509.ParseCertificateRequest(testCSRBytes)

	validatedCertificateTemplate := createValidatedHTTPCertificateTemplate(
		k8s.ExtractNamespacedName(&testES),
		esv1.ESNamer,
		testES.Spec.HTTP.TLS.TLSOptions,
		[]commonv1.SubjectAlternativeName{},
		[]corev1.Service{testSvc},
		testCSR,
		DefaultCertValidity,
	)

	certData, err := testCA.CreateCertificate(*validatedCertificateTemplate)
	if err != nil {
		panic("Failed to create cert data:" + err.Error())
	}
	cert = certData
	// pemCert contains the certificate and the CA certificate
	pemTLS = EncodePEMCert(certData, testCA.Cert.Raw)
}

func TestReconcilePublicHTTPCerts(t *testing.T) {
	ca := loadFileBytes("ca.crt")
	tls := loadFileBytes("tls.crt")
	key := loadFileBytes("tls.key")

	owner := &esv1.Elasticsearch{
		Name: "test-es-name", Namespace: "test-namespace",
		Kind: esv1.Kind,
	}

	certificate := &CertificatesSecret{
		Data: map[string][]byte{
			CAFileName:   ca,
			CertFileName: tls,
			KeyFileName:  key,
		},
	}

	namespacedSecretName := PublicCertsSecretRef(esv1.ESNamer, k8s.ExtractNamespacedName(owner))

	mkClient := func(t *testing.T, objs ...client.Object) k8s.Client {
		t.Helper()
		return k8s.NewFakeClient(objs...)
	}

	labels := map[string]string{
		"expected": "default-labels",
		commonv1.RestrictWatchedResourcesLabelName: "true",
		reconciler.SoftOwnerKindLabel:              owner.Kind,
		reconciler.SoftOwnerNamespaceLabel:         owner.Namespace,
		reconciler.SoftOwnerNameLabel:              owner.Name,
	}

	mkWantedSecret := func(t *testing.T) *corev1.Secret {
		t.Helper()
		wantSecret := &corev1.Secret{
			Namespace: namespacedSecretName.Namespace,
			Name:      namespacedSecretName.Name,
			Labels:    labels,
			Data: map[string][]byte{
				CertFileName: tls,
				CAFileName:   ca,
			},
		}

		return wantSecret
	}

	tests := []struct {
		name       string
		client     func(*testing.T, ...client.Object) k8s.Client
		wantSecret func(*testing.T) *corev1.Secret
		wantErr    bool
	}{
		{
			name:       "is created if missing",
			client:     mkClient,
			wantSecret: mkWantedSecret,
		},
		{
			name: "is updated on mismatch",
			client: func(t *testing.T, _ ...client.Object) k8s.Client {
				t.Helper()
				s := mkWantedSecret(t)
				s.Data[CertFileName] = []byte{0, 1, 2, 3}
				return mkClient(t, s)
			},
			wantSecret: mkWantedSecret,
		},
		{
			name: "removes extraneous keys",
			client: func(t *testing.T, _ ...client.Object) k8s.Client {
				t.Helper()
				s := mkWantedSecret(t)
				s.Data["extra"] = []byte{0, 1, 2, 3}
				return mkClient(t, s)
			},
			wantSecret: mkWantedSecret,
		},
		{
			name: "preserves labels and annotations",
			client: func(t *testing.T, _ ...client.Object) k8s.Client {
				t.Helper()
				s := mkWantedSecret(t)
				s.Labels["label1"] = "labelValue1"
				s.Labels["label2"] = "labelValue2"
				if s.Annotations == nil {
					s.Annotations = make(map[string]string)
				}
				s.Annotations["annotation1"] = "annotationValue1"
				s.Annotations["annotation2"] = "annotationValue2"
				return mkClient(t, s)
			},
			wantSecret: func(t *testing.T) *corev1.Secret {
				t.Helper()
				s := mkWantedSecret(t)
				s.Labels["label1"] = "labelValue1"
				s.Labels["label2"] = "labelValue2"
				if s.Annotations == nil {
					s.Annotations = make(map[string]string)
				}
				s.Annotations["annotation1"] = "annotationValue1"
				s.Annotations["annotation2"] = "annotationValue2"
				return s
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := tt.client(t)
			err := Reconciler{
				K8sClient:      client,
				DynamicWatches: watches.NewDynamicWatches("testCtr"),
				Owner:          owner,
				Namer:          esv1.ESNamer,
				Metadata:       metadata.Metadata{Labels: labels},
			}.ReconcilePublicHTTPCerts(context.Background(), certificate)
			if tt.wantErr {
				require.Error(t, err, "Failed to reconcile")
				return
			}

			var gotSecret corev1.Secret
			err = client.Get(context.Background(), namespacedSecretName, &gotSecret)
			require.NoError(t, err, "Failed to get secret")

			wantSecret := tt.wantSecret(t)
			comparison.AssertEqual(t, wantSecret, &gotSecret)
		})
	}
}

func TestReconcileInternalHTTPCerts(t *testing.T) {
	tls := loadFileBytes("tls.crt")
	key := loadFileBytes("tls.key")
	// Create a CA with a DIFFERENT SKI to simulate custom CA rotation
	// where the SKI changes even though the private key is the same
	differentSKI := []byte{
		0xDE, 0xAD, 0xBE, 0xEF, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06,
		0x07, 0x08, 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F, 0x10,
	}
	testCAWithDifferentSKI, err := NewSelfSignedCA(CABuilderOptions{
		Subject:      pkix.Name{CommonName: "test-common-name"},
		PrivateKey:   testRSAPrivateKey,
		SubjectKeyID: differentSKI, // Force a different SKI
	})
	assert.NoError(t, err, "Failed to create new self signed CA with different SKI")
	// Create a CA with the SAME SKI to simulate ECK-managed CA rotation with SKI pinning
	testCAWithSameSKI, err := NewSelfSignedCA(CABuilderOptions{
		Subject:      pkix.Name{CommonName: "test-common-name"},
		PrivateKey:   testRSAPrivateKey,
		SubjectKeyID: testCA.Cert.SubjectKeyId, // Same SKI as original
	})
	assert.NoError(t, err, "Failed to create new self signed CA with same SKI")
	testPrivateKey, err := EncodePEMPrivateKey(testRSAPrivateKey)
	assert.NoError(t, err, "Failed to encode private key")

	customCertFixture := CertificatesSecret{
		Name: "my-cert", Namespace: "test-namespace",
		Data: map[string][]byte{
			CertFileName: tls,
			KeyFileName:  key,
		},
	}
	type args struct {
		es                          esv1.Elasticsearch
		ca                          *CA
		custCerts                   *CertificatesSecret
		disableInternalCADefaulting bool
		services                    []corev1.Service
		initialObjects              []client.Object
	}
	tests := []struct {
		name    string
		args    args
		want    func(t *testing.T, c k8s.Client, cs *CertificatesSecret)
		wantErr bool
	}{
		{
			name: "should reissue certificate when CA rotates with different SKI",
			args: args{
				initialObjects: []client.Object{
					// es-http-ca-internal uses a new CA (rotated with same private key but different SKI)
					&corev1.Secret{
						Name:      testES.Name + "-es-http-ca-internal",
						Namespace: testES.Namespace,
						Data: map[string][]byte{
							"tls.key": testPrivateKey,
							"tls.crt": EncodePEMCert(testCAWithDifferentSKI.Cert.Raw), // new CA with different SKI
						},
					},
					// es-http-certs-internal holds cert signed by old CA
					&corev1.Secret{
						Name:      testES.Name + "-es-http-certs-internal",
						Namespace: testES.Namespace,
						Data: map[string][]byte{
							"tls.key": testPrivateKey,
							"tls.crt": pemTLS, // PEM TLS with the OLD CA in chain
						},
					},
				},
				es:       testES,
				ca:       testCAWithDifferentSKI, // new CA with different SKI - certificate should be reissued
				services: []corev1.Service{testSvc},
			},
			want: func(t *testing.T, c k8s.Client, cs *CertificatesSecret) {
				t.Helper()
				assert.NotNil(t, cs)
				if cs != nil {
					// Private key should remain the same
					assert.Equal(t, testPrivateKey, cs.Data["tls.key"], "Private key should not have been updated")
					// CA certificate should be the new CA
					assert.Equal(t, EncodePEMCert(testCAWithDifferentSKI.Cert.Raw), cs.Data["ca.crt"], "Unexpected CA certificate in *-es-http-certs-public")
					// Certificate should have been reissued (new cert with new CA in chain)
					certs, err := ParsePEMCerts(cs.Data["tls.crt"])
					assert.NoError(t, err)
					assert.GreaterOrEqual(t, len(certs), 1, "Should have at least one certificate")
					// Find the CA in the chain
					var foundCA bool
					for _, c := range certs {
						if c.IsCA && c.Equal(testCAWithDifferentSKI.Cert) {
							foundCA = true
							break
						}
					}
					assert.True(t, foundCA, "New CA should be in the certificate chain")
				}
			},
		},
		{
			name: "should NOT reissue leaf certificate when CA rotates with same SKI",
			args: args{
				initialObjects: []client.Object{
					// es-http-ca-internal uses a new CA (rotated with same private key AND same SKI)
					&corev1.Secret{
						Name:      testES.Name + "-es-http-ca-internal",
						Namespace: testES.Namespace,
						Data: map[string][]byte{
							"tls.key": testPrivateKey,
							"tls.crt": EncodePEMCert(testCAWithSameSKI.Cert.Raw), // new CA with same SKI
						},
					},
					// es-http-certs-internal holds cert signed by old CA (but same SKI)
					&corev1.Secret{
						Name:      testES.Name + "-es-http-certs-internal",
						Namespace: testES.Namespace,
						Data: map[string][]byte{
							"tls.key": testPrivateKey,
							"tls.crt": pemTLS, // PEM TLS with the OLD CA in chain (same SKI)
						},
					},
				},
				es:       testES,
				ca:       testCAWithSameSKI, // new CA with same SKI - leaf certificate should NOT be reissued
				services: []corev1.Service{testSvc},
			},
			want: func(t *testing.T, c k8s.Client, cs *CertificatesSecret) {
				t.Helper()
				assert.NotNil(t, cs)
				if cs != nil {
					// Private key should remain the same
					assert.Equal(t, testPrivateKey, cs.Data["tls.key"], "Private key should not have been updated")
					// Leaf cert should NOT be reissued (same cert bytes)
					// but tls.crt should be updated to include the new CA in the chain
					expectedTLSCrt := EncodePEMCert(cert, testCAWithSameSKI.Cert.Raw)
					assert.Equal(t, expectedTLSCrt, cs.Data["tls.crt"], "tls.crt should have updated CA in chain but same leaf cert")
					// ca.crt should be updated to the new CA
					assert.Equal(t, EncodePEMCert(testCAWithSameSKI.Cert.Raw), cs.Data["ca.crt"], "ca.crt should be updated to new CA")
				}
			},
		},
		{
			name: "should generate new certificates if none exists",
			args: args{
				es: testES,
				ca: testCA,
			},
			want: func(t *testing.T, c k8s.Client, cs *CertificatesSecret) {
				t.Helper()
				assert.Contains(t, cs.Data, KeyFileName)
				assert.Contains(t, cs.Data, CertFileName)
			},
		},
		{
			name: "should NOT return a CA if none has been provided by the user",
			args: args{
				es: esv1.Elasticsearch{
					ObjectMeta: metav1.ObjectMeta{Name: "test-es-name", Namespace: "test-namespace"},
					Spec: esv1.ElasticsearchSpec{
						HTTP: commonv1.HTTPConfigWithClientOptions{
							TLS: commonv1.TLSWithClientOptions{
								TLSOptions: commonv1.TLSOptions{
									Certificate: commonv1.SecretRef{
										SecretName: "my-cert",
									},
								},
							},
						},
					},
				},
				ca:        testCA,
				custCerts: &customCertFixture,
			},
			want: func(t *testing.T, c k8s.Client, cs *CertificatesSecret) {
				t.Helper()
				assert.Equal(t, cs.Data[KeyFileName], key)
				assert.Equal(t, cs.Data[CertFileName], tls)

				// We do not expect the CA to be present in the result since none has been provided by the user
				_, hasCaCert := cs.Data[CAFileName]
				assert.False(t, hasCaCert)

				// Retrieve the Secret that contains the data for the internal HTTP certificate
				internalSecret := &corev1.Secret{}
				assert.NoError(t, c.Get(context.Background(), k8s.ExtractNamespacedName(cs), internalSecret))
				// We are still expecting a CA cert to exist in this Secret
				assert.True(t, len(internalSecret.Data[CAFileName]) > 0)
				assert.Equal(t, internalSecret.Data[CAFileName], EncodePEMCert(testCA.Cert.Raw))
			},
		},
		{
			name: "should NOT default to internal CA if so requested",
			args: args{
				es: esv1.Elasticsearch{
					ObjectMeta: metav1.ObjectMeta{Name: "test-es-name", Namespace: "test-namespace"},
					Spec: esv1.ElasticsearchSpec{
						HTTP: commonv1.HTTPConfigWithClientOptions{
							TLS: commonv1.TLSWithClientOptions{
								TLSOptions: commonv1.TLSOptions{
									Certificate: commonv1.SecretRef{
										SecretName: "my-cert",
									},
								},
							},
						},
					},
				},
				ca:                          testCA,
				disableInternalCADefaulting: true,
				custCerts:                   &customCertFixture,
			},
			want: func(t *testing.T, c k8s.Client, cs *CertificatesSecret) {
				t.Helper()
				assert.Equal(t, cs.Data[KeyFileName], key)
				assert.Equal(t, cs.Data[CertFileName], tls)

				// We do not expect the CA to be present in the result since none has been provided by the user
				_, hasCaCert := cs.Data[CAFileName]
				assert.False(t, hasCaCert, "No CA cert in certificates secret struct expected")

				// Retrieve the Secret that contains the data for the internal HTTP certificate
				internalSecret := &corev1.Secret{}
				assert.NoError(t, c.Get(context.Background(), k8s.ExtractNamespacedName(cs), internalSecret))
				// We are also not expecting a CA cert to exist in this internal Secret
				assert.Empty(t, internalSecret.Data[CAFileName], "no CA in internal secret expected")
			},
		},
		{
			name: "should return an unknown private CA provided by the user",
			args: args{
				es: esv1.Elasticsearch{
					ObjectMeta: metav1.ObjectMeta{Name: "test-es-name", Namespace: "test-namespace"},
					Spec: esv1.ElasticsearchSpec{
						HTTP: commonv1.HTTPConfigWithClientOptions{
							TLS: commonv1.TLSWithClientOptions{
								TLSOptions: commonv1.TLSOptions{
									Certificate: commonv1.SecretRef{
										SecretName: "my-cert",
									},
								},
							},
						},
					},
				},
				ca: testCA,
				custCerts: &CertificatesSecret{
					Name: "my-cert", Namespace: "test-namespace",
					Data: map[string][]byte{
						CAFileName:   EncodePEMCert(testCA.Cert.Raw),
						CertFileName: tls,
						KeyFileName:  key,
					},
				},
			},
			want: func(t *testing.T, c k8s.Client, cs *CertificatesSecret) {
				t.Helper()
				assert.Equal(t, cs.Data[CAFileName], EncodePEMCert(testCA.Cert.Raw))
				assert.Equal(t, cs.Data[KeyFileName], key)
				assert.Equal(t, cs.Data[CertFileName], tls)

				// Retrieve the Secret that contains the data for the internal HTTP certificate
				internalSecret := &corev1.Secret{}
				assert.NoError(t, c.Get(context.Background(), k8s.ExtractNamespacedName(cs), internalSecret))
				assert.True(t, len(internalSecret.Data[CAFileName]) > 0)
				// We expect the private, unknown, CA to be in the result
				assert.Equal(t, internalSecret.Data[CAFileName], EncodePEMCert(testCA.Cert.Raw))
			},
		},
		{
			name: "should add watched label to internal cert secret even when custom cert data is unchanged",
			args: args{
				es: esv1.Elasticsearch{
					Name:      "test-es-name",
					Namespace: "test-namespace",
					Spec: esv1.ElasticsearchSpec{
						HTTP: commonv1.HTTPConfigWithClientOptions{
							TLS: commonv1.TLSWithClientOptions{
								TLSOptions: commonv1.TLSOptions{
									Certificate: commonv1.SecretRef{SecretName: "my-cert"},
								},
							},
						},
					},
				},
				ca:        testCA,
				custCerts: &customCertFixture,
				// Pre-existing internal cert secret with the correct cert data but without the watched label.
				// Simulates an upgrade scenario where the label was never applied because needsUpdate was
				// incorrectly overwritten by populateFromCustomCertificateContents.
				initialObjects: []client.Object{
					&corev1.Secret{
						Name:      "test-es-name-es-http-certs-internal",
						Namespace: "test-namespace",
						Labels: map[string]string{
							"common.k8s.elastic.co/type": "elasticsearch",
						},
						Data: map[string][]byte{
							CertFileName: tls,
							KeyFileName:  key,
							CAFileName:   EncodePEMCert(testCA.Cert.Raw),
						},
					},
				},
			},
			want: func(t *testing.T, c k8s.Client, cs *CertificatesSecret) {
				t.Helper()
				internalSecret := &corev1.Secret{}
				assert.NoError(t, c.Get(context.Background(), k8s.ExtractNamespacedName(cs), internalSecret))
				assert.Equal(t, commonv1.RestrictWatchedResourcesLabelValue, internalSecret.Labels[commonv1.RestrictWatchedResourcesLabelName],
					"watched label must be present even when cert data is unchanged")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := watches.NewDynamicWatches("testCtr")
			c := k8s.NewFakeClient(tt.args.initialObjects...)
			got, err := Reconciler{
				K8sClient:      c,
				DynamicWatches: w,
				Owner:          &tt.args.es,
				TLSOptions:     tt.args.es.Spec.HTTP.TLS.TLSOptions,
				Namer:          esv1.ESNamer,
				Metadata:       metadata.Metadata{},
				Services:       tt.args.services,
				CertRotation: RotationParams{
					Validity:     DefaultCertValidity,
					RotateBefore: DefaultRotateBefore,
				},
				DisableInternalCADefaulting: tt.args.disableInternalCADefaulting,
			}.ReconcileInternalHTTPCerts(context.Background(), tt.args.ca, tt.args.custCerts)
			if (err != nil) != tt.wantErr {
				t.Errorf("ReconcileInternalHTTPCerts() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			tt.want(t, c, got)
		})
	}
}

func Test_createValidatedHTTPCertificateTemplate(t *testing.T) {
	sanDNS1 := "my.dns.com"
	sanDNS2 := "my.second.dns.com"
	sanIP1 := "4.4.6.7"
	sanIPv6 := "2001:db8:0:85a3:0:0:ac1f:8001"

	type args struct {
		es            esv1.Elasticsearch
		svcs          []corev1.Service
		extraHTTPSANs []commonv1.SubjectAlternativeName
		certValidity  time.Duration
	}
	tests := []struct {
		name string
		args args
		want func(t *testing.T, cert *ValidatedCertificateTemplate)
	}{
		{
			name: "with svcs and user-provided SANs",
			args: args{
				es: esv1.Elasticsearch{
					ObjectMeta: metav1.ObjectMeta{Namespace: "test", Name: "test"},
					Spec: esv1.ElasticsearchSpec{
						HTTP: commonv1.HTTPConfigWithClientOptions{
							TLS: commonv1.TLSWithClientOptions{
								TLSOptions: commonv1.TLSOptions{
									SelfSignedCertificate: &commonv1.SelfSignedCertificate{
										SubjectAlternativeNames: []commonv1.SubjectAlternativeName{
											{
												DNS: sanDNS1,
											},
											{
												DNS: sanDNS2,
											},
											{
												IP: sanIP1,
											},
											{
												IP: sanIPv6,
											},
										},
									},
								},
							},
						},
					},
				},
				svcs: []corev1.Service{
					{
						Namespace: "svc-namespace",
						Name:      "svc-name",
						Spec: corev1.ServiceSpec{
							ClusterIP: "10.11.12.13",
						},
					},
				},
				extraHTTPSANs: []commonv1.SubjectAlternativeName{
					{
						DNS: "controller-san-1",
					},
					{
						DNS: "controller-san-2",
					},
				},
			},
			want: func(t *testing.T, cert *ValidatedCertificateTemplate) {
				t.Helper()
				expectedCommonName := "test-es-http.test.es.local"
				assert.Contains(t, cert.Subject.CommonName, expectedCommonName)
				assert.Contains(t, cert.DNSNames, expectedCommonName)
				assert.Contains(t, cert.DNSNames, "svc-name.svc-namespace.svc")
				assert.Contains(t, cert.DNSNames, sanDNS1)
				assert.Contains(t, cert.DNSNames, sanDNS2)
				assert.Contains(t, cert.DNSNames, "controller-san-1")
				assert.Contains(t, cert.DNSNames, "controller-san-2")
				assert.Contains(t, cert.IPAddresses, net.ParseIP(sanIP1).To4())
				assert.Contains(t, cert.IPAddresses, net.ParseIP(sanIPv6))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := createValidatedHTTPCertificateTemplate(
				k8s.ExtractNamespacedName(&tt.args.es),
				esv1.ESNamer,
				tt.args.es.Spec.HTTP.TLS.TLSOptions,
				tt.args.extraHTTPSANs,
				tt.args.svcs,
				&x509.CertificateRequest{},
				tt.args.certValidity,
			)
			if tt.want != nil {
				tt.want(t, got)
			}
		})
	}
}

func Test_getHTTPCertificate(t *testing.T) {
	esWithSAN := testES.DeepCopy()
	esWithSAN.Spec.HTTP = commonv1.HTTPConfigWithClientOptions{
		TLS: commonv1.TLSWithClientOptions{
			TLSOptions: commonv1.TLSOptions{
				SelfSignedCertificate: &commonv1.SelfSignedCertificate{
					SubjectAlternativeNames: []commonv1.SubjectAlternativeName{
						{
							DNS: "search.example.com",
						},
					},
				},
			},
		},
	}
	type args struct {
		es             esv1.Elasticsearch
		controllerSANs []commonv1.SubjectAlternativeName
		secret         corev1.Secret
		rotateBefore   time.Duration
	}
	tests := []struct {
		name string
		args args
		want []byte
	}{
		{
			name: "missing cert in secret",
			args: args{
				secret:       corev1.Secret{},
				es:           testES,
				rotateBefore: DefaultRotateBefore,
			},
			want: nil,
		},
		{
			name: "invalid cert data",
			args: args{
				secret: corev1.Secret{
					Data: map[string][]byte{
						CertFileName: []byte("invalid"),
					},
				},
				es:           testES,
				rotateBefore: DefaultRotateBefore,
			},
			want: nil,
		},
		{
			name: "valid cert",
			args: args{
				secret: corev1.Secret{
					Data: map[string][]byte{
						CertFileName: pemTLS,
					},
				},
				es:           testES,
				rotateBefore: DefaultRotateBefore,
			},
			want: cert,
		},
		{
			name: "should be rotated soon",
			args: args{
				secret: corev1.Secret{
					Data: map[string][]byte{
						CertFileName: pemTLS,
					},
				},
				es:           testES,
				rotateBefore: DefaultCertValidity, // rotate before the same duration as total validity
			},
			want: nil,
		},
		{
			name: "with different SAN",
			args: args{
				secret: corev1.Secret{
					Data: map[string][]byte{
						CertFileName: pemTLS,
					},
				},
				es:           *esWithSAN,
				rotateBefore: DefaultRotateBefore,
			},
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := getHTTPCertificate(
				context.Background(),
				k8s.ExtractNamespacedName(&tt.args.es),
				esv1.ESNamer,
				tt.args.es.Spec.HTTP.TLS.TLSOptions,
				tt.args.controllerSANs,
				&tt.args.secret,
				[]corev1.Service{testSvc},
				testCA,
				tt.args.rotateBefore,
			); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("shouldIssueNewCertificate() = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_getHTTPCertificate_SANs(t *testing.T) {
	type sans struct {
		spec       []commonv1.SubjectAlternativeName
		controller []commonv1.SubjectAlternativeName
		svc        corev1.Service
	}
	tls := func(s sans) commonv1.TLSOptions {
		return commonv1.TLSOptions{SelfSignedCertificate: &commonv1.SelfSignedCertificate{SubjectAlternativeNames: s.spec}}
	}
	loadBalancer := func(externalIPs []string, ingress ...corev1.LoadBalancerIngress) corev1.Service {
		return corev1.Service{
			Name: "lb", Namespace: "default",
			Spec:   corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer, ExternalIPs: externalIPs},
			Status: corev1.ServiceStatus{LoadBalancer: corev1.LoadBalancerStatus{Ingress: ingress}},
		}
	}

	tests := []struct {
		name       string
		issued     sans
		expected   sans
		wantReused bool
	}{
		{
			name:       "order of the SANs in the spec",
			issued:     sans{spec: []commonv1.SubjectAlternativeName{{DNS: "b.example.com"}, {IP: "10.0.0.2"}, {DNS: "a.example.com"}, {IP: "2001:db8::1"}}},
			expected:   sans{spec: []commonv1.SubjectAlternativeName{{IP: "2001:db8::1"}, {DNS: "a.example.com"}, {DNS: "b.example.com"}, {IP: "10.0.0.2"}}},
			wantReused: true,
		},
		{
			name:       "order of the SANs added by the controller",
			issued:     sans{controller: []commonv1.SubjectAlternativeName{{DNS: "*.nodeset-b.default.svc"}, {DNS: "*.nodeset-a.default.svc"}}},
			expected:   sans{controller: []commonv1.SubjectAlternativeName{{DNS: "*.nodeset-a.default.svc"}, {DNS: "*.nodeset-b.default.svc"}}},
			wantReused: true,
		},
		{
			name: "order of the external IPs and of the load balancer ingresses",
			issued: sans{svc: loadBalancer([]string{"192.0.2.2", "192.0.2.1"},
				corev1.LoadBalancerIngress{Hostname: "b.lb.example.com"}, corev1.LoadBalancerIngress{IP: "198.51.100.2"},
				corev1.LoadBalancerIngress{Hostname: "a.lb.example.com"}, corev1.LoadBalancerIngress{IP: "198.51.100.1"})},
			expected: sans{svc: loadBalancer([]string{"192.0.2.1", "192.0.2.2"},
				corev1.LoadBalancerIngress{IP: "198.51.100.1"}, corev1.LoadBalancerIngress{Hostname: "a.lb.example.com"},
				corev1.LoadBalancerIngress{IP: "198.51.100.2"}, corev1.LoadBalancerIngress{Hostname: "b.lb.example.com"})},
			wantReused: true,
		},
		{
			name:     "different DNS name",
			issued:   sans{spec: []commonv1.SubjectAlternativeName{{DNS: "a.example.com"}, {DNS: "b.example.com"}}},
			expected: sans{spec: []commonv1.SubjectAlternativeName{{DNS: "a.example.com"}, {DNS: "c.example.com"}}},
		},
		{
			name:     "different IP address",
			issued:   sans{spec: []commonv1.SubjectAlternativeName{{IP: "10.0.0.1"}, {IP: "10.0.0.2"}}},
			expected: sans{spec: []commonv1.SubjectAlternativeName{{IP: "10.0.0.1"}, {IP: "10.0.0.3"}}},
		},
		{
			name:     "additional SAN",
			issued:   sans{spec: []commonv1.SubjectAlternativeName{{DNS: "a.example.com"}}},
			expected: sans{spec: []commonv1.SubjectAlternativeName{{DNS: "b.example.com"}, {DNS: "a.example.com"}}},
		},
		{
			name:     "SAN removed",
			issued:   sans{spec: []commonv1.SubjectAlternativeName{{DNS: "a.example.com"}, {IP: "10.0.0.1"}}},
			expected: sans{spec: []commonv1.SubjectAlternativeName{{DNS: "a.example.com"}}},
		},
		{
			name:     "same number of SANs with another one repeated",
			issued:   sans{spec: []commonv1.SubjectAlternativeName{{DNS: "a.example.com"}, {DNS: "a.example.com"}, {DNS: "b.example.com"}}},
			expected: sans{spec: []commonv1.SubjectAlternativeName{{DNS: "a.example.com"}, {DNS: "b.example.com"}, {DNS: "b.example.com"}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			owner := k8s.ExtractNamespacedName(&testES)
			template := createValidatedHTTPCertificateTemplate(
				owner, esv1.ESNamer, tls(tt.issued), tt.issued.controller, []corev1.Service{tt.issued.svc},
				&x509.CertificateRequest{PublicKeyAlgorithm: x509.RSA, PublicKey: testRSAPrivateKey.Public()}, DefaultCertValidity,
			)
			issued, err := testCA.CreateCertificate(*template)
			require.NoError(t, err)

			got := getHTTPCertificate(
				t.Context(), owner, esv1.ESNamer, tls(tt.expected), tt.expected.controller,
				&corev1.Secret{Data: map[string][]byte{CertFileName: EncodePEMCert(issued, testCA.Cert.Raw)}},
				[]corev1.Service{tt.expected.svc}, testCA, DefaultRotateBefore,
			)
			if tt.wantReused {
				require.Equal(t, issued, got)
			} else {
				require.Nil(t, got)
			}
		})
	}
}

func Test_ensureInternalSelfSignedCertificateSecretContents_UpdatesCAChainWhenLeafIsReused(t *testing.T) {
	// Build a rotated CA that keeps the same private key + same SKI.
	// In this setup the existing leaf can still be considered valid by AKI->SKI checks,
	// so reconcile may decide to reuse the leaf certificate bytes.
	rotatedCA, err := NewSelfSignedCA(CABuilderOptions{
		Subject:      pkix.Name{CommonName: "test-common-name"},
		PrivateKey:   testRSAPrivateKey,
		SubjectKeyID: testCA.Cert.SubjectKeyId,
	})
	require.NoError(t, err)
	require.False(t, testCA.Cert.Equal(rotatedCA.Cert), "rotated CA should be a different certificate")
	assert.Equal(t, testCA.Cert.SubjectKeyId, rotatedCA.Cert.SubjectKeyId, "rotated CA should preserve SKI")

	privateKey, err := EncodePEMPrivateKey(testRSAPrivateKey)
	require.NoError(t, err)

	// Seed the secret with OLD CA material:
	// - ca.crt points to old CA
	// - tls.crt contains a leaf signed by old CA and old CA in chain
	secret := &corev1.Secret{
		Name:      InternalCertsSecretName(esv1.ESNamer, testES.Name),
		Namespace: testES.Namespace,
		Data: map[string][]byte{
			KeyFileName:  privateKey,
			CAFileName:   EncodePEMCert(testCA.Cert.Raw),
			CertFileName: pemTLS, // leaf signed by testCA with testCA in chain
		},
	}

	// Reconcile against the rotated CA.
	// Expected behavior:
	// - leaf may be reused (same key + same SKI path is still valid),
	// - but CA material in secret should still be refreshed to rotated CA.
	changed, err := ensureInternalSelfSignedCertificateSecretContents(
		context.Background(),
		secret,
		k8s.ExtractNamespacedName(&testES),
		esv1.ESNamer,
		testES.Spec.HTTP.TLS.TLSOptions,
		nil,
		[]corev1.Service{testSvc},
		rotatedCA,
		RotationParams{
			Validity:     DefaultCertValidity,
			RotateBefore: DefaultRotateBefore,
		},
	)
	require.NoError(t, err)

	// ca.crt and tls.crt chain should be rewritten with the current CA.
	assert.True(t, changed, "CA data should be refreshed even when leaf certificate is reused")
	assert.Equal(t, EncodePEMCert(rotatedCA.Cert.Raw), secret.Data[CAFileName], "ca.crt should be updated to rotated CA")

	chain, err := ParsePEMCerts(secret.Data[CertFileName])
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(chain), 2, "tls.crt should include leaf + CA chain")
	assert.True(t, chain[1].Equal(rotatedCA.Cert), "tls.crt chain should include rotated CA")
}

func TestReconcilePublicHTTPCerts_AdditionalCAs(t *testing.T) {
	owner := &esv1.Elasticsearch{Name: "test-es-name", Namespace: "test-namespace"}
	ownerNSN := k8s.ExtractNamespacedName(owner)
	publicSecretNSN := PublicCertsSecretRef(esv1.ESNamer, ownerNSN)
	watchKey := AdditionalCAWatchKey(esv1.ESNamer, ownerNSN)

	internal := &CertificatesSecret{Data: map[string][]byte{
		CertFileName: pemTLS,
		CAFileName:   EncodePEMCert(testCA.Cert.Raw),
	}}
	internalWithoutCA := &CertificatesSecret{Data: map[string][]byte{CertFileName: pemTLS}}
	extraCA := EncodePEMCert(testCA.Cert.Raw)
	extraCANoNewline := bytes.TrimSuffix(extraCA, []byte("\n"))
	extraCAWithKey := append(append([]byte{}, extraCA...), []byte(testPemPrivateKey)...)

	configMap := func(data map[string]string) *corev1.ConfigMap {
		return &corev1.ConfigMap{
			Namespace: ownerNSN.Namespace, Name: "extra-cas",
			Data: data,
		}
	}
	ref := commonv1.ConfigMapRef{ConfigMapName: "extra-cas"}
	tlsDisabled := &commonv1.SelfSignedCertificate{Disabled: true}

	tests := []struct {
		name         string
		tls          commonv1.TLSOptions
		objs         []client.Object
		noInternalCA bool
		wantCA       []byte
		wantErr      string
		wantWatch    bool
	}{
		{
			name:   "no additional CAs: CA unchanged",
			wantCA: internal.CAPem(),
		},
		{
			name:      "additional CAs are appended",
			tls:       commonv1.TLSOptions{CertificateAuthorities: ref},
			objs:      []client.Object{configMap(map[string]string{CAFileName: string(extraCA)})},
			wantCA:    append(append([]byte{}, internal.CAPem()...), extraCA...),
			wantWatch: true,
		},
		{
			name:         "additional CAs without internal CA",
			tls:          commonv1.TLSOptions{CertificateAuthorities: ref},
			objs:         []client.Object{configMap(map[string]string{CAFileName: string(extraCA)})},
			noInternalCA: true,
			wantCA:       extraCA,
			wantWatch:    true,
		},
		{
			name:      "missing trailing newline is handled",
			tls:       commonv1.TLSOptions{CertificateAuthorities: ref},
			objs:      []client.Object{configMap(map[string]string{CAFileName: string(extraCANoNewline)})},
			wantCA:    append(append([]byte{}, internal.CAPem()...), extraCA...),
			wantWatch: true,
		},
		{
			name:      "non-certificate PEM blocks such as private keys are dropped",
			tls:       commonv1.TLSOptions{CertificateAuthorities: ref},
			objs:      []client.Object{configMap(map[string]string{CAFileName: string(extraCAWithKey)})},
			wantCA:    append(append([]byte{}, internal.CAPem()...), extraCA...),
			wantWatch: true,
		},
		{
			name:      "missing config map",
			tls:       commonv1.TLSOptions{CertificateAuthorities: ref},
			wantErr:   "could not retrieve config map",
			wantWatch: true,
		},
		{
			name:      "config map without ca.crt",
			tls:       commonv1.TLSOptions{CertificateAuthorities: ref},
			objs:      []client.Object{configMap(map[string]string{"other": "x"})},
			wantErr:   "must contain ca.crt",
			wantWatch: true,
		},
		{
			name:      "certificate block with invalid content",
			tls:       commonv1.TLSOptions{CertificateAuthorities: ref},
			objs:      []client.Object{configMap(map[string]string{CAFileName: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("garbage")}))})},
			wantErr:   "contains invalid certificates",
			wantWatch: true,
		},
		{
			name:      "no PEM block",
			tls:       commonv1.TLSOptions{CertificateAuthorities: ref},
			objs:      []client.Object{configMap(map[string]string{CAFileName: "not a certificate"})},
			wantErr:   "no certificate found",
			wantWatch: true,
		},
		{
			name:   "stale reference is ignored if TLS is disabled",
			tls:    commonv1.TLSOptions{CertificateAuthorities: ref, SelfSignedCertificate: tlsDisabled},
			wantCA: internal.CAPem(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := k8s.NewFakeClient(tt.objs...)
			dw := watches.NewDynamicWatches("testCtr")
			r := Reconciler{
				K8sClient:      c,
				DynamicWatches: dw,
				Owner:          owner,
				Namer:          esv1.ESNamer,
				TLSOptions:     tt.tls,
			}
			certs := internal
			if tt.noInternalCA {
				certs = internalWithoutCA
			}
			err := r.ReconcilePublicHTTPCerts(t.Context(), certs)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
				var got corev1.Secret
				require.NoError(t, c.Get(t.Context(), publicSecretNSN, &got))
				assert.Equal(t, string(tt.wantCA), string(got.Data[CAFileName]))
				assert.Equal(t, pemTLS, got.Data[CertFileName])
			}
			assert.Equal(t, tt.wantWatch, slices.Contains(dw.ConfigMaps.Registrations(), watchKey))
		})
	}
}

func TestReconcilePublicHTTPCerts_AdditionalCAsWatchRelease(t *testing.T) {
	owner := &esv1.Elasticsearch{Name: "test-es-name", Namespace: "test-namespace"}
	ownerNSN := k8s.ExtractNamespacedName(owner)
	watchKey := AdditionalCAWatchKey(esv1.ESNamer, ownerNSN)
	internal := &CertificatesSecret{Data: map[string][]byte{CertFileName: pemTLS, CAFileName: EncodePEMCert(testCA.Cert.Raw)}}
	cm := &corev1.ConfigMap{Namespace: ownerNSN.Namespace, Name: "extra-cas", Data: map[string]string{CAFileName: string(EncodePEMCert(testCA.Cert.Raw))}}

	newReconciler := func(dw watches.DynamicWatches, tls commonv1.TLSOptions) Reconciler {
		return Reconciler{
			K8sClient:      k8s.NewFakeClient(cm),
			DynamicWatches: dw,
			Owner:          owner,
			Namer:          esv1.ESNamer,
			TLSOptions:     tls,
		}
	}
	withRef := commonv1.TLSOptions{CertificateAuthorities: commonv1.ConfigMapRef{ConfigMapName: "extra-cas"}}

	t.Run("watch enqueues the owner when the referenced config map changes", func(t *testing.T) {
		dw := watches.NewDynamicWatches("testCtr")
		require.NoError(t, newReconciler(dw, withRef).ReconcilePublicHTTPCerts(t.Context(), internal))

		q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
		defer q.ShutDown()

		other := &corev1.ConfigMap{Namespace: ownerNSN.Namespace, Name: "other"}
		dw.ConfigMaps.Create(t.Context(), event.TypedCreateEvent[*corev1.ConfigMap]{Object: other}, q)
		assert.Equal(t, 0, q.Len())

		dw.ConfigMaps.Create(t.Context(), event.TypedCreateEvent[*corev1.ConfigMap]{Object: cm}, q)
		require.Equal(t, 1, q.Len())
		req, _ := q.Get()
		assert.Equal(t, reconcile.Request{NamespacedName: ownerNSN}, req)
	})

	t.Run("watch is removed when the reference is removed", func(t *testing.T) {
		dw := watches.NewDynamicWatches("testCtr")
		require.NoError(t, newReconciler(dw, withRef).ReconcilePublicHTTPCerts(t.Context(), internal))
		require.Contains(t, dw.ConfigMaps.Registrations(), watchKey)

		require.NoError(t, newReconciler(dw, commonv1.TLSOptions{}).ReconcilePublicHTTPCerts(t.Context(), internal))
		assert.NotContains(t, dw.ConfigMaps.Registrations(), watchKey)
	})

	t.Run("watch is removed when TLS is disabled", func(t *testing.T) {
		dw := watches.NewDynamicWatches("testCtr")
		require.NoError(t, newReconciler(dw, withRef).ReconcilePublicHTTPCerts(t.Context(), internal))
		require.Contains(t, dw.ConfigMaps.Registrations(), watchKey)

		disabled := withRef
		disabled.SelfSignedCertificate = &commonv1.SelfSignedCertificate{Disabled: true}
		require.NoError(t, newReconciler(dw, disabled).ReconcilePublicHTTPCerts(t.Context(), internal))
		assert.NotContains(t, dw.ConfigMaps.Registrations(), watchKey)
	})

	t.Run("watch is removed together with the certificate secrets", func(t *testing.T) {
		dw := watches.NewDynamicWatches("testCtr")
		r := newReconciler(dw, withRef)
		require.NoError(t, r.ReconcilePublicHTTPCerts(t.Context(), internal))
		require.Contains(t, dw.ConfigMaps.Registrations(), watchKey)

		require.NoError(t, r.removeCAAndHTTPCertsSecrets(t.Context()))
		assert.NotContains(t, dw.ConfigMaps.Registrations(), watchKey)
	})
}

func TestWatchKeys_NamespaceScoped(t *testing.T) {
	tests := []struct {
		name string
		a, b types.NamespacedName
	}{
		{name: "same name, different namespaces", a: types.NamespacedName{Namespace: "ns1", Name: "es"}, b: types.NamespacedName{Namespace: "ns2", Name: "es"}},
		{name: "dash shifted between namespace and name", a: types.NamespacedName{Namespace: "team-a", Name: "es"}, b: types.NamespacedName{Namespace: "team", Name: "a-es"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.NotEqual(t, AdditionalCAWatchKey(esv1.ESNamer, tt.a), AdditionalCAWatchKey(esv1.ESNamer, tt.b))
			assert.NotEqual(t, CertificateWatchKey(esv1.ESNamer, tt.a), CertificateWatchKey(esv1.ESNamer, tt.b))
			assert.NotEqual(t, ClientCAWatchKey(esv1.ESNamer, tt.a), ClientCAWatchKey(esv1.ESNamer, tt.b))
		})
	}
}

// TestWatchKeys_Distinct checks that the watch keys of an owner do not collide, including when the namer
// would truncate a suffix that is too long.
func TestWatchKeys_Distinct(t *testing.T) {
	longestName := strings.Repeat("a", name.MaxResourceNameLength)
	tests := []struct {
		name      string
		namer     name.Namer
		ownerName string
	}{
		{name: "Elasticsearch namer", namer: esv1.ESNamer, ownerName: "es"},
		{name: "Elasticsearch namer, longest name", namer: esv1.ESNamer, ownerName: longestName},
		{name: "Agent namer", namer: name.NewNamer("agent"), ownerName: "agent"},
		{name: "Agent namer, longest name", namer: name.NewNamer("agent"), ownerName: longestName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, suffix := range []string{"http-certificate", "http-additional-cas", "client-cas"} {
				_, err := tt.namer.SafeSuffix(longestName, suffix)
				require.NoError(t, err)
			}
			owner := types.NamespacedName{Namespace: "ns", Name: tt.ownerName}
			keys := []string{
				CertificateWatchKey(tt.namer, owner),
				AdditionalCAWatchKey(tt.namer, owner),
				ClientCAWatchKey(tt.namer, owner),
			}
			slices.Sort(keys)
			assert.Len(t, slices.Compact(keys), 3)
		})
	}
}
