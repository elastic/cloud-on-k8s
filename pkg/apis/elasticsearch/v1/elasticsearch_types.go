// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package v1

import (
	"fmt"
	"strings"
	"time"

	"github.com/blang/semver/v4"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	commonv1 "github.com/elastic/cloud-on-k8s/v3/pkg/apis/common/v1"
	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/hash"
	"github.com/elastic/cloud-on-k8s/v3/pkg/utils/set"
)

const (
	ElasticsearchContainerName = "elasticsearch"
	// DisableUpgradePredicatesAnnotation is the annotation that can be applied to an
	// Elasticsearch cluster to disable certain predicates during rolling upgrades.  Multiple
	// predicates names can be separated by ",".
	//
	// Example:
	//
	//   To disable "if_yellow_only_restart_upgrading_nodes_with_unassigned_replicas" predicate
	//
	//   metadata:
	//     annotations:
	//       eck.k8s.elastic.co/disable-upgrade-predicates="if_yellow_only_restart_upgrading_nodes_with_unassigned_replicas"
	DisableUpgradePredicatesAnnotation = "eck.k8s.elastic.co/disable-upgrade-predicates"
	// DownwardNodeLabelsAnnotation holds an optional list of expected node labels to be set as annotations on the Elasticsearch Pods.
	DownwardNodeLabelsAnnotation = "eck.k8s.elastic.co/downward-node-labels"
	// SuspendAnnotation allows users to annotate the Elasticsearch resource with the names of Pods they want to suspend
	// for debugging purposes.
	SuspendAnnotation = "eck.k8s.elastic.co/suspend"
	// ElasticsearchAutoscalingSpecAnnotationName is the name of the annotation used to store the autoscaling specification.
	//
	// Deprecated: the autoscaling annotation has been deprecated in favor of the ElasticsearchAutoscaler custom resource.
	ElasticsearchAutoscalingSpecAnnotationName = "elasticsearch.alpha.elastic.co/autoscaling-spec"

	// TransportCertDisabledAnnotationName is the annotation that indicates that ECK-managed transport certs have been disabled for the Pod.
	TransportCertDisabledAnnotationName = "elasticsearch.k8s.elastic.co/self-signed-transport-cert-disabled"

	// RestartTriggerAnnotation allows users to trigger a graceful rolling restart by setting or changing this
	// annotation value on the Elasticsearch resource. The value is propagated to pod annotations, causing the
	// StatefulSet template hash to change and all pods to become upgrade candidates.
	RestartTriggerAnnotation = "eck.k8s.elastic.co/restart-trigger"
	// RestartAllocationDelayAnnotation configures the allocation_delay passed to the Elasticsearch node shutdown
	// API during rolling restarts and upgrades started by the operator, and for node shutdowns registered by the
	// pre-stop hook, for example when a node is drained. The pre-stop hook uses the value last projected into the Pod
	// through the scripts ConfigMap, which is updated asynchronously by the kubelet.
	// The hook ignores the delay if it is configured to register a shutdown type other than restart
	// (PRE_STOP_SHUTDOWN_TYPE). The value must be a valid Go duration string (e.g. "5m", "1h").
	RestartAllocationDelayAnnotation = "eck.k8s.elastic.co/restart-allocation-delay"

	// FileBasedSecureSettingsAnnotation enables delivery of spec.secureSettings via cluster_secrets in
	// file-based settings (ES ≥ 9.5 only) instead of the keystore init container. This is an opt-in feature
	// because some settings (e.g. OIDC client_secret, SAML key passphrase, Watcher encryption_key) must be
	// present in the keystore at startup and cannot be delivered via the reload path.
	// Set this annotation to "true" only when all your secure settings are reloadable (S3/Azure/GCS
	// credentials, remote-cluster API keys, etc.).
	FileBasedSecureSettingsAnnotation = "eck.k8s.elastic.co/file-based-secure-settings"
	// SeedHostsModeAnnotation selects the content of the seed hosts file used by the Elasticsearch nodes to discover
	// the master-eligible nodes. See SeedHostMode for the supported values.
	SeedHostsModeAnnotation = "eck.k8s.elastic.co/seed-hosts-mode"

	// Kind is inferred from the struct name using reflection in scheme.AddKnownTypes()
	// we duplicate it as a constant here for practical purposes.
	Kind = "Elasticsearch"
)

// ServiceAccountMinVersion is the first version of Elasticsearch for which ECK supports service accounts.
// It is however up to each association controller to ensure that a specific service account is available
// in the current Elasticsearch version.
var ServiceAccountMinVersion = semver.MustParse("7.17.0")

func AreServiceAccountsSupported(version string) (bool, error) {
	esVersion, err := semver.Parse(version)
	if err != nil {
		return false, err
	}
	return esVersion.GTE(ServiceAccountMinVersion), nil
}

// GetRestartAllocationDelayAnnotation reads the RestartAllocationDelayAnnotation from the given annotations
// and returns the parsed duration. Returns nil if the annotation is absent or empty.
// Returns an error if the value is not a valid Go duration string or is negative.
func GetRestartAllocationDelayAnnotation(annotations map[string]string) (*time.Duration, error) {
	v, found := annotations[RestartAllocationDelayAnnotation]
	if !found || v == "" {
		return nil, nil
	}

	d, err := time.ParseDuration(v)
	switch {
	case err != nil:
		return nil, fmt.Errorf("error while parsing restart-allocation-delay annotation %s: %w", v, err)
	case d < 0:
		return nil, fmt.Errorf("negative restart-allocation-delay annotation: %s", v)
	case d >= 0:
		return &d, nil
	}

	return nil, nil
}

