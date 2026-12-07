// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package metrics

import (
	"errors"
	"fmt"

	"github.com/prometheus/client_golang/prometheus"
	crmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

const (
	namespace          = "elastic"
	LeaderKey          = "leader"
	licensingSubsystem = "licensing"

	LicenseLevelLabel      = "license_level"
	OperatorNamespaceLabel = "operator_namespace"
	UUIDLabel              = "uuid"
	HandlerKindLabel       = "handler"
	ControllerNameLabel    = "controller"
)

var (
	Leader = registerGauge(prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Subsystem: namespace,
		Name:      LeaderKey,
		Help:      "Gauge used to evaluate if an instance is elected",
	}, []string{UUIDLabel, OperatorNamespaceLabel}))

	// DynamicWatchesRegistered tracks registered dynamic watch handlers per kind to detect leaks.
	DynamicWatchesRegistered = registerGauge(prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Name:      "dynamic_watches_registered",
		Help:      "Number of registered dynamic watch handlers, by controller and watched resource kind",
	}, []string{ControllerNameLabel, HandlerKindLabel}))

	// LicensingEnterpriseEnabledGauge reports whether the operator runs with a valid Enterprise or trial license.
	LicensingEnterpriseEnabledGauge = registerGauge(prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Subsystem: licensingSubsystem,
		Name:      "enterprise_enabled",
		Help:      "Whether the operator runs with a valid Enterprise or trial license (1) or not (0)",
	}, nil))

	// LicensingExpiryTimestampGauge reports the expiry date of the operator license as a Unix timestamp in seconds.
	LicensingExpiryTimestampGauge = registerGauge(prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Subsystem: licensingSubsystem,
		Name:      "expiry_timestamp_seconds",
		Help:      "Expiry date of the operator license as Unix timestamp in seconds",
	}, []string{LicenseLevelLabel}))

	// LicensingMaxERUGauge reports the maximum allowed enterprise resource units for licensing purposes.
	LicensingMaxERUGauge = registerGauge(prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Subsystem: licensingSubsystem,
		Name:      "enterprise_resource_units_max",
		Help:      "Maximum number of enterprise resource units available",
	}, []string{LicenseLevelLabel}))

	// LicensingTotalERUGauge reports the total enterprise resource units usage for licensing purposes.
	LicensingTotalERUGauge = registerGauge(prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Subsystem: licensingSubsystem,
		Name:      "enterprise_resource_units_total",
		Help:      "Total enterprise resource units used",
	}, []string{LicenseLevelLabel}))

	// LicensingTotalMemoryGauge reports the total memory usage for licensing purposes.
	LicensingTotalMemoryGauge = registerGauge(prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Subsystem: licensingSubsystem,
		Name:      "memory_gibibytes_total",
		Help:      "Total memory used in GiB",
	}, []string{LicenseLevelLabel}))

	// LicensingESMemoryGauge reports the Elasticsearch memory usage for licensing purposes.
	LicensingESMemoryGauge = registerGauge(prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Subsystem: licensingSubsystem,
		Name:      "memory_gibibytes_elasticsearch",
		Help:      "Memory used by Elasticsearch in GiB",
	}, []string{LicenseLevelLabel}))

	// LicensingKBMemoryGauge reports the Kibana memory usage for licensing purposes.
	LicensingKBMemoryGauge = registerGauge(prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Subsystem: licensingSubsystem,
		Name:      "memory_gibibytes_kibana",
		Help:      "Memory used by Kibana in GiB",
	}, []string{LicenseLevelLabel}))

	// LicensingAPMMemoryGauge reports the APM server memory usage for licensing purposes.
	LicensingAPMMemoryGauge = registerGauge(prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Subsystem: licensingSubsystem,
		Name:      "memory_gibibytes_apm",
		Help:      "Memory used by APM server in GiB",
	}, []string{LicenseLevelLabel}))

	// LicensingEntSearchMemoryGauge reports the Enterprise Search memory usage for licensing purposes.
	LicensingEntSearchMemoryGauge = registerGauge(prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Subsystem: licensingSubsystem,
		Name:      "memory_gibibytes_enterprise_search",
		Help:      "Memory used by Enterprise Search in GiB",
	}, []string{LicenseLevelLabel}))

	// LicensingLogstashMemoryGauge reports the Logstash memory usage for licensing purposes.
	LicensingLogstashMemoryGauge = registerGauge(prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Subsystem: licensingSubsystem,
		Name:      "memory_gibibytes_logstash",
		Help:      "Memory used by Logstash in GiB",
	}, []string{LicenseLevelLabel}))

	// LicensingFleetServerMemoryGauge reports the Fleet Server memory usage for licensing purposes.
	LicensingFleetServerMemoryGauge = registerGauge(prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Subsystem: licensingSubsystem,
		Name:      "memory_gibibytes_fleet_server",
		Help:      "Memory used by Fleet Server in GiB",
	}, []string{LicenseLevelLabel}))
)

func registerGauge(gauge *prometheus.GaugeVec) *prometheus.GaugeVec {
	err := crmetrics.Registry.Register(gauge)
	if err != nil {
		existsErr := new(prometheus.AlreadyRegisteredError)
		if errors.As(err, &existsErr) {
			return existsErr.ExistingCollector.(*prometheus.GaugeVec) //nolint:forcetypeassert
		}

		panic(fmt.Errorf("failed to register gauge: %w", err))
	}

	return gauge
}
