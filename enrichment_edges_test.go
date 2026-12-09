// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
)

// TestAlertsDegradationTruncationAndEdgeCases pins active-alert collection
// resilience: 404/403 degrade cleanly with a scoped warning, truncation caps
// at resource_limit, inactive/blank alerts are skipped, ambiguous rule names
// do not mislink RuleUID, and invalid scalar values are redacted.
func TestAlertsDegradationTruncationAndEdgeCases(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		status     int
		wantReason string
	}{
		{"unsupported 404", http.StatusNotFound, WarningUnsupported},
		{"permission hidden 403", http.StatusForbidden, WarningPermissionHidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			coverageTargetsSuccess(t, mux)
			mux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
				writeCoverageJSON(t, w, coverageRulesBody())
			})
			mux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			})
			server := httptest.NewServer(mux)
			defer server.Close()

			client, err := NewHTTPClient(HTTPClientConfig{BaseURL: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			result, err := client.CollectObservedMetadata(context.Background(), coverageClientTarget(t, server.URL, 10))
			if err != nil {
				t.Fatalf("CollectObservedMetadata() error = %v, want graceful partial", err)
			}
			if !result.Stats.Partial {
				t.Error("Stats.Partial = false, want true")
			}
			found := false
			for _, w := range result.Warnings {
				if w.ResourceClass == ResourceClassAlert && w.Reason == tc.wantReason {
					found = true
				}
			}
			if !found {
				t.Errorf("Warnings = %+v, want %q on alert", result.Warnings, tc.wantReason)
			}
		})
	}

	t.Run("truncation inactive blank and ambiguous rules", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeCoverageJSON(t, w, map[string]any{
				"status": "success",
				"data": map[string]any{
					"alerts": []map[string]any{
						{"state": "inactive", "labels": map[string]any{"alertname": "Ignored"}},
						{"state": "", "labels": map[string]any{}},
						{
							"state":  "firing",
							"labels": map[string]any{"alertname": "DupRule", "severity": "warn", "service": "a"},
							"value":  "1.5",
						},
						{
							"state":  "pending",
							"labels": map[string]any{"alertname": "DupRule", "severity": "warn", "service": "b"},
							"value":  "2.5",
						},
					},
				},
			})
		}))
		defer server.Close()

		client, err := NewHTTPClient(HTTPClientConfig{BaseURL: server.URL})
		if err != nil {
			t.Fatal(err)
		}
		target := coverageClientTarget(t, server.URL, 1)
		result := &CollectionResult{
			Rules: []Rule{
				{ProviderObjectID: "g1:DupRule", GroupName: "g1", RuleName: "DupRule"},
				{ProviderObjectID: "g2:DupRule", GroupName: "g2", RuleName: "DupRule"},
				{ProviderObjectID: "g3:blank", GroupName: "g3", RuleName: ""},
			},
		}
		if err := client.collectAlerts(context.Background(), target, result); err != nil {
			t.Fatalf("collectAlerts() error = %v", err)
		}
		if len(result.Alerts) != 1 || !result.Stats.Truncated {
			t.Fatalf("Alerts=%d Truncated=%v, want 1 and true", len(result.Alerts), result.Stats.Truncated)
		}
		if result.Alerts[0].RuleName != "DupRule" || result.Alerts[0].State != "firing" {
			t.Errorf("Alerts[0] = {RuleName:%q State:%q}, want DupRule and firing", result.Alerts[0].RuleName, result.Alerts[0].State)
		}
		if result.Alerts[0].RuleUID != "" {
			t.Errorf("ambiguous rule matched RuleUID=%q, want blank", result.Alerts[0].RuleUID)
		}
	})

	t.Run("alert normalizer and transport error paths", func(t *testing.T) {
		t.Parallel()
		if emptyAlert, ok := normalizeAlert(alertResource{}, nil); ok {
			t.Errorf("normalizeAlert(empty) = %+v, true; want false", emptyAlert)
		}
		// Alert with no labels falls back to state+activeAt identity.
		a, ok := normalizeAlert(alertResource{
			State:    "firing",
			ActiveAt: "2026-10-01T11:00:00Z",
			Value:    "not-a-number",
		}, nil)
		if !ok || a.AlertUID == "" || a.Value != "" || !a.Redacted {
			t.Errorf("normalizeAlert(fallback) = %+v, %v", a, ok)
		}
		// Alert with PII in alertname/severity and oversize value strips them.
		b, ok := normalizeAlert(alertResource{
			State:  "firing",
			Labels: map[string]any{"alertname": "alice@example.test", "severity": "bob@example.test"},
			Value:  "12345678901234567890123456789012345678901234567890123456789012345",
		}, nil)
		if !ok || b.RuleName != "" || b.Severity != "" || b.Value != "" {
			t.Errorf("normalizeAlert(pii) = %+v, %v", b, ok)
		}
		// Alert transport error surfaces from CollectObservedMetadata.
		mux := http.NewServeMux()
		coverageTargetsSuccess(t, mux)
		mux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
			writeCoverageJSON(t, w, coverageRulesBody())
		})
		mux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		})
		server := httptest.NewServer(mux)
		defer server.Close()
		client, _ := NewHTTPClient(HTTPClientConfig{BaseURL: server.URL})
		if _, err := client.CollectObservedMetadata(context.Background(), coverageClientTarget(t, server.URL, 10)); err == nil {
			t.Error("expected transport error on 418 from /api/v1/alerts")
		}
	})
}

