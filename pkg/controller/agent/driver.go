// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package agent

import (
	"context"
	"fmt"
	"hash/fnv"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	toolsevents "k8s.io/client-go/tools/events"

	agentv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/agent/v1alpha1"
	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/association"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/annotation"
	commonassociation "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/association"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/certificates"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/defaults"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/events"
	commonlicense "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/license"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/operator"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/tracing"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/watches"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
)

const (
	// FleetServerPort is the standard Elastic Fleet Server port.
	FleetServerPort int32 = 8220
)

// Params are a set of parameters used during internal reconciliation of Elastic Agents.
type Params struct {
	Context context.Context

	Meta metadata.Metadata

	Client        k8s.Client
	EventRecorder toolsevents.EventRecorder
	Watches       watches.DynamicWatches

	Agent agentv1alpha1.Agent
	// AgentVersion is a convenience field to avoid parsing the version string multiple times.
	AgentVersion version.Version
	Status       agentv1alpha1.AgentStatus

	OperatorParams operator.Parameters
	LicenseChecker commonlicense.Checker

	// certHotReload is true when Elastic Agent reloads the certificates mounted by ECK from disk.
	certHotReload bool
	// fleetOutputs are the outputs of the agent policy that the Agent is enrolled in.
	fleetOutputs fleetOutputs
	// fleetOutputCA is the path of the mounted Elasticsearch CA set on the Fleet outputs of fleetOutputCAKeys, if any.
	fleetOutputCA string
	// fleetOutputCAKeys are the keys of the Fleet outputs set to trust fleetOutputCA.
	fleetOutputCAKeys []string
}

// K8sClient returns the Kubernetes client.
func (p Params) K8sClient() k8s.Client {
	return p.Client
}

// Recorder returns the Kubernetes event recorder.
func (p Params) Recorder() toolsevents.EventRecorder {
	return p.EventRecorder
}

// DynamicWatches returns the set of stateful dynamic watches used during reconciliation.
func (p Params) DynamicWatches() watches.DynamicWatches {
	return p.Watches
}

// GetPodTemplate returns the configured pod template for the associated Elastic Agent.
func (p *Params) GetPodTemplate() corev1.PodTemplateSpec {
	switch {
	case p.Agent.Spec.DaemonSet != nil:
		return p.Agent.Spec.DaemonSet.PodTemplate
	case p.Agent.Spec.StatefulSet != nil:
		return p.Agent.Spec.StatefulSet.PodTemplate
	default:
		return p.Agent.Spec.Deployment.PodTemplate
	}
}

// Logger returns the configured logger for use during reconciliation.
func (p *Params) Logger() logr.Logger {
	return log.FromContext(p.Context)
}

func newStatus(agent agentv1alpha1.Agent) agentv1alpha1.AgentStatus {
	status := agent.Status
	status.ObservedGeneration = agent.Generation
	return status
}

