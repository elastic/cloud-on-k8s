// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package kibana

import (
	"context"
	"net/url"
	"path"
	"path/filepath"

	"github.com/elastic/go-ucfg"
	"github.com/pkg/errors"
	"go.elastic.co/apm/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	kbv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/agent"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/association"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	commonpassword "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/password"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/tracing"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/volume"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/kibana/stackmon"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/net"
)

const (
	// SettingsFilename is the Kibana configuration settings file
	SettingsFilename = "kibana.yml"
	// EnvNodeOptions is the environment variable name for the Node options that can be used to increase the Kibana maximum memory limit
	EnvNodeOptions = "NODE_OPTIONS"

	// esCertsVolumeMountPath is the directory containing Elasticsearch certificates.
	esCertsVolumeMountPath = "/usr/share/kibana/config/elasticsearch-certs"
	// entCertsVolumeMountPath is the directory into which trusted Enterprise Search HTTP CA certs are mounted.
	entCertsVolumeMountPath = "/usr/share/kibana/config/ent-certs"
	// eprCertsVolumeMountPath is the directory into which trusted Package Registry CA certs are mounted.
	eprCertsVolumeMountPath = "/usr/share/kibana/config/epr-certs"
	// esClientCertVolumeMountPath is the directory containing client certificate for Elasticsearch.
	esClientCertVolumeMountPath = "/usr/share/kibana/config/elasticsearch-client-certs"

	// EncryptionKeyMinimumBytes is the minimum number of bytes required for the encryption key.
	// This is in line with the documentation (32 characters) as of 9.0 (unicode characters can use > 1 byte):
	// https://www.elastic.co/guide/en/kibana/9.0/using-kibana-with-security.html#security-configure-settings
	EncryptionKeyMinimumBytes = 64
)

// Constants to use for the Kibana configuration settings.
const (
	ServerName                                     = "server.name"
	ServerHost                                     = "server.host"
	XpackMonitoringUIContainerElasticsearchEnabled = "xpack.monitoring.ui.container.elasticsearch.enabled" // <= 7.15
	MonitoringUIContainerElasticsearchEnabled      = "monitoring.ui.container.elasticsearch.enabled"       // >= 7.16
	XpackLicenseManagementUIEnabled                = "xpack.license_management.ui.enabled"                 // >= 7.6
	XpackSecurityEncryptionKey                     = "xpack.security.encryptionKey"
	XpackReportingEncryptionKey                    = "xpack.reporting.encryptionKey"
	XpackEncryptedSavedObjects                     = "xpack.encryptedSavedObjects"
	XpackEncryptedSavedObjectsEncryptionKey        = "xpack.encryptedSavedObjects.encryptionKey"
	XpackFleetRegistryURL                          = "xpack.fleet.registryUrl"

	ElasticsearchSslCertificateAuthorities   = "elasticsearch.ssl.certificateAuthorities"
	ElasticsearchSslVerificationMode         = "elasticsearch.ssl.verificationMode"
	ElasticsearchSslCertificate              = "elasticsearch.ssl.certificate"
	ElasticsearchSslKey                      = "elasticsearch.ssl.key"
	ElasticsearchSslAlwaysPresentCertificate = "elasticsearch.ssl.alwaysPresentCertificate"

	ElasticsearchUsername            = "elasticsearch.username"
	ElasticsearchPassword            = "elasticsearch.password"
	ElasticsearchServiceAccountToken = "elasticsearch.serviceAccountToken"

	ElasticsearchHosts = "elasticsearch.hosts"

	EnterpriseSearchHost                      = "enterpriseSearch.host"
	EnterpriseSearchSslCertificateAuthorities = "enterpriseSearch.ssl.certificateAuthorities"
	EnterpriseSearchSslVerificationMode       = "enterpriseSearch.ssl.verificationMode"

	ServerSSLEnabled     = "server.ssl.enabled"
	ServerSSLCertificate = "server.ssl.certificate"
	ServerSSLKey         = "server.ssl.key"
)

// CanonicalConfig contains configuration for Kibana ("kibana.yml"),
// as a hierarchical key-value configuration.
type CanonicalConfig struct {
	*settings.CanonicalConfig
}

