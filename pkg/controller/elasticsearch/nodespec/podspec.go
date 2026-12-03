// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package nodespec

import (
	"context"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"

	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/metadata"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/annotation"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/container"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/defaults"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/hash"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/keystore"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/volume"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/initcontainer"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/keystorepassword"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/label"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/network"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/securitycontext"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/stackconfig"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/stackmon"
	esvolume "github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/volume"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/k8s"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/maps"
)

const (
	defaultFsGroup                    = 1000
	log4j2FormatMsgNoLookupsParamName = "-Dlog4j2.formatMsgNoLookups"
	// ConfigHashAnnotationName is an annotation used to store a hash of the Elasticsearch configuration.
	ConfigHashAnnotationName = "elasticsearch.k8s.elastic.co/config-hash"
)

// Starting 8.0.0, the Elasticsearch container does not run with the root user anymore. As a result,
// we cannot chown the mounted volumes to the right user (id 1000) in an init container.
// Instead, we can rely on Kubernetes `securityContext.fsGroup` feature: by setting it to 1000
// mounted volumes can correctly be accessed by the default container user.
// On some restricted environments (custom PSPs or Openshift), setting the Pod security context
// is forbidden: the user can either set `--set-default-security-context=false`, or override the
// podTemplate securityContext to an empty value.
var minDefaultSecurityContextVersion = version.MinFor(8, 0, 0)

