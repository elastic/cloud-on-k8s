// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package validations

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/blang/semver/v4"
	"k8s.io/apimachinery/pkg/util/validation/field"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/beatconfig"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/stackmon/monitoring"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
)

const (
	UnsupportedVersionMsg       = "Unsupported version for Stack Monitoring. Required >= %s."
	InvalidElasticsearchRefsMsg = "Only one Elasticsearch reference is supported for %s Stack Monitoring"

	InvalidKibanaElasticsearchRefForStackMonitoringMsg = "Kibana must be associated to an Elasticsearch cluster through elasticsearchRef in order to enable monitoring metrics features"
	InvalidBeatsElasticsearchRefForStackMonitoringMsg  = "Beats must be associated to an Elasticsearch cluster through elasticsearchRef in order to enable monitoring metrics features"

	SingleConfigSourceMsg = "Specify at most one of [`config`, `configRef`], not both"

	EmptyConfigRefMsg = "`secretName` must be set"

	ConfigWithoutElasticsearchRefsMsg = "The Beat is only deployed when `elasticsearchRefs` is set, remove the configuration or set `elasticsearchRefs`"
	InvalidOutputMsg                  = "Only the `elasticsearch` output can be configured, the operator injects its connection settings"
	OutputOwnedSettingMsg             = "The operator manages this setting of the `elasticsearch` output, to keep the Beat connected to the monitoring cluster"
	CloudSettingsMsg                  = "The cloud settings would overwrite the hosts and credentials of the `elasticsearch` output, which the operator manages"
	NotAMapMsg                        = "Must be a map of settings"

	// elasticsearchOutput is the only output the monitoring Beats can be configured with.
	elasticsearchOutput = "elasticsearch"
	// cloudSection is the section of the Beat configuration that overwrites the hosts and the credentials of the output.
	cloudSection = "cloud"
)

// OutputOwnedKeys are the keys of the `elasticsearch` output that the operator owns: the ones that define where and how
// the Beat connects, generated from the association with the monitoring cluster, and `enabled`, as the Beat must keep
// its only output. The user configuration cannot set them.
var OutputOwnedKeys = []string{
	"hosts", "protocol", "path", "proxy_url", "proxy_headers", "proxy_disable",
	"username", "password", "api_key", "kerberos", "auth", "headers", "ssl", "enabled",
}

// ModuleConnectionKeys are the keys of a Beat module that the operator generates to reach, and authenticate against,
// the monitored resource. The user configuration cannot set them in the entry of a module the operator configures.
var ModuleConnectionKeys = []string{
	"hosts", "path", "basepath", "proxy_url", "proxy_headers", "proxy_disable",
	"username", "password", "api_key", "bearer_token_file", "auth", "headers", "ssl",
}

// ManagedModules are the modules the operator configures in the Metricbeat and Filebeat sidecars of a kind of resource.
// They must match the modules of its Beat configurations.
type ManagedModules struct {
	Metricbeat []string
	Filebeat   []string
}

var (
	ElasticsearchModules = ManagedModules{Metricbeat: []string{"elasticsearch"}, Filebeat: []string{"elasticsearch"}}
	KibanaModules        = ManagedModules{Metricbeat: []string{"kibana"}, Filebeat: []string{"kibana"}}
	LogstashModules      = ManagedModules{Metricbeat: []string{"logstash"}, Filebeat: []string{"logstash"}}
	// BeatModules has no Filebeat module: the Filebeat of a Beat collects its logs with an input.
	BeatModules = ManagedModules{Metricbeat: []string{"beat"}, Filebeat: []string{}}
)

// Of returns the modules the operator configures in the given Beat.
func (m ManagedModules) Of(b BeatConfig) []string {
	if b.Name == metricbeatName {
		return m.Metricbeat
	}
	return m.Filebeat
}

const (
	// MetricsKind and LogsKind are the fields of the monitoring spec holding the Metricbeat and Filebeat settings.
	MetricsKind = "metrics"
	LogsKind    = "logs"

	metricbeatName = "metricbeat"
	filebeatName   = "filebeat"
)

// BeatConfig is the user-provided configuration of one of the Stack Monitoring Beats, with what identifies the Beat.
type BeatConfig struct {
	// Kind is the field of the monitoring spec holding the Beat settings, MetricsKind or LogsKind.
	Kind string
	// Name is the name of the Beat, which is also the root of the path of its modules.
	Name string
	// SecretKey is the key holding the configuration in the Secret referenced in ConfigRef.
	SecretKey         string
	ElasticsearchRefs []commonv1.ObjectSelector
	Config            *commonv1.Config
	ConfigRef         *commonv1.ConfigSource
}

