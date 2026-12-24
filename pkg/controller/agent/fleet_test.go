// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	toolsevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/elastic/cloud-on-k8s/v3/pkg/apis/agent/v1alpha1"
	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	kbv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/kibana/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/reconciler"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	ulog "github.com/elastic/cloud-on-k8s/v3/pkg/utils/log"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/test"
)

func Test_newFleetAPI_spacePrefix(t *testing.T) {
	tests := []struct {
		name          string
		spaceID       string
		kibanaVersion string
		want          string
		wantWarning   bool
	}{
		{name: "empty", spaceID: "", kibanaVersion: "9.1.0", want: ""},
		{name: "default_lower", spaceID: "default", kibanaVersion: "9.1.0", want: ""},
		{name: "default_mixed_case_not_coerced", spaceID: "Default", kibanaVersion: "9.1.0", want: "/s/Default"},
		{name: "dev", spaceID: "dev", kibanaVersion: "9.1.0", want: "/s/dev"},
		{name: "my-space", spaceID: "my-space", kibanaVersion: "9.1.0", want: "/s/my-space"},
		{name: "path_escape", spaceID: "a b", kibanaVersion: "9.1.0", want: "/s/a%20b"},
		{name: "kibana_version_below_9.1.0", spaceID: "dev", kibanaVersion: "8.17.0", want: "", wantWarning: true},
		{name: "kibana_version_9.0.0", spaceID: "dev", kibanaVersion: "9.0.0", want: "", wantWarning: true},
		{name: "kibana_version_9.1.0", spaceID: "dev", kibanaVersion: "9.1.0", want: "/s/dev"},
		{name: "kibana_version_9.2.0", spaceID: "dev", kibanaVersion: "9.2.0", want: "/s/dev"},
		{name: "invalid_kibana_version_string", spaceID: "dev", kibanaVersion: "not-a-semver", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := v1alpha1.Agent{Spec: v1alpha1.AgentSpec{SpaceID: tt.spaceID}}
			fakeRecorder := toolsevents.NewFakeRecorder(10)
			api := newFleetAPI(&net.Dialer{}, agent, connectionSettings{host: "https://kb", version: tt.kibanaVersion}, ulog.Log, fakeRecorder)
			if api.spacePrefix != tt.want {
				t.Errorf("spacePrefix = %q, want %q", api.spacePrefix, tt.want)
			}
			if tt.wantWarning {
				gotEvents := test.ReadAtMostEvents(t, 1, fakeRecorder)
				assert.NotEmpty(t, gotEvents, "should contain warning about incompatible version of Kibana with Spaces")
			}
		})
	}
}

var (
	emptyList                   = `{"items":[]}`
	enrollmentKeySample         = `{"item":{"id":"some-token-id","active":true,"api_key_id":"2y2otIEB7e2EvmgdFYCC","api_key":"some-token","name":"fe2c49b4-a94a-41ba-b6ed-a64c536874e9","policy_id":"a-policy-id","created_at":"2022-06-30T12:48:44.378Z"}}`
	enrollmentKeyListSample     = `{"items":[{"id":"some-token-id","active":true,"api_key_id":"2y2otIEB7e2EvmgdFYCC","api_key":"some-token","name":"fe2c49b4-a94a-41ba-b6ed-a64c536874e9","policy_id":"a-policy-id","created_at":"2022-06-30T12:48:44.378Z"}], "total":1,"page":1,"perPage":20}`
	fleetServerKeySample        = `{"item":{"id":"some-token-id","active":true,"api_key_id":"2y2otIEB7e2EvmgdFYCC","api_key":"fleet-token","name":"fe2c49b4-a94a-41ba-b6ed-a64c536874e9","policy_id":"fleet-policy-id","created_at":"2022-06-30T12:48:44.378Z"}}`
	inactiveEnrollmentKeySample = `{"item":{"id":"some-token-id","active":false,"api_key_id":"2y2otIEB7e2EvmgdFYCC","api_key":"some-token","name":"fe2c49b4-a94a-41ba-b6ed-a64c536874e9","policy_id":"a-policy-id","created_at":"2022-06-30T12:48:44.378Z"}}`
	agentPoliciesSample         = `{"items":[{"id":"fleet-policy-id","namespace":"default","monitoring_enabled":["logs","metrics"],"name":"Default Fleet Server policy","description":"Default Fleet Server agent policy created by Kibana","is_default":false,"is_default_fleet_server":true,"is_preconfigured":true,"status":"active","is_managed":false,"revision":1,"updated_at":"2022-06-30T12:48:35.349Z","updated_by":"system","package_policies":["dcc6e5b3-ea49-4b96-ae39-a1a3b74d849b"],"agents":1},{"id":"f217f7e0-f872-11ec-8bc1-17034ca5bd9f","namespace":"default","monitoring_enabled":["logs","metrics"],"name":"Default policy","description":"Default agent policy created by Kibana","is_default":true,"is_preconfigured":true,"status":"active","is_managed":false,"revision":1,"updated_at":"2022-06-30T12:48:33.323Z","updated_by":"system","package_policies":["8a7a3e75-47fb-4205-8c1c-db69a2c70458"],"agents":3}],"total":2,"page":1,"perPage":20}`
)