// BuildPodTemplateSpec builds a new PodTemplateSpec for an Elasticsearch node.
func BuildPodTemplateSpec(
	ctx context.Context,
	client k8s.Client,
	es esv1.Elasticsearch,
	nodeSet esv1.NodeSet,
	cfg settings.CanonicalConfig,
	keystoreResources *keystore.Resources,
	setDefaultSecurityContext bool,
	policyConfig stackconfig.PolicyConfig,
	meta metadata.Metadata,
	actualPodsRestartTriggerAnnotationValue string,
	clientAuthenticationRequired bool,
) (corev1.PodTemplateSpec, error) {
	ver, err := version.Parse(es.Spec.Version)
	if err != nil {
		return corev1.PodTemplateSpec{}, err
	}

	downwardAPIVolume := volume.DownwardAPI{}.WithAnnotations(es.HasDownwardNodeLabels())
	volumes, volumeMounts := buildVolumes(es.Name, ver, nodeSet, keystoreResources, downwardAPIVolume, policyConfig.AdditionalVolumes, clientAuthenticationRequired)

	labels, err := buildLabels(es, cfg, nodeSet)
	if err != nil {
		return corev1.PodTemplateSpec{}, err
	}

	defaultContainerPorts := getDefaultContainerPorts(es)

	// now build the initContainers using the effective main container resources as an input
	initContainers, err := initcontainer.NewInitContainers(
		transportCertificatesVolume(esv1.StatefulSet(es.Name, nodeSet.Name)),
		keystoreResources,
		es.DownwardNodeLabels(),
	)
	if err != nil {
		return corev1.PodTemplateSpec{}, err
	}

	builder := defaults.NewPodTemplateBuilder(nodeSet.PodTemplate, esv1.ElasticsearchContainerName)

	if ver.GTE(minDefaultSecurityContextVersion) && setDefaultSecurityContext {
		builder = builder.WithPodSecurityContext(corev1.PodSecurityContext{
			FSGroup: new(int64(defaultFsGroup)),
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		})
	}

	headlessServiceName := HeadlessServiceName(esv1.StatefulSet(es.Name, nodeSet.Name))
	ssetName := esv1.StatefulSet(es.Name, nodeSet.Name)
	nodeSets := esv1.NodeSetList(es.Spec.NodeSets)
	clusterHasZoneAwareness := nodeSets.HasZoneAwareness()
	clusterZoneAwarenessTopologyKey := nodeSets.ZoneAwarenessTopologyKey()

	// We retrieve the ConfigMap that holds the scripts to trigger a Pod restart if it is updated.
	esScripts := &corev1.ConfigMap{}
	if err := client.Get(ctx, types.NamespacedName{Namespace: es.Namespace, Name: esv1.ScriptsConfigMap(es.Name)}, esScripts); err != nil {
		return corev1.PodTemplateSpec{}, err
	}
	pluginsConfig, err := settings.RenderPluginsConfig(es)
	if err != nil {
		return corev1.PodTemplateSpec{}, err
	}
	annotations := buildAnnotations(es, cfg, keystoreResources, getScriptsConfigMapContent(esScripts), pluginsConfig, policyConfig.PolicyAnnotations, actualPodsRestartTriggerAnnotationValue)

	// Attempt to detect if the default data directory is mounted in a volume.
	// If not, it could be a bug, a misconfiguration, or a custom storage configuration that requires the user to
	// explicitly set ReadOnlyRootFilesystem to true.
	enableReadOnlyRootFilesystem := false
	for _, volumeMount := range volumeMounts {
		if volumeMount.Name == esvolume.ElasticsearchDataVolumeName {
			enableReadOnlyRootFilesystem = true
			break
		}
	}

	// build the podTemplate until we have the effective resources configured
	meta = meta.Merge(metadata.Metadata{Labels: labels, Annotations: annotations})
	builder = builder.
		WithLabels(meta.Labels).
		WithAnnotations(meta.Annotations).
		WithDockerImage(es.Spec.Image, container.ImageRepository(container.ElasticsearchImage, ver)).
		WithResourcesAndOverrides(DefaultResources, nodeSet.Resources.ContainerResources()).
		WithTerminationGracePeriod(DefaultTerminationGracePeriodSeconds).
		WithPorts(defaultContainerPorts).
		WithReadinessProbe(*NewReadinessProbe(ver)).
		WithAffinity(DefaultAffinity(es.Name)).
		WithEnv(append(DefaultEnvVars(ver, es.Spec.HTTP, headlessServiceName), zoneAwarenessEnv(nodeSet, clusterHasZoneAwareness, clusterZoneAwarenessTopologyKey)...)...).
		WithVolumes(volumes...).
		WithVolumeMounts(volumeMounts...).
		WithInitContainers(initContainers...).
		// inherit all env vars from main containers to allow Elasticsearch tools that read ES config to work in initContainers
		WithInitContainerDefaults(builder.MainContainer().Env...).
		// set a default security context for both the Containers and the InitContainers
		WithContainersSecurityContext(securitycontext.For(ver, enableReadOnlyRootFilesystem)).
		WithPreStopHook(*NewPreStopHook())

	if keystoreResources != nil && keystoreResources.KeystorePasswordSecretName != "" {
		builder = keystorepassword.InjectKeystorePassword(builder, keystoreResources.KeystorePasswordSecretName)
	}
	spreadConstraints, requiredMatchExpressions := zoneAwarenessSchedulingDirectives(
		nodeSet,
		es.Name,
		ssetName,
		clusterHasZoneAwareness,
		clusterZoneAwarenessTopologyKey,
	)
	builder = builder.
		WithTopologySpreadConstraints(spreadConstraints...).
		WithRequiredNodeAffinityMatchExpressions(requiredMatchExpressions...)

	builder, err = stackmon.WithMonitoring(ctx, client, builder, es, meta, clientAuthenticationRequired)
	if err != nil {
		return corev1.PodTemplateSpec{}, err
	}

	if ver.LT(version.From(7, 2, 0)) {
		// mitigate CVE-2021-44228
		enableLog4JFormatMsgNoLookups(builder)
	}

	return builder.PodTemplate, nil
}

func getDefaultContainerPorts(es esv1.Elasticsearch) []corev1.ContainerPort {
	return []corev1.ContainerPort{
		{Name: es.Spec.HTTP.Protocol(), ContainerPort: network.HTTPPort, Protocol: corev1.ProtocolTCP},
		{Name: "transport", ContainerPort: network.TransportPort, Protocol: corev1.ProtocolTCP},
	}
}

func transportCertificatesVolume(ssetName string) volume.SecretVolume {
	return volume.NewSecretVolumeWithMountPath(
		esv1.StatefulSetTransportCertificatesSecret(ssetName),
		esvolume.TransportCertificatesSecretVolumeName,
		esvolume.TransportCertificatesSecretVolumeMountPath,
	)
}

