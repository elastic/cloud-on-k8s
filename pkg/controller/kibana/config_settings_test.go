// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package kibana

import (
	"context"
	"fmt"
	"maps"
	"path"
	"testing"

	ucfg "github.com/elastic/go-ucfg"
	uyaml "github.com/elastic/go-ucfg/yaml"
	"github.com/go-test/deep"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	kbv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/agent"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
)

var defaultConfig = []byte(`
elasticsearch:
server:
  host: "0.0.0.0"
  ssl:
    enabled: true
    key: /mnt/elastic-internal/http-certs/tls.key
    certificate: /mnt/elastic-internal/http-certs/tls.crt
xpack:
  encryptedSavedObjects:
    encryptionKey: thisismyobjectkey
  license_management.ui.enabled: false
  reporting:
    encryptionKey: thisismyreportingkey
  security:
    encryptionKey: thisismyencryptionkey
  monitoring.ui.container.elasticsearch.enabled: true
`)

var defaultConfig8 = []byte(`
elasticsearch:
server:
  host: "0.0.0.0"
  ssl:
    enabled: true
    key: /mnt/elastic-internal/http-certs/tls.key
    certificate: /mnt/elastic-internal/http-certs/tls.crt
xpack:
  encryptedSavedObjects:
    encryptionKey: thisismyobjectkey
  license_management.ui.enabled: false
  reporting:
    encryptionKey: thisismyreportingkey
  security:
    encryptionKey: thisismyencryptionkey
monitoring.ui.container.elasticsearch.enabled: true
`)

var esAssociationConfig = []byte(`
elasticsearch:
  hosts:
    - "https://es-url:9200"
  username: "elastic"
  password: "password"
  ssl:
    certificateAuthorities: /usr/share/kibana/config/elasticsearch-certs/ca.crt
    verificationMode: certificate
`)

var entAssociationConfig = []byte(`
enterpriseSearch:
  host: https://ent-url:3002
  ssl:
    certificateAuthorities: /usr/share/kibana/config/ent-certs/ca.crt
    verificationMode: certificate
`)

// canonicalConfigFrom builds a CanonicalConfig from kb.Spec.Config the same way
// NewConfigSettings callers are expected to do: nil-safe access to .Data.
func canonicalConfigFrom(cfg *commonv1.Config) CanonicalConfig {
	var data map[string]any
	if cfg != nil {
		data = cfg.Data
	}
	return CanonicalConfig{CanonicalConfig: settings.MustCanonicalConfig(data)}
}