// HasFileBasedSecureSettingsAnnotation returns true when the Elasticsearch object carries
// the FileBasedSecureSettingsAnnotation set to "true".
func (es *Elasticsearch) HasFileBasedSecureSettingsAnnotation() bool {
	if es == nil {
		return false
	}
	return es.Annotations[FileBasedSecureSettingsAnnotation] == "true"
}

// +kubebuilder:object:root=true

// ElasticsearchList contains a list of Elasticsearch clusters
type ElasticsearchList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Elasticsearch `json:"items"`
}

// ElasticsearchSpec holds the specification of an Elasticsearch cluster.
type ElasticsearchSpec struct {
	// Version of Elasticsearch.
	Version string `json:"version"`

	// Image is the Elasticsearch Docker image to deploy.
	Image string `json:"image,omitempty"`

	// RemoteClusterServer specifies if the remote cluster server should be enabled.
	// This must be enabled if this cluster is a remote cluster which is expected to be accessed using API key authentication.
	// +kubebuilder:validation:Optional
	RemoteClusterServer RemoteClusterServer `json:"remoteClusterServer,omitempty"`

	// HTTP holds HTTP layer settings for Elasticsearch.
	// +kubebuilder:validation:Optional
	HTTP commonv1.HTTPConfigWithClientOptions `json:"http,omitempty"`

	// Transport holds transport layer settings for Elasticsearch.
	// +kubebuilder:validation:Optional
	Transport TransportConfig `json:"transport,omitempty"`

	// NodeSets allow specifying groups of Elasticsearch nodes sharing the same configuration and Pod templates.
	// The list is keyed by nodeSet name so that Server-Side Apply tracks field ownership per nodeSet
	// and per field. Without this the list would default to atomic, and any write by the operator
	// (for example the autoscaling controller updating a node count) would claim ownership of the
	// whole nodeSets tree, conflicting with tools such as Helm that manage the rest of the spec.
	// +kubebuilder:validation:MinItems=1
	// +listType=map
	// +listMapKey=name
	NodeSets []NodeSet `json:"nodeSets"`

	// UpdateStrategy specifies how updates to the cluster should be performed.
	// +kubebuilder:validation:Optional
	UpdateStrategy UpdateStrategy `json:"updateStrategy,omitempty"`

	// PodDisruptionBudget provides access to the default Pod disruption budget(s) for the Elasticsearch cluster.
	// The behavior depends on the license level.
	// With a Basic license or if podDisruptionBudget.spec is not empty:
	//   The default budget doesn't allow any Pod to be removed in case the cluster is not green or if there is only one node of type `data` or `master`.
	//   In all other cases the default podDisruptionBudget sets `minAvailable` equal to the total number of nodes minus 1.
	// With an Enterprise license and if podDisruptionBudget.spec is empty:
	//   The default budget is split into multiple budgets, each targeting a specific node role type allowing additional disruptions
	//   for certain roles according to the health status of the cluster.
	//     Example:
	//       All data roles (excluding frozen): allows disruptions only when the cluster is green.
	//       All other roles: allows disruptions only when the cluster is yellow or green.
	// To disable, set `podDisruptionBudget` to the empty value (`{}` in YAML).
	// +kubebuilder:validation:Optional
	PodDisruptionBudget *commonv1.PodDisruptionBudgetTemplate `json:"podDisruptionBudget,omitempty"`

	// Auth contains user authentication and authorization security settings for Elasticsearch.
	// +kubebuilder:validation:Optional
	Auth Auth `json:"auth,omitempty"`

	// SecureSettings is a list of references to Kubernetes secrets containing sensitive configuration options for Elasticsearch.
	// +kubebuilder:validation:Optional
	SecureSettings []commonv1.SecretSource `json:"secureSettings,omitempty"`

	// Plugins declares the Elasticsearch plugins to install on every node of the cluster.
	// The operator renders them into the elasticsearch-plugins.yml file, which Elasticsearch
	// uses on startup to install, upgrade and remove plugins.
	// Any plugin that is installed but not listed here is removed, including plugins baked into a custom image.
	// Requires Elasticsearch 8.17.0 or later.
	// +kubebuilder:validation:Optional
	Plugins *PluginsSpec `json:"plugins,omitempty"`

	// ServiceAccountName is used to check access from the current resource to a resource (for ex. a remote Elasticsearch cluster) in a different namespace.
	// Can only be used if ECK is enforcing RBAC on references.
	// +optional
	ServiceAccountName string `json:"serviceAccountName,omitempty"`

	// RemoteClusters enables you to establish uni-directional connections to a remote Elasticsearch cluster.
	// +optional
	RemoteClusters []RemoteCluster `json:"remoteClusters,omitempty"`

	// VolumeClaimDeletePolicy sets the policy for handling deletion of PersistentVolumeClaims for all NodeSets.
	// Possible values are DeleteOnScaledownOnly and DeleteOnScaledownAndClusterDeletion. Defaults to DeleteOnScaledownAndClusterDeletion.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Enum=DeleteOnScaledownOnly;DeleteOnScaledownAndClusterDeletion
	VolumeClaimDeletePolicy VolumeClaimDeletePolicy `json:"volumeClaimDeletePolicy,omitempty"`

	// Monitoring enables you to collect and ship log and monitoring data of this Elasticsearch cluster.
	// See https://www.elastic.co/docs/deploy-manage/monitor/stack-monitoring.
	// Metricbeat and Filebeat are deployed in the same Pod as sidecars and each one sends data to one or two different
	// Elasticsearch monitoring clusters running in the same Kubernetes cluster.
	// +kubebuilder:validation:Optional
	Monitoring commonv1.Monitoring `json:"monitoring,omitempty"`

	// RevisionHistoryLimit is the number of revisions to retain to allow rollback in the underlying StatefulSets.
	RevisionHistoryLimit *int32 `json:"revisionHistoryLimit,omitempty"`
}

