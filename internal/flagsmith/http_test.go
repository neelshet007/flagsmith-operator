package flagsmith_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neelshet/flagsmith-operator/internal/flagsmith"
)

func TestBaseURLNormalization(t *testing.T) {
	cases := []struct {
		input    string
		expected string
	}{
		{"http://localhost:8000/api/v1", "http://localhost:8000/api/v1/"},
		{"http://localhost:8000/api/v1/", "http://localhost:8000/api/v1/"},
		{" https://api.flagsmith.com/api/v1  ", "https://api.flagsmith.com/api/v1/"},
	}

	for _, c := range cases {
		got := flagsmith.NormalizeBaseURL(c.input)
		if got != c.expected {
			t.Errorf("NormalizeBaseURL(%q) = %q; want %q", c.input, got, c.expected)
		}
	}
}

func TestHTTPClientAgainstFixtureServer(t *testing.T) {
	// Read real fixture captured in Phase 0
	fixturePath := filepath.Join("..", "..", "testdata", "flagsmith", "warehouse_connections_get.json")
	fixtureBytes, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("failed to read fixture file: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify auth header
		auth := r.Header.Get("Authorization")
		if auth != "Api-Key valid-test-key" && !strings.Contains(r.URL.Path, "/health/") {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"detail": "Invalid API Key"}`))
			return
		}

		switch r.URL.Path {
		case "/health/liveness/":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status": "ok"}`))

		case "/api/v1/projects/":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"results": [{"id": 42, "name": "demo"}, {"id": 99, "name": "production"}]}`))

		case "/api/v1/projects/42/":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id": 42, "name": "demo"}`))

		case "/api/v1/environments/test-env/warehouse-connections/":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(fixtureBytes)

		case "/api/v1/environments/empty-env/warehouse-connections/":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[]`))

		case "/api/v1/environments/throttled-env/warehouse-connections/":
			w.Header().Set("Retry-After", "45")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"detail": "Request was throttled."}`))

		case "/api/v1/environments/error-env/warehouse-connections/":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`Server Error`))

		case "/api/v1/environments/malformed-env/warehouse-connections/":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{not valid json`))

		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"detail": "Not found"}`))
		}
	}))
	defer server.Close()

	ctx := context.Background()
	baseURL := server.URL + "/api/v1/"
	client, err := flagsmith.NewHTTPClient(baseURL, "valid-test-key")
	if err != nil {
		t.Fatalf("NewHTTPClient failed: %v", err)
	}

	// 1. Check Reachability
	if err := client.CheckReachability(ctx); err != nil {
		t.Errorf("CheckReachability failed: %v", err)
	}

	// 2. Check Authentication
	if err := client.CheckAuthentication(ctx); err != nil {
		t.Errorf("CheckAuthentication failed: %v", err)
	}

	// 3. Resolve Project by Name
	projID, err := client.ResolveProject(ctx, "demo")
	if err != nil {
		t.Errorf("ResolveProject(demo) failed: %v", err)
	}
	if projID != 42 {
		t.Errorf("ResolveProject(demo) = %d, want 42", projID)
	}

	// 4. Resolve Project by ID
	projID2, err := client.ResolveProject(ctx, "42")
	if err != nil {
		t.Errorf("ResolveProject(42) failed: %v", err)
	}
	if projID2 != 42 {
		t.Errorf("ResolveProject(42) = %d, want 42", projID2)
	}

	// 5. List Warehouse Connections (from real fixture)
	whList, err := client.ListWarehouseConnections(ctx, "test-env")
	if err != nil {
		t.Errorf("ListWarehouseConnections(test-env) failed: %v", err)
	}
	if len(whList) == 0 {
		t.Errorf("ListWarehouseConnections returned empty list from fixture")
	}

	// 6. Empty Warehouse Connections
	emptyList, err := client.ListWarehouseConnections(ctx, "empty-env")
	if err != nil {
		t.Errorf("ListWarehouseConnections(empty-env) failed: %v", err)
	}
	if len(emptyList) != 0 {
		t.Errorf("expected 0 warehouse connections, got %d", len(emptyList))
	}

	// 7. Throttled 429
	_, err = client.ListWarehouseConnections(ctx, "throttled-env")
	if !flagsmith.IsTransient(err) {
		t.Errorf("expected transient error for 429, got %v", err)
	}

	// 8. Server Error 500
	_, err = client.ListWarehouseConnections(ctx, "error-env")
	if !flagsmith.IsTransient(err) {
		t.Errorf("expected transient error for 500, got %v", err)
	}

	// 9. Malformed JSON
	_, err = client.ListWarehouseConnections(ctx, "malformed-env")
	if !flagsmith.IsTerminal(err) {
		t.Errorf("expected terminal error for malformed json, got %v", err)
	}

	// 10. Bad Auth Key
	badClient, _ := flagsmith.NewHTTPClient(baseURL, "wrong-api-key")
	err = badClient.CheckAuthentication(ctx)
	if !flagsmith.IsTerminal(err) {
		t.Errorf("expected terminal error for bad key, got %v", err)
	}
	if strings.Contains(err.Error(), "wrong-api-key") {
		t.Fatalf("API key leaked in auth error string: %s", err.Error())
	}
}

func TestHTTPClientHostUnreachable(t *testing.T) {
	// Point to non-routable / unused local port
	client, err := flagsmith.NewHTTPClient("http://127.0.0.1:59999/api/v1/", "test-key")
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	err = client.CheckReachability(ctx)
	if !flagsmith.IsTransient(err) {
		t.Errorf("expected transient error for unreachable host, got %v", err)
	}
}
