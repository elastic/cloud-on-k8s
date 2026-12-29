// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

//go:build agent || e2e

package agent

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	k8sclient "sigs.k8s.io/controller-runtime/pkg/client"

	agentv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/agent/v1alpha1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	kbv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1"
	agentctl "github.com/elastic/cloud-on-k8s/v3/pkg/controller/agent"
	agentcontroller "github.com/elastic/cloud-on-k8s/v3/pkg/controller/association/controller"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/name"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	esclient "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/client"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/agent"
	clientauth "github.com/elastic/cloud-on-k8s/v3/test/e2e/test/client-auth"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/elasticsearch"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/helper"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test/kibana"
)

// agentDataStream is an Agent and a data stream that only this Agent writes to.
type agentDataStream struct {
	agent      agent.Builder
	dataStream string
}

// fleetAgentsDataStreams returns the data streams reported exclusively by fleetServer and fleetManagedAgent.
func fleetAgentsDataStreams(fleetServer, fleetManagedAgent agent.Builder) []agentDataStream {
	return []agentDataStream{
		// only Fleet Server reports Fleet Server metrics, and only the Agent policy has the system integration
		{agent: fleetServer, dataStream: "metrics-elastic_agent.fleet_server-default"},
		{agent: fleetManagedAgent, dataStream: "metrics-system.cpu-default"},
	}
}

// agentPodsRestartOnCertRotation returns true when the Agent Pods are expected to be restarted on a certificate
// rotation, which is the case for versions that do not reload certificates from disk.
func agentPodsRestartOnCertRotation() bool {
	return version.MustParse(test.Ctx().ElasticStackVersion).LT(agentv1alpha1.CertHotReloadMinVersion)
}

// deleteHTTPCASecretStep returns a step deleting the internal HTTP CA Secret of server to trigger CA rotation.
func deleteHTTPCASecretStep(ctx context.Context, k *test.K8sClient, serverName string, namer name.Namer, server types.NamespacedName) test.Step {
	return test.Step{
		Name: fmt.Sprintf("Rotate the %s HTTP CA", serverName),
		Test: test.Eventually(func() error {
			caSecret := corev1.Secret{ObjectMeta: metav1.ObjectMeta{
				Namespace: server.Namespace,
				Name:      certificates.CAInternalSecretName(namer, server.Name, certificates.HTTPCAType),
			}}
			if err := k.Client.Delete(ctx, &caSecret); err != nil && !apierrors.IsNotFound(err) {
				return err
			}
			return nil
		}),
	}
}

// esHTTPCARotationSteps rotates the HTTP CA of Elasticsearch, and waits for Elasticsearch to serve a certificate issued
// by the new CA.
func esHTTPCARotationSteps(t *testing.T, k *test.K8sClient, es esv1.Elasticsearch) certRotation {
	t.Helper()
	ctx := t.Context()
	var oldCA *certificates.CA

	return certRotation{
		rotate: test.StepList{
			{
				Name: "Record the Elasticsearch HTTP CA before the CA rotation",
				Test: test.Eventually(func() error {
					var err error
					oldCA, err = k.GetCA(es.Namespace, es.Name, certificates.HTTPCAType)
					return err
				}),
			},
			deleteHTTPCASecretStep(ctx, k, "Elasticsearch", esv1.ESNamer, k8s.ExtractNamespacedName(&es)),
			{
				Name: "Elasticsearch HTTP certificate should be issued by the new CA",
				Test: test.Eventually(func() error {
					newCA, err := k.GetCA(es.Namespace, es.Name, certificates.HTTPCAType)
					if err != nil {
						return err
					}
					if newCA.Cert.Equal(oldCA.Cert) {
						return errors.New("the Elasticsearch HTTP CA was not rotated yet")
					}
					// The public certs Secret is reconciled after the internal certs Secret, so checking it confirms
					// both the Secret mounted by Elasticsearch and the one read by HTTP checks hold the reissued cert.
					certs, err := k.GetHTTPCerts(esv1.ESNamer, es.Namespace, es.Name)
					if err != nil {
						return err
					}
					if len(certs) == 0 || certs[0].CheckSignatureFrom(newCA.Cert) != nil {
						return errors.New("the Elasticsearch HTTP certificate was not reissued by the new CA yet")
					}
					return nil
				}),
			},
		},
		rotated: test.StepList{
			{
				Name: "Elasticsearch should serve a certificate issued by the new CA",
				Test: test.Eventually(func() error {
					newCA, err := k.GetCA(es.Namespace, es.Name, certificates.HTTPCAType)
					if err != nil {
						return err
					}
					return elasticsearch.CheckHTTPConnectivityWithCA(es, k, []*x509.Certificate{newCA.Cert})
				}),
			},
		},
	}
}

