// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package license

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	commonlicense "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/license"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/chrono"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/metrics"
)

func TestToMap(t *testing.T) {
	dateFixture := time.Date(2021, 11, 0o3, 0, 0, 0, 0, time.UTC)

	t.Run("empty_object", func(t *testing.T) {
		i := LicensingInfo{memoryUsage: newMemoryUsage()}
		have := i.toMap()
		want := map[string]string{
			"timestamp":                  "",
			"eck_license_level":          "",
			"total_managed_memory":       "0.00GiB",
			"total_managed_memory_bytes": "0",
			"enterprise_resource_units":  "0",
		}
		assert.Equal(t, want, have)
	})

	t.Run("complete_object", func(t *testing.T) {
		i := LicensingInfo{
			appUsage: map[string]managedMemory{
				elasticsearchKey: newManagedMemory(21474836480, elasticsearchKey),
				kibanaKey:        newManagedMemory(8589934592, kibanaKey),
				apmKey:           newManagedMemory(4294967296, apmKey),
				entSearchKey:     newManagedMemory(17179869184, entSearchKey),
				logstashKey:      newManagedMemory(17179869184, logstashKey),
			},
			totalMemory:                newManagedMemory(68719476736, totalKey),
			Timestamp:                  "2020-05-28T11:15:31Z",
			EckLicenseLevel:            "enterprise",
			EckLicenseExpiryDate:       &dateFixture,
			EnterpriseResourceUnits:    1,
			MaxEnterpriseResourceUnits: 10,
		}

		have := i.toMap()
		want := map[string]string{
			"timestamp":                      "2020-05-28T11:15:31Z",
			"eck_license_level":              "enterprise",
			"eck_license_expiry_date":        "2021-11-03T00:00:00Z",
			"elasticsearch_memory":           "20.00GiB",
			"elasticsearch_memory_bytes":     "21474836480",
			"kibana_memory":                  "8.00GiB",
			"kibana_memory_bytes":            "8589934592",
			"apm_memory":                     "4.00GiB",
			"apm_memory_bytes":               "4294967296",
			"enterprise_search_memory":       "16.00GiB",
			"enterprise_search_memory_bytes": "17179869184",
			"logstash_memory":                "16.00GiB",
			"logstash_memory_bytes":          "17179869184",
			"total_managed_memory":           "64.00GiB",
			"total_managed_memory_bytes":     "68719476736",
			"enterprise_resource_units":      "1",
			"max_enterprise_resource_units":  "10",
		}
		assert.Equal(t, want, have)
	})
}

func TestLicensingResolver_Save(t *testing.T) {
	const ns = "elastic-system"
	cmKey := types.NamespacedName{Namespace: ns, Name: LicensingCfgMapName}

	info := LicensingInfo{
		memoryUsage:             newMemoryUsage(),
		Timestamp:               "2026-04-28T00:00:00Z",
		EckLicenseLevel:         "basic",
		EnterpriseResourceUnits: 0,
	}

	wantLabels := map[string]string{
		commonv1.TypeLabelName:                     Type,
		commonv1.RestrictWatchedResourcesLabelName: commonv1.RestrictWatchedResourcesLabelValue,
	}

	t.Run("creates config map with watch label when it does not exist", func(t *testing.T) {
		client := k8s.NewFakeClient()
		r := LicensingResolver{operatorNs: ns, client: client}

		require.NoError(t, r.Save(context.Background(), info))

		var got corev1.ConfigMap
		require.NoError(t, client.Get(context.Background(), cmKey, &got))
		assert.Equal(t, wantLabels, got.Labels)
	})

	t.Run("adds watch label when config map already exists with stale data", func(t *testing.T) {
		// pre-existing config map carrying only the legacy type label and stale data,
		// so that NeedsUpdate triggers and labels get reconciled to the expected set.
		existing := &corev1.ConfigMap{
			Namespace: ns,
			Name:      LicensingCfgMapName,
			Labels: map[string]string{
				commonv1.TypeLabelName: Type,
			},
			Data: map[string]string{
				"eck_license_level": "stale",
			},
		}
		client := k8s.NewFakeClient(existing)
		r := LicensingResolver{operatorNs: ns, client: client}

		require.NoError(t, r.Save(context.Background(), info))

		var got corev1.ConfigMap
		require.NoError(t, client.Get(context.Background(), cmKey, &got))
		assert.Equal(t, wantLabels, got.Labels)
	})
}

func TestMaxEnterpriseResourceUnits(t *testing.T) {
	r := LicensingResolver{}

	maxERUs := r.getMaxEnterpriseResourceUnits(nil)
	assert.EqualValues(t, 0, maxERUs)

	maxERUs = r.getMaxEnterpriseResourceUnits(&commonlicense.EnterpriseLicense{
		License: commonlicense.LicenseSpec{
			MaxResourceUnits: 42,
		},
	})
	assert.EqualValues(t, 42, maxERUs)

	maxERUs = r.getMaxEnterpriseResourceUnits(&commonlicense.EnterpriseLicense{
		License: commonlicense.LicenseSpec{
			MaxInstances: 10,
		},
	})
	assert.EqualValues(t, 5, maxERUs)
}

