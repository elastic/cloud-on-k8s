// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

//go:build agent || e2e

package agent

import (
	"context"
	"crypto/tls"
	"fmt"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"

	agentv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/agent/v1alpha1"
	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	agentcontroller "github.com/elastic/cloud-on-k8s/v3/pkg/controller/association/controller"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	esclient "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/client"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/agent"
	clientauth "github.com/elastic/cloud-on-k8s/v3/test/e2e/test/client-auth"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/elasticsearch"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/helper"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/kibana"
)

// TestClientAuthTransition_StandaloneAgent tests that when Elasticsearch transitions from client authentication
// required to disabled, a standalone Agent remains healthy and its client certificate secrets are cleaned up.
func TestClientAuthRequiredTransition_StandaloneAgent(t *testing.T) {
	if test.Ctx().TestLicense == "" {
		t.Skip("Skipping client authentication test: no enterprise test license configured")
	}

	v := version.MustParse(test.Ctx().ElasticStackVersion)
	name := "test-sa-mtls-trans"
	namespace := test.Ctx().ManagedNamespace(0)

	esBuilder := elasticsearch.NewBuilder(name).
		WithESMasterDataNodes(3, elasticsearch.DefaultResources).
		WithClientAuthenticationRequired().
		TolerateMutationChecksFailures()

	agentBuilder := agent.NewBuilder(name).
		WithElasticsearchRefs(agent.ToOutput(esBuilder.Ref(), "default")).
		WithOpenShiftRoles(test.UseSCCRole).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.cpu", "default"))

	if !skipAgentInternalLogsValidation(v) {
		agentBuilder = agentBuilder.
			WithDefaultESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent", "default")).
			WithDefaultESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent.filebeat", "default")).
			WithDefaultESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent.metricbeat", "default"))
	}

	agentBuilder = agent.ApplyYamls(t, agentBuilder, E2EAgentSystemIntegrationConfig, E2EAgentSystemIntegrationPodTemplate).MoreResourcesForIssue4730()

	// Wrap the ES builder with license setup.
	esWithLicense := test.LicenseTestBuilder(esBuilder)
	// 1 client certificate; elastic-agent
	esWithLicense.PostCheckSteps = func(k *test.K8sClient) test.StepList {
		return test.StepList{clientauth.CheckClientCertificatesCountStep(k, namespace, esBuilder.Elasticsearch.Name, 1)}
	}

	// Transition ES to client auth disabled.
	esMutated := esBuilder.DeepCopy().WithMutatedFrom(&esBuilder)
	esMutated.Elasticsearch.Spec.HTTP.TLS.Client.Authentication = false

	esMutatedWrapped := test.WrappedBuilder{
		BuildingThis: esMutated,
		PostMutationSteps: func(k *test.K8sClient) test.StepList {
			return test.CheckTestSteps(agentBuilder, k).
				WithSteps(test.StepList{
					clientauth.CheckClientCertificatesCountStep(k, namespace, esBuilder.Elasticsearch.Name, 0),
				})
		},
	}

	test.RunMutations(t, []test.Builder{esWithLicense, agentBuilder}, []test.Builder{esMutatedWrapped})
}

