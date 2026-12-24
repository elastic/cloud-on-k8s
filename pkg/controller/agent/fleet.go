// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"go.elastic.co/apm/module/apmhttp/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	toolsevents "k8s.io/client-go/tools/events"

	agentv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/agent/v1alpha1"
	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	v1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/events"
	commonhttp "github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/http"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/tracing"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/net"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/stringsutil"
)

const FleetTokenAnnotation = "fleet.eck.k8s.elastic.co/token" //nolint:gosec

var (
	errNoMatchingTokenFound      = errors.New("no matching active enrollment token found")
	errPolicyRevisionNotDeployed = errors.New("the current revision of the agent policy is not deployed yet")
)

// policyRevisionNotDeployedError reports the revision of the agent policy that Fleet has not deployed yet. It matches
// errPolicyRevisionNotDeployed.
type policyRevisionNotDeployedError struct {
	policyID string
	revision int
}

func (e policyRevisionNotDeployedError) Error() string {
	return fmt.Sprintf("%s: policy %s, revision %d", errPolicyRevisionNotDeployed, e.policyID, e.revision)
}

func (e policyRevisionNotDeployedError) Unwrap() error {
	return errPolicyRevisionNotDeployed
}

// EnrollmentAPIKeyResult wrapper for a single result in the Fleet API.
type EnrollmentAPIKeyResult struct {
	Item EnrollmentAPIKey `json:"item"`
}

// EnrollmentAPIKeyList is a wrapper for a list of enrollment tokens.
type EnrollmentAPIKeyList struct {
	Items []EnrollmentAPIKey `json:"items"`
}

// EnrollmentAPIKey is the representation of an enrollment token in the Fleet API.
type EnrollmentAPIKey struct {
	ID       string `json:"id,omitempty"`
	Active   bool   `json:"active,omitempty"`
	APIKey   string `json:"api_key,omitempty"`
	PolicyID string `json:"policy_id,omitempty"`
}

func (e EnrollmentAPIKey) isEmpty() bool {
	return !e.Active && e.ID == "" && e.APIKey == "" && e.PolicyID == ""
}

// PolicyList is a wrapper for a list of agent policies as returned by the Fleet API.
type PolicyList struct {
	Items []Policy `json:"items"`
}

// Policy is the representation of an agent policy in the Fleet API.
type Policy struct {
	ID                   string `json:"id"`
	IsDefault            bool   `json:"is_default"`
	IsDefaultFleetServer bool   `json:"is_default_fleet_server"`
	Status               string `json:"status"`
}

// agentPolicyResult wraps a single agent policy in the Fleet API.
type agentPolicyResult struct {
	Item struct {
		Revision int `json:"revision"`
	} `json:"item"`
}

// fullAgentPolicyResult wraps the compiled agent policy in the Fleet API. Only the outputs (keyed as in the policy:
// "default" for the default Elasticsearch output and the output ID for any other output) and top-level OTel exporters
// are decoded.
type fullAgentPolicyResult struct {
	Item struct {
		Outputs   map[string]json.RawMessage `json:"outputs"`
		Exporters map[string]json.RawMessage `json:"exporters"`
	} `json:"item"`
}

type fleetAPI struct {
	client        *http.Client
	endpoint      string
	username      string
	password      string
	kibanaVersion string
	spacePrefix   string
	log           logr.Logger
}

