// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package elasticsearch

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/rand"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/structured-merge-diff/v7/fieldpath"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	esv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/elasticsearch/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/container"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/version"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/elasticsearch/volume"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/cmd/run"
	"github.com/elastic/cloud-on-k8s/v3/test/e2e/test"
)

// defaultMutationToleratedFailures is the number of continuous health checks failures tolerated during a mutation.
// With checks running every test.DefaultRetryDelay (3s), this allows ~60s of cumulative unhealthy time to account
// for new shards being allocated to a restarting node (see https://github.com/elastic/cloud-on-k8s/issues/8267).
const defaultMutationToleratedFailures = 20

func ESPodTemplate(resources corev1.ResourceRequirements) corev1.PodTemplateSpec {
	return corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{
			SecurityContext: test.DefaultSecurityContext(),
			Containers: []corev1.Container{
				{
					Name:      esv1.ElasticsearchContainerName,
					Resources: resources,
				},
			},
		},
	}
}

// Builder to create Elasticsearch clusters
type Builder struct {
	Elasticsearch esv1.Elasticsearch

	MutatedFrom *Builder

	// expectedElasticsearch is used to compare the deployed resources with the expected ones. This is only to be used in
	// situations where the Elasticsearch resource is modified by an external mechanism, like the autoscaling controller.
	// In such a situation the actual resources may diverge from what was originally specified in the builder.
	expectedElasticsearch *esv1.Elasticsearch

	GlobalCA bool

	mutationToleratedChecksFailureCount int

	skipSpecOwnership bool

	// allowedOwnedFields is the fieldpath.Set of spec paths the operator is permitted to own.
	// Set via CheckFieldOwnershipWithAllowed; used by CheckK8sTestSteps when non-nil.
	allowedOwnedFields *fieldpath.Set

	httpShutdownGracePeriod string
}

func (b Builder) ResourceName() string {
	return b.Elasticsearch.Name
}

func (b Builder) DeepCopy() *Builder {
	es := b.Elasticsearch.DeepCopy()
	builderCopy := Builder{
		Elasticsearch: *es,
	}
	if b.expectedElasticsearch != nil {
		builderCopy.expectedElasticsearch = b.expectedElasticsearch.DeepCopy()
	}
	if b.MutatedFrom != nil {
		builderCopy.MutatedFrom = b.MutatedFrom.DeepCopy()
	}
	builderCopy.GlobalCA = b.GlobalCA
	builderCopy.mutationToleratedChecksFailureCount = b.mutationToleratedChecksFailureCount
	builderCopy.skipSpecOwnership = b.skipSpecOwnership
	if b.allowedOwnedFields != nil {
		builderCopy.allowedOwnedFields = b.allowedOwnedFields.Copy()
	}
	builderCopy.httpShutdownGracePeriod = b.httpShutdownGracePeriod
	return &builderCopy
}

// WithAutoscalerManagedNodeset declares which resource dimensions the autoscaler is permitted to
// own for the given nodeSet. count is always included. cpu, memory, and storage each correspond to
// the resource ranges in the autoscaling policy. The resulting fields are merged into any previously
// registered allowed fields (prior calls are not cleared), and the accumulated set is used by
// CheckK8sTestSteps to assert that the operator does not claim ownership of any field outside it.
func (b Builder) WithAutoscalerManagedNodeset(nodeSetName string, cpu, memory, storage bool) Builder {
	b.skipSpecOwnership = false
	var set *fieldpath.Set
	if b.allowedOwnedFields != nil {
		set = b.allowedOwnedFields.Copy()
	} else {
		set = fieldpath.NewSet()
	}
	nsKey := fieldpath.KeyElementByFields("name", nodeSetName)
	set.Insert(fieldpath.MakePathOrDie("spec", "nodeSets", nsKey, "count"))
	if cpu {
		set.Insert(fieldpath.MakePathOrDie("spec", "nodeSets", nsKey, "resources", "limits", "cpu"))
		set.Insert(fieldpath.MakePathOrDie("spec", "nodeSets", nsKey, "resources", "requests", "cpu"))
	}
	if memory {
		set.Insert(fieldpath.MakePathOrDie("spec", "nodeSets", nsKey, "resources", "limits", "memory"))
		set.Insert(fieldpath.MakePathOrDie("spec", "nodeSets", nsKey, "resources", "requests", "memory"))
	}
	if storage {
		set.Insert(fieldpath.MakePathOrDie("spec", "nodeSets", nsKey, "resources", "storage"))
	}
	return b.WithOwnershipCheckAndAllowedFields(set)
}