// TestClientAuthCustomCertificate_StandaloneAgent tests that a standalone Agent works with a user-provided
// client certificate when Elasticsearch requires client authentication. It then rotates the user-provided client
// certificate and the Elasticsearch HTTP CA, and checks that the Agent keeps sending data.
func TestClientAuthRequiredCustomCertificate_StandaloneAgent(t *testing.T) {
	if test.Ctx().TestLicense == "" {
		t.Skip("Skipping client authentication test: no enterprise test license configured")
	}

	v := version.MustParse(test.Ctx().ElasticStackVersion)
	name := "test-sa-mtls-custom"
	namespace := test.Ctx().ManagedNamespace(0)
	userCertSecretName := name + "-user-client-cert"

	esBuilder := elasticsearch.NewBuilder(name).
		WithESMasterDataNodes(3, elasticsearch.DefaultResources).
		WithClientAuthenticationRequired().
		TolerateMutationChecksFailures()

	agentBuilder := agent.NewBuilder(name).
		WithElasticsearchRefs(agent.ToOutputWithClientCert(
			commonv1.ObjectSelector{Name: esBuilder.Elasticsearch.Name, Namespace: esBuilder.Elasticsearch.Namespace},
			userCertSecretName, "default")).
		WithOpenShiftRoles(test.UseSCCRole).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.cpu", "default"))

	if !skipAgentInternalLogsValidation(v) {
		agentBuilder = agentBuilder.
			WithDefaultESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent", "default")).
			WithDefaultESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent.filebeat", "default")).
			WithDefaultESValidation(agent.HasWorkingDataStream(agent.LogsType, "elastic_agent.metricbeat", "default"))
	}
	agentBuilder = agent.ApplyYamls(t, agentBuilder, E2EAgentSystemIntegrationConfig, E2EAgentSystemIntegrationPodTemplate).MoreResourcesForIssue4730()

	certPEM, keyPEM := helper.GenerateSelfSignedClientCert(t, name)

	agents := []agentDataStream{
		{agent: agentBuilder, dataStream: "metrics-system.cpu-default"},
	}
	agentWrapped := test.WrappedBuilder{
		BuildingThis: agentBuilder,
		PostCheckSteps: func(k *test.K8sClient) test.StepList {
			return test.StepList{clientauth.CheckClientCertificateDataStep(k, namespace, esBuilder.Elasticsearch.Name,
				agentcontroller.AgentAssociationLabelName, agentBuilder.Agent.Name, certPEM, keyPEM)}.
				WithSteps(
					certRotationSteps(t, k, esBuilder.Elasticsearch, agents, "client certificate and CA",
						esHTTPCARotationSteps(t, k, esBuilder.Elasticsearch),
						userClientCertRotationSteps(t, k, esClientCertChecks(t.Context(), k, esBuilder.Elasticsearch),
							userCertSecretName, name, agentBuilder.Agent.Name),
					))
		},
	}

	before, after := clientauth.UserCustomCertificateSecretLifecycleSteps(namespace, userCertSecretName, certPEM, keyPEM)

	test.BeforeAfterSequence(before, after, test.LicenseTestBuilder(esBuilder), agentWrapped).RunSequential(t)
}