// PluginsSpec holds the content of the elasticsearch-plugins.yml file.
type PluginsSpec struct {
	// Items is the list of plugins to install.
	// +kubebuilder:validation:MinItems=1
	// +listType=map
	// +listMapKey=id
	Items []Plugin `json:"items"`

	// Proxy is an optional HTTP proxy, in host:port form, used to download plugins.
	// +kubebuilder:validation:Optional
	Proxy string `json:"proxy,omitempty"`
}

// Plugin is a single Elasticsearch plugin.
type Plugin struct {
	// ID is the name of the plugin.
	// For a custom plugin, it must match the name declared in the plugin descriptor, otherwise Elasticsearch fails to start.
	// +kubebuilder:validation:MinLength=1
	ID string `json:"id"`

	// Location is the URL, file:// path or Maven coordinates of a custom plugin.
	// Required for any plugin that is not an official Elastic plugin, otherwise Elasticsearch fails to start.
	// Leave it empty for official plugins.
	// +kubebuilder:validation:Optional
	Location string `json:"location,omitempty"`
}

type RemoteClusterServer struct {
	// +kubebuilder:validation:Optional
	Enabled bool `json:"enabled,omitempty"`
	// Service defines the template for the remote cluster server Service object.
	Service commonv1.ServiceTemplate `json:"service,omitempty"`
}

// VolumeClaimDeletePolicy describes the delete policy for handling PersistentVolumeClaims that hold Elasticsearch data.
// Inspired by https://github.com/kubernetes/enhancements/pull/2440
type VolumeClaimDeletePolicy string

const (
	// DeleteOnScaledownAndClusterDeletionPolicy remove PersistentVolumeClaims when the corresponding Elasticsearch node is removed.
	DeleteOnScaledownAndClusterDeletionPolicy VolumeClaimDeletePolicy = "DeleteOnScaledownAndClusterDeletion"
	// DeleteOnScaledownOnlyPolicy removes PersistentVolumeClaims on scale down of Elasticsearch nodes but retains all
	// current PersistenVolumeClaims when the Elasticsearch cluster has been deleted.
	DeleteOnScaledownOnlyPolicy VolumeClaimDeletePolicy = "DeleteOnScaledownOnly"
)

// TransportConfig holds the transport layer settings for Elasticsearch.
type TransportConfig struct {
	// Service defines the template for the associated Kubernetes Service object.
	Service commonv1.ServiceTemplate `json:"service,omitempty"`
	// TLS defines options for configuring TLS on the transport layer.
	TLS TransportTLSOptions `json:"tls,omitempty"`
}

type TransportTLSOptions struct {
	// OtherNameSuffix when defined will be prefixed with the Pod name and used as the common name,
	// and the first DNSName, as well as an OtherName required by Elasticsearch in the Subject Alternative Name
	// extension of each Elasticsearch node's transport TLS certificate.
	// Example: if set to "node.cluster.local", the generated certificate will have its otherName set to "<pod_name>.node.cluster.local".
	OtherNameSuffix string `json:"otherNameSuffix,omitempty"`
	// SubjectAlternativeNames is a list of SANs to include in the generated node transport TLS certificates.
	SubjectAlternativeNames []commonv1.SubjectAlternativeName `json:"subjectAltNames,omitempty"`
	// Certificate is a reference to a Kubernetes secret that contains the CA certificate
	// and private key for generating node certificates.
	// The referenced secret should contain the following:
	//
	// - `ca.crt`: The CA certificate in PEM format.
	// - `ca.key`: The private key for the CA certificate in PEM format.
	Certificate commonv1.SecretRef `json:"certificate,omitempty"`
	// CertificateAuthorities is a reference to a config map that contains one or more x509 certificates for
	// trusted authorities in PEM format. The certificates need to be in a file called `ca.crt`.
	CertificateAuthorities commonv1.ConfigMapRef `json:"certificateAuthorities,omitempty"`
	// SelfSignedCertificates allows configuring the self-signed certificate generated by the operator.
	SelfSignedCertificates *SelfSignedTransportCertificates `json:"selfSignedCertificates,omitempty"`
}

func (tto TransportTLSOptions) SelfSignedEnabled() bool {
	return tto.SelfSignedCertificates == nil || !tto.SelfSignedCertificates.Disabled
}

// SelfSignedTransportCertificates holds configuration for the self-signed certificates generated by the operator.
type SelfSignedTransportCertificates struct {
	// Disabled indicates that provisioning of the self-signed certificates should be disabled.
	Disabled bool `json:"disabled,omitempty"`
}

func (tto TransportTLSOptions) UserDefinedCA() bool {
	return tto.Certificate.SecretName != ""
}

// RemoteCluster declares a remote Elasticsearch cluster connection.
type RemoteCluster struct {
	// Name is the name of the remote cluster as it is set in the Elasticsearch settings.
	// The name is expected to be unique for each remote clusters.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// ElasticsearchRef is a reference to an Elasticsearch cluster running within the same k8s cluster.
	ElasticsearchRef commonv1.LocalObjectSelector `json:"elasticsearchRef,omitempty"`

	// APIKey can be used to enable remote cluster access using Cross-Cluster API keys: https://www.elastic.co/docs/api/doc/elasticsearch/operation/operation-security-create-cross-cluster-api-key
	// +kubebuilder:validation:Optional
	APIKey *RemoteClusterAPIKey `json:"apiKey,omitempty"`

	// TODO: Allow the user to specify some options (transport.compress, transport.ping_schedule)
}

func (r RemoteCluster) ConfigHash() string {
	return hash.HashObject(r)
}

