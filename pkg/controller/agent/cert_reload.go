// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package agent

import (
	"encoding/json"
	"path"
	"slices"

	corev1 "k8s.io/api/core/v1"

	agentv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/agent/v1alpha1"
	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/association"
	commonassociation "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/association"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/events"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

// fleetOutputsLookupMinKibanaVersion is the minimum Kibana version that returns the compiled agent policy at every
// revision Fleet deploys, including those deployed only as version-specific policies
// (https://github.com/elastic/kibana/pull/283071).
var fleetOutputsLookupMinKibanaVersion = version.MinFor(9, 5, 2)

// certHashAssocOptions returns the options excluding the hot-reloaded association certificates from the configHash.
func certHashAssocOptions(certHotReload bool) []commonassociation.ConfigHashOption {
	if !certHotReload {
		return nil
	}
	return []commonassociation.ConfigHashOption{commonassociation.SkipCA(), commonassociation.SkipClientCert()}
}

// sslReloadSettings holds the ssl settings that control whether Elastic Agent reloads the certificates of a TLS
// connection. They are not unpacked as booleans, as they can hold a variable, such as ${env.VAR}, that only Elastic
// Agent resolves.
type sslReloadSettings struct {
	CertificateReload struct {
		Enabled any `config:"enabled"`
	} `config:"certificate_reload"`
	// RestartOnCertChange is the deprecated alias of CertificateReload, honored by the beatsauth extension of the
	// OTel collector when certificate_reload.enabled is not set.
	RestartOnCertChange struct {
		Enabled any `config:"enabled"`
	} `config:"restart_on_cert_change"`
}

// reloadDisabled returns true when ssl.certificate_reload.enabled, or its ssl.restart_on_cert_change.enabled alias if
// not set, is set to anything but true, such as false or a variable ECK cannot evaluate. Reloading is enabled when
// neither setting is set.
func (s sslReloadSettings) reloadDisabled() bool {
	enabled := s.CertificateReload.Enabled
	if enabled == nil {
		enabled = s.RestartOnCertChange.Enabled
	}
	return enabled != nil && enabled != true
}

// sslReloadConfig holds the certificate reloading settings of a TLS connection of the user config.
type sslReloadConfig struct {
	SSL sslReloadSettings `config:"ssl"`
}

// otelOverride holds the settings Elastic Agent merges over an Elasticsearch output when it runs in the OTel
// collector.
type otelOverride struct {
	Exporter struct {
		Endpoint  string   `config:"endpoint"`
		Endpoints []string `config:"endpoints"`
		CloudID   string   `config:"cloudid"`
		// Auth, when set, replaces the beatsauth authenticator, so the exporter no longer reloads the CA.
		Auth any `config:"auth"`
	} `config:"exporter"`
	Extensions struct {
		BeatsAuth struct {
			Endpoints []string  `config:"endpoints"`
			SSL       outputSSL `config:"ssl"`
		} `config:"beatsauth"`
	} `config:"extensions"`
}

func (o otelOverride) ssl() outputSSL {
	return o.Extensions.BeatsAuth.SSL
}

// targetsURL returns true when no OTel override redirects the output away from esURL, or when any overridden endpoints
// all target esURL.
func (o otelOverride) targetsURL(esURL string) bool {
	if o.Exporter.CloudID != "" {
		return false
	}
	if o.Exporter.Endpoint != "" && !targetsURL([]string{o.Exporter.Endpoint}, esURL) {
		return false
	}
	if o.Exporter.Endpoints != nil && !targetsURL(o.Exporter.Endpoints, esURL) {
		return false
	}
	if o.Extensions.BeatsAuth.Endpoints != nil && !targetsURL(o.Extensions.BeatsAuth.Endpoints, esURL) {
		return false
	}
	return true
}

// outputSSL holds the TLS settings of an Elasticsearch output that matter to ECK.
type outputSSL struct {
	Reload                 sslReloadSettings `config:",inline"`
	CertificateAuthorities []string          `config:"certificate_authorities"`
	CATrustedFingerprint   string            `config:"ca_trusted_fingerprint"`
}

// caTrustSet returns true when the CAs to trust are set, with a CA list, even empty, or a CA fingerprint.
func (s outputSSL) caTrustSet() bool {
	return s.CertificateAuthorities != nil || s.CATrustedFingerprint != ""
}

// cloudIDConfig holds the Cloud ID settings that override an Elasticsearch output's hosts.
type cloudIDConfig struct {
	CloudID string `config:"cloud_id"`
	Cloud   struct {
		ID string `config:"id"`
	} `config:"cloud"`
}

func (c cloudIDConfig) set() bool {
	return c.CloudID != "" || c.Cloud.ID != ""
}

// OutputSettings holds the settings of an Elasticsearch output that matter to ECK, in the user config and in the
// compiled agent policy. It is exported, as the config library only unpacks exported embedded types.
type OutputSettings struct {
	Hosts []string      `config:"hosts"`
	Cloud cloudIDConfig `config:",inline"`
	SSL   outputSSL     `config:"ssl"`
	OTel  otelOverride  `config:"otel"`
}

func (o OutputSettings) reloadDisabled() bool {
	return o.SSL.Reload.reloadDisabled() || o.OTel.ssl().Reload.reloadDisabled() || o.OTel.Exporter.Auth != nil
}

func (o OutputSettings) caTrustSet() bool {
	return o.SSL.caTrustSet() || o.OTel.ssl().caTrustSet()
}

// userOutput holds the settings of an output of the user config.
type userOutput struct {
	OutputSettings `config:",inline"`
}

// targetsURL returns true when the output is not redirected away from esURL. An output without hosts keeps the hosts
// of the Fleet one.
func (o userOutput) targetsURL(esURL string) bool {
	return !o.Cloud.set() && (len(o.Hosts) == 0 || targetsURL(o.Hosts, esURL)) && o.OTel.targetsURL(esURL)
}

// policyOutput holds the settings of an output of the compiled agent policy.
type policyOutput struct {
	Type           string `config:"type"`
	OutputSettings `config:",inline"`
}

// targetsURL returns true when all the hosts of the output are esURL.
func (o policyOutput) targetsURL(esURL string) bool {
	return !o.Cloud.set() && targetsURL(o.Hosts, esURL) && o.OTel.targetsURL(esURL)
}

// isElasticsearchOutputType returns true for the types of the Elasticsearch outputs of the compiled agent policy. The
// policy keeps the type remote_elasticsearch for remote outputs, which Fleet Server serves to Elastic Agent as
// Elasticsearch outputs, so they get the same treatment.
func isElasticsearchOutputType(outputType string) bool {
	return outputType == "elasticsearch" || outputType == "remote_elasticsearch"
}

// parsePolicyOutput parses an output of the compiled agent policy, which can hold dotted keys merged by Fleet from the
// output config_yaml. Only the type of non-Elasticsearch outputs is parsed.
func parsePolicyOutput(raw json.RawMessage) (policyOutput, error) {
	cfg, err := settings.ParseConfig(raw)
	if err != nil {
		return policyOutput{}, err
	}
	var outputType struct {
		Type string `config:"type"`
	}
	if err := cfg.Unpack(&outputType); err != nil {
		return policyOutput{}, err
	}
	if !isElasticsearchOutputType(outputType.Type) {
		return policyOutput{Type: outputType.Type}, nil
	}
	var output policyOutput
	if err := cfg.Unpack(&output); err != nil {
		return policyOutput{}, err
	}
	return output, nil
}

// certHotReloadEnabled returns true when the Agent version reloads certificates from disk, the user config does not
// declare top-level OTel exporters, and it does not disable reloading for the Fleet connection, the Fleet Server
// listener and bootstrap output, or any output. If the user config cannot be parsed, it logs the error and returns
// false so the Pods keep rolling on certificate rotation.
func certHotReloadEnabled(params Params, userConfig *settings.CanonicalConfig) bool {
	if params.AgentVersion.LT(agentv1alpha1.CertHotReloadMinVersion) {
		return false
	}
	if userConfig == nil {
		return true
	}
	var cfg struct {
		Fleet struct {
			SSL    sslReloadSettings `config:"ssl"`
			Server struct {
				// the Fleet Server listener
				SSL sslReloadSettings `config:"ssl"`
				// the bootstrap output Fleet Server falls back to when the policy output cannot connect
				Output struct {
					Elasticsearch sslReloadConfig `config:"elasticsearch"`
				} `config:"output"`
			} `config:"server"`
		} `config:"fleet"`
		Outputs map[string]userOutput `config:"outputs"`
		// Top-level OTel exporters can use configtls directly, which loads ca_file once and never reloads it.
		Exporters map[string]any `config:"exporters"`
	}
	if err := userConfig.Unpack(&cfg); err != nil {
		params.Logger().V(1).Info("Cannot parse the Agent config for certificate reloading, certificate reloading is considered disabled", "error", err.Error())
		k8s.EmitEventf(params.EventRecorder, &params.Agent, corev1.EventTypeWarning, events.EventReasonValidation, events.EventActionUserConfiguration,
			"Cannot parse the Agent config for certificate reloading, certificate reloading is considered disabled: %v", err)
		return false
	}
	if len(cfg.Exporters) > 0 {
		params.Logger().V(1).Info("Agent config declares top-level OTel exporters, certificate reloading is considered disabled")
		return false
	}
	if cfg.Fleet.SSL.reloadDisabled() || cfg.Fleet.Server.SSL.reloadDisabled() || cfg.Fleet.Server.Output.Elasticsearch.SSL.reloadDisabled() {
		return false
	}
	for _, output := range cfg.Outputs {
		if output.reloadDisabled() {
			return false
		}
	}
	return true
}

// fleetOutputsLookupSupported returns true when the Kibana the Agent is related to returns the compiled agent policy at
// every deployed revision, and the Pods enroll in the agent policy ECK looks up.
func fleetOutputsLookupSupported(params Params) (bool, error) {
	if fleetPolicyEnvOverridden(params.GetPodTemplate()) {
		return false, nil
	}
	kbAssociation, err := association.SingleAssociationOfType(params.Agent.GetAssociations(), commonv1.KibanaAssociationType)
	if err != nil || kbAssociation == nil {
		return false, err
	}
	assocConf, err := kbAssociation.AssociationConf()
	if err != nil || assocConf == nil {
		return false, err
	}
	if assocConf.Serverless {
		return true, nil
	}
	// an unknown version is not supported
	kbVersion, err := version.Parse(assocConf.Version)
	return err == nil && kbVersion.GTE(fleetOutputsLookupMinKibanaVersion), nil
}

// fleetPolicyEnvOverridden returns true when the Agent container of the pod template sets the enrollment token or the
// Fleet Server policy ID. The Pods can then enroll in another agent policy than the one ECK looks up the outputs of.
func fleetPolicyEnvOverridden(podTemplate corev1.PodTemplateSpec) bool {
	for _, c := range podTemplate.Spec.Containers {
		if c.Name != ContainerName {
			continue
		}
		return slices.ContainsFunc(c.Env, func(env corev1.EnvVar) bool {
			return env.Name == FleetEnrollmentToken || env.Name == FleetServerPolicyID
		})
	}
	return false
}

// fleetOutputCAOverride returns the path of the mounted Elasticsearch CA and the keys of the Fleet outputs to set it on
// (see fleetOutputOverrideKeys), or an empty path and no keys if no override is needed.
func fleetOutputCAOverride(params Params, esAssociation commonv1.Association, esCASecretName string, userConfig *settings.CanonicalConfig) (caPath string, outputKeys []string, err error) {
	if !params.Agent.Spec.FleetModeEnabled() {
		// outputs are rendered by ECK in standalone mode and already point at the mounted CA
		return "", nil, nil
	}
	if !params.certHotReload || esAssociation == nil {
		return "", nil, nil
	}
	outputKeys, err = fleetOutputOverrideKeys(params.fleetOutputs.CAKeys, params.fleetOutputs.ESURL, userConfig)
	if err != nil || len(outputKeys) == 0 {
		return "", nil, err
	}
	assocConf, err := esAssociation.AssociationConf()
	if err != nil {
		return "", nil, err
	}
	// the CA Secret of the association holds no ca.crt when the Elasticsearch certificate is publicly trusted
	if esCASecretName == "" && !assocConf.GetCACertProvided() {
		return "", nil, nil
	}
	return path.Join(CertificatesDir(esAssociation), CAFileName), outputKeys, nil
}

// fleetOutputESURL returns the URL of the Elasticsearch cluster the Agent is related to, or an empty string if there is none.
func fleetOutputESURL(esAssociation commonv1.Association) (string, error) {
	if esAssociation == nil {
		return "", nil
	}
	assocConf, err := esAssociation.AssociationConf()
	if err != nil || assocConf == nil {
		return "", err
	}
	return assocConf.GetURL(), nil
}

// fleetOutputOverrideKeys returns the outputKeys whose CA trust is not set by the user config, and whose hosts added or
// overridden by the user config, if any, all target esURL. Elastic Agent appends the lists of the user config to the
// Fleet ones, so the mounted CA would otherwise widen or replace the trust set by the user.
func fleetOutputOverrideKeys(outputKeys []string, esURL string, userConfig *settings.CanonicalConfig) ([]string, error) {
	if userConfig == nil {
		return outputKeys, nil
	}
	var cfg struct {
		Outputs map[string]userOutput `config:"outputs"`
	}
	if err := userConfig.Unpack(&cfg); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(outputKeys), func(key string) bool {
		output := cfg.Outputs[key]
		return output.caTrustSet() || !output.targetsURL(esURL)
	}), nil
}

// fleetOutputOverrideConfig returns the local output overrides setting the CAs of the outputs of outputKeys to caPath,
// or nil when there is no output to override.
func fleetOutputOverrideConfig(caPath string, outputKeys []string) (*settings.CanonicalConfig, error) {
	if caPath == "" || len(outputKeys) == 0 {
		return nil, nil
	}
	outputs := make(map[string]any, len(outputKeys))
	for _, key := range outputKeys {
		outputs[key] = map[string]any{
			"ssl": map[string]any{
				"certificate_authorities": []string{caPath},
			},
		}
	}
	return settings.NewCanonicalConfigFrom(map[string]any{"outputs": outputs})
}