func internalReconcile(params Params) (*reconciler.Results, agentv1alpha1.AgentStatus) {
	defer tracing.Span(&params.Context)()
	results := reconciler.NewResult(params.Context)

	assocAllowed, err := association.AllowVersion(params.AgentVersion, &params.Agent, params.Logger(), params.EventRecorder)
	if err != nil {
		return results.WithError(err), params.Status
	}
	if !assocAllowed {
		return results, params.Status // will eventually retry
	}

	svc, err := reconcileService(params)
	if err != nil {
		return results.WithError(err), params.Status
	}

	// Reconcile the Fleet Server certificates before the Fleet enrollment, so that they keep being rotated while Kibana
	// or the Fleet API are unavailable.
	var fleetCerts *certificates.CertificatesSecret
	if params.Agent.Spec.FleetServerEnabled && params.Agent.Spec.HTTP.TLS.Enabled() {
		var caResults *reconciler.Results
		fleetCerts, caResults = certificates.Reconciler{
			K8sClient:                   params.Client,
			DynamicWatches:              params.Watches,
			Owner:                       &params.Agent,
			TLSOptions:                  params.Agent.Spec.HTTP.TLS.TLSOptions,
			Namer:                       Namer,
			Metadata:                    params.Meta,
			Services:                    []corev1.Service{*svc},
			GlobalCA:                    params.OperatorParams.GlobalCA,
			CACertRotation:              params.OperatorParams.CACertRotation,
			CertRotation:                params.OperatorParams.CertRotation,
			GarbageCollectSecrets:       true,
			DisableInternalCADefaulting: true, // we do not want placeholder CAs in the internal certificates secret as FLEET_CA replaces otherwise all well known CAs
			ExtraHTTPSANs:               []commonv1.SubjectAlternativeName{{DNS: fmt.Sprintf("*.%s.%s.svc", HTTPServiceName(params.Agent.Name), params.Agent.Namespace)}},
		}.ReconcileCAAndHTTPCerts(params.Context)
		if caResults.HasError() {
			return results.WithResults(caResults), params.Status
		}
	}

	// Reconcile operator client certificate and trust bundle for Fleet Server client authentication.
	clientAuthRequired, err := fleetServerClientAuthRequired(params)
	if err != nil {
		return results.WithError(err), params.Status
	}

	// Version gate: block pod reconciliation when Fleet Server cannot present client certs to ES.
	if clientAuthRequired && params.AgentVersion.LT(agentv1alpha1.FleetServerESClientAuthMinVersion) {
		k8s.EmitEventf(params.EventRecorder, &params.Agent, corev1.EventTypeWarning, events.EventReasonValidation, events.EventActionValidation,
			"Elasticsearch mTLS support requires version 8.13.0+")
		params.Status.Health = agentv1alpha1.AgentRedHealth
		return results, params.Status
	}

	// The trust bundle is written to the configHash once it is known whether it is reloaded from disk.
	var trustBundle []byte
	if params.Agent.Spec.FleetServerEnabled {
		var clientCertResults *reconciler.Results
		var clientCAsErr error
		clientCertResults, trustBundle, clientCAsErr = reconcileFleetServerClientAuth(params, clientAuthRequired, fleetCerts)
		results = results.WithResults(clientCertResults)
		if results.HasError() {
			return results, params.Status
		}
		// invalid client certificate authorities must not block the Pods: add the error to the results on every return path
		if clientCAsErr != nil {
			k8s.MaybeEmitErrorEventf(params.EventRecorder, clientCAsErr, &params.Agent, events.EventReconciliationError, events.EventActionCertificateReconciliation,
				"Client certificate authorities reconciliation error: %v", clientCAsErr)
		}
		defer results.WithError(clientCAsErr)
	} else {
		// not a Fleet Server (anymore): stop watching the client certificate authorities
		params.Watches.ConfigMaps.RemoveHandlerForKey(
			certificates.ClientCAWatchKey(Namer, k8s.ExtractNamespacedName(&params.Agent)))
	}

	// Read the user config from `config` or `configRef` once the certificates are reconciled, so that an invalid config
	// does not stop their renewal.
	userConfig, err := getUserConfig(params)
	if err != nil {
		return results.WithError(err), params.Status
	}

	certHotReload := certHotReloadEnabled(params, userConfig)

	// Look up the Fleet outputs: they can disable hot-reload, and the ones targeting Elasticsearch need the mounted CA.
	lookupOutputs := certHotReload && params.Agent.Spec.FleetModeEnabled()
	if lookupOutputs {
		supported, err := fleetOutputsLookupSupported(params)
		if err != nil {
			return results.WithError(err), params.Status
		}
		// the outputs cannot be looked up: keep the trust script and roll the Pods on rotation
		certHotReload, lookupOutputs = supported, supported
	}
	var esAssociation commonv1.Association
	if params.Agent.Spec.FleetModeEnabled() {
		if esAssociation, err = getRelatedEsAssoc(params); err != nil {
			return results.WithError(err), params.Status
		}
	}
	var esURL string
	if lookupOutputs {
		if esURL, err = fleetOutputESURL(esAssociation); err != nil {
			return results.WithError(err), params.Status
		}
	}

	fleetToken, outputs := maybeReconcileFleetEnrollment(params, lookupOutputs, esURL, results)
	if results.HasRequeue() || results.HasError() {
		return results, params.Status
	}
	// an output can disable reloading: keep the trust script and roll the Pods on rotation
	if outputs.ReloadDisabled {
		certHotReload = false
	}
	params.certHotReload = certHotReload
	params.fleetOutputs = outputs
	// For fleet-managed agents, read the CA and client cert secret names from the transitive ES ref
	// in the Fleet Server association conf. Both are reconciled by the agent-fleetserver association
	// controller and stored in the annotation so pod changes trigger a roll, unless they are reloaded from disk.
	transitiveRef := fleetManagedAgentTransitiveRef(params)
	esCASecretName := transitiveRef.GetCASecretName()
	esClientCertSecretName := transitiveRef.GetClientCertSecretName()

	if params.fleetOutputCA, params.fleetOutputCAKeys, err = fleetOutputCAOverride(params, esAssociation, esCASecretName, userConfig); err != nil {
		return results.WithError(err), params.Status
	}

	// Certificates reloaded from disk are left out of the configHash so their rotation does not roll the Pods.
	configHash := fnv.New32a()
	if !params.certHotReload {
		if fleetCerts != nil {
			_, _ = configHash.Write(fleetCerts.Data[certificates.CertFileName])
		}
		_, _ = configHash.Write(trustBundle)
	}

	if res := reconcileConfig(params, userConfig, configHash); res.HasError() {
		return results.WithResults(res), params.Status
	}

	// we need to deref the secret here (if any) to include it in the configHash otherwise Agent will not be rolled on content changes
	if err := commonassociation.WriteAssocsToConfigHash(params.Client, params.Agent.GetAssociations(), configHash, certHashAssocOptions(params.certHotReload)...); err != nil {
		return results.WithError(err), params.Status
	}

	// Include the transitive client cert secret in the config hash so the pod rolls when it changes, unless it is
	// reloaded from disk.
	if esClientCertSecretName != "" && !params.certHotReload {
		var clientCertSecret corev1.Secret
		if err := params.Client.Get(params.Context, types.NamespacedName{
			Namespace: params.Agent.Namespace,
			Name:      esClientCertSecretName,
		}, &clientCertSecret); err != nil {
			return results.WithError(err), params.Status
		}
		if certPem, ok := clientCertSecret.Data[certificates.CertFileName]; ok {
			_, _ = configHash.Write(certPem)
		}
	}

	if err := writeEsAssocToConfigHash(params, esAssociation, configHash); err != nil {
		return results.WithError(err), params.Status
	}

	podTemplate, err := buildPodTemplate(params, configHash.Sum32(), fleetPodParams{
		certs:                  fleetCerts,
		token:                  fleetToken,
		esAssociation:          esAssociation,
		esCASecretName:         esCASecretName,
		esClientCertSecretName: esClientCertSecretName,
		clientAuthRequired:     clientAuthRequired,
	})
	if err != nil {
		return results.WithError(err), params.Status
	}
	podResults, status := reconcilePodVehicle(params, podTemplate)
	if lookupOutputs {
		// the Fleet outputs are not watched: check them periodically, without marking the reconciliation as incomplete.
		// This also retries a lookup the Kibana user was not allowed to make.
		podResults.WithReconciliationState(reconciler.RequeueAfter(fleetOutputsRefreshPeriod).ReconciliationComplete())
	}
	return results.WithResults(podResults), status
}

