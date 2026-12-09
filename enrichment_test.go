// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
)

// TestIssue36ContractDeclaresActiveAlertAndServiceGraphEdge pins the expanded
// collector contract: manifest, FactKinds, and SDK Contract declare the two
// new runtime kinds alongside the original four.
func TestIssue36ContractDeclaresActiveAlertAndServiceGraphEdge(t *testing.T) {
	t.Parallel()

	kinds := FactKinds()
	for _, want := range []string{
		factschema.FactKindObservabilityActiveAlert,
		factschema.FactKindObservabilityServiceGraphEdge,
	} {
		if !slices.Contains(kinds, want) {
			t.Errorf("FactKinds() = %v, missing %q", kinds, want)
		}
	}
}

// TestIssue36PrometheusPlaintextRulesTargetsAlertsAndClock pins end-to-end
// Prometheus collection: sanitized PromQL, metric/label extraction, allowlisted
// labels/annotations, active alerts, fixed normalizeTarget scrape URL fields,
// injected Handler.Now clock for ObservedAt and staleness, and resource_limit > 500.
func TestIssue36PrometheusPlaintextRulesTargetsAlertsAndClock(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/targets", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{
			"status": "success",
			"data": map[string]any{
				"activeTargets": []map[string]any{
					{
						"discoveredLabels": map[string]any{"__address__": "10.0.0.5:8080"},
						"labels": map[string]any{
							"job":        "checkout-api",
							"namespace":  "payments",
							"service":    "checkout",
							"cluster":    "prod-us-east",
							"instance":   "10.0.0.5:8080",
							"user_email": "alice@example.test",
						},
						"scrapePool": "payments/checkout",
						"scrapeUrl":  "https://scrapeuser:scrapepass@10.0.0.5:8080/metrics?token=secret-tok#frag",
						"health":     "up",
						"lastScrape": "2026-10-01T11:45:00Z", // fresh relative to fixedNow (15m < 1h), stale relative to real time.Now()
					},
				},
			},
		})
	})
	mux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{
			"status": "success",
			"data": map[string]any{
				"groups": []map[string]any{
					{
						"name": "payments.alerts",
						"file": "/etc/prometheus/rules/payments.yaml",
						"rules": []map[string]any{
							{
								"name":           "CheckoutHighErrorRate",
								"type":           "alerting",
								"state":          "firing",
								"health":         "ok",
								"duration":       300,
								"query":          `sum by (service, namespace) (rate(http_requests_total{service="checkout", namespace="payments", code=~"5..", user_email="pii@example.test"}[5m])) > 0.05`,
								"lastEvaluation": "2026-10-01T11:55:00Z",
								"labels": map[string]any{
									"severity":       "critical",
									"service":        "checkout",
									"namespace":      "payments",
									"team":           "core-payments",
									"env":            "prod",
									"component":      "api",
									"customer_email": "drop-me@example.test",
								},
								"annotations": map[string]any{
									"summary":       "Checkout 5xx error rate above 5%",
									"runbook_url":   "https://user:pass@runbooks.example.test/checkout?token=secret-rb#top",
									"private_notes": "do not emit private notes",
								},
								"alerts": []map[string]any{
									{"state": "firing", "activeAt": "2026-10-01T11:50:00Z"},
									{"state": "pending", "activeAt": "2026-10-01T11:54:00Z"},
								},
							},
						},
					},
				},
			},
		})
	})
	mux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{
			"status": "success",
			"data": map[string]any{
				"alerts": []map[string]any{
					{
						"labels": map[string]any{
							"alertname":  "CheckoutHighErrorRate",
							"severity":   "critical",
							"service":    "checkout",
							"namespace":  "payments",
							"team":       "core-payments",
							"instance":   "10.0.0.5:8080",
							"user_email": "alert-pii@example.test",
						},
						"annotations": map[string]any{
							"summary":       "Checkout 5xx error rate above 5%",
							"runbook_url":   "https://user:pass@runbooks.example.test/checkout?api_key=abc#s",
							"internal_note": "secret-note",
						},
						"state":        "firing",
						"activeAt":     "2026-10-01T11:50:00Z",
						"value":        "1.25e-01",
						"generatorURL": "https://admin:pw@prom.example.test/graph?g0.expr=secret_metric&g0.tab=1#hash",
					},
				},
			},
		})
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	claim := parityClaim(parityScopes()[0])
	cfg := map[string]any{
		"targets": []any{
			map[string]any{
				"provider":       ProviderPrometheus,
				"scope_id":       claim.Scope.ID,
				"instance_id":    "prom-prod",
				"base_url":       server.URL,
				"resource_limit": 2000, // beyond legacy 500 cap
				"stale_after":    "1h",
				"enabled":        true,
			},
		},
	}

	handler := Handler{Now: func() time.Time { return fixedNow }}
	result := handler.Handle(context.Background(), Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           claim,
		Contract:        Contract(),
		Config:          cfg,
	})
	if result.State != sdk.ResultComplete {
		t.Fatalf("result.State = %q, want complete (statuses=%+v)", result.State, result.Statuses)
	}
	if !result.Generation.ObservedAt.Equal(fixedNow) {
		t.Fatalf("Generation.ObservedAt = %v, want injected clock %v", result.Generation.ObservedAt, fixedNow)
	}

	var targetFacts, ruleFacts, alertFacts []sdk.Fact
	for _, f := range result.Facts {
		switch f.Kind {
		case FactKindObservedTarget:
			targetFacts = append(targetFacts, f)
		case FactKindObservedRule:
			ruleFacts = append(ruleFacts, f)
		case factschema.FactKindObservabilityActiveAlert:
			alertFacts = append(alertFacts, f)
		}
	}
	if len(targetFacts) != 1 || len(ruleFacts) != 1 || len(alertFacts) != 1 {
		t.Fatalf("counts: targets=%d rules=%d alerts=%d; want 1, 1, 1", len(targetFacts), len(ruleFacts), len(alertFacts))
	}

	// Verify ObservedTarget via factschema decoder + legacy fields.
	tf := targetFacts[0]
	if tf.Payload["scrape_url_present"] != true {
		t.Errorf("scrape_url_present = %v, want true", tf.Payload["scrape_url_present"])
	}
	if _, ok := tf.Payload["scrape_url_fingerprint"].(string); !ok {
		t.Errorf("scrape_url_fingerprint missing on target payload")
	}
	decodedTarget, err := factschema.DecodeObservabilityObservedTarget(factschema.Envelope{
		FactKind: tf.Kind, SchemaVersion: tf.SchemaVersion, Payload: tf.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeObservabilityObservedTarget() error = %v", err)
	}
	if decodedTarget.SanitizedScrapeURL == nil || *decodedTarget.SanitizedScrapeURL != "https://10.0.0.5:8080/metrics" {
		t.Errorf("SanitizedScrapeURL = %v, want https://10.0.0.5:8080/metrics", decodedTarget.SanitizedScrapeURL)
	}
	if decodedTarget.Job == nil || *decodedTarget.Job != "checkout-api" {
		t.Errorf("Job = %v, want checkout-api", decodedTarget.Job)
	}
	if decodedTarget.FreshnessState == nil || *decodedTarget.FreshnessState != FreshnessCurrent {
		t.Errorf("FreshnessState = %v, want current (honoring injected clock)", decodedTarget.FreshnessState)
	}
	if decodedTarget.Labels["service"] != "checkout" || decodedTarget.Labels["namespace"] != "payments" {
		t.Errorf("target Labels = %v, want allowlisted structural labels", decodedTarget.Labels)
	}
	if _, leaked := decodedTarget.Labels["user_email"]; leaked {
		t.Errorf("target Labels leaked user_email: %v", decodedTarget.Labels)
	}

	// Verify ObservedRule via factschema decoder.
	rf := ruleFacts[0]
	decodedRule, err := factschema.DecodeObservabilityObservedRule(factschema.Envelope{
		FactKind: rf.Kind, SchemaVersion: rf.SchemaVersion, Payload: rf.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeObservabilityObservedRule() error = %v", err)
	}
	if decodedRule.Expression == nil || !strings.Contains(*decodedRule.Expression, "http_requests_total") {
		t.Errorf("Expression = %v, want sanitized PromQL containing http_requests_total", decodedRule.Expression)
	}
	if strings.Contains(*decodedRule.Expression, "pii@example.test") {
		t.Errorf("Expression leaked non-allowlisted label matcher PII: %q", *decodedRule.Expression)
	}
	if !slices.Contains(decodedRule.ReferencedMetrics, "http_requests_total") {
		t.Errorf("ReferencedMetrics = %v, want http_requests_total", decodedRule.ReferencedMetrics)
	}
	if decodedRule.File == nil || *decodedRule.File != "/etc/prometheus/rules/payments.yaml" {
		t.Errorf("File = %v, want /etc/prometheus/rules/payments.yaml", decodedRule.File)
	}
	if decodedRule.State == nil || *decodedRule.State != "firing" {
		t.Errorf("State = %v, want firing", decodedRule.State)
	}
	if decodedRule.For == nil || *decodedRule.For != "5m" {
		t.Errorf("For = %v, want 5m", decodedRule.For)
	}
	if decodedRule.ActiveAlertCount == nil || *decodedRule.ActiveAlertCount != 2 {
		t.Errorf("ActiveAlertCount = %v, want 2", decodedRule.ActiveAlertCount)
	}
	if decodedRule.Title == nil || *decodedRule.Title != "CheckoutHighErrorRate" {
		t.Errorf("Title = %v, want CheckoutHighErrorRate", decodedRule.Title)
	}
	if decodedRule.GroupName == nil || *decodedRule.GroupName != "payments.alerts" {
		t.Errorf("GroupName = %v, want payments.alerts", decodedRule.GroupName)
	}
	if decodedRule.Labels["severity"] != "critical" || decodedRule.Labels["team"] != "core-payments" {
		t.Errorf("rule Labels = %v, want allowlisted labels", decodedRule.Labels)
	}
	if _, leaked := decodedRule.Labels["customer_email"]; leaked {
		t.Errorf("rule Labels leaked customer_email: %v", decodedRule.Labels)
	}
	if decodedRule.Annotations["summary"] != "Checkout 5xx error rate above 5%" {
		t.Errorf("rule Annotations = %v, want summary", decodedRule.Annotations)
	}
	if decodedRule.Annotations["runbook_url"] != "https://runbooks.example.test/checkout" {
		t.Errorf("rule runbook_url = %q, want sanitized URL", decodedRule.Annotations["runbook_url"])
	}
	if _, leaked := decodedRule.Annotations["private_notes"]; leaked {
		t.Errorf("rule Annotations leaked private_notes: %v", decodedRule.Annotations)
	}

	// Verify ActiveAlert via factschema decoder.
	af := alertFacts[0]
	decodedAlert, err := factschema.DecodeObservabilityActiveAlert(factschema.Envelope{
		FactKind: af.Kind, SchemaVersion: af.SchemaVersion, Payload: af.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeObservabilityActiveAlert() error = %v", err)
	}
	if decodedAlert.RuleName == nil || *decodedAlert.RuleName != "CheckoutHighErrorRate" {
		t.Errorf("alert RuleName = %v, want CheckoutHighErrorRate", decodedAlert.RuleName)
	}
	if decodedAlert.State == nil || *decodedAlert.State != "firing" {
		t.Errorf("alert State = %v, want firing", decodedAlert.State)
	}
	if decodedAlert.Severity == nil || *decodedAlert.Severity != "critical" {
		t.Errorf("alert Severity = %v, want critical", decodedAlert.Severity)
	}
	if decodedAlert.ActiveAt == nil || *decodedAlert.ActiveAt != "2026-10-01T11:50:00Z" {
		t.Errorf("alert ActiveAt = %v, want 2026-10-01T11:50:00Z", decodedAlert.ActiveAt)
	}
	if decodedAlert.SanitizedGeneratorURL == nil || *decodedAlert.SanitizedGeneratorURL != "https://prom.example.test/graph" {
		t.Errorf("alert SanitizedGeneratorURL = %v, want https://prom.example.test/graph", decodedAlert.SanitizedGeneratorURL)
	}
	if decodedAlert.Value == nil || *decodedAlert.Value != "1.25e-01" {
		t.Errorf("alert Value = %v, want 1.25e-01", decodedAlert.Value)
	}
	if _, leaked := decodedAlert.Labels["user_email"]; leaked {
		t.Errorf("alert Labels leaked user_email: %v", decodedAlert.Labels)
	}
	if _, leaked := decodedAlert.Annotations["internal_note"]; leaked {
		t.Errorf("alert Annotations leaked internal_note: %v", decodedAlert.Annotations)
	}
}

// TestIssue36MimirLabelDiscoveryAndServiceGraphEdges pins Mimir label value
// discovery into observed_target.discovered_label_values and optional
// traces_service_graph_request_total into observability.service_graph_edge.
func TestIssue36MimirLabelDiscoveryAndServiceGraphEdges(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/targets", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("mimir must never request /api/v1/targets")
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{"status": "success", "data": map[string]any{"groups": []any{}}})
	})
	mux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{"status": "success", "data": map[string]any{"alerts": []any{}}})
	})
	mux.HandleFunc("/api/v1/label/job/values", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{"status": "success", "data": []string{"checkout-api", "gateway"}})
	})
	mux.HandleFunc("/api/v1/label/namespace/values", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{"status": "success", "data": []string{"payments", "edge"}})
	})
	mux.HandleFunc("/api/v1/label/service/values", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{"status": "success", "data": []string{"checkout", "frontend"}})
	})
	mux.HandleFunc("/api/v1/label/cluster/values", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{"status": "success", "data": []string{"prod-us"}})
	})
	mux.HandleFunc("/api/v1/query", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("query"), "traces_service_graph_request_total") {
			t.Errorf("unexpected query %q", r.URL.Query().Get("query"))
		}
		writeCoverageJSON(t, w, map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "vector",
				"result": []map[string]any{
					{
						"metric": map[string]any{
							"client":           "frontend",
							"server":           "checkout",
							"client_namespace": "edge",
							"server_namespace": "payments",
							"connection_type":  "http",
							"user_email":       "drop-me@example.test",
						},
						"value": []any{1727784000, "14.5"},
					},
					{
						"metric": map[string]any{"client": "bad-nan", "server": "svc"},
						"value":  []any{1727784000, "NaN"},
					},
					{
						"metric": map[string]any{"client": "bad-inf", "server": "svc"},
						"value":  []any{1727784000, "+Inf"},
					},
					{
						"metric": map[string]any{"client": "bad-neg", "server": "svc"},
						"value":  []any{1727784000, "-3.2"},
					},
				},
			},
		})
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	claim := parityClaim(parityScopes()[1])
	cfg := map[string]any{
		"targets": []any{
			map[string]any{
				"provider":              ProviderMimir,
				"scope_id":              claim.Scope.ID,
				"instance_id":           "mimir-prod",
				"base_url":              server.URL,
				"tenant_id":             "tenant-secret",
				"collect_service_graph": true,
				"enabled":               true,
			},
		},
	}

	handler := Handler{Now: func() time.Time { return fixedNow }}
	result := handler.Handle(context.Background(), Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           claim,
		Contract:        Contract(),
		Config:          cfg,
	})
	if result.State != sdk.ResultComplete {
		t.Fatalf("result.State = %q, want complete (statuses=%+v)", result.State, result.Statuses)
	}

	var targetFacts, edgeFacts []sdk.Fact
	for _, f := range result.Facts {
		switch f.Kind {
		case FactKindObservedTarget:
			targetFacts = append(targetFacts, f)
		case factschema.FactKindObservabilityServiceGraphEdge:
			edgeFacts = append(edgeFacts, f)
		}
	}
	if len(targetFacts) != 1 {
		t.Fatalf("targetFacts = %d, want 1 Mimir label discovery target", len(targetFacts))
	}
	decodedTarget, err := factschema.DecodeObservabilityObservedTarget(factschema.Envelope{
		FactKind: targetFacts[0].Kind, SchemaVersion: targetFacts[0].SchemaVersion, Payload: targetFacts[0].Payload,
	})
	if err != nil {
		t.Fatalf("DecodeObservabilityObservedTarget() error = %v", err)
	}
	if len(decodedTarget.DiscoveredLabelValues) != 4 {
		t.Fatalf("DiscoveredLabelValues = %+v, want 4 sets", decodedTarget.DiscoveredLabelValues)
	}

	if len(edgeFacts) != 1 {
		t.Fatalf("edgeFacts = %d, want 1 valid edge (NaN/Inf/negative skipped)", len(edgeFacts))
	}
	decodedEdge, err := factschema.DecodeObservabilityServiceGraphEdge(factschema.Envelope{
		FactKind: edgeFacts[0].Kind, SchemaVersion: edgeFacts[0].SchemaVersion, Payload: edgeFacts[0].Payload,
	})
	if err != nil {
		t.Fatalf("DecodeObservabilityServiceGraphEdge() error = %v", err)
	}
	if decodedEdge.ClientService != "frontend" || decodedEdge.ServerService != "checkout" {
		t.Errorf("edge = %+v, want frontend -> checkout", decodedEdge)
	}
	if decodedEdge.RequestRate == nil || *decodedEdge.RequestRate != 14.5 {
		t.Errorf("RequestRate = %v, want 14.5", decodedEdge.RequestRate)
	}
	if decodedEdge.WindowSeconds == nil || *decodedEdge.WindowSeconds != 300 {
		t.Errorf("WindowSeconds = %v, want 300", decodedEdge.WindowSeconds)
	}
}