// TestClientAuthTransition_FleetAgent tests that when Elasticsearch transitions from client authentication
// required to disabled, a fleet-managed Agent (and its Fleet Server) remain healthy and transitive client
// certificate secrets are cleaned up.
func TestClientAuthRequiredTransition_FleetAgent(t *testing.T) {
	if test.Ctx().TestLicense == "" {
		t.Skip("Skipping client authentication test: no enterprise test license configured")
	}
	skipIfFleetServerESClientAuthNotSupported(t)

	name := "test-fa-mtls-trans"
	namespace := test.Ctx().ManagedNamespace(0)

	esBuilder := elasticsearch.NewBuilder(name).
		WithESMasterDataNodes(3, elasticsearch.DefaultResources).
		WithHTTPShutdownGracePeriod(fleetESShutdownGracePeriod).
		WithClientAuthenticationRequired().
		TolerateMutationChecksFailures()

	kbBuilder := kibana.NewBuilder(name).
		WithElasticsearchRef(esBuilder.Ref()).
		WithNodeCount(1)

	fleetServerBuilder := agent.NewBuilder(name + "-fs").
		WithRoles(agent.AgentFleetModeRoleName).
		WithOpenShiftRoles(test.UseSCCRole).
		WithDeployment().
		WithFleetMode().
		WithFleetServer().
		WithElasticsearchRefs(agent.ToOutput(esBuilder.Ref(), "default")).
		WithKibanaRef(kbBuilder.Ref()).
		WithFleetAgentDataStreamsValidation()

	kbBuilder = kbBuilder.WithConfig(fleetConfigWithOutputsForKibana(t, fleetServerBuilder.Agent.Spec.Version, esBuilder.Ref(), fleetServerBuilder.Ref()))

	agentBuilder := agent.NewBuilder(name + "-ea").
		WithRoles(agent.AgentFleetModeRoleName).
		WithOpenShiftRoles(test.UseSCCRole).
		WithFleetMode().
		WithKibanaRef(kbBuilder.Ref()).
		WithFleetServerRef(fleetServerBuilder.Ref())

	fleetServerBuilder = agent.ApplyYamls(t, fleetServerBuilder, "", E2EAgentFleetModePodTemplate)
	agentBuilder = agent.ApplyYamls(t, agentBuilder, "", E2EAgentFleetModePodTemplate)

	// Wrap the ES builder with license setup.
	esWithLicense := test.LicenseTestBuilder(esBuilder)
	// 3 client certificates; Kibana, fleet-server and elastic-agent
	esWithLicense.PostCheckSteps = func(k *test.K8sClient) test.StepList {
		return test.StepList{clientauth.CheckClientCertificatesCountStep(k, namespace, esBuilder.Elasticsearch.Name, 3)}
	}

	// Transition ES to client auth disabled.
	esMutated := esBuilder.DeepCopy().WithMutatedFrom(&esBuilder)
	esMutated.Elasticsearch.Spec.HTTP.TLS.Client.Authentication = false

	esMutatedWrapped := test.WrappedBuilder{
		BuildingThis: esMutated,
		PostMutationSteps: func(k *test.K8sClient) test.StepList {
			return test.CheckTestSteps(kbBuilder, k).
				WithSteps(test.CheckTestSteps(fleetServerBuilder, k)).
				WithSteps(test.CheckTestSteps(agentBuilder, k)).
				WithSteps(test.StepList{
					clientauth.CheckClientCertificatesCountStep(k, namespace, esBuilder.Elasticsearch.Name, 0),
				})
		},
	}

	test.RunMutations(t, []test.Builder{esWithLicense, kbBuilder, fleetServerBuilder, agentBuilder}, []test.Builder{esMutatedWrapped})
}

