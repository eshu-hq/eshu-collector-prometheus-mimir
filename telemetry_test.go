// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
	"github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func newTestTelemetryHarness(t *testing.T) (*Telemetry, *sdkmetric.ManualReader, *sdktrace.TracerProvider, *tracetest.SpanRecorder) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	tel, err := NewTelemetry(mp.Meter("test-collector"), tp.Tracer("test-collector"))
	if err != nil {
		t.Fatalf("NewTelemetry() error = %v", err)
	}
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		_ = mp.Shutdown(context.Background())
	})
	return tel, reader, tp, recorder
}

func collectTestTelemetry(t *testing.T, reader *sdkmetric.ManualReader) *sdk.Telemetry {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("reader.Collect() error = %v", err)
	}
	snap, err := sdkotel.ConvertResourceMetrics(rm)
	if err != nil {
		t.Fatalf("ConvertResourceMetrics() error = %v", err)
	}
	return snap
}

// TestTelemetryMetricNamesAlignWithManifestPrefix proves every registered
// metric constant uses the exact prefix declared in manifest.yaml.
func TestTelemetryMetricNamesAlignWithManifestPrefix(t *testing.T) {
	t.Parallel()

	manifest := loadManifest(t)
	names := MetricNames()
	if len(names) != 7 {
		t.Fatalf("MetricNames() count = %d, want 7", len(names))
	}
	for _, name := range names {
		if !strings.HasPrefix(name, manifest.Spec.Telemetry.MetricsPrefix) {
			t.Errorf("metric %q lacks manifest prefix %q", name, manifest.Spec.Telemetry.MetricsPrefix)
		}
	}
}

