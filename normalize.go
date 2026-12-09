// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"strings"
	"time"
)

func normalizeTarget(raw targetResource, target TargetConfig, observedAt time.Time) Target {
	scrapeURL := strings.TrimSpace(raw.ScrapeURL)
	labelKeys := sortedKeys(raw.Labels)
	discoveredKeys := sortedKeys(raw.DiscoveredLabels)
	identity := targetIdentity(raw, labelKeys, discoveredKeys)
	allowLabels, _ := filterAllowlistedLabels(raw.Labels, isAllowedTargetLabel)
	job := safeStructuralValue(rawMapString(raw.Labels, "job"))
	out := Target{
		ProviderObjectID:   identity,
		Job:                job,
		ScrapePool:         strings.TrimSpace(raw.ScrapePool),
		Health:             strings.TrimSpace(raw.Health),
		ScrapeURL:          scrapeURL,
		SanitizedScrapeURL: sanitizeStrictURL(scrapeURL),
		ScrapeURLRedacted:  scrapeURL != "",
		Labels:             allowLabels,
		LabelKeys:          labelKeys,
		DiscoveredKeys:     discoveredKeys,
		LastScrapeAt:       parseProviderTime(raw.LastScrape),
		LastErrorRedacted:  strings.TrimSpace(raw.LastError) != "",
		DeclaredMatchState: declaredMatchState(target, identity),
	}
	if isStale(out.LastScrapeAt, observedAt, target.StaleAfter) {
		out.FreshnessState = FreshnessStale
		out.Outcome = OutcomeStale
	}
	if target.ObservedOnlyHint && out.DeclaredMatchState != MatchStateMatchedDeclared {
		out.ManuallyCreated = true
	}
	return out
}

func normalizeRule(group ruleGroupResource, raw ruleResource, target TargetConfig, observedAt time.Time) Rule {
	groupName := strings.TrimSpace(group.Name)
	ruleName := strings.TrimSpace(raw.Name)
	rawQuery := strings.TrimSpace(raw.Query)
	identity := ruleIdentity(groupName, ruleName, rawQuery)
	analysis := analyzePromQL(rawQuery)
	labels, labelsRedacted := filterAllowlistedLabels(raw.Labels, isAllowedRuleLabel)
	annotations, annRedacted := filterAllowlistedAnnotations(raw.Annotations)
	ruleType := strings.TrimSpace(raw.Type)
	var activeCount *int
	if strings.EqualFold(ruleType, RuleTypeAlerting) || len(raw.Alerts) > 0 {
		count := len(raw.Alerts)
		activeCount = &count
	}
	out := Rule{
		ProviderObjectID:   identity,
		GroupName:          groupName,
		RuleName:           ruleName,
		RuleType:           ruleType,
		File:               strings.TrimSpace(group.File),
		Health:             strings.TrimSpace(raw.Health),
		State:              strings.ToLower(strings.TrimSpace(raw.State)),
		For:                formatPromDuration(raw.Duration, raw.For),
		Query:              rawQuery,
		Expression:         analysis.Expression,
		QueryRedacted:      analysis.Redacted,
		Redacted:           analysis.Redacted || labelsRedacted || annRedacted,
		Labels:             labels,
		Annotations:        annotations,
		LabelKeys:          sortedKeys(raw.Labels),
		AnnotationKeys:     sortedKeys(raw.Annotations),
		ReferencedMetrics:  analysis.ReferencedMetrics,
		ReferencedLabels:   analysis.ReferencedLabels,
		ActiveAlertCount:   activeCount,
		LastEvaluationAt:   parseProviderTime(raw.LastEvaluation),
		DeclaredMatchState: declaredMatchState(target, identity),
	}
	if isStale(out.LastEvaluationAt, observedAt, target.StaleAfter) {
		out.FreshnessState = FreshnessStale
		out.Outcome = OutcomeStale
	}
	if target.ObservedOnlyHint && out.DeclaredMatchState != MatchStateMatchedDeclared {
		out.ManuallyCreated = true
	}
	return out
}

func recordObservationStats(freshness string, redacted bool, result *CollectionResult) {
	if freshness == FreshnessStale {
		result.Stats.Stale++
	}
	if redacted {
		result.Stats.Redactions++
	}
}

func targetIdentity(raw targetResource, labelKeys []string, discoveredKeys []string) string {
	scrapePool := strings.TrimSpace(raw.ScrapePool)
	scrapeURL := strings.TrimSpace(raw.ScrapeURL)
	if scrapePool == "" && scrapeURL == "" && len(labelKeys) == 0 && len(discoveredKeys) == 0 {
		return ""
	}
	return fingerprintJoined(scrapePool, scrapeURL, strings.Join(labelKeys, ","), strings.Join(discoveredKeys, ","))
}

func ruleIdentity(groupName string, ruleName string, query string) string {
	switch {
	case groupName != "" && ruleName != "":
		return groupName + ":" + ruleName
	case groupName != "":
		return "group:" + groupName
	case ruleName != "":
		return "rule:" + ruleName
	case strings.TrimSpace(query) != "":
		return fingerprint(query)
	default:
		return ""
	}
}

func declaredMatchState(target TargetConfig, id string) string {
	if _, ok := target.DeclaredIDs[strings.TrimSpace(id)]; ok {
		return MatchStateMatchedDeclared
	}
	return MatchStateNotCompared
}

func normalizedResourceLimit(value int) int {
	switch {
	case value <= 0:
		return defaultResourceLimit
	case value > maxResourceLimit:
		return maxResourceLimit
	default:
		return value
	}
}

func parseProviderTime(value string) time.Time {
	if strings.TrimSpace(value) == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(prometheusTimeLayout, strings.TrimSpace(value))
	if err != nil {
		return time.Time{}
	}
	return parsed.UTC()
}

func normalizedProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "", ProviderPrometheus:
		return ProviderPrometheus
	case ProviderMimir:
		return ProviderMimir
	default:
		return strings.TrimSpace(provider)
	}
}

func isStale(updatedAt time.Time, observedAt time.Time, staleAfter time.Duration) bool {
	if staleAfter <= 0 || updatedAt.IsZero() || observedAt.IsZero() {
		return false
	}
	return updatedAt.UTC().Before(observedAt.UTC().Add(-staleAfter))
}
