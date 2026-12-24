// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package stackmon

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	"k8s.io/apimachinery/pkg/util/validation/field"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/beatconfig"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/driver"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/events"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/stackmon/monitoring"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/stackmon/validations"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

// ReportUserConfigError adds err, the error returned by ReconcileUserConfigs, to the results of a reconciliation,
// unless they already hold an error, such as the one of a sidecar build that failed on the same configuration.
func ReportUserConfigError(results *reconciler.Results, err error) {
	if err != nil && !results.HasError() {
		results.WithError(err)
	}
}

// userConfigWatchName returns the name of the watch on the Secret referenced in the `configRef` of the metrics or logs
// monitoring of the resource.
// Slashes cannot appear in a Kubernetes name, so this cannot collide with common.ConfigRefWatchName.
func userConfigWatchName(resource types.NamespacedName, monitoringKind string) string {
	return fmt.Sprintf("%s/%s/monitoring-%s-configref", resource.Namespace, resource.Name, monitoringKind)
}

// RemoveUserConfigWatches removes the dynamic watches registered by ReconcileUserConfigs for the given resource.
// Controllers must call it when the resource is deleted or its namespace goes out of scope.
func RemoveUserConfigWatches(w watches.DynamicWatches, resource types.NamespacedName) {
	// an empty spec is enough, only the kind of each Beat is used
	for _, b := range validations.BeatConfigs(commonv1.Monitoring{}) {
		w.Secrets.RemoveHandlerForKey(userConfigWatchName(resource, b.Kind))
	}
}

// ReconcileUserConfigs keeps the dynamic watches on the `configRef` Secrets of the monitoring spec in sync, and reports
// an invalid Metricbeat or Filebeat configuration with an event, as the webhook cannot see the content of a `configRef`
// Secret. The configuration is validated as the webhook does: ValidateOutput, and the entries of the modules that the
// operator configures, which are given in modules. Only the Beats whose monitoring is enabled are considered.
// Call it on every reconciliation, even without monitoring, so that the watches are removed.
func ReconcileUserConfigs(ctx context.Context, d driver.Interface, resource monitoring.HasMonitoring, modules validations.ManagedModules) error {
	resourceNsn := types.NamespacedName{Namespace: resource.GetNamespace(), Name: resource.GetName()}
	// Both Beats are always reconciled, so that a problem with one leaves the watch of the other up to date, and the
	// errors are reported together.
	beats := validations.BeatConfigs(resource.GetMonitoring())
	errs := make([]error, 0, len(beats))
	for _, b := range beats {
		errs = append(errs, reconcileBeatUserConfig(ctx, d, resource, resourceNsn, b, modules.Of(b)))
	}
	return utilerrors.NewAggregate(errs)
}

func reconcileBeatUserConfig(
	ctx context.Context,
	d driver.Interface,
	resource monitoring.HasMonitoring,
	resourceNsn types.NamespacedName,
	b validations.BeatConfig,
	managedModules []string,
) error {
	// Without monitoring there is no sidecar: the configuration, which the webhook rejects in that case, is ignored.
	enabled := monitoring.AreEsRefsDefined(b.ElasticsearchRefs)
	// Watched only when beatUserConfig reads it, and before it does, so that creating a missing Secret triggers a
	// reconciliation.
	var secretNames []string
	if enabled && usesConfigRef(b) {
		secretNames = append(secretNames, b.ConfigRef.SecretName)
	}
	if err := watches.WatchUserProvidedSecrets(resourceNsn, d.DynamicWatches(), userConfigWatchName(resourceNsn, b.Kind), secretNames); err != nil {
		return err
	}
	if !enabled {
		return nil
	}

	cfg, err := beatUserConfig(ctx, d.K8sClient(), resourceNsn.Namespace, b)
	if err == nil {
		// the same check as when the sidecar configuration is built, see beatconfig.MergeModules
		if err = beatconfig.ValidateModuleEntries(cfg, b.ModulesPath(), managedModules, validations.ModuleConnectionKeys); err != nil {
			err = fmt.Errorf("%s: %w", userConfigSource(resourceNsn.Namespace, b), err)
		}
	}
	switch {
	case err == nil:
		return nil
	case apierrors.IsNotFound(err):
		msg := fmt.Sprintf("unable to retrieve %s secret %s/%s: not found", b.Path().Child("configRef"), resourceNsn.Namespace, b.ConfigRef.SecretName)
		k8s.EmitEvent(d.Recorder(), resource, corev1.EventTypeWarning, events.EventReasonUnexpected, events.EventActionGetSecret, msg)
	case errors.Is(err, common.ErrInvalidConfig):
		// the parsing error is not part of the event, as it may quote the content of the secret
		msg := fmt.Sprintf("unable to parse %s in %s secret %s/%s", b.SecretKey, b.Path().Child("configRef"), resourceNsn.Namespace, b.ConfigRef.SecretName)
		k8s.EmitEvent(d.Recorder(), resource, corev1.EventTypeWarning, events.EventReasonValidation, events.EventActionStackMonitoringReconciliation, msg)
	case isConfigError(err):
		k8s.EmitEvent(d.Recorder(), resource, corev1.EventTypeWarning, events.EventReasonValidation, events.EventActionStackMonitoringReconciliation, err.Error())
	default:
		// an error reading the Secret, such as a timeout, not a problem with the configuration
	}
	return err
}

