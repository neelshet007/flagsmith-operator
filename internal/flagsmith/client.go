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

	// Metric operations
	GetMetricByName(ctx context.Context, envKey string, name string) (*Metric, error)
	CreateMetric(ctx context.Context, envKey string, metric *Metric) (*Metric, error)

	// Experiment operations
	ListExperiments(ctx context.Context, envKey string) ([]ExperimentSummary, error)
	GetExperimentByName(ctx context.Context, envKey string, name string) (*Experiment, error)
	GetExperiment(ctx context.Context, envKey string, expID int) (*Experiment, error)
	CreateExperiment(ctx context.Context, envKey string, exp *Experiment) (*Experiment, error)
	StartExperiment(ctx context.Context, envKey string, expID int) error
	EndExperiment(ctx context.Context, envKey string, expID int, req *EndExperimentRequest) error
	UpdateExperimentRollout(ctx context.Context, envKey string, expID int, rolloutPct int) error
	RefreshExperimentResults(ctx context.Context, envKey string, expID int) error
	GetExperimentResults(ctx context.Context, envKey string, expID int) (*ExperimentResults, error)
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

// Metric represents an experiment metric in Flagsmith.
type Metric struct {
	ID          int              `json:"id,omitempty"`
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Aggregation string           `json:"aggregation"` // "occurrence", "count", "sum", "mean"
	Direction   string           `json:"direction"`   // "up", "down", "informational"
	Definition  MetricDefinition `json:"definition"`
}

// MetricDefinition defines the event configuration for a Metric.
type MetricDefinition struct {
	Version int    `json:"version"`
	Event   string `json:"event"`
}

// ExperimentMetricRef links a metric to an experiment with expected direction.
type ExperimentMetricRef struct {
	ID                int    `json:"id,omitempty"`
	Metric            int    `json:"metric"`
	MetricName        string `json:"metric_name,omitempty"`
	ExpectedDirection string `json:"expected_direction"` // "increase", "decrease", "not_increase", "not_decrease"
}

// ExperimentRollout defines rollout configuration for an experiment.
type ExperimentRollout struct {
	Enabled                        bool                            `json:"enabled"`
	RolloutPercentage              float64                         `json:"rollout_percentage"`
	FeatureStateValue              interface{}                     `json:"feature_state_value"`
	MultivariateFeatureStateValues []MultivariateFeatureStateValue `json:"multivariate_feature_state_values"`
}

// Experiment represents a Flagsmith experiment.
type Experiment struct {
	ID                int                   `json:"id,omitempty"`
	Feature           interface{}           `json:"feature"` // integer ID or map/object
	Name              string                `json:"name"`
	Hypothesis        string                `json:"hypothesis"`
	Status            string                `json:"status,omitempty"` // "created", "running", "completed"
	Metrics           []ExperimentMetricRef `json:"metrics,omitempty"`
	ExperimentRollout *ExperimentRollout    `json:"experiment_rollout,omitempty"`
	StartedAt         *string               `json:"started_at,omitempty"`
	EndedAt           *string               `json:"ended_at,omitempty"`
	RolloutDecision   *string               `json:"rollout_decision,omitempty"`
	RolloutVariant    *int                  `json:"rollout_variant,omitempty"`
}

// EndExperimentRequest represents payload for ending/completing an experiment.
type EndExperimentRequest struct {
	RolloutDecision string `json:"rollout_decision"`
	RolloutVariant  *int   `json:"rollout_variant,omitempty"`
}

// ExperimentSummary represents summary info about an experiment in an environment.
type ExperimentSummary struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Feature int    `json:"feature"` // feature ID
	Status  string `json:"status"`  // "created", "running", "completed"
}

// ExperimentResults represents the full results payload returned by Flagsmith.
type ExperimentResults struct {
	Results ExperimentResultsDetail `json:"results"`
}

type ExperimentResultsDetail struct {
	AsOf               string                   `json:"as_of"`
	LastErrorAt        *string                  `json:"last_error_at"`
	RefreshRequestedAt string                   `json:"refresh_requested_at"`
	IsFinal            bool                     `json:"is_final"`
	Payload            ExperimentResultsPayload `json:"payload"`
}

type ExperimentResultsPayload struct {
	SRMPValue           *float64                     `json:"srm_p_value"`
	Metrics             []ExperimentMetricResult     `json:"metrics"`
	ExposuresTimeseries *ExperimentTimeseriesPayload `json:"exposures_timeseries,omitempty"`
}

type ExperimentMetricResult struct {
	MetricID  int                                  `json:"metric_id"`
	Variants  map[string]ExperimentVariantStats    `json:"variants"`
	Inference map[string]*ExperimentInferenceStats `json:"inference"`
}

type ExperimentVariantStats struct {
	N          int     `json:"n"`
	Sum        float64 `json:"sum"`
	SumSquares float64 `json:"sum_squares"`
}

type ExperimentInferenceStats struct {
	Lift        float64 `json:"lift"`
	CILow       float64 `json:"ci_low"`
	CIHigh      float64 `json:"ci_high"`
	ChanceToWin float64 `json:"chance_to_win"`
}

type ExperimentTimeseriesPayload struct {
	Points      []ExperimentTimeseriesPoint `json:"points"`
	Granularity string                      `json:"granularity"`
}

type ExperimentTimeseriesPoint struct {
	Bucket        string         `json:"bucket"`
	NewIdentities map[string]int `json:"new_identities"`
}