// NewConfigSettings returns the Kibana configuration settings for the given Kibana resource.
//
// userSettings is deliberately passed in by the caller and NOT read from kb.Spec.Config here.
// The background tasks pool config (spec.backgroundTasks.config) is an overlay on top of the
// primary spec.config, so the caller must first merge the overlay into the primary settings
// (see poolParams) to obtain the pool's user settings. Those merged user settings are then
// applied here, right before kibanaConfigFromPolicy, so that a StackConfigPolicy still takes
// precedence over both the primary config and the background tasks overlay.
func NewConfigSettings(ctx context.Context, client k8s.Client, kb kbv1.Kibana, userSettings CanonicalConfig, v version.Version, ipFamily corev1.IPFamily, kibanaConfigFromPolicy *settings.CanonicalConfig) (CanonicalConfig, error) {
	span, _ := apm.StartSpan(ctx, "new_config_settings", tracing.SpanTypeApp)
	defer span.End()

	reusableSettings, err := getOrCreateReusableSettings(ctx, client, kb)
	if err != nil {
		return CanonicalConfig{}, err
	}

	// hack to support pre-7.6.0 Kibana configs as it errors out with unsupported keys, ideally we would not unpack empty values and could skip this
	err = filterConfigSettings(kb, reusableSettings)
	if err != nil {
		return CanonicalConfig{}, err
	}

	baseSettingsMap, err := baseSettings(&kb, ipFamily)
	if err != nil {
		return CanonicalConfig{}, err
	}

	cfg := settings.MustCanonicalConfig(baseSettingsMap)
	kibanaTLSCfg := settings.MustCanonicalConfig(kibanaTLSSettings(kb))
	versionSpecificCfg := VersionDefaults(&kb, v)
	entSearchCfg := settings.MustCanonicalConfig(enterpriseSearchSettings(kb))
	eprCfg := settings.MustCanonicalConfig(packageRegistrySettings(kb))
	monitoringCfg, err := settings.NewCanonicalConfigFrom(stackmon.MonitoringConfig(kb).Data)
	if err != nil {
		return CanonicalConfig{}, err
	}

	err = cfg.MergeWith(
		reusableSettings,
		versionSpecificCfg,
		kibanaTLSCfg,
		entSearchCfg,
		monitoringCfg,
		eprCfg,
	)
	if err != nil {
		return CanonicalConfig{}, err
	}

	// Elasticsearch configuration
	esAssocConf, err := kb.EsAssociation().AssociationConf()
	if err != nil {
		return CanonicalConfig{}, err
	}
	if esAssocConf.IsConfigured() {
		credentials, err := association.ElasticsearchAuthSettings(ctx, client, kb.EsAssociation())
		if err != nil {
			return CanonicalConfig{}, err
		}
		var esCreds map[string]any
		switch {
		case esAssocConf.NoAuthRequired():
			// PKI realm auth is in effect: the client certificate handles authentication, no credential config needed.
		case credentials.HasServiceAccountToken():
			esCreds = map[string]any{
				ElasticsearchServiceAccountToken: credentials.ServiceAccountToken,
			}
		default:
			esCreds = map[string]any{
				ElasticsearchUsername: credentials.Username,
				ElasticsearchPassword: credentials.Password,
			}
		}
		credentialsCfg := settings.MustCanonicalConfig(esCreds)
		esAssocCfg := settings.MustCanonicalConfig(elasticsearchTLSSettings(*esAssocConf))
		if err = cfg.MergeWith(esAssocCfg, credentialsCfg); err != nil {
			return CanonicalConfig{}, err
		}
	}

	// Kibana settings from a StackConfigPolicy takes precedence over user provided settings, merge them last.
	if err = cfg.MergeWith(userSettings.CanonicalConfig, kibanaConfigFromPolicy); err != nil {
		return CanonicalConfig{}, err
	}

	if esAssocConf.ClientCertIsConfigured() {
		if err := injectFleetOutputClientCerts(cfg, esAssocConf.GetURL()); err != nil {
			return CanonicalConfig{}, err
		}
	}
	if esAssocConf.GetCACertProvided() {
		// Must run after the client certificate injection, which creates the top-level ssl that this one inspects.
		if err := injectFleetOutputCertificateAuthorities(cfg, esAssocConf.GetURL(), kb.EsAssociation()); err != nil {
			return CanonicalConfig{}, err
		}
	}

	return CanonicalConfig{cfg}, nil
}

// Some previously-unsupported keys cause Kibana to error out even if the values are empty. ucfg cannot ignore fields easily so this is necessary to
// support older versions
func filterConfigSettings(kb kbv1.Kibana, cfg *settings.CanonicalConfig) error {
	ver, err := version.Parse(kb.Spec.Version)
	if err != nil {
		return err
	}
	if !ver.GTE(version.From(7, 6, 0)) {
		_, err = (*ucfg.Config)(cfg).Remove(XpackEncryptedSavedObjects, -1, settings.Options...)
	}
	return err
}