func resetLicenseStateGauges() {
	metrics.LicensingEnterpriseEnabledGauge.Reset()
	metrics.LicensingExpiryTimestampGauge.Reset()
}

func assertLicenseStateMetrics(t *testing.T, wantEnabled float64, wantExpiry *time.Time, wantLevel string) {
	t.Helper()
	assert.Equal(t, wantEnabled, testutil.ToFloat64(metrics.LicensingEnterpriseEnabledGauge.WithLabelValues()))
	if wantExpiry == nil {
		assert.Equal(t, 0, testutil.CollectAndCount(metrics.LicensingExpiryTimestampGauge))
		return
	}
	expected := fmt.Sprintf(`
# HELP elastic_licensing_expiry_timestamp_seconds Expiry date of the operator license as Unix timestamp in seconds
# TYPE elastic_licensing_expiry_timestamp_seconds gauge
elastic_licensing_expiry_timestamp_seconds{license_level=%q} %d
`, wantLevel, wantExpiry.Unix())
	assert.NoError(t, testutil.CollectAndCompare(metrics.LicensingExpiryTimestampGauge, strings.NewReader(expected)))
}

func TestReportAsMetrics_LicenseState(t *testing.T) {
	resetLicenseStateGauges()
	defer resetLicenseStateGauges()
	expiry := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)

	LicensingInfo{memoryUsage: newMemoryUsage(), EckLicenseLevel: "enterprise", EckLicenseExpiryDate: &expiry}.ReportAsMetrics()
	assertLicenseStateMetrics(t, 1, &expiry, "enterprise")

	// No reset between the two reports: a stale expiry series must not survive the fallback to Basic.
	LicensingInfo{memoryUsage: newMemoryUsage(), EckLicenseLevel: defaultOperatorLicenseLevel}.ReportAsMetrics()
	assertLicenseStateMetrics(t, 0, nil, "")
}

// TestToInfo_LicenseState runs real trial licenses through ToInfo and ReportAsMetrics to check the two alert
// signals: the expiry of the license in use, and whether a valid license is in use at all.
func TestToInfo_LicenseState(t *testing.T) {
	defer resetLicenseStateGauges()
	past := time.Now().Add(-60 * 24 * time.Hour)

	report := func(t *testing.T, c k8s.Client) LicensingInfo {
		t.Helper()
		info, err := LicensingResolver{operatorNs: operatorNs, client: c}.ToInfo(context.Background(), newMemoryUsage())
		require.NoError(t, err)
		info.ReportAsMetrics()
		return info
	}

	tests := []struct {
		name        string
		setup       func(t *testing.T, c k8s.Client)
		wantEnabled float64
	}{
		{
			name:        "no license",
			setup:       func(*testing.T, k8s.Client) {},
			wantEnabled: 0,
		},
		{
			name:        "valid trial",
			setup:       func(t *testing.T, c k8s.Client) { t.Helper(); startTrial(t, c) },
			wantEnabled: 1,
		},
		{
			name: "expired trial",
			setup: func(t *testing.T, c k8s.Client) {
				t.Helper()
				startTrialWith(t, c, func(l *commonlicense.EnterpriseLicense) {
					l.License.StartDateInMillis = chrono.ToMillis(past)
					l.License.ExpiryDateInMillis = chrono.ToMillis(past.Add(30 * 24 * time.Hour))
				}, nil)
			},
			wantEnabled: 0,
		},
		{
			name: "trial with a bad signature",
			setup: func(t *testing.T, c k8s.Client) {
				t.Helper()
				startTrialWith(t, c, nil, func(l *commonlicense.EnterpriseLicense) {
					l.License.ExpiryDateInMillis += 1000
				})
			},
			wantEnabled: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetLicenseStateGauges()
			c := k8s.NewFakeClient()
			tt.setup(t, c)

			info := report(t, c)

			if tt.wantEnabled == 1 {
				require.NotNil(t, info.EckLicenseExpiryDate)
				assert.Equal(t, string(commonlicense.LicenseTypeEnterpriseTrial), info.EckLicenseLevel)
				assertLicenseStateMetrics(t, 1, info.EckLicenseExpiryDate, info.EckLicenseLevel)
				return
			}
			assert.Equal(t, defaultOperatorLicenseLevel, info.EckLicenseLevel)
			assertLicenseStateMetrics(t, 0, nil, "")
		})
	}

	t.Run("removed trial", func(t *testing.T) {
		resetLicenseStateGauges()
		c := k8s.NewFakeClient()
		startTrial(t, c)
		info := report(t, c)
		assertLicenseStateMetrics(t, 1, info.EckLicenseExpiryDate, info.EckLicenseLevel)

		require.NoError(t, c.Delete(context.Background(), &corev1.Secret{Namespace: operatorNs, Name: "eck-trial"}))
		report(t, c)
		assertLicenseStateMetrics(t, 0, nil, "")
	})
}