// certRotation holds the steps rotating a certificate used between a server and the Agents.
type certRotation struct {
	// rotate rotates the certificate, and returns once the rotated certificate is in the Secrets mounted by the server.
	rotate test.StepList
	// rotated checks that the server uses the rotated certificate.
	rotated test.StepList
}

// combineCertRotations merges multiple rotations so all rotate steps run before all rotated checks.
func combineCertRotations(rotations ...certRotation) certRotation {
	var combined certRotation
	for _, r := range rotations {
		combined.rotate = combined.rotate.WithSteps(r.rotate)
		combined.rotated = combined.rotated.WithSteps(r.rotated)
	}
	return combined
}

// certRotationSteps rotates certificates used by the Agents to connect to Elasticsearch, and checks that they keep
// sending data. The Elasticsearch Pods are replaced after the rotation, so the Agents must open new connections.
func certRotationSteps(t *testing.T, k *test.K8sClient, es esv1.Elasticsearch, agents []agentDataStream, certName string, rotations ...certRotation) test.StepList {
	t.Helper()
	ctx := t.Context()
	rotation := combineCertRotations(rotations...)

	agentPods := make([]*test.PodRestartChecker, 0, len(agents))
	steps := test.StepList{}
	for _, a := range agents {
		pods := test.NewPodRestartChecker("Agent "+a.agent.Agent.Name, test.AgentPodListOptions(a.agent.Agent.Namespace, a.agent.Agent.Name)...)
		agentPods = append(agentPods, pods)
		steps = steps.WithSteps(pods.RecordUIDs(k))
	}

	steps = steps.
		WithSteps(rotation.rotate).
		WithSteps(replacePodsSteps(ctx, k, "Elasticsearch", test.ESPodListOptions(es.Namespace, es.Name)...)).
		WithSteps(rotation.rotated)
	for _, a := range agents {
		steps = steps.WithSteps(elasticsearch.CheckNewDataSteps(ctx, k, k8s.ExtractNamespacedName(&es),
			func(since time.Time) func(esclient.Client) error {
				return agent.HasEvent(fmt.Sprintf("/%s/_search?q=%s", a.dataStream, elasticsearch.TimestampSinceQuery(since)))
			}))
	}
	for i, pods := range agentPods {
		steps = steps.WithSteps(podsRestartSteps(ctx, k, pods, "Agent "+agents[i].agent.Agent.Name, certName, agentPodsRestartOnCertRotation))
	}
	return steps
}

// podsRestartSteps returns the steps checking that the Pods recorded by pods were restarted by the rotation of certName
// if restartExpected returns true, and not restarted otherwise. They must run once the rotated certificate is in use,
// which takes longer than ECK rolling the Pods on a configHash change.
func podsRestartSteps(ctx context.Context, k *test.K8sClient, pods *test.PodRestartChecker, podsName, certName string, restartExpected func() bool) test.StepList {
	return test.StepList{
		podsNotRestartedStep(ctx, k, pods, podsName, certName, restartExpected),
		podsRestartedStep(ctx, k, pods, podsName, certName, restartExpected),
	}
}

// podsNotRestartedStep returns a step checking that the Pods recorded by pods were not restarted by the rotation of
// certName, skipped if restartExpected returns true.
func podsNotRestartedStep(ctx context.Context, k *test.K8sClient, pods *test.PodRestartChecker, podsName, certName string, restartExpected func() bool) test.Step {
	return test.Step{
		Name: fmt.Sprintf("%s Pods should not be restarted by the %s rotation", podsName, certName),
		Test: func(t *testing.T) {
			t.Helper()
			require.NoError(t, pods.CheckNotRestarted(ctx, k))
		},
		Skip: restartExpected,
	}
}

// podsRestartedStep returns a step waiting for the Pods recorded by pods to be restarted by the rotation of certName,
// skipped unless restartExpected returns true.
func podsRestartedStep(ctx context.Context, k *test.K8sClient, pods *test.PodRestartChecker, podsName, certName string, restartExpected func() bool) test.Step {
	return test.Step{
		Name: fmt.Sprintf("%s Pods should be restarted by the %s rotation", podsName, certName),
		Test: test.Eventually(func() error {
			return pods.CheckRestarted(ctx, k)
		}),
		Skip: func() bool { return !restartExpected() },
	}
}

