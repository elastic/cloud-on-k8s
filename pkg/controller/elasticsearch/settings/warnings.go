// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package settings

import (
	"fmt"

	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	common "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
)

const (
	UnsupportedConfigMsg               = "Configuration setting is reserved for internal use. User-configured use is unsupported"
	UnsupportedClientAuthenticationMsg = "HTTP client authentication mode \"required\" is not supported when set via Elasticsearch configuration; use spec.http.tls.client.authentication (enterprise license) on the Elasticsearch resource instead"
)

// ConfigWarnings warns about ECK-managed settings and an unsupported HTTP client authentication mode in the
// Elasticsearch config at configPath.
func ConfigWarnings(configPath *field.Path, config *common.CanonicalConfig) admission.Warnings {
	if config == nil {
		return nil
	}
	var admissionWarnings admission.Warnings
	for _, setting := range config.HasKeys(esv1.UnsupportedSettings) {
		admissionWarnings = append(admissionWarnings, fmt.Sprintf("%s: %s", configPath.Child(setting), UnsupportedConfigMsg))
	}
	// 'none' and 'optional' are allowed, 'required' is not supported
	if value, err := config.String(esv1.XPackSecurityHttpSslClientAuthentication); err == nil && value == "required" {
		admissionWarnings = append(admissionWarnings, fmt.Sprintf("%s: %s", configPath.Child(esv1.XPackSecurityHttpSslClientAuthentication), UnsupportedClientAuthenticationMsg))
	}
	return admissionWarnings
}
