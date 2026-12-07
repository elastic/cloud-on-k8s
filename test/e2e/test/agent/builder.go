// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package agent

import (
	"fmt"
	"testing"

	ghodssyaml "github.com/ghodss/yaml"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/rand"
	k8sclient "sigs.k8s.io/controller-runtime/pkg/client"

	agentv1alpha1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/agent/v1alpha1"
	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/agent"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/client"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/pointer"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/cmd/run"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test"
)

const (
	AgentFleetModeRoleName = "elastic-agent-fleet"

	// FleetServerPseudoKind is a lookup key for a version definition.
	// FleetServer has the same CRD as Agent but for testing purposes we want to be able to configure a different image.
	FleetServerPseudoKind = "FleetServer"
)

// Builder to create an Agent
type Builder struct {
	Agent              agentv1alpha1.Agent
	Validations        []ValidationFunc
	ValidationsOutputs []string
	AdditionalObjects  []k8sclient.Object

	MutatedFrom *Builder

	// PodTemplate points to the PodTemplate in spec.DaemonSet or spec.Deployment
	PodTemplate *corev1.PodTemplateSpec

	// Suffix is the suffix that is added to e2e test resources
	Suffix string
}

func (b Builder) ResourceName() string {
	return b.Agent.Name
}

func (b Builder) WithResources(resources corev1.ResourceRequirements) Builder {
	containerIdx := getContainerIndex(agent.ContainerName, b.PodTemplate.Spec.Containers)
	if containerIdx < 0 {
		b.PodTemplate.Spec.Containers = append(
			b.PodTemplate.Spec.Containers,
			corev1.Container{
				Name:      agent.ContainerName,
				Resources: resources,
			},
		)
		return b
	}

	b.PodTemplate.Spec.Containers[containerIdx].Resources = resources
	return b
}

func (b Builder) SkipTest() bool {
	ver := version.MustParse(b.Agent.Spec.Version)
	supportedVersions := version.SupportedAgentVersions

	if b.Agent.Spec.FleetModeEnabled() {
		supportedVersions = version.SupportedFleetModeAgentVersions

		// Kibana bug "index conflict on install policy", https://github.com/elastic/kibana/issues/126611
		if ver.GTE(version.MinFor(8, 0, 0)) && ver.LT(version.MinFor(8, 1, 0)) {
			return true
		}
		// Elastic agent bug "deadlock on startup", https://github.com/elastic/cloud-on-k8s/issues/6331#issuecomment-1478320487
		if ver.GE(version.MinFor(8, 6, 0)) && ver.LT(version.MinFor(8, 7, 0)) {
			return true
		}
	}

	return supportedVersions.WithinRange(ver) != nil
}

// NewBuilderFromAgent creates an Agent builder from an existing Agent config. Sets all additional Builder fields
// appropriately.
func NewBuilderFromAgent(agent *agentv1alpha1.Agent) Builder {
	var podTemplate *corev1.PodTemplateSpec

	switch {
	case agent.Spec.DaemonSet != nil:
		podTemplate = &agent.Spec.DaemonSet.PodTemplate
	case agent.Spec.Deployment != nil:
		podTemplate = &agent.Spec.Deployment.PodTemplate
	case agent.Spec.StatefulSet != nil:
		podTemplate = &agent.Spec.StatefulSet.PodTemplate
	}

	return Builder{
		Agent:       *agent,
		PodTemplate: podTemplate,
	}
}

func NewBuilder(name string) Builder {
	suffix := rand.String(4)
	meta := metav1.ObjectMeta{
		Name:      name,
		Namespace: test.Ctx().ManagedNamespace(0),
		Labels:    map[string]string{run.TestNameLabel: name},
	}

	builder := Builder{
		Agent: agentv1alpha1.Agent{
			ObjectMeta: meta,
			Spec: agentv1alpha1.AgentSpec{
				Version: test.Ctx().ElasticStackVersion,
			},
		},
		Suffix: suffix,
	}.
		WithSuffix(suffix).
		WithLabel(run.TestNameLabel, name).
		WithDaemonSet()
	return builder
}