// TestClientAuthCustomCertificate_FleetAgent tests that a fleet-managed Agent uses the same user-provided
// client certificate as its Fleet Server when Elasticsearch requires client authentication. It then rotates the
// user-provided client certificate, and checks that Fleet Server and the Agent keep sending data.
func TestClientAuthRequiredCustomCertificate_FleetAgent(t *testing.T) {
	if test.Ctx().TestLicense == "" {
		t.Skip("Skipping client authentication test: no enterprise test license configured")
	}
	skipIfFleetServerESClientAuthNotSupported(t)

	name := "test-fa-mtls-custom"
	namespace := test.Ctx().ManagedNamespace(0)
	userCertSecretName := name + "-user-client-cert"

	esBuilder := elasticsearch.NewBuilder(name).
		WithESMasterDataNodes(3, elasticsearch.DefaultResources).
		WithHTTPShutdownGracePeriod(fleetESShutdownGracePeriod).
		WithClientAuthenticationRequired().
		TolerateMutationChecksFailures()

	kbBuilder := kibana.NewBuilder(name).
		WithElasticsearchRef(esBuilder.Ref()).
		WithNodeCount(1)

	fleetServerBuilder := agent.NewBuilder(name + "-fs").
		WithRoles(agent.AgentFleetModeRoleName).
		WithOpenShiftRoles(test.UseSCCRole).
		WithDeployment().
		WithFleetMode().
		WithFleetServer().
		WithElasticsearchRefs(agent.ToOutputWithClientCert(
			commonv1.ObjectSelector{Name: esBuilder.Elasticsearch.Name, Namespace: esBuilder.Elasticsearch.Namespace},
			userCertSecretName, "default")).
		WithKibanaRef(kbBuilder.Ref()).
		WithFleetAgentDataStreamsValidation()

	kbBuilder = kbBuilder.WithConfig(fleetConfigWithOutputsForKibana(t, fleetServerBuilder.Agent.Spec.Version, esBuilder.Ref(), fleetServerBuilder.Ref()))

	agentBuilder := agent.NewBuilder(name + "-ea").
		WithRoles(agent.AgentFleetModeRoleName).
		WithOpenShiftRoles(test.UseSCCRole).
		WithFleetMode().
		WithKibanaRef(kbBuilder.Ref()).
		WithFleetServerRef(fleetServerBuilder.Ref())

	fleetServerBuilder = agent.ApplyYamls(t, fleetServerBuilder, "", E2EAgentFleetModePodTemplate)
	agentBuilder = agent.ApplyYamls(t, agentBuilder, "", E2EAgentFleetModePodTemplate)

	certPEM, keyPEM := helper.GenerateSelfSignedClientCert(t, name)

	agents := fleetAgentsDataStreams(fleetServerBuilder, agentBuilder)
	// Wrap the agent builder to add post-check verification steps.
	agentWrapped := test.WrappedBuilder{
		BuildingThis: agentBuilder,
		PostCheckSteps: func(k *test.K8sClient) test.StepList {
			return test.StepList{
				clientauth.CheckClientCertificateDataStep(k, namespace, esBuilder.Elasticsearch.Name, agentcontroller.AgentAssociationLabelName, fleetServerBuilder.Agent.Name, certPEM, keyPEM),
				checkFleetServerAssociationStep(t.Context(), k, agentBuilder.Ref().NamespacedName(),
					"Verify fleet-managed Agent has transitive client cert configured",
					func(conf *commonv1.AssociationConf) error {
						if conf == nil || conf.TransitiveESRef == nil || !conf.TransitiveESRef.ClientCertIsConfigured() {
							return fmt.Errorf("fleet-managed Agent should have a transitive ES client cert configured")
						}
						return nil
					}),
			}.
				WithSteps(certRotationSteps(t, k, esBuilder.Elasticsearch, agents, "client certificate",
					userClientCertRotationSteps(t, k, esClientCertChecks(t.Context(), k, esBuilder.Elasticsearch),
						userCertSecretName, name, fleetServerBuilder.Agent.Name)))
		},
	}

	before, after := clientauth.UserCustomCertificateSecretLifecycleSteps(namespace, userCertSecretName, certPEM, keyPEM)

	test.BeforeAfterSequence(before, after, test.LicenseTestBuilder(esBuilder), kbBuilder, fleetServerBuilder, agentWrapped).RunSequential(t)
}