func Test_reconcileEnrollmentToken(t *testing.T) {
	asObject := func(raw string) EnrollmentAPIKey {
		var r EnrollmentAPIKeyResult
		require.NoError(t, json.Unmarshal([]byte(raw), &r))
		return r.Item
	}

	type args struct {
		agent  v1alpha1.Agent
		client *k8s.Client
		api    *mockFleetAPI
	}
	tests := []struct {
		name       string
		args       args
		want       EnrollmentAPIKey
		wantErr    bool
		wantEvents []string
	}{
		{
			name: "Agent annotated and fixed policy",
			args: args{
				agent: v1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
						FleetTokenAnnotation: "some-token-id",
					}},
					Spec: v1alpha1.AgentSpec{
						PolicyID: "a-policy-id",
					},
				},
				api: mockFleetResponses(map[request]response{
					{"GET", "/api/fleet/enrollment_api_keys/some-token-id"}: {code: 200, body: enrollmentKeySample},
				}),
			},
			want:       asObject(enrollmentKeySample),
			wantEvents: nil, // PolicyID is provided.
			wantErr:    false,
		},
		{
			name: "Agent annotated and fixed policy non-default space",
			args: args{
				agent: v1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
						FleetTokenAnnotation: "some-token-id",
					}},
					Spec: v1alpha1.AgentSpec{
						PolicyID: "a-policy-id",
						SpaceID:  "dev",
					},
				},
				api: mockFleetResponsesWithSpace(map[request]response{
					{"GET", "/s/dev/api/fleet/enrollment_api_keys/some-token-id"}: {code: 200, body: enrollmentKeySample},
				}, "dev"),
			},
			want:       asObject(enrollmentKeySample),
			wantEvents: nil, // PolicyID is provided.
			wantErr:    false,
		},
		{
			name: "Agent annotated but default policy",
			args: args{
				agent: v1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "agent",
						Namespace: "ns",
						Annotations: map[string]string{
							FleetTokenAnnotation: "some-token-id",
						}},
				},
				api: mockFleetResponses(map[request]response{
					// get all policies
					{"GET", "/api/fleet/agent_policies"}: {code: 200, body: agentPoliciesSample},
					// check annotated api key
					{"GET", "/api/fleet/enrollment_api_keys/some-token-id"}: {code: 200, body: enrollmentKeySample},
					// try to find existing key but there is none
					{"GET", "/api/fleet/enrollment_api_keys"}: {code: 200, body: emptyList},
					// new token because existing key not valid for policy
					{"POST", "/api/fleet/enrollment_api_keys"}: {code: 200, body: enrollmentKeySample},
				}),
			},
			want:       asObject(enrollmentKeySample),
			wantEvents: []string{"Warning Validation spec.PolicyID is empty, spec.PolicyID will become mandatory in a future release"},
			wantErr:    false,
		},
		{
			name: "Agent annotated but token does not exist",
			args: args{
				agent: v1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "agent",
						Namespace: "ns",
						Annotations: map[string]string{
							FleetTokenAnnotation: "invalid-token-id",
						}},
					Spec: v1alpha1.AgentSpec{
						PolicyID: "a-policy-id",
					},
				},
				api: mockFleetResponses(map[request]response{
					{"GET", "/api/fleet/enrollment_api_keys/invalid-token-id"}: {code: 404},
					{"GET", "/api/fleet/enrollment_api_keys"}:                  {code: 200, body: enrollmentKeyListSample},
				}),
			},
			want:       asObject(enrollmentKeySample),
			wantEvents: nil, // PolicyID is provided.
			wantErr:    false,
		},
		{
			name: "Agent annotated but token is invalid",
			args: args{
				agent: v1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "agent",
						Namespace: "ns",
						Annotations: map[string]string{
							FleetTokenAnnotation: "invalid-token-id",
						}},
					Spec: v1alpha1.AgentSpec{},
				},
				api: mockFleetResponses(map[request]response{
					{"GET", "/api/fleet/agent_policies"}:                       {code: 200, body: agentPoliciesSample},
					{"GET", "/api/fleet/enrollment_api_keys/invalid-token-id"}: {code: 200, body: inactiveEnrollmentKeySample},
					{"GET", "/api/fleet/enrollment_api_keys"}:                  {code: 200, body: emptyList},
					{"POST", "/api/fleet/enrollment_api_keys"}:                 {code: 200, body: enrollmentKeySample},
				}),
			},
			want:       asObject(enrollmentKeySample),
			wantEvents: []string{"Warning Validation spec.PolicyID is empty, spec.PolicyID will become mandatory in a future release"},
			wantErr:    false,
		},
		{
			name: "Agent not annotated yet",
			args: args{
				agent: v1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "agent",
						Namespace: "ns",
					},
				},
				api: mockFleetResponses(map[request]response{
					{"POST", "/api/fleet/setup"}:               {code: 200},
					{"GET", "/api/fleet/agent_policies"}:       {code: 200, body: agentPoliciesSample},
					{"GET", "/api/fleet/enrollment_api_keys"}:  {code: 200, body: emptyList},
					{"POST", "/api/fleet/enrollment_api_keys"}: {code: 200, body: enrollmentKeySample},
				}),
			},
			want:       asObject(enrollmentKeySample),
			wantEvents: []string{"Warning Validation spec.PolicyID is empty, spec.PolicyID will become mandatory in a future release"},
			wantErr:    false,
		},
		{
			name: "Error in Fleet API",
			args: args{
				agent: v1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "agent",
						Namespace: "ns",
					},
				},
				api: mockFleetResponses(map[request]response{
					{"POST", "/api/fleet/setup"}:              {code: 200},
					{"GET", "/api/fleet/agent_policies"}:      {code: 200, body: agentPoliciesSample},
					{"GET", "/api/fleet/enrollment_api_keys"}: {code: 500}, // could also be a timeout etc
				}),
			},
			want:       EnrollmentAPIKey{},
			wantEvents: []string{"Warning Validation spec.PolicyID is empty, spec.PolicyID will become mandatory in a future release"},
			wantErr:    true,
		},
		{
			name: "Fleet Server policy and key",
			args: args{
				agent: v1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "agent",
						Namespace: "ns",
						Annotations: map[string]string{
							FleetTokenAnnotation: "some-token-id",
						}},
					Spec: v1alpha1.AgentSpec{
						FleetServerEnabled: true,
					}},
				api: mockFleetResponses(map[request]response{
					// get all policies
					{"GET", "/api/fleet/agent_policies"}: {code: 200, body: agentPoliciesSample},
					// check annotated api key, should be valid
					{"GET", "/api/fleet/enrollment_api_keys/some-token-id"}: {code: 200, body: fleetServerKeySample},
				}),
			},
			want:       asObject(fleetServerKeySample),
			wantEvents: []string{"Warning Validation spec.PolicyID is empty, spec.PolicyID will become mandatory in a future release"},
			wantErr:    false,
		},
		{
			name: "Error in Kubernetes API",
			args: args{
				agent: v1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "agent",
						Namespace: "ns",
					},
					Spec: v1alpha1.AgentSpec{
						FleetServerEnabled: true,
					}},
				client: func() *k8s.Client {
					client := k8s.NewFailingClient(errors.New("boom"))
					return &client
				}(),
				api: mockFleetResponses(map[request]response{
					{"POST", "/api/fleet/setup"}: {code: 200},
					// get all policies
					{"GET", "/api/fleet/agent_policies"}: {code: 200, body: agentPoliciesSample},
					// no token to reuse create a new one
					{"GET", "/api/fleet/enrollment_api_keys"}:  {code: 200, body: emptyList},
					{"POST", "/api/fleet/enrollment_api_keys"}: {code: 200, body: fleetServerKeySample},
				}),
			},
			want:       EnrollmentAPIKey{},
			wantEvents: []string{"Warning Validation spec.PolicyID is empty, spec.PolicyID will become mandatory in a future release"},
			wantErr:    true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var client = k8s.NewFakeClient(&tt.args.agent)
			if tt.args.client != nil {
				client = *tt.args.client
			}
			fakeRecorder := toolsevents.NewFakeRecorder(10)
			params := Params{
				Context:       context.Background(),
				Client:        client,
				EventRecorder: fakeRecorder,
				Agent:         tt.args.agent,
			}
			got, err := reconcileEnrollmentToken(params, tt.args.api.fleetAPI)
			require.Empty(t, tt.args.api.missingRequests())
			if (err != nil) != tt.wantErr {
				t.Errorf("reconcileEnrollmentToken() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if got != tt.want {
				t.Errorf("reconcileEnrollmentToken() got = %v, want %v", got, tt.want)
			}
			gotEvents := test.ReadAtMostEvents(t, len(tt.wantEvents), fakeRecorder)
			assert.Equal(t, tt.wantEvents, gotEvents)
		})
	}
}

