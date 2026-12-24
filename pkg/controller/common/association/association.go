// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package association

import (
	"context"
	"hash"

	"github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/association"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	commonhash "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/hash"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

type configHashOptions struct {
	skipCA         bool
	skipClientCert bool
}

// ConfigHashOption customises which secrets WriteAssocsToConfigHash includes in the configHash.
type ConfigHashOption func(*configHashOptions)

// SkipCA excludes the CA certificates from the configHash, for workloads that hot-reload them from disk.
func SkipCA() ConfigHashOption {
	return func(o *configHashOptions) { o.skipCA = true }
}

// SkipClientCert excludes the client certificates and keys from the configHash, for workloads that hot-reload them from disk.
func SkipClientCert() ConfigHashOption {
	return func(o *configHashOptions) { o.skipClientCert = true }
}

// WriteAssocsToConfigHash dereferences auth, CA, client cert and custom secrets (if any) to include it in the configHash.
// CA and client cert secrets can be excluded through options.
func WriteAssocsToConfigHash(client k8s.Client, associations []commonv1.Association, configHash hash.Hash, opts ...ConfigHashOption) error {
	var o configHashOptions
	for _, opt := range opts {
		opt(&o)
	}
	for _, assoc := range associations {
		if err := writeAuthSecretToConfigHash(client, assoc, configHash); err != nil {
			return err
		}
		if !o.skipCA {
			if err := writeCASecretToConfigHash(client, assoc, configHash); err != nil {
				return err
			}
		}
		if !o.skipClientCert {
			if err := writeClientCertSecretToConfigHash(client, assoc, configHash); err != nil {
				return err
			}
		}
		if err := writeUnmanagedSecretToConfigHash(client, assoc, configHash, o.skipCA); err != nil {
			return err
		}
	}
	return nil
}

func writeAuthSecretToConfigHash(client k8s.Client, assoc commonv1.Association, configHash hash.Hash) error {
	assocConf, err := assoc.AssociationConf()
	if err != nil {
		return err
	}
	if !assocConf.AuthIsConfigured() {
		return nil
	}
	if assocConf.NoAuthRequired() {
		return nil
	}

	authSecretNsName := types.NamespacedName{
		Name:      assocConf.GetAuthSecretName(),
		Namespace: assoc.GetNamespace()}
	var authSecret corev1.Secret
	if err := client.Get(context.Background(), authSecretNsName, &authSecret); err != nil {
		return err
	}
	authSecretData, ok := authSecret.Data[assocConf.GetAuthSecretKey()]
	if !ok {
		return errors.Errorf("auth secret key %s doesn't exist", assocConf.GetAuthSecretKey())
	}

	_, _ = configHash.Write(authSecretData)

	return nil
}

func writeCASecretToConfigHash(client k8s.Client, assoc commonv1.Association, configHash hash.Hash) error {
	assocConf, err := assoc.AssociationConf()
	if err != nil {
		return err
	}
	if !assocConf.GetCACertProvided() {
		return nil
	}

	publicCASecretNsName := types.NamespacedName{
		Namespace: assoc.GetNamespace(),
		Name:      assocConf.GetCASecretName()}
	var publicCASecret corev1.Secret
	if err := client.Get(context.Background(), publicCASecretNsName, &publicCASecret); err != nil {
		return err
	}
	certPem, ok := publicCASecret.Data[certificates.CAFileName]
	if !ok {
		return errors.Errorf("public CA secret key %s doesn't exist", certificates.CAFileName)
	}

	_, _ = configHash.Write(certPem)

	return nil
}

func writeClientCertSecretToConfigHash(client k8s.Client, assoc commonv1.Association, configHash hash.Hash) error {
	assocConf, err := assoc.AssociationConf()
	if err != nil {
		return err
	}
	if !assocConf.ClientCertIsConfigured() {
		return nil
	}

	clientCertNsName := types.NamespacedName{
		Namespace: assoc.GetNamespace(),
		Name:      assocConf.GetClientCertSecretName(),
	}
	var clientCertSecret corev1.Secret
	if err := client.Get(context.Background(), clientCertNsName, &clientCertSecret); err != nil {
		return err
	}

	if certPem, ok := clientCertSecret.Data[certificates.CertFileName]; ok {
		_, _ = configHash.Write(certPem)
	}
	if keyPem, ok := clientCertSecret.Data[certificates.KeyFileName]; ok {
		_, _ = configHash.Write(keyPem)
	}

	return nil
}

func writeUnmanagedSecretToConfigHash(client k8s.Client, assoc commonv1.Association, configHash hash.Hash, skipCA bool) error {
	if !assoc.AssociationRef().IsExternal() {
		return nil
	}

	info, err := association.GetUnmanagedAssociationConnectionInfoFromSecret(client, assoc)
	if err != nil {
		return err
	}
	if skipCA {
		info.CaCert = ""
	}

	commonhash.WriteHashObject(configHash, info)
	return nil
}