// WithOwnershipCheckAndAllowedFields sets the fieldpath.Set of spec paths the operator is
// permitted to own. When set, CheckK8sTestSteps permits those paths in its ownership assertion.
func (b Builder) WithOwnershipCheckAndAllowedFields(allowed *fieldpath.Set) Builder {
	if allowed == nil {
		b.allowedOwnedFields = nil
	} else {
		b.allowedOwnedFields = allowed.Copy()
	}
	return b
}

func (b Builder) GetExpectedElasticsearch() esv1.Elasticsearch {
	if b.expectedElasticsearch != nil {
		return b.build(*b.expectedElasticsearch)
	}
	return b.buildElasticsearch()
}

var _ test.Builder = Builder{}

func (b Builder) SkipTest() bool {
	return false
}

func NewBuilder(name string) Builder {
	return newBuilder(name, rand.String(4))
}

func NewBuilderWithoutSuffix(name string) Builder {
	return newBuilder(name, "")
}

func newBuilder(name, randSuffix string) Builder {
	meta := metav1.ObjectMeta{
		Name:      name,
		Namespace: test.Ctx().ManagedNamespace(0),
		Labels:    map[string]string{run.TestNameLabel: name},
	}
	return Builder{
		Elasticsearch: esv1.Elasticsearch{
			ObjectMeta: meta,
		},
	}.
		WithVersion(test.Ctx().ElasticStackVersion).
		WithSuffix(randSuffix).
		WithLabel(run.TestNameLabel, name)
}

func (b Builder) WithAnnotation(key, value string) Builder {
	if b.Elasticsearch.ObjectMeta.Annotations == nil {
		b.Elasticsearch.ObjectMeta.Annotations = make(map[string]string)
	}
	b.Elasticsearch.ObjectMeta.Annotations[key] = value
	return b
}

func (b Builder) WithSuffix(suffix string) Builder {
	if suffix != "" {
		b.Elasticsearch.ObjectMeta.Name = b.Elasticsearch.ObjectMeta.Name + "-" + suffix
	}
	return b
}

func (b Builder) LocalRef() commonv1.LocalObjectSelector {
	return commonv1.LocalObjectSelector{
		Name:      b.Elasticsearch.Name,
		Namespace: b.Elasticsearch.Namespace,
	}
}

func (b Builder) Ref() commonv1.ObjectSelector {
	return commonv1.ObjectSelector{
		Name:      b.Elasticsearch.Name,
		Namespace: b.Elasticsearch.Namespace,
	}
}

// WithRestrictedSecurityContext helps to enforce a restricted security context on the objects.
func (b Builder) WithRestrictedSecurityContext() Builder {
	for idx := range b.Elasticsearch.Spec.NodeSets {
		node := &b.Elasticsearch.Spec.NodeSets[idx]
		node.PodTemplate.Spec.SecurityContext = test.DefaultSecurityContext()
	}
	return b
}

func (b Builder) WithRemoteCluster(remoteEs Builder) Builder {
	b.Elasticsearch.Spec.RemoteClusters = append(b.Elasticsearch.Spec.RemoteClusters,
		esv1.RemoteCluster{
			Name:             remoteEs.Ref().Name,
			ElasticsearchRef: remoteEs.LocalRef(),
		})
	return b
}

