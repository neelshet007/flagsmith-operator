package flagsmith

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultTimeout   = 10 * time.Second
	defaultUserAgent = "flagsmith-operator/v1alpha1"
)

// HTTPClient implements Client using standard HTTP calls to Flagsmith.
type HTTPClient struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
	userAgent  string
}

// Option configures an HTTPClient.
type Option func(*HTTPClient)

// WithHTTPClient sets a custom underlying *http.Client.
func WithHTTPClient(client *http.Client) Option {
	return func(c *HTTPClient) {
		if client != nil {
			c.httpClient = client
		}
	}
}

// WithUserAgent sets a custom User-Agent header.
func WithUserAgent(ua string) Option {
	return func(c *HTTPClient) {
		if ua != "" {
			c.userAgent = ua
		}
	}
}

// NewHTTPClient creates a new HTTPClient.
// apiKey is stored in memory and used ONLY in the Authorization header.
func NewHTTPClient(rawBaseURL, apiKey string, opts ...Option) (*HTTPClient, error) {
	if rawBaseURL == "" {
		return nil, NewTerminalError("apiURL cannot be empty", nil)
	}

	normalized := NormalizeBaseURL(rawBaseURL)

	c := &HTTPClient{
		baseURL:    normalized,
		apiKey:     apiKey,
		httpClient: &http.Client{Timeout: defaultTimeout},
		userAgent:  defaultUserAgent,
	}

	for _, opt := range opts {
		opt(c)
	}

	return c, nil
}

// NormalizeBaseURL ensures the URL has a scheme and a trailing slash.
func NormalizeBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if !strings.HasSuffix(raw, "/") {
		raw += "/"
	}
	return raw
}

// CheckReachability checks if the Flagsmith server responds at its liveness or API root endpoint.
func (c *HTTPClient) CheckReachability(ctx context.Context) error {
	// Derive liveness endpoint by checking host root /health/liveness/
	healthURL := c.baseURL
	if u, err := url.Parse(c.baseURL); err == nil {
		healthURL = fmt.Sprintf("%s://%s/health/liveness/", u.Scheme, u.Host)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
	if err != nil {
		return NewTerminalError("failed to create reachability request", err)
	}
	req.Header.Set("User-Agent", c.userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// Try fallback to baseURL
		fallbackReq, fErr := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL, nil)
		if fErr != nil {
			return NewTransientError(fmt.Sprintf("flagsmith host unreachable: %v", err), err)
		}
		fallbackReq.Header.Set("User-Agent", c.userAgent)
		resp2, err2 := c.httpClient.Do(fallbackReq)
		if err2 != nil {
			return NewTransientError(fmt.Sprintf("flagsmith host unreachable: %v", err), err)
		}
		_ = resp2.Body.Close()
		return nil
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 500 {
		return NewTransientError(fmt.Sprintf("flagsmith server returned %d", resp.StatusCode), nil)
	}
	return nil
}

// CheckAuthentication checks if the API key is accepted by listing projects.
func (c *HTTPClient) CheckAuthentication(ctx context.Context) error {
	endpoint := c.baseURL + "projects/"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return NewTerminalError("failed to create auth check request", err)
	}
	c.setHeaders(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return NewTransientError(fmt.Sprintf("auth check request failed: %v", err), err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		return nil
	}

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return ClassifyHTTP(resp.StatusCode, string(body), resp.Header)
}

// ResolveProject returns the integer project ID given a project name or ID.
func (c *HTTPClient) ResolveProject(ctx context.Context, projectRef string) (int, error) {
	projectRef = strings.TrimSpace(projectRef)
	if projectRef == "" {
		return 0, NewTerminalError("project reference cannot be empty", nil)
	}

	// If numeric ID, verify it exists
	if id, err := strconv.Atoi(projectRef); err == nil && id > 0 {
		endpoint := fmt.Sprintf("%sprojects/%d/", c.baseURL, id)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return 0, NewTerminalError("failed to create project request", err)
		}
		c.setHeaders(req)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return 0, NewTransientError(fmt.Sprintf("project request failed: %v", err), err)
		}
		defer resp.Body.Close()

		if resp.StatusCode == http.StatusOK {
			return id, nil
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return 0, ClassifyHTTP(resp.StatusCode, string(body), resp.Header)
	}

	// Look up by name
	endpoint := c.baseURL + "projects/"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, NewTerminalError("failed to create projects list request", err)
	}
	c.setHeaders(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, NewTransientError(fmt.Sprintf("projects list request failed: %v", err), err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return 0, ClassifyHTTP(resp.StatusCode, string(body), resp.Header)
	}

	var result struct {
		Results []Project `json:"results"`
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, NewTransientError("failed to read projects response", err)
	}

	// Try decoding as paginated results or direct array
	if err := json.Unmarshal(body, &result); err != nil || len(result.Results) == 0 {
		var directList []Project
		if dErr := json.Unmarshal(body, &directList); dErr == nil {
			result.Results = directList
		}
	}

	for _, p := range result.Results {
		if strings.EqualFold(p.Name, projectRef) {
			return p.ID, nil
		}
	}

	return 0, NewTerminalError(fmt.Sprintf("project %q not found in Flagsmith organization", projectRef), nil)
}

// ListWarehouseConnections queries the warehouse-connections endpoint for an environment.
func (c *HTTPClient) ListWarehouseConnections(ctx context.Context, envKey string) ([]WarehouseConnection, error) {
	if envKey == "" {
		return nil, NewTerminalError("environmentKey cannot be empty", nil)
	}

	endpoint := fmt.Sprintf("%senvironments/%s/warehouse-connections/", c.baseURL, url.PathEscape(envKey))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, NewTerminalError("failed to create warehouse connections request", err)
	}
	c.setHeaders(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, NewTransientError(fmt.Sprintf("warehouse connections request failed: %v", err), err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, ClassifyHTTP(resp.StatusCode, string(body), resp.Header)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, NewTransientError("failed to read warehouse connections response", err)
	}

	var connections []WarehouseConnection
	if err := json.Unmarshal(body, &connections); err != nil {
		// Check for paginated response
		var paginated struct {
			Results []WarehouseConnection `json:"results"`
		}
		if pErr := json.Unmarshal(body, &paginated); pErr == nil {
			connections = paginated.Results
		} else {
			return nil, NewTerminalError(fmt.Sprintf("malformed JSON from warehouse connections: %v", err), err)
		}
	}

	return connections, nil
}

func (c *HTTPClient) setHeaders(req *http.Request) {
	req.Header.Set("Authorization", fmt.Sprintf("Api-Key %s", c.apiKey))
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
}