// NodeCount returns the total number of nodes of the Elasticsearch cluster
func (es ElasticsearchSpec) NodeCount() int32 {
	count := int32(0)
	for _, topoElem := range es.NodeSets {
		count += topoElem.Count
	}
	return count
}

func (es ElasticsearchSpec) VolumeClaimDeletePolicyOrDefault() VolumeClaimDeletePolicy {
	if es.VolumeClaimDeletePolicy == "" {
		return DeleteOnScaledownAndClusterDeletionPolicy
	}
	return es.VolumeClaimDeletePolicy
}

// Auth contains user authentication and authorization security settings for Elasticsearch.
type Auth struct {
	// Roles to propagate to the Elasticsearch cluster.
	Roles []RoleSource `json:"roles,omitempty"`
	// FileRealm to propagate to the Elasticsearch cluster.
	FileRealm []FileRealmSource `json:"fileRealm,omitempty"`
	// DisableElasticUser disables the default elastic user that is created by ECK.
	DisableElasticUser bool `json:"disableElasticUser,omitempty"`
	// PKI configures the ECK-managed PKI realm.
	PKI PKIRealm `json:"pki,omitempty"`
}

// PKIRealm configures the ECK-managed PKI realm.
type PKIRealm struct {
	// Enabled specifies whether to configure the ECK-managed PKI realm, which components with
	// elasticsearchRef.authenticationMode: PKI use to authenticate with their TLS client certificate.
	// Requires Elasticsearch 9.6.0+ and spec.http.tls.client.authentication.
	Enabled bool `json:"enabled,omitempty"`
}

// RoleSource references roles to create in the Elasticsearch cluster.
type RoleSource struct {
	// SecretName references a Kubernetes secret in the same namespace as the Elasticsearch resource.
	// Multiple roles can be specified in a Kubernetes secret, under a single "roles.yml" entry.
	// The secret value must match the expected file-based specification as described in
	// https://www.elastic.co/docs/deploy-manage/users-roles/cluster-or-deployment-auth/defining-roles#roles-management-file.
	//
	// Example:
	// ---
	// kind: Secret
	// apiVersion: v1
	// metadata:
	// 	name: my-roles
	// stringData:
	//  roles.yml: |-
	//    click_admins:
	//      run_as: [ 'clicks_watcher_1' ]
	//   	cluster: [ 'monitor' ]
	//   	indices:
	//   	- names: [ 'events-*' ]
	//   	  privileges: [ 'read' ]
	//   	  field_security:
	//   		grant: ['category', '@timestamp', 'message' ]
	//   	  query: '{"match": {"category": "click"}}'
	//    another_role:
	//      cluster: [ 'all' ]
	// ---
	commonv1.SecretRef `json:",inline"`
}

// FileRealmSource references users to create in the Elasticsearch cluster.
type FileRealmSource struct {
	// SecretName references a Kubernetes secret in the same namespace as the Elasticsearch resource.
	// Multiple users and their roles mapping can be specified in a Kubernetes secret.
	// The secret should contain 2 entries:
	// - users: contain all users and the hash of their password (https://www.elastic.co/docs/reference/elasticsearch/configuration-reference/security-settings#password-hashing-algorithms)
	// - users_roles: contain the role to users mapping
	// The format of those 2 entries must correspond to the expected file realm format, as specified in Elasticsearch
	// documentation: https://www.elastic.co/docs/deploy-manage/users-roles/cluster-or-deployment-auth/file-based#file-realm-configuration.
	//
	// Example:
	// ---
	// # File realm in ES format (from the CLI or manually assembled)
	// kind: Secret
	// apiVersion: v1
	// metadata:
	//   name: my-filerealm
	// stringData:
	//   users: |-
	//     rdeniro:$2a$10$BBJ/ILiyJ1eBTYoRKxkqbuDEdYECplvxnqQ47uiowE7yGqvCEgj9W
	//     alpacino:$2a$10$cNwHnElYiMYZ/T3K4PvzGeJ1KbpXZp2PfoQD.gfaVdImnHOwIuBKS
	//     jacknich:{PBKDF2}50000$z1CLJt0MEFjkIK5iEfgvfnA6xq7lF25uasspsTKSo5Q=$XxCVLbaKDimOdyWgLCLJiyoiWpA/XDMe/xtVgn1r5Sg=
	//   users_roles: |-
	//     admin:rdeniro
	//     power_user:alpacino,jacknich
	//     user:jacknich
	// ---
	commonv1.SecretRef `json:",inline"`
}

// NodeSet is the specification for a group of Elasticsearch nodes sharing the same configuration and a Pod template.
type NodeSet struct {
	// Name of this set of nodes. Becomes a part of the Elasticsearch node.name setting.
	// +kubebuilder:validation:Pattern=[a-zA-Z0-9-]+
	// +kubebuilder:validation:MaxLength=23
	Name string `json:"name"`

	// Config holds the Elasticsearch configuration.
	// +kubebuilder:pruning:PreserveUnknownFields
	Config *commonv1.Config `json:"config,omitempty"`

	// Count of Elasticsearch nodes to deploy.
	// If the node set is managed by an autoscaling policy the initial value is automatically set by the autoscaling controller.
	// +kubebuilder:validation:Optional
	Count int32 `json:"count"`

	// Resources specifies the resource requests and limits (CPU and Memory only) for the Elasticsearch nodes in this NodeSet. When set, these override the resource requests and limits set in the PodTemplate for the primary Elasticsearch container. To set the resources for other containers, use the PodTemplate.Spec.Containers[].Resources field.
	// It also carries the storage request applied to this NodeSet's data volume claim.
	// +kubebuilder:validation:Optional
	Resources NodeSetResources `json:"resources,omitzero"`

	// ZoneAwareness enables automatic topology-aware scheduling and shard-awareness configuration.
	// +kubebuilder:validation:Optional
	ZoneAwareness *ZoneAwareness `json:"zoneAwareness,omitempty"`

	// PodTemplate provides customization options (labels, annotations, affinity rules, resource requests, and so on) for the Pods belonging to this NodeSet.
	// +kubebuilder:validation:Optional
	// +kubebuilder:pruning:PreserveUnknownFields
	PodTemplate corev1.PodTemplateSpec `json:"podTemplate,omitempty"`

	// VolumeClaimTemplates is a list of persistent volume claims to be used by each Pod in this NodeSet.
	// Every claim in this list must have a matching volumeMount in one of the containers defined in the PodTemplate.
	// Items defined here take precedence over any default claims added by the operator with the same name.
	// +kubebuilder:validation:Optional
	VolumeClaimTemplates []corev1.PersistentVolumeClaim `json:"volumeClaimTemplates,omitempty"`
}