func reconcileService(params Params) (*corev1.Service, error) {
	svc := newService(params.Agent, params.Meta)

	// setup Service only when Fleet Server is enabled
	if !params.Agent.Spec.FleetServerEnabled {
		// clean up if it was previously set up
		if err := params.Client.Get(params.Context, k8s.ExtractNamespacedName(svc), svc); err == nil {
			err := params.Client.Delete(params.Context, svc)
			if err != nil && !apierrors.IsNotFound(err) {
				return nil, err
			}
		}

		return nil, nil
	}

	return common.ReconcileService(params.Context, params.Client, svc, &params.Agent)
}

func newService(agent agentv1alpha1.Agent, meta metadata.Metadata) *corev1.Service {
	svc := corev1.Service{
		ObjectMeta: agent.Spec.HTTP.Service.ObjectMeta,
		Spec:       agent.Spec.HTTP.Service.Spec,
	}

	svc.ObjectMeta.Namespace = agent.Namespace
	svc.ObjectMeta.Name = HTTPServiceName(agent.Name)

	selector := agent.GetIdentityLabels()
	ports := []corev1.ServicePort{
		{
			Name:     agent.Spec.HTTP.Protocol(),
			Protocol: corev1.ProtocolTCP,
			Port:     FleetServerPort,
		},
	}
	return defaults.SetServiceDefaults(&svc, meta, selector, ports)
}

