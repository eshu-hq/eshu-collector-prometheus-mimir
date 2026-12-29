// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	collector "github.com/eshu-hq/eshu-collector-prometheus-mimir"
)

const (
	testTraceID     = "4bf92f3577b34da6a3ce929d0e0e4736"
	testParentSpan  = "00f067aa0ba902b7"
	testTraceparent = "00-" + testTraceID + "-" + testParentSpan + "-01"
	testTracestate  = "eshu=collector"
)

func smokeRequestWithTrace(t *testing.T, claim sdk.Claim, config map[string]any, tc *sdk.TraceContext) []byte {
	t.Helper()
	raw, err := json.Marshal(collector.Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           claim,
		Contract:        collector.Contract(),
		Config:          config,
		TraceContext:    tc,
	})
	if err != nil {
		t.Fatalf("json.Marshal(request) error = %v", err)
	}
	return raw
}

func decodeStderrJSONLines(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("stderr line is not canonical JSON: %v (line=%q)", err, line)
		}
		lines = append(lines, rec)
	}
	return lines
}

// TestRunClaimRelaysTelemetryAndPropagatesW3CTraceContext proves BootstrapCollector
// wires W3C trace context (both req.TraceContext and TRACEPARENT/TRACESTATE env
// fallback), relays live eshu_dp_prometheus_mimir_* metrics in Result.Telemetry
// with explicit second-denominated histogram buckets, brackets real observe and
// fetch spans parented to the host span, and writes pure JSON to stdout plus
// canonical trace-correlated JSON logs to stderr.
func TestRunClaimRelaysTelemetryAndPropagatesW3CTraceContext(t *testing.T) {
	t.Run("req.TraceContext", func(t *testing.T) {
		t.Parallel()
		server := stubPrometheus(t)
		recorder := tracetest.NewSpanRecorder()
		var stdout, stderr bytes.Buffer

		reqBytes := smokeRequestWithTrace(t, smokeClaim(), smokeConfig(server.URL), &sdk.TraceContext{
			Traceparent: testTraceparent,
			Tracestate:  testTracestate,
		})
		opts := claimOptions{
			maxResultBytes:         collector.MaxResultBytes,
			disableGlobalProviders: true,
			onRuntime: func(rt *sdkotel.CollectorRuntime) {
				rt.TracerProvider.RegisterSpanProcessor(recorder)
			},
		}
		if err := runClaimWithOptions(context.Background(), []string{"--sdk-stdio"}, bytes.NewReader(reqBytes), &stdout, &stderr, noEnv, fixedNow, opts); err != nil {
			t.Fatalf("runClaimWithOptions() error = %v, stderr = %s", err, stderr.String())
		}

		dec := json.NewDecoder(&stdout)
		dec.DisallowUnknownFields()
		var result sdk.Result
		if err := dec.Decode(&result); err != nil {
			t.Fatalf("decode stdout Result: %v", err)
		}
		var trailing any
		if err := dec.Decode(&trailing); err == nil {
			t.Fatalf("stdout contained trailing JSON value %v", trailing)
		}
		validator := sdk.NewValidator(collector.Contract())
		if _, err := validator.ValidateResult(result); err != nil {
			t.Fatalf("ValidateResult() error = %v", err)
		}
		if result.Telemetry == nil {
			t.Fatal("result.Telemetry = nil, want live metrics snapshot")
		}
		if len(result.Telemetry.Counters) == 0 || len(result.Telemetry.Histograms) == 0 {
			t.Fatalf("result.Telemetry = %+v, want counters and histograms", result.Telemetry)
		}
		for _, h := range result.Telemetry.Histograms {
			if h.Name == collector.MetricFetchDuration && !reflect.DeepEqual(h.Bounds, collector.FetchDurationBuckets()) {
				t.Fatalf("histogram bounds = %v, want %v", h.Bounds, collector.FetchDurationBuckets())
			}
		}

		ended := recorder.Ended()
		var observeSpan sdktrace.ReadOnlySpan
		fetchCount := 0
		for _, sp := range ended {
			if sp.SpanContext().TraceID().String() != testTraceID {
				t.Errorf("span %s trace_id = %s, want %s", sp.Name(), sp.SpanContext().TraceID(), testTraceID)
			}
			switch sp.Name() {
			case collector.SpanObserve:
				observeSpan = sp
				if sp.Parent().SpanID().String() != testParentSpan {
					t.Errorf("observe parent span_id = %s, want %s", sp.Parent().SpanID(), testParentSpan)
				}
			case collector.SpanFetch:
				fetchCount++
			}
		}
		if observeSpan == nil || fetchCount < 2 {
			t.Fatalf("ended spans: observe=%v fetchCount=%d, want observe + >=2 fetches", observeSpan != nil, fetchCount)
		}

		lines := decodeStderrJSONLines(t, stderr.Bytes())
		if len(lines) == 0 {
			t.Fatal("stderr had no canonical JSON log lines")
		}
		foundCorrelated := false
		for _, rec := range lines {
			if rec["service_name"] != collectorServiceName {
				t.Errorf("stderr service_name = %v, want %q", rec["service_name"], collectorServiceName)
			}
			if rec["trace_id"] == testTraceID && rec["span_id"] == observeSpan.SpanContext().SpanID().String() {
				foundCorrelated = true
			}
		}
		if !foundCorrelated {
			t.Fatalf("stderr logs lacked trace-correlated observe record: %s", stderr.String())
		}
	})

	t.Run("TRACEPARENT env fallback", func(t *testing.T) {
		t.Setenv("TRACEPARENT", testTraceparent)
		t.Setenv("TRACESTATE", testTracestate)

		server := stubPrometheus(t)
		recorder := tracetest.NewSpanRecorder()
		var stdout, stderr bytes.Buffer

		reqBytes := smokeRequestWithTrace(t, smokeClaim(), smokeConfig(server.URL), nil)
		opts := claimOptions{
			maxResultBytes:         collector.MaxResultBytes,
			disableGlobalProviders: true,
			onRuntime: func(rt *sdkotel.CollectorRuntime) {
				rt.TracerProvider.RegisterSpanProcessor(recorder)
			},
		}
		if err := runClaimWithOptions(context.Background(), nil, bytes.NewReader(reqBytes), &stdout, &stderr, noEnv, fixedNow, opts); err != nil {
			t.Fatalf("runClaimWithOptions() error = %v", err)
		}
		var sawTrace bool
		for _, sp := range recorder.Ended() {
			if sp.Name() == collector.SpanObserve && sp.SpanContext().TraceID().String() == testTraceID && sp.Parent().SpanID().String() == testParentSpan {
				sawTrace = true
			}
		}
		if !sawTrace {
			t.Fatalf("TRACEPARENT env fallback did not parent observe span to %s", testTraceparent)
		}
	})

	t.Run("getenv TRACEPARENT fallback", func(t *testing.T) {
		t.Parallel()
		server := stubPrometheus(t)
		recorder := tracetest.NewSpanRecorder()
		var stdout, stderr bytes.Buffer

		reqBytes := smokeRequestWithTrace(t, smokeClaim(), smokeConfig(server.URL), nil)
		getenv := func(k string) string {
			switch k {
			case "TRACEPARENT":
				return testTraceparent
			case "TRACESTATE":
				return testTracestate
			default:
				return ""
			}
		}
		opts := claimOptions{
			maxResultBytes:         collector.MaxResultBytes,
			disableGlobalProviders: true,
			onRuntime: func(rt *sdkotel.CollectorRuntime) {
				rt.TracerProvider.RegisterSpanProcessor(recorder)
			},
		}
		if err := runClaimWithOptions(context.Background(), nil, bytes.NewReader(reqBytes), &stdout, &stderr, getenv, fixedNow, opts); err != nil {
			t.Fatalf("runClaimWithOptions() error = %v", err)
		}
		var sawTrace bool
		for _, sp := range recorder.Ended() {
			if sp.Name() == collector.SpanObserve && sp.SpanContext().TraceID().String() == testTraceID {
				sawTrace = true
			}
		}
		if !sawTrace {
			t.Fatalf("getenv TRACEPARENT fallback did not parent observe span")
		}
	})
}