// NodeSetResources extends the shared CPU/memory shorthand with the storage request applied to
// this NodeSet's data volume claim.
//
// Storage deliberately sits alongside Requests and Limits rather than inside them. Every field of
// commonv1.ResourceAllocations is a main container override, applied via
// PodTemplateBuilder.WithResourcesAndOverrides, whereas Storage targets a volume claim. Keeping
// them apart also avoids a meaningless limits.storage, since a PersistentVolumeClaim has no
// storage limit.
type NodeSetResources struct {
	// The omitzero JSON tag on the parent NodeSet.Resources field, and on the embedded Limits and
	// Requests, matters beyond tidiness: without it an unset shorthand round-trips as
	// `{"limits":{},"requests":{}}`, and under Server-Side Apply adding those empty objects counts
	// as a change, which transfers field ownership to whichever manager wrote them.
	commonv1.Resources `json:",inline"`

	// Storage overrides the storage request of this NodeSet's data volume claim: the claim named
	// "elasticsearch-data" if present, otherwise the single claim when exactly one is declared. A
	// nil value means "do not override", so any storage request already set in
	// VolumeClaimTemplates is passed through unchanged. A non-nil value wins over the claim's own
	// request.
	//
	// This is the field the autoscaling controller writes. Keeping it out of VolumeClaimTemplates
	// leaves that list, and therefore the storage class and access modes, owned solely by whoever
	// declares it.
	// +kubebuilder:validation:Optional
	Storage *resource.Quantity `json:"storage,omitempty"`
}

// IsEmpty reports whether r carries no resource constraints at all.
func (r NodeSetResources) IsEmpty() bool {
	return r.Resources.IsEmpty() && r.Storage == nil
}

// ContainerResources returns the CPU/memory shorthand applied to the main Elasticsearch container.
func (r NodeSetResources) ContainerResources() commonv1.Resources {
	return r.Resources
}

const (
	// DefaultZoneAwarenessTopologyKey is used when topologyKey is not specified.
	DefaultZoneAwarenessTopologyKey = corev1.LabelTopologyZone
)

// ZoneAwareness configures topology-aware scheduling and shard-awareness defaults for a NodeSet.
// The operator provides sensible defaults for topology spread constraints (maxSkew=1,
// whenUnsatisfiable=DoNotSchedule). To customize these, provide a matching topology spread
// constraint via podTemplate.spec.topologySpreadConstraints with the same topologyKey.
type ZoneAwareness struct {
	// TopologyKey is the key of node labels used for zone-aware placement.
	// Defaults to "topology.kubernetes.io/zone".
	// +kubebuilder:validation:Optional
	TopologyKey string `json:"topologyKey,omitempty"`

	// Zones optionally restrict scheduling to the listed topology values.
	// If empty, Pods can be scheduled in any topology value for the selected topologyKey.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MinItems=1
	// +listType=set
	Zones []string `json:"zones,omitempty"`
}

// TopologyKeyOrDefault returns the configured topology key or the default.
func (za ZoneAwareness) TopologyKeyOrDefault() string {
	topologyKey := strings.TrimSpace(za.TopologyKey)
	if topologyKey == "" {
		return DefaultZoneAwarenessTopologyKey
	}
	return topologyKey
}

// +kubebuilder:object:generate=false
type NodeSetList []NodeSet

func (nsl NodeSetList) Names() []string {
	names := make([]string, len(nsl))
	for i := range nsl {
		names[i] = nsl[i].Name
	}
	return names
}

// HasZoneAwareness returns true when any NodeSet enables zone awareness.
func (nsl NodeSetList) HasZoneAwareness() bool {
	for _, nodeSet := range nsl {
		if nodeSet.ZoneAwareness != nil {
			return true
		}
	}
	return false
}

// ZoneAwarenessTopologyKey returns the topology key from the first zone-aware NodeSet,
// used as a fallback for non-zone-aware NodeSets in the same cluster.
// When a non-zone-aware NodeSet exists, validation guarantees all zone-aware
// NodeSets share the same topology key, so iteration order is irrelevant.
func (nsl NodeSetList) ZoneAwarenessTopologyKey() string {
	for _, nodeSet := range nsl {
		if nodeSet.ZoneAwareness == nil {
			continue
		}
		return nodeSet.ZoneAwareness.TopologyKeyOrDefault()
	}
	return DefaultZoneAwarenessTopologyKey
}

// GetESContainerTemplate returns the Elasticsearch container (if set) from the NodeSet's PodTemplate
func (n NodeSet) GetESContainerTemplate() *corev1.Container {
	for _, c := range n.PodTemplate.Spec.Containers {
		if c.Name == ElasticsearchContainerName {
			return &c
		}
	}
	return nil
}