func (b Builder) WithRemoteClusterAPIKey(remoteEs Builder, apiKey *esv1.RemoteClusterAPIKey) Builder {
	b.Elasticsearch.Spec.RemoteClusters = append(b.Elasticsearch.Spec.RemoteClusters,
		esv1.RemoteCluster{
			Name:             remoteEs.Ref().Name,
			ElasticsearchRef: remoteEs.LocalRef(),
			APIKey:           apiKey,
		})
	return b
}

func (b Builder) WithRemoteClusterServer() Builder {
	b.Elasticsearch.Spec.RemoteClusterServer.Enabled = true
	return b
}

func (b Builder) WithNamespace(namespace string) Builder {
	b.Elasticsearch.ObjectMeta.Namespace = namespace
	return b
}

func (b Builder) WithVersion(version string) Builder {
	b.Elasticsearch.Spec.Version = version
	if strings.HasSuffix(version, "-SNAPSHOT") {
		// Pinning a digest ensures all ES nodes in the test cluster pull the exact same SNAPSHOT image, even if the tag is overwritten between node rollouts.
		image := container.ElasticsearchImage
		if suffix := test.Ctx().ContainerSuffix; suffix != "" {
			image = container.Image(string(image) + suffix)
		}
		b.Elasticsearch.Spec.Image = test.WithDigestOrDie(image, version)
	} else {
		// reset the image in case the builder was set to a SNAPSHOT version at some point
		b.Elasticsearch.Spec.Image = ""
	}
	return b
}

func (b Builder) WithHTTPLoadBalancer() Builder {
	b.Elasticsearch.Spec.HTTP.Service.Spec.Type = corev1.ServiceTypeLoadBalancer
	return b
}

func (b Builder) WithTLSDisabled(disabled bool) Builder {
	if b.Elasticsearch.Spec.HTTP.TLS.SelfSignedCertificate == nil {
		b.Elasticsearch.Spec.HTTP.TLS.SelfSignedCertificate = &commonv1.SelfSignedCertificate{}
	} else {
		b.Elasticsearch.Spec.HTTP.TLS.SelfSignedCertificate = b.Elasticsearch.Spec.HTTP.TLS.SelfSignedCertificate.DeepCopy()
	}
	b.Elasticsearch.Spec.HTTP.TLS.SelfSignedCertificate.Disabled = disabled
	return b
}

func (b Builder) WithHTTPSAN(ip string) Builder {
	b.Elasticsearch.Spec.HTTP.TLS.SelfSignedCertificate = &commonv1.SelfSignedCertificate{
		SubjectAlternativeNames: []commonv1.SubjectAlternativeName{{IP: ip}},
	}
	return b
}

func (b Builder) WithCustomTransportCA(name string) Builder {
	b.Elasticsearch.Spec.Transport.TLS.Certificate.SecretName = name
	return b
}

func (b Builder) WithCustomHTTPCerts(name string) Builder {
	b.Elasticsearch.Spec.HTTP.TLS.Certificate.SecretName = name
	return b
}

func (b Builder) WithClientAuthenticationRequired() Builder {
	b.Elasticsearch.Spec.HTTP.TLS.Client.Authentication = true
	return b
}

func (b Builder) WithSkipSpecOwnership() Builder {
	b.skipSpecOwnership = true
	return b
}

func (b Builder) WithGlobalCA(v bool) Builder {
	b.GlobalCA = v
	return b
}

// -- ES Nodes

func (b Builder) WithNoESTopology() Builder {
	b.Elasticsearch.Spec.NodeSets = []esv1.NodeSet{}
	return b
}

func (b Builder) WithESMasterNodes(count int, resources corev1.ResourceRequirements) Builder {
	return b.WithNodeSet(esv1.NodeSet{
		Name:  "master",
		Count: int32(count), //nolint:gosec // G115: node count cannot realistically overflow int32
		Config: &commonv1.Config{
			Data: MasterRoleCfg(b.Elasticsearch.Spec.Version),
		},
		PodTemplate: ESPodTemplate(resources),
	})
}