// TestMimirLabelDiscoveryConfigTruncationAndDegradation pins custom
// discovery_labels allowlist validation, deduplication, truncation warnings,
// partial degradation on 404, and fail-loud transport errors.
func TestMimirLabelDiscoveryConfigTruncationAndDegradation(t *testing.T) {
	t.Parallel()

	// Invalid discovery_labels fails closed at ParseSettings.
	badTarget := coverageTargetMap("mimir:s1")
	badTarget["provider"] = ProviderMimir
	badTarget["discovery_labels"] = []any{"service", "user_email"}
	if _, err := ParseSettings(map[string]any{"targets": []any{badTarget}}, "mimir:s1", nil); err == nil {
		t.Error("ParseSettings(disallowed discovery_label) error = nil, want failure")
	}
	overWindow := coverageTargetMap("mimir:s1")
	overWindow["provider"] = ProviderMimir
	overWindow["service_graph_window"] = "25h"
	if _, err := ParseSettings(map[string]any{"targets": []any{overWindow}}, "mimir:s1", nil); err == nil {
		t.Error("ParseSettings(service_graph_window > 24h) error = nil, want failure")
	}
	subSecond := coverageTargetMap("mimir:s1")
	subSecond["provider"] = ProviderMimir
	subSecond["service_graph_window"] = "500ms"
	if _, err := ParseSettings(map[string]any{"targets": []any{subSecond}}, "mimir:s1", nil); err == nil {
		t.Error("ParseSettings(service_graph_window < 1s) error = nil, want failure")
	}

	// Custom allowlisted discovery_labels deduplicate and sort.
	goodTarget := coverageTargetMap("mimir:s1")
	goodTarget["provider"] = ProviderMimir
	goodTarget["discovery_labels"] = []any{"service", " ", "env", "service"}
	goodTarget["service_graph_window"] = "10m"
	settings, err := ParseSettings(map[string]any{"targets": []any{goodTarget}}, "mimir:s1", nil)
	if err != nil {
		t.Fatalf("ParseSettings(valid discovery_labels) error = %v", err)
	}
	if !slices.Equal(settings.Targets[0].effectiveDiscoveryLabels(), []string{"env", "service"}) {
		t.Errorf("effectiveDiscoveryLabels() = %v, want [env service]", settings.Targets[0].effectiveDiscoveryLabels())
	}
	if got := settings.Targets[0].effectiveServiceGraphWindow(); got != 10*time.Minute {
		t.Errorf("effectiveServiceGraphWindow() = %v, want 10m", got)
	}

	// Partial 404 on one label + truncation on another + transport 418 error.
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/label/env/values", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/api/v1/label/service/values", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{
			"status": "success",
			"data":   []string{"checkout", "checkout", " ", "billing", "payments", "alice@example.test"},
		})
	})
	mux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, coverageRulesBody())
	})
	mux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{"status": "success", "data": map[string]any{"alerts": []any{}}})
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	client, err := NewHTTPClient(HTTPClientConfig{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	target := coverageClientTarget(t, server.URL, 2)
	target.Provider = ProviderMimir
	target.DiscoveryLabels = []string{"env", "service"}
	result, err := client.CollectObservedMetadata(context.Background(), target)
	if err != nil {
		t.Fatalf("CollectObservedMetadata() error = %v", err)
	}
	if !result.Stats.Partial || !result.Stats.Truncated {
		t.Errorf("Stats Partial=%v Truncated=%v, want both true", result.Stats.Partial, result.Stats.Truncated)
	}
	if len(result.Targets) != 1 || len(result.Targets[0].DiscoveredLabelValues) != 1 {
		t.Fatalf("Targets = %+v, want 1 discovery target with 1 label set", result.Targets)
	}
	if got := result.Targets[0].DiscoveredLabelValues[0].Values; !slices.Equal(got, []string{"billing", "checkout"}) {
		t.Errorf("discovered values = %v, want capped [billing checkout]", got)
	}

	// Class-wide resource_limit caps total discovered values across multiple labels.
	budgetMux := http.NewServeMux()
	budgetMux.HandleFunc("/api/v1/label/env/values", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{"status": "success", "data": []string{"prod", "staging"}})
	})
	budgetMux.HandleFunc("/api/v1/label/service/values", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{"status": "success", "data": []string{"checkout", "billing"}})
	})
	budgetMux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, coverageRulesBody())
	})
	budgetMux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, _ *http.Request) {
		writeCoverageJSON(t, w, map[string]any{"status": "success", "data": map[string]any{"alerts": []any{}}})
	})
	budgetSrv := httptest.NewServer(budgetMux)
	defer budgetSrv.Close()
	budgetClient, err := NewHTTPClient(HTTPClientConfig{BaseURL: budgetSrv.URL})
	if err != nil {
		t.Fatal(err)
	}
	budgetTarget := coverageClientTarget(t, budgetSrv.URL, 2)
	budgetTarget.Provider = ProviderMimir
	budgetTarget.DiscoveryLabels = []string{"env", "service"}
	budgetRes, err := budgetClient.CollectObservedMetadata(context.Background(), budgetTarget)
	if err != nil {
		t.Fatalf("CollectObservedMetadata(class budget) error = %v", err)
	}
	if !budgetRes.Stats.Truncated || len(budgetRes.Targets) != 1 || len(budgetRes.Targets[0].DiscoveredLabelValues) != 1 {
		t.Fatalf("class-wide budget result = %+v (truncated=%v), want 1 label set truncated at limit=2", budgetRes.Targets, budgetRes.Stats.Truncated)
	}

	// Transport 418 on label discovery returns error.
	errServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	defer errServer.Close()
	errClient, _ := NewHTTPClient(HTTPClientConfig{BaseURL: errServer.URL})
	errTarget := coverageClientTarget(t, errServer.URL, 10)
	errTarget.Provider = ProviderMimir
	if _, err := errClient.CollectObservedMetadata(context.Background(), errTarget); err == nil {
		t.Error("expected transport error on 418 from label discovery")
	}
}