// TestRunClaimPostTelemetryByteCapDropsTelemetryAndPreservesFacts verifies Trap 1:
// when attaching Result.Telemetry pushes encoded JSON over MaxResultBytes,
// Result.Telemetry is dropped with a bounded canonical stderr WARN so all facts
// survive intact. When facts alone exceed the cap, the command fails closed.
func TestRunClaimPostTelemetryByteCapDropsTelemetryAndPreservesFacts(t *testing.T) {
	t.Parallel()

	server := stubPrometheus(t)
	reqBytes := smokeRequestWithTrace(t, smokeClaim(), smokeConfig(server.URL), &sdk.TraceContext{
		Traceparent: testTraceparent,
	})

	var fullOut, fullErr bytes.Buffer
	if err := runClaimWithOptions(context.Background(), nil, bytes.NewReader(reqBytes), &fullOut, &fullErr, noEnv, fixedNow, claimOptions{
		maxResultBytes:         collector.MaxResultBytes,
		disableGlobalProviders: true,
	}); err != nil {
		t.Fatalf("baseline runClaimWithOptions() error = %v", err)
	}
	var baseline sdk.Result
	if err := json.Unmarshal(fullOut.Bytes(), &baseline); err != nil {
		t.Fatalf("unmarshal baseline: %v", err)
	}
	if baseline.Telemetry == nil || len(baseline.Facts) == 0 {
		t.Fatalf("baseline missing telemetry or facts: telemetry=%v facts=%d", baseline.Telemetry != nil, len(baseline.Facts))
	}
	withTelemetrySize := fullOut.Len()
	baselineNoTel := baseline
	baselineNoTel.Telemetry = nil
	noTelBytes, err := json.Marshal(baselineNoTel)
	if err != nil {
		t.Fatalf("marshal baseline without telemetry: %v", err)
	}
	withoutTelemetrySize := len(noTelBytes) + 1
	if withTelemetrySize <= withoutTelemetrySize {
		t.Fatalf("expected telemetry to increase size: with=%d without=%d", withTelemetrySize, withoutTelemetrySize)
	}

	var cappedOut, cappedErr bytes.Buffer
	if err := runClaimWithOptions(context.Background(), nil, bytes.NewReader(reqBytes), &cappedOut, &cappedErr, noEnv, fixedNow, claimOptions{
		maxResultBytes:         withoutTelemetrySize,
		disableGlobalProviders: true,
	}); err != nil {
		t.Fatalf("capped runClaimWithOptions() error = %v, stderr = %s", err, cappedErr.String())
	}
	var capped sdk.Result
	if err := json.Unmarshal(cappedOut.Bytes(), &capped); err != nil {
		t.Fatalf("unmarshal capped result: %v", err)
	}
	if capped.Telemetry != nil {
		t.Fatalf("capped result.Telemetry = %+v, want nil after byte-cap drop", capped.Telemetry)
	}
	if len(capped.Facts) != len(baseline.Facts) {
		t.Fatalf("capped facts = %d, want all %d facts preserved", len(capped.Facts), len(baseline.Facts))
	}

	lines := decodeStderrJSONLines(t, cappedErr.Bytes())
	var sawDropWarn bool
	for _, rec := range lines {
		if rec["severity_text"] == "WARN" && rec[collector.LabelReason] == collector.ReasonTelemetryDroppedByteCap {
			sawDropWarn = true
			if rec["trace_id"] != testTraceID {
				t.Errorf("drop warning trace_id = %v, want %s", rec["trace_id"], testTraceID)
			}
		}
	}
	if !sawDropWarn {
		t.Fatalf("stderr lacked bounded WARN for telemetry byte-cap drop: %s", cappedErr.String())
	}

	var tooSmallOut, tooSmallErr bytes.Buffer
	err = runClaimWithOptions(context.Background(), nil, bytes.NewReader(reqBytes), &tooSmallOut, &tooSmallErr, noEnv, fixedNow, claimOptions{
		maxResultBytes:         withoutTelemetrySize - 1,
		disableGlobalProviders: true,
	})
	if err == nil {
		t.Fatal("too-small byte cap succeeded, want error")
	}
	if tooSmallOut.Len() != 0 {
		t.Fatalf("too-small stdout wrote %d bytes, want 0", tooSmallOut.Len())
	}
	errLines := decodeStderrJSONLines(t, tooSmallErr.Bytes())
	var sawCapError bool
	for _, rec := range errLines {
		if rec["severity_text"] == "ERROR" && rec[collector.LabelReason] == collector.ReasonResultByteCapExceeded {
			sawCapError = true
		}
	}
	if !sawCapError {
		t.Fatalf("stderr lacked bounded ERROR for result byte-cap exceeded: %s", tooSmallErr.String())
	}
}

