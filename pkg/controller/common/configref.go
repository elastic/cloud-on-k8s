// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package common

import (
	"context"
	"fmt"

	"github.com/elastic/go-ucfg"
	uyaml "github.com/elastic/go-ucfg/yaml"

	"github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/driver"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/events"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

// ConfigRefWatchName returns the name of the watch registered on the secret referenced in `configRef`.
func ConfigRefWatchName(resource types.NamespacedName) string {
	return fmt.Sprintf("%s-%s-configref", resource.Namespace, resource.Name)
}

// ParseConfigRef retrieves the content of a secret referenced in `configRef`, sets up dynamic watches for that secret,
// and parses the secret content into a CanonicalConfig.
func ParseConfigRef(
	driver driver.Interface,
	resource runtime.Object, // eg. Beat, EnterpriseSearch
	configRef *commonv1.ConfigSource,
	secretKey string, // retrieve config data from that entry in the secret
) (*settings.CanonicalConfig, error) {
	parsed, err := ParseConfigRefToConfig(driver, resource, configRef, secretKey, ConfigRefWatchName, settings.Options)
	if err != nil {
		return nil, err
	}
	return (*settings.CanonicalConfig)(parsed), nil
}

// ParseConfigRefToConfig retrieves the content of a secret referenced in `configRef`, sets up dynamic watches for that secret,
// and parses the secret content into ucfg.Config.
func ParseConfigRefToConfig(
	driver driver.Interface,
	resource runtime.Object, // eg. Beat, EnterpriseSearch
	configRef *commonv1.ConfigSource,
	secretKey string, // retrieve config data from that entry in the secret
	configRefWatchName func(types.NamespacedName) string,
	configOptions []ucfg.Option,
) (*ucfg.Config, error) {
	var ref *commonv1.ConfigMapOrSecretSource
	if configRef != nil {
		ref = &commonv1.ConfigMapOrSecretSource{SecretRef: configRef.SecretRef}
	}
	return ParseConfigMapOrSecretRefToConfig(driver, resource, ref, secretKey, "configRef", configRefWatchName, nil, configOptions)
}

// ParseConfigMapOrSecretRefToConfig retrieves config from either a Secret or ConfigMap referenced in ref,
// manages dynamic watches for both sources, and parses the content into ucfg.Config.
// refName is used in error/event messages (e.g. "configRef", "pipelinesRef").
// configMapWatchName may be nil when ConfigMap sources are not supported by the caller.
func ParseConfigMapOrSecretRefToConfig(
	driver driver.Interface,
	resource runtime.Object,
	ref *commonv1.ConfigMapOrSecretSource,
	key string,
	refName string,
	secretWatchName func(types.NamespacedName) string,
	configMapWatchName func(types.NamespacedName) string,
	configOptions []ucfg.Option,
) (*ucfg.Config, error) {
	resourceMeta, err := meta.Accessor(resource)
	if err != nil {
		return nil, err
	}
	namespace := resourceMeta.GetNamespace()
	resourceNsn := types.NamespacedName{Namespace: namespace, Name: resourceMeta.GetName()}

	var secretNsn *types.NamespacedName
	var configMapNsn *types.NamespacedName
	if ref != nil {
		switch {
		case ref.SecretName != "" && ref.ConfigMapName != "":
			return nil, fmt.Errorf("cannot specify both secret and configMap at the same time")
		case ref.SecretName != "":
			secretNsn = &types.NamespacedName{Namespace: namespace, Name: ref.SecretName}
		case ref.ConfigMapName != "":
			configMapNsn = &types.NamespacedName{Namespace: namespace, Name: ref.ConfigMapName}
		}
	}

	// Watches are registered before fetching so that a missing object is still watched
	// and triggers reconciliation once it is created.
	if secretWatchName != nil {
		var secretNames []string
		if secretNsn != nil {
			secretNames = append(secretNames, secretNsn.Name)
		}
		if err := watches.WatchUserProvidedSecrets(resourceNsn, driver.DynamicWatches(), secretWatchName(resourceNsn), secretNames); err != nil {
			return nil, err
		}
	}
	if configMapWatchName != nil {
		var configMapNsns []types.NamespacedName
		if configMapNsn != nil {
			configMapNsns = append(configMapNsns, *configMapNsn)
		}
		if err := watches.WatchUserProvidedConfigMaps(resourceNsn, driver.DynamicWatches(), configMapWatchName(resourceNsn), configMapNsns); err != nil {
			return nil, err
		}
	}

	switch {
	case secretNsn != nil:
		parsed, err := ParseSecretConfig(context.Background(), driver.K8sClient(), *secretNsn, key, refName, configOptions)
		switch {
		case errors.Is(err, ErrMissingConfigKey):
			k8s.EmitEvent(driver.Recorder(), resource, corev1.EventTypeWarning, events.EventReasonUnexpected, events.EventActionGetSecret, err.Error())
		case errors.Is(err, ErrInvalidConfig):
			// the parsing error is not part of the event, as it may quote the content of the secret
			msg := fmt.Sprintf("unable to parse %s in %s", key, secretSource(refName, *secretNsn))
			k8s.EmitEvent(driver.Recorder(), resource, corev1.EventTypeWarning, events.EventReasonUnexpected, events.EventActionParseSecret, msg)
		}
		return parsed, err
	case configMapNsn != nil:
		var cm corev1.ConfigMap
		if err := driver.K8sClient().Get(context.Background(), *configMapNsn, &cm); err != nil {
			return nil, err
		}
		source := fmt.Sprintf("%s configmap %s/%s", refName, namespace, ref.ConfigMapName)
		d, exists := cm.Data[key]
		if !exists {
			msg := fmt.Sprintf("unable to retrieve %s: missing key %s", source, key)
			k8s.EmitEvent(driver.Recorder(), resource, corev1.EventTypeWarning, events.EventReasonUnexpected, events.EventActionGetConfigMap, msg)
			return nil, errors.New(msg)
		}
		parsed, err := uyaml.NewConfig([]byte(d), configOptions...)
		if err != nil {
			msg := fmt.Sprintf("unable to parse %s in %s", key, source)
			k8s.EmitEvent(driver.Recorder(), resource, corev1.EventTypeWarning, events.EventReasonUnexpected, events.EventActionParseConfigMap, msg)
			return nil, errors.Wrap(err, msg)
		}
		return parsed, nil
	default:
		return nil, nil
	}
}

var (
	// ErrMissingConfigKey: the secret does not have the key.
	ErrMissingConfigKey = errors.New("missing key")
	// ErrInvalidConfig: the content of the key cannot be parsed.
	ErrInvalidConfig = errors.New("unable to parse")
)

// secretSource describes the secret referenced in refName, in error and event messages.
func secretSource(refName string, secretNsn types.NamespacedName) string {
	return fmt.Sprintf("%s secret %s/%s", refName, secretNsn.Namespace, secretNsn.Name)
}

// ParseSecretConfig retrieves the secret and parses the content of its key into ucfg.Config. Unlike
// ParseConfigMapOrSecretRefToConfig, it neither manages watches nor emits events. refName is used in error messages
// (e.g. "configRef"). The returned error wraps ErrMissingConfigKey when the secret does not have the key, and
// ErrInvalidConfig when its content cannot be parsed.
func ParseSecretConfig(
	ctx context.Context,
	c k8s.Client,
	secretNsn types.NamespacedName,
	key string,
	refName string,
	configOptions []ucfg.Option,
) (*ucfg.Config, error) {
	var secret corev1.Secret
	if err := c.Get(ctx, secretNsn, &secret); err != nil {
		return nil, err
	}
	source := secretSource(refName, secretNsn)
	d, exists := secret.Data[key]
	if !exists {
		return nil, fmt.Errorf("unable to retrieve %s: %w %s", source, ErrMissingConfigKey, key)
	}
	parsed, err := uyaml.NewConfig(d, configOptions...)
	if err != nil {
		return nil, fmt.Errorf("%w %s in %s: %w", ErrInvalidConfig, key, source, err)
	}
	return parsed, nil
}