func buildLabels(
	es esv1.Elasticsearch,
	cfg settings.CanonicalConfig,
	nodeSet esv1.NodeSet,
) (map[string]string, error) {
	// label with version
	ver, err := version.Parse(es.Spec.Version)
	if err != nil {
		return nil, err
	}

	unpackedCfg, err := cfg.Unpack(ver)
	if err != nil {
		return nil, err
	}

	node := unpackedCfg.Node
	podLabels := label.NewPodLabels(
		k8s.ExtractNamespacedName(&es),
		esv1.StatefulSet(es.Name, nodeSet.Name),
		ver, node, es.Spec.HTTP.Protocol(),
	)

	return podLabels, nil
}

func buildAnnotations(
	es esv1.Elasticsearch,
	cfg settings.CanonicalConfig,
	keystoreResources *keystore.Resources,
	scriptsContent string,
	pluginsConfig []byte,
	policyAnnotations map[string]string,
	actualPodsRestartTriggerAnnotationValue string,
) map[string]string {
	// start from our defaults
	annotations := map[string]string{
		annotation.FilebeatModuleAnnotation: "elasticsearch",
	}

	configHash := fnv.New32a()
	// hash of the ES config to rotate the pod on config changes
	hash.WriteHashObject(configHash, cfg)
	// hash of the scripts' content to rotate the pod if the scripts have changed
	_, _ = configHash.Write([]byte(scriptsContent))

	if len(pluginsConfig) > 0 {
		// Elasticsearch only syncs plugins on startup, rotate the pod on plugins changes.
		// Only hashed when set, to keep the hash of clusters without plugins unchanged.
		_, _ = configHash.Write(pluginsConfig)
	}

	if es.HasDownwardNodeLabels() {
		// Hash user-provided labels in their original annotation order for backward compatibility,
		// then append any zone-awareness-derived labels that were not explicitly listed.
		_, _ = configHash.Write([]byte(es.DownwardNodeLabelsHashInput()))
	}

	if keystoreResources != nil {
		// resource version of the secure settings secret to rotate the pod on secure settings change
		_, _ = configHash.Write([]byte(keystoreResources.Hash))
		if keystoreResources.KeystorePasswordSecretHash != "" {
			_, _ = configHash.Write([]byte(keystoreResources.KeystorePasswordSecretHash))
		}
	}

	if !es.Spec.Transport.TLS.SelfSignedEnabled() {
		annotations[esv1.TransportCertDisabledAnnotationName] = "true"
	}

	// if the restart annotation is set, add it to pods' annotations.
	restartTrigger := es.Annotations[esv1.RestartTriggerAnnotation]
	if restartTrigger == "" {
		// if restart annotation is missing but it was previously present on pods,
		// keep the old one, to avoid restarting when the annotation is deleted by user.
		if actualPodsRestartTriggerAnnotationValue != "" {
			restartTrigger = actualPodsRestartTriggerAnnotationValue
		}
	}
	// RestartTriggerAnnotation is not part of the config hash to distinguish between
	// spec changes and pod rotation caused by the restart annotation later on.
	if restartTrigger != "" {
		annotations[esv1.RestartTriggerAnnotation] = restartTrigger
	}

	// set the annotation in place
	annotations[ConfigHashAnnotationName] = fmt.Sprint(configHash.Sum32())

	// set policy annotations
	maps.Merge(annotations, policyAnnotations)

	return annotations
}

// zoneAwarenessEnv returns the zone environment variable when zone awareness is enabled
// at either cluster or NodeSet level. NodeSet-level configuration takes precedence.
func zoneAwarenessEnv(nodeSet esv1.NodeSet, clusterHasZoneAwareness bool, clusterTopologyKey string) []corev1.EnvVar {
	if !clusterHasZoneAwareness {
		return nil
	}

	topologyKey := clusterTopologyKey
	if za := nodeSet.ZoneAwareness; za != nil {
		topologyKey = za.TopologyKeyOrDefault()
	}

	return []corev1.EnvVar{
		{
			Name: settings.EnvZone,
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{
					APIVersion: "v1",
					FieldPath:  fmt.Sprintf("metadata.annotations['%s']", topologyKey),
				},
			},
		},
	}
}

