// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package license

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
)

const (
	// EventInvalidLicense describes an event fired when a license is not valid.
	EventInvalidLicense = "InvalidLicense"
)

type Checker interface {
	CurrentEnterpriseLicense(context.Context) (*EnterpriseLicense, error)
	EnterpriseFeaturesEnabled(ctx context.Context) (bool, error)
	Valid(context.Context, EnterpriseLicense) (bool, error)
	ValidOperatorLicenseKeyType(context.Context) (OperatorLicenseType, error)
}

// checker contains parameters for license checks.
type checker struct {
	k8sClient         k8s.Client
	operatorNamespace string
	publicKey         []byte
}

// NewLicenseChecker creates a new license checker.
func NewLicenseChecker(client k8s.Client, operatorNamespace string) Checker {
	return &checker{
		k8sClient:         client,
		operatorNamespace: operatorNamespace,
		publicKey:         publicKeyBytes,
	}
}

func (lc *checker) publicKeyFor(ctx context.Context, l EnterpriseLicense) ([]byte, error) {
	if !l.IsECKManagedTrial() {
		return lc.publicKey, nil
	}

	var signatureSec corev1.Secret
	err := lc.k8sClient.Get(ctx, types.NamespacedName{
		Namespace: lc.operatorNamespace,
		Name:      TrialStatusSecretKey,
	}, &signatureSec)
	// read secret data only after retrieving the secret
	return signatureSec.Data[TrialPubkeyKey], err
}

// CurrentEnterpriseLicense returns the currently valid Enterprise license if installed.
func (lc *checker) CurrentEnterpriseLicense(ctx context.Context) (*EnterpriseLicense, error) {
	licenses, invalid, err := EnterpriseLicenses(ctx, lc.k8sClient)
	if err != nil {
		return nil, fmt.Errorf("failed to list enterprise licenses: %w", err)
	}

	sort.Slice(licenses, func(i, j int) bool {
		t1, t2 := OperatorLicenseTypeOrder[licenses[i].License.Type], OperatorLicenseTypeOrder[licenses[j].License.Type]
		if t1 != t2 { // sort by type (first the most features)
			return t1 > t2
		}
		// and by expiry date (first which expires last)
		return licenses[i].License.ExpiryDateInMillis > licenses[j].License.ExpiryDateInMillis
	})

	// pick the first valid Enterprise license in the sorted slice
	var current *EnterpriseLicense
	var validationErrs []error
	for _, l := range licenses {
		valid, err := lc.Valid(ctx, l)
		if err != nil {
			validationErrs = append(validationErrs, err)
			continue
		}
		if valid {
			current = &l
			break
		}
	}

	log := ulog.FromContext(ctx)
	if current != nil {
		// malformed or unverifiable licenses do not prevent a valid license from being used
		for _, invalidLicense := range invalid {
			log.V(1).Info("Ignoring invalid license object", "error", invalidLicense.Reason.Error())
		}
		for _, validationErr := range validationErrs {
			log.V(1).Info("Ignoring license that could not be validated", "error", validationErr.Error())
		}
		return current, nil
	}
	// without a valid license, log malformed license secrets at error level
	for _, invalidLicense := range invalid {
		log.Error(invalidLicense.Reason, "Ignoring invalid license object")
	}
	return nil, errors.Join(validationErrs...)
}

// EnterpriseFeaturesEnabled returns true if a valid enterprise license is installed.
func (lc *checker) EnterpriseFeaturesEnabled(ctx context.Context) (bool, error) {
	license, err := lc.CurrentEnterpriseLicense(ctx)
	if err != nil {
		return false, err
	}
	return license != nil, nil
}

// Valid returns true if the given Enterprise license is valid or an error if any.
func (lc *checker) Valid(ctx context.Context, l EnterpriseLicense) (bool, error) {
	// check the validity period first: an expired license is invalid whatever its signature, and this avoids
	// reading the trial status secret for an expired ECK managed trial
	if !l.IsValid(time.Now()) {
		return false, nil
	}
	pk, err := lc.publicKeyFor(ctx, l)
	if err != nil {
		return false, fmt.Errorf("while loading signature secret: %w", err)
	}
	if len(pk) == 0 {
		ulog.FromContext(ctx).Info("This is an unlicensed development build of ECK. License management and Enterprise features are disabled")
		return false, nil
	}
	verifier, err := NewVerifier(pk)
	if err != nil {
		return false, err
	}
	status := verifier.Valid(ctx, l, time.Now())
	if status == LicenseStatusValid {
		return true, nil
	}
	return false, nil
}

// ValidOperatorLicenseKeyType returns true if the current operator license key is valid
func (lc checker) ValidOperatorLicenseKeyType(ctx context.Context) (OperatorLicenseType, error) {
	lic, err := lc.CurrentEnterpriseLicense(ctx)
	if err != nil {
		ulog.FromContext(ctx).V(-1).Info("Invalid Enterprise license, fallback to Basic: " + err.Error())
	}

	licType := lic.GetOperatorLicenseType()
	if _, valid := OperatorLicenseTypeOrder[licType]; !valid {
		return licType, fmt.Errorf("invalid license key: %s", licType)
	}
	return licType, nil
}

// MockLicenseChecker is a Checker test double. When Err is set, every method returns it.
type MockLicenseChecker struct {
	EnterpriseEnabled bool
	Err               error
}

func (m MockLicenseChecker) CurrentEnterpriseLicense(context.Context) (*EnterpriseLicense, error) {
	if m.Err != nil {
		return nil, m.Err
	}
	return &EnterpriseLicense{}, nil
}

func (m MockLicenseChecker) EnterpriseFeaturesEnabled(context.Context) (bool, error) {
	if m.Err != nil {
		return false, m.Err
	}
	return m.EnterpriseEnabled, nil
}

func (m MockLicenseChecker) Valid(_ context.Context, _ EnterpriseLicense) (bool, error) {
	if m.Err != nil {
		return false, m.Err
	}
	return m.EnterpriseEnabled, nil
}

func (m MockLicenseChecker) ValidOperatorLicenseKeyType(_ context.Context) (OperatorLicenseType, error) {
	if m.Err != nil {
		return "", m.Err
	}
	return LicenseTypeEnterprise, nil
}

var _ Checker = (*MockLicenseChecker)(nil)