type RoundTripFunc func(req *http.Request) *http.Response

func (f RoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req), nil
}

type request struct {
	method string
	path   string
}

type response struct {
	code int
	body string
}

type mockFleetAPI struct {
	fleetAPI
	requests map[request]response
	callLog  map[request]int
}

func (m *mockFleetAPI) missingRequests() []request {
	var missing []request
	for req := range m.requests {
		if _, ok := m.callLog[req]; !ok {
			missing = append(missing, req)
		}
	}
	return missing
}

func mockFleetResponses(rs map[request]response) *mockFleetAPI {
	return mockFleetResponsesWithSpace(rs, "")
}

// mockFleetResponsesWithSpace sets fleetAPI.spacePrefix the same way as newFleetAPI for the given spaceID
// so HTTP paths match Kibana space-scoped Fleet API URLs.
func mockFleetResponsesWithSpace(rs map[request]response, spaceID string) *mockFleetAPI {
	spacePrefix := ""
	if spaceID != "" && spaceID != "default" {
		spacePrefix = "/s/" + url.PathEscape(spaceID)
	}
	callLog := map[request]int{}
	fn := func(req *http.Request) *http.Response {
		r := request{method: req.Method, path: req.URL.Path}
		response, exists := rs[r]
		if exists {
			callLog[r]++
			return &http.Response{
				StatusCode: response.code,
				Body:       io.NopCloser(strings.NewReader(response.body)),
				Request:    req,
			}
		}
		panic(fmt.Sprintf("unexpected request %+v", r))
	}
	return &mockFleetAPI{
		client: &http.Client{
			Transport: RoundTripFunc(fn),
		},
		spacePrefix: spacePrefix,
		log:         ulog.Log,
		callLog:     callLog,
		requests:    rs,
	}
}