// UpdateStrategy specifies how updates to the cluster should be performed.
type UpdateStrategy struct {
	// ChangeBudget defines the constraints to consider when applying changes to the Elasticsearch cluster.
	ChangeBudget ChangeBudget `json:"changeBudget,omitempty"`
}

// ChangeBudget defines the constraints to consider when applying changes to the Elasticsearch cluster.
type ChangeBudget struct {
	// MaxUnavailable is the maximum number of Pods that can be unavailable (not ready) during the update due to
	// circumstances under the control of the operator. Setting a negative value will disable this restriction.
	// Defaults to 1 if not specified.
	MaxUnavailable *int32 `json:"maxUnavailable,omitempty"`

	// MaxSurge is the maximum number of new Pods that can be created exceeding the original number of Pods defined in
	// the specification. MaxSurge is only taken into consideration when scaling up. Setting a negative value will
	// disable the restriction. Defaults to unbounded if not specified.
	MaxSurge *int32 `json:"maxSurge,omitempty"`
}

// DefaultChangeBudget is used when no change budget is provided. It might not be the most effective, but should work in
// most cases.
var DefaultChangeBudget = ChangeBudget{
	MaxSurge:       nil,
	MaxUnavailable: new(int32(1)),
}

func (cb ChangeBudget) GetMaxSurgeOrDefault() *int32 {
	// use default if not specified
	maxSurge := DefaultChangeBudget.MaxSurge
	if cb.MaxSurge != nil {
		maxSurge = cb.MaxSurge
	}

	// nil or negative in the spec denotes unlimited surge
	// in the code unlimited surge is denoted by nil
	if maxSurge == nil || *maxSurge < 0 {
		maxSurge = nil
	}

	return maxSurge
}

func (cb ChangeBudget) GetMaxUnavailableOrDefault() *int32 {
	// use default if not specified
	maxUnavailable := DefaultChangeBudget.MaxUnavailable
	if cb.MaxUnavailable != nil {
		maxUnavailable = cb.MaxUnavailable
	}

	// nil or negative in the spec denotes unlimited unavailability
	// in the code unlimited unavailability is denoted by nil
	if maxUnavailable == nil || *maxUnavailable < 0 {
		maxUnavailable = nil
	}

	return maxUnavailable
}

// +kubebuilder:object:root=true

// Elasticsearch represents an Elasticsearch resource in a Kubernetes cluster.
// +kubebuilder:resource:categories=elastic,shortName=es
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="health",type="string",JSONPath=".status.health"
// +kubebuilder:printcolumn:name="nodes",type="integer",JSONPath=".status.availableNodes",description="Available nodes"
// +kubebuilder:printcolumn:name="version",type="string",JSONPath=".status.version",description="Elasticsearch version"
// +kubebuilder:printcolumn:name="phase",type="string",JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="age",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:storageversion
type Elasticsearch struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec       ElasticsearchSpec                                    `json:"spec,omitempty"`
	Status     ElasticsearchStatus                                  `json:"status,omitempty"`
	AssocConfs map[commonv1.ObjectSelector]commonv1.AssociationConf `json:"-"`
}

// downwardNodeLabelsAnnotationValue returns the raw downward node labels annotation value.
func (es Elasticsearch) downwardNodeLabelsAnnotationValue() string {
	return es.Annotations[DownwardNodeLabelsAnnotation]
}

// ParseDownwardNodeLabels normalizes a comma-separated node labels annotation value.
func ParseDownwardNodeLabels(annotationValue string) set.StringSet {
	labels := set.Make()
	for label := range strings.SplitSeq(annotationValue, ",") {
		label = strings.TrimSpace(label)
		if label == "" {
			continue
		}
		labels.Add(label)
	}
	return labels
}

// DownwardNodeLabels returns the expected node labels to be copied as annotations on the Elasticsearch Pods.
// The result is sorted alphabetically and deduplicated for two reasons: it matches the ordering used
// by the pre-zone-awareness code path (set.Make().AsSortedSlice()), keeping the rendered init script
// content stable across operator upgrades; and it guarantees a deterministic order regardless of
// annotation formatting or NodeSet ordering in the spec.
func (es Elasticsearch) DownwardNodeLabels() []string {
	labels := ParseDownwardNodeLabels(es.downwardNodeLabelsAnnotationValue())

	for _, nodeSet := range es.Spec.NodeSets {
		if nodeSet.ZoneAwareness == nil {
			continue
		}
		labels.Add(nodeSet.ZoneAwareness.TopologyKeyOrDefault())
	}

	if labels.Count() == 0 {
		return nil
	}
	return labels.AsSortedSlice()
}

// DownwardNodeLabelsHashInput returns the pod-template hash input for downward node labels.
// It preserves the exact annotation value when present and appends zone-awareness-derived
// labels that were not explicitly configured in the annotation.
func (es Elasticsearch) DownwardNodeLabelsHashInput() string {
	annotationValue := es.downwardNodeLabelsAnnotationValue()
	hashInput := annotationValue

	annotationLabels := ParseDownwardNodeLabels(annotationValue)
	var derived []string
	for _, label := range es.DownwardNodeLabels() {
		if annotationLabels.Has(label) {
			continue
		}
		derived = append(derived, label)
	}
	if len(derived) == 0 {
		return hashInput
	}
	if hashInput != "" {
		hashInput += ","
	}
	return hashInput + strings.Join(derived, ",")
}

// HasDownwardNodeLabels returns true if some node labels are expected on the Elasticsearch Pods.
// This includes labels derived from zone-awareness configuration, not only those explicitly set via
// the downward-node-labels annotation. Callers that need to distinguish between annotation-provided
// and zone-awareness-derived labels should inspect DownwardNodeLabels() directly.
func (es Elasticsearch) HasDownwardNodeLabels() bool {
	return len(es.DownwardNodeLabels()) > 0
}

