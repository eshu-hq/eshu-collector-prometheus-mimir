// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/collector/transport"
)

const (
	defaultHTTPTimeout   = 30 * time.Second
	defaultResourceLimit = 100
	maxResourceLimit     = 10000
	maxHTTPRetries       = 2
	targetsEndpoint      = "/api/v1/targets"
	rulesEndpoint        = "/api/v1/rules"
	prometheusTimeLayout = time.RFC3339Nano
	targetsResourceClass = ResourceClassTarget
	rulesResourceClass   = ResourceClassRule
)

type clockSource struct {
	now func() time.Time
}

// HTTPClient reads bounded Prometheus-compatible metadata through REST APIs.
type HTTPClient struct {
	baseURL    *url.URL
	httpClient transport.HTTPDoer
	clock      *clockSource
	telemetry  *Telemetry
}

type apiResponse[T any] struct {
	Status    string `json:"status"`
	Data      T      `json:"data"`
	ErrorType string `json:"errorType"`
	Error     string `json:"error"`
}

func (r *apiResponse[T]) apiStatus() (string, string) {
	if r == nil {
		return "", ""
	}
	return strings.TrimSpace(r.Status), strings.TrimSpace(r.ErrorType)
}

// ProviderAPIError carries a bounded Prometheus-compatible API status failure.
// Operation names the bounded endpoint token for the call that failed; it is
// set by the client from the endpoint vocabulary and never carries a URL,
// query string, or provider ID.
type ProviderAPIError struct {
	Status    string
	ErrorType string
	Operation string
}

// FailureOperation returns the bounded endpoint token for the failed call,
// or "" when the failure carries none.
func (e ProviderAPIError) FailureOperation() string {
	return e.Operation
}

func (e ProviderAPIError) Error() string {
	status := strings.TrimSpace(e.Status)
	if status == "" {
		status = "error"
	}
	errorType := strings.TrimSpace(e.ErrorType)
	if errorType == "" {
		return fmt.Sprintf("metric provider returned API status %q", status)
	}
	return fmt.Sprintf("metric provider returned API status %q: %s", status, errorType)
}

type apiStatusReader interface {
	apiStatus() (string, string)
}

type targetsData struct {
	ActiveTargets []targetResource `json:"activeTargets"`
}

type targetResource struct {
	DiscoveredLabels map[string]any `json:"discoveredLabels"`
	Labels           map[string]any `json:"labels"`
	ScrapePool       string         `json:"scrapePool"`
	ScrapeURL        string         `json:"scrapeUrl"`
	Health           string         `json:"health"`
	LastScrape       string         `json:"lastScrape"`
	LastError        string         `json:"lastError"`
}

type rulesData struct {
	Groups []ruleGroupResource `json:"groups"`
}

type ruleGroupResource struct {
	Name  string         `json:"name"`
	File  string         `json:"file"`
	Rules []ruleResource `json:"rules"`
}

type ruleResource struct {
	Name           string            `json:"name"`
	Type           string            `json:"type"`
	State          string            `json:"state"`
	Health         string            `json:"health"`
	Query          string            `json:"query"`
	Duration       float64           `json:"duration"`
	For            string            `json:"for"`
	LastEvaluation string            `json:"lastEvaluation"`
	Labels         map[string]any    `json:"labels"`
	Annotations    map[string]any    `json:"annotations"`
	Alerts         []json.RawMessage `json:"alerts"`
}

// HTTPClientConfig configures the bounded Prometheus-compatible REST client.
type HTTPClientConfig struct {
	BaseURL   string
	Client    transport.HTTPDoer
	Now       func() time.Time
	Telemetry *Telemetry
}

// NewHTTPClient builds a bounded Prometheus-compatible REST client.
func NewHTTPClient(config HTTPClientConfig) (HTTPClient, error) {
	base, err := transport.ParseBaseURL("metric", config.BaseURL)
	if err != nil {
		return HTTPClient{}, err
	}
	// Credentials and tenant headers travel on requests, so cleartext HTTP is
	// allowed only to a loopback host (a local test double or a sidecar proxy).
	if base.Scheme == "http" && !isLoopbackHost(base.Hostname()) {
		return HTTPClient{}, fmt.Errorf("metric base_url must use https unless the host is loopback")
	}
	client := config.Client
	if client == nil {
		// NoRedirect: a redirecting provider must not forward the
		// Authorization or X-Scope-OrgID headers to another host.
		client = transport.NoRedirectHTTPClient(defaultHTTPTimeout)
	}
	var clock *clockSource
	if config.Now != nil {
		clock = &clockSource{now: config.Now}
	}
	return HTTPClient{baseURL: base, httpClient: client, clock: clock, telemetry: config.Telemetry}, nil
}

func (c HTTPClient) currentTime() time.Time {
	if c.clock != nil && c.clock.now != nil {
		return c.clock.now().UTC()
	}
	return time.Now().UTC()
}