// TestClientAuthRequiredCustomCertificate_FleetServerToAgent tests that a fleet-managed Agent uses a user-provided
// client certificate when connecting to a Fleet Server that has client authentication enabled, and that the Fleet
// Server accepts a client certificate issued by a CA of spec.http.tls.client.certificateAuthorities. It then rotates
// the Fleet Server HTTP CA, the user-provided client certificate and the client CAs, and checks that the Fleet Server
// uses the rotated certificates and that the Pods are restarted only for versions without certificate hot-reload.
func TestClientAuthRequiredCustomCertificate_FleetServerToAgent(t *testing.T) {
	if test.Ctx().TestLicense == "" {
		t.Skip("Skipping client authentication test: no enterprise test license configured")
	}
	skipIfFleetServerClientAuthNotSupported(t)

	name := "test-fs-mtls-custom"
	namespace := test.Ctx().ManagedNamespace(0)
	userCertSecretName := name + "-user-client-cert"
	caConfigMapName := name + "-client-ca"

	esBuilder := elasticsearch.NewBuilder(name).
		WithESMasterDataNodes(3, elasticsearch.DefaultResources).
		WithHTTPShutdownGracePeriod(fleetESShutdownGracePeriod)

	kbBuilder := kibana.NewBuilder(name).
		WithElasticsearchRef(esBuilder.Ref()).
		WithNodeCount(1)

	fleetServerBuilder := agent.NewBuilder(name + "-fs").
		WithRoles(agent.AgentFleetModeRoleName).
		WithOpenShiftRoles(test.UseSCCRole).
		WithDeployment().
		WithFleetMode().
		WithFleetServer().
		WithClientAuthenticationRequired().
		WithElasticsearchRefs(agent.ToOutput(esBuilder.Ref(), "default")).
		WithKibanaRef(kbBuilder.Ref()).
		WithFleetAgentDataStreamsValidation()
	fleetServerBuilder.Agent.Spec.HTTP.TLS.Client.CertificateAuthorities = commonv1.ConfigMapRef{ConfigMapName: caConfigMapName}

	kbBuilder = kbBuilder.WithConfig(fleetConfigWithOutputsForKibanaAndPolicies(
		// don't include Kubernetes policy here, see https://github.com/elastic/cloud-on-k8s/issues/9485
		t, fleetServerBuilder.Agent.Spec.Version, esBuilder.Ref(), fleetServerBuilder.Ref(), []byte(E2EFleetPoliciesWithSystemOnly),
	))

	agentBuilder := agent.NewBuilder(name+"-ea").
		WithRoles(agent.AgentFleetModeRoleName).
		WithOpenShiftRoles(test.UseSCCRole).
		WithFleetMode().
		WithKibanaRef(kbBuilder.Ref()).
		WithFleetServerRefWithClientCert(fleetServerBuilder.Ref(), userCertSecretName)

	fleetServerBuilder = agent.ApplyYamls(t, fleetServerBuilder, "", E2EAgentFleetModePodTemplate)
	agentBuilder = agent.ApplyYamls(t, agentBuilder, "", E2EAgentFleetModePodTemplate)

	certPEM, keyPEM := helper.GenerateSelfSignedClientCert(t, name)

	// A client CA, and a client certificate issued by it.
	caPEM, ca, caKey := helper.GenerateCA(t, name+"-client-ca")
	caClientCertPEM, caClientKeyPEM := helper.GenerateClientCertSignedBy(t, name+"-client", ca, caKey)

	fleetServerNSN := fleetServerBuilder.Ref().NamespacedName()

	// Wrap the agent builder to verify the custom cert is used in the fleet-server trust bundle, then rotate the Fleet
	// Server HTTP CA, the user-provided client certificate and the client CAs.
	agentWrapped := test.WrappedBuilder{
		BuildingThis: agentBuilder,
		PostCheckSteps: func(k *test.K8sClient) test.StepList {
			return test.StepList{
				clientauth.CheckClientCertificateDataStep(k, namespace, fleetServerBuilder.Agent.Name,
					agentcontroller.AgentAssociationLabelName, agentBuilder.Agent.Name, certPEM, keyPEM),
				{
					Name: "Verify Fleet Server accepts a client certificate issued by a client CA",
					Test: test.Eventually(func() error {
						clientCert, err := tls.X509KeyPair(caClientCertPEM, caClientKeyPEM)
						if err != nil {
							return err
						}
						return agent.CheckFleetServerStatus(t.Context(), k, fleetServerNSN, &clientCert)
					}),
				},
				checkFleetServerAssociationStep(t.Context(), k, agentBuilder.Ref().NamespacedName(),
					"Verify fleet-managed Agent has fleet-server client cert configured",
					func(conf *commonv1.AssociationConf) error {
						if conf == nil || !conf.ClientCertIsConfigured() {
							return fmt.Errorf("fleet-managed Agent should have a fleet-server client cert configured")
						}
						return nil
					}),
			}.WithSteps(
				fleetServerCertRotationSteps(t, k, kbBuilder.Kibana, esBuilder.Ref().NamespacedName(), fleetServerBuilder, agentBuilder, "certificates",
					fleetServerHTTPCARotationSteps(t, k, fleetServerNSN),
					userClientCertRotationSteps(t, k, fleetServerClientCertChecks(t.Context(), k, fleetServerNSN),
						userCertSecretName, name, agentBuilder.Agent.Name),
					fleetServerClientCARotationSteps(t, k, fleetServerNSN, caConfigMapName, name,
						caClientCertPEM, caClientKeyPEM),
				),
			)
		},
	}

	createUserCertSecret, deleteUserCertSecret := clientauth.UserCustomCertificateSecretLifecycleSteps(namespace, userCertSecretName, certPEM, keyPEM)
	createCAConfigMap, deleteCAConfigMap := clientauth.ClientCAConfigMapLifecycleSteps(t, namespace, caConfigMapName, caPEM)
	before := func(k *test.K8sClient) test.StepList {
		return createUserCertSecret(k).WithSteps(createCAConfigMap(k))
	}
	after := func(k *test.K8sClient) test.StepList {
		return deleteUserCertSecret(k).WithSteps(deleteCAConfigMap(k))
	}

	test.BeforeAfterSequence(before, after, test.LicenseTestBuilder(esBuilder), kbBuilder, fleetServerBuilder, agentWrapped).RunSequential(t)
}