func newFleetAPI(
	dialer net.Dialer,
	agent agentv1alpha1.Agent,
	settings connectionSettings,
	logger logr.Logger,
	eventRecorder toolsevents.EventRecorder,
) fleetAPI {
	spaceID := agent.Spec.SpaceID
	spacePrefix := ""
	nonDefaultSpace := spaceID != "" && spaceID != "default"
	kibanaVersion, err := version.Parse(settings.version)
	switch {
	case err != nil:
		logger.Error(err, "cannot parse Kibana version for Fleet API", "kibana_version", settings.version)
	case nonDefaultSpace && kibanaVersion.GTE(v1.KibanaSpacesMinVersion):
		spacePrefix = fmt.Sprintf("/s/%s", url.PathEscape(spaceID))
	case nonDefaultSpace:
		const message = "Kibana version does not support space-scoped Fleet APIs"
		logger.Info(message, "space_id", spaceID, "kibana_version", settings.version)
		k8s.EmitEvent(eventRecorder, &agent, corev1.EventTypeWarning, events.EventReasonValidation, events.EventActionValidation, message)
	}

	return fleetAPI{
		client: apmhttp.WrapClient(
			commonhttp.Client(dialer, settings.caCerts, 60*time.Second),
			apmhttp.WithClientRequestName(tracing.RequestName),
			apmhttp.WithClientSpanType("external.kibana"),
		),
		kibanaVersion: settings.version,
		endpoint:      settings.host,
		username:      settings.credentials.Username,
		password:      settings.credentials.Password,
		spacePrefix:   spacePrefix,
		log:           logger,
	}
}

func (f fleetAPI) request(
	ctx context.Context,
	method string,
	pathWithQuery string,
	requestObj, responseObj any) error {
	var body io.Reader = http.NoBody
	if requestObj != nil {
		outData, err := json.Marshal(requestObj)
		if err != nil {
			return err
		}
		body = bytes.NewBuffer(outData)
	}

	request, err := http.NewRequestWithContext(ctx, method, stringsutil.Concat(f.endpoint, f.spacePrefix, "/api/fleet/", pathWithQuery), body)
	if err != nil {
		return err
	}

	// Sets headers allowing ES to distinguish between deprecated APIs used internally and by the user
	if request.Header == nil {
		request.Header = make(http.Header)
	}
	request.Header.Set(commonhttp.InternalProductRequestHeaderKey, commonhttp.InternalProductRequestHeaderValue)
	request.Header.Set("kbn-xsrf", "true")
	request.SetBasicAuth(f.username, f.password)

	f.log.V(1).Info(
		"Fleet API HTTP request",
		"method", request.Method,
		"url", request.URL.Redacted(),
	)

	resp, err := f.client.Do(request)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if err := commonhttp.MaybeAPIError(resp); err != nil {
		return err
	}
	if responseObj != nil {
		if err := json.NewDecoder(resp.Body).Decode(responseObj); err != nil {
			return err
		}
	}

	return nil
}

func (f fleetAPI) enrollmentAPIKeyPath() string {
	path := "enrollment_api_keys"
	if strings.HasPrefix(f.kibanaVersion, "7") {
		path = "enrollment-api-keys"
	}
	return path
}

func (f fleetAPI) createEnrollmentAPIKey(ctx context.Context, policyID string) (EnrollmentAPIKey, error) {
	var response EnrollmentAPIKeyResult
	err := f.request(ctx, http.MethodPost, f.enrollmentAPIKeyPath(), EnrollmentAPIKey{PolicyID: policyID}, &response)
	return response.Item, err
}

func (f fleetAPI) getEnrollmentAPIKey(ctx context.Context, keyID string) (EnrollmentAPIKey, error) {
	var response EnrollmentAPIKeyResult
	err := f.request(ctx, http.MethodGet, fmt.Sprintf("%s/%s", f.enrollmentAPIKeyPath(), keyID), nil, &response)
	return response.Item, err
}

func (f fleetAPI) findAgentPolicy(ctx context.Context, filter func(policy Policy) bool) (Policy, error) {
	page := 1
	for {
		var list PolicyList
		if err := f.request(ctx, http.MethodGet, fmt.Sprintf("agent_policies?perPage=20&page=%d", page), nil, &list); err != nil {
			return Policy{}, err
		}
		if len(list.Items) == 0 {
			break
		}
		for _, p := range list.Items {
			if filter(p) {
				return p, nil
			}
		}
		page++
	}
	return Policy{}, errors.New("no matching agent policy found")
}