// VersionDefaults generates any version specific settings that should exist by default.
func VersionDefaults(_ *kbv1.Kibana, v version.Version) *settings.CanonicalConfig {
	if v.GTE(version.From(7, 6, 0)) {
		// setting exists only as of 7.6.0
		return settings.MustCanonicalConfig(map[string]any{XpackLicenseManagementUIEnabled: false})
	}

	return settings.NewCanonicalConfig()
}

// reusableSettings captures secrets settings in the Kibana configuration that we want to reuse.
type reusableSettings struct {
	EncryptionKey   string `config:"xpack.security.encryptionKey"`
	ReportingKey    string `config:"xpack.reporting.encryptionKey"`
	SavedObjectsKey string `config:"xpack.encryptedSavedObjects.encryptionKey"`
}

// getExistingConfig retrieves the canonical config for a given Kibana, if one exists
func getExistingConfig(ctx context.Context, client k8s.Client, kb kbv1.Kibana) (*settings.CanonicalConfig, error) {
	log := ulog.FromContext(ctx)
	var secret corev1.Secret
	err := client.Get(context.Background(), types.NamespacedName{Name: kbv1.ConfigSecret(kb.Name), Namespace: kb.Namespace}, &secret)
	if err != nil && apierrors.IsNotFound(err) {
		log.V(1).Info("Kibana config secret does not exist", "namespace", kb.Namespace, "kibana_name", kb.Name)
		return nil, nil
	} else if err != nil {
		log.Error(err, "Error retrieving kibana config secret", "namespace", kb.Namespace, "kibana_name", kb.Name)
		return nil, err
	}
	rawCfg, exists := secret.Data[SettingsFilename]
	if !exists {
		err = errors.New("Kibana config secret exists but missing config file key")
		log.Error(err, "", "namespace", secret.Namespace, "secret_name", secret.Name, "key", SettingsFilename)
		return nil, err
	}
	cfg, err := settings.ParseConfig(rawCfg)
	if err != nil {
		log.Error(err, "Error parsing existing kibana config in secret", "namespace", secret.Namespace, "secret_name", secret.Name, "key", SettingsFilename)
		return nil, err
	}
	return cfg, nil
}

// getOrCreateReusableSettings filters an existing config for only items we want to preserve between spec changes
// because they cannot be generated deterministically, e.g. encryption keys
func getOrCreateReusableSettings(ctx context.Context, c k8s.Client, kb kbv1.Kibana) (*settings.CanonicalConfig, error) {
	cfg, err := getExistingConfig(ctx, c, kb)
	if err != nil {
		return nil, err
	}

	var r reusableSettings
	if cfg == nil {
		r = reusableSettings{}
	} else if err := cfg.Unpack(&r); err != nil {
		return nil, err
	}
	if len(r.EncryptionKey) == 0 {
		// This is generated without symbols to stay in line with Elasticsearch's service accounts
		// which are UUIDv4 and cannot include symbols.
		bytes, err := commonpassword.RandomBytesWithoutSymbols(EncryptionKeyMinimumBytes)
		if err != nil {
			return nil, err
		}
		r.EncryptionKey = string(bytes)
	}
	if len(r.ReportingKey) == 0 {
		// This is generated without symbols to stay in line with Elasticsearch's service accounts
		// which are UUIDv4 and cannot include symbols.
		bytes, err := commonpassword.RandomBytesWithoutSymbols(EncryptionKeyMinimumBytes)
		if err != nil {
			return nil, err
		}
		r.ReportingKey = string(bytes)
	}

	kbVer, err := version.Parse(kb.Spec.Version)
	if err != nil {
		return nil, err
	}
	// xpack.encryptedSavedObjects.encryptionKey was only added in 7.6.0 and earlier versions error out
	if len(r.SavedObjectsKey) == 0 && kbVer.GTE(version.From(7, 6, 0)) {
		// This is generated without symbols to stay in line with Elasticsearch's service accounts
		// which are UUIDv4 and cannot include symbols.
		bytes, err := commonpassword.RandomBytesWithoutSymbols(EncryptionKeyMinimumBytes)
		if err != nil {
			return nil, err
		}
		r.SavedObjectsKey = string(bytes)
	}
	return settings.MustCanonicalConfig(r), nil
}

func baseSettings(kb *kbv1.Kibana, ipFamily corev1.IPFamily) (map[string]any, error) {
	ver, err := version.Parse(kb.Spec.Version)
	if err != nil {
		return nil, err
	}

	conf := map[string]any{
		ServerHost: net.InAddrAnyFor(ipFamily).String(),
	}

	if ver.GTE(version.MinFor(7, 16, 0)) {
		conf[MonitoringUIContainerElasticsearchEnabled] = true
	} else {
		conf[XpackMonitoringUIContainerElasticsearchEnabled] = true
	}

	assocConf, _ := kb.EsAssociation().AssociationConf()
	if assocConf.URLIsConfigured() {
		conf[ElasticsearchHosts] = []string{assocConf.GetURL()}
	}

	return conf, nil
}