func isLoopbackHost(host string) bool {
	if strings.ToLower(host) == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// CollectObservedMetadata fetches target, rule, active alert, label-discovery,
// and optional service-graph metadata while enforcing structural redaction.
func (c HTTPClient) CollectObservedMetadata(ctx context.Context, target TargetConfig) (CollectionResult, error) {
	provider := normalizedProvider(target.Provider)
	if provider != ProviderPrometheus && provider != ProviderMimir {
		return CollectionResult{}, fmt.Errorf("metric provider %q is not supported", provider)
	}
	result := CollectionResult{
		Source: SourceInstance{
			Provider:         provider,
			SourceInstanceID: strings.TrimSpace(target.InstanceID),
		},
		ObservedAt: c.currentTime(),
	}
	if tenant := strings.TrimSpace(target.TenantID); tenant != "" {
		result.Source.TenantPresent = true
		result.Source.TenantFingerprint = fingerprint(tenant)
		result.Source.TenantRedacted = true
	}
	if provider == ProviderPrometheus {
		if err := c.collectTargets(ctx, target, &result); err != nil {
			return result, err
		}
	} else {
		if err := c.collectMimirLabelDiscovery(ctx, target, &result); err != nil {
			return result, err
		}
	}
	if err := c.collectRules(ctx, target, &result); err != nil {
		return result, err
	}
	if err := c.collectAlerts(ctx, target, &result); err != nil {
		return result, err
	}
	if target.CollectServiceGraph {
		if err := c.collectServiceGraph(ctx, target, &result); err != nil {
			return result, err
		}
	}
	result.Stats.Targets = len(result.Targets)
	result.Stats.Rules = len(result.Rules)
	result.Stats.Alerts = len(result.Alerts)
	result.Stats.ServiceGraphEdges = len(result.ServiceGraphEdges)
	result.Stats.Warnings = len(result.Warnings)
	return result, nil
}

func (c HTTPClient) collectTargets(ctx context.Context, target TargetConfig, result *CollectionResult) error {
	var response apiResponse[targetsData]
	query := url.Values{}
	query.Set("state", "active")
	ok, err := c.doJSON(ctx, target, targetsEndpoint, query, &response, result, targetsResourceClass)
	if err != nil || !ok {
		return err
	}
	result.Stats.PagesFetched++
	limit := normalizedResourceLimit(target.ResourceLimit)
	considered := 0
	for _, raw := range response.Data.ActiveTargets {
		normalized := normalizeTarget(raw, target, result.ObservedAt)
		if normalized.ProviderObjectID == "" {
			continue
		}
		considered++
		if len(result.Targets) >= limit {
			continue
		}
		result.Targets = append(result.Targets, normalized)
		recordObservationStats(normalized.FreshnessState, normalized.ScrapeURLRedacted || normalized.LastErrorRedacted, result)
		if normalized.FreshnessState == FreshnessStale {
			result.Warnings = append(result.Warnings, Warning{
				ResourceClass: ResourceClassTarget,
				ResourceID:    normalized.ProviderObjectID,
				Reason:        WarningStale,
			})
		}
	}
	if considered > limit {
		result.Stats.Truncated = true
		result.Warnings = append(result.Warnings, Warning{
			ResourceClass: targetsResourceClass,
			Reason:        WarningTruncated,
		})
	}
	return nil
}

func (c HTTPClient) collectRules(ctx context.Context, target TargetConfig, result *CollectionResult) error {
	var response apiResponse[rulesData]
	ok, err := c.doJSON(ctx, target, rulesEndpoint, nil, &response, result, rulesResourceClass)
	if err != nil || !ok {
		return err
	}
	result.Stats.PagesFetched++
	limit := normalizedResourceLimit(target.ResourceLimit)
	considered := 0
	for _, group := range response.Data.Groups {
		for _, raw := range group.Rules {
			normalized := normalizeRule(group, raw, target, result.ObservedAt)
			if normalized.ProviderObjectID == "" {
				continue
			}
			considered++
			if len(result.Rules) >= limit {
				continue
			}
			result.Rules = append(result.Rules, normalized)
			recordObservationStats(normalized.FreshnessState, normalized.QueryRedacted || normalized.Redacted, result)
			if normalized.FreshnessState == FreshnessStale {
				result.Warnings = append(result.Warnings, Warning{
					ResourceClass: ResourceClassRule,
					ResourceID:    normalized.ProviderObjectID,
					Reason:        WarningStale,
				})
			}
		}
	}
	if considered > limit {
		result.Stats.Truncated = true
		result.Warnings = append(result.Warnings, Warning{
			ResourceClass: rulesResourceClass,
			Reason:        WarningTruncated,
		})
	}
	return nil
}

func (c HTTPClient) doJSON(
	ctx context.Context,
	target TargetConfig,
	endpoint string,
	query url.Values,
	out any,
	result *CollectionResult,
	resourceClass string,
) (bool, error) {
	operation := prometheusOperationForEndpoint(endpoint)
	fetchCtx, fetchSpan := c.telemetry.StartFetch(ctx, target.Provider, operation)
	defer fetchSpan.End()
	started := c.currentTime()
	var handledStatusClass string

	err := transport.DoJSON(fetchCtx, transport.JSONRequest{
		Provider:   "metric",
		Method:     http.MethodGet,
		BaseURL:    c.baseURL,
		PathPrefix: target.PathPrefix,
		Endpoint:   endpoint,
		Operation:  operation,
		Query:      query,
		Out:        out,
		Client:     c.httpClient,
		MaxRetries: maxHTTPRetries,
		Headers: func(req *http.Request) {
			if token := strings.TrimSpace(target.Token); token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			if tenant := strings.TrimSpace(target.TenantID); tenant != "" {
				req.Header.Set("X-Scope-OrgID", tenant)
			}
		},
		OnRetry: func(resp *http.Response, _ int) {
			result.Stats.Retries++
			if resp.StatusCode == http.StatusTooManyRequests {
				result.Stats.RateLimits++
			}
		},
		StatusError: func(resp *http.Response) error {
			ok, statusClass, err := c.handleStatus(resp, result, resourceClass)
			if err != nil {
				return err
			}
			if !ok {
				handledStatusClass = statusClass
				return transport.ErrStatusHandled
			}
			return nil
		},
	})
	duration := c.currentTime().Sub(started)
	if errors.Is(err, transport.ErrStatusHandled) {
		c.telemetry.MarkSpanOK(fetchSpan, handledStatusClass)
		c.telemetry.RecordProviderRequest(fetchCtx, target.Provider, handledStatusClass, 1)
		c.telemetry.RecordFetchDuration(fetchCtx, target.Provider, handledStatusClass, duration)
		return false, nil
	}
	if err != nil {
		class := classifiedProviderFailure(err).FailureClass()
		if fetchCtx.Err() != nil {
			class = StatusClassCanceled
		}
		c.telemetry.MarkSpanError(fetchSpan, class)
		c.telemetry.RecordProviderRequest(fetchCtx, target.Provider, class, 1)
		c.telemetry.RecordFetchDuration(fetchCtx, target.Provider, class, duration)
		return false, err
	}
	if statusReader, ok := out.(apiStatusReader); ok {
		status, errorType := statusReader.apiStatus()
		if status != "" && status != "success" {
			apiErr := ProviderAPIError{Status: status, ErrorType: errorType, Operation: operation}
			class := classifiedProviderFailure(apiErr).FailureClass()
			c.telemetry.MarkSpanError(fetchSpan, class)
			c.telemetry.RecordProviderRequest(fetchCtx, target.Provider, class, 1)
			c.telemetry.RecordFetchDuration(fetchCtx, target.Provider, class, duration)
			return false, apiErr
		}
	}
	c.telemetry.MarkSpanOK(fetchSpan, StatusClassOK)
	c.telemetry.RecordProviderRequest(fetchCtx, target.Provider, StatusClassOK, 1)
	c.telemetry.RecordFetchDuration(fetchCtx, target.Provider, StatusClassOK, duration)
	return true, nil
}

// prometheusOperationForEndpoint maps a Prometheus-compatible API endpoint to
// its bounded failure operation token. An unknown endpoint keeps a blank
// token and claim handling falls back to its stage operation.
func prometheusOperationForEndpoint(endpoint string) string {
	switch {
	case endpoint == targetsEndpoint:
		return "list_targets"
	case endpoint == rulesEndpoint:
		return "list_rules"
	case endpoint == alertsEndpoint:
		return "list_alerts"
	case endpoint == queryEndpoint:
		return "query_service_graph"
	case strings.HasPrefix(endpoint, "/api/v1/label/") && strings.HasSuffix(endpoint, "/values"):
		return "list_label_values"
	default:
		return ""
	}
}

func (c HTTPClient) handleStatus(resp *http.Response, result *CollectionResult, resourceClass string) (bool, string, error) {
	warning := Warning{ResourceClass: resourceClass, Reason: WarningPartial}
	var statusClass string
	switch resp.StatusCode {
	case http.StatusForbidden, http.StatusUnauthorized:
		warning.Reason = WarningPermissionHidden
		statusClass = StatusClassPermissionHidden
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		warning.Reason = WarningUnsupported
		statusClass = StatusClassUnsupported
	case http.StatusTooManyRequests:
		warning.Reason = WarningRateLimited
		statusClass = FailureRateLimited
		result.Stats.RateLimits++
	default:
		return false, "", transport.HTTPError{Provider: "metric", StatusCode: resp.StatusCode, Message: http.StatusText(resp.StatusCode)}
	}
	result.Warnings = append(result.Warnings, warning)
	result.Stats.Partial = true
	return false, statusClass, nil
}
