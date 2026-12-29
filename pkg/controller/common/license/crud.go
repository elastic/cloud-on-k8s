// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package license

import (
	"context"
	"encoding/json"
	"fmt"

	pkgerrors "github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/maps"
)

// InvalidLicense is a license secret whose content could not be parsed into an Enterprise license.
type InvalidLicense struct {
	// Secret is the license secret that could not be parsed.
	Secret *corev1.Secret
	// Reason explains why the license could not be parsed.
	Reason error
}

// EnterpriseLicenses lists all Enterprise licenses. It returns the licenses that could be parsed and the license secrets
// that could not. The error is only set if the license secrets could not be listed.
func EnterpriseLicenses(ctx context.Context, c k8s.Client) ([]EnterpriseLicense, []InvalidLicense, error) {
	licenseList := corev1.SecretList{}
	matchingLabels := NewLicenseByScopeSelector(LicenseScopeOperator)
	if err := c.List(ctx, &licenseList, matchingLabels); err != nil {
		return nil, nil, err
	}
	var valid []EnterpriseLicense
	var invalid []InvalidLicense
	for i := range licenseList.Items {
		secret := &licenseList.Items[i]
		parsed, err := ParseEnterpriseLicense(secret.Data)
		if err != nil {
			invalid = append(invalid, InvalidLicense{
				Secret: secret,
				Reason: fmt.Errorf("while parsing license in %v: %w", k8s.ExtractNamespacedName(secret), err),
			})
			continue
		}
		valid = append(valid, parsed)
	}
	return valid, invalid, nil
}

// TrialLicense returns the trial license, its containing secret or an error
func TrialLicense(ctx context.Context, c k8s.Client, nsn types.NamespacedName) (corev1.Secret, EnterpriseLicense, error) {
	var secret corev1.Secret
	err := c.Get(ctx, nsn, &secret)
	if err != nil {
		return corev1.Secret{}, EnterpriseLicense{}, err
	}
	if len(secret.Data) == 0 {
		// new trial license
		return secret, EnterpriseLicense{
			License: LicenseSpec{
				Type: LicenseTypeEnterpriseTrial,
			},
		}, nil
	}

	license, err := ParseEnterpriseLicense(secret.Data)
	if err != nil {
		return secret, EnterpriseLicense{}, err
	}
	if !license.IsTrial() {
		return secret, EnterpriseLicense{}, pkgerrors.Errorf("%v is not a trial license", nsn)
	}
	return secret, license, nil
}

// CreateTrialLicense creates en empty secret with the correct meta data to start an enterprise trial
func CreateTrialLicense(ctx context.Context, c k8s.Client, nsn types.NamespacedName) error {
	return c.Create(ctx, &corev1.Secret{
		Name:      nsn.Name,
		Namespace: nsn.Namespace,
		Labels: map[string]string{
			commonv1.TypeLabelName:                     Type,
			LicenseLabelType:                           string(LicenseTypeEnterpriseTrial),
			commonv1.RestrictWatchedResourcesLabelName: commonv1.RestrictWatchedResourcesLabelValue,
		},
		Annotations: map[string]string{
			EULAAnnotation: EULAAcceptedValue,
		},
	})
}

// UpdateEnterpriseLicense updates an Enterprise license wrapped in a secret.
func UpdateEnterpriseLicense(ctx context.Context, c k8s.Client, secret corev1.Secret, l EnterpriseLicense) error {
	bytes, err := json.Marshal(l)
	if err != nil {
		return pkgerrors.Wrap(err, "failed to marshal license")
	}
	secret.Data = map[string][]byte{
		FileName: bytes,
	}
	secret.Labels = maps.Merge(secret.Labels, LabelsForOperatorScope(l.License.Type))
	secret.Labels[commonv1.RestrictWatchedResourcesLabelName] = commonv1.RestrictWatchedResourcesLabelValue
	return c.Update(ctx, &secret)
}