// replacePodsSteps returns the steps deleting the Pods matching opts, to close the connections opened to them, and
// waiting for all of them to be replaced.
func replacePodsSteps(ctx context.Context, k *test.K8sClient, podsName string, opts ...k8sclient.ListOption) test.StepList {
	pods := test.NewPodRestartChecker(podsName, opts...)
	return pods.RecordUIDs(k).
		WithStep(pods.DeleteRecordedPods(ctx, k)).
		WithSteps(pods.WaitForRestart(k))
}

// fleetServerCertRotationSteps rotates certificates used between a Fleet Server and a fleet-managed Agent, and checks
// that the Agent checks in with the rotated certificates. The Pods are expected to restart only for versions that do
// not reload certificates from disk.
func fleetServerCertRotationSteps(t *testing.T, k *test.K8sClient, kb kbv1.Kibana, es types.NamespacedName, fleetServer, fleetManagedAgent agent.Builder, certName string, rotations ...certRotation) test.StepList {
	t.Helper()
	ctx := t.Context()
	fleetServerPodListOptions := test.AgentPodListOptions(fleetServer.Agent.Namespace, fleetServer.Agent.Name)
	fleetServerPods := test.NewPodRestartChecker("Fleet Server", fleetServerPodListOptions...)
	agentPods := test.NewPodRestartChecker("Agent", test.AgentPodListOptions(fleetManagedAgent.Agent.Namespace, fleetManagedAgent.Agent.Name)...)
	deploymentNSN := types.NamespacedName{Namespace: fleetServer.Agent.Namespace, Name: agentctl.Name(fleetServer.Agent.Name)}
	var podTemplate corev1.PodTemplateSpec
	podTemplateUnchangedStep := func(when string) test.Step {
		return test.Step{
			Name: fmt.Sprintf("Fleet Server Pod template should not be updated by the %s rotation %s", certName, when),
			Test: func(t *testing.T) {
				t.Helper()
				var deployment appsv1.Deployment
				require.NoError(t, k.Client.Get(ctx, deploymentNSN, &deployment))
				require.True(t, apiequality.Semantic.DeepEqual(podTemplate, deployment.Spec.Template), "the Fleet Server Pod template was updated")
			},
			Skip: agentPodsRestartOnCertRotation,
		}
	}

	rotation := combineCertRotations(rotations...)
	return fleetServerPods.RecordUIDs(k).
		WithSteps(agentPods.RecordUIDs(k)).
		WithStep(test.Step{
			Name: "Record the Fleet Server Pod template before the rotation",
			Test: test.Eventually(func() error {
				var deployment appsv1.Deployment
				if err := k.Client.Get(ctx, deploymentNSN, &deployment); err != nil {
					return err
				}
				podTemplate = deployment.Spec.Template
				return nil
			}),
		}).
		WithSteps(rotation.rotate).
		WithSteps(rotation.rotated).
		WithSteps(podsRestartSteps(ctx, k, fleetServerPods, "Fleet Server", certName, agentPodsRestartOnCertRotation)).
		// The Pods replaced below would hide a rollout: check the Pod template before and after.
		WithStep(podTemplateUnchangedStep("before the Pods are replaced")).
		WithStep(podsRestartedStep(ctx, k, agentPods, "Agent", certName, agentPodsRestartOnCertRotation)).
		// Wait for the intermediate rollout Pods to be gone, so replacePodsSteps records only the desired replicas.
		WithStep(test.Step{
			Name: "Fleet Server Deployment rollout should be complete before replacing Pods",
			Test: test.Eventually(func() error {
				var deployment appsv1.Deployment
				if err := k.Client.Get(ctx, deploymentNSN, &deployment); err != nil {
					return err
				}
				replicas := int32(1)
				if deployment.Spec.Replicas != nil {
					replicas = *deployment.Spec.Replicas
				}
				if deployment.Status.ObservedGeneration != deployment.Generation ||
					deployment.Status.Replicas != replicas ||
					deployment.Status.UpdatedReplicas != replicas ||
					deployment.Status.ReadyReplicas != replicas {
					return fmt.Errorf("deployment %s rollout not complete: gen=%d/%d replicas=%d updated=%d ready=%d desired=%d",
						deploymentNSN, deployment.Status.ObservedGeneration, deployment.Generation,
						deployment.Status.Replicas, deployment.Status.UpdatedReplicas, deployment.Status.ReadyReplicas, replicas)
				}
				pods, err := k.GetPods(fleetServerPodListOptions...)
				if err != nil {
					return err
				}
				if len(pods) != int(replicas) {
					return fmt.Errorf("expected %d Fleet Server pods, got %d", replicas, len(pods))
				}
				return nil
			}),
			Skip: func() bool { return !agentPodsRestartOnCertRotation() },
		}).
		// A check-in on a connection opened before the rotation would not prove the Agent uses the rotated certificates:
		// replace the Fleet Server Pods so that it has to open a new one.
		WithSteps(replacePodsSteps(ctx, k, "Fleet Server", fleetServerPodListOptions...)).
		WithSteps(agentCheckedInSteps(ctx, k, kb, es, fleetManagedAgent.Agent, certName)).
		WithStep(podTemplateUnchangedStep("after the Agent checked in")).
		WithStep(podsNotRestartedStep(ctx, k, agentPods, "Agent", certName, agentPodsRestartOnCertRotation))
}