func Test_fleetAPI_elasticsearchOutputs(t *testing.T) {
	const (
		esOutput       = `{"type":"elasticsearch","hosts":["https://es:9200"]}`
		esSlashOutput  = `{"type":"elasticsearch","hosts":["https://es:9200/"]}`
		externalOutput = `{"type":"elasticsearch","hosts":["https://external.example.com:9243"]}`
		esCAOutput     = `{"type":"elasticsearch","hosts":["https://es:9200"],"ssl":{"certificate_authorities":["/some/ca.crt"]}}`
		logstash       = `{"type":"logstash","hosts":["logstash:5044"]}`
	)
	tests := []struct {
		name string
		// outputs are the outputs of the compiled policy, by key
		outputs map[string]string
		// exporters are the top-level OTel exporters of the compiled policy, by key
		exporters map[string]string
		// noESURL looks the outputs up without an Elasticsearch URL, instead of the host of the fixtures
		noESURL bool
		// notDeployed makes the compiled policy unavailable at the current revision
		notDeployed bool
		// cached are the outputs stored by a previous reconciliation
		cached fleetOutputs
		// wantCached is true when the cached outputs are returned without reading the compiled policy
		wantCached   bool
		want         fleetOutputs
		wantErr      error
		wantParseErr bool
	}{
		{
			name:    "no Elasticsearch URL",
			outputs: map[string]string{"default": esOutput},
			noESURL: true,
			want:    fleetOutputs{},
		},
		{
			name:    "default output without hosts",
			outputs: map[string]string{"default": `{"type":"elasticsearch"}`},
			want:    fleetOutputs{},
		},
		{
			name:    "default output reaching another cluster",
			outputs: map[string]string{"default": externalOutput},
			want:    fleetOutputs{},
		},
		{
			name:    "reload disabled in an output reaching another cluster",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://external.example.com:9243"],"ssl.certificate_reload.enabled":false}`},
			want:    fleetOutputs{ReloadDisabled: true},
		},
		{
			name:    "default output",
			outputs: map[string]string{"default": esOutput},
			want:    fleetOutputs{CAKeys: []string{"default"}},
		},
		{
			name:    "default and non-default Elasticsearch outputs",
			outputs: map[string]string{"default": esOutput, "es-output": esSlashOutput},
			want:    fleetOutputs{CAKeys: []string{"default", "es-output"}},
		},
		{
			name:    "outputs of integrations",
			outputs: map[string]string{"default": esOutput, "integration-output": esOutput, "external-output": externalOutput},
			want:    fleetOutputs{CAKeys: []string{"default", "integration-output"}},
		},
		{
			name:    "non-Elasticsearch output",
			outputs: map[string]string{"default": esOutput, "logstash-output": logstash},
			want:    fleetOutputs{CAKeys: []string{"default"}},
		},
		{
			name:    "no Elasticsearch output",
			outputs: map[string]string{"logstash-output": logstash},
			want:    fleetOutputs{},
		},
		{
			name:    "no output",
			outputs: map[string]string{},
			want:    fleetOutputs{},
		},
		{
			name:    "Elasticsearch output with its own CAs",
			outputs: map[string]string{"es-ca-output": esCAOutput},
			want:    fleetOutputs{},
		},
		{
			name:    "Elasticsearch output with its own CAs in the advanced configuration",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"ssl.certificate_authorities":["/some/ca.crt"]}`},
			want:    fleetOutputs{},
		},
		{
			name:    "Elasticsearch output with a CA fingerprint in the OTel override",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel.extensions.beatsauth.ssl.ca_trusted_fingerprint":"3b24d33844d1a2f2b4ad9c1d6c8f7e8a9b0c1d2e3f4a5b6c7d8e9f0a1b2c3d4e"}`, "es-output": esOutput},
			want:    fleetOutputs{CAKeys: []string{"es-output"}},
		},
		{
			name:    "Elasticsearch output with CAs in the OTel override",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel":{"extensions":{"beatsauth":{"ssl":{"certificate_authorities":["/some/ca.crt"]}}}}}`, "es-output": esOutput},
			want:    fleetOutputs{CAKeys: []string{"es-output"}},
		},
		{
			name:    "Elasticsearch output with OTel exporter endpoints targeting the related cluster",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel":{"exporter":{"endpoints":["https://es:9200/"]}}}`},
			want:    fleetOutputs{CAKeys: []string{"default"}},
		},
		{
			name:    "Elasticsearch output with OTel exporter endpoints targeting another cluster",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel.exporter.endpoints":["https://external.example.com:9243"]}`, "es-output": esOutput},
			want:    fleetOutputs{CAKeys: []string{"es-output"}},
		},
		{
			name:    "Elasticsearch output with unverified OTel exporter endpoints",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel.exporter.endpoints":"${ES_ENDPOINTS}"}`, "es-output": esOutput},
			want:    fleetOutputs{CAKeys: []string{"es-output"}},
		},
		{
			name:    "Elasticsearch output with empty OTel exporter endpoints",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel.exporter.endpoints":[]}`, "es-output": esOutput},
			want:    fleetOutputs{CAKeys: []string{"es-output"}},
		},
		{
			name:    "Elasticsearch output with OTel exporter endpoint targeting the related cluster",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel.exporter.endpoint":"https://es:9200/"}`},
			want:    fleetOutputs{CAKeys: []string{"default"}},
		},
		{
			name:    "Elasticsearch output with OTel exporter endpoint targeting another cluster",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel.exporter.endpoint":"https://external.example.com:9243"}`, "es-output": esOutput},
			want:    fleetOutputs{CAKeys: []string{"es-output"}},
		},
		{
			name:    "Elasticsearch output with OTel exporter cloudid",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel.exporter.cloudid":"cloud:dXMtZWFzdC0xLmF3cy5mb3VuZC5pbyQ="}`, "es-output": esOutput},
			want:    fleetOutputs{CAKeys: []string{"es-output"}},
		},
		{
			name:    "Elasticsearch output with output-level cloud_id",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"cloud_id":"cloud:dXMtZWFzdC0xLmF3cy5mb3VuZC5pbyQ="}`, "es-output": esOutput},
			want:    fleetOutputs{CAKeys: []string{"es-output"}},
		},
		{
			name:    "Elasticsearch output with output-level cloud.id",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"cloud.id":"cloud:dXMtZWFzdC0xLmF3cy5mb3VuZC5pbyQ="}`, "es-output": esOutput},
			want:    fleetOutputs{CAKeys: []string{"es-output"}},
		},
		{
			name:    "Elasticsearch output with OTel beatsauth endpoints targeting another cluster",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel.extensions.beatsauth.endpoints":["https://external.example.com:9243"]}`, "es-output": esOutput},
			want:    fleetOutputs{CAKeys: []string{"es-output"}},
		},
		{
			name:         "Elasticsearch output with unparseable OTel exporter endpoints",
			outputs:      map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel.exporter.endpoints":[{"invalid":true}]}`, "es-output": esOutput},
			want:         fleetOutputs{ReloadDisabled: true},
			wantParseErr: true,
		},
		{
			// an empty list keeps the system CA roots, the mounted CA would replace them
			name:    "Elasticsearch output with an empty CA list",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"ssl.certificate_authorities":[]}`, "es-output": esOutput},
			want:    fleetOutputs{CAKeys: []string{"es-output"}},
		},
		{
			// the mounted CA would be trusted even if the fingerprint does not match
			name:    "Elasticsearch output with a CA fingerprint",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"ssl.ca_trusted_fingerprint":"3b24d33844d1a2f2b4ad9c1d6c8f7e8a9b0c1d2e3f4a5b6c7d8e9f0a1b2c3d4e"}`, "es-output": esOutput},
			want:    fleetOutputs{CAKeys: []string{"es-output"}},
		},
		{
			name:    "reload disabled in the default output",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"ssl":{"certificate_reload":{"enabled":false}}}`},
			want:    fleetOutputs{ReloadDisabled: true},
		},
		{
			name:    "reload disabled with dotted keys",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"ssl.certificate_reload.enabled":false}`},
			want:    fleetOutputs{ReloadDisabled: true},
		},
		{
			// the beatsauth extension honors the deprecated ssl.restart_on_cert_change setting as a certificate_reload alias
			name:    "restart_on_cert_change disabled",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"ssl.restart_on_cert_change.enabled":false}`},
			want:    fleetOutputs{ReloadDisabled: true},
		},
		{
			name:    "restart_on_cert_change disabled in the OTel override of an output",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel.extensions.beatsauth.ssl.restart_on_cert_change.enabled":false}`},
			want:    fleetOutputs{ReloadDisabled: true},
		},
		{
			name:    "restart_on_cert_change disabled and reload enabled",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"ssl.certificate_reload.enabled":true,"ssl.restart_on_cert_change.enabled":false}`},
			want:    fleetOutputs{CAKeys: []string{"default"}},
		},
		{
			name:    "reload set by a variable",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"ssl.certificate_reload.enabled":"${RELOAD_ENABLED}"}`},
			want:    fleetOutputs{ReloadDisabled: true},
		},
		{
			name:    "reload disabled in the OTel override of an output",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel.extensions.beatsauth.ssl.certificate_reload.enabled":false}`},
			want:    fleetOutputs{ReloadDisabled: true},
		},
		{
			name:    "exporter authenticator overridden in the OTel override of an output",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"otel.exporter.auth.authenticator":"custom_auth"}`},
			want:    fleetOutputs{ReloadDisabled: true},
		},
		{
			name:    "reload disabled in the output of an integration",
			outputs: map[string]string{"default": esOutput, "integration-output": `{"type":"elasticsearch","hosts":["https://es:9200"],"ssl.certificate_reload.enabled":false}`},
			want:    fleetOutputs{ReloadDisabled: true},
		},
		{
			name:    "reload disabled in a remote Elasticsearch output",
			outputs: map[string]string{"default": esOutput, "remote-output": `{"type":"remote_elasticsearch","hosts":["https://external.example.com:9243"],"ssl.certificate_reload.enabled":false}`},
			want:    fleetOutputs{ReloadDisabled: true},
		},
		{
			name:         "remote Elasticsearch output that cannot be unpacked",
			outputs:      map[string]string{"default": esOutput, "remote-output": `{"type":"remote_elasticsearch","hosts":["https://external.example.com:9243"],"ssl":"invalid"}`},
			want:         fleetOutputs{ReloadDisabled: true},
			wantParseErr: true,
		},
		{
			name:    "remote Elasticsearch output targeting the Elasticsearch cluster",
			outputs: map[string]string{"default": esOutput, "remote-output": `{"type":"remote_elasticsearch","hosts":["https://es:9200"]}`},
			want:    fleetOutputs{CAKeys: []string{"default", "remote-output"}},
		},
		{
			name:    "reload disabled in a non-Elasticsearch output",
			outputs: map[string]string{"default": esOutput, "logstash-output": `{"type":"logstash","hosts":["logstash:5044"],"ssl.certificate_reload.enabled":false}`},
			want:    fleetOutputs{CAKeys: []string{"default"}},
		},
		{
			name:         "CA list that cannot be unpacked",
			outputs:      map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"ssl.certificate_authorities":[{"path":"/some/ca.crt"}]}`},
			want:         fleetOutputs{ReloadDisabled: true},
			wantParseErr: true,
		},
		{
			name:         "output that cannot be unpacked",
			outputs:      map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"ssl":"invalid"}`},
			want:         fleetOutputs{ReloadDisabled: true},
			wantParseErr: true,
		},
		{
			name:    "non-Elasticsearch output that cannot be unpacked",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"]}`, "kafka": `{"type":"kafka","hosts":["kafka:9092"],"ssl":"invalid"}`},
			want:    fleetOutputs{CAKeys: []string{"default"}},
		},
		{
			name:    "settings unrelated to reloading",
			outputs: map[string]string{"default": `{"type":"elasticsearch","hosts":["https://es:9200"],"queue.mem.events":4096}`},
			want:    fleetOutputs{CAKeys: []string{"default"}},
		},
		{
			name:      "compiled policy with top-level OTel exporters disables reloading",
			outputs:   map[string]string{"default": esOutput},
			exporters: map[string]string{"elasticsearch/default": `{"endpoints":["https://es:9200"]}`},
			want:      fleetOutputs{ReloadDisabled: true},
		},
		{
			name:      "compiled policy with empty top-level OTel exporters keeps reloading",
			outputs:   map[string]string{"default": esOutput},
			exporters: map[string]string{},
			want:      fleetOutputs{CAKeys: []string{"default"}},
		},
		{
			name:       "cached outputs at the current revision",
			outputs:    map[string]string{"default": esOutput},
			cached:     fleetOutputs{PolicyID: "p", Revision: 3, ESURL: "https://es:9200", CAKeys: []string{"cached"}},
			wantCached: true,
			want:       fleetOutputs{CAKeys: []string{"cached"}},
		},
		{
			name:       "cached outputs with reloading disabled at the current revision",
			outputs:    map[string]string{"default": esOutput},
			cached:     fleetOutputs{PolicyID: "p", Revision: 3, ESURL: "https://es:9200", ReloadDisabled: true},
			wantCached: true,
			want:       fleetOutputs{ReloadDisabled: true},
		},
		{
			name:    "cached outputs at a previous revision",
			outputs: map[string]string{"default": esOutput},
			cached:  fleetOutputs{PolicyID: "p", Revision: 2, ESURL: "https://es:9200", CAKeys: []string{"cached"}},
			want:    fleetOutputs{CAKeys: []string{"default"}},
		},
		{
			name:    "cached outputs from another Kibana or space",
			outputs: map[string]string{"default": esOutput},
			cached:  fleetOutputs{FleetAPI: "https://other-kibana:5601/s/other", PolicyID: "p", Revision: 3, ESURL: "https://es:9200", CAKeys: []string{"cached"}},
			want:    fleetOutputs{CAKeys: []string{"default"}},
		},
		{
			name:    "cached outputs of another policy",
			outputs: map[string]string{"default": esOutput},
			cached:  fleetOutputs{PolicyID: "other", Revision: 3, ESURL: "https://es:9200", CAKeys: []string{"cached"}},
			want:    fleetOutputs{CAKeys: []string{"default"}},
		},
		{
			name:    "cached outputs for another Elasticsearch URL",
			outputs: map[string]string{"default": esOutput},
			cached:  fleetOutputs{PolicyID: "p", Revision: 3, ESURL: "https://other-es:9200", CAKeys: []string{"cached"}},
			want:    fleetOutputs{CAKeys: []string{"default"}},
		},
		{
			name:        "current revision not deployed yet",
			outputs:     map[string]string{"default": esOutput},
			notDeployed: true,
			wantErr:     errPolicyRevisionNotDeployed,
		},
		{
			name:        "current revision not deployed yet with cached outputs of a previous revision",
			outputs:     map[string]string{"default": esOutput},
			notDeployed: true,
			cached:      fleetOutputs{PolicyID: "p", Revision: 2, ESURL: "https://es:9200", CAKeys: []string{"cached"}},
			want:        fleetOutputs{Revision: 2, CAKeys: []string{"cached"}},
		},
		{
			name:        "current revision not deployed yet with cached outputs of another policy",
			outputs:     map[string]string{"default": esOutput},
			notDeployed: true,
			cached:      fleetOutputs{PolicyID: "other", Revision: 2, ESURL: "https://es:9200", CAKeys: []string{"cached"}},
			wantErr:     errPolicyRevisionNotDeployed,
		},
		{
			name:        "current revision not deployed yet with cached outputs for another Elasticsearch URL",
			outputs:     map[string]string{"default": esOutput},
			notDeployed: true,
			cached:      fleetOutputs{PolicyID: "p", Revision: 2, ESURL: "https://other-es:9200", CAKeys: []string{"cached"}},
			wantErr:     errPolicyRevisionNotDeployed,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outputs := make([]string, 0, len(tt.outputs))
			for key, output := range tt.outputs {
				outputs = append(outputs, fmt.Sprintf("%q:%s", key, output))
			}
			exportersField := ""
			if tt.exporters != nil {
				exporters := make([]string, 0, len(tt.exporters))
				for key, exporter := range tt.exporters {
					exporters = append(exporters, fmt.Sprintf("%q:%s", key, exporter))
				}
				exportersField = fmt.Sprintf(`,"exporters":{%s}`, strings.Join(exporters, ","))
			}
			requests := map[request]response{
				{"GET", "/api/fleet/agent_policies/p"}: {code: 200, body: `{"item":{"id":"p","revision":3}}`},
			}
			if !tt.wantCached {
				requests[request{"GET", "/api/fleet/agent_policies/p/full"}] = response{code: 200, body: fmt.Sprintf(`{"item":{"id":"p","revision":3,"inputs":[{"id":"input"}],"outputs":{%s}%s}}`, strings.Join(outputs, ","), exportersField)}
			}
			if tt.notDeployed {
				requests[request{"GET", "/api/fleet/agent_policies/p/full"}] = response{code: 404, body: `{"statusCode":404,"error":"Not Found","message":"Agent policy not found"}`}
			}
			api := mockFleetResponses(requests)
			var gotRevisions []string
			transport := api.client.Transport
			api.client.Transport = RoundTripFunc(func(req *http.Request) *http.Response {
				if req.URL.Path == "/api/fleet/agent_policies/p/full" {
					gotRevisions = append(gotRevisions, req.URL.Query().Get("revision"))
				}
				resp, err := transport.RoundTrip(req)
				require.NoError(t, err)
				return resp
			})
			esURL := "https://es:9200"
			if tt.noESURL {
				esURL = ""
			}
			got, err := api.elasticsearchOutputs(t.Context(), "p", esURL, tt.cached)
			require.Empty(t, api.missingRequests())
			require.ErrorIs(t, err, tt.wantErr)
			if !tt.wantCached {
				require.Equal(t, []string{"3"}, gotRevisions)
			}
			want := tt.want
			if tt.wantErr == nil {
				// the outputs are identified by the policy revision and Elasticsearch URL they were looked up for
				want.PolicyID, want.ESURL = "p", esURL
				if want.Revision == 0 {
					want.Revision = 3
				}
			}
			require.Equal(t, tt.wantParseErr, got.parseErr != nil, "parse error: %v", got.parseErr)
			// the parse error is checked above, the remaining fields are compared as a whole
			got.parseErr = nil
			assert.Equal(t, want, got)
		})
	}
}