func (b Builder) DeepCopy() *Builder {
	a := b.Agent.DeepCopy()
	builderCopy := Builder{
		Agent: *a,
	}
	switch {
	case a.Spec.DaemonSet != nil:
		builderCopy.PodTemplate = &builderCopy.Agent.Spec.DaemonSet.PodTemplate
	case a.Spec.Deployment != nil:
		builderCopy.PodTemplate = &builderCopy.Agent.Spec.Deployment.PodTemplate
	case a.Spec.StatefulSet != nil:
		builderCopy.PodTemplate = &builderCopy.Agent.Spec.StatefulSet.PodTemplate
	}
	if b.MutatedFrom != nil {
		builderCopy.MutatedFrom = b.MutatedFrom.DeepCopy()
	}
	return &builderCopy
}

// MoreResourcesForIssue4730 adjusts Agent resource requirements to deal with https://github.com/elastic/elastic-agent/issues/4730.
func (b Builder) MoreResourcesForIssue4730() Builder {
	if b.Agent.Spec.FleetModeEnabled() {
		// Pods running with fleet mode enabled are already running with 1Gi by default.
		return b
	}
	return b.WithResources(
		corev1.ResourceRequirements{
			Limits: map[corev1.ResourceName]resource.Quantity{
				corev1.ResourceMemory: resource.MustParse("756Mi"),
				corev1.ResourceCPU:    resource.MustParse("200m"),
			},
			Requests: map[corev1.ResourceName]resource.Quantity{
				corev1.ResourceMemory: resource.MustParse("756Mi"),
				corev1.ResourceCPU:    resource.MustParse("200m"),
			},
		},
	)
}

type ValidationFunc func(client.Client) error

func (b Builder) WithVersion(version string) Builder {
	b.Agent.Spec.Version = version
	return b
}

func (b Builder) WithMutatedFrom(builder *Builder) Builder {
	b.MutatedFrom = builder
	return b
}

func (b Builder) WithDaemonSet() Builder {
	b.Agent.Spec.DaemonSet = &agentv1alpha1.DaemonSetSpec{}

	// if other types exist, move PodTemplate from them to DaemonSet
	switch {
	case b.Agent.Spec.Deployment != nil:
		b.Agent.Spec.DaemonSet.PodTemplate = b.Agent.Spec.Deployment.PodTemplate
		b.Agent.Spec.Deployment = nil
	case b.Agent.Spec.StatefulSet != nil:
		b.Agent.Spec.DaemonSet.PodTemplate = b.Agent.Spec.StatefulSet.PodTemplate
		b.Agent.Spec.StatefulSet = nil
	}

	b.PodTemplate = &b.Agent.Spec.DaemonSet.PodTemplate

	return b
}

func (b Builder) WithDeployment() Builder {
	b.Agent.Spec.Deployment = &agentv1alpha1.DeploymentSpec{}

	// if other types exist, move PodTemplate from them to Deployment
	switch {
	case b.Agent.Spec.DaemonSet != nil:
		b.Agent.Spec.Deployment.PodTemplate = b.Agent.Spec.DaemonSet.PodTemplate
		b.Agent.Spec.DaemonSet = nil
	case b.Agent.Spec.StatefulSet != nil:
		b.Agent.Spec.Deployment.PodTemplate = b.Agent.Spec.StatefulSet.PodTemplate
		b.Agent.Spec.StatefulSet = nil
	}
	b.PodTemplate = &b.Agent.Spec.Deployment.PodTemplate

	return b
}

func (b Builder) WithDeploymentStrategy(s appsv1.DeploymentStrategy) Builder {
	modifiedBuilder := b
	if b.Agent.Spec.Deployment == nil {
		modifiedBuilder = b.WithDeployment()
	}
	modifiedBuilder.Agent.Spec.Deployment.Strategy = s
	return modifiedBuilder
}

