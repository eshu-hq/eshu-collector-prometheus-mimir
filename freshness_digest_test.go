// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"context"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

func assertSHA256FreshnessHint(t *testing.T, hint string) {
	t.Helper()
	const prefix = "sha256:"
	if !strings.HasPrefix(hint, prefix) {
		t.Fatalf("FreshnessHint = %q, want prefix %q", hint, prefix)
	}
	digest := strings.TrimPrefix(hint, prefix)
	if len(digest) != 64 {
		t.Fatalf("FreshnessHint digest len = %d (%q), want 64 hex chars", len(digest), hint)
	}
	for _, r := range digest {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			t.Fatalf("FreshnessHint digest %q contains non-lowercase-hex char %q", digest, r)
		}
	}
}

type stubEvidenceClient struct {
	result CollectionResult
}

func (s stubEvidenceClient) CollectObservedMetadata(_ context.Context, _ TargetConfig) (CollectionResult, error) {
	return s.result, nil
}

func freshnessTestTargets(reversed bool) map[string]any {
	targetA := map[string]any{
		"discoveredLabels": map[string]any{
			"__address__":      "10.0.0.1:9100",
			"__metrics_path__": "/metrics",
		},
		"labels": map[string]any{
			"instance": "node-1",
			"job":      "node",
		},
		"scrapePool": "nodes",
		"scrapeUrl":  "http://10.0.0.1:9100/metrics",
		"health":     "up",
		"lastScrape": "2026-09-30T12:00:00Z",
	}
	targetB := map[string]any{
		"discoveredLabels": map[string]any{
			"__address__": "10.0.0.2:9100",
		},
		"labels": map[string]any{
			"instance": "node-2",
			"job":      "node",
		},
		"scrapePool": "nodes",
		"scrapeUrl":  "http://10.0.0.2:9100/metrics",
		"health":     "down",
		"lastScrape": "2026-09-30T11:55:00Z",
		"lastError":  "connection refused",
	}
	targets := []map[string]any{targetA, targetB}
	if reversed {
		targets = []map[string]any{targetB, targetA}
	}
	return map[string]any{
		"status": "success",
		"data": map[string]any{
			"activeTargets": targets,
		},
	}
}

func freshnessTestRules(reversed bool) map[string]any {
	ruleA := map[string]any{
		"name":           "HighErrors",
		"type":           "alerting",
		"health":         "ok",
		"query":          "sum(rate(http_errors_total[5m])) > 5",
		"lastEvaluation": "2026-09-30T12:00:00Z",
		"labels":         map[string]any{"service": "api", "severity": "page"},
		"annotations":    map[string]any{"summary": "high errors"},
	}
	ruleB := map[string]any{
		"name":           "RequestRate",
		"type":           "recording",
		"health":         "ok",
		"query":          "sum(rate(http_requests_total[5m]))",
		"lastEvaluation": "2026-09-30T11:59:00Z",
		"labels":         map[string]any{"service": "api"},
		"annotations":    map[string]any{"summary": "request rate"},
	}
	groupAlpha := map[string]any{
		"name":  "alpha.rules",
		"file":  "rules/alpha.yaml",
		"rules": []map[string]any{ruleA, ruleB},
	}
	groupBeta := map[string]any{
		"name": "beta.rules",
		"file": "rules/beta.yaml",
		"rules": []map[string]any{
			{
				"name":           "LatencySLO",
				"type":           "alerting",
				"health":         "ok",
				"query":          "histogram_quantile(0.99, rate(http_duration_bucket[5m])) > 1",
				"lastEvaluation": "2026-09-30T12:00:00Z",
				"labels":         map[string]any{"service": "gateway"},
				"annotations":    map[string]any{"summary": "slo burn"},
			},
		},
	}
	if reversed {
		groupAlpha["rules"] = []map[string]any{ruleB, ruleA}
		return map[string]any{
			"status": "success",
			"data": map[string]any{
				"groups": []map[string]any{groupBeta, groupAlpha},
			},
		}
	}
	return map[string]any{
		"status": "success",
		"data": map[string]any{
			"groups": []map[string]any{groupAlpha, groupBeta},
		},
	}
}

