package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ManagementPolicy defines how changes between Git and Flagsmith are handled.
// +kubebuilder:validation:Enum=Enforce;Observe
type ManagementPolicy string

const (
	// ManagementPolicyEnforce applies changes from spec into Flagsmith and corrects drift.
	ManagementPolicyEnforce ManagementPolicy = "Enforce"

	// ManagementPolicyObserve detects and reports drift without writing changes to Flagsmith.
	ManagementPolicyObserve ManagementPolicy = "Observe"
)

// DeletionPolicy defines how deletion of the Kubernetes Feature resource affects Flagsmith.
// +kubebuilder:validation:Enum=Orphan;Delete
type DeletionPolicy string

const (
	// DeletionPolicyOrphan deletes the Kubernetes CR but leaves the flag in Flagsmith.
	DeletionPolicyOrphan DeletionPolicy = "Orphan"

	// DeletionPolicyDelete deletes the flag in Flagsmith when the CR is deleted.
	DeletionPolicyDelete DeletionPolicy = "Delete"
)

// VariationSpec defines a keyed multivariate option of a Feature.
type VariationSpec struct {
	// Key is the unique identifier for the variation (e.g. "green").
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:Pattern=`^[-a-zA-Z0-9_]+$`
	Key string `json:"key"`

	// Value is the string value assigned to this variation.
	// +kubebuilder:validation:Required
	Value string `json:"value"`
}

// FeatureSpec defines the desired state of Feature.
// +kubebuilder:validation:XValidation:rule="self.name == oldSelf.name",message="feature name is immutable"
// +kubebuilder:validation:XValidation:rule="self.variations.all(v, v.key != 'control')",message="variation key 'control' is reserved"
// +kubebuilder:validation:XValidation:rule="self.variations.map(v, v.key).isUnique()",message="variation keys must be unique"
// +kubebuilder:validation:XValidation:rule="!has(self.allocations) || self.allocations.all(k, self.variations.exists(v, v.key == k))",message="allocation keys must exist in variations"
// +kubebuilder:validation:XValidation:rule="!has(self.allocations) || self.allocations.values().sum() <= 100",message="allocations sum must not exceed 100"
type FeatureSpec struct {
	// ConnectionRef references the FlagsmithConnection resource in the same namespace.
	// +kubebuilder:validation:Required
	ConnectionRef corev1.LocalObjectReference `json:"connectionRef"`

	// Name is the unique identifier of the flag in Flagsmith. Immutable.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:Pattern=`^[-a-zA-Z0-9_]+$`
	Name string `json:"name"`

	// Description is a human-readable description of the flag.
	// +optional
	Description string `json:"description,omitempty"`

	// Enabled defines whether the flag is active in the environment.
	// +kubebuilder:default=true
	Enabled bool `json:"enabled"`

	// Value defines the control / default value of the flag.
	// +kubebuilder:default=""
	Value string `json:"value"`

	// Variations defines the multivariate options available for this flag.
	// +optional
	Variations []VariationSpec `json:"variations,omitempty"`

	// Allocations maps variation keys to percentage allocations (0-100).
	// The control arm gets the remainder (100 - sum).
	// +optional
	Allocations map[string]int `json:"allocations,omitempty"`

	// ManagementPolicy determines whether the operator enforces desired state or observes drift.
	// +kubebuilder:default=Enforce
	// +optional
	ManagementPolicy ManagementPolicy `json:"managementPolicy,omitempty"`

	// DeletionPolicy determines whether deleting the CR deletes the flag in Flagsmith.
	// +kubebuilder:default=Orphan
	// +optional
	DeletionPolicy DeletionPolicy `json:"deletionPolicy,omitempty"`
}

// ObservedFeatureState represents the snapshot of state read from Flagsmith.
type ObservedFeatureState struct {
	// Enabled is the observed enabled state in Flagsmith.
	Enabled bool `json:"enabled"`

	// Value is the observed control value in Flagsmith.
	Value string `json:"value"`

	// Allocations is the observed percentage allocation map in Flagsmith.
	Allocations map[string]int `json:"allocations,omitempty"`
}

// Condition types for Feature.
const (
	ConditionReady              = "Ready"
	ConditionSynced             = "Synced"
	ConditionDrifted            = "Drifted"
	ConditionLockedByExperiment = "LockedByExperiment"
	ConditionConflict           = "Conflict"
)

// Condition reasons for Feature.
const (
	ReasonConnectionNotReady   = "ConnectionNotReady"
	ReasonAdoptionRefused      = "AdoptionRefused"
	ReasonDuplicateFeatureName = "DuplicateFeatureName"
	ReasonDriftDetected        = "DriftDetected"
	ReasonStateDriftDetected   = "StateDriftDetected"
	ReasonDriftCorrected       = "DriftCorrected"
	ReasonInSync               = "InSync"
	ReasonLockedByExperiment   = "LockedByExperiment"
	ReasonDeleteRefusedLocked  = "DeleteRefusedWhileLocked"
)

// FeatureStatus defines the observed state of Feature.
type FeatureStatus struct {
	// FlagsmithID is the numeric ID of the feature in Flagsmith.
	// +optional
	FlagsmithID int `json:"flagsmithID,omitempty"`

	// VariationIDs maps variation keys to their numeric multivariate option IDs.
	// +optional
	VariationIDs map[string]int `json:"variationIDs,omitempty"`

	// Observed records the last known state read from Flagsmith.
	// +optional
	Observed ObservedFeatureState `json:"observed,omitempty"`

	// LockedByExperiment indicates whether the feature is currently locked by a running experiment.
	// +kubebuilder:default=false
	LockedByExperiment bool `json:"lockedByExperiment"`

	// Conditions represent the latest available observations of the feature's state.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ObservedGeneration is the generation observed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="FLAG",type="string",JSONPath=".spec.name"
// +kubebuilder:printcolumn:name="ENABLED",type="boolean",JSONPath=".spec.enabled"
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="DRIFTED",type="string",JSONPath=".status.conditions[?(@.type=='Drifted')].status"
// +kubebuilder:printcolumn:name="LOCKED",type="boolean",JSONPath=".status.lockedByExperiment"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"

// Feature is the Schema for the features API.
type Feature struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   FeatureSpec   `json:"spec,omitempty"`
	Status FeatureStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// FeatureList contains a list of Feature.
type FeatureList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Feature `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Feature{}, &FeatureList{})
}
