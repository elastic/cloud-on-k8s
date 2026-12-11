// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package association

import (
	"crypto/sha256"
	"hash/fnv"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	beatv1beta1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/beat/v1beta1"
	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/association"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	commonhash "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/hash"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

func associationFixture(conf *commonv1.AssociationConf) commonv1.Association {
	withAssoc := &beatv1beta1.Beat{Namespace: "test-ns"}
	esAssoc := beatv1beta1.BeatESAssociation{Beat: withAssoc}
	esAssoc.SetAssociationConf(conf)
	return &esAssoc
}

func Test_writeAuthSecretToConfigHash(t *testing.T) {
	for _, tt := range []struct {
		name       string
		client     k8s.Client
		assoc      commonv1.Association
		wantHashed string
		wantErr    bool
	}{
		{
			name:  "no association",
			assoc: associationFixture(nil),
		},
		{
			name:   "association secret missing",
			client: k8s.NewFakeClient(),
			assoc: associationFixture(&commonv1.AssociationConf{
				AuthSecretName: "secret-name",
				AuthSecretKey:  "secret-key",
			}),
			wantHashed: "",
			wantErr:    true,
		},
		{
			name: "association secret data missing",
			client: k8s.NewFakeClient(&corev1.Secret{
				Name:      "secret-name",
				Namespace: "test-ns",
			}),
			assoc: associationFixture(&commonv1.AssociationConf{
				AuthSecretName: "secret-name",
				AuthSecretKey:  "non-existing-key",
			}),
			wantHashed: "",
			wantErr:    true,
		},
		{
			name: "association secret data present",
			client: k8s.NewFakeClient(&corev1.Secret{
				Name:      "secret-name",
				Namespace: "test-ns",
				Data: map[string][]byte{
					"secret-key": []byte("123"),
				},
			}),
			assoc: associationFixture(&commonv1.AssociationConf{
				AuthSecretName: "secret-name",
				AuthSecretKey:  "secret-key",
			}),
			wantHashed: "123",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			configHashPassed := fnv.New32a()
			gotErr := writeAuthSecretToConfigHash(tt.client, tt.assoc, configHashPassed)
			require.Equal(t, tt.wantErr, gotErr != nil)

			configHash := fnv.New32a()
			_, _ = configHash.Write([]byte(tt.wantHashed))
			require.Equal(t, configHash.Sum32(), configHashPassed.Sum32())
		})
	}
}

func Test_writeCASecretToConfigHash(t *testing.T) {
	for _, tt := range []struct {
		name       string
		client     k8s.Client
		assoc      commonv1.Association
		wantHashed string
		wantErr    bool
	}{
		{
			name:  "no association",
			assoc: associationFixture(nil),
		},
		{
			name:   "association with a custom cert without ca",
			client: k8s.NewFakeClient(),
			assoc: associationFixture(&commonv1.AssociationConf{
				CACertProvided: false,
				CASecretName:   "ca-secret-name",
			}),
			wantHashed: "",
			wantErr:    false,
		},
		{
			name:   "association without ca",
			client: k8s.NewFakeClient(),
			assoc: associationFixture(&commonv1.AssociationConf{
				CACertProvided: false,
			}),
			wantHashed: "",
			wantErr:    false,
		},
		{
			name:   "association with ca, ca secret missing",
			client: k8s.NewFakeClient(),
			assoc: associationFixture(&commonv1.AssociationConf{
				CACertProvided: true,
				CASecretName:   "ca-secret-name",
			}),
			wantHashed: "",
			wantErr:    true,
		},
		{
			name: "association with ca, ca secret present, ca.crt missing",
			client: k8s.NewFakeClient(&corev1.Secret{
				Name:      "secret-name",
				Namespace: "test-ns",
			}),
			assoc: associationFixture(&commonv1.AssociationConf{
				CACertProvided: true,
				CASecretName:   "ca-secret-name",
			}),
			wantHashed: "",
			wantErr:    true,
		},
		{
			name: "association with ca, ca secret and ca.crt present",
			client: k8s.NewFakeClient(&corev1.Secret{
				Name:      "ca-secret-name",
				Namespace: "test-ns",
				Data: map[string][]byte{
					certificates.CAFileName: []byte("456"),
				},
			}),
			assoc: associationFixture(&commonv1.AssociationConf{
				CACertProvided: true,
				CASecretName:   "ca-secret-name",
			}),
			wantHashed: "456",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			configHashPassed := sha256.New224()
			gotErr := writeCASecretToConfigHash(tt.client, tt.assoc, configHashPassed)
			require.Equal(t, tt.wantErr, gotErr != nil)

			configHash := sha256.New224()
			_, _ = configHash.Write([]byte(tt.wantHashed))
			require.Equal(t, configHash.Sum(nil), configHashPassed.Sum(nil))
		})
	}
}