// TestTelemetryRecordsAllSevenMetricsAndBothSpansEndToEnd exercises a real
// Prometheus claim that produces retries, rate-limits, stale observations,
// metadata + tenant redactions, emitted facts, and provider requests, proving
// all seven eshu_dp_prometheus_mimir_* metrics and both spans are recorded
// with explicit second-denominated histogram buckets and trace-correlated logs.
func TestTelemetryRecordsAllSevenMetricsAndBothSpansEndToEnd(t *testing.T) {
	t.Parallel()

	var targetCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/targets":
			if targetCalls.Add(1) == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			writeCoverageJSON(t, w, map[string]any{
				"status": "success",
				"data": map[string]any{
					"activeTargets": []map[string]any{
						{
							"discoveredLabels": map[string]any{"__address__": "10.0.0.1:9100"},
							"labels":           map[string]any{"job": "api", "service": "checkout", "user_email": "pii@example.test"},
							"scrapePool":       "api",
							"scrapeUrl":        "http://u:p@10.0.0.1:9100/metrics?token=secret",
							"health":           "up",
							"lastScrape":       "2026-09-01T00:00:00Z",
						},
					},
				},
			})
		case "/api/v1/rules":
			writeCoverageJSON(t, w, map[string]any{
				"status": "success",
				"data": map[string]any{
					"groups": []map[string]any{
						{
							"name": "svc.rules",
							"file": "rules/svc.yaml",
							"rules": []map[string]any{
								{
									"name":           "HighErrors",
									"type":           "alerting",
									"health":         "ok",
									"query":          `rate(http_requests_total{service="checkout"}[5m]) > 0`,
									"lastEvaluation": "2026-10-01T11:55:00Z",
								},
							},
						},
					},
				},
			})
		case "/api/v1/alerts":
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	tel, reader, tp, recorder := newTestTelemetryHarness(t)
	var logBuf bytes.Buffer
	boot, err := telemetrycontract.NewBootstrap("eshu-collector-prometheus-mimir")
	if err != nil {
		t.Fatalf("NewBootstrap() error = %v", err)
	}
	logger := telemetrycontract.NewLoggerWithWriter(boot, "collector", "collector", &logBuf)

	ps := parityScopes()[0]
	claim := parityClaim(ps)
	cfg := map[string]any{
		"targets": []any{
			map[string]any{
				"provider":       ProviderPrometheus,
				"scope_id":       claim.Scope.ID,
				"instance_id":    "prom-telemetry-1",
				"base_url":       server.URL,
				"tenant_id":      "tenant-secret-1",
				"stale_after":    "1h",
				"resource_limit": 50,
				"enabled":        true,
			},
		},
	}

	handler := Handler{
		Now:       func() time.Time { return time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC) },
		Telemetry: tel,
		Logger:    logger,
	}
	result := handler.Handle(context.Background(), Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           claim,
		Contract:        Contract(),
		Config:          cfg,
	})
	if result.State != sdk.ResultPartial {
		t.Fatalf("result.State = %q, want partial", result.State)
	}
	if err := tp.Shutdown(context.Background()); err != nil {
		t.Fatalf("tp.Shutdown() error = %v", err)
	}

	snap := collectTestTelemetry(t, reader)
	if snap == nil {
		t.Fatal("ConvertResourceMetrics() = nil, want populated telemetry")
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("telemetry.Validate() error = %v", err)
	}

	counterNames := map[string]float64{}
	redactionReasons := map[string]float64{}
	requestClasses := map[string]float64{}
	for _, c := range snap.Counters {
		counterNames[c.Name] += c.Value
		if c.Name == MetricRedactions {
			redactionReasons[c.Labels[LabelReason]] += c.Value
		}
		if c.Name == MetricProviderRequests {
			requestClasses[c.Labels[LabelStatusClass]] += c.Value
		}
	}
	for _, wantCounter := range []string{
		MetricProviderRequests,
		MetricFactsEmitted,
		MetricRateLimited,
		MetricRetries,
		MetricRedactions,
		MetricStale,
	} {
		if counterNames[wantCounter] <= 0 {
			t.Errorf("counter %q total = %v, want > 0", wantCounter, counterNames[wantCounter])
		}
	}
	if redactionReasons[RedactionReasonMetadata] <= 0 || redactionReasons[RedactionReasonTenant] <= 0 {
		t.Errorf("redaction reasons = %v, want both metadata_redacted and tenant", redactionReasons)
	}
	if requestClasses[StatusClassOK] < 2 || requestClasses[StatusClassPermissionHidden] != 1 {
		t.Errorf("provider request status classes = %v, want ok>=2 and permission_hidden=1", requestClasses)
	}

	if len(snap.Histograms) == 0 {
		t.Fatal("histograms empty, want fetch duration histogram")
	}
	foundDuration := false
	for _, h := range snap.Histograms {
		if h.Name != MetricFetchDuration {
			continue
		}
		foundDuration = true
		if h.Unit != "s" {
			t.Errorf("histogram unit = %q, want s", h.Unit)
		}
		if !reflect.DeepEqual(h.Bounds, FetchDurationBuckets()) {
			t.Errorf("histogram bounds = %v, want explicit second buckets %v", h.Bounds, FetchDurationBuckets())
		}
		if h.Count == 0 {
			t.Errorf("histogram count = 0, want > 0")
		}
	}
	if !foundDuration {
		t.Fatalf("missing histogram %q in %+v", MetricFetchDuration, snap.Histograms)
	}

	ended := recorder.Ended()
	var observeSpan sdktrace.ReadOnlySpan
	fetchSpans := 0
	for _, sp := range ended {
		switch sp.Name() {
		case SpanObserve:
			observeSpan = sp
		case SpanFetch:
			fetchSpans++
		}
	}
	if observeSpan == nil {
		t.Fatalf("missing %s span in %d ended spans", SpanObserve, len(ended))
	}
	if observeSpan.Status().Code != codes.Ok {
		t.Errorf("observe span status = %v, want Ok", observeSpan.Status().Code)
	}
	if fetchSpans != 3 {
		t.Errorf("fetch span count = %d, want 3 (targets, rules, alerts)", fetchSpans)
	}
	for _, sp := range ended {
		if sp.Name() == SpanFetch && sp.Parent().SpanID() != observeSpan.SpanContext().SpanID() {
			t.Errorf("fetch span parent %s != observe span %s", sp.Parent().SpanID(), observeSpan.SpanContext().SpanID())
		}
	}

	var logRecord map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &logRecord); err != nil {
		t.Fatalf("unmarshal stderr log JSON: %v (raw=%q)", err, logBuf.String())
	}
	if logRecord["trace_id"] != observeSpan.SpanContext().TraceID().String() {
		t.Errorf("log trace_id = %v, want %s", logRecord["trace_id"], observeSpan.SpanContext().TraceID())
	}
	if logRecord["span_id"] != observeSpan.SpanContext().SpanID().String() {
		t.Errorf("log span_id = %v, want %s", logRecord["span_id"], observeSpan.SpanContext().SpanID())
	}
	if logRecord[LabelReason] != ReasonClaimPartial {
		t.Errorf("log reason = %v, want %q", logRecord[LabelReason], ReasonClaimPartial)
	}
}

