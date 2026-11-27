package fake

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/neelshet/flagsmith-operator/internal/flagsmith"
)

// Client is an in-memory test implementation of flagsmith.Client.
type Client struct {
	mu sync.Mutex

	// Connection responses & errors
	ReachabilityErr      error
	AuthErr              error
	ProjectID            int
	ProjectErr           error
	WarehouseConnections []flagsmith.WarehouseConnection
	WarehouseErr         error

	// Storage
	NextFeatureID    int
	NextOptionID     int
	NextStateID      int
	NextMetricID     int
	NextExperimentID int
	Features         map[int]*flagsmith.Feature
	FeatureStates    map[int]*flagsmith.FeatureState // key: featureID
	Metrics          map[int]*flagsmith.Metric
	ExperimentsList  map[int]*flagsmith.Experiment
	Results          map[int]*flagsmith.ExperimentResults
	LastRefreshAt    map[int]time.Time

	// Error injections
	FeatureGetErr       error
	FeatureCreateErr    error
	FeatureUpdateErr    error
	FeatureDeleteErr    error
	OptionCreateErr     error
	OptionUpdateErr     error
	OptionDeleteErr     error
	StateGetErr         error
	StateUpdateErr      error
	MetricGetErr        error
	MetricCreateErr     error
	ExperimentGetErr    error
	ExperimentCreateErr error
	ExperimentStartErr  error
	EndExperimentErr    error
	UpdateRolloutErr    error
	RefreshErr          error
	ResultsErr          error
	ExperimentsErr      error

	// Behaviors
	EnforceRateLimit bool
	InjectSRM        bool

	// Call tracking
	Calls      []string
	WriteCalls []string
}

// NewClient returns a fake client with default healthy configuration.
func NewClient() *Client {
	return &Client{
		ProjectID:        1,
		NextFeatureID:    100,
		NextOptionID:     500,
		NextStateID:      1000,
		NextMetricID:     10,
		NextExperimentID: 50,
		Features:         make(map[int]*flagsmith.Feature),
		FeatureStates:    make(map[int]*flagsmith.FeatureState),
		Metrics:          make(map[int]*flagsmith.Metric),
		ExperimentsList:  make(map[int]*flagsmith.Experiment),
		Results:          make(map[int]*flagsmith.ExperimentResults),
		LastRefreshAt:    make(map[int]time.Time),
		WarehouseConnections: []flagsmith.WarehouseConnection{
			{
				ID:            1,
				WarehouseType: "postgres",
				Status:        "connected",
				Name:          "Default Warehouse",
			},
		},
	}
}

// CheckReachability implements flagsmith.Client.
func (f *Client) CheckReachability(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, "CheckReachability")
	return f.ReachabilityErr
}

// CheckAuthentication implements flagsmith.Client.
func (f *Client) CheckAuthentication(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, "CheckAuthentication")
	return f.AuthErr
}

// ResolveProject implements flagsmith.Client.
func (f *Client) ResolveProject(ctx context.Context, project string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("ResolveProject(%s)", project))
	if f.ProjectErr != nil {
		return 0, f.ProjectErr
	}
	return f.ProjectID, nil
}

// ListWarehouseConnections implements flagsmith.Client.
func (f *Client) ListWarehouseConnections(ctx context.Context, envKey string) ([]flagsmith.WarehouseConnection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("ListWarehouseConnections(%s)", envKey))
	if f.WarehouseErr != nil {
		return nil, f.WarehouseErr
	}
	return f.WarehouseConnections, nil
}

// GetFeatureByName implements flagsmith.Client.
func (f *Client) GetFeatureByName(ctx context.Context, projectID int, name string) (*flagsmith.Feature, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("GetFeatureByName(%s)", name))
	if f.FeatureGetErr != nil {
		return nil, f.FeatureGetErr
	}

	for _, feat := range f.Features {
		if feat.Name == name {
			cp := *feat
			return &cp, nil
		}
	}
	return nil, nil
}

