// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	observabilityv1 "github.com/eshu-hq/eshu-sdk/factschema/observability/v1"
)

// TestAnalyzePromQLExtractsMetricsAndStructuralLabels pins PromQL parsing:
// metric identifiers, __name__ matchers, simple regex alternations, modifier
// lists, numbers/durations, and recording rule colon names all resolve cleanly.
func TestAnalyzePromQLExtractsMetricsAndStructuralLabels(t *testing.T) {
	t.Parallel()

	if got := analyzePromQL("   "); got.Expression != "" || len(got.ReferencedMetrics) != 0 || got.Redacted {
		t.Fatalf("analyzePromQL(blank) = %+v, want zero", got)
	}

	cases := []struct {
		name        string
		expr        string
		wantMetrics []string
		wantLabels  []observabilityv1.LabelValueSet
		wantRedact  bool
	}{
		{
			name:        "aggregation with by modifier and alternation",
			expr:        `histogram_quantile(0.99, sum by (le, service, namespace) (rate(http_duration_bucket{service=~"api|gateway", namespace="prod", code=~"5.."}[5m]))) > 1e-2`,
			wantMetrics: []string{"http_duration_bucket"},
			wantLabels: []observabilityv1.LabelValueSet{
				{Name: "namespace", Values: []string{"prod"}},
				{Name: "service", Values: []string{"api", "gateway"}},
			},
		},
		{
			name:        "__name__ exact and regex alternation",
			expr:        `sum({__name__="http_requests_total", service="checkout"}) + sum({__name__=~"^metric_a|metric_b$", env='staging'})`,
			wantMetrics: []string{"http_requests_total", "metric_a", "metric_b"},
			wantLabels: []observabilityv1.LabelValueSet{
				{Name: "env", Values: []string{"staging"}},
				{Name: "service", Values: []string{"checkout"}},
			},
		},
		{
			name:        "binary vector matching with on and group_left",
			expr:        `job:http_errors:rate5m{service="billing"} / on (service) group_left (team) (job:http_requests:rate5m{service="billing"} offset 1h30m)`,
			wantMetrics: []string{"job:http_errors:rate5m", "job:http_requests:rate5m"},
			wantLabels: []observabilityv1.LabelValueSet{
				{Name: "service", Values: []string{"billing"}},
			},
		},
		{
			name:        "negative matchers and complex regex excluded from literal label values",
			expr:        `up{service!="legacy", service!~"old.*", cluster=~"prod-.*"} == 0`,
			wantMetrics: []string{"up"},
		},
		{
			name:        "backtick and escaped strings with trailing comment",
			expr:        "rate(orders_total{service=`shop`, team=\"core\\\"pay\"}[5m]) # internal comment\n",
			wantMetrics: []string{"orders_total"},
			wantLabels: []observabilityv1.LabelValueSet{
				{Name: "service", Values: []string{"shop"}},
				{Name: "team", Values: []string{`core"pay`}},
			},
			wantRedact: true,
		},
		{
			name:        "non-allowlisted matcher and sensitive standalone literal redacted",
			expr:        `label_replace(http_requests_total{service="api", user_email="alice@example.test", pod="pod-1"}, "dst", "Bearer secret-token-99", "job", "(.*)")`,
			wantMetrics: []string{"http_requests_total"},
			wantLabels: []observabilityv1.LabelValueSet{
				{Name: "service", Values: []string{"api"}},
			},
			wantRedact: true,
		},
		{
			name:        "subquery step and open-ended subquery do not extract colon metrics",
			expr:        `max_over_time(rate(http_requests_total{service="api"}[5m])[1h:1m]) + avg_over_time(up[30m:])`,
			wantMetrics: []string{"http_requests_total", "up"},
			wantLabels: []observabilityv1.LabelValueSet{
				{Name: "service", Values: []string{"api"}},
			},
		},
		{
			name:        "prometheus v3 UTF-8 quoted label names allow safe and redact unsafe",
			expr:        `sum({"__name__"="http_requests_total", "service"="checkout", "tenant_id"="acme-secret"})`,
			wantMetrics: []string{"http_requests_total"},
			wantLabels: []observabilityv1.LabelValueSet{
				{Name: "service", Values: []string{"checkout"}},
			},
			wantRedact: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := analyzePromQL(tc.expr)
			if !slices.Equal(got.ReferencedMetrics, tc.wantMetrics) {
				t.Errorf("ReferencedMetrics = %v, want %v", got.ReferencedMetrics, tc.wantMetrics)
			}
			if !reflect.DeepEqual(got.ReferencedLabels, tc.wantLabels) {
				t.Errorf("ReferencedLabels = %+v, want %+v", got.ReferencedLabels, tc.wantLabels)
			}
			if got.Redacted != tc.wantRedact {
				t.Errorf("Redacted = %v, want %v (expr=%q)", got.Redacted, tc.wantRedact, got.Expression)
			}
		})
	}
}

