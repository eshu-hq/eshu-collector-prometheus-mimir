// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// TestRedactionCanaryNeverLeaksCredentialsPIIOrNonAllowlistedData plants
// distinct canary secrets and PII across every collector input surface (bearer
// token, Mimir tenant, scrape URL userinfo/query/fragment, target lastError,
// non-allowlisted labels and annotations, PromQL non-allowlisted matchers and
// comments, summary secrets, alert generatorURL/value PII, label discovery
// secrets, and service-graph non-allowlisted labels) and proves that ZERO
// canaries appear anywhere in the serialized SDK Result.
func TestRedactionCanaryNeverLeaksCredentialsPIIOrNonAllowlistedData(t *testing.T) {
	t.Parallel()

	const (
		canaryBearerToken      = "CANARY-BEARER-TOKEN-9911"
		canaryTenantID         = "CANARY-TENANT-ORG-8822"
		canaryScrapeUser       = "CANARY-SCRAPE-USER"
		canaryScrapePass       = "CANARY-SCRAPE-PASS"
		canaryScrapeQuery      = "CANARY-SCRAPE-QUERY-SECRET"
		canaryScrapeFrag       = "CANARY-SCRAPE-FRAG"
		canaryTargetErr        = "CANARY-TARGET-LAST-ERROR"
		canaryTargetInstance   = "CANARY-INSTANCE-POD-IP"
		canaryTargetEmail      = "target-pii@canary.example.test"
		canaryPromQLPII        = "promql-pii@canary.example.test"
		canaryPromQLToken      = "CANARY-PROMQL-APIKEY-7733"
		canaryPromQLComment    = "CANARY-PROMQL-COMMENT-6644"
		canaryPromQLUTF8Val    = "CANARY-UTF8-TENANT-SECRET"
		canaryRuleLabelPII     = "rule-customer@canary.example.test"
		canaryRuleNote         = "CANARY-PRIVATE-RULE-NOTE"
		canaryRunbookPass      = "CANARY-RUNBOOK-PASS"
		canaryRunbookToken     = "CANARY-RUNBOOK-TOKEN"
		canaryRunbookEmail     = "canary-pii@example.test"
		canaryRunbookEmailPart = "canary-pii"
		canaryRunbookOrg       = "canary-org-secret"
		canarySummaryPass      = "CANARY-SUMMARY-PW-5511"
		canarySummarySK        = "sk-CANARYSUMMARYKEY4422"
		canarySummaryEmail     = "summary-pii@canary.example.test"
		canaryGenUser          = "CANARY-GEN-USER"
		canaryGenPass          = "CANARY-GEN-PASS"
		canaryGenExpr          = "CANARY-GEN-EXPR-QUERY"
		canaryAlertEmail       = "alert-pii@canary.example.test"
		canaryAlertNote        = "CANARY-ALERT-INTERNAL-NOTE"
		canaryAlertValPII      = "alert-value-pii@canary.example.test"
		canaryDiscoveryPII     = "disc-pii@canary.example.test"
		canaryEdgeExtraLabel   = "edge-pii@canary.example.test"
	)

	allCanaries := []string{
		canaryBearerToken, canaryTenantID,
		canaryScrapeUser, canaryScrapePass, canaryScrapeQuery, canaryScrapeFrag,
		canaryTargetErr, canaryTargetInstance, canaryTargetEmail,
		canaryPromQLPII, canaryPromQLToken, canaryPromQLComment, canaryPromQLUTF8Val,
		canaryRuleLabelPII, canaryRuleNote, canaryRunbookPass, canaryRunbookToken,
		canaryRunbookEmail, canaryRunbookEmailPart, canaryRunbookOrg,
		canarySummaryPass, canarySummarySK, canarySummaryEmail,
		canaryGenUser, canaryGenPass, canaryGenExpr,
		canaryAlertEmail, canaryAlertNote, canaryAlertValPII,
		canaryDiscoveryPII, canaryEdgeExtraLabel,
	}

	runCanary := func(t *testing.T, provider string) {
		t.Helper()
		mux := http.NewServeMux()
		mux.HandleFunc("/api/v1/targets", func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Authorization"); got != "Bearer "+canaryBearerToken {
				t.Errorf("Authorization header missing bearer token")
			}
			writeCoverageJSON(t, w, map[string]any{
				"status": "success",
				"data": map[string]any{
					"activeTargets": []map[string]any{
						{
							"discoveredLabels": map[string]any{"__address__": canaryTargetInstance},
							"labels": map[string]any{
								"job":        "checkout-api",
								"service":    "checkout",
								"instance":   canaryTargetInstance,
								"user_email": canaryTargetEmail,
							},
							"scrapePool": "payments/checkout",
							"scrapeUrl":  "https://" + canaryScrapeUser + ":" + canaryScrapePass + "@checkout.internal:9090/metrics?token=" + canaryScrapeQuery + "#" + canaryScrapeFrag,
							"health":     "down",
							"lastScrape": "2026-10-01T11:55:00Z",
							"lastError":  canaryTargetErr,
						},
					},
				},
			})
		})
		mux.HandleFunc("/api/v1/label/", func(w http.ResponseWriter, _ *http.Request) {
			writeCoverageJSON(t, w, map[string]any{
				"status": "success",
				"data":   []string{"checkout", canaryDiscoveryPII},
			})
		})
		mux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
			writeCoverageJSON(t, w, map[string]any{
				"status": "success",
				"data": map[string]any{
					"groups": []map[string]any{
						{
							"name": "canary.rules",
							"file": "rules/canary.yaml",
							"rules": []map[string]any{
								{
									"name":           "CanaryRule",
									"type":           "alerting",
									"state":          "firing",
									"health":         "ok",
									"duration":       60,
									"query":          `rate(http_requests_total{service="checkout", user_email="` + canaryPromQLPII + `", api_key="` + canaryPromQLToken + `", "tenant_id"="` + canaryPromQLUTF8Val + `"}[5m]) # ` + canaryPromQLComment,
									"lastEvaluation": "2026-10-01T11:55:00Z",
									"labels": map[string]any{
										"severity":       "critical",
										"service":        "checkout",
										"customer_email": canaryRuleLabelPII,
									},
									"annotations": map[string]any{
										"summary":       "Alert password=" + canarySummaryPass + " key " + canarySummarySK + " contact " + canarySummaryEmail,
										"runbook_url":   "https://rbuser:" + canaryRunbookPass + "@runbooks.example.test/checkout?token=" + canaryRunbookToken + "&email=" + canaryRunbookEmail + "&org_secret=" + canaryRunbookOrg + "#top",
										"private_notes": canaryRuleNote,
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
								"alertname":  "CanaryRule",
								"severity":   "critical",
								"service":    "checkout",
								"instance":   canaryTargetInstance,
								"user_email": canaryAlertEmail,
							},
							"annotations": map[string]any{
								"summary":       "Firing alert password=" + canarySummaryPass,
								"runbook_url":   "https://rbuser:" + canaryRunbookPass + "@runbooks.example.test/checkout?token=" + canaryRunbookToken + "&email=" + canaryRunbookEmail + "&org_secret=" + canaryRunbookOrg,
								"internal_note": canaryAlertNote,
							},
							"state":        "firing",
							"activeAt":     "2026-10-01T11:50:00Z",
							"value":        canaryAlertValPII,
							"generatorURL": "https://" + canaryGenUser + ":" + canaryGenPass + "@prom.example.test/graph?g0.expr=" + canaryGenExpr + "#hash",
						},
					},
				},
			})
		})
		mux.HandleFunc("/api/v1/query", func(w http.ResponseWriter, _ *http.Request) {
			writeCoverageJSON(t, w, map[string]any{
				"status": "success",
				"data": map[string]any{
					"resultType": "vector",
					"result": []map[string]any{
						{
							"metric": map[string]any{
								"client":     "frontend",
								"server":     "checkout",
								"user_email": canaryEdgeExtraLabel,
							},
							"value": []any{1727784000, "2.5"},
						},
					},
				},
			})
		})
		server := httptest.NewServer(mux)
		defer server.Close()

		ps := parityScopes()[0]
		claim := parityClaim(ps)
		cfg := map[string]any{
			"targets": []any{
				map[string]any{
					"provider":              provider,
					"scope_id":              claim.Scope.ID,
					"instance_id":           "canary-inst",
					"base_url":              server.URL,
					"token_env":             "CANARY_TOKEN",
					"tenant_id_env":         "CANARY_TENANT",
					"collect_service_graph": true,
					"enabled":               true,
				},
			},
		}
		handler := Handler{
			Now: func() time.Time { return time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC) },
			Getenv: func(k string) string {
				switch k {
				case "CANARY_TOKEN":
					return canaryBearerToken
				case "CANARY_TENANT":
					return canaryTenantID
				default:
					return ""
				}
			},
		}
		result := handler.Handle(context.Background(), Request{
			ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
			Claim:           claim,
			Contract:        Contract(),
			Config:          cfg,
		})
		if result.State != sdk.ResultComplete {
			t.Fatalf("%s state = %q, want complete", provider, result.State)
		}
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatalf("marshal result: %v", err)
		}
		blob := strings.ToLower(string(raw))
		for _, canary := range allCanaries {
			if strings.Contains(blob, strings.ToLower(canary)) {
				t.Errorf("%s result leaked canary %q", provider, canary)
			}
		}
	}

	t.Run("prometheus", func(t *testing.T) {
		t.Parallel()
		runCanary(t, ProviderPrometheus)
	})
	t.Run("mimir", func(t *testing.T) {
		t.Parallel()
		runCanary(t, ProviderMimir)
	})
}

