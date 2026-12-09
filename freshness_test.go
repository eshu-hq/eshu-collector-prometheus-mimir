// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// TestFreshnessHintEmitsSHA256DigestNotConstant pins issue #34: successful
// Prometheus and Mimir collections emit a SHA-256 content digest rather than
// the hardcoded prometheus_mimir_observed_metadata constant, and failed claims
// carry no freshness hint.
func TestFreshnessHintEmitsSHA256DigestNotConstant(t *testing.T) {
	t.Parallel()

	for _, ps := range parityScopes() {
		result, _ := parityLiveResult(t, ps)
		if result.Generation.FreshnessHint == "prometheus_mimir_observed_metadata" {
			t.Fatalf("scope %q emitted hardcoded constant FreshnessHint", ps.name)
		}
		assertSHA256FreshnessHint(t, result.Generation.FreshnessHint)
	}

	// Terminal failure path (collector kind mismatch).
	ps := parityScopes()[0]
	claim := parityClaim(ps)
	claim.CollectorKind = "loki"
	terminal := (Handler{}).Handle(context.Background(), Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           claim,
		Contract:        Contract(),
		Config:          parityConfig(ps, "http://127.0.0.1:9"),
	})
	if terminal.State != sdk.ResultTerminal {
		t.Fatalf("terminal state = %q, want terminal", terminal.State)
	}
	if terminal.Generation.FreshnessHint != "" {
		t.Fatalf("terminal failure FreshnessHint = %q, want empty string", terminal.Generation.FreshnessHint)
	}

	// Retryable failure path (stale/unconfigured scope).
	staleClaim := parityClaim(ps)
	staleClaim.Scope.ID = "prometheus:unconfigured:scope"
	retryable := (Handler{}).Handle(context.Background(), Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           staleClaim,
		Contract:        Contract(),
		Config:          parityConfig(ps, "http://127.0.0.1:9"),
	})
	if retryable.State != sdk.ResultRetryable {
		t.Fatalf("retryable state = %q, want retryable", retryable.State)
	}
	if retryable.Generation.FreshnessHint != "" {
		t.Fatalf("retryable failure FreshnessHint = %q, want empty string", retryable.Generation.FreshnessHint)
	}
}

