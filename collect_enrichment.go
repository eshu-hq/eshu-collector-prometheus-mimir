// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	observabilityv1 "github.com/eshu-hq/eshu-sdk/factschema/observability/v1"
)

const (
	alertsEndpoint = "/api/v1/alerts"
	queryEndpoint  = "/api/v1/query"
)

type alertsData struct {
	Alerts []alertResource `json:"alerts"`
}

type alertResource struct {
	Labels       map[string]any `json:"labels"`
	Annotations  map[string]any `json:"annotations"`
	State        string         `json:"state"`
	ActiveAt     string         `json:"activeAt"`
	Value        string         `json:"value"`
	GeneratorURL string         `json:"generatorURL"`
}

type queryData struct {
	ResultType string        `json:"resultType"`
	Result     []querySample `json:"result"`
}

type querySample struct {
	Metric map[string]any `json:"metric"`
	Value  []any          `json:"value"`
}

func (c HTTPClient) collectAlerts(ctx context.Context, target TargetConfig, result *CollectionResult) error {
	var response apiResponse[alertsData]
	ok, err := c.doJSON(ctx, target, alertsEndpoint, nil, &response, result, ResourceClassAlert)
	if err != nil || !ok {
		return err
	}
	result.Stats.PagesFetched++

	ruleIndex := uniqueRuleIndex(result.Rules)
	limit := normalizedResourceLimit(target.ResourceLimit)
	considered := 0
	for _, raw := range response.Data.Alerts {
		normalized, keep := normalizeAlert(raw, ruleIndex)
		if !keep {
			continue
		}
		considered++
		if len(result.Alerts) >= limit {
			continue
		}
		result.Alerts = append(result.Alerts, normalized)
		if normalized.Redacted {
			result.Stats.Redactions++
		}
	}
	if considered > limit {
		result.Stats.Truncated = true
		result.Warnings = append(result.Warnings, Warning{
			ResourceClass: ResourceClassAlert,
			Reason:        WarningTruncated,
		})
	}
	return nil
}

func (c HTTPClient) collectMimirLabelDiscovery(ctx context.Context, target TargetConfig, result *CollectionResult) error {
	labels := target.effectiveDiscoveryLabels()
	limit := normalizedResourceLimit(target.ResourceLimit)
	discoveredSets := make([]observabilityv1.LabelValueSet, 0, len(labels))
	discoveredNames := make([]string, 0, len(labels))
	totalValues := 0

	for _, labelName := range labels {
		remaining := limit - totalValues
		if remaining <= 0 {
			result.Stats.Truncated = true
			result.Warnings = append(result.Warnings, Warning{
				ResourceClass: ResourceClassTarget,
				ResourceID:    "label:" + labelName,
				Reason:        WarningTruncated,
			})
			break
		}
		var response apiResponse[[]string]
		endpoint := "/api/v1/label/" + url.PathEscape(labelName) + "/values"
		ok, err := c.doJSON(ctx, target, endpoint, nil, &response, result, ResourceClassTarget)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		result.Stats.PagesFetched++

		values, truncated, redacted := normalizeDiscoveredLabelValues(response.Data, remaining)
		if redacted {
			result.Stats.Redactions++
		}
		if truncated {
			result.Stats.Truncated = true
			result.Warnings = append(result.Warnings, Warning{
				ResourceClass: ResourceClassTarget,
				ResourceID:    "label:" + labelName,
				Reason:        WarningTruncated,
			})
		}
		if len(values) == 0 {
			continue
		}
		totalValues += len(values)
		discoveredNames = append(discoveredNames, labelName)
		discoveredSets = append(discoveredSets, observabilityv1.LabelValueSet{
			Name:   labelName,
			Values: values,
		})
	}

	if len(discoveredSets) == 0 {
		return nil
	}
	identity := "mimir-label-discovery:" + strings.TrimSpace(target.InstanceID)
	sort.Strings(discoveredNames)
	sort.Slice(discoveredSets, func(i, j int) bool {
		return discoveredSets[i].Name < discoveredSets[j].Name
	})
	result.Targets = append(result.Targets, Target{
		ProviderObjectID:      identity,
		DiscoveredKeys:        discoveredNames,
		DiscoveredLabelValues: discoveredSets,
		DeclaredMatchState:    declaredMatchState(target, identity),
		FreshnessState:        FreshnessCurrent,
		Outcome:               OutcomeObserved,
	})
	return nil
}