// TestFactsFreshnessHintEdgeCases pins direct canonicalization invariants:
// empty input yields "", redaction/fact ordering is canonical, tombstones and
// custom keys affect the digest, nil vs empty payloads match, and inputs are
// never mutated.
func TestFactsFreshnessHintEdgeCases(t *testing.T) {
	t.Parallel()

	if got := factsFreshnessHint(nil); got != "" {
		t.Fatalf("factsFreshnessHint(nil) = %q, want empty string", got)
	}
	if got := factsFreshnessHint([]sdk.Fact{}); got != "" {
		t.Fatalf("factsFreshnessHint([]) = %q, want empty string", got)
	}

	factA := sdk.Fact{
		Kind:             FactKindObservedTarget,
		SchemaVersion:    SchemaVersion,
		StableKey:        FactKindObservedTarget + ":gen-1:target-a",
		SourceConfidence: sdk.SourceConfidenceReported,
		ObservedAt:       time.Date(2026, 10, 1, 1, 0, 0, 0, time.UTC),
		SourceRef: sdk.SourceRef{
			SourceSystem: SourceSystem,
			ScopeID:      "prom:s1",
			GenerationID: "gen-1",
			URI:          "https://prom.example.test",
			RecordID:     "target-a",
		},
		Payload: map[string]any{
			"observed_at":   "2026-10-01T01:00:00Z",
			"generation_id": "gen-1",
			"health":        "up",
		},
		Redactions: []sdk.Redaction{
			{Field: "z_redacted", Reason: "v1"},
			{Field: "a_redacted", Reason: "v2"},
			{Field: "a_redacted", Reason: "v1"},
		},
	}

	// Same logical fact from a later generation, reordered redactions, and
	// generation ID only present in Payload["generation_id"].
	factALater := sdk.Fact{
		Kind:             FactKindObservedTarget,
		SchemaVersion:    SchemaVersion,
		StableKey:        FactKindObservedTarget + ":gen-2:target-a",
		SourceConfidence: sdk.SourceConfidenceReported,
		ObservedAt:       time.Date(2026, 10, 2, 5, 0, 0, 0, time.UTC),
		SourceRef: sdk.SourceRef{
			SourceSystem: SourceSystem,
			ScopeID:      "prom:s1",
			URI:          "https://prom.example.test",
			RecordID:     "target-a",
		},
		Payload: map[string]any{
			"observed_at":   "2026-10-02T05:00:00Z",
			"generation_id": "gen-2",
			"health":        "up",
		},
		Redactions: []sdk.Redaction{
			{Field: "a_redacted", Reason: "v1"},
			{Field: "z_redacted", Reason: "v1"},
			{Field: "a_redacted", Reason: "v2"},
		},
	}

	h1 := factsFreshnessHint([]sdk.Fact{factA})
	h2 := factsFreshnessHint([]sdk.Fact{factALater})
	assertSHA256FreshnessHint(t, h1)
	if h1 != h2 {
		t.Fatalf("equivalent facts produced different digests: %q != %q", h1, h2)
	}
	if _, ok := factA.Payload["observed_at"]; !ok {
		t.Fatal("factsFreshnessHint mutated fact.Payload by removing observed_at")
	}
	if _, ok := factA.Payload["generation_id"]; !ok {
		t.Fatal("factsFreshnessHint mutated fact.Payload by removing generation_id")
	}
	if factA.Redactions[0].Field != "z_redacted" {
		t.Fatalf("factsFreshnessHint mutated fact.Redactions order: %+v", factA.Redactions)
	}

	tombstoneFact := factA
	tombstoneFact.Tombstone = true
	if got := factsFreshnessHint([]sdk.Fact{tombstoneFact}); got == h1 {
		t.Fatalf("tombstone toggle kept identical digest %q", got)
	}

	custom1 := sdk.Fact{Kind: FactKindObservedRule, StableKey: "custom-key-1"}
	custom2 := sdk.Fact{Kind: FactKindObservedRule, StableKey: "custom-key-2"}
	if factsFreshnessHint([]sdk.Fact{custom1}) == factsFreshnessHint([]sdk.Fact{custom2}) {
		t.Fatal("distinct custom stable keys produced identical digests")
	}

	nilPayload := sdk.Fact{Kind: FactKindObservedRule, StableKey: "k", Payload: nil}
	emptyPayload := sdk.Fact{Kind: FactKindObservedRule, StableKey: "k", Payload: map[string]any{}}
	volatileOnly := sdk.Fact{Kind: FactKindObservedRule, StableKey: "k", Payload: map[string]any{
		"observed_at":   "2026-10-01T00:00:00Z",
		"generation_id": "gen-x",
	}}
	if factsFreshnessHint([]sdk.Fact{nilPayload}) != factsFreshnessHint([]sdk.Fact{emptyPayload}) {
		t.Fatal("nil and empty payloads produced different digests")
	}
	if factsFreshnessHint([]sdk.Fact{nilPayload}) != factsFreshnessHint([]sdk.Fact{volatileOnly}) {
		t.Fatal("nil and volatile-only payloads produced different digests")
	}

	unmarshalable := sdk.Fact{
		Kind:      FactKindObservedRule,
		StableKey: "k-unmarshalable",
		Payload:   map[string]any{"bad": func() {}},
	}
	u1 := factsFreshnessHint([]sdk.Fact{unmarshalable})
	u2 := factsFreshnessHint([]sdk.Fact{unmarshalable})
	assertSHA256FreshnessHint(t, u1)
	if u1 != u2 {
		t.Fatalf("unmarshalable fallback not deterministic: %q != %q", u1, u2)
	}
}