// agentCheckedInSteps returns the steps recording the current time, and waiting for Fleet to record a check-in of a
// Pod of the fleet-managed Agent after that time. Fleet records it when the check-in request starts, unlike the Agent
// status, which waits for the long poll to return.
func agentCheckedInSteps(ctx context.Context, k *test.K8sClient, kb kbv1.Kibana, es types.NamespacedName, fleetManagedAgent agentv1alpha1.Agent, certName string) test.StepList {
	var since time.Time
	return test.StepList{
		{
			Name: "Record the time after which an Agent check-in is expected",
			Test: func(t *testing.T) {
				t.Helper()
				since = time.Now()
			},
		},
		{
			Name: fmt.Sprintf("Agent should check in to Fleet Server after the %s rotation", certName),
			Test: test.Eventually(func() error {
				password, err := k.GetElasticPassword(es)
				if err != nil {
					return err
				}
				pods, err := k.GetPods(test.AgentPodListOptions(fleetManagedAgent.Namespace, fleetManagedAgent.Name)...)
				if err != nil {
					return err
				}
				return test.OnAnyPod(pods, func(p corev1.Pod) error {
					// the status command exits 1 when the Agent is not healthy, but still prints the Agent ID
					stdout, stderr, execErr := k.ExecInContainer(k8s.ExtractNamespacedName(&p), agentctl.ContainerName,
						[]string{"elastic-agent", "status", "--output=json"})
					var status struct {
						Info struct {
							ID string `json:"id"`
						} `json:"info"`
					}
					if err := json.Unmarshal([]byte(stdout), &status); err != nil || status.Info.ID == "" {
						return fmt.Errorf("cannot get the Agent ID, err:%w,stdout:\n%s\nstderr:\n%s", errors.Join(execErr, err), stdout, stderr)
					}
					body, _, err := kibana.DoRequest(k, kb, password, http.MethodGet, "/api/fleet/agents/"+url.PathEscape(status.Info.ID), nil, nil)
					if err != nil {
						return err
					}
					var fleetAgent struct {
						Item struct {
							LastCheckin time.Time `json:"last_checkin"`
						} `json:"item"`
					}
					if err := json.Unmarshal(body, &fleetAgent); err != nil {
						return err
					}
					if !fleetAgent.Item.LastCheckin.After(since) {
						return fmt.Errorf("agent %s last checked in at %s, not after %s", status.Info.ID, fleetAgent.Item.LastCheckin, since)
					}
					return nil
				})
			}),
		},
	}
}

// fleetServerHTTPCARotationSteps rotates the HTTP CA of the Fleet Server, and waits for the Fleet Server to serve a
// certificate issued by the new CA.
func fleetServerHTTPCARotationSteps(t *testing.T, k *test.K8sClient, fleetServer types.NamespacedName) certRotation {
	t.Helper()
	ctx := t.Context()
	var prevCertsPEM []byte

	return certRotation{rotate: test.StepList{
		{
			Name: "Record the Fleet Server HTTP certificates before the CA rotation",
			Test: test.Eventually(func() error {
				var err error
				prevCertsPEM, err = k.GetHTTPCertsBytes(agentctl.Namer, fleetServer.Namespace, fleetServer.Name)
				return err
			}),
		},
		deleteHTTPCASecretStep(ctx, k, "Fleet Server", agentctl.Namer, fleetServer),
		{
			Name: "Fleet Server HTTP certificate should be reissued by the new CA",
			Test: test.Eventually(func() error {
				certsPEM, err := k.GetHTTPCertsBytes(agentctl.Namer, fleetServer.Namespace, fleetServer.Name)
				if err != nil {
					return err
				}
				if bytes.Equal(certsPEM, prevCertsPEM) {
					return errors.New("the Fleet Server HTTP certificate was not reissued yet")
				}
				return nil
			}),
		},
	}, rotated: test.StepList{
		{
			Name: "Fleet Server should serve a certificate issued by the new CA",
			Test: test.Eventually(func() error {
				clientCert, err := certificates.LoadOperatorClientCertIfExists(ctx, k.Client, agentctl.Namer, fleetServer.Namespace, fleetServer.Name)
				if err != nil {
					return err
				}
				// trusts the new CA only
				return agent.CheckFleetServerStatus(ctx, k, fleetServer, clientCert)
			}),
		},
	}}
}