// GetFeature implements flagsmith.Client.
func (f *Client) GetFeature(ctx context.Context, projectID int, featureID int) (*flagsmith.Feature, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("GetFeature(%d)", featureID))
	if f.FeatureGetErr != nil {
		return nil, f.FeatureGetErr
	}

	feat, ok := f.Features[featureID]
	if !ok {
		return nil, &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 404, Message: "Feature not found"}
	}
	cp := *feat
	return &cp, nil
}

// CreateFeature implements flagsmith.Client.
func (f *Client) CreateFeature(ctx context.Context, projectID int, feature *flagsmith.Feature) (*flagsmith.Feature, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("CreateFeature(%s)", feature.Name))
	f.WriteCalls = append(f.WriteCalls, fmt.Sprintf("CreateFeature(%s)", feature.Name))
	if f.FeatureCreateErr != nil {
		return nil, f.FeatureCreateErr
	}

	f.NextFeatureID++
	feat := *feature
	feat.ID = f.NextFeatureID

	f.Features[feat.ID] = &feat

	// Create default FeatureState
	f.NextStateID++
	f.FeatureStates[feat.ID] = &flagsmith.FeatureState{
		ID:                f.NextStateID,
		Feature:           feat.ID,
		Enabled:           feat.DefaultEnabled,
		FeatureStateValue: feat.InitialValue,
	}

	cp := feat
	return &cp, nil
}

// UpdateFeature implements flagsmith.Client.
func (f *Client) UpdateFeature(ctx context.Context, projectID int, feature *flagsmith.Feature) (*flagsmith.Feature, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("UpdateFeature(%d)", feature.ID))
	f.WriteCalls = append(f.WriteCalls, fmt.Sprintf("UpdateFeature(%d)", feature.ID))
	if f.FeatureUpdateErr != nil {
		return nil, f.FeatureUpdateErr
	}

	existing, ok := f.Features[feature.ID]
	if !ok {
		return nil, &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 404, Message: "Feature not found"}
	}

	existing.Description = feature.Description
	existing.DefaultEnabled = feature.DefaultEnabled
	existing.InitialValue = feature.InitialValue

	cp := *existing
	return &cp, nil
}

// DeleteFeature implements flagsmith.Client.
func (f *Client) DeleteFeature(ctx context.Context, projectID int, featureID int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("DeleteFeature(%d)", featureID))
	f.WriteCalls = append(f.WriteCalls, fmt.Sprintf("DeleteFeature(%d)", featureID))
	if f.FeatureDeleteErr != nil {
		return f.FeatureDeleteErr
	}

	delete(f.Features, featureID)
	delete(f.FeatureStates, featureID)
	return nil
}

// CreateMultivariateOption implements flagsmith.Client.
func (f *Client) CreateMultivariateOption(ctx context.Context, projectID int, featureID int, opt *flagsmith.MultivariateOption) (*flagsmith.MultivariateOption, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("CreateMultivariateOption(%d, %s)", featureID, opt.Key))
	f.WriteCalls = append(f.WriteCalls, fmt.Sprintf("CreateMultivariateOption(%d, %s)", featureID, opt.Key))
	if f.OptionCreateErr != nil {
		return nil, f.OptionCreateErr
	}

	if strings.TrimSpace(opt.Key) == "" {
		return nil, &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 400, Message: "Key is required on multivariate option"}
	}
	if opt.Key == "control" {
		return nil, &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 400, Message: "Variation key 'control' is reserved for control arm"}
	}

	if f.isLocked(featureID) {
		return nil, &flagsmith.Error{
			Class:      flagsmith.ClassLocked,
			StatusCode: 400,
			Message:    "Feature is locked by an active experiment; variation modifications are rejected",
		}
	}

	feat, ok := f.Features[featureID]
	if !ok {
		return nil, &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 404, Message: "Feature not found"}
	}

	f.NextOptionID++
	newOpt := *opt
	newOpt.ID = f.NextOptionID
	newOpt.Feature = featureID

	feat.MultivariateOptions = append(feat.MultivariateOptions, newOpt)
	return &newOpt, nil
}