// MetricbeatConfig returns the user-provided Metricbeat configuration of the monitoring spec.
func MetricbeatConfig(m commonv1.Monitoring) BeatConfig {
	return BeatConfig{
		Kind:              MetricsKind,
		Name:              metricbeatName,
		SecretKey:         commonv1.MetricbeatConfigFileName,
		ElasticsearchRefs: m.Metrics.ElasticsearchRefs,
		Config:            m.Metrics.Config,
		ConfigRef:         m.Metrics.ConfigRef,
	}
}

// FilebeatConfig returns the user-provided Filebeat configuration of the monitoring spec.
func FilebeatConfig(m commonv1.Monitoring) BeatConfig {
	return BeatConfig{
		Kind:              LogsKind,
		Name:              filebeatName,
		SecretKey:         commonv1.FilebeatConfigFileName,
		ElasticsearchRefs: m.Logs.ElasticsearchRefs,
		Config:            m.Logs.Config,
		ConfigRef:         m.Logs.ConfigRef,
	}
}

// BeatConfigs returns the user-provided configurations of both Beats of the monitoring spec.
func BeatConfigs(m commonv1.Monitoring) []BeatConfig {
	return []BeatConfig{MetricbeatConfig(m), FilebeatConfig(m)}
}

// Path returns the path of the Beat settings in the resource.
func (b BeatConfig) Path() *field.Path {
	return field.NewPath("spec", "monitoring", b.Kind)
}

// ModulesPath returns the path of the list of modules in the Beat configuration.
func (b BeatConfig) ModulesPath() []string {
	return []string{b.Name, "modules"}
}

var (
	// MinStackVersion is the minimum Stack version to enable Stack Monitoring on an Elastic Stack application..
	// This requirement comes from the fact that we configure Elasticsearch to write logs to disk for Filebeat
	// via the env var ES_LOG_STYLE available from this version.
	MinStackVersion = version.MustParse("7.14.0-SNAPSHOT")
)

// Validate validates that the resource version is supported for Stack Monitoring and that there is exactly one
// Elasticsearch reference defined to send monitoring data when Stack Monitoring is defined
func Validate(resource monitoring.HasMonitoring, version string, minVersion version.Version) field.ErrorList {
	var errs field.ErrorList
	if monitoring.IsDefined(resource) {
		err := IsSupportedVersion(version, minVersion)
		if err != nil {
			finalMinStackVersion, _ := semver.FinalizeVersion(minVersion.String()) // discards prerelease suffix
			errs = append(errs, field.Invalid(field.NewPath("spec").Child("version"), version,
				fmt.Sprintf(UnsupportedVersionMsg, finalMinStackVersion)))
		}
	}
	refs := resource.GetMonitoringMetricsRefs()
	if monitoring.AreEsRefsDefined(refs) && len(refs) != 1 {
		errs = append(errs, field.Invalid(field.NewPath("spec").Child("monitoring").Child("metrics").Child("elasticsearchRefs"),
			refs, fmt.Sprintf(InvalidElasticsearchRefsMsg, "Metrics")))
	}
	refs = resource.GetMonitoringLogsRefs()
	if monitoring.AreEsRefsDefined(refs) && len(refs) != 1 {
		errs = append(errs, field.Invalid(field.NewPath("spec").Child("monitoring").Child("logs").Child("elasticsearchRefs"),
			refs, fmt.Sprintf(InvalidElasticsearchRefsMsg, "Logs")))
	}
	return errs
}

// IsSupportedVersion returns error if the resource version is not supported for Stack Monitoring
func IsSupportedVersion(v string, minVersion version.Version) error {
	ver, err := version.Parse(v)
	if err != nil {
		return err
	}
	if ver.LT(minVersion) {
		return fmt.Errorf("unsupported version for Stack Monitoring: required >= %s", minVersion)
	}
	return nil
}

// ValidateConfigs validates the user-provided Metricbeat and Filebeat configurations of the monitoring spec. For each
// Beat, the configuration can only be set when its monitoring is enabled (`elasticsearchRefs`), `config` and
// `configRef` are mutually exclusive, and the inline `config` must pass ValidateOutput and have at most one entry,
// without connection settings, for each of the modules the operator configures. The content of a `configRef` Secret is
// not visible here.
func ValidateConfigs(m commonv1.Monitoring, modules ManagedModules) field.ErrorList {
	beats := BeatConfigs(m)
	errs := make(field.ErrorList, 0, len(beats))
	for _, b := range beats {
		errs = append(errs, validateConfig(b, modules.Of(b))...)
	}
	return errs
}