func (c HTTPClient) collectServiceGraph(ctx context.Context, target TargetConfig, result *CollectionResult) error {
	windowSeconds := int64(target.effectiveServiceGraphWindow().Seconds())
	if windowSeconds <= 0 {
		windowSeconds = int64(defaultServiceGraphWindow.Seconds())
	}
	query := url.Values{}
	query.Set("query", fmt.Sprintf(
		"sum by (client, server, client_namespace, server_namespace, connection_type) (rate(traces_service_graph_request_total[%ds]))",
		windowSeconds,
	))

	var response apiResponse[queryData]
	ok, err := c.doJSON(ctx, target, queryEndpoint, query, &response, result, ResourceClassServiceGraph)
	if err != nil {
		var apiErr ProviderAPIError
		if errors.As(err, &apiErr) {
			result.Warnings = append(result.Warnings, Warning{
				ResourceClass: ResourceClassServiceGraph,
				Reason:        WarningUnsupported,
			})
			result.Stats.Partial = true
			return nil
		}
		return err
	}
	if !ok {
		return nil
	}
	result.Stats.PagesFetched++

	if len(response.Data.Result) == 0 {
		result.Warnings = append(result.Warnings, Warning{
			ResourceClass: ResourceClassServiceGraph,
			Reason:        WarningUnsupported,
		})
		result.Stats.Partial = true
		return nil
	}

	limit := normalizedResourceLimit(target.ResourceLimit)
	considered := 0
	for _, sample := range response.Data.Result {
		edge, keep := normalizeServiceGraphEdge(sample, windowSeconds)
		if !keep {
			continue
		}
		considered++
		if len(result.ServiceGraphEdges) >= limit {
			continue
		}
		result.ServiceGraphEdges = append(result.ServiceGraphEdges, edge)
	}
	if considered > limit {
		result.Stats.Truncated = true
		result.Warnings = append(result.Warnings, Warning{
			ResourceClass: ResourceClassServiceGraph,
			Reason:        WarningTruncated,
		})
	}
	return nil
}

func uniqueRuleIndex(rules []Rule) map[string]Rule {
	if len(rules) == 0 {
		return nil
	}
	counts := make(map[string]int, len(rules))
	byName := make(map[string]Rule, len(rules))
	for _, rule := range rules {
		name := strings.TrimSpace(rule.RuleName)
		if name == "" {
			continue
		}
		counts[name]++
		byName[name] = rule
	}
	for name, count := range counts {
		if count > 1 {
			delete(byName, name)
		}
	}
	return byName
}