// UpdateMultivariateOption implements flagsmith.Client.
func (f *Client) UpdateMultivariateOption(ctx context.Context, projectID int, featureID int, optID int, opt *flagsmith.MultivariateOption) (*flagsmith.MultivariateOption, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("UpdateMultivariateOption(%d, %d)", featureID, optID))
	f.WriteCalls = append(f.WriteCalls, fmt.Sprintf("UpdateMultivariateOption(%d, %d)", featureID, optID))
	if f.OptionUpdateErr != nil {
		return nil, f.OptionUpdateErr
	}

	if f.isLocked(featureID) {
		return nil, &flagsmith.Error{
			Class:      flagsmith.ClassLocked,
			StatusCode: 400,
			Message:    "Feature is locked by an active experiment",
		}
	}

	feat, ok := f.Features[featureID]
	if !ok {
		return nil, &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 404, Message: "Feature not found"}
	}

	for i, o := range feat.MultivariateOptions {
		if o.ID == optID {
			feat.MultivariateOptions[i].StringValue = opt.StringValue
			feat.MultivariateOptions[i].Key = opt.Key
			cp := feat.MultivariateOptions[i]
			return &cp, nil
		}
	}

	return nil, &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 404, Message: "Multivariate option not found"}
}

// DeleteMultivariateOption implements flagsmith.Client.
func (f *Client) DeleteMultivariateOption(ctx context.Context, projectID int, featureID int, optID int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("DeleteMultivariateOption(%d, %d)", featureID, optID))
	f.WriteCalls = append(f.WriteCalls, fmt.Sprintf("DeleteMultivariateOption(%d, %d)", featureID, optID))
	if f.OptionDeleteErr != nil {
		return f.OptionDeleteErr
	}

	if f.isLocked(featureID) {
		return &flagsmith.Error{
			Class:      flagsmith.ClassLocked,
			StatusCode: 400,
			Message:    "Feature is locked by an active experiment",
		}
	}

	feat, ok := f.Features[featureID]
	if !ok {
		return &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 404, Message: "Feature not found"}
	}

	var remaining []flagsmith.MultivariateOption
	for _, o := range feat.MultivariateOptions {
		if o.ID != optID {
			remaining = append(remaining, o)
		}
	}
	feat.MultivariateOptions = remaining
	return nil
}

// GetEnvironmentFeatureState implements flagsmith.Client.
func (f *Client) GetEnvironmentFeatureState(ctx context.Context, envKey string, featureID int) (*flagsmith.FeatureState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("GetEnvironmentFeatureState(%d)", featureID))
	if f.StateGetErr != nil {
		return nil, f.StateGetErr
	}

	st, ok := f.FeatureStates[featureID]
	if !ok {
		return nil, nil
	}
	cp := *st
	return &cp, nil
}

// UpdateEnvironmentFeatureState implements flagsmith.Client.
func (f *Client) UpdateEnvironmentFeatureState(ctx context.Context, envKey string, stateID int, state *flagsmith.FeatureState) (*flagsmith.FeatureState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("UpdateEnvironmentFeatureState(%d)", stateID))
	f.WriteCalls = append(f.WriteCalls, fmt.Sprintf("UpdateEnvironmentFeatureState(%d)", stateID))
	if f.StateUpdateErr != nil {
		return nil, f.StateUpdateErr
	}

	if f.isLocked(state.Feature) {
		return nil, &flagsmith.Error{
			Class:      flagsmith.ClassLocked,
			StatusCode: 400,
			Message:    "Feature is locked by an active experiment; allocations cannot be updated",
		}
	}

	f.FeatureStates[state.Feature] = state
	cp := *state
	return &cp, nil
}