func validateConfig(b BeatConfig, managedModules []string) field.ErrorList {
	var errs field.ErrorList
	path := b.Path()
	// The sidecar is only deployed when the monitoring is enabled, so the configuration would never be used.
	if !monitoring.AreEsRefsDefined(b.ElasticsearchRefs) {
		if b.Config != nil {
			errs = append(errs, field.Forbidden(path.Child("config"), ConfigWithoutElasticsearchRefsMsg))
		}
		if b.ConfigRef != nil {
			errs = append(errs, field.Forbidden(path.Child("configRef"), ConfigWithoutElasticsearchRefsMsg))
		}
		return errs
	}
	if b.Config != nil && b.ConfigRef != nil {
		errs = append(errs,
			field.Forbidden(path.Child("config"), SingleConfigSourceMsg),
			field.Forbidden(path.Child("configRef"), SingleConfigSourceMsg),
		)
	}
	if b.ConfigRef != nil && b.ConfigRef.SecretName == "" {
		errs = append(errs, field.Required(path.Child("configRef", "secretName"), EmptyConfigRefMsg))
	}
	if b.Config == nil {
		return errs
	}
	cfg, err := settings.NewCanonicalConfigFrom(b.Config.Data)
	if err != nil {
		return append(errs, field.Invalid(path.Child("config"), "", fmt.Sprintf("unable to parse the configuration: %s", err)))
	}
	errs = append(errs, ValidateOutput(cfg, path.Child("config"))...)
	// the same check as when the sidecar configuration is built, see beatconfig.MergeModules
	if err := beatconfig.ValidateModuleEntries(cfg, b.ModulesPath(), managedModules, ModuleConnectionKeys); err != nil {
		if _, invalid := errors.AsType[*beatconfig.InvalidModulesError](err); invalid {
			errs = append(errs, field.Invalid(path.Child("config"), "", err.Error()))
		} else {
			errs = append(errs, field.Forbidden(path.Child("config"), err.Error()))
		}
	}
	return errs
}

// ValidateOutput rejects a Beat configuration that defines an output other than Elasticsearch, in nested or dotted
// form, that sets one of the OutputOwnedKeys of the `elasticsearch` output, or that sets `cloud`: a Beat only supports
// one output, and the operator generates its connection settings. `output` and `output.elasticsearch` must be maps, as
// they are merged with the generated output. It also runs at reconcile time. A nil configuration is valid.
func ValidateOutput(cfg *settings.CanonicalConfig, path *field.Path) field.ErrorList {
	if cfg == nil {
		return nil
	}
	var raw map[string]any
	if err := cfg.Unpack(&raw); err != nil {
		return field.ErrorList{field.Invalid(path, "", fmt.Sprintf("unable to parse the configuration: %s", err))}
	}
	var errs field.ErrorList
	// A list would be merged with the generated output into a map with index keys ("0", ...): an output section with
	// several outputs, which the Beat refuses to start with, or settings the output ignores. A scalar would be replaced.
	output, ok := mapValue(raw, "output")
	if !ok {
		errs = append(errs, field.Invalid(path.Child("output"), "", NotAMapMsg))
	}
	for _, name := range slices.Sorted(maps.Keys(output)) {
		if name != elasticsearchOutput {
			errs = append(errs, field.Forbidden(path.Child("output", name), InvalidOutputMsg))
		}
	}
	es, ok := mapValue(output, elasticsearchOutput)
	if !ok {
		errs = append(errs, field.Invalid(path.Child("output", elasticsearchOutput), "", NotAMapMsg))
	}
	// rejected whatever their value, `enabled: true` included
	for _, key := range OutputOwnedKeys {
		if _, found := es[key]; found {
			errs = append(errs, field.Forbidden(path.Child("output", elasticsearchOutput, key), OutputOwnedSettingMsg))
		}
	}
	if _, found := raw[cloudSection]; found {
		errs = append(errs, field.Forbidden(path.Child(cloudSection), CloudSettingsMsg))
	}
	return errs
}

// mapValue returns the value of key in m if it is a map. An unset or null value is accepted as an empty map, as merging
// ignores it. The value is not part of the errors built from it, as it may come from the content of a `configRef` Secret.
func mapValue(m map[string]any, key string) (map[string]any, bool) {
	value, found := m[key]
	if !found || value == nil {
		return nil, true
	}
	valueMap, ok := value.(map[string]any)
	return valueMap, ok
}