// TestTelemetrySpansSetCodesErrorOnFailurePaths proves observe and fetch spans
// both mark codes.Error with bounded failure classes across transport errors,
// API errors, canceled contexts, and claim/config/grant rejections.
func TestTelemetrySpansSetCodesErrorOnFailurePaths(t *testing.T) {
	t.Parallel()

	t.Run("provider API bad_data", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeCoverageJSON(t, w, map[string]any{"status": "error", "errorType": "bad_data", "error": "secret query"})
		}))
		defer server.Close()

		tel, _, tp, recorder := newTestTelemetryHarness(t)
		var logBuf bytes.Buffer
		boot, _ := telemetrycontract.NewBootstrap("eshu-collector-prometheus-mimir")
		logger := telemetrycontract.NewLoggerWithWriter(boot, "collector", "collector", &logBuf)
		ps := parityScopes()[0]
		handler := Handler{Telemetry: tel, Logger: logger}
		result := handler.Handle(context.Background(), Request{
			ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
			Claim:           parityClaim(ps),
			Contract:        Contract(),
			Config:          parityConfig(ps, server.URL),
		})
		if result.State != sdk.ResultTerminal {
			t.Fatalf("state = %q, want terminal", result.State)
		}
		_ = tp.Shutdown(context.Background())

		var sawObserveErr, sawFetchErr bool
		for _, sp := range recorder.Ended() {
			if sp.Status().Code != codes.Error || sp.Status().Description != FailureTerminal {
				t.Errorf("span %s status = (%v, %q), want (Error, %q)", sp.Name(), sp.Status().Code, sp.Status().Description, FailureTerminal)
			}
			if sp.Name() == SpanObserve {
				sawObserveErr = true
			}
			if sp.Name() == SpanFetch {
				sawFetchErr = true
			}
		}
		if !sawObserveErr || !sawFetchErr {
			t.Fatalf("sawObserveErr=%v sawFetchErr=%v, want both true", sawObserveErr, sawFetchErr)
		}
		if strings.Contains(logBuf.String(), "secret query") {
			t.Fatalf("stderr log leaked provider error text: %s", logBuf.String())
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		tel, _, tp, recorder := newTestTelemetryHarness(t)
		ps := parityScopes()[0]
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		handler := Handler{Telemetry: tel}
		result := handler.Handle(ctx, Request{
			ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
			Claim:           parityClaim(ps),
			Contract:        Contract(),
			Config:          parityConfig(ps, server.URL),
		})
		if result.State != sdk.ResultRetryable {
			t.Fatalf("state = %q, want retryable", result.State)
		}
		_ = tp.Shutdown(context.Background())

		for _, sp := range recorder.Ended() {
			if sp.Status().Code != codes.Error || sp.Status().Description != StatusClassCanceled {
				t.Errorf("span %s status = (%v, %q), want (Error, %q)", sp.Name(), sp.Status().Code, sp.Status().Description, StatusClassCanceled)
			}
		}
	})

	t.Run("config and grant errors", func(t *testing.T) {
		t.Parallel()
		tel, _, tp, recorder := newTestTelemetryHarness(t)
		ps := parityScopes()[0]
		claim := parityClaim(ps)
		badKind := claim
		badKind.CollectorKind = "loki"
		handler := Handler{Telemetry: tel, Authorizer: FailClosedAuthorizer{}}
		_ = handler.Handle(context.Background(), Request{Claim: badKind})
		_ = handler.Handle(context.Background(), Request{Claim: claim, Config: map[string]any{"targets": []any{}}})
		_ = handler.Handle(context.Background(), Request{Claim: claim, Config: parityConfig(ps, "http://127.0.0.1:1")})
		_ = tp.Shutdown(context.Background())

		gotDescriptions := map[string]bool{}
		for _, sp := range recorder.Ended() {
			if sp.Status().Code == codes.Error {
				gotDescriptions[sp.Status().Description] = true
			}
		}
		for _, want := range []string{FailureCollectorKind, FailureInvalidConfig, FailureGrantDenied} {
			if !gotDescriptions[want] {
				t.Errorf("missing error span description %q in %v", want, gotDescriptions)
			}
		}
	})
}