// TestClientAuthRequired_FleetServerToAgent tests that a fleet-managed Agent works with auto-generated
// client certificates when connecting to a Fleet Server that has client authentication enabled.
func TestClientAuthRequired_FleetServerToAgent(t *testing.T) {
	if test.Ctx().TestLicense == "" {
		t.Skip("Skipping client authentication test: no enterprise test license configured")
	}
	skipIfFleetServerClientAuthNotSupported(t)

	name := "test-fs-mtls-auto"
	namespace := test.Ctx().ManagedNamespace(0)

	esBuilder := elasticsearch.NewBuilder(name).
		WithESMasterDataNodes(3, elasticsearch.DefaultResources).
		WithHTTPShutdownGracePeriod(fleetESShutdownGracePeriod)

	kbBuilder := kibana.NewBuilder(name).
		WithElasticsearchRef(esBuilder.Ref()).
		WithNodeCount(1)

	fleetServerBuilder := agent.NewBuilder(name + "-fs").
		WithRoles(agent.AgentFleetModeRoleName).
		WithOpenShiftRoles(test.UseSCCRole).
		WithDeployment().
		WithFleetMode().
		WithFleetServer().
		WithClientAuthenticationRequired().
		WithElasticsearchRefs(agent.ToOutput(esBuilder.Ref(), "default")).
		WithKibanaRef(kbBuilder.Ref()).
		WithFleetAgentDataStreamsValidation()

	kbBuilder = kbBuilder.WithConfig(fleetConfigWithOutputsForKibanaAndPolicies(
		// don't include Kubernetes policy here, see https://github.com/elastic/cloud-on-k8s/issues/9485
		t, fleetServerBuilder.Agent.Spec.Version, esBuilder.Ref(), fleetServerBuilder.Ref(), []byte(E2EFleetPoliciesWithSystemOnly),
	))

	agentBuilder := agent.NewBuilder(name + "-ea").
		WithRoles(agent.AgentFleetModeRoleName).
		WithOpenShiftRoles(test.UseSCCRole).
		WithFleetMode().
		WithKibanaRef(kbBuilder.Ref()).
		WithFleetServerRef(fleetServerBuilder.Ref())

	// Use emptyDir for Fleet Server state to prevent stale fleet.enc from persisting across
	// rolling updates on the same node. When mTLS is disabled the trust-bundle volume is removed,
	// but the hostPath-backed fleet.enc still references the (now unmounted) CA path, causing
	// Fleet Server to crash on startup. Until fixed upstream, use emptyDir as a workaround.
	// See: https://github.com/elastic/cloud-on-k8s/issues/9443
	fleetServerBuilder = agent.ApplyYamls(t, fleetServerBuilder, "", E2EAgentFleetModePodTemplate).
		WithEmptyDirDataVolume()
	agentBuilder = agent.ApplyYamls(t, agentBuilder, "", E2EAgentFleetModePodTemplate)

	// Wrap the ES builder with license setup.
	esWithLicense := test.LicenseTestBuilder(esBuilder)

	// Wrap the agent builder to verify auto-generated client cert is configured.
	agentWrapped := test.WrappedBuilder{
		BuildingThis: agentBuilder,
		PostCheckSteps: func(k *test.K8sClient) test.StepList {
			return test.StepList{
				// Verify 1 client certificate exists (from the elastic-agent connecting to fleet-server)
				clientauth.CheckClientCertificatesCountStep(k, namespace, fleetServerBuilder.Agent.Name, 1),
				checkFleetServerAssociationStep(t.Context(), k, agentBuilder.Ref().NamespacedName(),
					"Verify fleet-managed Agent has auto-generated fleet-server client cert configured",
					func(conf *commonv1.AssociationConf) error {
						if conf == nil || !conf.ClientCertIsConfigured() {
							return fmt.Errorf("fleet-managed Agent should have an auto-generated fleet-server client cert configured")
						}
						return nil
					}),
			}
		},
	}

	fsMutated := fleetServerBuilder.DeepCopy().WithMutatedFrom(&fleetServerBuilder)
	fsMutated.Agent.Spec.HTTP.TLS.Client.Authentication = false

	agentRestartChecker := test.NewPodRestartChecker("Agent", test.AgentPodListOptions(agentBuilder.Agent.Namespace, agentBuilder.Agent.Name)...)

	fsMutatedWrapped := test.WrappedBuilder{
		BuildingThis: fsMutated,
		PreMutationSteps: func(k *test.K8sClient) test.StepList {
			return agentRestartChecker.RecordUIDs(k)
		},
		PostMutationSteps: func(k *test.K8sClient) test.StepList {
			return agentRestartChecker.WaitForRestart(k).
				WithSteps(agentBuilder.CheckFleetServerConnected(k)).WithStep(
				clientauth.CheckClientCertificatesCountStep(k, namespace, fleetServerBuilder.Agent.Name, 0),
			)
		},
	}

	test.RunMutations(t, []test.Builder{esWithLicense, kbBuilder, fleetServerBuilder, agentWrapped}, []test.Builder{fsMutatedWrapped})
}

