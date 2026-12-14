// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package validation

import (
	"testing"

	"github.com/stretchr/testify/require"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	policyv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/stackconfigpolicy/v1alpha1"
)

const operatorNamespace = "operator-ns"

func mkSCP(ns string) *policyv1alpha1.StackConfigPolicy {
	return &policyv1alpha1.StackConfigPolicy{
		Name:      "test-policy",
		Namespace: ns,
		Spec: policyv1alpha1.StackConfigPolicySpec{
			Elasticsearch: policyv1alpha1.ElasticsearchConfigPolicySpec{
				ClusterSettings: &commonv1.Config{Data: map[string]any{"a": "b"}},
			},
		},
	}
}

func TestValidate_VariablesFrom(t *testing.T) {
	tests := []struct {
		name    string
		policy  *policyv1alpha1.StackConfigPolicy
		wantErr bool
	}{
		{
			name:   "no sources: no error",
			policy: mkSCP("default"),
		},
		{
			name: "source without namespace defaults to policy namespace: allowed",
			policy: func() *policyv1alpha1.StackConfigPolicy {
				p := mkSCP("default")
				p.Spec.VariablesFrom = []policyv1alpha1.VariableSource{
					{Kind: policyv1alpha1.VariableSourceKindConfigMap, Name: "my-cm"},
					{Kind: policyv1alpha1.VariableSourceKindSecret, Name: "my-secret"},
				}
				return p
			}(),
		},
		{
			name: "explicit same namespace as policy: allowed",
			policy: func() *policyv1alpha1.StackConfigPolicy {
				p := mkSCP("default")
				p.Spec.VariablesFrom = []policyv1alpha1.VariableSource{
					{Kind: policyv1alpha1.VariableSourceKindSecret, Name: "my-secret", Namespace: "default"},
				}
				return p
			}(),
		},
		{
			name: "cross-namespace source rejected for namespace-scoped policy",
			policy: func() *policyv1alpha1.StackConfigPolicy {
				p := mkSCP("default")
				p.Spec.VariablesFrom = []policyv1alpha1.VariableSource{
					{Kind: policyv1alpha1.VariableSourceKindSecret, Name: "my-secret", Namespace: "other-ns"},
				}
				return p
			}(),
			wantErr: true,
		},
		{
			name: "cross-namespace source allowed for policy in operator namespace",
			policy: func() *policyv1alpha1.StackConfigPolicy {
				p := mkSCP(operatorNamespace)
				p.Spec.VariablesFrom = []policyv1alpha1.VariableSource{
					{Kind: policyv1alpha1.VariableSourceKindSecret, Name: "my-secret", Namespace: "other-ns"},
				}
				return p
			}(),
		},
		{
			name: "first of multiple sources cross-namespace causes error",
			policy: func() *policyv1alpha1.StackConfigPolicy {
				p := mkSCP("default")
				p.Spec.VariablesFrom = []policyv1alpha1.VariableSource{
					{Kind: policyv1alpha1.VariableSourceKindConfigMap, Name: "my-cm", Namespace: "other-ns"},
					{Kind: policyv1alpha1.VariableSourceKindSecret, Name: "my-secret"},
				}
				return p
			}(),
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Validate(tc.policy, operatorNamespace)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestValidate_ReservedRoleMappingNames(t *testing.T) {
	withRoleMappings := func(names ...string) *policyv1alpha1.StackConfigPolicy {
		p := mkSCP("default")
		data := map[string]any{}
		for _, name := range names {
			data[name] = map[string]any{"enabled": true}
		}
		p.Spec.Elasticsearch.SecurityRoleMappings = &commonv1.Config{Data: data}
		return p
	}
	reserved := commonv1.ECKPKIRoleMappingPrefix + "corporate"
	v := &webhookValidator{operatorNamespace: operatorNamespace}

	tests := []struct {
		name     string
		validate func() error
		wantErr  bool
	}{
		{
			name: "admission create rejects a reserved name",
			validate: func() error {
				_, err := v.ValidateCreate(t.Context(), withRoleMappings(reserved))
				return err
			},
			wantErr: true,
		},
		{
			name: "admission update accepts a reserved name already in the old policy",
			validate: func() error {
				_, err := v.ValidateUpdate(t.Context(), withRoleMappings(reserved), withRoleMappings(reserved, "custom_mapping"))
				return err
			},
		},
		{
			name: "admission update rejects a newly added reserved name",
			validate: func() error {
				_, err := v.ValidateUpdate(t.Context(), withRoleMappings("custom_mapping"), withRoleMappings(reserved, "custom_mapping"))
				return err
			},
			wantErr: true,
		},
		{
			name: "controller-side validation accepts a reserved name so existing policies keep being applied",
			validate: func() error {
				_, err := Validate(withRoleMappings(reserved), operatorNamespace)
				return err
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.validate()
			require.Equal(t, tc.wantErr, err != nil, "unexpected error state: %v", err)
		})
	}
}

func TestValidate_ReservedPKIRealm(t *testing.T) {
	withRealmOrder := func(order int64) *policyv1alpha1.StackConfigPolicy {
		p := mkSCP("default")
		p.Spec.Elasticsearch.Config = &commonv1.Config{Data: map[string]any{
			"xpack.security.authc.realms.jwt.my_jwt.order": order,
		}}
		return p
	}
	v := &webhookValidator{operatorNamespace: operatorNamespace}

	tests := []struct {
		name     string
		validate func() error
		wantErr  bool
	}{
		{
			name: "admission create rejects the reserved realm order",
			validate: func() error {
				_, err := v.ValidateCreate(t.Context(), withRealmOrder(commonv1.ECKPKIRealmOrder))
				return err
			},
			wantErr: true,
		},
		{
			name: "admission update rejects the reserved realm order",
			validate: func() error {
				_, err := v.ValidateUpdate(t.Context(), withRealmOrder(1), withRealmOrder(commonv1.ECKPKIRealmOrder))
				return err
			},
			wantErr: true,
		},
		{
			name: "admission create accepts another realm order",
			validate: func() error {
				_, err := v.ValidateCreate(t.Context(), withRealmOrder(1))
				return err
			},
		},
		{
			name: "controller-side validation accepts the reserved realm order so policies keep being applied to clusters without PKI",
			validate: func() error {
				_, err := Validate(withRealmOrder(commonv1.ECKPKIRealmOrder), operatorNamespace)
				return err
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.validate()
			require.Equal(t, tc.wantErr, err != nil, "unexpected error state: %v", err)
		})
	}
}

func TestValidate_ElasticsearchConfigWarnings(t *testing.T) {
	const (
		unsupportedMsg = ": Configuration setting is reserved for internal use. User-configured use is unsupported"
		clientAuthMsg  = `: HTTP client authentication mode "required" is not supported when set via Elasticsearch configuration; ` +
			"use spec.http.tls.client.authentication (enterprise license) on the Elasticsearch resource instead"
	)
	v := &webhookValidator{operatorNamespace: operatorNamespace}

	tests := []struct {
		name           string
		config         *commonv1.Config
		secureSettings []commonv1.SecretSource
		variablesFrom  []policyv1alpha1.VariableSource
		// oldConfig is the Elasticsearch config of the old policy on update
		oldConfig    *commonv1.Config
		wantWarnings []string
		// wantErr is the expected error of Validate, wantAdmissionErr the one of the webhook
		wantErr          bool
		wantAdmissionErr bool
	}{
		{
			name: "no config",
		},
		{
			name:   "supported settings",
			config: &commonv1.Config{Data: map[string]any{"node.attr.a": "b", "xpack.security.http.ssl.client_authentication": "optional"}},
		},
		{
			name: "unsupported settings, flat and nested",
			config: &commonv1.Config{Data: map[string]any{
				"cluster.name": "my-cluster",
				"xpack":        map[string]any{"security": map[string]any{"enabled": false}},
				"node.attr.a":  "b",
			}},
			wantWarnings: []string{
				"spec.elasticsearch.config.cluster.name" + unsupportedMsg,
				"spec.elasticsearch.config.xpack.security.enabled" + unsupportedMsg,
			},
		},
		{
			name:         "required HTTP client authentication",
			config:       &commonv1.Config{Data: map[string]any{"xpack.security.http.ssl.client_authentication": "required"}},
			wantWarnings: []string{"spec.elasticsearch.config.xpack.security.http.ssl.client_authentication" + clientAuthMsg},
		},
		{
			name:           "deprecated secure settings and unsupported setting",
			config:         &commonv1.Config{Data: map[string]any{"node.name": "node"}},
			secureSettings: []commonv1.SecretSource{{SecretName: "my-secret"}},
			wantWarnings: []string{
				"StackConfigPolicy default/test-policy: " + policyv1alpha1.SpecSecureSettingsDeprecated,
				"spec.elasticsearch.config.node.name" + unsupportedMsg,
			},
		},
		{
			name:   "unsupported setting is a warning when variablesFrom is rejected",
			config: &commonv1.Config{Data: map[string]any{"cluster.name": "my-cluster"}},
			variablesFrom: []policyv1alpha1.VariableSource{
				{Kind: policyv1alpha1.VariableSourceKindSecret, Name: "my-secret", Namespace: "other-ns"},
			},
			wantWarnings:     []string{"spec.elasticsearch.config.cluster.name" + unsupportedMsg},
			wantErr:          true,
			wantAdmissionErr: true,
		},
		{
			name:             "unparseable config is rejected",
			config:           &commonv1.Config{Data: map[string]any{"a": "b", "a.c": "d"}},
			wantErr:          true,
			wantAdmissionErr: true,
		},
		{
			name:             "unparseable config is rejected when the old config is also unparseable",
			config:           &commonv1.Config{Data: map[string]any{"a": "b", "a.c": "d"}},
			oldConfig:        &commonv1.Config{Data: map[string]any{"x": "y", "x.z": "w"}},
			wantErr:          true,
			wantAdmissionErr: true,
		},
		{
			// checked by ValidateReservedPKIRealm instead
			name:             "reserved PKI realm is not a warning",
			config:           &commonv1.Config{Data: map[string]any{commonv1.ECKPKIRealmConfigKey + ".enabled": "false"}},
			wantAdmissionErr: true,
		},
		{
			name: "unsupported setting is a warning when the reserved PKI realm is rejected",
			config: &commonv1.Config{Data: map[string]any{
				"cluster.name": "my-cluster",
				commonv1.ECKPKIRealmConfigKey + ".enabled": "false",
			}},
			wantWarnings:     []string{"spec.elasticsearch.config.cluster.name" + unsupportedMsg},
			wantAdmissionErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := mkSCP("default")
			p.Spec.Elasticsearch.Config = tc.config
			p.Spec.SecureSettings = tc.secureSettings
			p.Spec.VariablesFrom = tc.variablesFrom

			warnings, err := Validate(p, operatorNamespace)
			require.Equal(t, tc.wantErr, err != nil, "unexpected Validate error state: %v", err)
			require.Equal(t, tc.wantWarnings, []string(warnings))

			warnings, err = v.ValidateCreate(t.Context(), p)
			require.Equal(t, tc.wantAdmissionErr, err != nil, "unexpected admission create error state: %v", err)
			require.Equal(t, tc.wantWarnings, []string(warnings))

			old := mkSCP("default")
			old.Spec.Elasticsearch.Config = tc.oldConfig
			warnings, err = v.ValidateUpdate(t.Context(), old, p)
			require.Equal(t, tc.wantAdmissionErr, err != nil, "unexpected admission update error state: %v", err)
			require.Equal(t, tc.wantWarnings, []string(warnings))
		})
	}
}
