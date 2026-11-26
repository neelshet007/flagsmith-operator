package fake

import (
	"context"
	"fmt"
	"sync"

	"github.com/neelshet/flagsmith-operator/internal/flagsmith"
)

// Client is an in-memory test implementation of flagsmith.Client.
type Client struct {
	mu sync.Mutex

	// Injectable responses & errors
	ReachabilityErr      error
	AuthErr              error
	ProjectID            int
	ProjectErr           error
	WarehouseConnections []flagsmith.WarehouseConnection
	WarehouseErr         error

	// Call tracking
	Calls []string
}

// NewClient returns a fake client with default healthy configuration.
func NewClient() *Client {
	return &Client{
		ProjectID: 1,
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
	f.Calls = append(f.Calls, fmt.Sprintf("ResolveProject:%s", project))
	if f.ProjectErr != nil {
		return 0, f.ProjectErr
	}
	if f.ProjectID <= 0 {
		return 1, nil
	}
	return f.ProjectID, nil
}

// ListWarehouseConnections implements flagsmith.Client.
func (f *Client) ListWarehouseConnections(ctx context.Context, envKey string) ([]flagsmith.WarehouseConnection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf("ListWarehouseConnections:%s", envKey))
	if f.WarehouseErr != nil {
		return nil, f.WarehouseErr
	}
	return f.WarehouseConnections, nil
}

// GetCalls returns a snapshot of recorded calls.
func (f *Client) GetCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	cpy := make([]string, len(f.Calls))
	copy(cpy, f.Calls)
	return cpy
}

// ResetCalls clears the recorded calls.
func (f *Client) ResetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = nil
}