// zoneAwarenessSchedulingDirectives returns topology spread constraints and required
// node affinity expressions derived from NodeSet and cluster zone-awareness settings.
func zoneAwarenessSchedulingDirectives(
	nodeSet esv1.NodeSet,
	clusterName,
	statefulSetName string,
	clusterHasZoneAwareness bool,
	clusterTopologyKey string,
) ([]corev1.TopologySpreadConstraint, []corev1.NodeSelectorRequirement) {
	if nodeSet.ZoneAwareness == nil && clusterHasZoneAwareness {
		// Require nodes that carry the cluster topology key label. The shared init script
		// waits for the corresponding annotation (set by the operator from the node label),
		// so pods must not land on nodes where the label is absent or the init container
		// will deadlock.
		return nil, []corev1.NodeSelectorRequirement{
			{
				Key:      clusterTopologyKey,
				Operator: corev1.NodeSelectorOpExists,
			},
		}
	}
	if nodeSet.ZoneAwareness == nil {
		return nil, nil
	}

	topologyKey := nodeSet.ZoneAwareness.TopologyKeyOrDefault()
	spreadConstraints := []corev1.TopologySpreadConstraint{
		{
			MaxSkew:           1,
			TopologyKey:       topologyKey,
			WhenUnsatisfiable: corev1.DoNotSchedule,
			LabelSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					label.ClusterNameLabelName:     clusterName,
					label.StatefulSetNameLabelName: statefulSetName,
				},
			},
		},
	}

	// If the nodeSet has zone awareness and zones are configured, we want to ensure
	// that the nodeSet is only scheduled on nodes that have the zone values.
	// When zones are not explicitly listed, still require the topology key to exist:
	// the prepare-fs init script waits for a pod annotation derived from this node
	// label, and topology spread constraints alone do not enforce label existence.
	req := corev1.NodeSelectorRequirement{Key: topologyKey, Operator: corev1.NodeSelectorOpExists}
	if len(nodeSet.ZoneAwareness.Zones) > 0 {
		req.Operator = corev1.NodeSelectorOpIn
		req.Values = append([]string(nil), nodeSet.ZoneAwareness.Zones...)
	}
	requiredMatchExpressions := []corev1.NodeSelectorRequirement{req}
	return spreadConstraints, requiredMatchExpressions
}

// enableLog4JFormatMsgNoLookups prepends the JVM parameter `-Dlog4j2.formatMsgNoLookups=true` to the environment variable `ES_JAVA_OPTS`
// in order to mitigate the Log4Shell vulnerability CVE-2021-44228, if it is not yet defined by the user, for
// versions of Elasticsearch before 7.2.0.
func enableLog4JFormatMsgNoLookups(builder *defaults.PodTemplateBuilder) {
	log4j2Param := fmt.Sprintf("%s=true", log4j2FormatMsgNoLookupsParamName)
	for c, esContainer := range builder.PodTemplate.Spec.Containers {
		if esContainer.Name != esv1.ElasticsearchContainerName {
			continue
		}
		currentJvmOpts := ""
		for e, envVar := range esContainer.Env {
			if envVar.Name != settings.EnvEsJavaOpts {
				continue
			}
			currentJvmOpts = envVar.Value
			if !strings.Contains(currentJvmOpts, log4j2FormatMsgNoLookupsParamName) {
				builder.PodTemplate.Spec.Containers[c].Env[e].Value = log4j2Param + " " + currentJvmOpts
			}
		}
		if currentJvmOpts == "" {
			builder.PodTemplate.Spec.Containers[c].Env = append(
				builder.PodTemplate.Spec.Containers[c].Env,
				corev1.EnvVar{Name: settings.EnvEsJavaOpts, Value: log4j2Param},
			)
		}
	}
}

// Get contents of the script ConfigMap to generate config hash, excluding the suspended_pods.txt and the pre-stop
// allocation delay, as they may change over time without requiring a Pod restart.
func getScriptsConfigMapContent(cm *corev1.ConfigMap) string {
	var builder strings.Builder
	var keys []string

	for k := range cm.Data {
		if k != initcontainer.SuspendedHostsFile && k != PreStopAllocationDelayConfigKey {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	for _, k := range keys {
		builder.WriteString(cm.Data[k])
	}
	return builder.String()
}