func Test_writeClientCertSecretToConfigHash(t *testing.T) {
	for _, tt := range []struct {
		name       string
		client     k8s.Client
		assoc      commonv1.Association
		wantHashed string
		wantErr    bool
	}{
		{
			name:  "no association conf",
			assoc: associationFixture(nil),
		},
		{
			name:   "client cert not configured",
			client: k8s.NewFakeClient(),
			assoc:  associationFixture(&commonv1.AssociationConf{}),
		},
		{
			name:   "client cert secret missing",
			client: k8s.NewFakeClient(),
			assoc: associationFixture(&commonv1.AssociationConf{
				ClientCertSecretName: "client-cert-secret",
			}),
			wantErr: true,
		},
		{
			name: "client cert secret with tls.crt and tls.key",
			client: k8s.NewFakeClient(&corev1.Secret{
				Name:      "client-cert-secret",
				Namespace: "test-ns",
				Data: map[string][]byte{
					certificates.CertFileName: []byte("cert-data"),
					certificates.KeyFileName:  []byte("key-data"),
				},
			}),
			assoc: associationFixture(&commonv1.AssociationConf{
				ClientCertSecretName: "client-cert-secret",
			}),
			wantHashed: "cert-datakey-data",
		},
		{
			name: "client cert secret with only tls.crt",
			client: k8s.NewFakeClient(&corev1.Secret{
				Name:      "client-cert-secret",
				Namespace: "test-ns",
				Data: map[string][]byte{
					certificates.CertFileName: []byte("cert-only"),
				},
			}),
			assoc: associationFixture(&commonv1.AssociationConf{
				ClientCertSecretName: "client-cert-secret",
			}),
			wantHashed: "cert-only",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			configHashPassed := sha256.New224()
			gotErr := writeClientCertSecretToConfigHash(tt.client, tt.assoc, configHashPassed)
			require.Equal(t, tt.wantErr, gotErr != nil)

			configHash := sha256.New224()
			_, _ = configHash.Write([]byte(tt.wantHashed))
			require.Equal(t, configHash.Sum(nil), configHashPassed.Sum(nil))
		})
	}
}

func Test_WriteAssocsToConfigHash(t *testing.T) {
	managedClient := k8s.NewFakeClient(
		&corev1.Secret{
			Name:      "auth-secret",
			Namespace: "test-ns",
			Data:      map[string][]byte{"auth-key": []byte("auth")},
		},
		&corev1.Secret{
			Name:      "ca-secret",
			Namespace: "test-ns",
			Data:      map[string][]byte{certificates.CAFileName: []byte("ca")},
		},
		&corev1.Secret{
			Name:      "client-cert-secret",
			Namespace: "test-ns",
			Data: map[string][]byte{
				certificates.CertFileName: []byte("cert"),
				certificates.KeyFileName:  []byte("key"),
			},
		},
	)
	managedAssoc := associationFixture(&commonv1.AssociationConf{
		AuthSecretName:       "auth-secret",
		AuthSecretKey:        "auth-key",
		CACertProvided:       true,
		CASecretName:         "ca-secret",
		ClientCertSecretName: "client-cert-secret",
	})

	unmanagedClient := k8s.NewFakeClient(&corev1.Secret{
		Name:      "external-es",
		Namespace: "test-ns",
		Data: map[string][]byte{
			"url":                   []byte("https://es.example.com"),
			"username":              []byte("user"),
			"password":              []byte("pass"),
			certificates.CAFileName: []byte("external-ca"),
		},
	})
	unmanagedAssoc := &beatv1beta1.BeatESAssociation{Beat: &beatv1beta1.Beat{
		Namespace: "test-ns",
		Spec: beatv1beta1.BeatSpec{
			ElasticsearchRef: commonv1.ElasticsearchSelector{ObjectSelector: commonv1.ObjectSelector{SecretName: "external-es"}},
		},
	}}

	for _, tt := range []struct {
		name          string
		client        k8s.Client
		assoc         commonv1.Association
		opts          []ConfigHashOption
		wantHashed    string
		wantUnmanaged *association.UnmanagedAssociationConnectionInfo
	}{
		{
			name:       "managed association without options",
			client:     managedClient,
			assoc:      managedAssoc,
			wantHashed: "authcacertkey",
		},
		{
			name:       "managed association skipping the CA",
			client:     managedClient,
			assoc:      managedAssoc,
			opts:       []ConfigHashOption{SkipCA()},
			wantHashed: "authcertkey",
		},
		{
			name:       "managed association skipping the client certificate",
			client:     managedClient,
			assoc:      managedAssoc,
			opts:       []ConfigHashOption{SkipClientCert()},
			wantHashed: "authca",
		},
		{
			name:       "managed association skipping the CA and the client certificate",
			client:     managedClient,
			assoc:      managedAssoc,
			opts:       []ConfigHashOption{SkipCA(), SkipClientCert()},
			wantHashed: "auth",
		},
		{
			name:   "unmanaged association without options",
			client: unmanagedClient,
			assoc:  unmanagedAssoc,
			wantUnmanaged: &association.UnmanagedAssociationConnectionInfo{
				URL:      "https://es.example.com",
				Username: "user",
				Password: "pass",
				CaCert:   "external-ca",
			},
		},
		{
			name:   "unmanaged association skipping the CA",
			client: unmanagedClient,
			assoc:  unmanagedAssoc,
			opts:   []ConfigHashOption{SkipCA()},
			wantUnmanaged: &association.UnmanagedAssociationConnectionInfo{
				URL:      "https://es.example.com",
				Username: "user",
				Password: "pass",
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			configHashPassed := sha256.New224()
			require.NoError(t, WriteAssocsToConfigHash(tt.client, []commonv1.Association{tt.assoc}, configHashPassed, tt.opts...))

			configHash := sha256.New224()
			_, _ = configHash.Write([]byte(tt.wantHashed))
			if tt.wantUnmanaged != nil {
				commonhash.WriteHashObject(configHash, tt.wantUnmanaged)
			}
			require.Equal(t, configHash.Sum(nil), configHashPassed.Sum(nil))
		})
	}
}