// checkFleetServerAssociationStep returns a step checking the Fleet Server association conf of the given Agent.
func checkFleetServerAssociationStep(ctx context.Context, k *test.K8sClient, agentNSN types.NamespacedName, name string, check func(*commonv1.AssociationConf) error) test.Step {
	return test.Step{
		Name: name,
		Test: test.Eventually(func() error {
			var ag agentv1alpha1.Agent
			if err := k.Client.Get(ctx, agentNSN, &ag); err != nil {
				return err
			}
			for _, assoc := range ag.GetAssociations() {
				if assoc.AssociationType() != commonv1.FleetServerAssociationType {
					continue
				}
				conf, err := assoc.AssociationConf()
				if err != nil {
					return err
				}
				return check(conf)
			}
			return fmt.Errorf("fleet-managed Agent has no Fleet Server association")
		}),
	}
}

// fleetConfigWithOutputsForKibana is a convenience wrapper around fleetConfigWithOutputsForKibanaAndPolicies
// that uses E2EFleetPolicies as the fleet policies configuration.
func fleetConfigWithOutputsForKibana(t *testing.T, agentVersion string, esRef commonv1.ObjectSelector, fsRef commonv1.ObjectSelector) map[string]interface{} {
	return fleetConfigWithOutputsForKibanaAndPolicies(t, agentVersion, esRef, fsRef, []byte(E2EFleetPolicies))
}

// fleetConfigWithOutputsForKibanaAndPolicies builds a Kibana config that uses xpack.fleet.outputs instead of
// xpack.fleet.agents.elasticsearch.hosts. The two cannot coexist. Defining outputs explicitly is
// necessary for mTLS tests so the Kibana controller can inject ssl.certificate and ssl.key into
// the fleet output via injectFleetOutputClientCerts. The caller supplies the fleet policies YAML to
// embed, allowing tests to override E2EFleetPolicies with a custom policy set.
func fleetConfigWithOutputsForKibanaAndPolicies(
	t *testing.T,
	agentVersion string,
	esRef commonv1.ObjectSelector,
	fsRef commonv1.ObjectSelector,
	fleetPoliciesYAML []byte,
) map[string]interface{} {
	t.Helper()
	cfg := fleetPoliciesConfig(t, agentVersion, fleetPoliciesYAML)

	esURL := fmt.Sprintf("https://%s-es-http.%s.svc:9200", esRef.Name, esRef.Namespace)

	cfg["xpack.fleet.outputs"] = []map[string]interface{}{
		{
			"id":                    "eck-fleet-agent-output-elasticsearch",
			"is_default":            true,
			"is_default_monitoring": true,
			"name":                  "eck-elasticsearch",
			"type":                  "elasticsearch",
			"hosts":                 []string{esURL},
		},
	}

	cfg["xpack.fleet.agents.fleet_server.hosts"] = []string{
		fmt.Sprintf("https://%s-agent-http.%s.svc:8220", fsRef.Name, fsRef.Namespace),
	}

	return cfg
}