func (b Builder) WithDefaultESValidation(validation ValidationFunc) Builder {
	return b.WithESValidation(validation, "default")
}

func (b Builder) WithESValidation(validation ValidationFunc, outputName string) Builder {
	b.Validations = append(b.Validations, validation)
	b.ValidationsOutputs = append(b.ValidationsOutputs, outputName)

	return b
}

func (b Builder) WithFleetAgentDataStreamsValidation() Builder {
	return b.WithFleetAgentDataStreamsValidationFiltered(nil)
}

// WithFleetAgentDataStreamsValidationFiltered adds data stream validations for elastic-agent
// internal streams. When filter is non-nil it is called for each (type, dataset) pair and only
// streams for which it returns true are validated. When nil, all streams are validated.
func (b Builder) WithFleetAgentDataStreamsValidationFiltered(filter func(dsType, dataset string) bool) Builder {
	v := version.MustParse(test.Ctx().ElasticStackVersion)
	maybeAdd := func(dsType, dataset string) {
		if filter == nil || filter(dsType, dataset) {
			b = b.WithDefaultESValidation(HasWorkingDataStream(dsType, dataset, "default"))
		}
	}
	maybeAdd(LogsType, "elastic_agent")
	maybeAdd(LogsType, "elastic_agent.filebeat")
	maybeAdd(LogsType, "elastic_agent.fleet_server")
	maybeAdd(LogsType, "elastic_agent.metricbeat")
	maybeAdd(MetricsType, "elastic_agent.elastic_agent")
	maybeAdd(MetricsType, "elastic_agent.fleet_server")
	// In 9.5.0+ beats run as OTel receivers and no longer expose the HTTP stats endpoint,
	// so beat/metrics-monitoring is not created and metrics-elastic_agent.metricbeat-default
	// is no longer populated. See https://github.com/elastic/elastic-agent/pull/13411.
	if v.LT(version.MinFor(9, 5, 0)) {
		maybeAdd(MetricsType, "elastic_agent.metricbeat")
	}
	// https://github.com/elastic/cloud-on-k8s/issues/7389
	if v.LT(version.MinFor(8, 12, 0)) {
		maybeAdd(MetricsType, "elastic_agent.filebeat")
	}
	return b
}

func (b Builder) WithElasticsearchRefs(refs ...agentv1alpha1.Output) Builder {
	b.Agent.Spec.ElasticsearchRefs = refs
	return b
}

func (b Builder) WithConfig(config *commonv1.Config) Builder {
	b.Agent.Spec.Config = config
	return b
}

func (b Builder) WithSuffix(suffix string) Builder {
	if suffix != "" {
		b.Agent.ObjectMeta.Name = b.Agent.ObjectMeta.Name + "-" + suffix
	}
	return b
}

func (b Builder) WithNamespace(namespace string) Builder {
	b.Agent.ObjectMeta.Namespace = namespace
	return b
}

func (b Builder) WithRestrictedSecurityContext() Builder {
	b.PodTemplate.Spec.SecurityContext = test.DefaultSecurityContext()

	return b
}

func (b Builder) WithContainerSecurityContext(securityContext corev1.SecurityContext) Builder {
	containerIdx := getContainerIndex(agent.ContainerName, b.PodTemplate.Spec.Containers)
	if containerIdx < 0 {
		b.PodTemplate.Spec.Containers = append(
			b.PodTemplate.Spec.Containers,
			corev1.Container{
				Name:            agent.ContainerName,
				SecurityContext: &securityContext,
			},
		)
		return b
	}

	b.PodTemplate.Spec.Containers[containerIdx].SecurityContext = &securityContext
	return b
}

func getContainerIndex(name string, containers []corev1.Container) int {
	for i := range containers {
		if containers[i].Name == name {
			return i
		}
	}
	return -1
}