func kibanaTLSSettings(kb kbv1.Kibana) map[string]any {
	if !kb.Spec.HTTP.TLS.Enabled() {
		return nil
	}
	return map[string]any{
		ServerSSLEnabled:     true,
		ServerSSLCertificate: path.Join(certificates.HTTPCertificatesSecretVolumeMountPath, certificates.CertFileName),
		ServerSSLKey:         path.Join(certificates.HTTPCertificatesSecretVolumeMountPath, certificates.KeyFileName),
	}
}

func elasticsearchTLSSettings(esAssocConf commonv1.AssociationConf) map[string]any {
	cfg := map[string]any{
		ElasticsearchSslVerificationMode: "certificate",
	}

	if esAssocConf.GetCACertProvided() {
		esCertsVolumeMountPath := esCaCertSecretVolume(esAssocConf).VolumeMount().MountPath
		cfg[ElasticsearchSslCertificateAuthorities] = path.Join(esCertsVolumeMountPath, certificates.CAFileName)
	}

	if esAssocConf.ClientCertIsConfigured() {
		clientCertMountPath := esClientCertSecretVolume(esAssocConf).VolumeMount().MountPath
		cfg[ElasticsearchSslCertificate] = path.Join(clientCertMountPath, certificates.CertFileName)
		cfg[ElasticsearchSslKey] = path.Join(clientCertMountPath, certificates.KeyFileName)
		cfg[ElasticsearchSslAlwaysPresentCertificate] = true
	}

	return cfg
}

// esCaCertSecretVolume returns a SecretVolume to hold the Elasticsearch CA certs for the given Kibana resource.
func esCaCertSecretVolume(esAssocConf commonv1.AssociationConf) volume.SecretVolume {
	return volume.NewSecretVolumeWithMountPath(
		esAssocConf.GetCASecretName(),
		"elasticsearch-certs",
		esCertsVolumeMountPath,
	)
}

// esClientCertSecretVolume returns a SecretVolume to hold the client certificate for Elasticsearch.
func esClientCertSecretVolume(esAssocConf commonv1.AssociationConf) volume.SecretVolume {
	return volume.NewSecretVolumeWithMountPath(
		esAssocConf.GetClientCertSecretName(),
		"elasticsearch-client-certs",
		esClientCertVolumeMountPath,
	)
}

// entCaCertSecretVolume returns a SecretVolume to hold the EnterpriseSearch CA certs for the given Kibana resource.
func entCaCertSecretVolume(entAssocConf commonv1.AssociationConf) volume.SecretVolume {
	return volume.NewSecretVolumeWithMountPath(
		entAssocConf.GetCASecretName(),
		"ent-certs",
		entCertsVolumeMountPath,
	)
}

// eprCaCertSecretVolume returns a SecretVolume to hold the Elastic Package Registry CA certs for the given Kibana resource.
func eprCaCertSecretVolume(eprAssocConf commonv1.AssociationConf) volume.SecretVolume {
	return volume.NewSecretVolumeWithMountPath(
		eprAssocConf.GetCASecretName(),
		"epr-certs",
		eprCertsVolumeMountPath,
	)
}

func enterpriseSearchSettings(kb kbv1.Kibana) map[string]any {
	cfg := map[string]any{}
	assocConf, _ := kb.EntAssociation().AssociationConf()
	if assocConf.URLIsConfigured() {
		cfg[EnterpriseSearchHost] = assocConf.GetURL()
	}
	if assocConf.GetCACertProvided() {
		cfg[EnterpriseSearchSslCertificateAuthorities] = filepath.Join(entCertsVolumeMountPath, certificates.CAFileName)
		// Rely on "certificate" verification mode rather than "full" to allow Kibana
		// to connect to Enterprise Search through the k8s-internal service DNS name
		// even though the user-provided certificate may only specify a public-facing DNS.
		cfg[EnterpriseSearchSslVerificationMode] = "certificate"
	}
	return cfg
}

func packageRegistrySettings(kb kbv1.Kibana) map[string]any {
	cfg := map[string]any{}
	assocConf, _ := kb.EPRAssociation().AssociationConf()
	if assocConf.URLIsConfigured() {
		cfg[XpackFleetRegistryURL] = assocConf.GetURL()
	}
	return cfg
}

