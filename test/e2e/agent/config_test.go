// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

//go:build agent || e2e

package agent

import (
	"fmt"
	"testing"

	"github.com/ghodss/yaml"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/agent/v1alpha1"
	v1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/agent"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/beat"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/elasticsearch"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/kibana"
)

// fleetESShutdownGracePeriod is how long the Elasticsearch nodes of the Fleet tests wait for the HTTP requests in flight
// when they stop, so that the long polls of Fleet Server do not hold each node restart for the whole Pod termination
// grace period.
const fleetESShutdownGracePeriod = "10s"

// skipAgentInternalLogsValidation returns true for versions (including pre-release) where
// elastic-agent's internal log streams (logs-elastic_agent.*-default) are unreliable. In these
// versions the respective filebeat and metricbeat inputs run as OTel receivers and the OTel
// collector ES exporter v0.152.0+ treats 401 Unauthorized as a permanent error. During agent
// startup there is a ~60s window where ES has not yet reloaded the file realm after the
// credential secret is synced by kubelet, causing the initial log batches to be permanently dropped.
// See https://github.com/elastic/cloud-on-k8s/issues/9406.
// Affected versions: 8.19.16+, 9.3.5+, 9.4.2+, 9.5.0+.
func skipAgentInternalLogsValidation(v version.Version) bool {
	v = version.WithoutPre(v)
	switch {
	case v.Major == 8 && v.Minor == 19:
		return v.GTE(version.From(8, 19, 16))
	case v.Major == 9 && v.Minor == 3:
		return v.GTE(version.From(9, 3, 5))
	case v.Major == 9 && v.Minor == 4:
		return v.GTE(version.From(9, 4, 2))
	default:
		return v.GTE(version.From(9, 5, 0))
	}
}

// skipAPMServerElasticAgentMetricsValidation returns true for 8.x versions < 8.19.0 where APM
// server's CollectMonitoring emits flat dotted metric names (e.g. "fetch.es") that land in
// metrics-elastic_agent.elastic_agent-default. Because that data stream uses TSDB with synthetic
// source, querying it after those documents are ingested returns a 500 "Duplicate field 'fetch'".
// See https://github.com/elastic/apm-server/issues/13625, fixed in 8.19.0.
func skipAPMServerElasticAgentMetricsValidation(v version.Version) bool {
	v = version.WithoutPre(v)
	return v.Major == 8 && v.LT(version.From(8, 19, 0))
}

func TestSystemIntegrationConfig(t *testing.T) {
	name := "test-agent-system-int"

	esBuilder := elasticsearch.NewBuilder(name).
		WithESMasterDataNodes(3, elasticsearch.DefaultResources)

	testPodBuilder := beat.NewPodBuilder(name)

	v := version.MustParse(test.Ctx().ElasticStackVersion)

	agentBuilder := agent.NewBuilder(name).
		WithElasticsearchRefs(agent.ToOutput(esBuilder.Ref(), "default")).
		WithOpenShiftRoles(test.UseSCCRole).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.cpu", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.diskio", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.load", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.memory", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.network", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.process", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.process_summary", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.socket_summary", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.uptime", "default"))
	if !skipAgentInternalLogsValidation(v) {
		agentBuilder = agentBuilder.
			WithDefaultESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent", "default")).
			WithDefaultESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent.metricbeat", "default")).
			WithDefaultESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent.filebeat", "default"))
	}

	agentBuilder = agent.ApplyYamls(t, agentBuilder, E2EAgentSystemIntegrationConfig, E2EAgentSystemIntegrationPodTemplate).MoreResourcesForIssue4730()

	test.Sequence(nil, test.EmptySteps, esBuilder, agentBuilder, testPodBuilder).RunSequential(t)
}

func TestAgentConfigRef(t *testing.T) {
	name := "test-agent-configref"

	esBuilder := elasticsearch.NewBuilder(name).
		WithESMasterDataNodes(3, elasticsearch.DefaultResources)

	secretName := "test-agent-config"
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: test.Ctx().ManagedNamespace(0),
		},
		Data: map[string][]byte{
			"agent.yml": []byte(E2EAgentSystemIntegrationConfig),
		},
	}

	v := version.MustParse(test.Ctx().ElasticStackVersion)

	agentBuilder := agent.NewBuilder(name).
		WithConfigRef(secretName).
		WithObjects(secret).
		WithElasticsearchRefs(agent.ToOutput(esBuilder.Ref(), "default")).
		WithOpenShiftRoles(test.UseSCCRole).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.cpu", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.diskio", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.load", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.memory", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.network", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.process", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.process_summary", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.socket_summary", "default")).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.uptime", "default"))
	if !skipAgentInternalLogsValidation(v) {
		agentBuilder = agentBuilder.
			WithDefaultESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent", "default")).
			WithDefaultESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent.metricbeat", "default")).
			WithDefaultESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent.filebeat", "default"))
	}

	agentBuilder = agent.ApplyYamls(t, agentBuilder, "", E2EAgentSystemIntegrationPodTemplate).MoreResourcesForIssue4730()

	test.Sequence(nil, test.EmptySteps, esBuilder, agentBuilder).RunSequential(t)
}