func (b Builder) WithESDataNodes(count int, resources corev1.ResourceRequirements) Builder {
	return b.WithNodeSet(esv1.NodeSet{
		Name:  "data",
		Count: int32(count), //nolint:gosec // G115: node count cannot realistically overflow int32
		Config: &commonv1.Config{
			Data: DataRoleCfg(b.Elasticsearch.Spec.Version),
		},
		PodTemplate: ESPodTemplate(resources),
	})
}

func (b Builder) WithNamedESDataNodes(count int, name string, resources corev1.ResourceRequirements) Builder {
	return b.WithNodeSet(esv1.NodeSet{
		Name:  name,
		Count: int32(count), //nolint:gosec // G115: node count cannot realistically overflow int32
		Config: &commonv1.Config{
			Data: DataRoleCfg(b.Elasticsearch.Spec.Version),
		},
		PodTemplate: ESPodTemplate(resources),
	})
}

func (b Builder) WithESMasterDataNodes(count int, resources corev1.ResourceRequirements) Builder {
	return b.WithNodeSet(esv1.NodeSet{
		Name:        "masterdata",
		Count:       int32(count), //nolint:gosec // G115: node count cannot realistically overflow int32
		PodTemplate: ESPodTemplate(resources),
	})
}

func (b Builder) WithESCoordinatingNodes(count int, resources corev1.ResourceRequirements) Builder {
	cfg := map[string]any{}
	v := version.MustParse(b.Elasticsearch.Spec.Version)

	if v.GTE(version.From(7, 9, 0)) {
		cfg[esv1.NodeRoles] = []string{}
	} else {
		cfg[esv1.NodeMaster] = false
		cfg[esv1.NodeData] = false
		cfg[esv1.NodeIngest] = false
		cfg[esv1.NodeML] = false

		if v.GTE(version.From(7, 3, 0)) {
			cfg[esv1.NodeVotingOnly] = false
		}

		if v.GTE(version.From(7, 7, 0)) {
			cfg[esv1.NodeTransform] = false
			cfg[esv1.NodeRemoteClusterClient] = false
		}
	}

	return b.WithNodeSet(esv1.NodeSet{
		Name:  "coordinating",
		Count: int32(count), //nolint:gosec // G115: node count cannot realistically overflow int32
		Config: &commonv1.Config{
			Data: cfg,
		},
		PodTemplate: ESPodTemplate(resources),
	})
}

func (b Builder) WithExpectedNodeSets(nodeSets ...esv1.NodeSet) Builder {
	builderCopy := b.DeepCopy()
	for _, nodeSet := range nodeSets {
		builderCopy.WithNodeSet(nodeSet)
	}
	b.expectedElasticsearch = &builderCopy.Elasticsearch
	return b
}

func (b Builder) WithNodeSet(nodeSet esv1.NodeSet) Builder {
	// Make sure the config specifies "node.store.allow_mmap: false".
	// We disable mmap to avoid having to set the vm.max_map_count sysctl on test k8s nodes.
	if nodeSet.Config == nil {
		nodeSet.Config = &commonv1.Config{Data: map[string]any{}}
	}
	nodeSet.Config.Data["node.store.allow_mmap"] = false
	// helpful to debug test failures with red cluster health
	nodeSet.Config.Data["logger.org.elasticsearch.cluster.service.MasterService"] = "trace"

	// Propagates test-name label from top level resource.
	// Can be removed when https://github.com/elastic/cloud-on-k8s/issues/2652 is implemented.
	if nodeSet.PodTemplate.Labels == nil {
		nodeSet.PodTemplate.Labels = map[string]string{}
	}
	nodeSet.PodTemplate.Labels[run.TestNameLabel] = b.Elasticsearch.Labels[run.TestNameLabel]

	// If a nodeSet with the same name already exists, remove it
	for i := range b.Elasticsearch.Spec.NodeSets {
		if b.Elasticsearch.Spec.NodeSets[i].Name == nodeSet.Name {
			b.Elasticsearch.Spec.NodeSets[i] = nodeSet
			return b.WithDefaultPersistentVolumes().WithPreStopAdditionalWaitSeconds(0)
		}
	}

	b.Elasticsearch.Spec.NodeSets = append(b.Elasticsearch.Spec.NodeSets, nodeSet)
	return b.WithDefaultPersistentVolumes().WithPreStopAdditionalWaitSeconds(0)
}

