package flagsmith

import (
	"context"
)

// LockChecker determines whether a Flagsmith feature is locked by an active experiment.
type LockChecker interface {
	IsFeatureLocked(ctx context.Context, envKey string, featureID int) (bool, error)
}

// APILockChecker checks whether a feature is locked by querying the Flagsmith experiments API.
type APILockChecker struct {
	Client Client
}

// NewAPILockChecker creates a new LockChecker backed by the Flagsmith Client.
func NewAPILockChecker(client Client) *APILockChecker {
	return &APILockChecker{Client: client}
}

// IsFeatureLocked returns true if any experiment for the target feature is in "running" state.
func (c *APILockChecker) IsFeatureLocked(ctx context.Context, envKey string, featureID int) (bool, error) {
	if featureID <= 0 {
		return false, nil
	}

	experiments, err := c.Client.ListExperiments(ctx, envKey)
	if err != nil {
		return false, err
	}

	for _, exp := range experiments {
		if exp.Feature == featureID && exp.Status == "running" {
			return true, nil
		}
	}

	return false, nil
}