func (b Builder) WithLabel(key, value string) Builder {
	if b.Agent.Labels == nil {
		b.Agent.Labels = make(map[string]string)
	}
	b.Agent.Labels[key] = value

	return b
}

func (b Builder) WithAnnotation(key, value string) Builder {
	if b.Agent.Annotations == nil {
		b.Agent.Annotations = make(map[string]string)
	}
	b.Agent.Annotations[key] = value
	return b
}

func (b Builder) WithPodLabel(key, value string) Builder {
	if b.PodTemplate.Labels == nil {
		b.PodTemplate.Labels = make(map[string]string)
	}
	b.PodTemplate.Labels[key] = value

	return b
}

func (b Builder) WithPodTemplateServiceAccount(name string) Builder {
	b.PodTemplate.Spec.ServiceAccountName = name

	return b
}

func (b Builder) WithOpenShiftRoles(clusterRoleNames ...string) Builder {
	if !test.Ctx().OcpCluster {
		return b
	}
	return b.WithRoles(clusterRoleNames...)
}

func (b Builder) WithRoles(clusterRoleNames ...string) Builder {
	resultBuilder := b
	for _, clusterRoleName := range clusterRoleNames {
		resultBuilder = bind(resultBuilder, clusterRoleName)
	}

	return resultBuilder
}

func bind(b Builder, clusterRoleName string) Builder {
	saName := b.PodTemplate.Spec.ServiceAccountName

	if saName == "" {
		saName = fmt.Sprintf("%s-sa", b.Agent.Name)
		b = b.WithPodTemplateServiceAccount(saName)
		sa := &corev1.ServiceAccount{
			Name:      saName,
			Namespace: b.Agent.Namespace,
		}
		b.AdditionalObjects = append(b.AdditionalObjects, sa)
	}

	crb := &rbacv1.ClusterRoleBinding{
		Name: fmt.Sprintf("%s-%s-%s-binding", clusterRoleName, b.Agent.Namespace, b.Agent.Name),
		Subjects: []rbacv1.Subject{
			{
				Kind:      "ServiceAccount",
				Name:      saName,
				Namespace: b.Agent.Namespace,
			},
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     clusterRoleName,
		},
	}

	b.AdditionalObjects = append(b.AdditionalObjects, crb)

	return b
}

func (b Builder) WithSecureSettings(secretNames ...string) Builder {
	for _, secretName := range secretNames {
		b.Agent.Spec.SecureSettings = append(b.Agent.Spec.SecureSettings, commonv1.SecretSource{
			SecretName: secretName,
		})
	}

	return b
}

func (b Builder) WithConfigRef(secretName string) Builder {
	b.Agent.Spec.ConfigRef = &commonv1.ConfigSource{
		SecretName: secretName,
	}

	return b
}

func (b Builder) WithFleetMode() Builder {
	b.Agent.Spec.Mode = agentv1alpha1.AgentFleetMode

	return b
}

func (b Builder) WithFleetServer() Builder {
	b.Agent.Spec.FleetServerEnabled = true
	return b
}

func (b Builder) WithClientAuthenticationRequired() Builder {
	b.Agent.Spec.HTTP.TLS.Client.Authentication = true
	return b
}

func (b Builder) WithEmptyDirDataVolume() Builder {
	b.PodTemplate.Spec.Volumes = append(b.PodTemplate.Spec.Volumes, corev1.Volume{
		Name:     agent.DataVolumeName,
		EmptyDir: &corev1.EmptyDirVolumeSource{},
	})
	return b
}

func (b Builder) WithKibanaRef(ref commonv1.ObjectSelector) Builder {
	b.Agent.Spec.KibanaRef = ref

	return b
}

func (b Builder) WithFleetServerRef(ref commonv1.ObjectSelector) Builder {
	b.Agent.Spec.FleetServerRef.ObjectSelector = ref

	return b
}