// fleetServerClientAuthRequired returns whether the Agent is a Fleet Server which requires client certificate
// authentication, and emits a warning event when client authentication is set but ineffective.
func fleetServerClientAuthRequired(params Params) (bool, error) {
	if !params.Agent.Spec.FleetServerEnabled {
		return false, nil
	}
	clientAuthRequired, clientAuthWarning, err := isFleetServerClientAuthRequired(params)
	if err != nil {
		return false, err
	}
	if clientAuthWarning != "" {
		k8s.EmitEvent(params.EventRecorder, &params.Agent, corev1.EventTypeWarning, events.EventReasonValidation, events.EventActionValidation, clientAuthWarning)
	}
	return clientAuthRequired, nil
}

// isFleetServerClientAuthRequired determines whether Fleet Server client certificate authentication
// is effectively required. Client auth is required when:
//   - spec.http.tls.client.authentication is true (and not overridden), OR
//   - the user has set FLEET_SERVER_CLIENT_AUTH=required in the pod template (regardless of spec)
//
// A warning is returned when spec.http.tls.client.authentication is true but ineffective because
// the user has set FLEET_SERVER_CLIENT_AUTH to a non-required value or set via ValueFrom.
func isFleetServerClientAuthRequired(params Params) (bool, string, error) {
	specEnabled := params.Agent.Spec.HTTP.TLS.Client.Authentication

	if params.LicenseChecker == nil {
		return false, "", nil
	}
	enterpriseEnabled, err := params.LicenseChecker.EnterpriseFeaturesEnabled(params.Context)
	if err != nil {
		return false, "", err
	}
	if !enterpriseEnabled {
		if specEnabled && !annotation.HasClientAuthenticationRequired(&params.Agent) {
			return false, "spec.http.tls.client.authentication is ineffective because an Enterprise license is not enabled", nil
		}
		return false, "", nil
	}

	// Client auth is meaningless without TLS. Validation already rejects spec.http.tls.client.authentication=true
	// when TLS is disabled, so we only need to handle the case where neither is set.
	if !params.Agent.Spec.HTTP.TLS.Enabled() {
		return false, "", nil
	}

	// Check if the user has set FLEET_SERVER_CLIENT_AUTH in the pod template.
	podTemplate := params.GetPodTemplate()
	for _, c := range podTemplate.Spec.Containers {
		if c.Name != ContainerName {
			continue
		}
		for _, env := range c.Env {
			if env.Name != FleetServerClientAuth {
				continue
			}
			// The env var is set via valueFrom (ConfigMap/Secret): we cannot determine the actual value
			// at reconcile time, so we treat it as not required and emit a warning.
			if env.ValueFrom != nil {
				return false, "spec.http.tls.client.authentication is ineffective because FLEET_SERVER_CLIENT_AUTH is " +
					"set via valueFrom and the operator cannot determine the actual value", nil
			}
			// The env var is set to required: client auth is required regardless of the spec value.
			if env.Value == FleetServerClientAuthRequired {
				return true, "", nil
			}
			// The env var is set to a non-required value: warn only if the spec says true.
			if specEnabled {
				return false, fmt.Sprintf(
					"spec.http.tls.client.authentication is ineffective because FLEET_SERVER_CLIENT_AUTH is set "+
						"to %q in the pod template",
					env.Value,
				), nil
			}
			return false, "", nil
		}
	}

	return specEnabled, "", nil
}