// injectFleetOutputClientCerts post-processes the merged Kibana config to inject
// ssl.certificate and ssl.key into any xpack.fleet.outputs entry that is of type
// "elasticsearch" and whose hosts list contains the given esURL. User-provided
// values are preserved (not overwritten).
func injectFleetOutputClientCerts(cfg *settings.CanonicalConfig, esURL string) error {
	ucfgCfg := (*ucfg.Config)(cfg)
	opts := settings.Options

	for i := 0; ; i++ {
		output, childErr := ucfgCfg.Child("xpack.fleet.outputs", i, opts...)
		if childErr != nil {
			// childErr signals end of indexed children, not a real error
			break
		}

		outputType, err := output.String("type", -1, opts...)
		if err != nil || outputType != "elasticsearch" {
			continue
		}

		if !outputHostsContain(output, esURL) {
			continue
		}

		if has, _ := output.Has("ssl.certificate", -1, opts...); !has {
			if err := output.SetString("ssl.certificate", -1, path.Join(agent.FleetManagedAgentClientCertDir,
				certificates.CertFileName), opts...); err != nil {
				return err
			}
		}
		if has, _ := output.Has("ssl.key", -1, opts...); !has {
			if err := output.SetString("ssl.key", -1, path.Join(agent.FleetManagedAgentClientCertDir,
				certificates.KeyFileName), opts...); err != nil {
				return err
			}
		}
	}

	return nil //nolint:nilerr
}

// injectFleetOutputCertificateAuthorities post-processes the merged Kibana config to inject
// ssl.certificate_authorities into any xpack.fleet.outputs entry that is of type "elasticsearch"
// and whose hosts list contains the given esURL. The CA path is constructed from the ES association
// ref to match the mount path inside fleet-managed Agent pods. User-provided values are preserved.
// Outputs that disable server verification (see outputDisablesVerification) are skipped: they do not need
// the CA, and Agents that do not mount the CA path fail to load it.
func injectFleetOutputCertificateAuthorities(cfg *settings.CanonicalConfig, esURL string, esAssoc commonv1.Association) error {
	ucfgCfg := (*ucfg.Config)(cfg)
	opts := settings.Options

	caPath := path.Join(
		agent.CertificatesDir(esAssoc),
		agent.CAFileName,
	)

	for i := 0; ; i++ {
		output, childErr := ucfgCfg.Child("xpack.fleet.outputs", i, opts...)
		if childErr != nil {
			break
		}

		outputType, err := output.String("type", -1, opts...)
		if err != nil || outputType != "elasticsearch" {
			continue
		}

		if !outputHostsContain(output, esURL) {
			continue
		}

		if outputDisablesVerification(output) {
			continue
		}

		outputCanonical := (*settings.CanonicalConfig)(output)

		if err := outputCanonical.AppendString("ssl.certificate_authorities", caPath); err != nil {
			return err
		}
	}

	return nil //nolint:nilerr
}

// outputDisablesVerification returns true if Agents get ssl.verification_mode "none" for the output, or never
// receive the injected CA anyway. Depending on the Kibana version, a top-level "ssl" replaces the
// "config" map's ssl, is ignored for Elasticsearch outputs, or is merged with it. So an output only counts as
// disabling verification when:
//   - the top-level ssl is set (even if empty): its verification_mode is "none" and config.ssl.verification_mode is not set or "none"
//   - the top-level ssl is not set: config.ssl.verification_mode is "none"
func outputDisablesVerification(output *ucfg.Config) bool {
	opts := settings.Options
	configModeSet, _ := output.Has("config.ssl.verification_mode", -1, opts...)
	configMode, _ := output.String("config.ssl.verification_mode", -1, opts...)

	topLevelSSL, err := output.Child("ssl", -1, opts...)
	if err != nil {
		return configMode == "none"
	}

	// An explicitly set config value, even an empty one, overrides the top-level value on some Kibana versions.
	topLevelMode, _ := topLevelSSL.String("verification_mode", -1, opts...)
	return topLevelMode == "none" && (!configModeSet || configMode == "none")
}

func outputHostsContain(output *ucfg.Config, esURL string) bool {
	opts := settings.Options
	target, err := url.Parse(esURL)
	if err != nil {
		return false
	}
	numHosts, err := output.CountField("hosts", opts...)
	if err != nil {
		return false
	}
	for i := range numHosts {
		host, err := output.String("hosts", i, opts...)
		if err != nil {
			continue
		}
		parsed, err := url.Parse(host)
		if err != nil {
			continue
		}
		if parsed.Scheme == target.Scheme && parsed.Host == target.Host {
			return true
		}
	}
	return false
}