func (b Builder) WithFleetServerRefWithClientCert(ref commonv1.ObjectSelector, clientCertSecretName string) Builder {
	b.Agent.Spec.FleetServerRef.ObjectSelector = ref
	b.Agent.Spec.FleetServerRef.ClientCertificateSecretName = clientCertSecretName

	return b
}

func (b Builder) WithPolicyID(policyID string) Builder {
	b.Agent.Spec.PolicyID = policyID

	return b
}

func (b Builder) WithSpaceID(spaceID string) Builder {
	b.Agent.Spec.SpaceID = spaceID

	return b
}

func (b Builder) WithObjects(objs ...k8sclient.Object) Builder {
	b.AdditionalObjects = append(b.AdditionalObjects, objs...)
	return b
}

func (b Builder) WithTLSDisabled(disabled bool) Builder {
	if b.Agent.Spec.HTTP.TLS.SelfSignedCertificate == nil {
		b.Agent.Spec.HTTP.TLS.SelfSignedCertificate = &commonv1.SelfSignedCertificate{}
	} else {
		b.Agent.Spec.HTTP.TLS.SelfSignedCertificate = b.Agent.Spec.HTTP.TLS.SelfSignedCertificate.DeepCopy()
	}
	b.Agent.Spec.HTTP.TLS.SelfSignedCertificate.Disabled = disabled
	return b
}

func (b Builder) Ref() commonv1.ObjectSelector {
	return commonv1.ObjectSelector{
		Name:      b.Agent.Name,
		Namespace: b.Agent.Namespace,
	}
}

func (b Builder) RuntimeObjects() []k8sclient.Object {
	// OpenShift does not only require running as root, the privileged field must also be
	// set to true in order to write in a hostPath volume.
	// Deep-copy before applying OCP modifications so the original builder is not mutated
	// through the shared DaemonSetSpec pointer — phase builders (created via DeepCopy before
	// RuntimeObjects runs) would otherwise miss the modification in UpgradeTestSteps.
	b = b.withOCPSecurityContext().withFleetCheckinBackoff()
	return append(b.AdditionalObjects, &b.Agent)
}

// withFleetCheckinBackoff returns a copy of the builder whose fleet-managed Agent retries failed Fleet check-ins sooner
// than the default backoff (60s to 10m), so that it reconnects quickly once Fleet Server is restarted or its
// certificates are rotated. The backoff settings are supported from 9.2.0. They are added to spec.config, and the Agent
// is left unchanged when it uses spec.configRef or already sets fleet.checkin.
func (b Builder) withFleetCheckinBackoff() Builder {
	if b.Agent.Spec.Mode != agentv1alpha1.AgentFleetMode || b.Agent.Spec.ConfigRef != nil ||
		version.MustParse(b.Agent.Spec.Version).LT(version.MinFor(9, 2, 0)) {
		return b
	}
	data := map[string]any{}
	if b.Agent.Spec.Config != nil && b.Agent.Spec.Config.Data != nil {
		data = b.Agent.Spec.Config.Data
	}
	userCfg, err := settings.NewCanonicalConfigFrom(data)
	if err != nil {
		panic(err)
	}
	if userCfg.HasChildConfig("fleet.checkin") {
		return b
	}
	merged := settings.MustCanonicalConfig(map[string]any{
		"fleet.checkin.request_backoff_init": "5s",
		"fleet.checkin.request_backoff_max":  "30s",
	})
	if err := merged.MergeWith(userCfg); err != nil {
		panic(err)
	}
	var out map[string]any
	if err := merged.Unpack(&out); err != nil {
		panic(err)
	}
	// replace only the config, so that b.PodTemplate keeps pointing at the Pod template of b.Agent
	b.Agent.Spec.Config = &commonv1.Config{Data: out}
	return b
}