// reconcileFleetServerClientAuth reconciles the operator client certificate, trust bundle, and
// client-authentication-required annotation for Fleet Server.
// When client authentication is being disabled (annotation present but no longer required),
// the annotation and related secrets are cleaned up.
// The trust bundle includes the fleet HTTP cert so that the internal agent can verify the
// fleet-server's server certificate (FLEET_CA points to the trust bundle).
// Missing or invalid client certificate authorities are left out of the trust bundle and returned as a separate error,
// unless client authentication is being disabled, in which case they are only logged.
// It returns the content of the trust bundle, which is nil when client authentication is not required.
func reconcileFleetServerClientAuth(params Params, clientAuthRequired bool, fleetCerts *certificates.CertificatesSecret) (*reconciler.Results, []byte, error) {
	results := reconciler.NewResult(params.Context)

	certReconciler := certificates.Reconciler{
		K8sClient:      params.Client,
		DynamicWatches: params.Watches,
		Owner:          &params.Agent,
		Namer:          Namer,
		Metadata:       params.Meta,
		CertRotation:   params.OperatorParams.CertRotation,
	}

	// Client authentication is still in use while it is being disabled, until the annotation is removed.
	clientAuthInUse := clientAuthRequired || annotation.HasClientAuthenticationRequired(&params.Agent)

	clientCAs, clientCAsReadErr := certReconciler.ReconcileClientCertificateAuthorities(
		params.Context, params.EventRecorder, params.Agent.Spec.HTTP.TLS.Client.CertificateAuthorities, clientAuthInUse)

	// Client auth is being disabled: clean up annotation and secrets.
	if !clientAuthRequired {
		if !annotation.HasClientAuthenticationRequired(&params.Agent) {
			return results, nil, nil
		}
		if clientCAs.InvalidErr != nil {
			// client authentication is being disabled, the CAs are about to be unused
			params.Logger().V(1).Info("Ignoring the invalid client certificate authorities while client authentication is being disabled",
				"namespace", params.Agent.Namespace, "agent_name", params.Agent.Name, "error", clientCAs.InvalidErr.Error())
		}
		if err := certificates.DeleteClientCertResources(params.Context, params.Client, &params.Agent, Namer); err != nil {
			return results.WithError(err), nil, nil
		}
		return results, nil, nil
	}

	if err := annotation.SetClientAuthenticationRequiredAnnotation(params.Context, params.Client, &params.Agent); err != nil {
		return results.WithError(err), nil, nil
	}

	operatorClientCertSecret, err := certReconciler.ReconcileOperatorCertificate(params.Context)
	if err != nil {
		return results.WithError(err), nil, nil
	}

	// Include the fleet HTTP cert in the trust bundle so the internal agent can verify the
	// fleet-server's server certificate when FLEET_CA points to the trust bundle.
	extraCerts := []*certificates.CertificatesSecret{operatorClientCertSecret}
	if fleetCerts != nil {
		extraCerts = append(extraCerts, fleetCerts)
	}

	// On a read error keep the trust bundle as it is, so CAs that are still trusted are not dropped.
	if clientCAsReadErr != nil {
		return results.WithError(clientCAsReadErr), nil, nil
	}
	extraCerts = append(extraCerts, clientCAs.CAs...)
	bundleData, err := certReconciler.ReconcileTrustBundle(params.Context, extraCerts...)
	if err != nil {
		return results.WithError(err), nil, nil
	}
	return results, bundleData, clientCAs.InvalidErr
}

// fleetManagedAgentTransitiveRef returns the TransitiveESRef from the Fleet Server association
// conf for fleet-managed agents (FleetServerRef set, FleetServerEnabled false), or nil otherwise.
// The ref holds the CA and client cert secret names reconciled in the agent's namespace by the
// agent-fleetserver association controller.
func fleetManagedAgentTransitiveRef(params Params) *commonv1.TransitiveESRef {
	if params.Agent.Spec.FleetServerEnabled || !params.Agent.Spec.FleetServerRef.IsSet() {
		return nil
	}
	fsAssociation, err := association.SingleAssociationOfType(params.Agent.GetAssociations(), commonv1.FleetServerAssociationType)
	if err != nil || fsAssociation == nil {
		return nil
	}
	fsConf, err := fsAssociation.AssociationConf()
	if err != nil || fsConf == nil {
		return nil
	}
	return fsConf.TransitiveESRef
}