// TestFreshnessHintStableAcrossOrderTimestampsAndGenerations proves that two
// runs observing identical Prometheus or Mimir metadata emit the exact same
// FreshnessHint despite reversed provider target/group/rule order, different
// wall-clock observed_at timestamps, and different per-run generation IDs.
func TestFreshnessHintStableAcrossOrderTimestampsAndGenerations(t *testing.T) {
	t.Parallel()

	t.Run("prometheus HTTP order and generation independence", func(t *testing.T) {
		t.Parallel()

		var reversed atomic.Bool
		mux := http.NewServeMux()
		mux.HandleFunc("/api/v1/targets", func(w http.ResponseWriter, _ *http.Request) {
			writeParityJSON(t, w, freshnessTestTargets(reversed.Load()))
		})
		mux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
			writeParityJSON(t, w, freshnessTestRules(reversed.Load()))
		})
		mux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, _ *http.Request) {
			writeParityJSON(t, w, map[string]any{"status": "success", "data": map[string]any{"alerts": []any{}}})
		})
		server := httptest.NewServer(mux)
		defer server.Close()

		ps := parityScopes()[0]
		ps.staleAfter = 0
		cfg := parityConfig(ps, server.URL)

		claim1 := parityClaim(ps)
		claim1.GenerationID = "prom:gen:1"
		claim1.WorkItemID = "work-1"
		claim1.SourceRunID = "run-1"
		claim1.FencingToken = "1"
		t1 := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
		res1 := (Handler{Now: func() time.Time { return t1 }}).Handle(context.Background(), Request{
			ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
			Claim:           claim1,
			Contract:        Contract(),
			Config:          cfg,
		})
		if res1.State != sdk.ResultComplete {
			t.Fatalf("run 1 state = %q, want complete", res1.State)
		}
		assertSHA256FreshnessHint(t, res1.Generation.FreshnessHint)

		reversed.Store(true)
		claim2 := parityClaim(ps)
		claim2.GenerationID = "prom:gen:2"
		claim2.WorkItemID = "work-2"
		claim2.SourceRunID = "run-2"
		claim2.FencingToken = "2"
		t2 := t1.Add(15 * time.Minute)
		res2 := (Handler{Now: func() time.Time { return t2 }}).Handle(context.Background(), Request{
			ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
			Claim:           claim2,
			Contract:        Contract(),
			Config:          cfg,
		})
		if res2.State != sdk.ResultComplete {
			t.Fatalf("run 2 state = %q, want complete", res2.State)
		}
		if res1.Generation.FreshnessHint != res2.Generation.FreshnessHint {
			t.Fatalf("FreshnessHint changed across identical reordered Prometheus runs:\nrun1=%q\nrun2=%q",
				res1.Generation.FreshnessHint, res2.Generation.FreshnessHint)
		}
	})

	t.Run("mimir HTTP order and generation independence", func(t *testing.T) {
		t.Parallel()

		var reversed atomic.Bool
		mux := http.NewServeMux()
		mux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
			writeParityJSON(t, w, freshnessTestRules(reversed.Load()))
		})
		mux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, _ *http.Request) {
			writeParityJSON(t, w, map[string]any{"status": "success", "data": map[string]any{"alerts": []any{}}})
		})
		mux.HandleFunc("/api/v1/label/", func(w http.ResponseWriter, _ *http.Request) {
			vals := []string{"api", "gateway"}
			if reversed.Load() {
				vals = []string{"gateway", "api"}
			}
			writeParityJSON(t, w, map[string]any{"status": "success", "data": vals})
		})
		server := httptest.NewServer(mux)
		defer server.Close()

		ps := parityScopes()[1]
		cfg := parityConfig(ps, server.URL)

		claim1 := parityClaim(ps)
		claim1.GenerationID = "mimir:gen:1"
		res1 := (Handler{}).Handle(context.Background(), Request{
			ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
			Claim:           claim1,
			Contract:        Contract(),
			Config:          cfg,
		})
		if res1.State != sdk.ResultComplete {
			t.Fatalf("mimir run 1 state = %q, want complete", res1.State)
		}
		assertSHA256FreshnessHint(t, res1.Generation.FreshnessHint)

		reversed.Store(true)
		claim2 := parityClaim(ps)
		claim2.GenerationID = "mimir:gen:2"
		res2 := (Handler{}).Handle(context.Background(), Request{
			ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
			Claim:           claim2,
			Contract:        Contract(),
			Config:          cfg,
		})
		if res2.State != sdk.ResultComplete {
			t.Fatalf("mimir run 2 state = %q, want complete", res2.State)
		}
		if res1.Generation.FreshnessHint != res2.Generation.FreshnessHint {
			t.Fatalf("FreshnessHint changed across identical reordered Mimir runs:\nrun1=%q\nrun2=%q",
				res1.Generation.FreshnessHint, res2.Generation.FreshnessHint)
		}
	})

	t.Run("stub client distinct ObservedAt timestamps and warning order", func(t *testing.T) {
		t.Parallel()

		ps := parityScopes()[0]
		cfg := parityConfig(ps, "https://prometheus.example.test")

		baseTargets := []Target{
			{ProviderObjectID: "t-1", ScrapePool: "nodes", Health: "up", LabelKeys: []string{"job", "instance"}},
			{ProviderObjectID: "t-2", ScrapePool: "api", Health: "down", LabelKeys: []string{"service"}},
		}
		baseRules := []Rule{
			{ProviderObjectID: "g:r1", GroupName: "g", RuleName: "r1", RuleType: RuleTypeAlerting, Health: "ok"},
			{ProviderObjectID: "g:r2", GroupName: "g", RuleName: "r2", RuleType: RuleTypeRecording, Health: "ok"},
		}
		baseWarnings := []Warning{
			{ResourceClass: ResourceClassTarget, ResourceID: "t-1", Reason: WarningStale},
			{ResourceClass: ResourceClassRule, ResourceID: "g:r2", Reason: WarningStale},
		}

		t1 := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
		t2 := t1.Add(6 * time.Hour)

		runWith := func(genID string, obsAt time.Time, targets []Target, rules []Rule, warnings []Warning) sdk.Result {
			claim := parityClaim(ps)
			claim.GenerationID = genID
			handler := Handler{
				Now: func() time.Time { return obsAt },
				NewClient: func(TargetConfig) (EvidenceClient, error) {
					return stubEvidenceClient{
						result: CollectionResult{
							Source:     SourceInstance{Provider: ProviderPrometheus, SourceInstanceID: ps.instanceID},
							Targets:    targets,
							Rules:      rules,
							Warnings:   warnings,
							ObservedAt: obsAt,
							Stats:      CollectionStats{PagesFetched: 2},
						},
					}, nil
				},
			}
			return handler.Handle(context.Background(), Request{
				ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
				Claim:           claim,
				Contract:        Contract(),
				Config:          cfg,
			})
		}

		res1 := runWith("gen-a", t1, baseTargets, baseRules, baseWarnings)
		res2 := runWith("gen-b", t2,
			[]Target{baseTargets[1], baseTargets[0]},
			[]Rule{baseRules[1], baseRules[0]},
			[]Warning{baseWarnings[1], baseWarnings[0]},
		)
		assertSHA256FreshnessHint(t, res1.Generation.FreshnessHint)
		if res1.Generation.FreshnessHint != res2.Generation.FreshnessHint {
			t.Fatalf("FreshnessHint changed across timestamps/ordering:\nres1=%q\nres2=%q",
				res1.Generation.FreshnessHint, res2.Generation.FreshnessHint)
		}
	})
}