// GetMetricByName implements flagsmith.Client.
func (f *Client) GetMetricByName(ctx context.Context, envKey string, name string) (*flagsmith.Metric, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("GetMetricByName(%s)", name))
	if f.MetricGetErr != nil {
		return nil, f.MetricGetErr
	}

	for _, m := range f.Metrics {
		if m.Name == name {
			cp := *m
			return &cp, nil
		}
	}
	return nil, nil
}

// CreateMetric implements flagsmith.Client.
func (f *Client) CreateMetric(ctx context.Context, envKey string, metric *flagsmith.Metric) (*flagsmith.Metric, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("CreateMetric(%s)", metric.Name))
	f.WriteCalls = append(f.WriteCalls, fmt.Sprintf("CreateMetric(%s)", metric.Name))
	if f.MetricCreateErr != nil {
		return nil, f.MetricCreateErr
	}

	f.NextMetricID++
	m := *metric
	m.ID = f.NextMetricID
	f.Metrics[m.ID] = &m
	cp := m
	return &cp, nil
}

// ListExperiments implements flagsmith.Client.
func (f *Client) ListExperiments(ctx context.Context, envKey string) ([]flagsmith.ExperimentSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("ListExperiments(%s)", envKey))
	if f.ExperimentsErr != nil {
		return nil, f.ExperimentsErr
	}

	var summaries []flagsmith.ExperimentSummary
	for _, exp := range f.ExperimentsList {
		featID := extractFeatureID(exp.Feature)
		summaries = append(summaries, flagsmith.ExperimentSummary{
			ID:      exp.ID,
			Name:    exp.Name,
			Feature: featID,
			Status:  exp.Status,
		})
	}
	return summaries, nil
}

// GetExperimentByName implements flagsmith.Client.
func (f *Client) GetExperimentByName(ctx context.Context, envKey string, name string) (*flagsmith.Experiment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("GetExperimentByName(%s)", name))
	if f.ExperimentGetErr != nil {
		return nil, f.ExperimentGetErr
	}

	for _, exp := range f.ExperimentsList {
		if exp.Name == name {
			cp := *exp
			return &cp, nil
		}
	}
	return nil, nil
}

// GetExperiment implements flagsmith.Client.
func (f *Client) GetExperiment(ctx context.Context, envKey string, expID int) (*flagsmith.Experiment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("GetExperiment(%d)", expID))
	if f.ExperimentGetErr != nil {
		return nil, f.ExperimentGetErr
	}

	exp, ok := f.ExperimentsList[expID]
	if !ok {
		return nil, &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 404, Message: "Experiment not found"}
	}
	cp := *exp
	return &cp, nil
}

// CreateExperiment implements flagsmith.Client.
func (f *Client) CreateExperiment(ctx context.Context, envKey string, exp *flagsmith.Experiment) (*flagsmith.Experiment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("CreateExperiment(%s)", exp.Name))
	f.WriteCalls = append(f.WriteCalls, fmt.Sprintf("CreateExperiment(%s)", exp.Name))
	if f.ExperimentCreateErr != nil {
		return nil, f.ExperimentCreateErr
	}

	featID := extractFeatureID(exp.Feature)
	// A feature can only be in one active experiment
	if f.isLocked(featID) {
		return nil, &flagsmith.Error{
			Class:      flagsmith.ClassTerminal,
			StatusCode: 400,
			Message:    "Feature is already part of an active experiment",
		}
	}

	f.NextExperimentID++
	e := *exp
	e.ID = f.NextExperimentID
	e.Status = "created"
	f.ExperimentsList[e.ID] = &e

	cp := e
	return &cp, nil
}

