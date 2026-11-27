package flagsmith

import (
	"bytes"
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

// HTTPClient is the production HTTP implementation of Client.
type HTTPClient struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
	userAgent  string
}

// NewHTTPClient returns a new Flagsmith API HTTP client.
func NewHTTPClient(baseURL, apiKey string) (*HTTPClient, error) {
	if baseURL == "" {
		return nil, NewTerminalError("apiURL cannot be empty", nil)
	}
	if apiKey == "" {
		return nil, NewTerminalError("apiKey cannot be empty", nil)
	}

	normURL := NormalizeBaseURL(baseURL)
	u, err := url.Parse(normURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, NewTerminalError(fmt.Sprintf("invalid apiURL %q: must be a valid HTTP/HTTPS URL", baseURL), err)
	}

	return &HTTPClient{
		baseURL: normURL,
		apiKey:  apiKey,
		httpClient: &http.Client{
			Timeout: defaultTimeout,
		},
		userAgent: defaultUserAgent,
	}, nil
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
		// Fallback to baseURL
		fallbackReq, fErr := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL, nil)
		if fErr != nil {
			return NewTransientError(fmt.Sprintf("flagsmith host unreachable: %v", err), err)
		}
		fallbackReq.Header.Set("User-Agent", c.userAgent)
		fallbackResp, fbErr := c.httpClient.Do(fallbackReq)
		if fbErr != nil {
			return NewTransientError(fmt.Sprintf("flagsmith host unreachable: %v", err), fbErr)
		}
		_ = fallbackResp.Body.Close()
		return nil
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 500 {
		return NewTransientError(fmt.Sprintf("flagsmith health check returned status %d", resp.StatusCode), nil)
	}

	return nil
}

// CheckAuthentication checks if the management API key is accepted by querying /api/v1/projects/.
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

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return ClassifyHTTP(resp.StatusCode, string(body), resp.Header)
	}

	return nil
}

// ResolveProject resolves a project name or ID to an integer project ID.
func (c *HTTPClient) ResolveProject(ctx context.Context, projectRef string) (int, error) {
	if projectRef == "" {
		return 0, NewTerminalError("project reference cannot be empty", nil)
	}

	if id, err := strconv.Atoi(projectRef); err == nil && id > 0 {
		return id, nil
	}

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
	bodyBytes, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	var connections []WarehouseConnection
	if err := json.Unmarshal(bodyBytes, &connections); err != nil {
		var paginated struct {
			Results []WarehouseConnection `json:"results"`
		}
		if pErr := json.Unmarshal(bodyBytes, &paginated); pErr == nil {
			connections = paginated.Results
		} else {
			return nil, NewTerminalError(fmt.Sprintf("malformed JSON from warehouse connections: %v", err), err)
		}
	}

	return connections, nil
}

// GetFeatureByName retrieves a feature by name within a project.
func (c *HTTPClient) GetFeatureByName(ctx context.Context, projectID int, name string) (*Feature, error) {
	endpoint := fmt.Sprintf("%sprojects/%d/features/?search=%s", c.baseURL, projectID, url.QueryEscape(name))
	bodyBytes, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	var page struct {
		Results []Feature `json:"results"`
	}
	if err := json.Unmarshal(bodyBytes, &page); err != nil {
		return nil, NewTerminalError("failed to parse features list response", err)
	}

	for _, f := range page.Results {
		if f.Name == name {
			// Fetch single feature detail to ensure full multivariate_options are loaded
			return c.GetFeature(ctx, projectID, f.ID)
		}
	}

	return nil, nil // not found
}

// GetFeature retrieves a single feature by its ID.
func (c *HTTPClient) GetFeature(ctx context.Context, projectID int, featureID int) (*Feature, error) {
	endpoint := fmt.Sprintf("%sprojects/%d/features/%d/", c.baseURL, projectID, featureID)
	bodyBytes, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	var feat Feature
	if err := json.Unmarshal(bodyBytes, &feat); err != nil {
		return nil, NewTerminalError("failed to parse feature response", err)
	}
	return &feat, nil
}

// CreateFeature creates a new feature in a project.
func (c *HTTPClient) CreateFeature(ctx context.Context, projectID int, feature *Feature) (*Feature, error) {
	endpoint := fmt.Sprintf("%sprojects/%d/features/", c.baseURL, projectID)
	reqBytes, err := json.Marshal(feature)
	if err != nil {
		return nil, NewTerminalError("failed to marshal feature request", err)
	}

	bodyBytes, err := c.doRequest(ctx, http.MethodPost, endpoint, reqBytes)
	if err != nil {
		return nil, err
	}

	var created Feature
	if err := json.Unmarshal(bodyBytes, &created); err != nil {
		return nil, NewTerminalError("failed to parse created feature response", err)
	}
	return &created, nil
}