func (b Builder) WithoutAllowMMAP() Builder {
	builderCopy := b.DeepCopy()
	for i := range builderCopy.Elasticsearch.Spec.NodeSets {
		if builderCopy.Elasticsearch.Spec.NodeSets[i].Config == nil {
			builderCopy.Elasticsearch.Spec.NodeSets[i].Config = &commonv1.Config{}
			continue
		}
		delete(builderCopy.Elasticsearch.Spec.NodeSets[i].Config.Data, "node.store.allow_mmap")
	}
	return *builderCopy
}

func (b Builder) WithESSecureSettings(secretNames ...string) Builder {
	refs := make([]commonv1.SecretSource, 0, len(secretNames))
	for i := range secretNames {
		refs = append(refs, commonv1.SecretSource{SecretName: secretNames[i]})
	}
	b.Elasticsearch.Spec.SecureSettings = refs
	return b
}

func (b Builder) WithVolumeClaimDeletePolicy(policy esv1.VolumeClaimDeletePolicy) Builder {
	b.Elasticsearch.Spec.VolumeClaimDeletePolicy = policy
	return b
}

func (b Builder) WithEmptyDirVolumes() Builder {
	for i := range b.Elasticsearch.Spec.NodeSets {
		// remove any default claim
		b.Elasticsearch.Spec.NodeSets[i].VolumeClaimTemplates = nil
		// setup an EmptyDir for the data volume
		b.Elasticsearch.Spec.NodeSets[i].PodTemplate.Spec.Volumes = []corev1.Volume{
			{
				Name:     volume.ElasticsearchDataVolumeName,
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		}
	}
	return b
}

// WithSecretVolumeMountForElasticsearch appends a Secret-backed volume and mounts it read-only on the Elasticsearch
// container for every node set. Call after WithEmptyDirVolumes (or any setup that defines pod volumes) so the secret
// volume is merged with existing volumes. The Secret must exist in the namespace before pods are scheduled.
func (b Builder) WithSecretVolumeMountForElasticsearch(volumeName, secretName, mountPath string) Builder {
	// 0440 is required as any mode with world readable bits are rejected.
	defaultMode := int32(0o440)
	for i := range b.Elasticsearch.Spec.NodeSets {
		ns := &b.Elasticsearch.Spec.NodeSets[i].PodTemplate.Spec
		ns.Volumes = append(ns.Volumes, corev1.Volume{
			Name: volumeName,
			Secret: &corev1.SecretVolumeSource{
				SecretName:  secretName,
				DefaultMode: &defaultMode,
			},
		})
		for j := range ns.Containers {
			if ns.Containers[j].Name != esv1.ElasticsearchContainerName {
				continue
			}
			ns.Containers[j].VolumeMounts = append(ns.Containers[j].VolumeMounts, corev1.VolumeMount{
				Name:      volumeName,
				ReadOnly:  true,
				MountPath: mountPath,
			})
		}
	}
	return b
}

func (b Builder) WithDefaultPersistentVolumes() Builder {
	storageClass := test.DefaultStorageClass
	for i := range b.Elasticsearch.Spec.NodeSets {
		for _, existing := range b.Elasticsearch.Spec.NodeSets[i].VolumeClaimTemplates {
			if existing.Name == volume.ElasticsearchDataVolumeName {
				// already defined, don't set our defaults
				goto next
			}
		}

		// setup default claim with the custom storage class
		b.Elasticsearch.Spec.NodeSets[i].VolumeClaimTemplates = append(b.Elasticsearch.Spec.NodeSets[i].VolumeClaimTemplates,
			corev1.PersistentVolumeClaim{
				Name: volume.ElasticsearchDataVolumeName,
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{
						corev1.ReadWriteOnce,
					},
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{
							// 2Gi fits a copy of the ELSER model (~660MB) on each node with room to spare.
							// With an enterprise license, Kibana deploys ELSER at startup for the Security AI Assistant
							// product documentation (elastic/kibana#199694), and ES stores it in the
							// .ml-inference-native-* index. With 1Gi volumes its replica cannot be allocated: the cluster
							// stays yellow and rolling restarts stop before restarting the node holding the primary.
							corev1.ResourceStorage: resource.MustParse("2Gi"),
						},
					},
					StorageClassName: &storageClass,
				},
			})

	next:
	}
	return b
}

