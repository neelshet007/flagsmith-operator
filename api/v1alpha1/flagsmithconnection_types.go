package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// FlagsmithConnectionSpec defines the desired state of FlagsmithConnection.
type FlagsmithConnectionSpec struct {
	// APIURL is the base URL of the Flagsmith Management API, e.g. "http://localhost:8000/api/v1/".
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^https?://.*`
	APIURL string `json:"apiURL"`

	// CredentialsSecretRef references a Secret containing the Flagsmith Management Master API Key.
	// +kubebuilder:validation:Required
	CredentialsSecretRef SecretKeySelector `json:"credentialsSecretRef"`

	// Project is either the Flagsmith project name or numeric project ID.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Project string `json:"project"`

	// EnvironmentKey is the Flagsmith environment API key used in environment-scoped endpoints.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	EnvironmentKey string `json:"environmentKey"`
}

// SecretKeySelector selects a key of a Secret.
type SecretKeySelector struct {
	// Name of the Secret in the same namespace as the FlagsmithConnection.
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// Key within the Secret that contains the API key.
	// +kubebuilder:validation:Required
	Key string `json:"key"`
}

// Condition types for FlagsmithConnection.
const (
	ConditionReachable          = "Reachable"
	ConditionAuthenticated      = "Authenticated"
	ConditionWarehouseConnected = "WarehouseConnected"
)

// Condition reasons for FlagsmithConnection.
const (
	ReasonSecretNotFound      = "SecretNotFound"
	ReasonSecretKeyNotFound   = "SecretKeyNotFound"
	ReasonHostUnreachable     = "HostUnreachable"
	ReasonAuthenticationError = "AuthenticationError"
	ReasonProjectNotFound     = "ProjectNotFound"
	ReasonWarehouseMissing    = "WarehouseNotConnected"
	ReasonWarehouseConnected  = "WarehouseConnected"
	ReasonConnectionValid     = "ConnectionValid"
)

// FlagsmithConnectionStatus defines the observed state of FlagsmithConnection.
type FlagsmithConnectionStatus struct {
	// Conditions represent the current state of the Flagsmith connection.
	// +patchMergeKey=type
	// +patchStrategy=merge
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// ProjectID is the resolved integer ID of the Flagsmith project.
	// +optional
	ProjectID int `json:"projectID,omitempty"`

	// ObservedGeneration represents the .metadata.generation that the status was set against.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="REACHABLE",type="string",JSONPath=".status.conditions[?(@.type=='Reachable')].status"
// +kubebuilder:printcolumn:name="AUTH",type="string",JSONPath=".status.conditions[?(@.type=='Authenticated')].status"
// +kubebuilder:printcolumn:name="WAREHOUSE",type="string",JSONPath=".status.conditions[?(@.type=='WarehouseConnected')].status"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"

// FlagsmithConnection tells the operator how to connect to one Flagsmith project and environment.
type FlagsmithConnection struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   FlagsmithConnectionSpec   `json:"spec,omitempty"`
	Status FlagsmithConnectionStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// FlagsmithConnectionList contains a list of FlagsmithConnection.
type FlagsmithConnectionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []FlagsmithConnection `json:"items"`
}

func init() {
	SchemeBuilder.Register(&FlagsmithConnection{}, &FlagsmithConnectionList{})
}