// fleetServerClientCARotationSteps replaces the client CAs of the Fleet Server in configMapName with a new CA, and waits
// for the Fleet Server to accept a client certificate issued by the new CA and to reject prevCertPEM, issued by the
// previous one.
func fleetServerClientCARotationSteps(t *testing.T, k *test.K8sClient, fleetServer types.NamespacedName, configMapName, cn string, prevCertPEM, prevKeyPEM []byte) certRotation {
	t.Helper()
	ctx := t.Context()
	caPEM, ca, caKey := helper.GenerateCA(t, cn+"-rotated-client-ca")
	certPEM, keyPEM := helper.GenerateClientCertSignedBy(t, cn+"-rotated-client", ca, caKey)

	return certRotation{
		rotate: test.StepList{
			{
				Name: "Rotate the Fleet Server client CAs",
				Test: test.Eventually(func() error {
					var configMap corev1.ConfigMap
					if err := k.Client.Get(ctx, types.NamespacedName{Namespace: fleetServer.Namespace, Name: configMapName}, &configMap); err != nil {
						return err
					}
					configMap.Data = map[string]string{certificates.CAFileName: string(caPEM)}
					return k.Client.Update(ctx, &configMap)
				}),
			},
		},
		rotated: test.StepList{
			fleetServerClientCertChecks(ctx, k, fleetServer).rotatedStep("a client certificate issued by the rotated client CA",
				certPEM, keyPEM, func() ([]byte, []byte) { return prevCertPEM, prevKeyPEM }),
		},
	}
}

// clientCertChecks checks whether a server accepts a client certificate.
type clientCertChecks struct {
	// server is the server the client certificates are presented to.
	server types.NamespacedName
	// serverName names the server in step names.
	serverName string
	// accepted returns an error unless the server accepts a request presenting cert.
	accepted func(cert *tls.Certificate) error
	// rejected returns an error unless the server rejects a request presenting cert during the TLS handshake.
	rejected func(cert *tls.Certificate) error
	// trustBundle is the Secret holding the client certificates trusted by the server, mounted by its Pods, if the
	// rotation must wait for it to hold the rotated client certificate.
	trustBundle *types.NamespacedName
}

// esClientCertChecks returns the checks of the client certificates presented to every node of es.
func esClientCertChecks(ctx context.Context, k *test.K8sClient, es esv1.Elasticsearch) clientCertChecks {
	return clientCertChecks{
		server:      k8s.ExtractNamespacedName(&es),
		serverName:  "Elasticsearch",
		trustBundle: &types.NamespacedName{Namespace: es.Namespace, Name: certificates.ClientCertTrustBundleSecretName(esv1.ESNamer, es.Name)},
		accepted: func(cert *tls.Certificate) error {
			return elasticsearch.CheckHTTPConnectivityWithClientCert(ctx, es, k, cert)
		},
		rejected: func(cert *tls.Certificate) error {
			return elasticsearch.CheckHTTPClientCertRejected(ctx, es, k, cert)
		},
	}
}

// fleetServerClientCertChecks returns the checks of the client certificates presented to fleetServer.
func fleetServerClientCertChecks(ctx context.Context, k *test.K8sClient, fleetServer types.NamespacedName) clientCertChecks {
	return clientCertChecks{
		server:     fleetServer,
		serverName: "Fleet Server",
		accepted: func(cert *tls.Certificate) error {
			return agent.CheckFleetServerStatus(ctx, k, fleetServer, cert)
		},
		rejected: func(cert *tls.Certificate) error {
			switch err := agent.CheckFleetServerStatus(ctx, k, fleetServer, cert); {
			case err == nil:
				return errors.New("accepted")
			case !test.IsTLSRejection(err):
				return fmt.Errorf("not rejected during the TLS handshake: %w", err)
			}
			return nil
		},
	}
}