func (b Builder) WithPodTemplate(pt corev1.PodTemplateSpec) Builder {
	if pt.Labels == nil {
		pt.Labels = make(map[string]string)
	}
	pt.Labels[run.TestNameLabel] = b.Elasticsearch.Labels[run.TestNameLabel]
	for i := range b.Elasticsearch.Spec.NodeSets {
		b.Elasticsearch.Spec.NodeSets[i].PodTemplate = pt
	}
	return b
}

func (b Builder) WithAdditionalConfig(nodeSetCfg map[string]map[string]any) Builder {
	newNodeSets := make([]esv1.NodeSet, 0, len(b.Elasticsearch.Spec.NodeSets))
	for _, n := range b.Elasticsearch.Spec.NodeSets {
		if cfg, exists := nodeSetCfg[n.Name]; exists {
			newCfg := n.Config.DeepCopy()
			maps.Copy(newCfg.Data, cfg)
			n.Config = newCfg
		}
		newNodeSets = append(newNodeSets, n)
	}
	b.Elasticsearch.Spec.NodeSets = newNodeSets
	return b
}

// WithHTTPShutdownGracePeriod sets http.shutdown_grace_period on all node sets when building the Elasticsearch
// resource. From 8.14.0, a stopping node waits for the HTTP requests in flight with no time limit by default, so long
// polls such as those of Fleet Server hold each node restart until the Pod termination grace period ends. Earlier
// versions are left unchanged. Passing an empty string leaves the setting unset.
func (b Builder) WithHTTPShutdownGracePeriod(period string) Builder {
	b.httpShutdownGracePeriod = period
	return b
}

func (b Builder) buildElasticsearch() esv1.Elasticsearch {
	return b.build(b.Elasticsearch)
}

func (b Builder) build(es esv1.Elasticsearch) esv1.Elasticsearch {
	return applyHTTPShutdownGracePeriod(es, b.httpShutdownGracePeriod)
}

func applyHTTPShutdownGracePeriod(es esv1.Elasticsearch, period string) esv1.Elasticsearch {
	if period == "" || version.MustParse(es.Spec.Version).LT(version.MinFor(8, 14, 0)) {
		return es
	}
	gracePeriodCfg := settings.MustNewSingleValue("http.shutdown_grace_period", period)
	newNodeSets := slices.Clone(es.Spec.NodeSets)
	for i := range newNodeSets {
		data := map[string]any{}
		if newNodeSets[i].Config != nil && newNodeSets[i].Config.Data != nil {
			data = newNodeSets[i].Config.Data
		}
		nodeCfg, err := settings.NewCanonicalConfigFrom(data)
		if err != nil {
			panic(err)
		}
		if err := nodeCfg.MergeWith(gracePeriodCfg); err != nil {
			panic(err)
		}
		var out map[string]any
		if err := nodeCfg.Unpack(&out); err != nil {
			panic(err)
		}
		newNodeSets[i].Config = &commonv1.Config{Data: out}
	}
	es.Spec.NodeSets = newNodeSets
	return es
}

func (b Builder) WithChangeBudget(maxSurge, maxUnavailable int32) Builder {
	b.Elasticsearch.Spec.UpdateStrategy.ChangeBudget = esv1.ChangeBudget{
		MaxSurge:       new(maxSurge),
		MaxUnavailable: new(maxUnavailable),
	}
	return b
}