// skipIfFleetServerESClientAuthNotSupported skips the test if the current stack version does not
// support Fleet Server presenting client certificates to Elasticsearch (requires 8.13.0+).
func skipIfFleetServerESClientAuthNotSupported(t *testing.T) {
	t.Helper()
	v, err := version.Parse(test.Ctx().ElasticStackVersion)
	if err != nil {
		t.Fatalf("failed to parse stack version %q: %v", test.Ctx().ElasticStackVersion, err)
	}
	if v.LT(agentv1alpha1.FleetServerESClientAuthMinVersion) {
		t.Skipf("skipping Fleet Server ES mTLS test: requires Elastic Agent 8.13.0+, got %s", v)
	}
}

// skipIfFleetServerClientAuthNotSupported skips the test if the current stack version does not
// support Fleet Server client certificate authentication (requires 8.19.19+, 9.3.8+, 9.4.4+, or 9.5.0+).
func skipIfFleetServerClientAuthNotSupported(t *testing.T) {
	t.Helper()
	v, err := version.Parse(test.Ctx().ElasticStackVersion)
	if err != nil {
		t.Fatalf("failed to parse stack version %q: %v", test.Ctx().ElasticStackVersion, err)
	}
	if !agentv1alpha1.FleetServerClientAuthSupported(v) {
		t.Skipf("skipping Fleet Server client authentication test: requires 8.19.19+, 9.3.8+, 9.4.4+, or 9.5.0+, got %s", v)
	}
}

// TestPKIAuthenticationModeTransition_StandaloneAgent verifies the PKI authentication mode lifecycle for a
// standalone Elastic Agent: the Agent ships data to Elasticsearch with its client certificate only, and switching
// it back to credentials cleans up the eck_managed_pki_ role mapping. Fleet-managed Agents do not support PKI.
func TestPKIAuthenticationModeTransition_StandaloneAgent(t *testing.T) {
	clientauth.SkipIfPKINotSupported(t)

	name := "test-sa-pki-trans"
	esBuilder := clientauth.NewPKIElasticsearchBuilder(name)

	agentBuilder := agent.NewBuilder(name).
		WithElasticsearchRefs(agent.ToOutput(esBuilder.Ref(), "default")).
		WithOpenShiftRoles(test.UseSCCRole).
		WithDefaultESValidation(agent.HasWorkingDataStream(agent.MetricsType, "system.cpu", "default"))
	agentBuilder = agent.ApplyYamls(t, agentBuilder, E2EAgentSystemIntegrationConfig, E2EAgentSystemIntegrationPodTemplate).MoreResourcesForIssue4730()
	agentBuilder.Agent.Spec.ElasticsearchRefs[0].AuthenticationMode = commonv1.AuthenticationModePKI

	agentMutated := agentBuilder.DeepCopy().WithMutatedFrom(&agentBuilder)
	agentMutated.Agent.Spec.ElasticsearchRefs[0].AuthenticationMode = commonv1.AuthenticationModeCredentials
	agentMutatedWrapped := clientauth.WithNewDataCheck(t.Context(), esBuilder.Ref().NamespacedName(), agentMutated,
		test.NewPodRestartChecker("Agent", test.AgentPodListOptions(agentBuilder.Agent.Namespace, agentBuilder.Agent.Name)...),
		func(since time.Time) func(esclient.Client) error {
			return agent.HasEvent(fmt.Sprintf("/metrics-system.cpu-default/_search?q=%s", elasticsearch.TimestampSinceQuery(since)))
		})

	clientauth.RunPKIAuthenticationModeTransition(t, esBuilder, agentBuilder, agentMutatedWrapped)
}