// TestAnalyzePromQLEdgeCasesAndTruncation pins unterminated quotes, nested
// modifier parens, invalid __name__ literals, and length capping.
func TestAnalyzePromQLEdgeCasesAndTruncation(t *testing.T) {
	t.Parallel()

	// Unterminated strings must not panic or loop.
	for _, raw := range []string{
		`up{service="unterminated`,
		"up{service=`unterminated",
		`up{service='unterminated`,
	} {
		got := analyzePromQL(raw)
		if !slices.Contains(got.ReferencedMetrics, "up") {
			t.Errorf("analyzePromQL(%q) metrics = %v, want up", raw, got.ReferencedMetrics)
		}
	}

	// Invalid __name__ identifier is not added to referenced metrics.
	badName := analyzePromQL(`{__name__="123-not-valid", __name__=~"bad-name|ok_metric"}`)
	if !slices.Equal(badName.ReferencedMetrics, []string{"ok_metric"}) {
		t.Errorf("bad __name__ metrics = %v, want [ok_metric]", badName.ReferencedMetrics)
	}

	// Nested parens inside modifier list and empty literal matcher.
	nested := analyzePromQL(`sum by ((service)) (up{service="", __name__="up"})`)
	if !slices.Equal(nested.ReferencedMetrics, []string{"up"}) {
		t.Errorf("nested modifier metrics = %v, want [up]", nested.ReferencedMetrics)
	}
	if len(nested.ReferencedLabels) != 0 {
		t.Errorf("empty matcher ReferencedLabels = %+v, want nil", nested.ReferencedLabels)
	}

	// Oversized PromQL caps at maxPromQLExpressionBytes and marks redacted.
	huge := "up + " + strings.Repeat("1 + ", maxPromQLExpressionBytes) + "1"
	capped := analyzePromQL(huge)
	if len(capped.Expression) > maxPromQLExpressionBytes {
		t.Errorf("len(Expression) = %d, want <= %d", len(capped.Expression), maxPromQLExpressionBytes)
	}
	if !capped.Redacted {
		t.Error("oversized PromQL Redacted = false, want true")
	}

	// Oversized PromQL with multi-byte UTF-8 rune straddling the byte limit stays valid UTF-8.
	multiByte := `up + "` + strings.Repeat("a", maxPromQLExpressionBytes-7) + `🔥"`
	cappedUTF8 := analyzePromQL(multiByte)
	if len(cappedUTF8.Expression) > maxPromQLExpressionBytes {
		t.Errorf("len(UTF8 Expression) = %d, want <= %d", len(cappedUTF8.Expression), maxPromQLExpressionBytes)
	}
	if !cappedUTF8.Redacted {
		t.Error("oversized UTF-8 PromQL Redacted = false, want true")
	}
	if !utf8.ValidString(cappedUTF8.Expression) {
		t.Errorf("oversized UTF-8 PromQL produced invalid UTF-8 at truncation boundary")
	}

	// UTF-8 quoted non-allowlisted matcher and missing-label matcher fail closed.
	for _, raw := range []string{
		`{"tenant_id"="acme-secret"}`,
		`{""="acme-secret"}`,
		`{="acme-secret"}`,
	} {
		got := analyzePromQL(raw)
		if !got.Redacted || strings.Contains(got.Expression, "acme-secret") {
			t.Errorf("analyzePromQL(%q) = {Expr:%q Redacted:%v}, want acme-secret redacted", raw, got.Expression, got.Redacted)
		}
	}

	// Helper boundary checks.
	if unquotePromQLString("x") != "x" {
		t.Error("unquotePromQLString(short) failed")
	}
	if isValidMetricIdentifier("") || isValidMetricIdentifier("1abc") || isValidMetricIdentifier("a-b") {
		t.Error("isValidMetricIdentifier accepted invalid metric names")
	}
	if got := buildLabelValueSets(map[string]map[string]struct{}{"service": {}}); got != nil {
		t.Errorf("buildLabelValueSets(empty bucket) = %+v, want nil", got)
	}
}
