package fake

import (
	"context"
	"fmt"
	"strings"
	"sync"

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

	// Feature storage & errors
	NextFeatureID   int
	NextOptionID    int
	NextStateID     int
	Features        map[int]*flagsmith.Feature
	FeatureStates   map[int]*flagsmith.FeatureState // key: featureID
	Experiments     []flagsmith.ExperimentSummary
	FeatureGetErr   error
	FeatureCreateErr error
	FeatureUpdateErr error
	FeatureDeleteErr error
	OptionCreateErr  error
	OptionUpdateErr  error
	OptionDeleteErr  error
	StateGetErr      error
	StateUpdateErr   error
	ExperimentsErr   error

	// Call tracking
	Calls      []string
	WriteCalls []string
}

// NewClient returns a fake client with default healthy configuration.
func NewClient() *Client {
	return &Client{
		ProjectID:     1,
		NextFeatureID: 100,
		NextOptionID:  500,
		NextStateID:   1000,
		Features:      make(map[int]*flagsmith.Feature),
		FeatureStates: make(map[int]*flagsmith.FeatureState),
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
			// Return a copy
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

	// Validation: variation requires non-empty key
	if strings.TrimSpace(opt.Key) == "" {
		return nil, &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 400, Message: "Key is required on multivariate option"}
	}
	// Validation: control is reserved
	if opt.Key == "control" {
		return nil, &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 400, Message: "Variation key 'control' is reserved for control arm"}
	}

	// Lock check: running experiment rejects option changes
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

// ListExperiments implements flagsmith.Client.
func (f *Client) ListExperiments(ctx context.Context, envKey string) ([]flagsmith.ExperimentSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("ListExperiments(%s)", envKey))
	if f.ExperimentsErr != nil {
		return nil, f.ExperimentsErr
	}
	return f.Experiments, nil
}

// StartFakeExperiment simulates starting an experiment on a feature to lock it.
func (f *Client) StartFakeExperiment(featureID int, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Experiments = append(f.Experiments, flagsmith.ExperimentSummary{
		ID:      len(f.Experiments) + 1,
		Name:    name,
		Feature: featureID,
		Status:  "running",
	})
}

// EndFakeExperiment marks experiments for a feature as completed, unlocking it.
func (f *Client) EndFakeExperiment(featureID int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.Experiments {
		if f.Experiments[i].Feature == featureID && f.Experiments[i].Status == "running" {
			f.Experiments[i].Status = "completed"
		}
	}
}

func (f *Client) isLocked(featureID int) bool {
	for _, exp := range f.Experiments {
		if exp.Feature == featureID && exp.Status == "running" {
			return true
		}
	}
	return false
}