// rotatedStep returns a step waiting for the server to accept the client certificate certPEM and to reject the
// previous one, returned by prev when the step runs, as it can be recorded by a previous step.
func (c clientCertChecks) rotatedStep(certDesc string, certPEM, keyPEM []byte, prev func() (certPEM, keyPEM []byte)) test.Step {
	return test.Step{
		Name: fmt.Sprintf("%s should accept %s and reject the previous one", c.serverName, certDesc),
		Test: test.Eventually(func() error {
			cert, err := tls.X509KeyPair(certPEM, keyPEM)
			if err != nil {
				return err
			}
			prevCert, err := tls.X509KeyPair(prev())
			if err != nil {
				return err
			}
			if err := c.accepted(&cert); err != nil {
				return fmt.Errorf("rotated client certificate not accepted yet: %w", err)
			}
			if err := c.rejected(&prevCert); err != nil {
				return fmt.Errorf("previous client certificate not rejected yet: %w", err)
			}
			return nil
		}),
	}
}

// trustBundleStep returns a step waiting for the trust bundle of the server to hold the client certificate certPEM and
// not the previous one, returned by prev when the step runs.
func (c clientCertChecks) trustBundleStep(ctx context.Context, k *test.K8sClient, certPEM []byte, prev func() []byte) test.Step {
	return test.Step{
		Name: fmt.Sprintf("%s client certificate trust bundle should hold the rotated client certificate", c.serverName),
		Test: test.Eventually(func() error {
			var secret corev1.Secret
			if err := k.Client.Get(ctx, *c.trustBundle, &secret); err != nil {
				return err
			}
			trusted, err := certificates.ParsePEMCerts(secret.Data[certificates.ClientCertificatesTrustBundleFileName])
			if err != nil {
				return err
			}
			for _, expected := range []struct {
				certPEM []byte
				trusted bool
			}{{certPEM: certPEM, trusted: true}, {certPEM: prev(), trusted: false}} {
				certs, err := certificates.ParsePEMCerts(expected.certPEM)
				if err != nil {
					return err
				}
				if len(certs) == 0 {
					return errors.New("no client certificate to look for")
				}
				if slices.ContainsFunc(trusted, certs[0].Equal) != expected.trusted {
					return fmt.Errorf("trust bundle %s not updated yet", c.trustBundle)
				}
			}
			return nil
		}),
	}
}

// userClientCertRotationSteps replaces the user-provided client certificate in secretName, presented by the Agent
// agentName to the server of checks, with a new one, and waits for the server to accept the new certificate and reject
// the previous one.
func userClientCertRotationSteps(t *testing.T, k *test.K8sClient, checks clientCertChecks, secretName, cn, agentName string) certRotation {
	t.Helper()
	ctx := t.Context()
	certPEM, keyPEM := helper.GenerateSelfSignedClientCert(t, cn)
	var prevCertPEM, prevKeyPEM []byte

	rotate := test.StepList{
		{
			Name: "Rotate the user-provided client certificate",
			Test: test.Eventually(func() error {
				var secret corev1.Secret
				if err := k.Client.Get(ctx, types.NamespacedName{Namespace: checks.server.Namespace, Name: secretName}, &secret); err != nil {
					return err
				}
				if prevCertPEM == nil {
					prevCertPEM, prevKeyPEM = secret.Data[certificates.CertFileName], secret.Data[certificates.KeyFileName]
				}
				secret.Data = map[string][]byte{
					certificates.CertFileName: certPEM,
					certificates.KeyFileName:  keyPEM,
				}
				return k.Client.Update(ctx, &secret)
			}),
		},
		clientauth.CheckClientCertificateDataStep(k, checks.server.Namespace, checks.server.Name, agentcontroller.AgentAssociationLabelName,
			agentName, certPEM, keyPEM),
	}
	if checks.trustBundle != nil {
		rotate = rotate.WithStep(checks.trustBundleStep(ctx, k, certPEM, func() []byte { return prevCertPEM }))
	}
	return certRotation{
		rotate:  rotate,
		rotated: test.StepList{checks.rotatedStep("the rotated client certificate", certPEM, keyPEM, func() ([]byte, []byte) { return prevCertPEM, prevKeyPEM })},
	}
}