// TestRedactionHelpersEdgeCases pins direct boundary behavior on URL
// sanitization, free-text redaction/truncation, label/annotation filters,
// and label-map fingerprinting.
func TestRedactionHelpersEdgeCases(t *testing.T) {
	t.Parallel()

	if got := sanitizeStrictURL(""); got != "" {
		t.Errorf("sanitizeStrictURL(blank) = %q, want empty", got)
	}
	if got := sanitizeStrictURL("/relative/path"); got != "" {
		t.Errorf("sanitizeStrictURL(relative) = %q, want empty", got)
	}
	if got := sanitizeStrictURL("https://u:p@host:9090/metrics?a=1&token=2#frag"); got != "https://host:9090/metrics" {
		t.Errorf("sanitizeStrictURL() = %q, want scheme://host/path only", got)
	}

	if got, changed := sanitizeFreeText("   ", 10); got != "" || changed {
		t.Errorf("sanitizeFreeText(blank) = %q, %v; want empty, false", got, changed)
	}
	truncated, changed := sanitizeFreeText("abcdefghij", 5)
	if truncated != "abcde" || !changed {
		t.Errorf("sanitizeFreeText(truncate) = %q, %v; want abcde, true", truncated, changed)
	}
	cleaned, changed := sanitizeFreeText("visit https://u:p@host.test/p Bearer abcdef1234", 512)
	if !changed || strings.Contains(cleaned, "u:p@") || strings.Contains(cleaned, "abcdef1234") {
		t.Errorf("sanitizeFreeText(creds) = %q, %v; want credentials stripped", cleaned, changed)
	}

	if got := rawMapString(nil, "k"); got != "" {
		t.Errorf("rawMapString(nil) = %q, want empty", got)
	}
	if got := rawMapString(map[string]any{"n": 42, "nil": nil}, "n"); got != "42" {
		t.Errorf("rawMapString(int) = %q, want 42", got)
	}
	if got := rawMapString(map[string]any{"nil": nil}, "nil"); got != "" {
		t.Errorf("rawMapString(nil value) = %q, want empty", got)
	}

	if labels, redacted := filterAllowlistedLabels(map[string]any{"": "v", "service": "  ", "drop": "x"}, isAllowedRuleLabel); labels != nil || !redacted {
		t.Errorf("filterAllowlistedLabels(only dropped) = %v, %v; want nil, true", labels, redacted)
	}
	if anns, redacted := filterAllowlistedAnnotations(map[string]any{"": "v", "summary": "  ", "drop": "x"}); anns != nil || !redacted {
		t.Errorf("filterAllowlistedAnnotations(only dropped) = %v, %v; want nil, true", anns, redacted)
	}
	if anns, redacted := filterAllowlistedAnnotations(map[string]any{
		"runbook_url": "https://runbooks.example.test/checkout?email=canary-pii@example.test&org_secret=canary-org-secret#sec",
	}); !redacted || anns["runbook_url"] != "https://runbooks.example.test/checkout" {
		t.Errorf("filterAllowlistedAnnotations(runbook_url query) = %v, %v; want strict sanitized URL and redacted=true", anns, redacted)
	}
	if got := fingerprintLabelMap(nil); got != "" {
		t.Errorf("fingerprintLabelMap(nil) = %q, want empty", got)
	}
	if got := fingerprintLabelMap(map[string]any{"   ": "v"}); got != "" {
		t.Errorf("fingerprintLabelMap(blank keys) = %q, want empty", got)
	}
}