func (f fleetAPI) findEnrollmentAPIKey(ctx context.Context, policyID string) (EnrollmentAPIKey, error) {
	page := 1
	for {
		var list EnrollmentAPIKeyList
		if err := f.request(ctx, http.MethodGet, fmt.Sprintf("%s?perPage=20&page=%d", f.enrollmentAPIKeyPath(), page), nil, &list); err != nil {
			return EnrollmentAPIKey{}, err
		}
		if len(list.Items) == 0 {
			break
		}
		for _, t := range list.Items {
			if t.Active && t.PolicyID == policyID {
				return t, nil
			}
		}
		page++
	}
	return EnrollmentAPIKey{}, errNoMatchingTokenFound
}

func (f fleetAPI) defaultFleetServerPolicyID(ctx context.Context) (string, error) {
	policy, err := f.findAgentPolicy(ctx, func(policy Policy) bool {
		return policy.IsDefaultFleetServer && policy.Status == "active"
	})
	if err != nil {
		return "", err
	}
	return policy.ID, nil
}

func (f fleetAPI) defaultAgentPolicyID(ctx context.Context) (string, error) {
	policy, err := f.findAgentPolicy(ctx, func(policy Policy) bool {
		return policy.IsDefault && policy.Status == "active"
	})
	if err != nil {
		return "", err
	}
	return policy.ID, nil
}

// elasticsearchOutputs looks up the Elasticsearch outputs of the compiled agent policy at its current revision: the ones
// that target esURL without a CA trust of their own, and whether any disables certificate reloading. cached is returned
// when it holds the current revision, or a previous one while the current one is not deployed.
func (f fleetAPI) elasticsearchOutputs(ctx context.Context, policyID, esURL string, cached fleetOutputs) (fleetOutputs, error) {
	var policy agentPolicyResult
	if err := f.request(ctx, http.MethodGet, fmt.Sprintf("agent_policies/%s", url.PathEscape(policyID)), nil, &policy); err != nil {
		return fleetOutputs{}, err
	}
	result := fleetOutputs{FleetAPI: f.endpoint + f.spacePrefix, PolicyID: policyID, Revision: policy.Item.Revision, ESURL: esURL}
	if cached.sameSource(result) && cached.Revision == result.Revision {
		return cached, nil
	}
	var fullPolicy fullAgentPolicyResult
	if err := f.request(ctx, http.MethodGet, fmt.Sprintf("agent_policies/%s/full?revision=%d", url.PathEscape(policyID), policy.Item.Revision), nil, &fullPolicy); err != nil {
		if commonhttp.IsNotFound(err) {
			// Fleet stores a new revision after it shows on the agent policy, if at all. Until then the agents run the
			// revision the cached outputs were looked up at, if any.
			if cached.sameSource(result) {
				f.log.V(1).Info("Agent policy revision not deployed yet, reusing the outputs of a previous revision",
					"policy_id", policyID, "revision", result.Revision, "cached_revision", cached.Revision)
				return cached, nil
			}
			return fleetOutputs{}, policyRevisionNotDeployedError{policyID: policyID, revision: result.Revision}
		}
		return fleetOutputs{}, err
	}

	if len(fullPolicy.Item.Exporters) > 0 {
		// top-level OTel exporters are not hot-reloaded (see certHotReloadEnabled): roll the Pods on rotation
		f.log.V(1).Info("Compiled agent policy declares top-level OTel exporters, certificate reloading is considered disabled", "policy_id", policyID, "revision", result.Revision)
		result.ReloadDisabled = true
		return result, nil
	}

	for _, key := range slices.Sorted(maps.Keys(fullPolicy.Item.Outputs)) {
		output, err := parsePolicyOutput(fullPolicy.Item.Outputs[key])
		if err != nil {
			// the output is owned by Fleet: do not block the reconciliation, roll the Pods on rotation instead
			result.parseErr = errors.Join(result.parseErr, fmt.Errorf("cannot parse output %q of the compiled agent policy: %w", key, err))
			result.ReloadDisabled = true
			continue
		}
		if !isElasticsearchOutputType(output.Type) {
			continue
		}
		if output.Settings.reloadDisabled() {
			result.ReloadDisabled = true
		}
		if output.Settings.caTrustSet() || !output.targetsURL(esURL) {
			continue
		}
		result.CAKeys = append(result.CAKeys, key)
	}
	if result.ReloadDisabled {
		// the mounted CA is not reloaded, so the Pods must keep trusting it through the trust store
		result.CAKeys = nil
	}
	return result, nil
}