// HasPlugins returns true if plugins are declared in spec.plugins.
func (es Elasticsearch) HasPlugins() bool {
	return es.Spec.Plugins != nil && len(es.Spec.Plugins.Items) > 0
}

// SeedHostMode is the kind of seed hosts the Elasticsearch nodes use to discover the master-eligible nodes.
type SeedHostMode string

const (
	// SeedHostModeDNS means that the only seed host is the DNS name of the master discovery headless service.
	// Kubernetes keeps its records up to date, the operator has no IP to propagate.
	SeedHostModeDNS SeedHostMode = "dns"
	// SeedHostModeIPs means that the seed hosts are the IPs of the master-eligible Pods, maintained by the operator.
	SeedHostModeIPs SeedHostMode = "ips"
	// DefaultSeedHostMode is the mode used when the SeedHostsModeAnnotation is not set, or is set to an unknown value,
	// provided that the Elasticsearch Pods can resolve the DNS name of the master discovery service.
	DefaultSeedHostMode = SeedHostModeDNS
)

// SeedHostModeFromAnnotation returns the seed host mode set with the SeedHostsModeAnnotation.
// The boolean is false if the annotation is not set or does not hold a supported value.
func (es Elasticsearch) SeedHostModeFromAnnotation() (SeedHostMode, bool) {
	switch mode := SeedHostMode(es.Annotations[SeedHostsModeAnnotation]); mode {
	case SeedHostModeDNS, SeedHostModeIPs:
		return mode, true
	default:
		return "", false
	}
}

// MasterDiscoveryServiceNameConflict returns the name of the nodeSet whose StatefulSet, and thus whose headless
// service, has the same name as the master discovery service, if there is one. The nodeSet may already exist in
// clusters created before the master discovery service was introduced, and cannot be renamed. For such a cluster the
// name is left to the headless service of the nodeSet: the master discovery service is not created, and the "dns"
// seed host mode is not available.
func (es Elasticsearch) MasterDiscoveryServiceNameConflict() (string, bool) {
	for _, nodeSet := range es.Spec.NodeSets {
		if StatefulSet(es.Name, nodeSet.Name) == MasterDiscoveryService(es.Name) {
			return nodeSet.Name, true
		}
	}
	return "", false
}

// ResolveSeedHostMode returns the seed host mode of the cluster:
//   - SeedHostModeIPs, if the master discovery service cannot be created (see MasterDiscoveryServiceNameConflict).
//     It takes precedence over the annotation: there is no DNS name to use as a seed host.
//   - otherwise the mode set with the SeedHostsModeAnnotation, if it holds a supported value
//   - otherwise SeedHostModeIPs, if the Pod template of at least one nodeSet may prevent its Pods from resolving the
//     DNS name of the master discovery service (see PodUsesClusterDNS). All the nodeSets are inspected, not only the
//     master-eligible ones: all the nodes read the seed hosts to discover the master-eligible nodes.
//   - otherwise DefaultSeedHostMode
func (es Elasticsearch) ResolveSeedHostMode() SeedHostMode {
	mode, _ := es.ResolveSeedHostModeWithReason()
	return mode
}

// ResolveSeedHostModeWithReason returns the seed host mode of the cluster as ResolveSeedHostMode does, along with
// a short description of why this mode is selected, to be reported to the user.
func (es Elasticsearch) ResolveSeedHostModeWithReason() (mode SeedHostMode, reason string) {
	if nodeSetName, isConflict := es.MasterDiscoveryServiceNameConflict(); isConflict {
		return SeedHostModeIPs, fmt.Sprintf(
			"the master discovery service cannot be created: the headless service of the nodeSet %s has the same name",
			nodeSetName,
		)
	}
	if mode, isSet := es.SeedHostModeFromAnnotation(); isSet {
		return mode, fmt.Sprintf("set with the annotation %s", SeedHostsModeAnnotation)
	}
	for _, nodeSet := range es.Spec.NodeSets {
		if !PodUsesClusterDNS(nodeSet.PodTemplate.Spec) {
			return SeedHostModeIPs, fmt.Sprintf(
				"the Pods of the nodeSet %s may not resolve the DNS name of the master discovery service (hostNetwork: %t, dnsPolicy: %q)",
				nodeSet.Name, nodeSet.PodTemplate.Spec.HostNetwork, nodeSet.PodTemplate.Spec.DNSPolicy,
			)
		}
	}
	return DefaultSeedHostMode, "default"
}

// SupportedSeedHostModes are the values supported by the SeedHostsModeAnnotation.
var SupportedSeedHostModes = []SeedHostMode{SeedHostModeDNS, SeedHostModeIPs}

// PodUsesClusterDNS returns false if a Pod with the given spec may not be able to resolve the names of Kubernetes
// services, because it does not use the DNS service of the Kubernetes cluster.
func PodUsesClusterDNS(spec corev1.PodSpec) bool {
	switch spec.DNSPolicy {
	case corev1.DNSClusterFirstWithHostNet:
		return true
	case corev1.DNSDefault:
		// the Pod inherits the DNS configuration of the Kubernetes node
		return false
	case corev1.DNSNone:
		// The Pod only uses the DNS configuration provided by the user in dnsConfig. The operator cannot tell
		// if it points to the DNS service of the Kubernetes cluster, assume it does not.
		return false
	default:
		// ClusterFirst, which is also the default value: Kubernetes falls back to the DNS configuration of the
		// Kubernetes node for the Pods which use the host network.
		return !spec.HostNetwork
	}
}