// UpdateFeature updates an existing feature in a project.
func (c *HTTPClient) UpdateFeature(ctx context.Context, projectID int, feature *Feature) (*Feature, error) {
	endpoint := fmt.Sprintf("%sprojects/%d/features/%d/", c.baseURL, projectID, feature.ID)
	reqBytes, err := json.Marshal(feature)
	if err != nil {
		return nil, NewTerminalError("failed to marshal feature update request", err)
	}

	bodyBytes, err := c.doRequest(ctx, http.MethodPut, endpoint, reqBytes)
	if err != nil {
		return nil, err
	}

	var updated Feature
	if err := json.Unmarshal(bodyBytes, &updated); err != nil {
		return nil, NewTerminalError("failed to parse updated feature response", err)
	}
	return &updated, nil
}

// DeleteFeature deletes a feature by ID.
func (c *HTTPClient) DeleteFeature(ctx context.Context, projectID int, featureID int) error {
	endpoint := fmt.Sprintf("%sprojects/%d/features/%d/", c.baseURL, projectID, featureID)
	_, err := c.doRequest(ctx, http.MethodDelete, endpoint, nil)
	return err
}

// CreateMultivariateOption adds a keyed multivariate variation to a feature.
func (c *HTTPClient) CreateMultivariateOption(ctx context.Context, projectID int, featureID int, opt *MultivariateOption) (*MultivariateOption, error) {
	endpoint := fmt.Sprintf("%sprojects/%d/features/%d/mv-options/", c.baseURL, projectID, featureID)
	opt.Feature = featureID
	if opt.Type == "" {
		opt.Type = "unicode"
	}

	reqBytes, err := json.Marshal(opt)
	if err != nil {
		return nil, NewTerminalError("failed to marshal mv-option request", err)
	}

	bodyBytes, err := c.doRequest(ctx, http.MethodPost, endpoint, reqBytes)
	if err != nil {
		return nil, err
	}

	var created MultivariateOption
	if err := json.Unmarshal(bodyBytes, &created); err != nil {
		return nil, NewTerminalError("failed to parse created mv-option response", err)
	}
	return &created, nil
}

// UpdateMultivariateOption updates a multivariate variation in place.
func (c *HTTPClient) UpdateMultivariateOption(ctx context.Context, projectID int, featureID int, optID int, opt *MultivariateOption) (*MultivariateOption, error) {
	endpoint := fmt.Sprintf("%sprojects/%d/features/%d/mv-options/%d/", c.baseURL, projectID, featureID, optID)
	opt.Feature = featureID
	if opt.Type == "" {
		opt.Type = "unicode"
	}

	reqBytes, err := json.Marshal(opt)
	if err != nil {
		return nil, NewTerminalError("failed to marshal mv-option update", err)
	}

	bodyBytes, err := c.doRequest(ctx, http.MethodPut, endpoint, reqBytes)
	if err != nil {
		return nil, err
	}

	var updated MultivariateOption
	if err := json.Unmarshal(bodyBytes, &updated); err != nil {
		return nil, NewTerminalError("failed to parse updated mv-option response", err)
	}
	return &updated, nil
}

// DeleteMultivariateOption deletes a multivariate variation in place.
func (c *HTTPClient) DeleteMultivariateOption(ctx context.Context, projectID int, featureID int, optID int) error {
	endpoint := fmt.Sprintf("%sprojects/%d/features/%d/mv-options/%d/", c.baseURL, projectID, featureID, optID)
	_, err := c.doRequest(ctx, http.MethodDelete, endpoint, nil)
	return err
}

// GetEnvironmentFeatureState reads the environment-scoped state for a feature.
func (c *HTTPClient) GetEnvironmentFeatureState(ctx context.Context, envKey string, featureID int) (*FeatureState, error) {
	endpoint := fmt.Sprintf("%senvironments/%s/featurestates/?feature=%d", c.baseURL, url.PathEscape(envKey), featureID)
	bodyBytes, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	var page struct {
		Results []FeatureState `json:"results"`
	}
	if err := json.Unmarshal(bodyBytes, &page); err != nil {
		return nil, NewTerminalError("failed to parse feature states response", err)
	}

	if len(page.Results) == 0 {
		return nil, nil // not found
	}
	return &page.Results[0], nil
}