// targetsURL returns true when all the hosts are esURL (see net.SameEndpoint). For an Elasticsearch managed by ECK, the
// matching hosts are names its HTTP certificate is valid for, so the mounted CA verifies them.
func targetsURL(hosts []string, esURL string) bool {
	if len(hosts) == 0 || esURL == "" {
		return false
	}
	return !slices.ContainsFunc(hosts, func(host string) bool {
		return !net.SameEndpoint(host, esURL)
	})
}

func (f fleetAPI) setupFleet(ctx context.Context) error {
	return f.request(ctx, http.MethodPost, "setup", nil, nil)
}

// fleetOutputs describes the outputs of the agent policy that the Agent is enrolled in. They are stored on the config
// Secret and reused while the Fleet API, the policy, its revision and the Elasticsearch URL do not change.
type fleetOutputs struct {
	// FleetAPI is the base URL of the Fleet API, including the Kibana space, the outputs were looked up from.
	FleetAPI string `json:"fleetAPI"`
	// PolicyID is the ID of the agent policy the outputs were looked up for, empty if they were not looked up.
	PolicyID string `json:"policyID"`
	// Revision is the revision of the agent policy the outputs were looked up at.
	Revision int `json:"revision"`
	// ESURL is the URL of the Elasticsearch cluster the outputs were matched against.
	ESURL string `json:"esURL"`
	// CAKeys are the keys of the Elasticsearch outputs eligible for the mounted CA.
	CAKeys []string `json:"caKeys,omitempty"`
	// ReloadDisabled is true when an Elasticsearch output of the compiled policy disables certificate reloading.
	ReloadDisabled bool `json:"reloadDisabled,omitempty"`
	// parseErr reports the outputs of the compiled policy that cannot be parsed, which disable certificate reloading. It
	// is not stored on the config Secret, so it is only set when the compiled policy is read.
	parseErr error
}

// sameSource returns true when the outputs were looked up from the same Fleet API, for the same agent policy and
// Elasticsearch URL, whatever the revision of the policy.
func (o fleetOutputs) sameSource(other fleetOutputs) bool {
	return o.FleetAPI == other.FleetAPI && o.PolicyID == other.PolicyID && o.ESURL == other.ESURL
}

// fleetOutputsRefreshPeriod is the period at which the Agent is reconciled when its Fleet outputs are looked up, as ECK
// does not watch them.
const fleetOutputsRefreshPeriod = 5 * time.Minute

// cachedFleetOutputs returns the outputs stored on the config Secret by a previous reconciliation, if any. An unreadable
// value is ignored.
func cachedFleetOutputs(params Params) fleetOutputs {
	var secret corev1.Secret
	if err := params.Client.Get(params.Context, types.NamespacedName{Namespace: params.Agent.Namespace, Name: ConfigSecretName(params.Agent.Name)}, &secret); err != nil {
		return fleetOutputs{}
	}
	value, exists := secret.Annotations[FleetOutputsAnnotationName]
	if !exists {
		return fleetOutputs{}
	}
	var outputs fleetOutputs
	if err := json.Unmarshal([]byte(value), &outputs); err != nil {
		params.Logger().V(1).Info("Cannot parse the cached Fleet outputs, ignoring them", "error", err.Error())
		return fleetOutputs{}
	}
	return outputs
}