// IsMarkedForDeletion returns true if the Elasticsearch is going to be deleted
func (es Elasticsearch) IsMarkedForDeletion() bool {
	return !es.DeletionTimestamp.IsZero()
}

// IsConfiguredToAllowDowngrades returns true if the DisableDowngradeValidation annotation is set to the value of true.
func (es Elasticsearch) IsConfiguredToAllowDowngrades() bool {
	return commonv1.IsConfiguredToAllowDowngrades(&es)
}

func (es *Elasticsearch) ServiceAccountName() string {
	return es.Spec.ServiceAccountName
}

func (es *Elasticsearch) ElasticServiceAccount() (commonv1.ServiceAccountName, error) {
	return "", nil
}

// IsAutoscalingAnnotationSet returns true if there is an autoscaling configuration in the annotations.
//
// Deprecated: the autoscaling annotation has been deprecated in favor of the ElasticsearchAutoscaler custom resource.
func (es Elasticsearch) IsAutoscalingAnnotationSet() bool {
	_, ok := es.Annotations[ElasticsearchAutoscalingSpecAnnotationName]
	return ok
}

func (es Elasticsearch) SecureSettings() []commonv1.SecretSource {
	return es.Spec.SecureSettings
}

func (es Elasticsearch) SuspendedPodNames() set.StringSet {
	return setFromAnnotations(SuspendAnnotation, es.Annotations)
}

// GetObservedGeneration will return the observed generation from the Elasticsearch status.
func (es Elasticsearch) GetObservedGeneration() int64 {
	return es.Status.ObservedGeneration
}

func setFromAnnotations(annotationKey string, annotations map[string]string) set.StringSet {
	allValues, exists := annotations[annotationKey]
	if !exists {
		return nil
	}

	splitValues := strings.Split(allValues, ",")
	valueSet := set.Make()
	for _, p := range splitValues {
		valueSet.Add(strings.TrimSpace(p))
	}
	return valueSet
}

// -- associations

var _ commonv1.Associated = (*Elasticsearch)(nil)

func (es *Elasticsearch) GetAssociations() []commonv1.Association {
	associations := make([]commonv1.Association, 0)
	for _, ref := range es.Spec.Monitoring.Metrics.ElasticsearchRefs {
		if ref.IsSet() {
			associations = append(associations, &EsMonitoringAssociation{
				Elasticsearch: es,
				ref:           ref.WithDefaultNamespace(es.Namespace),
			})
		}
	}
	for _, ref := range es.Spec.Monitoring.Logs.ElasticsearchRefs {
		if ref.IsSet() {
			associations = append(associations, &EsMonitoringAssociation{
				Elasticsearch: es,
				ref:           ref.WithDefaultNamespace(es.Namespace),
			})
		}
	}
	return associations
}

// -- association with monitoring Elasticsearch clusters

// EsMonitoringAssociation helps to manage Elasticsearch+Metricbeat+Filebeat <-> Elasticsearch(es) associations
type EsMonitoringAssociation struct {
	// The monitored Elasticsearch cluster from where are collected logs and monitoring metrics
	*Elasticsearch
	// ref is the object selector of the Elasticsearch referenced in the Association used to send and store monitoring data
	ref commonv1.ObjectSelector
}

var _ commonv1.Association = (*EsMonitoringAssociation)(nil)

func (ema *EsMonitoringAssociation) Associated() commonv1.Associated {
	if ema == nil {
		return nil
	}
	if ema.Elasticsearch == nil {
		ema.Elasticsearch = &Elasticsearch{}
	}
	return ema.Elasticsearch
}

func (ema *EsMonitoringAssociation) AssociationConfAnnotationName() string {
	return commonv1.ElasticsearchConfigAnnotationName(ema.ref)
}

func (ema *EsMonitoringAssociation) AssociationType() commonv1.AssociationType {
	return commonv1.EsMonitoringAssociationType
}

func (ema *EsMonitoringAssociation) AssociationRef() commonv1.AssociationRef {
	return ema.ref
}

func (ema *EsMonitoringAssociation) AssociationConf() (*commonv1.AssociationConf, error) {
	return commonv1.GetAndSetAssociationConfByRef(ema, ema.ref, ema.AssocConfs)
}

func (ema *EsMonitoringAssociation) SetAssociationConf(assocConf *commonv1.AssociationConf) {
	if ema.AssocConfs == nil {
		ema.AssocConfs = make(map[commonv1.ObjectSelector]commonv1.AssociationConf)
	}
	if assocConf != nil {
		ema.AssocConfs[ema.ref] = *assocConf
	}
}

func (ema *EsMonitoringAssociation) SupportsAuthAPIKey() bool {
	return false
}

func (ema *EsMonitoringAssociation) AssociationID() string {
	return ema.ref.ToID()
}

// HasMonitoring methods

func (es *Elasticsearch) GetMonitoringMetricsRefs() []commonv1.ObjectSelector {
	return es.Spec.Monitoring.Metrics.ElasticsearchRefs
}

func (es *Elasticsearch) GetMonitoringLogsRefs() []commonv1.ObjectSelector {
	return es.Spec.Monitoring.Logs.ElasticsearchRefs
}

func (es *Elasticsearch) MonitoringAssociation(ref commonv1.ObjectSelector) commonv1.Association {
	return &EsMonitoringAssociation{
		Elasticsearch: es,
		ref:           ref.WithDefaultNamespace(es.Namespace),
	}
}

// DisabledPredicates returns the set of predicates that are currently disabled by the
// DisableUpgradePredicatesAnnotation annotation.
func (es Elasticsearch) DisabledPredicates() set.StringSet {
	return setFromAnnotations(DisableUpgradePredicatesAnnotation, es.Annotations)
}