func TestMultipleOutputConfig(t *testing.T) {
	name := "test-agent-multi-out"

	esBuilder1 := elasticsearch.NewBuilder(name).
		WithESMasterDataNodes(3, elasticsearch.DefaultResources)

	esBuilder2 := elasticsearch.NewBuilder(name).
		WithESMasterDataNodes(3, elasticsearch.DefaultResources)

	v := version.MustParse(test.Ctx().ElasticStackVersion)

	agentBuilder := agent.NewBuilder(name).
		WithElasticsearchRefs(
			agent.ToOutput(esBuilder1.Ref(), "default"),
			agent.ToOutput(esBuilder2.Ref(), "monitoring"),
		).
		WithOpenShiftRoles(test.UseSCCRole).
		WithESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.cpu", "default"), "default").
		WithESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.diskio", "default"), "default").
		WithESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.load", "default"), "default").
		WithESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.memory", "default"), "default").
		WithESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.network", "default"), "default").
		WithESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.process", "default"), "default").
		WithESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.process_summary", "default"), "default").
		WithESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.socket_summary", "default"), "default").
		WithESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.uptime", "default"), "default")
	if !skipAgentInternalLogsValidation(v) {
		agentBuilder = agentBuilder.
			WithESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent", "default"), "monitoring").
			WithESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent.metricbeat", "default"), "monitoring").
			WithESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent.filebeat", "default"), "monitoring")
	}

	agentBuilder = agent.ApplyYamls(t, agentBuilder, E2EAgentMultipleOutputConfig, E2EAgentSystemIntegrationPodTemplate).MoreResourcesForIssue4730()

	test.Sequence(nil, test.EmptySteps, esBuilder1, esBuilder2, agentBuilder).RunSequential(t)
}

// TestFleetModeAcrossNamespaces tests a fleet-managed Agent enrolled into a Fleet Server in another namespace. The other
// Fleet tests cover Fleet Server and the Agents in the same namespace. It also rotates the Elasticsearch HTTP CA and
// checks that Fleet Server and the Agent keep sending data, exercising the local Fleet output CA override.
func TestFleetModeAcrossNamespaces(t *testing.T) {
	name := "test-agent-fleet"

	fleetNS := test.Ctx().ManagedNamespace(1)

	esBuilder := elasticsearch.NewBuilder(name).
		WithESMasterDataNodes(3, elasticsearch.DefaultResources).
		WithHTTPShutdownGracePeriod(fleetESShutdownGracePeriod)

	kbBuilder := kibana.NewBuilder(name).
		WithElasticsearchRef(esBuilder.Ref()).
		WithNodeCount(1)

	fleetServerBuilder := agent.NewBuilder(name + "-fs").
		WithNamespace(fleetNS).
		WithRoles(agent.AgentFleetModeRoleName).
		WithOpenShiftRoles(test.UseSCCRole).
		WithDeployment().
		WithFleetMode().
		WithFleetServer().
		WithElasticsearchRefs(agent.ToOutput(esBuilder.Ref(), "default")).
		WithKibanaRef(kbBuilder.Ref()).
		WithFleetAgentDataStreamsValidation()

	kbBuilder = kbBuilder.WithConfig(fleetConfigForKibana(t, fleetServerBuilder.Agent.Spec.Version, esBuilder.Ref(), fleetServerBuilder.Ref(), true))

	agentBuilder := agent.NewBuilder(name + "-ea").
		WithRoles(agent.AgentFleetModeRoleName).
		WithOpenShiftRoles(test.UseSCCRole).
		WithFleetMode().
		WithKibanaRef(kbBuilder.Ref()).
		WithFleetServerRef(fleetServerBuilder.Ref())

	fleetServerBuilder = agent.ApplyYamls(t, fleetServerBuilder, "", E2EAgentFleetModePodTemplate)
	agentBuilder = agent.ApplyYamls(t, agentBuilder, "", E2EAgentFleetModePodTemplate)

	test.Sequence(nil, func(k *test.K8sClient) test.StepList {
		return certRotationSteps(t, k, esBuilder.Elasticsearch, fleetAgentsDataStreams(fleetServerBuilder, agentBuilder), "CA",
			esHTTPCARotationSteps(t, k, esBuilder.Elasticsearch))
	}, esBuilder, kbBuilder, fleetServerBuilder, agentBuilder).RunSequential(t)
}