// maybeReconcileFleetEnrollment reconciles the enrollment token and, when lookupOutputs is true, looks up the
// Elasticsearch outputs of the agent policy (see elasticsearchOutputs).
func maybeReconcileFleetEnrollment(params Params, lookupOutputs bool, esURL string, result *reconciler.Results) (EnrollmentAPIKey, fleetOutputs) {
	if !params.Agent.Spec.KibanaRef.IsSet() {
		return EnrollmentAPIKey{}, fleetOutputs{}
	}

	log := params.Logger()

	reachable, err := isKibanaReachable(params.Context, params.Client, params.Agent.Spec.KibanaRef.WithDefaultNamespace(params.Agent.Namespace).NamespacedName())
	if err != nil {
		result.WithError(err)
		return EnrollmentAPIKey{}, fleetOutputs{}
	}
	if !reachable {
		// we requeue if Kibana is unavailable: surface this condition to the user
		const message = "Delaying deployment of Elastic Agent in Fleet Mode as Kibana is not available yet"
		log.Info(message)
		k8s.EmitEvent(params.EventRecorder, &params.Agent, corev1.EventTypeWarning, events.EventReasonDelayed, events.EventActionAccessCheck, message)
		result.WithRequeue()
		return EnrollmentAPIKey{}, fleetOutputs{}
	}

	kbConnectionSettings, err := extractClientConnectionSettings(params.Context, params.Agent, params.Client, commonv1.KibanaAssociationType)
	if err != nil {
		result.WithError(err)
		return EnrollmentAPIKey{}, fleetOutputs{}
	}

	api := newFleetAPI(
		params.OperatorParams.Dialer,
		params.Agent,
		kbConnectionSettings,
		log,
		params.EventRecorder,
	)
	// close the connections once all the Fleet API requests are done, the client is not reused across reconciliations
	defer api.client.CloseIdleConnections()
	token, err := reconcileEnrollmentToken(params, api)
	switch {
	case commonhttp.IsUnauthorized(err):
		const message = "ECK cannot setup Fleet enrollment. Waiting for Kibana credentials. This should be a transient issue."
		log.V(1).Info(err.Error())
		log.Info(message)
		k8s.EmitEvent(params.EventRecorder, &params.Agent, corev1.EventTypeWarning, events.EventReasonDelayed, events.EventActionAssociationPreconditionCheck, message)
		result.WithRequeue()
		return token, fleetOutputs{}
	case commonhttp.IsNotFound(err):
		message := fmt.Sprintf("ECK cannot setup Fleet enrollment. This is likely a mis-configuration. %s", err.Error())
		log.Info(message)
		k8s.EmitEvent(params.EventRecorder, &params.Agent, corev1.EventTypeWarning, events.EventReasonUnexpected, events.EventActionEnrollment, message)
		result.WithRequeue()
		return token, fleetOutputs{}
	case err != nil:
		result.WithError(err)
		return token, fleetOutputs{}
	}
	if !lookupOutputs {
		return token, fleetOutputs{}
	}

	outputs, err := api.elasticsearchOutputs(params.Context, token.PolicyID, esURL, cachedFleetOutputs(params))
	notDeployed, isNotDeployed := errors.AsType[policyRevisionNotDeployedError](err)
	switch {
	case isNotDeployed:
		// no outputs were looked up at a previous revision either: wait for Fleet to deploy the policy before reconciling the Pods
		message := fmt.Sprintf("ECK is waiting for Fleet to deploy revision %d of agent policy %s", notDeployed.revision, notDeployed.policyID)
		log.Info(message)
		k8s.EmitEvent(params.EventRecorder, &params.Agent, corev1.EventTypeWarning, events.EventReasonDelayed, events.EventActionPolicyRetrieval, message)
		result.WithRequeue()
		return token, fleetOutputs{}
	case commonhttp.IsForbidden(err):
		// the Kibana user can enroll but not read the compiled policy: keep the trust script and roll the Pods on
		// rotation, until a refresh of the outputs succeeds
		message := fmt.Sprintf("ECK cannot read agent policy %s from Fleet, certificate reloading is considered disabled: "+
			"the Kibana user needs read access to Fleet agent policies and integrations. %s", token.PolicyID, err.Error())
		log.Info(message)
		k8s.EmitEvent(params.EventRecorder, &params.Agent, corev1.EventTypeWarning, events.EventReasonValidation, events.EventActionPolicyRetrieval, message)
		return token, fleetOutputs{ReloadDisabled: true}
	case commonhttp.IsNotFound(err):
		message := fmt.Sprintf("ECK cannot read agent policy %s from Fleet. This is likely a mis-configuration. %s", token.PolicyID, err.Error())
		log.Info(message)
		k8s.EmitEvent(params.EventRecorder, &params.Agent, corev1.EventTypeWarning, events.EventReasonUnexpected, events.EventActionPolicyRetrieval, message)
		result.WithRequeue()
		return token, fleetOutputs{}
	case err != nil:
		result.WithError(err)
		return token, fleetOutputs{}
	}
	if outputs.parseErr != nil {
		message := fmt.Sprintf("Certificate reloading is considered disabled: %v", outputs.parseErr)
		log.V(1).Info(message)
		k8s.EmitEvent(params.EventRecorder, &params.Agent, corev1.EventTypeWarning, events.EventReasonValidation, events.EventActionPolicyRetrieval, message)
	}
	return token, outputs
}