func Test_reuseOrGenerateSecrets(t *testing.T) {
	defaultKb := mkKibana()
	type args struct {
		c      k8s.Client
		kibana kbv1.Kibana
	}

	kb75 := mkKibana()
	kb75.Spec.Version = "7.5.0"

	tests := []struct {
		name      string
		args      args
		assertion func(*testing.T, *settings.CanonicalConfig, error)
		wantErr   bool
	}{
		{
			name: "Do not override existing encryption keys",
			args: args{
				c: k8s.NewFakeClient(
					&corev1.Secret{
						Namespace: defaultKb.Namespace, Name: kbv1.ConfigSecret(defaultKb.Name),
						Data: map[string][]byte{
							SettingsFilename: defaultConfig,
						},
					},
				),
				kibana: defaultKb,
			},
			assertion: func(t *testing.T, got *settings.CanonicalConfig, err error) {
				t.Helper()
				expectedSettings := settings.MustCanonicalConfig(map[string]any{
					XpackSecurityEncryptionKey:              "thisismyencryptionkey",
					XpackReportingEncryptionKey:             "thisismyreportingkey",
					XpackEncryptedSavedObjectsEncryptionKey: "thisismyobjectkey",
				})
				assert.Equal(t, expectedSettings, got)
			},
		},
		{
			name: "Create new encryption keys",
			args: args{
				c: k8s.NewFakeClient(
					&corev1.Secret{
						Namespace: defaultKb.Namespace, Name: kbv1.ConfigSecret(defaultKb.Name),
						Data: map[string][]byte{
							SettingsFilename: esAssociationConfig,
						},
					},
				),
				kibana: defaultKb,
			},
			assertion: func(t *testing.T, got *settings.CanonicalConfig, err error) {
				t.Helper()
				// Unpack the configuration to check that some default reusable settings have been generated
				var r reusableSettings
				assert.NoError(t, got.Unpack(&r))
				assert.Equal(t, 64, len(r.EncryptionKey)) // key length should be 64
				assert.Equal(t, 64, len(r.ReportingKey))
				assert.Equal(t, 64, len(r.SavedObjectsKey))
			},
		},

		{
			name: "Create new encryption keys pre-7.6.0",
			args: args{
				c: k8s.NewFakeClient(
					&corev1.Secret{
						Namespace: defaultKb.Namespace, Name: kbv1.ConfigSecret(defaultKb.Name),
						Data: map[string][]byte{
							SettingsFilename: esAssociationConfig,
						},
					},
				),
				kibana: kb75,
			},
			assertion: func(t *testing.T, got *settings.CanonicalConfig, err error) {
				t.Helper()
				// Unpack the configuration to check that some default reusable settings have been generated
				var r reusableSettings
				assert.NoError(t, got.Unpack(&r))
				assert.Equal(t, 64, len(r.EncryptionKey)) // key length should be 64
				assert.Equal(t, 64, len(r.ReportingKey))
				assert.Equal(t, 0, len(r.SavedObjectsKey)) // is only introduced in 7.6.0
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := getOrCreateReusableSettings(context.Background(), tt.args.c, tt.args.kibana)
			if (err != nil) != tt.wantErr {
				t.Errorf("getOrCreateReusableSettings() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			tt.assertion(t, got, err)
		})
	}
}

func TestNewConfigSettings(t *testing.T) {
	defaultKb := mkKibana()
	existingSecret := &corev1.Secret{
		Name:      kbv1.ConfigSecret(defaultKb.Name),
		Namespace: defaultKb.Namespace,
		Data: map[string][]byte{
			SettingsFilename: []byte("xpack.security.encryptionKey: thisismyencryptionkey\nxpack.reporting.encryptionKey: thisismyreportingkey\nxpack.encryptedSavedObjects.encryptionKey: thisismyobjectkey"),
		},
	}
	type args struct {
		client                 k8s.Client
		kb                     func() kbv1.Kibana
		ipFamily               corev1.IPFamily
		kibanaConfigFromPolicy *settings.CanonicalConfig
	}
	tests := []struct {
		name string
		args args
		want []byte
	}{
		{
			name: "default config IPv4",
			args: args{
				client:   k8s.NewFakeClient(existingSecret),
				kb:       mkKibana,
				ipFamily: corev1.IPv4Protocol,
			},
			want: defaultConfig,
		},
		{
			name: "default config IPv6",
			args: args{
				client:   k8s.NewFakeClient(existingSecret),
				kb:       mkKibana,
				ipFamily: corev1.IPv6Protocol,
			},
			want: func() []byte {
				cfg, err := settings.ParseConfig(defaultConfig)
				require.NoError(t, err, "cfg", cfg)
				err = (*ucfg.Config)(cfg).SetString("server.host", -1, "::", settings.Options...)
				require.NoError(t, err)
				bytes, err := cfg.Render()
				require.NoError(t, err)
				return bytes
			}(),
		},
		{
			name: "without TLS",
			args: args{
				client: k8s.NewFakeClient(existingSecret),
				kb: func() kbv1.Kibana {
					kb := mkKibana()
					kb.Spec.HTTP = commonv1.HTTPConfig{
						TLS: commonv1.TLSOptions{
							SelfSignedCertificate: &commonv1.SelfSignedCertificate{
								Disabled: true,
							},
						},
					}
					return kb
				},
				ipFamily: corev1.IPv4Protocol,
			},
			want: func() []byte {
				cfg, err := settings.ParseConfig(defaultConfig)
				require.NoError(t, err, "cfg", cfg)
				removed, err := (*ucfg.Config)(cfg).Remove("server.ssl", -1, settings.Options...)
				require.True(t, removed)
				require.NoError(t, err)
				bytes, err := cfg.Render()
				require.NoError(t, err)
				return bytes
			}(),
		},
		{
			name: "with elasticsearch Association",
			args: args{
				kb: func() kbv1.Kibana {
					kb := mkKibana()
					kb.Spec.Version = "8.0.0" // to use service accounts
					kb.Spec.ElasticsearchRef = commonv1.ElasticsearchSelector{
						Name: "test-es",
					}
					kb.EsAssociation().SetAssociationConf(&commonv1.AssociationConf{
						AuthSecretName:   "auth-secret",
						AuthSecretKey:    "token",
						CASecretName:     "ca-secret",
						CACertProvided:   true,
						IsServiceAccount: true,
						URL:              "https://es-url:9200",
					})
					return kb
				},
				client: k8s.NewFakeClient(
					existingSecret,
					&corev1.Secret{
						Name:      "auth-secret",
						Namespace: mkKibana().Namespace,
						Data: map[string][]byte{
							"token": []byte("AAEAAWVsYXN0aWMva2liYW5hL2RlZmF1bHRfa2liYW5hXzRjMWJkZTQzLWFiYjMtNDE0MC1hNDk4LTA4NDRkMDkwZjE3Yjplb3RYYlhDbThtOFgxU2pPelpqdktCcjB3V1NPNHZUQ0FRWU4yWEFNMGRyU1lrYTdNUWJXTHozY1lIVzF3YlZw"),
						},
					},
					&corev1.Secret{
						Name: "ca-secret",
						Data: map[string][]byte{
							"ca.crt": []byte("certificate"),
						},
					},
				),
				ipFamily: corev1.IPv4Protocol,
			},
			want: func() []byte {
				cfg, err := settings.ParseConfig(defaultConfig8)
				require.NoError(t, err)
				assocCfg, err := settings.ParseConfig(
					[]byte(`elasticsearch:
  hosts:
    - "https://es-url:9200"
  serviceAccountToken: AAEAAWVsYXN0aWMva2liYW5hL2RlZmF1bHRfa2liYW5hXzRjMWJkZTQzLWFiYjMtNDE0MC1hNDk4LTA4NDRkMDkwZjE3Yjplb3RYYlhDbThtOFgxU2pPelpqdktCcjB3V1NPNHZUQ0FRWU4yWEFNMGRyU1lrYTdNUWJXTHozY1lIVzF3YlZw
  ssl:
    certificateAuthorities: /usr/share/kibana/config/elasticsearch-certs/ca.crt
    verificationMode: certificate
`),
				)
				require.NoError(t, err)
				require.NoError(t, cfg.MergeWith(assocCfg))
				bytes, err := cfg.Render()
				require.NoError(t, err)
				return bytes
			}(),
		},
		{
			name: "with elasticsearch Association",
			args: args{
				kb: func() kbv1.Kibana {
					kb := mkKibana()
					kb.Spec.ElasticsearchRef = commonv1.ElasticsearchSelector{
						Name: "test-es",
					}
					kb.EsAssociation().SetAssociationConf(&commonv1.AssociationConf{
						AuthSecretName: "auth-secret",
						AuthSecretKey:  "elastic",
						CASecretName:   "ca-secret",
						CACertProvided: true,
						URL:            "https://es-url:9200",
					})
					return kb
				},
				client: k8s.NewFakeClient(
					existingSecret,
					&corev1.Secret{
						Name:      "auth-secret",
						Namespace: mkKibana().Namespace,
						Data: map[string][]byte{
							"elastic": []byte("password"),
						},
					},
					&corev1.Secret{
						Name: "ca-secret",
						Data: map[string][]byte{
							"ca.crt": []byte("certificate"),
						},
					},
				),
				ipFamily: corev1.IPv4Protocol,
			},
			want: func() []byte {
				cfg, err := settings.ParseConfig(defaultConfig)
				require.NoError(t, err)
				assocCfg, err := settings.ParseConfig(esAssociationConfig)
				require.NoError(t, err)
				require.NoError(t, cfg.MergeWith(assocCfg))
				bytes, err := cfg.Render()
				require.NoError(t, err)
				return bytes
			}(),
		},
		{
			name: "with Enterprise Search Association",
			args: args{
				kb: func() kbv1.Kibana {
					kb := mkKibana()
					kb.Spec.EnterpriseSearchRef = commonv1.ObjectSelector{Name: "test-ent"}
					kb.EntAssociation().SetAssociationConf(&commonv1.AssociationConf{
						AuthSecretName: "-",
						AuthSecretKey:  "",
						CASecretName:   "ent-ca-secret",
						CACertProvided: true,
						URL:            "https://ent-url:3002",
					})
					return kb
				},
				client: k8s.NewFakeClient(
					existingSecret,
					&corev1.Secret{
						Name: "ent-ca-secret",
						Data: map[string][]byte{
							"ca.crt": []byte("certificate"),
						},
					},
				),
				ipFamily: corev1.IPv4Protocol,
			},
			want: func() []byte {
				cfg, err := settings.ParseConfig(defaultConfig)
				require.NoError(t, err)
				assocCfg, err := settings.ParseConfig(entAssociationConfig)
				require.NoError(t, err)
				require.NoError(t, cfg.MergeWith(assocCfg))
				bytes, err := cfg.Render()
				require.NoError(t, err)
				return bytes
			}(),
		}, {
			name: "with Elasticsearch and Enterprise Search associations",
			args: args{
				kb: func() kbv1.Kibana {
					kb := mkKibana()
					kb.Spec.ElasticsearchRef = commonv1.ElasticsearchSelector{
						Name: "test-es",
					}
					kb.EsAssociation().SetAssociationConf(&commonv1.AssociationConf{
						AuthSecretName: "auth-secret",
						AuthSecretKey:  "elastic",
						CASecretName:   "ca-secret",
						CACertProvided: true,
						URL:            "https://es-url:9200",
					})
					kb.Spec.EnterpriseSearchRef = commonv1.ObjectSelector{Name: "test-ent"}
					kb.EntAssociation().SetAssociationConf(&commonv1.AssociationConf{
						AuthSecretName: "-",
						AuthSecretKey:  "",
						CASecretName:   "ent-ca-secret",
						CACertProvided: true,
						URL:            "https://ent-url:3002",
					})
					return kb
				},
				client: k8s.NewFakeClient(
					existingSecret,
					// ent certs
					&corev1.Secret{
						Name: "ent-ca-secret",
						Data: map[string][]byte{
							"ca.crt": []byte("certificate"),
						},
					},
					// es auth
					&corev1.Secret{
						Name:      "auth-secret",
						Namespace: mkKibana().Namespace,
						Data: map[string][]byte{
							"elastic": []byte("password"),
						},
					},
					// es certs
					&corev1.Secret{
						Name: "ca-secret",
						Data: map[string][]byte{
							"ca.crt": []byte("certificate"),
						},
					},
				),
				ipFamily: corev1.IPv4Protocol,
			},
			want: func() []byte {
				cfg, err := settings.ParseConfig(defaultConfig)
				require.NoError(t, err)
				esAssocCfg, err := settings.ParseConfig(esAssociationConfig)
				require.NoError(t, err)
				entAssocCfg, err := settings.ParseConfig(entAssociationConfig)
				require.NoError(t, err)
				require.NoError(t, cfg.MergeWith(esAssocCfg))
				require.NoError(t, cfg.MergeWith(entAssocCfg))
				bytes, err := cfg.Render()
				require.NoError(t, err)
				return bytes
			}(),
		},
		{
			name: "with user config",
			args: args{
				client: k8s.NewFakeClient(existingSecret),
				kb: func() kbv1.Kibana {
					kb := mkKibana()
					kb.Spec.Config = &commonv1.Config{
						Data: map[string]any{
							"foo": "bar",
						},
					}
					return kb
				},
				ipFamily: corev1.IPv4Protocol,
			},
			want: append(defaultConfig, []byte(`foo: bar`)...),
		},
		{
			name: "with kibana config from stackconfigpolicy",
			args: args{
				client: k8s.NewFakeClient(existingSecret),
				kb: func() kbv1.Kibana {
					kb := mkKibana()
					kb.Spec.Config = &commonv1.Config{
						Data: map[string]any{
							"foo": "bar",
						},
					}
					return kb
				},
				ipFamily:               corev1.IPv4Protocol,
				kibanaConfigFromPolicy: settings.MustCanonicalConfig(map[string]any{"foo": "bars"}),
			},
			want: append(defaultConfig, []byte(`foo: bars`)...),
		},
		{
			name: "test existing secret does not prevent updates to config, e.g. spec takes precedence even if there is a secret indicating otherwise",
			args: args{
				client: k8s.NewFakeClient(&corev1.Secret{
					Name:      kbv1.ConfigSecret(defaultKb.Name),
					Namespace: defaultKb.Namespace,
					Data: map[string][]byte{
						SettingsFilename: append(defaultConfig, []byte(`logging.verbose: true`)...),
					},
				}),
				kb: func() kbv1.Kibana {
					kb := mkKibana()
					kb.Spec.Config = &commonv1.Config{
						Data: map[string]any{
							"logging.verbose": false,
						},
					}
					return kb
				},
				ipFamily: corev1.IPv4Protocol,
			},
			want: append(defaultConfig, []byte(`logging.verbose: false`)...),
		},
		{
			name: "test existing secret does not prevent removing items from config in spec",
			args: args{
				client: k8s.NewFakeClient(&corev1.Secret{
					Name:      kbv1.ConfigSecret(defaultKb.Name),
					Namespace: defaultKb.Namespace,
					Data: map[string][]byte{
						SettingsFilename: append(defaultConfig, []byte(`logging.verbose: true`)...),
					},
				}),
				kb: func() kbv1.Kibana {
					kb := mkKibana()
					return kb
				},
				ipFamily: corev1.IPv4Protocol,
			},
			want: defaultConfig,
		},
		{
			name: "with PKI mode: ssl cert/key set, no credentials",
			args: args{
				client: k8s.NewFakeClient(existingSecret),
				kb: func() kbv1.Kibana {
					kb := mkKibana()
					kb.Spec.ElasticsearchRef = commonv1.ElasticsearchSelector{
						Name:               "test-es",
						AuthenticationMode: commonv1.AuthenticationModePKI,
					}
					kb.EsAssociation().SetAssociationConf(&commonv1.AssociationConf{
						AuthSecretName:       commonv1.NoAuthRequiredValue,
						ClientCertSecretName: "client-cert-secret",
						URL:                  "https://es-url:9200",
					})
					return kb
				},
				ipFamily: corev1.IPv4Protocol,
			},
			want: func() []byte {
				cfg, err := settings.ParseConfig(defaultConfig)
				require.NoError(t, err)
				assocCfg, err := settings.ParseConfig([]byte(`elasticsearch:
  hosts:
    - "https://es-url:9200"
  ssl:
    verificationMode: certificate
    certificate: /usr/share/kibana/config/elasticsearch-client-certs/tls.crt
    key: /usr/share/kibana/config/elasticsearch-client-certs/tls.key
    alwaysPresentCertificate: true
`))
				require.NoError(t, err)
				require.NoError(t, cfg.MergeWith(assocCfg))
				bytes, err := cfg.Render()
				require.NoError(t, err)
				return bytes
			}(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kb := tt.args.kb()
			v := version.From(7, 6, 0)
			userSettings := canonicalConfigFrom(kb.Spec.Config)
			got, err := NewConfigSettings(context.Background(), tt.args.client, kb, userSettings, v, tt.args.ipFamily, tt.args.kibanaConfigFromPolicy)
			require.NoError(t, err)

			// convert "got" into something comparable
			var gotCfg map[string]any
			require.NoError(t, got.Unpack(&gotCfg))

			// convert "want" into something comparable
			cfg, err := uyaml.NewConfig(tt.want, commonv1.CfgOptions...)
			require.NoError(t, err)
			var wantCfg map[string]any
			require.NoError(t, cfg.Unpack(&wantCfg))

			assert.Empty(t, deep.Equal(wantCfg, gotCfg))
		})
	}
}

// TestNewConfigSettingsCreateEncryptionKeys checks that we generate new keys if none are specified
func TestNewConfigSettingsCreateEncryptionKeys(t *testing.T) {
	client := k8s.NewFakeClient()
	kb := mkKibana()
	v := version.MustParse(kb.Spec.Version)
	userSettings := canonicalConfigFrom(kb.Spec.Config)
	got, err := NewConfigSettings(context.Background(), client, kb, userSettings, v, corev1.IPv4Protocol, nil)
	require.NoError(t, err)
	for _, key := range []string{XpackSecurityEncryptionKey, XpackReportingEncryptionKey, XpackEncryptedSavedObjectsEncryptionKey} {
		val, err := (*ucfg.Config)(got.CanonicalConfig).String(key, -1, settings.Options...)
		require.NoError(t, err)
		assert.NotEmpty(t, val)
	}
}

// TestNewConfigSettingsExistingEncryptionKey tests that we do not override the existing key if one is already specified
func TestNewConfigSettingsExistingEncryptionKey(t *testing.T) {
	kb := mkKibana()
	securityKey := "securityKey"
	reportKey := "reportKey"
	savedObjsKey := "savedObjsKey"
	existingSecret := &corev1.Secret{
		Name:      kbv1.ConfigSecret(kb.Name),
		Namespace: kb.Namespace,
		Data: map[string][]byte{
			SettingsFilename: fmt.Appendf(nil, "%s: %s\n%s: %s\n%s: %s", XpackSecurityEncryptionKey, securityKey, XpackReportingEncryptionKey, reportKey, XpackEncryptedSavedObjectsEncryptionKey, savedObjsKey),
		},
	}
	client := k8s.NewFakeClient(existingSecret)
	v := version.MustParse(kb.Spec.Version)
	userSettings := canonicalConfigFrom(kb.Spec.Config)
	got, err := NewConfigSettings(context.Background(), client, kb, userSettings, v, corev1.IPv4Protocol, nil)
	require.NoError(t, err)
	var gotCfg map[string]any
	require.NoError(t, got.Unpack(&gotCfg))

	val, err := (*ucfg.Config)(got.CanonicalConfig).String(XpackSecurityEncryptionKey, -1, settings.Options...)
	require.NoError(t, err)
	assert.Equal(t, securityKey, val)

	val, err = (*ucfg.Config)(got.CanonicalConfig).String(XpackReportingEncryptionKey, -1, settings.Options...)
	require.NoError(t, err)
	assert.Equal(t, reportKey, val)

	val, err = (*ucfg.Config)(got.CanonicalConfig).String(XpackEncryptedSavedObjectsEncryptionKey, -1, settings.Options...)
	require.NoError(t, err)
	assert.Equal(t, savedObjsKey, val)
}

// TestNewConfigSettingsExplicitEncryptionKey tests that we do not override the existing key if one is already specified in the Spec
// this should not be done since it is a secure setting, but just in case it happens we do not want to ignore it
func TestNewConfigSettingsExplicitEncryptionKey(t *testing.T) {
	kb := mkKibana()
	key := "thisismyencryptionkey"
	cfg := commonv1.NewConfig(map[string]any{
		XpackSecurityEncryptionKey: key,
	})
	kb.Spec.Config = &cfg
	client := k8s.NewFakeClient()
	v := version.MustParse(kb.Spec.Version)
	userSettings := canonicalConfigFrom(kb.Spec.Config)
	got, err := NewConfigSettings(context.Background(), client, kb, userSettings, v, corev1.IPv4Protocol, nil)
	require.NoError(t, err)
	val, err := (*ucfg.Config)(got.CanonicalConfig).String(XpackSecurityEncryptionKey, -1, settings.Options...)
	require.NoError(t, err)
	assert.Equal(t, key, val)
}

// Verifies that pre-7.6.0 keys are not present in the config
func TestNewConfigSettingsPre760(t *testing.T) {
	kb := mkKibana()
	kb.Spec.Version = "7.5.0"
	client := k8s.NewFakeClient()
	v := version.MustParse(kb.Spec.Version)
	userSettings := canonicalConfigFrom(kb.Spec.Config)
	got, err := NewConfigSettings(context.Background(), client, kb, userSettings, v, corev1.IPv4Protocol, nil)
	require.NoError(t, err)
	assert.Equal(t, 0, len(got.CanonicalConfig.HasKeys([]string{XpackEncryptedSavedObjects})))
}

func mkKibana() kbv1.Kibana {
	kb := kbv1.Kibana{
		Name:      "testkb",
		Namespace: "testns",
		Spec:      kbv1.KibanaSpec{Version: "7.6.0"},
	}
	return kb
}

func Test_getExistingConfig(t *testing.T) {
	testKb := kbv1.Kibana{
		Name:      "testkb",
		Namespace: "testns",
		Spec: kbv1.KibanaSpec{
			Version: "7.6.0",
		},
	}
	testValidSecret := corev1.Secret{
		Name:      kbv1.ConfigSecret(testKb.Name),
		Namespace: testKb.Namespace,
		Data: map[string][]byte{
			SettingsFilename: defaultConfig,
		},
	}
	testNoYaml := corev1.Secret{
		Name:      kbv1.ConfigSecret(testKb.Name),
		Namespace: testKb.Namespace,
		Data: map[string][]byte{
			"notarealkey": []byte(`:-{`),
		},
	}
	testInvalidYaml := corev1.Secret{
		Name:      kbv1.ConfigSecret(testKb.Name),
		Namespace: testKb.Namespace,
		Data: map[string][]byte{
			SettingsFilename: []byte(`:-{`),
		},
	}

	tests := []struct {
		name   string
		kb     kbv1.Kibana
		secret corev1.Secret
		// an empty string means we should expect a nil return, anything else should be a key in the parsed config
		expectKey string
		expectErr bool
	}{
		{
			name:      "happy path",
			kb:        testKb,
			secret:    testValidSecret,
			expectKey: "xpack",
			expectErr: false,
		},
		{
			name:      "no secret exists",
			kb:        testKb,
			secret:    corev1.Secret{},
			expectKey: "",
			expectErr: false,
		},
		{
			name:      "no kibana.yml exists in secret",
			kb:        testKb,
			secret:    testNoYaml,
			expectKey: "",
			expectErr: true,
		},
		{
			name:      "cannot parse yaml",
			kb:        testKb,
			secret:    testInvalidYaml,
			expectKey: "",
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := k8s.NewFakeClient(&tc.secret)
			result, err := getExistingConfig(context.Background(), client, tc.kb)
			if tc.expectErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			if tc.expectKey != "" {
				require.NotNil(t, result)
				assert.True(t, (*ucfg.Config)(result).HasField(tc.expectKey))
			}
		})
	}
}

func Test_elasticsearchTLSSettings(t *testing.T) {
	t.Run("without client cert", func(t *testing.T) {
		conf := commonv1.AssociationConf{
			CACertProvided: true,
			CASecretName:   "es-ca",
		}
		cfg := elasticsearchTLSSettings(conf)
		require.Equal(t, "certificate", cfg[ElasticsearchSslVerificationMode])
		require.Contains(t, cfg, ElasticsearchSslCertificateAuthorities)
		require.NotContains(t, cfg, ElasticsearchSslCertificate)
		require.NotContains(t, cfg, ElasticsearchSslKey)
		require.NotContains(t, cfg, ElasticsearchSslAlwaysPresentCertificate)
	})

	t.Run("with client cert", func(t *testing.T) {
		conf := commonv1.AssociationConf{
			CACertProvided:       true,
			CASecretName:         "es-ca",
			ClientCertSecretName: "client-cert",
		}
		cfg := elasticsearchTLSSettings(conf)
		require.Equal(t, "certificate", cfg[ElasticsearchSslVerificationMode])
		require.Contains(t, cfg, ElasticsearchSslCertificateAuthorities)
		require.Equal(t, esClientCertVolumeMountPath+"/tls.crt", cfg[ElasticsearchSslCertificate])
		require.Equal(t, esClientCertVolumeMountPath+"/tls.key", cfg[ElasticsearchSslKey])
		require.Equal(t, true, cfg[ElasticsearchSslAlwaysPresentCertificate])
	})
}

// mockAssociationRef implements commonv1.AssociationRef for testing.
type mockAssociationRef struct {
	namespace string
	name      string
}

func (m mockAssociationRef) IsExternal() bool                       { return false }
func (m mockAssociationRef) IsSet() bool                            { return true }
func (m mockAssociationRef) GetName() string                        { return m.name }
func (m mockAssociationRef) GetNamespace() string                   { return m.namespace }
func (m mockAssociationRef) GetSecretName() string                  { return "" }
func (m mockAssociationRef) GetServiceName() string                 { return "" }
func (m mockAssociationRef) GetClientCertificateSecretName() string { return "" }
func (m mockAssociationRef) NamespacedName() types.NamespacedName {
	return types.NamespacedName{Namespace: m.namespace, Name: m.name}
}
func (m mockAssociationRef) NameOrSecretName() string { return m.name }
func (m mockAssociationRef) GetAuthenticationMode() commonv1.AuthenticationMode {
	return commonv1.AuthenticationModeCredentials
}

// mockAssociation implements commonv1.Association for testing.
// It embeds a Kibana object to satisfy the metav1.Object and runtime.Object
// interfaces required by the Associated interface.
type mockAssociation struct {
	kbv1.Kibana
	assocType commonv1.AssociationType
	ref       commonv1.AssociationRef
}

func (m *mockAssociation) AssociationType() commonv1.AssociationType { return m.assocType }
func (m *mockAssociation) AssociationRef() commonv1.AssociationRef   { return m.ref }
func (m *mockAssociation) ElasticServiceAccount() (commonv1.ServiceAccountName, error) {
	return "", nil
}
func (m *mockAssociation) Associated() commonv1.Associated                     { return nil }
func (m *mockAssociation) AssociationConfAnnotationName() string               { return "" }
func (m *mockAssociation) AssociationConf() (*commonv1.AssociationConf, error) { return nil, nil }
func (m *mockAssociation) SetAssociationConf(*commonv1.AssociationConf)        {}
func (m *mockAssociation) SupportsAuthAPIKey() bool                            { return false }
func (m *mockAssociation) AssociationID() string                               { return "" }

func Test_injectFleetOutputClientCerts(t *testing.T) {
	esURL := "https://es.default.svc:9200"
	wantCert := path.Join(agent.FleetManagedAgentClientCertDir, certificates.CertFileName)
	wantKey := path.Join(agent.FleetManagedAgentClientCertDir, certificates.KeyFileName)

	tests := []struct {
		name     string
		cfg      *settings.CanonicalConfig
		wantCert string
		wantKey  string
	}{
		{
			name: "injects cert and key into matching ES output",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
					},
				},
			}),
			wantCert: wantCert,
			wantKey:  wantKey,
		},
		{
			name: "preserves user-provided cert and key",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"ssl": map[string]any{
							"certificate": "/custom/cert.pem",
							"key":         "/custom/key.pem",
						},
					},
				},
			}),
			wantCert: "/custom/cert.pem",
			wantKey:  "/custom/key.pem",
		},
		{
			name: "skips non-elasticsearch output type",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "logstash",
						"hosts": []any{esURL},
					},
				},
			}),
			wantCert: "",
			wantKey:  "",
		},
		{
			name: "skips output with non-matching URL",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{"https://other.default.svc:9200"},
					},
				},
			}),
			wantCert: "",
			wantKey:  "",
		},
		{
			name:     "no outputs defined",
			cfg:      settings.MustCanonicalConfig(map[string]any{}),
			wantCert: "",
			wantKey:  "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := injectFleetOutputClientCerts(tt.cfg, esURL)
			require.NoError(t, err)

			ucfgCfg := (*ucfg.Config)(tt.cfg)
			opts := settings.Options

			output, childErr := ucfgCfg.Child("xpack.fleet.outputs", 0, opts...)
			if tt.wantCert == "" && tt.wantKey == "" {
				// Either no outputs or the output should not have been modified.
				if childErr != nil {
					// No outputs at all.
					return
				}
				hasCert, _ := output.Has("ssl.certificate", -1, opts...)
				hasKey, _ := output.Has("ssl.key", -1, opts...)
				require.False(t, hasCert, "ssl.certificate should not be set")
				require.False(t, hasKey, "ssl.key should not be set")
				return
			}

			require.NoError(t, childErr)
			gotCert, err := output.String("ssl.certificate", -1, opts...)
			require.NoError(t, err)
			require.Equal(t, tt.wantCert, gotCert)

			gotKey, err := output.String("ssl.key", -1, opts...)
			require.NoError(t, err)
			require.Equal(t, tt.wantKey, gotKey)
		})
	}
}