// UpdateEnvironmentFeatureState updates the environment feature state (enabled, control value, allocations).
func (c *HTTPClient) UpdateEnvironmentFeatureState(ctx context.Context, envKey string, stateID int, state *FeatureState) (*FeatureState, error) {
	endpoint := fmt.Sprintf("%senvironments/%s/featurestates/%d/", c.baseURL, url.PathEscape(envKey), stateID)
	reqBytes, err := json.Marshal(state)
	if err != nil {
		return nil, NewTerminalError("failed to marshal feature state update request", err)
	}

	bodyBytes, err := c.doRequest(ctx, http.MethodPut, endpoint, reqBytes)
	if err != nil {
		return nil, err
	}

	var updated FeatureState
	if err := json.Unmarshal(bodyBytes, &updated); err != nil {
		return nil, NewTerminalError("failed to parse updated feature state response", err)
	}
	return &updated, nil
}

// ListExperiments queries the experiments endpoint for an environment.
func (c *HTTPClient) ListExperiments(ctx context.Context, envKey string) ([]ExperimentSummary, error) {
	endpoint := fmt.Sprintf("%senvironments/%s/experiments/", c.baseURL, url.PathEscape(envKey))
	bodyBytes, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	var rawPage struct {
		Results []json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(bodyBytes, &rawPage); err != nil {
		return nil, NewTerminalError("failed to parse experiments response", err)
	}

	var summaries []ExperimentSummary
	for _, item := range rawPage.Results {
		var generic struct {
			ID      int             `json:"id"`
			Name    string          `json:"name"`
			Status  string          `json:"status"`
			Feature json.RawMessage `json:"feature"`
		}
		if err := json.Unmarshal(item, &generic); err != nil {
			continue
		}

		var featID int
		if err := json.Unmarshal(generic.Feature, &featID); err != nil {
			var featObj struct {
				ID int `json:"id"`
			}
			if objErr := json.Unmarshal(generic.Feature, &featObj); objErr == nil {
				featID = featObj.ID
			}
		}

		summaries = append(summaries, ExperimentSummary{
			ID:      generic.ID,
			Name:    generic.Name,
			Status:  generic.Status,
			Feature: featID,
		})
	}

	return summaries, nil
}

// GetMetricByName searches for an existing metric by name in the environment.
func (c *HTTPClient) GetMetricByName(ctx context.Context, envKey string, name string) (*Metric, error) {
	endpoint := fmt.Sprintf("%senvironments/%s/experiment-metrics/?q=%s", c.baseURL, url.PathEscape(envKey), url.QueryEscape(name))
	bodyBytes, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	var page struct {
		Results []Metric `json:"results"`
	}
	if err := json.Unmarshal(bodyBytes, &page); err != nil {
		return nil, NewTerminalError("failed to parse experiment metrics response", err)
	}

	for _, m := range page.Results {
		if m.Name == name {
			return &m, nil
		}
	}
	return nil, nil // not found
}

// CreateMetric creates an experiment metric in the environment.
func (c *HTTPClient) CreateMetric(ctx context.Context, envKey string, metric *Metric) (*Metric, error) {
	endpoint := fmt.Sprintf("%senvironments/%s/experiment-metrics/", c.baseURL, url.PathEscape(envKey))
	reqBytes, err := json.Marshal(metric)
	if err != nil {
		return nil, NewTerminalError("failed to marshal create metric request", err)
	}

	bodyBytes, err := c.doRequest(ctx, http.MethodPost, endpoint, reqBytes)
	if err != nil {
		return nil, err
	}

	var created Metric
	if err := json.Unmarshal(bodyBytes, &created); err != nil {
		return nil, NewTerminalError("failed to parse created metric response", err)
	}
	return &created, nil
}

// GetExperimentByName finds an experiment by name in the environment.
func (c *HTTPClient) GetExperimentByName(ctx context.Context, envKey string, name string) (*Experiment, error) {
	endpoint := fmt.Sprintf("%senvironments/%s/experiments/", c.baseURL, url.PathEscape(envKey))
	bodyBytes, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	var page struct {
		Results []Experiment `json:"results"`
	}
	if err := json.Unmarshal(bodyBytes, &page); err != nil {
		return nil, NewTerminalError("failed to parse experiments response", err)
	}

	for _, exp := range page.Results {
		if exp.Name == name {
			return c.GetExperiment(ctx, envKey, exp.ID)
		}
	}
	return nil, nil // not found
}

// GetExperiment retrieves a single experiment by ID.
func (c *HTTPClient) GetExperiment(ctx context.Context, envKey string, expID int) (*Experiment, error) {
	endpoint := fmt.Sprintf("%senvironments/%s/experiments/%d/", c.baseURL, url.PathEscape(envKey), expID)
	bodyBytes, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	var exp Experiment
	if err := json.Unmarshal(bodyBytes, &exp); err != nil {
		return nil, NewTerminalError(fmt.Sprintf("failed to parse experiment detail response: %v", err), err)
	}
	return &exp, nil
}

// CreateExperiment provisions a new experiment in draft status.
func (c *HTTPClient) CreateExperiment(ctx context.Context, envKey string, exp *Experiment) (*Experiment, error) {
	endpoint := fmt.Sprintf("%senvironments/%s/experiments/", c.baseURL, url.PathEscape(envKey))
	reqBytes, err := json.Marshal(exp)
	if err != nil {
		return nil, NewTerminalError("failed to marshal create experiment request", err)
	}

	bodyBytes, err := c.doRequest(ctx, http.MethodPost, endpoint, reqBytes)
	if err != nil {
		return nil, err
	}

	var created Experiment
	if err := json.Unmarshal(bodyBytes, &created); err != nil {
		return nil, NewTerminalError("failed to parse created experiment response", err)
	}
	return &created, nil
}

// StartExperiment starts an experiment, moving status to running.
func (c *HTTPClient) StartExperiment(ctx context.Context, envKey string, expID int) error {
	endpoint := fmt.Sprintf("%senvironments/%s/experiments/%d/start/", c.baseURL, url.PathEscape(envKey), expID)
	_, err := c.doRequest(ctx, http.MethodPost, endpoint, nil)
	return err
}

// EndExperiment completes an experiment in Flagsmith. Idempotent: returns nil if already completed.
func (c *HTTPClient) EndExperiment(ctx context.Context, envKey string, expID int, req *EndExperimentRequest) error {
	endpoint := fmt.Sprintf("%senvironments/%s/experiments/%d/complete/", c.baseURL, url.PathEscape(envKey), expID)
	var reqBytes []byte
	if req != nil {
		var err error
		reqBytes, err = json.Marshal(req)
		if err != nil {
			return NewTerminalError("failed to marshal end experiment request", err)
		}
	} else {
		reqBytes = []byte(`{"rollout_decision": "control"}`)
	}

	_, err := c.doRequest(ctx, http.MethodPost, endpoint, reqBytes)
	if err != nil {
		errStr := strings.ToLower(err.Error())
		if strings.Contains(errStr, "completed") || strings.Contains(errStr, "already") {
			return nil
		}
		return err
	}
	return nil
}

// UpdateExperimentRollout updates rollout percentage while running.
func (c *HTTPClient) UpdateExperimentRollout(ctx context.Context, envKey string, expID int, rolloutPct int) error {
	endpoint := fmt.Sprintf("%senvironments/%s/experiments/%d/rollout/", c.baseURL, url.PathEscape(envKey), expID)
	payload := map[string]int{"rollout_percentage": rolloutPct}
	reqBytes, err := json.Marshal(payload)
	if err != nil {
		return NewTerminalError("failed to marshal update rollout request", err)
	}
	_, err = c.doRequest(ctx, http.MethodPatch, endpoint, reqBytes)
	return err
}

// RefreshExperimentResults triggers asynchronous re-computation of experiment results.
func (c *HTTPClient) RefreshExperimentResults(ctx context.Context, envKey string, expID int) error {
	endpoint := fmt.Sprintf("%senvironments/%s/experiments/%d/results/refresh/", c.baseURL, url.PathEscape(envKey), expID)
	_, err := c.doRequest(ctx, http.MethodPost, endpoint, nil)
	return err
}

// GetExperimentResults retrieves the computed results for an experiment.
func (c *HTTPClient) GetExperimentResults(ctx context.Context, envKey string, expID int) (*ExperimentResults, error) {
	endpoint := fmt.Sprintf("%senvironments/%s/experiments/%d/results/", c.baseURL, url.PathEscape(envKey), expID)
	bodyBytes, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	var res ExperimentResults
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, NewTerminalError("failed to parse experiment results response", err)
	}
	return &res, nil
}

func (c *HTTPClient) doRequest(ctx context.Context, method, endpoint string, reqBody []byte) ([]byte, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		bodyReader = bytes.NewReader(reqBody)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return nil, NewTerminalError(fmt.Sprintf("failed to create %s request to %s", method, endpoint), err)
	}
	c.setHeaders(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, NewTransientError(fmt.Sprintf("%s request to %s failed: %v", method, endpoint, err), err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, NewTransientError("failed to read response body", err)
	}

	if resp.StatusCode >= 400 {
		return nil, ClassifyHTTP(resp.StatusCode, string(bodyBytes), resp.Header)
	}

	return bodyBytes, nil
}

func (c *HTTPClient) setHeaders(req *http.Request) {
	req.Header.Set("Authorization", fmt.Sprintf("Api-Key %s", c.apiKey))
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
}