func isKibanaReachable(ctx context.Context, client k8s.Client, kibanaNSN types.NamespacedName) (bool, error) {
	var kb v1.Kibana
	err := client.Get(ctx, kibanaNSN, &kb)
	if err != nil {
		return false, err
	}
	if kb.Status.Health != commonv1.GreenHealth {
		return false, nil // requeue
	}
	return true, nil
}

func reconcileEnrollmentToken(params Params, api fleetAPI) (EnrollmentAPIKey, error) {
	agent := params.Agent
	ctx := params.Context
	// do we have an existing token that we have rolled out previously?
	tokenName, exists := agent.Annotations[FleetTokenAnnotation]
	if !exists {
		// setup fleet to create default policies (and tokens)
		if err := api.setupFleet(ctx); err != nil {
			return EnrollmentAPIKey{}, err
		}
	}
	// what policy should we enroll this agent in?
	policyID, err := findPolicyID(ctx, params.EventRecorder, agent, api)
	if err != nil {
		return EnrollmentAPIKey{}, err
	}
	if exists {
		// get the enrollment token identified by the annotation
		key, err := api.getEnrollmentAPIKey(ctx, tokenName)
		// the annotation might contain corrupted or no longer valid information
		if err != nil && commonhttp.IsNotFound(err) {
			goto FindOrCreate
		}
		if err != nil {
			return EnrollmentAPIKey{}, err
		}
		// if the token is valid and for the right policy we are done here
		if key.Active && key.PolicyID == policyID {
			return key, nil
		}
	}

FindOrCreate:
	key, err := api.findEnrollmentAPIKey(ctx, policyID)
	if err != nil && errors.Is(err, errNoMatchingTokenFound) {
		ulog.FromContext(ctx).Info("Could not find existing Fleet enrollment API keys, creating new one", "error", err.Error())
		key, err = api.createEnrollmentAPIKey(ctx, policyID)
		if err != nil {
			return EnrollmentAPIKey{}, err
		}
	}
	if err != nil {
		return EnrollmentAPIKey{}, err
	}

	err = k8s.PatchAnnotations(ctx, params.Client, &agent, map[string]string{FleetTokenAnnotation: key.ID})
	if err != nil {
		return EnrollmentAPIKey{}, err
	}
	return key, nil
}

func findPolicyID(ctx context.Context, recorder toolsevents.EventRecorder, agent agentv1alpha1.Agent, api fleetAPI) (string, error) {
	if agent.Spec.PolicyID != "" {
		return agent.Spec.PolicyID, nil
	}
	k8s.EmitEvent(recorder, &agent, corev1.EventTypeWarning, events.EventReasonValidation, events.EventActionPolicyRetrieval, agentv1alpha1.MissingPolicyIDMessage)
	ulog.FromContext(ctx).Info(agentv1alpha1.MissingPolicyIDMessage)
	if agent.Spec.FleetServerEnabled {
		return api.defaultFleetServerPolicyID(ctx)
	}
	return api.defaultAgentPolicyID(ctx)
}