// TestFreshnessHintChangesWhenObservedMetadataChanges proves that any
// meaningful change to observed Prometheus/Mimir targets, rules, warnings, or
// tenant metadata produces a distinct FreshnessHint.
func TestFreshnessHintChangesWhenObservedMetadataChanges(t *testing.T) {
	t.Parallel()

	t.Run("prometheus metadata mutations", func(t *testing.T) {
		t.Parallel()

		ps := parityScopes()[0]
		ps.staleAfter = 0

		var (
			currentTargets       = freshnessTestTargets(false)
			currentRules         = freshnessTestRules(false)
			currentTargetsStatus = http.StatusOK
		)
		mux := http.NewServeMux()
		mux.HandleFunc("/api/v1/targets", func(w http.ResponseWriter, _ *http.Request) {
			if currentTargetsStatus != http.StatusOK {
				w.WriteHeader(currentTargetsStatus)
				return
			}
			writeParityJSON(t, w, currentTargets)
		})
		mux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
			writeParityJSON(t, w, currentRules)
		})
		mux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, _ *http.Request) {
			writeParityJSON(t, w, map[string]any{"status": "success", "data": map[string]any{"alerts": []any{}}})
		})
		server := httptest.NewServer(mux)
		defer server.Close()

		cfg := parityConfig(ps, server.URL)
		collect := func(genID string) string {
			claim := parityClaim(ps)
			claim.GenerationID = genID
			res := (Handler{}).Handle(context.Background(), Request{
				ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
				Claim:           claim,
				Contract:        Contract(),
				Config:          cfg,
			})
			if res.State != sdk.ResultComplete && res.State != sdk.ResultPartial {
				t.Fatalf("state = %q, want complete or partial", res.State)
			}
			assertSHA256FreshnessHint(t, res.Generation.FreshnessHint)
			return res.Generation.FreshnessHint
		}

		baseline := collect("gen-base")

		// 1. Target health changes (up -> down).
		mutatedTargets := freshnessTestTargets(false)
		mutatedTargets["data"].(map[string]any)["activeTargets"].([]map[string]any)[0]["health"] = "down"
		currentTargets = mutatedTargets
		if got := collect("gen-health"); got == baseline {
			t.Fatalf("target health change kept identical FreshnessHint %q", got)
		}

		// 2. Target removed.
		shrunkTargets := freshnessTestTargets(false)
		shrunkTargets["data"].(map[string]any)["activeTargets"] = shrunkTargets["data"].(map[string]any)["activeTargets"].([]map[string]any)[:1]
		currentTargets = shrunkTargets
		if got := collect("gen-target-removed"); got == baseline {
			t.Fatalf("removed target kept identical FreshnessHint %q", got)
		}

		// 3. Rule health changes.
		currentTargets = freshnessTestTargets(false)
		mutatedRules := freshnessTestRules(false)
		mutatedRules["data"].(map[string]any)["groups"].([]map[string]any)[0]["rules"].([]map[string]any)[0]["health"] = "err"
		currentRules = mutatedRules
		if got := collect("gen-rule-health"); got == baseline {
			t.Fatalf("rule health change kept identical FreshnessHint %q", got)
		}

		// 4. Rule added.
		addedRules := freshnessTestRules(false)
		groups := addedRules["data"].(map[string]any)["groups"].([]map[string]any)
		groups[0]["rules"] = append(groups[0]["rules"].([]map[string]any), map[string]any{
			"name":           "NewAlert",
			"type":           "alerting",
			"health":         "ok",
			"query":          "up == 0",
			"lastEvaluation": "2026-09-30T12:00:00Z",
		})
		currentRules = addedRules
		if got := collect("gen-rule-added"); got == baseline {
			t.Fatalf("added rule kept identical FreshnessHint %q", got)
		}

		// 5. Partial read (403 on targets -> coverage warning).
		currentRules = freshnessTestRules(false)
		currentTargetsStatus = http.StatusForbidden
		if got := collect("gen-partial"); got == baseline {
			t.Fatalf("partial permission-hidden targets kept identical FreshnessHint %q", got)
		}

		// 6. Restoring baseline returns exact baseline digest.
		currentTargetsStatus = http.StatusOK
		currentTargets = freshnessTestTargets(false)
		currentRules = freshnessTestRules(false)
		if got := collect("gen-restored"); got != baseline {
			t.Fatalf("restored baseline FreshnessHint = %q, want %q", got, baseline)
		}
	})

	t.Run("mimir rule and tenant mutations", func(t *testing.T) {
		t.Parallel()

		ps := parityScopes()[1]
		currentRules := freshnessTestRules(false)
		mux := http.NewServeMux()
		mux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
			writeParityJSON(t, w, currentRules)
		})
		mux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, _ *http.Request) {
			writeParityJSON(t, w, map[string]any{"status": "success", "data": map[string]any{"alerts": []any{}}})
		})
		mux.HandleFunc("/api/v1/label/", func(w http.ResponseWriter, _ *http.Request) {
			writeParityJSON(t, w, map[string]any{"status": "success", "data": []string{}})
		})
		server := httptest.NewServer(mux)
		defer server.Close()

		collect := func(genID string, tenant string) string {
			scopeCopy := ps
			scopeCopy.tenantID = tenant
			claim := parityClaim(scopeCopy)
			claim.GenerationID = genID
			res := (Handler{}).Handle(context.Background(), Request{
				ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
				Claim:           claim,
				Contract:        Contract(),
				Config:          parityConfig(scopeCopy, server.URL),
			})
			if res.State != sdk.ResultComplete {
				t.Fatalf("mimir state = %q, want complete", res.State)
			}
			assertSHA256FreshnessHint(t, res.Generation.FreshnessHint)
			return res.Generation.FreshnessHint
		}

		baseline := collect("mimir-base", "tenant-acme")

		if got := collect("mimir-tenant", "tenant-other"); got == baseline {
			t.Fatalf("mimir tenant change kept identical FreshnessHint %q", got)
		}

		mutatedRules := freshnessTestRules(false)
		mutatedRules["data"].(map[string]any)["groups"].([]map[string]any)[0]["rules"].([]map[string]any)[0]["labels"] = map[string]any{
			"service": "api",
			"team":    "sre",
		}
		currentRules = mutatedRules
		if got := collect("mimir-labels", "tenant-acme"); got == baseline {
			t.Fatalf("mimir rule label-key change kept identical FreshnessHint %q", got)
		}
	})
}
