// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	// KibanaResourceKind is the Kind constant for KibanaResource.
	KibanaResourceKind = "KibanaResource"

	// ConditionTypeApplied indicates whether the resource has been applied to Kibana.
	ConditionTypeApplied = "Applied"
)

// KibanaResourcePhase summarizes the reconciliation state of a KibanaResource.
type KibanaResourcePhase string

const (
	KibanaResourcePhasePending KibanaResourcePhase = "Pending"
	KibanaResourcePhaseApplied KibanaResourcePhase = "Applied"
	KibanaResourcePhaseFailed  KibanaResourcePhase = "Failed"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories=elastic,shortName=kbr
// +kubebuilder:printcolumn:name="Kind",type="string",JSONPath=".spec.kind"
// +kubebuilder:printcolumn:name="ID",type="string",JSONPath=".spec.id"
// +kubebuilder:printcolumn:name="Phase",type="string",JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// KibanaResource declaratively manages a single Kibana resource (space, data_view, dashboard, etc.)
// by forwarding an opaque JSON payload to Kibana's ResourceKind HTTP API.
type KibanaResource struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   KibanaResourceSpec   `json:"spec,omitempty"`
	Status KibanaResourceStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// KibanaResourceList contains a list of KibanaResource objects.
type KibanaResourceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []KibanaResource `json:"items"`
}

// KibanaRef identifies the target Kibana instance managed by ECK.
type KibanaRef struct {
	// Name of the Kibana resource.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Namespace of the Kibana resource. Defaults to the KibanaResource's namespace.
	Namespace string `json:"namespace,omitempty"`
}

// ConfigMapKeyRef references a single key inside a ConfigMap in the same namespace.
type ConfigMapKeyRef struct {
	// Name of the ConfigMap.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Key inside the ConfigMap holding the JSON resource body.
	// +kubebuilder:validation:MinLength=1
	Key string `json:"key"`
}

// SecretKeyRef references a Kibana API key stored in a Secret in the same namespace.
type SecretKeyRef struct {
	// Name of the Secret.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Key inside the Secret holding the base64-encoded Kibana API key. Defaults to "apiKey".
	Key string `json:"key,omitempty"`
}

// KibanaResourceSpec defines the desired state of a KibanaResource.
type KibanaResourceSpec struct {
	// KibanaRef selects the target Kibana instance.
	KibanaRef KibanaRef `json:"kibanaRef"`

	// Kind is the registered Kibana ResourceKind (e.g. "space", "data_view", "dashboard").
	// ECK treats this as opaque; Kibana validates it against its ResourceKindRegistry.
	// +kubebuilder:validation:MinLength=1
	Kind string `json:"kind"`

	// ID is the stable identifier of the resource in Kibana.
	// +kubebuilder:validation:MinLength=1
	ID string `json:"id"`

	// Spaces lists the Kibana space IDs the resource belongs to. Omit for global kinds (e.g. "space")
	// or to target the default space.
	Spaces []string `json:"spaces,omitempty"`

	// Managed asks Kibana to mark the resource as managed where supported. Defaults to true.
	Managed *bool `json:"managed,omitempty"`

	// Body is the opaque JSON resource payload matching the kind's public Kibana API schema.
	// Mutually exclusive with ConfigMapRef.
	// +kubebuilder:pruning:PreserveUnknownFields
	Body *runtime.RawExtension `json:"body,omitempty"`

	// ConfigMapRef loads the opaque JSON resource payload from a ConfigMap key.
	// Mutually exclusive with Body.
	ConfigMapRef *ConfigMapKeyRef `json:"configMapRef,omitempty"`

	// AuthSecretRef optionally supplies a per-resource Kibana API key Secret so requests run
	// with the resource owner's privileges rather than ECK's internal superuser credentials.
	AuthSecretRef *SecretKeyRef `json:"authSecretRef,omitempty"`

	// ResyncPeriod optionally re-applies the resource periodically even if the spec hash has not changed.
	ResyncPeriod *metav1.Duration `json:"resyncPeriod,omitempty"`
}

// KibanaResourceStatus defines the observed state of a KibanaResource.
type KibanaResourceStatus struct {
	// ObservedGeneration is the most recent metadata.generation observed by the controller.
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// AppliedHash is the hash of the last spec + payload successfully applied to Kibana.
	AppliedHash string `json:"appliedHash,omitempty"`

	// Phase is a high-level summary of the resource's state (Pending, Applied, Failed).
	Phase KibanaResourcePhase `json:"phase,omitempty"`

	// Conditions represent the latest observations of the resource's reconciliation state.
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}