// TestServiceGraphDegradationTruncationAndNumericGuards pins absent-metric,
// HTTP 404/403, API error, transport error, truncation, config validation, and
// direct fact-builder NaN/Inf/negative guards.
func TestServiceGraphDegradationTruncationAndNumericGuards(t *testing.T) {
	t.Parallel()

	// Config validation: negative and invalid service_graph_window fail closed.
	badWindow := coverageTargetMap("s1")
	badWindow["service_graph_window"] = "bogus"
	if _, err := ParseSettings(map[string]any{"targets": []any{badWindow}}, "s1", nil); err == nil {
		t.Error("ParseSettings(bogus service_graph_window) error = nil, want failure")
	}
	negWindow := coverageTargetMap("s1")
	negWindow["service_graph_window"] = "-5m"
	if _, err := ParseSettings(map[string]any{"targets": []any{negWindow}}, "s1", nil); err == nil {
		t.Error("ParseSettings(negative service_graph_window) error = nil, want failure")
	}

	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		wantErr bool
	}{
		{
			name: "absent empty vector degrades with unsupported warning",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeCoverageJSON(t, w, map[string]any{
					"status": "success",
					"data":   map[string]any{"resultType": "vector", "result": []any{}},
				})
			},
		},
		{
			name: "provider API error degrades cleanly",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeCoverageJSON(t, w, map[string]any{
					"status": "error", "errorType": "bad_data", "error": "metric missing",
				})
			},
		},
		{
			name: "HTTP 404 degrades cleanly",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			},
		},
		{
			name: "HTTP 418 returns transport error",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusTeapot)
			},
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			coverageTargetsSuccess(t, mux)
			mux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
				writeCoverageJSON(t, w, coverageRulesBody())
			})
			mux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, _ *http.Request) {
				writeCoverageJSON(t, w, map[string]any{"status": "success", "data": map[string]any{"alerts": []any{}}})
			})
			mux.HandleFunc("/api/v1/query", tc.handler)
			server := httptest.NewServer(mux)
			defer server.Close()

			client, _ := NewHTTPClient(HTTPClientConfig{BaseURL: server.URL})
			target := coverageClientTarget(t, server.URL, 10)
			target.CollectServiceGraph = true
			result, err := client.CollectObservedMetadata(context.Background(), target)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error = %v", err)
			}
			if !result.Stats.Partial || len(result.Warnings) == 0 {
				t.Errorf("expected partial warning, got stats=%+v warnings=%+v", result.Stats, result.Warnings)
			}
		})
	}

	t.Run("truncation fallback labels and missing value", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeCoverageJSON(t, w, map[string]any{
				"status": "success",
				"data": map[string]any{
					"resultType": "vector",
					"result": []map[string]any{
						{"metric": map[string]any{"client": "", "server": "s"}},
						{"metric": map[string]any{"client_service": "c1", "server_service": "s1"}, "value": []any{1727784000, ""}},
						{"metric": map[string]any{"client_service": "c2", "server_service": "s2"}},
					},
				},
			})
		}))
		defer server.Close()
		client, _ := NewHTTPClient(HTTPClientConfig{BaseURL: server.URL})
		target := coverageClientTarget(t, server.URL, 1)
		target.ServiceGraphWindow = 500 * time.Millisecond // sub-second falls back to default 300s
		result := &CollectionResult{}
		if err := client.collectServiceGraph(context.Background(), target, result); err != nil {
			t.Fatalf("collectServiceGraph() error = %v", err)
		}
		if len(result.ServiceGraphEdges) != 1 || !result.Stats.Truncated {
			t.Errorf("edges=%d truncated=%v, want 1 and true", len(result.ServiceGraphEdges), result.Stats.Truncated)
		}
	})

	t.Run("direct fact builders reject invalid envelopes identities and numerics", func(t *testing.T) {
		t.Parallel()
		ctx := coverageEnvelopeContext()
		badCtx := EnvelopeContext{}
		if _, err := newActiveAlertFact(badCtx, ActiveAlert{AlertUID: "a1"}); err == nil {
			t.Error("newActiveAlertFact(bad ctx) expected error")
		}
		if _, err := newActiveAlertFact(ctx, ActiveAlert{}); err == nil {
			t.Error("newActiveAlertFact(blank uid) expected error")
		}
		if _, err := buildFacts(ctx, CollectionResult{Alerts: []ActiveAlert{{}}}); err == nil {
			t.Error("buildFacts(blank alert) expected error")
		}
		if _, err := newServiceGraphEdgeFact(badCtx, ServiceGraphEdge{ClientService: "a", ServerService: "b"}); err == nil {
			t.Error("newServiceGraphEdgeFact(bad ctx) expected error")
		}
		if _, err := newServiceGraphEdgeFact(ctx, ServiceGraphEdge{ClientService: "a"}); err == nil {
			t.Error("newServiceGraphEdgeFact(blank server) expected error")
		}
		if _, err := buildFacts(ctx, CollectionResult{ServiceGraphEdges: []ServiceGraphEdge{{ClientService: "a"}}}); err == nil {
			t.Error("buildFacts(blank edge) expected error")
		}

		nanVal := math.NaN()
		infVal := math.Inf(1)
		negFloat := -0.1
		negInt := int64(-1)
		zeroWin := int64(0)
		for name, edge := range map[string]ServiceGraphEdge{
			"NaN rate":        {ClientService: "a", ServerService: "b", RequestRate: &nanVal},
			"Inf error rate":  {ClientService: "a", ServerService: "b", ErrorRate: &infVal},
			"neg p95":         {ClientService: "a", ServerService: "b", P95LatencyMs: &negFloat},
			"neg req count":   {ClientService: "a", ServerService: "b", RequestCount: &negInt},
			"neg err count":   {ClientService: "a", ServerService: "b", ErrorCount: &negInt},
			"zero window_sec": {ClientService: "a", ServerService: "b", WindowSeconds: &zeroWin},
		} {
			if _, err := newServiceGraphEdgeFact(ctx, edge); err == nil {
				t.Errorf("newServiceGraphEdgeFact(%s) error = nil, want rejection", name)
			}
		}

		// Valid full numeric edge round-trips cleanly through factschema decoder.
		rate := 10.5
		errRate := 0.02
		reqCnt := int64(3150)
		errCnt := int64(6)
		p95 := 42.3
		win := int64(300)
		fact, err := newServiceGraphEdgeFact(ctx, ServiceGraphEdge{
			ClientService: "a", ServerService: "b",
			RequestRate: &rate, ErrorRate: &errRate,
			RequestCount: &reqCnt, ErrorCount: &errCnt,
			P95LatencyMs: &p95, WindowSeconds: &win,
		})
		if err != nil {
			t.Fatalf("newServiceGraphEdgeFact(valid) error = %v", err)
		}
		if _, err := factschema.DecodeObservabilityServiceGraphEdge(factschema.Envelope{
			FactKind: fact.Kind, SchemaVersion: fact.SchemaVersion, Payload: fact.Payload,
		}); err != nil {
			t.Fatalf("DecodeObservabilityServiceGraphEdge() error = %v", err)
		}
	})

	t.Run("duration formatting and operation tokens", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			sec  float64
			raw  string
			want string
		}{
			{300, "10m", "10m"},
			{3600, "", "1h"},
			{300, "", "5m"},
			{90, "", "1m30s"},
			{0, "", ""},
			{math.NaN(), "", ""},
		} {
			if got := formatPromDuration(tc.sec, tc.raw); got != tc.want {
				t.Errorf("formatPromDuration(%v, %q) = %q, want %q", tc.sec, tc.raw, got, tc.want)
			}
		}
		for endpoint, want := range map[string]string{
			alertsEndpoint:                 "list_alerts",
			queryEndpoint:                  "query_service_graph",
			"/api/v1/label/service/values": "list_label_values",
		} {
			if got := prometheusOperationForEndpoint(endpoint); got != want {
				t.Errorf("prometheusOperationForEndpoint(%q) = %q, want %q", endpoint, got, want)
			}
		}
		if got := safeStructuralValue("alice@example.test"); got != "" {
			t.Errorf("safeStructuralValue(email) = %q, want empty", got)
		}
	})
}