// TestRunClaimCancelSafeCollectAndShutdown verifies Trap 2: when ctx is
// canceled mid-claim, CollectTelemetry and Shutdown still run under
// context.WithoutCancel(ctx) so pre-cancel metrics relay in Result.Telemetry,
// spans flush cleanly, and error logging never echoes raw error text.
func TestRunClaimCancelSafeCollectAndShutdown(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/targets":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","data":{"activeTargets":[]}}`))
		case "/api/v1/rules":
			cancel()
			<-r.Context().Done()
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	recorder := tracetest.NewSpanRecorder()
	var stdout, stderr bytes.Buffer
	reqBytes := smokeRequestWithTrace(t, smokeClaim(), smokeConfig(server.URL), &sdk.TraceContext{
		Traceparent: testTraceparent,
	})
	opts := claimOptions{
		maxResultBytes:         collector.MaxResultBytes,
		disableGlobalProviders: true,
		onRuntime: func(rt *sdkotel.CollectorRuntime) {
			rt.TracerProvider.RegisterSpanProcessor(recorder)
		},
	}
	if err := runClaimWithOptions(ctx, nil, bytes.NewReader(reqBytes), &stdout, &stderr, noEnv, fixedNow, opts); err != nil {
		t.Fatalf("runClaimWithOptions(canceled mid-claim) error = %v, stderr = %s", err, stderr.String())
	}
	var result sdk.Result
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("unmarshal canceled result: %v", err)
	}
	if result.State != sdk.ResultRetryable {
		t.Fatalf("result.State = %q, want retryable", result.State)
	}
	if result.Telemetry == nil || len(result.Telemetry.Counters) == 0 {
		t.Fatalf("result.Telemetry = %+v, want cancel-safe collected metrics", result.Telemetry)
	}
	var sawObserveErr, sawFetch bool
	for _, sp := range recorder.Ended() {
		if sp.Name() == collector.SpanObserve && sp.Status().Code == codes.Error {
			sawObserveErr = true
		}
		if sp.Name() == collector.SpanFetch {
			sawFetch = true
		}
	}
	if !sawObserveErr || !sawFetch {
		t.Fatalf("post-shutdown spans under canceled ctx: observeErr=%v fetch=%v, want both true", sawObserveErr, sawFetch)
	}

	var warnBuf bytes.Buffer
	logger := newCanonicalLogger(&warnBuf)
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	const secretCanary = "CANARY-SHUTDOWN-SECRET-3311"
	got := finalizeTelemetry(
		canceledCtx,
		logger,
		func(c context.Context) (*sdk.Telemetry, error) {
			if c.Err() != nil {
				t.Errorf("collectFn received canceled ctx: %v", c.Err())
			}
			return nil, errors.New("collect failed: " + secretCanary)
		},
		func(c context.Context) error {
			if c.Err() != nil {
				t.Errorf("shutdownFn received canceled ctx: %v", c.Err())
			}
			return errors.New("shutdown failed: " + secretCanary)
		},
	)
	if got != nil {
		t.Fatalf("finalizeTelemetry() = %+v, want nil on collect error", got)
	}
	if strings.Contains(warnBuf.String(), secretCanary) {
		t.Fatalf("finalizeTelemetry leaked secret canary: %s", warnBuf.String())
	}
	warnLines := decodeStderrJSONLines(t, warnBuf.Bytes())
	reasons := map[string]bool{}
	for _, rec := range warnLines {
		if r, ok := rec[collector.LabelReason].(string); ok {
			reasons[r] = true
		}
	}
	if !reasons[collector.ReasonOTELCollectFailed] || !reasons[collector.ReasonOTELShutdownFailed] {
		t.Fatalf("finalizeTelemetry reasons = %v, want collect and shutdown failure reasons", reasons)
	}
}
