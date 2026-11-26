package flagsmith

import (
	"context"
)

// Client provides access to the Flagsmith Management API.
// Phase 1 defines methods needed for FlagsmithConnection reconciliation.
// Later phases extend this interface without breaking existing callers.
type Client interface {
	// CheckReachability verifies that the Flagsmith API endpoint is responding.
	CheckReachability(ctx context.Context) error

	// CheckAuthentication verifies that the management API key is accepted.
	CheckAuthentication(ctx context.Context) error

	// ResolveProject resolves a project name or ID to an integer project ID.
	ResolveProject(ctx context.Context, project string) (int, error)

	// ListWarehouseConnections returns warehouse connections for an environment.
	ListWarehouseConnections(ctx context.Context, envKey string) ([]WarehouseConnection, error)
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