func Test_injectFleetOutputCertificateAuthorities(t *testing.T) {
	esURL := "https://es.default.svc:9200"
	assoc := &mockAssociation{
		assocType: commonv1.ElasticsearchAssociationType,
		ref:       mockAssociationRef{namespace: "default", name: "my-es"},
	}
	wantCA := path.Join(agent.CertificatesDir(assoc), agent.CAFileName)

	tests := []struct {
		name    string
		cfg     *settings.CanonicalConfig
		wantCAs []string
	}{
		{
			name: "injects CA into matching ES output",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
					},
				},
			}),
			wantCAs: []string{wantCA},
		},
		{
			name: "appends CA to existing certificate_authorities",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"ssl": map[string]any{
							"certificate_authorities": []any{"/existing/ca.pem"},
						},
					},
				},
			}),
			wantCAs: []string{"/existing/ca.pem", wantCA},
		},
		{
			name: "skips non-elasticsearch output type",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "logstash",
						"hosts": []any{esURL},
					},
				},
			}),
			wantCAs: nil,
		},
		{
			name: "skips output with non-matching URL",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{"https://other.default.svc:9200"},
					},
				},
			}),
			wantCAs: nil,
		},
		{
			name: "skips output with top-level ssl.verification_mode none",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"ssl": map[string]any{
							"verification_mode": "none",
						},
					},
				},
			}),
			wantCAs: nil,
		},
		{
			name: "skips output with top-level dotted ssl.verification_mode none",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":                  "elasticsearch",
						"hosts":                 []any{esURL},
						"ssl.verification_mode": "none",
					},
				},
			}),
			wantCAs: nil,
		},
		{
			name: "skips output with config ssl.verification_mode none",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"config": map[string]any{
							"ssl.verification_mode": "none",
						},
					},
				},
			}),
			wantCAs: nil,
		},
		{
			name: "skips output with nested config ssl verification_mode none",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"config": map[string]any{
							"ssl": map[string]any{
								"verification_mode": "none",
							},
						},
					},
				},
			}),
			wantCAs: nil,
		},
		{
			name: "injects CA when config verification_mode none is combined with top-level full",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"ssl": map[string]any{
							"verification_mode": "full",
						},
						"config": map[string]any{
							"ssl.verification_mode": "none",
						},
					},
				},
			}),
			wantCAs: []string{wantCA},
		},
		{
			name: "injects CA when config verification_mode none is combined with top-level ssl without verification_mode",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"ssl": map[string]any{
							"certificate_authorities": []any{"/existing/ca.pem"},
						},
						"config": map[string]any{
							"ssl.verification_mode": "none",
						},
					},
				},
			}),
			wantCAs: []string{"/existing/ca.pem", wantCA},
		},
		{
			name: "injects CA when config verification_mode none is combined with an empty top-level ssl",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"ssl":   map[string]any{},
						"config": map[string]any{
							"ssl.verification_mode": "none",
						},
					},
				},
			}),
			wantCAs: []string{wantCA},
		},
		{
			name: "injects CA when top-level verification_mode none is overridden by an empty config verification_mode",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"ssl": map[string]any{
							"verification_mode": "none",
						},
						"config": map[string]any{
							"ssl.verification_mode": "",
						},
					},
				},
			}),
			wantCAs: []string{wantCA},
		},
		{
			name: "injects CA when top-level verification_mode none is overridden by a null config verification_mode",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"ssl": map[string]any{
							"verification_mode": "none",
						},
						"config": map[string]any{
							"ssl.verification_mode": nil,
						},
					},
				},
			}),
			wantCAs: []string{wantCA},
		},
		{
			name: "skips output with both top-level and config verification_mode none",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"ssl": map[string]any{
							"verification_mode": "none",
						},
						"config": map[string]any{
							"ssl.verification_mode": "none",
						},
					},
				},
			}),
			wantCAs: nil,
		},
		{
			name: "keeps user certificate_authorities untouched when verification_mode is none",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"ssl": map[string]any{
							"certificate_authorities": []any{"/existing/ca.pem"},
							"verification_mode":       "none",
						},
					},
				},
			}),
			wantCAs: []string{"/existing/ca.pem"},
		},
		{
			name: "injects CA into output with top-level ssl.verification_mode full",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"ssl": map[string]any{
							"verification_mode": "full",
						},
					},
				},
			}),
			wantCAs: []string{wantCA},
		},
		{
			name: "injects CA into output with config ssl.verification_mode certificate",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"config": map[string]any{
							"ssl.verification_mode": "certificate",
						},
					},
				},
			}),
			wantCAs: []string{wantCA},
		},
		{
			name: "injects CA when config verification_mode full overrides top-level none",
			cfg: settings.MustCanonicalConfig(map[string]any{
				"xpack.fleet.outputs": []any{
					map[string]any{
						"type":  "elasticsearch",
						"hosts": []any{esURL},
						"ssl": map[string]any{
							"verification_mode": "none",
						},
						"config": map[string]any{
							"ssl.verification_mode": "full",
						},
					},
				},
			}),
			wantCAs: []string{wantCA},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := injectFleetOutputCertificateAuthorities(tt.cfg, esURL, assoc)
			require.NoError(t, err)

			ucfgCfg := (*ucfg.Config)(tt.cfg)
			opts := settings.Options

			output, childErr := ucfgCfg.Child("xpack.fleet.outputs", 0, opts...)
			if tt.wantCAs == nil {
				// Output should not have been modified.
				require.NoError(t, childErr)
				has, _ := output.Has("ssl.certificate_authorities", -1, opts...)
				require.False(t, has, "ssl.certificate_authorities should not be set")
				return
			}

			require.NoError(t, childErr)

			// Unpack the output to read ssl.certificate_authorities reliably.
			var outputMap map[string]any
			require.NoError(t, output.Unpack(&outputMap, opts...))
			ssl, ok := outputMap["ssl"].(map[string]any)
			require.True(t, ok, "expected ssl map in output")
			cas, ok := ssl["certificate_authorities"]
			require.True(t, ok, "expected certificate_authorities in ssl")

			var gotCAs []string
			switch v := cas.(type) {
			case string:
				gotCAs = []string{v}
			case []any:
				for _, item := range v {
					s, ok := item.(string)
					require.True(t, ok, "expected string, got %T", item)
					gotCAs = append(gotCAs, s)
				}
			}
			require.Equal(t, tt.wantCAs, gotCAs)
		})
	}
}