func (b Builder) WithMutatedFrom(builder *Builder) Builder {
	b.MutatedFrom = builder
	return b
}

func (b Builder) WithEnvironmentVariable(name, value string) Builder {
	for i, nodeSet := range b.Elasticsearch.Spec.NodeSets {
		for j, container := range nodeSet.PodTemplate.Spec.Containers {
			var update bool
			for k, e := range container.Env {
				if e.Name == name {
					container.Env[k].Value = value
					update = true
				}
			}
			if !update {
				container.Env = append(container.Env, corev1.EnvVar{Name: name, Value: value})
			}
			b.Elasticsearch.Spec.NodeSets[i].PodTemplate.Spec.Containers[j].Env = container.Env
		}
	}
	return b
}

// WithPreStopAdditionalWaitSeconds updates the PRE_STOP_ADDITIONAL_WAIT_SECONDS environment variable in the Elasticsearch container.
// It can be used to speed up the test by shortening the pre-stop hook runtime.
// Don't use if you want to test that Elasticsearch is not dropping connections.
func (b Builder) WithPreStopAdditionalWaitSeconds(s int32) Builder {
	for i := range b.Elasticsearch.Spec.NodeSets {
		containers := b.Elasticsearch.Spec.NodeSets[i].PodTemplate.Spec.Containers
		if len(containers) == 0 {
			b.Elasticsearch.Spec.NodeSets[i].PodTemplate.Spec.Containers = []corev1.Container{
				{
					Name: "elasticsearch",
				},
			}
		}
	}
	return b.WithEnvironmentVariable("PRE_STOP_ADDITIONAL_WAIT_SECONDS", fmt.Sprintf("%d", s))
}

func (b Builder) WithLabel(key, value string) Builder {
	if b.Elasticsearch.Labels == nil {
		b.Elasticsearch.Labels = make(map[string]string)
	}
	b.Elasticsearch.Labels[key] = value

	return b
}

// WithPodLabel sets the label in pod templates across all node sets.
// All invocations can be removed when
// https://github.com/elastic/cloud-on-k8s/issues/2652 is implemented.
func (b Builder) WithPodLabel(key, value string) Builder {
	for i := range b.Elasticsearch.Spec.NodeSets {
		if b.Elasticsearch.Spec.NodeSets[i].PodTemplate.Labels == nil {
			b.Elasticsearch.Spec.NodeSets[i].PodTemplate.Labels = make(map[string]string)
		}
		b.Elasticsearch.Spec.NodeSets[i].PodTemplate.Labels[key] = value
	}
	return b
}

func (b Builder) WithMonitoring(metricsESRef commonv1.ObjectSelector, logsESRef commonv1.ObjectSelector) Builder {
	b.Elasticsearch.Spec.Monitoring.Metrics.ElasticsearchRefs = []commonv1.ObjectSelector{metricsESRef}
	b.Elasticsearch.Spec.Monitoring.Logs.ElasticsearchRefs = []commonv1.ObjectSelector{logsESRef}
	return b
}

func (b Builder) GetMetricsIndexPattern() string {
	v := version.MustParse(test.Ctx().ElasticStackVersion)
	if v.GTE(version.MinFor(8, 0, 0)) {
		return fmt.Sprintf("metricbeat-%d.%d.%d*", v.Major, v.Minor, v.Patch)
	}
	return ".monitoring-es-*"
}

func (b Builder) Name() string {
	return b.Elasticsearch.Name
}

func (b Builder) Namespace() string {
	return b.Elasticsearch.Namespace
}

func (b Builder) GetLogsCluster() *types.NamespacedName {
	if len(b.Elasticsearch.Spec.Monitoring.Logs.ElasticsearchRefs) == 0 {
		return nil
	}
	logsCluster := b.Elasticsearch.Spec.Monitoring.Logs.ElasticsearchRefs[0].NamespacedName()
	return &logsCluster
}