// StartExperiment implements flagsmith.Client.
func (f *Client) StartExperiment(ctx context.Context, envKey string, expID int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("StartExperiment(%d)", expID))
	f.WriteCalls = append(f.WriteCalls, fmt.Sprintf("StartExperiment(%d)", expID))
	if f.ExperimentStartErr != nil {
		return f.ExperimentStartErr
	}

	exp, ok := f.ExperimentsList[expID]
	if !ok {
		return &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 404, Message: "Experiment not found"}
	}

	exp.Status = "running"
	nowStr := time.Now().UTC().Format(time.RFC3339)
	exp.StartedAt = &nowStr
	return nil
}

// EndExperiment implements flagsmith.Client.
func (f *Client) EndExperiment(ctx context.Context, envKey string, expID int, req *flagsmith.EndExperimentRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("EndExperiment(%d)", expID))
	f.WriteCalls = append(f.WriteCalls, fmt.Sprintf("EndExperiment(%d)", expID))
	if f.EndExperimentErr != nil {
		return f.EndExperimentErr
	}

	exp, ok := f.ExperimentsList[expID]
	if !ok {
		return &flagsmith.Error{
			Class:      flagsmith.ClassTerminal,
			StatusCode: 404,
			Message:    "experiment not found",
		}
	}

	// Idempotent: if already completed, do nothing
	if exp.Status == "completed" {
		return nil
	}

	exp.Status = "completed"
	endedAt := time.Now().UTC().Format(time.RFC3339)
	exp.EndedAt = &endedAt
	if req != nil {
		exp.RolloutDecision = &req.RolloutDecision
		exp.RolloutVariant = req.RolloutVariant
	}

	// Freeze results
	if res, ok := f.Results[expID]; ok && res.Results.Payload.Metrics != nil {
		res.Results.IsFinal = true
	}

	// Flagsmith completes experiment by allocating 100% to the chosen variant
	featID := extractFeatureID(exp.Feature)
	if req != nil && req.RolloutDecision == "variant" && req.RolloutVariant != nil {
		if st, ok := f.FeatureStates[featID]; ok {
			st.MultivariateFeatureStateValues = []flagsmith.MultivariateFeatureStateValue{
				{
					MultivariateFeatureOption: *req.RolloutVariant,
					PercentageAllocation:      100.0,
				},
			}
		}
		if feat, ok := f.Features[featID]; ok {
			for i := range feat.MultivariateOptions {
				if feat.MultivariateOptions[i].ID == *req.RolloutVariant {
					feat.MultivariateOptions[i].DefaultPercentageAllocation = 100.0
				} else {
					feat.MultivariateOptions[i].DefaultPercentageAllocation = 0.0
				}
			}
		}
	}

	return nil
}

// UpdateExperimentRollout implements flagsmith.Client.
func (f *Client) UpdateExperimentRollout(ctx context.Context, envKey string, expID int, rolloutPct int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("UpdateExperimentRollout(%d, %d)", expID, rolloutPct))
	f.WriteCalls = append(f.WriteCalls, fmt.Sprintf("UpdateExperimentRollout(%d, %d)", expID, rolloutPct))
	if f.UpdateRolloutErr != nil {
		return f.UpdateRolloutErr
	}

	exp, ok := f.ExperimentsList[expID]
	if !ok {
		return &flagsmith.Error{
			Class:      flagsmith.ClassTerminal,
			StatusCode: 404,
			Message:    "experiment not found",
		}
	}
	if exp.ExperimentRollout != nil {
		exp.ExperimentRollout.RolloutPercentage = float64(rolloutPct)
	}
	return nil
}

// RefreshExperimentResults implements flagsmith.Client.
func (f *Client) RefreshExperimentResults(ctx context.Context, envKey string, expID int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("RefreshExperimentResults(%d)", expID))
	f.WriteCalls = append(f.WriteCalls, fmt.Sprintf("RefreshExperimentResults(%d)", expID))
	if f.RefreshErr != nil {
		return f.RefreshErr
	}

	if f.EnforceRateLimit {
		if last, ok := f.LastRefreshAt[expID]; ok {
			elapsed := time.Since(last)
			if elapsed < 5*time.Minute {
				waitSec := int((5*time.Minute - elapsed).Seconds())
				return &flagsmith.Error{
					Class:      flagsmith.ClassTransient,
					StatusCode: 429,
					Message:    fmt.Sprintf("Request was throttled. Expected available in %d seconds.", waitSec),
					RetryAfter: 5*time.Minute - elapsed,
				}
			}
		}
	}
	f.LastRefreshAt[expID] = time.Now()
	return nil
}

