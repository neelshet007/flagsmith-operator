package flagsmith

import (
	"context"
)

// Client provides access to the Flagsmith Management API.
type Client interface {
	// Connection verification methods
	CheckReachability(ctx context.Context) error
	CheckAuthentication(ctx context.Context) error
	ResolveProject(ctx context.Context, project string) (int, error)
	ListWarehouseConnections(ctx context.Context, envKey string) ([]WarehouseConnection, error)

	// Feature operations
	GetFeatureByName(ctx context.Context, projectID int, name string) (*Feature, error)
	GetFeature(ctx context.Context, projectID int, featureID int) (*Feature, error)
	CreateFeature(ctx context.Context, projectID int, feature *Feature) (*Feature, error)
	UpdateFeature(ctx context.Context, projectID int, feature *Feature) (*Feature, error)
	DeleteFeature(ctx context.Context, projectID int, featureID int) error

	// Multivariate option operations (in-place by key)
	CreateMultivariateOption(ctx context.Context, projectID int, featureID int, opt *MultivariateOption) (*MultivariateOption, error)
	UpdateMultivariateOption(ctx context.Context, projectID int, featureID int, optID int, opt *MultivariateOption) (*MultivariateOption, error)
	DeleteMultivariateOption(ctx context.Context, projectID int, featureID int, optID int) error

	// Environment feature state operations
	GetEnvironmentFeatureState(ctx context.Context, envKey string, featureID int) (*FeatureState, error)
	UpdateEnvironmentFeatureState(ctx context.Context, envKey string, stateID int, state *FeatureState) (*FeatureState, error)

	// Experiments listing (for lock checking & discovery)
	ListExperiments(ctx context.Context, envKey string) ([]ExperimentSummary, error)
}

// WarehouseConnection represents a data warehouse configured in Flagsmith for an environment.
type WarehouseConnection struct {
	ID            int    `json:"id"`
	WarehouseType string `json:"warehouse_type"`
	Status        string `json:"status"`
	Name          string `json:"name,omitempty"`
}

// Project represents a Flagsmith project summary.
type Project struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// Feature represents a Flagsmith feature.
type Feature struct {
	ID                  int                  `json:"id,omitempty"`
	Name                string               `json:"name"`
	Type                string               `json:"type"` // "STANDARD" or "MULTIVARIATE"
	InitialValue        string               `json:"initial_value,omitempty"`
	DefaultEnabled      bool                 `json:"default_enabled"`
	Description         string               `json:"description,omitempty"`
	MultivariateOptions []MultivariateOption `json:"multivariate_options,omitempty"`
}

// MultivariateOption represents a keyed variation of a feature.
type MultivariateOption struct {
	ID                          int     `json:"id,omitempty"`
	Feature                     int     `json:"feature,omitempty"`
	Key                         string  `json:"key"`
	Type                        string  `json:"type"` // "unicode", "int", "bool"
	StringValue                 string  `json:"string_value,omitempty"`
	DefaultPercentageAllocation float64 `json:"default_percentage_allocation"`
}

// FeatureState represents the environment-scoped state of a feature.
type FeatureState struct {
	ID                             int                             `json:"id,omitempty"`
	Feature                        int                             `json:"feature"`
	Enabled                        bool                            `json:"enabled"`
	FeatureStateValue              interface{}                     `json:"feature_state_value,omitempty"`
	MultivariateFeatureStateValues []MultivariateFeatureStateValue `json:"multivariate_feature_state_values,omitempty"`
}

// MultivariateFeatureStateValue links an option to its percentage allocation.
type MultivariateFeatureStateValue struct {
	ID                        int     `json:"id,omitempty"`
	MultivariateFeatureOption int     `json:"multivariate_feature_option"`
	PercentageAllocation      float64 `json:"percentage_allocation"`
}

// ExperimentSummary represents summary info about an experiment in an environment.
type ExperimentSummary struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Feature int    `json:"feature"` // feature ID
	Status  string `json:"status"`  // "created", "running", "completed"
}