func (b Builder) GetMetricsCluster() *types.NamespacedName {
	if len(b.Elasticsearch.Spec.Monitoring.Metrics.ElasticsearchRefs) == 0 {
		return nil
	}
	metricsCluster := b.Elasticsearch.Spec.Monitoring.Metrics.ElasticsearchRefs[0].NamespacedName()
	return &metricsCluster
}

func (b Builder) ListOptions() []client.ListOption {
	return test.ESPodListOptions(b.Elasticsearch.Namespace, b.Elasticsearch.Name)
}

// TolerateMutationChecksFailures relaxes the continuous health check performed during a mutation by accepting a given number of failures.
// When a new index is created at the same time as the mutation, the shutdown node API currently does not prevent shutting down a node
// which has a new uninitialized replica, resulting in a cluster with red health status for a few seconds while the node comes back.
// https://github.com/elastic/cloud-on-k8s/issues/5795.
func (b Builder) TolerateMutationChecksFailures() Builder {
	b.mutationToleratedChecksFailureCount = defaultMutationToleratedFailures
	return b
}

// -- Helper functions

func (b Builder) RuntimeObjects() []client.Object {
	es := b.buildElasticsearch()
	return []client.Object{&es}
}

func (b Builder) TriggersRollingUpgrade() bool {
	if b.MutatedFrom == nil {
		return false
	}
	// attempt do detect a rolling upgrade scenario
	// Important: this only checks ES version and spec, other changes such as secure settings update
	// are tricky to capture and ignored here.
	initial := b.MutatedFrom.buildElasticsearch()
	mutated := b.buildElasticsearch()
	isVersionUpgrade := initial.Spec.Version != mutated.Spec.Version
	httpOptionsChange := !reflect.DeepEqual(initial.Spec.HTTP, mutated.Spec.HTTP)
	// the PKI realm is a static setting, enabling or disabling it restarts all the nodes
	pkiChange := !reflect.DeepEqual(initial.Spec.Auth.PKI, mutated.Spec.Auth.PKI)
	for _, initialNs := range initial.Spec.NodeSets {
		for _, mutatedNs := range mutated.Spec.NodeSets {
			if initialNs.Name == mutatedNs.Name &&
				(isVersionUpgrade || httpOptionsChange || pkiChange || !reflect.DeepEqual(initialNs, mutatedNs)) {
				// a rolling upgrade is scheduled for that NodeSpec
				return true
			}
		}
	}
	return false
}

func (b Builder) TriggersRollingRestart() bool {
	if b.MutatedFrom == nil {
		return false
	}

	oldV := b.MutatedFrom.Elasticsearch.Annotations[esv1.RestartTriggerAnnotation]
	v, ok := b.Elasticsearch.Annotations[esv1.RestartTriggerAnnotation]

	return ok && v != "" && v != oldV
}

func MixedRolesCfg(ver string) map[string]any {
	return roleCfg(ver, []esv1.NodeRole{esv1.MasterRole, esv1.DataRole}, map[string]bool{
		esv1.NodeMaster: true,
		esv1.NodeData:   true,
	})
}

func DataRoleCfg(ver string) map[string]any {
	return roleCfg(ver, []esv1.NodeRole{esv1.DataRole}, map[string]bool{
		esv1.NodeMaster: false,
		esv1.NodeData:   true,
	})
}

func MasterRoleCfg(ver string) map[string]any {
	return roleCfg(ver, []esv1.NodeRole{esv1.MasterRole}, map[string]bool{
		esv1.NodeMaster: true,
		esv1.NodeData:   false,
	})
}

func roleCfg(ver string, post78roles []esv1.NodeRole, pre79roles map[string]bool) map[string]any {
	v := version.MustParse(ver)

	cfg := map[string]any{}
	if v.GTE(version.From(7, 9, 0)) {
		cfg[esv1.NodeRoles] = post78roles
	} else {
		for k, v := range pre79roles {
			cfg[k] = v
		}
	}

	return cfg
}