// GetExperimentResults implements flagsmith.Client.
func (f *Client) GetExperimentResults(ctx context.Context, envKey string, expID int) (*flagsmith.ExperimentResults, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("GetExperimentResults(%d)", expID))
	if f.ResultsErr != nil {
		return nil, f.ResultsErr
	}

	// If custom result injected, return it
	if res, ok := f.Results[expID]; ok {
		cp := *res
		if f.InjectSRM {
			srmVal := 0.0001
			cp.Results.Payload.SRMPValue = &srmVal
		}
		return &cp, nil
	}

	// Default synthetic result
	exp, ok := f.ExperimentsList[expID]
	if !ok {
		return nil, &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 404, Message: "Experiment not found"}
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	res := &flagsmith.ExperimentResults{
		Results: flagsmith.ExperimentResultsDetail{
			AsOf:               nowStr,
			RefreshRequestedAt: nowStr,
			IsFinal:            exp.Status == "completed",
			Payload: flagsmith.ExperimentResultsPayload{
				Metrics: []flagsmith.ExperimentMetricResult{
					{
						MetricID: 1,
						Variants: map[string]flagsmith.ExperimentVariantStats{
							"control": {N: 150, Sum: 22.0, SumSquares: 22.0},
							"green":   {N: 150, Sum: 45.0, SumSquares: 45.0},
						},
						Inference: map[string]*flagsmith.ExperimentInferenceStats{
							"green": {
								Lift:        0.45,
								CILow:       0.15,
								CIHigh:      0.75,
								ChanceToWin: 0.98,
							},
						},
					},
				},
				ExposuresTimeseries: &flagsmith.ExperimentTimeseriesPayload{
					Granularity: "hour",
					Points: []flagsmith.ExperimentTimeseriesPoint{
						{
							Bucket:        nowStr,
							NewIdentities: map[string]int{"control": 150, "green": 150},
						},
					},
				},
			},
		},
	}

	if f.InjectSRM {
		srmVal := 0.0001
		res.Results.Payload.SRMPValue = &srmVal
	}

	return res, nil
}

// StartFakeExperiment simulates starting an experiment on a feature to lock it.
func (f *Client) StartFakeExperiment(featureID int, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.NextExperimentID++
	f.ExperimentsList[f.NextExperimentID] = &flagsmith.Experiment{
		ID:      f.NextExperimentID,
		Name:    name,
		Feature: featureID,
		Status:  "running",
	}
}

// EndFakeExperiment marks experiments for a feature as completed, unlocking it.
func (f *Client) EndFakeExperiment(featureID int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, exp := range f.ExperimentsList {
		featID := extractFeatureID(exp.Feature)
		if featID == featureID && exp.Status == "running" {
			exp.Status = "completed"
		}
	}
}

func (f *Client) isLocked(featureID int) bool {
	for _, exp := range f.ExperimentsList {
		featID := extractFeatureID(exp.Feature)
		if featID == featureID && exp.Status == "running" {
			return true
		}
	}
	return false
}

func extractFeatureID(feat interface{}) int {
	switch v := feat.(type) {
	case int:
		return v
	case float64:
		return int(v)
	case map[string]interface{}:
		if idVal, ok := v["id"]; ok {
			if idInt, ok := idVal.(int); ok {
				return idInt
			}
			if idFloat, ok := idVal.(float64); ok {
				return int(idFloat)
			}
		}
	}
	return 0
}