func TestFleetModeAdvancedConfig(t *testing.T) {
	if version.MustParse(test.Ctx().ElasticStackVersion).LT(agentv1alpha1.FleetAdvancedConfigMinVersion) {
		t.Skipf("Skipping test %s because Fleet advanced config is not supported for stack version %s", t.Name(), test.Ctx().ElasticStackVersion)
	}

	name := "fleet-adv-cfg"
	esBuilder := elasticsearch.NewBuilder(name).
		WithESMasterDataNodes(3, elasticsearch.DefaultResources).
		WithHTTPShutdownGracePeriod(fleetESShutdownGracePeriod)

	kbBuilder := kibana.NewBuilder(name).
		WithElasticsearchRef(esBuilder.Ref()).
		WithNodeCount(1)

	fleetServerBuilder := agent.NewBuilder(name+"-fs").
		WithRoles(agent.AgentFleetModeRoleName).
		WithOpenShiftRoles(test.UseSCCRole).
		WithDeployment().
		WithFleetMode().
		WithFleetServer().
		WithElasticsearchRefs(agent.ToOutput(esBuilder.Ref(), "default")).
		WithKibanaRef(kbBuilder.Ref()).
		// Check that we have Kubernetes deployment metadata in any log index (this can only be done on the Fleet server builder which has an ES output):
		WithESValidation(agent.HasEvent("/logs-*/_search?q=_exists_:kubernetes.deployment.name"), "default")

	agentBuilder := agent.NewBuilder(name + "-ea").
		WithRoles(agent.AgentFleetModeRoleName).
		WithOpenShiftRoles(test.UseSCCRole).
		WithFleetMode().
		WithKibanaRef(kbBuilder.Ref()).
		WithFleetServerRef(fleetServerBuilder.Ref())

	kbBuilder = kbBuilder.WithConfig(fleetConfigForKibana(t, fleetServerBuilder.Agent.Spec.Version, esBuilder.Ref(), fleetServerBuilder.Ref(), true))

	fleetServerBuilder = agent.ApplyYamls(t, fleetServerBuilder, "", E2EAgentFleetModePodTemplate)
	agentBuilder = agent.ApplyYamls(t, agentBuilder, E2EAgentFleetModeAdvancedConfig, E2EAgentFleetModeHostPathPodTemplate)

	test.Sequence(nil, test.EmptySteps, esBuilder, kbBuilder, fleetServerBuilder, agentBuilder).RunSequential(t)
}

func fleetConfigForKibana(t *testing.T, agentVersion string, esRef v1.ObjectSelector, fsRef v1.ObjectSelector, tlsEnabled bool) map[string]interface{} {
	t.Helper()
	kibanaConfig := fleetPoliciesConfig(t, agentVersion, []byte(E2EFleetPolicies))
	scheme := "https"
	if !tlsEnabled {
		scheme = "http"
	}

	kibanaConfig["xpack.fleet.agents.elasticsearch.hosts"] = []string{
		fmt.Sprintf(
			"%s://%s-es-http.%s.svc:9200",
			scheme,
			esRef.Name,
			esRef.Namespace,
		),
	}

	kibanaConfig["xpack.fleet.agents.fleet_server.hosts"] = []string{
		fmt.Sprintf(
			"%s://%s-agent-http.%s.svc:8220",
			scheme,
			fsRef.Name,
			fsRef.Namespace,
		),
	}
	return kibanaConfig
}

// fleetPoliciesConfig returns the Kibana configuration declaring the Fleet policies of fleetPoliciesYAML, for Agent
// versions where they must be declared. From 8.14.2, where the Agent supports it, the policies send the first Elastic
// Agent metrics sooner than the default 60s. The policy overrides are only accepted from Kibana 8.9.0.
func fleetPoliciesConfig(t *testing.T, agentVersion string, fleetPoliciesYAML []byte) map[string]any {
	t.Helper()
	cfg := map[string]any{}

	v, err := version.Parse(agentVersion)
	if err != nil {
		t.Fatalf("Unable to parse Agent version: %v", err)
	}
	// Starting with 7.16.0 we explicitly declare policies instead of relying on the default ones.
	// This is mandatory starting with 8.0.0. See https://github.com/elastic/cloud-on-k8s/issues/5262.
	if v.LT(version.MustParse("7.16.0")) {
		return cfg
	}
	if err := yaml.Unmarshal(fleetPoliciesYAML, &cfg); err != nil {
		t.Fatalf("Unable to parse Fleet policies: %v", err)
	}
	if v.LT(version.MinFor(8, 14, 2)) {
		return cfg
	}
	policies, ok := cfg["xpack.fleet.agentPolicies"].([]any)
	if !ok {
		t.Fatalf("Unexpected Fleet policies: %v", cfg["xpack.fleet.agentPolicies"])
	}
	for _, p := range policies {
		policy, ok := p.(map[string]any)
		if !ok {
			t.Fatalf("Unexpected Fleet policy: %v", p)
		}
		overrides := settings.MustNewSingleValue("agent.monitoring.metrics_period", "10s")
		if existing, exists := policy["overrides"]; exists && existing != nil {
			existingMap, ok := existing.(map[string]any)
			if !ok {
				t.Fatalf("Unexpected Fleet policy overrides: %v", existing)
			}
			existingCfg, err := settings.NewCanonicalConfigFrom(existingMap)
			if err != nil {
				t.Fatalf("Unable to parse Fleet policy overrides: %v", err)
			}
			if err := overrides.MergeWith(existingCfg); err != nil {
				t.Fatalf("Unable to merge Fleet policy overrides: %v", err)
			}
		}
		var merged map[string]any
		if err := overrides.Unpack(&merged); err != nil {
			t.Fatalf("Unable to unpack Fleet policy overrides: %v", err)
		}
		policy["overrides"] = merged
	}
	return cfg
}