// TestNewConfigSettingsFleetOutputsSSL checks the order of the client certificate and CA injections into Fleet
// outputs: the former creates the top-level ssl that the latter inspects when deciding to skip the CA.
func TestNewConfigSettingsFleetOutputsSSL(t *testing.T) {
	esURL := "https://es-url:9200"
	existingSecret := &corev1.Secret{
		Name:      kbv1.ConfigSecret("testkb"),
		Namespace: "testns",
		Data: map[string][]byte{
			SettingsFilename: []byte("xpack.security.encryptionKey: thisismyencryptionkey\nxpack.reporting.encryptionKey: thisismyreportingkey\nxpack.encryptedSavedObjects.encryptionKey: thisismyobjectkey"),
		},
	}
	clientCert := path.Join(agent.FleetManagedAgentClientCertDir, certificates.CertFileName)
	clientKey := path.Join(agent.FleetManagedAgentClientCertDir, certificates.KeyFileName)
	esRef := commonv1.ElasticsearchSelector{Name: "test-es"}
	refKb := mkKibana()
	refKb.Spec.ElasticsearchRef = esRef
	caPath := path.Join(agent.CertificatesDir(refKb.EsAssociation()), agent.CAFileName)

	tests := []struct {
		name             string
		clientCertSecret string
		output           map[string]any
		wantSSL          map[string]any // nil if the output must not have a top-level ssl
	}{
		{
			name:             "mTLS with config verification_mode none: CA is injected next to the client certificate",
			clientCertSecret: "client-cert-secret",
			output: map[string]any{
				"config": map[string]any{"ssl": map[string]any{"verification_mode": "none"}},
			},
			wantSSL: map[string]any{
				"certificate":             clientCert,
				"key":                     clientKey,
				"certificate_authorities": []any{caPath},
			},
		},
		{
			name:             "mTLS with top-level verification_mode none: CA is skipped, client certificate is injected",
			clientCertSecret: "client-cert-secret",
			output: map[string]any{
				"ssl": map[string]any{"verification_mode": "none"},
			},
			wantSSL: map[string]any{
				"verification_mode": "none",
				"certificate":       clientCert,
				"key":               clientKey,
			},
		},
		{
			name:             "mTLS with top-level and config verification_mode none: CA is skipped, client certificate is injected",
			clientCertSecret: "client-cert-secret",
			output: map[string]any{
				"ssl":    map[string]any{"verification_mode": "none"},
				"config": map[string]any{"ssl": map[string]any{"verification_mode": "none"}},
			},
			wantSSL: map[string]any{
				"verification_mode": "none",
				"certificate":       clientCert,
				"key":               clientKey,
			},
		},
		{
			name:             "mTLS without verification_mode: CA and client certificate are injected",
			clientCertSecret: "client-cert-secret",
			output:           map[string]any{},
			wantSSL: map[string]any{
				"certificate":             clientCert,
				"key":                     clientKey,
				"certificate_authorities": []any{caPath},
			},
		},
		{
			name: "no mTLS with config verification_mode none: CA is skipped and no top-level ssl is created",
			output: map[string]any{
				"config": map[string]any{"ssl": map[string]any{"verification_mode": "none"}},
			},
			wantSSL: nil,
		},
		{
			name:    "no mTLS without verification_mode: CA is injected",
			output:  map[string]any{},
			wantSSL: map[string]any{"certificate_authorities": []any{caPath}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kb := mkKibana()
			kb.Spec.Version = "9.0.0"
			kb.Spec.ElasticsearchRef = esRef
			output := map[string]any{"id": "es-output", "type": "elasticsearch", "hosts": []any{esURL}}
			maps.Copy(output, tt.output)
			kb.Spec.Config = &commonv1.Config{Data: map[string]any{
				"xpack.fleet.outputs": []any{output},
			}}
			kb.EsAssociation().SetAssociationConf(&commonv1.AssociationConf{
				AuthSecretName:       commonv1.NoAuthRequiredValue,
				CACertProvided:       true,
				ClientCertSecretName: tt.clientCertSecret,
				URL:                  esURL,
			})

			got, err := NewConfigSettings(context.Background(), k8s.NewFakeClient(existingSecret), kb, canonicalConfigFrom(kb.Spec.Config), version.From(9, 0, 0), corev1.IPv4Protocol, nil)
			require.NoError(t, err)

			var gotCfg map[string]any
			require.NoError(t, got.Unpack(&gotCfg))
			xpack, ok := gotCfg["xpack"].(map[string]any)
			require.True(t, ok, "expected xpack in config")
			fleet, ok := xpack["fleet"].(map[string]any)
			require.True(t, ok, "expected xpack.fleet in config")
			outputs, ok := fleet["outputs"].([]any)
			require.True(t, ok, "expected xpack.fleet.outputs in config")
			require.Len(t, outputs, 1)
			gotOutput, ok := outputs[0].(map[string]any)
			require.True(t, ok, "expected output map")

			if tt.wantSSL == nil {
				require.NotContains(t, gotOutput, "ssl")
				return
			}
			assert.Empty(t, deep.Equal(tt.wantSSL, gotOutput["ssl"]))
		})
	}
}