// isConfigError reports whether err, returned by beatUserConfig or beatconfig.ValidateModuleEntries, is a problem with the
// user configuration, rather than an error reading the Secret.
func isConfigError(err error) bool {
	if errors.Is(err, common.ErrMissingConfigKey) {
		return true
	}
	if _, ok := errors.AsType[*beatconfig.InvalidModulesError](err); ok {
		return true
	}
	if _, ok := errors.AsType[*beatconfig.DuplicateModuleError](err); ok {
		return true
	}
	if _, ok := errors.AsType[*beatconfig.ProtectedModuleKeysError](err); ok {
		return true
	}
	// the field.ErrorList of the validation, as an aggregate
	_, ok := errors.AsType[utilerrors.Aggregate](err)
	return ok
}

// userConfigSource describes where the user configuration of the Beat is read from, in error and event messages.
func userConfigSource(namespace string, b validations.BeatConfig) string {
	if usesConfigRef(b) {
		return fmt.Sprintf("%s secret %s/%s", b.Path().Child("configRef"), namespace, b.ConfigRef.SecretName)
	}
	return b.Path().Child("config").String()
}

// usesConfigRef reports whether the configuration is read from the Secret referenced in `configRef`: `config` takes
// precedence over `configRef`, see beatUserConfig.
func usesConfigRef(b validations.BeatConfig) bool {
	return b.Config == nil && b.ConfigRef != nil && b.ConfigRef.SecretName != ""
}

// MetricbeatUserConfig returns the user-provided Metricbeat configuration of the monitoring spec, from `config` or
// from the secret referenced in `configRef`, or nil if none is provided.
func MetricbeatUserConfig(ctx context.Context, c k8s.Client, namespace string, m commonv1.Monitoring) (*settings.CanonicalConfig, error) {
	return beatUserConfig(ctx, c, namespace, validations.MetricbeatConfig(m))
}

// FilebeatUserConfig returns the user-provided Filebeat configuration of the monitoring spec, from `config` or
// from the secret referenced in `configRef`, or nil if none is provided.
func FilebeatUserConfig(ctx context.Context, c k8s.Client, namespace string, m commonv1.Monitoring) (*settings.CanonicalConfig, error) {
	return beatUserConfig(ctx, c, namespace, validations.FilebeatConfig(m))
}

// beatUserConfig returns the user-provided configuration of a Beat, or nil if none is provided, so that the sidecar
// configuration is then built as without this feature. Both ReconcileUserConfigs and the sidecar builders call it, so
// they apply the same rules and return the same errors.
// Setting both `config` and `configRef` is rejected by the validation, which the controllers run even when the webhook
// is disabled. `config` taking precedence over `configRef`, as for Beat, Agent and Logstash, is only a safeguard.
func beatUserConfig(ctx context.Context, c k8s.Client, namespace string, b validations.BeatConfig) (*settings.CanonicalConfig, error) {
	path := b.Path()
	var cfg *settings.CanonicalConfig
	switch {
	case b.Config != nil:
		path = path.Child("config")
		var err error
		if cfg, err = settings.NewCanonicalConfigFrom(b.Config.Data); err != nil {
			// as reported by the validation
			return nil, field.ErrorList{field.Invalid(path, "", fmt.Sprintf("unable to parse the configuration: %s", err))}.ToAggregate()
		}
	case usesConfigRef(b):
		path = path.Child("configRef")
		secretNsn := types.NamespacedName{Namespace: namespace, Name: b.ConfigRef.SecretName}
		parsed, err := common.ParseSecretConfig(ctx, c, secretNsn, b.SecretKey, "configRef", settings.Options)
		switch {
		case errors.Is(err, common.ErrInvalidConfig):
			// the parsing error is not part of the returned error, as it may quote the content of the secret, and the
			// controllers emit the errors they get in events
			return nil, fmt.Errorf("while parsing %s: %w %s in configRef secret %s", path, common.ErrInvalidConfig, b.SecretKey, secretNsn)
		case err != nil:
			return nil, fmt.Errorf("while parsing %s: %w", path, err)
		}
		// A list, such as module entries without `metricbeat.modules` or `filebeat.modules`, would be silently ignored,
		// as the configuration is read as a map.
		if parsed.IsArray() {
			return nil, field.ErrorList{field.Invalid(path, "", fmt.Sprintf("%s in configRef secret %s must be a map of settings, not a list",
				b.SecretKey, secretNsn))}.ToAggregate()
		}
		cfg = (*settings.CanonicalConfig)(parsed)
	default:
		return nil, nil
	}

	// The validation cannot see the content of a `configRef` Secret. For an inline `config`, this repeats it.
	if errs := validations.ValidateOutput(cfg, path); len(errs) > 0 {
		if usesConfigRef(b) {
			return nil, fmt.Errorf("%s in configRef secret %s/%s: %w", b.SecretKey, namespace, b.ConfigRef.SecretName, errs.ToAggregate())
		}
		return nil, errs.ToAggregate()
	}
	return cfg, nil
}