func Test_maybeReconcileFleetEnrollment_closesConnections(t *testing.T) {
	tests := []struct {
		name          string
		lookupOutputs bool
		wantPaths     []string
	}{
		{
			name:      "enrollment only",
			wantPaths: []string{"/api/fleet/enrollment_api_keys/token"},
		},
		{
			name:          "enrollment and outputs lookup",
			lookupOutputs: true,
			wantPaths:     []string{"/api/fleet/enrollment_api_keys/token", "/api/fleet/agent_policies/p", "/api/fleet/agent_policies/p/full"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				openConns atomic.Int32
				gotPaths  []string
			)
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPaths = append(gotPaths, r.URL.Path)
				switch r.URL.Path {
				case "/api/fleet/enrollment_api_keys/token":
					_, _ = io.WriteString(w, `{"item":{"id":"token","active":true,"policy_id":"p"}}`)
				case "/api/fleet/agent_policies/p":
					_, _ = io.WriteString(w, `{"item":{"id":"p","revision":3}}`)
				case "/api/fleet/agent_policies/p/full":
					_, _ = io.WriteString(w, `{"item":{"id":"p","revision":3,"outputs":{"default":{"type":"elasticsearch","hosts":["https://es:9200"]}}}}`)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				switch state {
				case http.StateNew:
					openConns.Add(1)
				case http.StateClosed, http.StateHijacked:
					openConns.Add(-1)
				case http.StateActive, http.StateIdle:
				}
			}
			srv.Start()
			defer srv.Close()

			agent := v1alpha1.Agent{
				Name: "agent", Namespace: "ns", Annotations: map[string]string{FleetTokenAnnotation: "token"},
				Spec: v1alpha1.AgentSpec{
					Mode:      v1alpha1.AgentFleetMode,
					PolicyID:  "p",
					KibanaRef: commonv1.ObjectSelector{Name: "kb", Namespace: "ns"},
				},
			}
			for _, assoc := range agent.GetAssociations() {
				if assoc.AssociationType() == commonv1.KibanaAssociationType {
					assoc.SetAssociationConf(&commonv1.AssociationConf{URL: srv.URL, Version: "9.5.0"})
				}
			}
			kb := kbv1.Kibana{
				Name: "kb", Namespace: "ns",
				Status: kbv1.KibanaStatus{DeploymentStatus: commonv1.DeploymentStatus{Health: commonv1.GreenHealth}},
			}
			params := Params{
				Context:       t.Context(),
				Client:        k8s.NewFakeClient(&agent, &kb),
				EventRecorder: toolsevents.NewFakeRecorder(10),
				Agent:         agent,
			}

			results := reconciler.NewResult(params.Context)
			token, _ := maybeReconcileFleetEnrollment(params, tt.lookupOutputs, "https://es:9200", results)
			require.False(t, results.HasError())
			require.False(t, results.HasRequeue())
			require.Equal(t, "token", token.ID)
			require.Equal(t, tt.wantPaths, gotPaths)

			// all the connections opened for the Fleet API requests are closed once the enrollment is reconciled
			require.Eventually(t, func() bool { return openConns.Load() == 0 }, 5*time.Second, 10*time.Millisecond)
		})
	}
}