// withOCPSecurityContext returns a copy of the builder with the OCP-required privileged
// container security context applied when the pod runs as root on an OCP cluster.
// Only b.Agent is deep-copied to break the shared *DaemonSetSpec pointer; all other
// builder fields (including AdditionalObjects) are preserved via the value receiver copy.
func (b Builder) withOCPSecurityContext() Builder {
	if !test.Ctx().OcpCluster {
		return b
	}
	podSecurityContext := b.getPodSecurityContext()
	if podSecurityContext == nil || podSecurityContext.RunAsUser == nil || *podSecurityContext.RunAsUser != 0 {
		return b
	}
	b.Agent = *b.Agent.DeepCopy()
	switch {
	case b.Agent.Spec.DaemonSet != nil:
		b.PodTemplate = &b.Agent.Spec.DaemonSet.PodTemplate
	case b.Agent.Spec.Deployment != nil:
		b.PodTemplate = &b.Agent.Spec.Deployment.PodTemplate
	case b.Agent.Spec.StatefulSet != nil:
		b.PodTemplate = &b.Agent.Spec.StatefulSet.PodTemplate
	}
	return b.WithContainerSecurityContext(corev1.SecurityContext{
		Privileged: new(true),
		RunAsUser:  new(int64(0)),
	})
}

func (b Builder) getPodSecurityContext() *corev1.PodSecurityContext {
	switch {
	case b.Agent.Spec.Deployment != nil:
		return b.Agent.Spec.Deployment.PodTemplate.Spec.SecurityContext
	case b.Agent.Spec.DaemonSet != nil:
		return b.Agent.Spec.DaemonSet.PodTemplate.Spec.SecurityContext
	case b.Agent.Spec.StatefulSet != nil:
		return b.Agent.Spec.StatefulSet.PodTemplate.Spec.SecurityContext
	default:
		return nil
	}
}

var _ test.Builder = Builder{}
var _ test.Subject = Builder{}

func (b Builder) NSN() types.NamespacedName {
	return k8s.ExtractNamespacedName(&b.Agent)
}

func (b Builder) Kind() string {
	return agentv1alpha1.Kind
}

func (b Builder) Spec() any {
	return b.Agent.Spec
}

func (b Builder) Count() int32 {
	switch {
	case b.Agent.Spec.Deployment != nil:
		return pointer.Int32OrDefault(b.Agent.Spec.Deployment.Replicas, 1)
	case b.Agent.Spec.StatefulSet != nil:
		return pointer.Int32OrDefault(b.Agent.Spec.StatefulSet.Replicas, 1)
	default:
		return 0
	}
}

func (b Builder) ServiceName() string {
	return b.Agent.Name + "-agent-http"
}

func (b Builder) ListOptions() []k8sclient.ListOption {
	return test.AgentPodListOptions(b.Agent.Namespace, b.Agent.Name)
}

func ApplyYamls(t *testing.T, b Builder, configYaml, podTemplateYaml string) Builder {
	t.Helper()
	if configYaml != "" {
		b.Agent.Spec.Config = &commonv1.Config{}
		err := settings.MustParseConfig([]byte(configYaml)).Unpack(&b.Agent.Spec.Config.Data)
		require.NoError(t, err)
	}

	if podTemplateYaml != "" {
		// use ghodss as settings package has issues with unpacking volumes part of the yamls
		err := ghodssyaml.Unmarshal([]byte(podTemplateYaml), b.PodTemplate)
		require.NoError(t, err)
	}

	return b
}

func ToOutput(selector commonv1.ObjectSelector, outputName string) agentv1alpha1.Output {
	return agentv1alpha1.Output{
		ObjectSelector: selector,
		OutputName:     outputName,
	}
}

func ToOutputWithClientCert(selector commonv1.ObjectSelector, clientCertSecretName, outputName string) agentv1alpha1.Output {
	return agentv1alpha1.Output{
		ObjectSelector:              selector,
		ClientCertificateSecretName: clientCertSecretName,
		OutputName:                  outputName,
	}
}