func normalizeAlert(raw alertResource, ruleIndex map[string]Rule) (ActiveAlert, bool) {
	state := strings.ToLower(strings.TrimSpace(raw.State))
	if state == "inactive" {
		return ActiveAlert{}, false
	}

	ruleName := rawMapString(raw.Labels, "alertname")
	if containsSensitivePattern(ruleName) {
		ruleName = ""
	}
	labelFP := fingerprintLabelMap(raw.Labels)
	activeAt := strings.TrimSpace(raw.ActiveAt)
	if labelFP == "" && ruleName == "" && state == "" && activeAt == "" {
		return ActiveAlert{}, false
	}
	uid := labelFP
	if uid == "" {
		uid = fingerprintJoined(ruleName, state, activeAt)
	}

	labels, labelsRedacted := filterAllowlistedLabels(raw.Labels, isAllowedAlertLabel)
	annotations, annRedacted := filterAllowlistedAnnotations(raw.Annotations)
	rawGenURL := strings.TrimSpace(raw.GeneratorURL)
	sanitizedGenURL := sanitizeStrictURL(rawGenURL)
	genURLRedacted := rawGenURL != "" && sanitizedGenURL != rawGenURL

	severity := rawMapString(raw.Labels, "severity")
	if containsSensitivePattern(severity) {
		severity = ""
	}
	val, valRedacted := sanitizeAlertValue(raw.Value)

	out := ActiveAlert{
		AlertUID:              uid,
		Fingerprint:           labelFP,
		RuleName:              ruleName,
		State:                 state,
		Severity:              severity,
		Labels:                labels,
		Annotations:           annotations,
		ActiveAt:              parseProviderTime(raw.ActiveAt),
		SanitizedGeneratorURL: sanitizedGenURL,
		Value:                 val,
		Redacted:              labelsRedacted || annRedacted || genURLRedacted || valRedacted,
	}
	if rule, ok := ruleIndex[ruleName]; ok {
		out.RuleUID = rule.ProviderObjectID
		out.GroupName = rule.GroupName
	}
	return out, true
}

func sanitizeAlertValue(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if len(trimmed) > 64 {
		return "", true
	}
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		return "", true
	}
	return trimmed, false
}

func normalizeDiscoveredLabelValues(raw []string, limit int) ([]string, bool, bool) {
	if len(raw) == 0 {
		return nil, false, false
	}
	seen := make(map[string]struct{}, len(raw))
	clean := make([]string, 0, len(raw))
	redacted := false
	for _, value := range raw {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if containsSensitivePattern(trimmed) {
			redacted = true
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		clean = append(clean, trimmed)
	}
	sort.Strings(clean)
	truncated := false
	if limit > 0 && len(clean) > limit {
		clean = clean[:limit]
		truncated = true
	}
	return clean, truncated, redacted
}

func normalizeServiceGraphEdge(sample querySample, windowSeconds int64) (ServiceGraphEdge, bool) {
	client := firstNonBlank(
		rawMapString(sample.Metric, "client"),
		rawMapString(sample.Metric, "client_service"),
	)
	server := firstNonBlank(
		rawMapString(sample.Metric, "server"),
		rawMapString(sample.Metric, "server_service"),
	)
	if client == "" || server == "" || containsSensitivePattern(client) || containsSensitivePattern(server) {
		return ServiceGraphEdge{}, false
	}

	rate, hasRate, validRate := parseSampleFloat(sample.Value)
	if hasRate && !validRate {
		return ServiceGraphEdge{}, false
	}

	edge := ServiceGraphEdge{
		ClientService:   client,
		ServerService:   server,
		ClientNamespace: safeStructuralValue(rawMapString(sample.Metric, "client_namespace")),
		ServerNamespace: safeStructuralValue(rawMapString(sample.Metric, "server_namespace")),
		ConnectionType:  safeStructuralValue(rawMapString(sample.Metric, "connection_type")),
	}
	if hasRate {
		r := rate
		w := windowSeconds
		edge.RequestRate = &r
		edge.WindowSeconds = &w
	}
	return edge, true
}

func parseSampleFloat(value []any) (float64, bool, bool) {
	if len(value) < 2 {
		return 0, false, true
	}
	rawStr := strings.TrimSpace(fmt.Sprint(value[1]))
	if rawStr == "" {
		return 0, false, true
	}
	parsed, err := strconv.ParseFloat(rawStr, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 {
		return 0, true, false
	}
	return parsed, true, true
}

func safeStructuralValue(val string) string {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" || containsSensitivePattern(trimmed) {
		return ""
	}
	return trimmed
}

func formatPromDuration(seconds float64, rawFor string) string {
	if trimmed := strings.TrimSpace(rawFor); trimmed != "" {
		return trimmed
	}
	if seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return ""
	}
	d := time.Duration(math.Round(seconds * float64(time.Second)))
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