func Test_maybeReconcileFleetEnrollment_outputsLookupErrors(t *testing.T) {
	tests := []struct {
		name string
		// policyNotFound is true when Fleet does not find the agent policy, otherwise its current revision is not deployed
		policyNotFound bool
		// fullPolicyForbidden is true when the Kibana user is not allowed to read the compiled agent policy
		fullPolicyForbidden bool
		// cachedRevision is the revision of the outputs stored by a previous reconciliation, none if zero
		cachedRevision int
		wantRequeue    bool
		// wantEvents are the expected events, matched as substrings
		wantEvents  []string
		wantOutputs fleetOutputs
	}{
		{
			name:        "no cached outputs: wait for Fleet",
			wantRequeue: true,
			wantEvents:  []string{"Warning Delayed ECK is waiting for Fleet to deploy revision 3 of agent policy p"},
		},
		{
			name:           "cached outputs of a previous revision: reuse them, as the agents still run that revision",
			cachedRevision: 2,
			wantOutputs:    fleetOutputs{PolicyID: "p", Revision: 2, ESURL: "https://es:9200", CAKeys: []string{"default"}},
		},
		{
			name:           "agent policy not found: report the mis-configuration",
			policyNotFound: true,
			wantRequeue:    true,
			wantEvents:     []string{"Warning Unexpected ECK cannot read agent policy p from Fleet. This is likely a mis-configuration."},
		},
		{
			// the Agent rolls on rotation until the outputs can be looked up, which the periodic refresh retries
			name:                "compiled agent policy forbidden: disable certificate reloading",
			fullPolicyForbidden: true,
			wantEvents: []string{"Warning Validation ECK cannot read agent policy p from Fleet, certificate reloading is considered disabled: " +
				"the Kibana user needs read access to Fleet agent policies and integrations."},
			wantOutputs: fleetOutputs{ReloadDisabled: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/fleet/enrollment_api_keys/token":
					_, _ = io.WriteString(w, `{"item":{"id":"token","active":true,"policy_id":"p"}}`)
				case "/api/fleet/agent_policies/p":
					if tt.policyNotFound {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					_, _ = io.WriteString(w, `{"item":{"id":"p","revision":3}}`)
				case "/api/fleet/agent_policies/p/full":
					if tt.fullPolicyForbidden {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					// the current revision of the policy is not deployed
					w.WriteHeader(http.StatusNotFound)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			agent := v1alpha1.Agent{
				Name: "agent", Namespace: "ns", Annotations: map[string]string{FleetTokenAnnotation: "token"},
				Spec: v1alpha1.AgentSpec{
					Mode:      v1alpha1.AgentFleetMode,
					PolicyID:  "p",
					KibanaRef: commonv1.ObjectSelector{Name: "kb", Namespace: "ns"},
				},
			}
			for _, assoc := range agent.GetAssociations() {
				if assoc.AssociationType() == commonv1.KibanaAssociationType {
					assoc.SetAssociationConf(&commonv1.AssociationConf{URL: srv.URL, Version: "9.5.0"})
				}
			}
			objs := []client.Object{&agent, &kbv1.Kibana{
				Name: "kb", Namespace: "ns",
				Status: kbv1.KibanaStatus{DeploymentStatus: commonv1.DeploymentStatus{Health: commonv1.GreenHealth}},
			}}
			if tt.cachedRevision > 0 {
				value, err := json.Marshal(fleetOutputs{FleetAPI: srv.URL, PolicyID: "p", Revision: tt.cachedRevision, ESURL: "https://es:9200", CAKeys: []string{"default"}})
				require.NoError(t, err)
				objs = append(objs, &corev1.Secret{
					Namespace: "ns", Name: ConfigSecretName("agent"), Annotations: map[string]string{FleetOutputsAnnotationName: string(value)}})
			}
			recorder := toolsevents.NewFakeRecorder(10)
			params := Params{
				Context:       t.Context(),
				Client:        k8s.NewFakeClient(objs...),
				EventRecorder: recorder,
				Agent:         agent,
			}

			results := reconciler.NewResult(params.Context)
			_, outputs := maybeReconcileFleetEnrollment(params, true, "https://es:9200", results)
			require.False(t, results.HasError())
			require.Equal(t, tt.wantRequeue, results.HasRequeue())
			if tt.wantOutputs.PolicyID != "" {
				tt.wantOutputs.FleetAPI = srv.URL
			}
			require.Equal(t, tt.wantOutputs, outputs)
			close(recorder.Events)
			var gotEvents []string
			for e := range recorder.Events {
				gotEvents = append(gotEvents, e)
			}
			require.Len(t, gotEvents, len(tt.wantEvents))
			for i, want := range tt.wantEvents {
				require.Contains(t, gotEvents[i], want)
			}
		})
	}
}
