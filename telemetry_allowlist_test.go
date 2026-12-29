// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// TestTelemetryClosedSetAllowlistsRejectHostileInputs feeds URLs, PromQL,
// tenants, and tokens into every allowlist helper and metric/span recorder,
// proving zero hostile values ever enter metric labels or span attributes.
func TestTelemetryClosedSetAllowlistsRejectHostileInputs(t *testing.T) {
	t.Parallel()

	hostile := "https://user:CANARY-SECRET@prom.internal/api/v1/query?expr=up{tenant=\"acme\"}"
	if got := boundedProvider(hostile); got != "unknown" {
		t.Errorf("boundedProvider(hostile) = %q, want unknown", got)
	}
	if got := boundedProvider("mimir"); got != ProviderMimir {
		t.Errorf("boundedProvider(mimir) = %q, want mimir", got)
	}
	if got := boundedStatusClass(hostile); got != StatusClassOther {
		t.Errorf("boundedStatusClass(hostile) = %q, want other", got)
	}
	for _, allowed := range []string{
		StatusClassOK, StatusClassPartial, StatusClassPermissionHidden, StatusClassUnsupported,
		StatusClassCanceled, FailureAuthDenied, FailureRateLimited, FailureRetryable,
		FailureTerminal, FailureInvalidConfig, FailureStaleClaim, FailureGrantDenied, FailureCollectorKind,
	} {
		if got := boundedStatusClass(allowed); got != allowed {
			t.Errorf("boundedStatusClass(%q) = %q, want %q", allowed, got, allowed)
		}
	}
	if got := boundedFailureClass(hostile); got != FailureTerminal {
		t.Errorf("boundedFailureClass(hostile) = %q, want terminal", got)
	}
	for _, allowed := range []string{
		FailureAuthDenied, FailureRateLimited, FailureRetryable, FailureTerminal,
		FailureInvalidConfig, FailureStaleClaim, FailureGrantDenied, FailureCollectorKind, StatusClassCanceled,
	} {
		if got := boundedFailureClass(allowed); got != allowed {
			t.Errorf("boundedFailureClass(%q) = %q, want %q", allowed, got, allowed)
		}
	}
	if got := boundedFactKind(hostile); got != StatusClassOther {
		t.Errorf("boundedFactKind(hostile) = %q, want other", got)
	}
	for _, kind := range FactKinds() {
		if got := boundedFactKind(kind); got != kind {
			t.Errorf("boundedFactKind(%q) = %q, want %q", kind, got, kind)
		}
	}
	if got := boundedRedactionReason(hostile); got != RedactionReasonMetadata {
		t.Errorf("boundedRedactionReason(hostile) = %q, want %q", got, RedactionReasonMetadata)
	}
	if got := boundedOperation(hostile); got != "unknown" {
		t.Errorf("boundedOperation(hostile) = %q, want unknown", got)
	}
	for _, op := range []string{"list_targets", "list_rules", "list_alerts", "query_service_graph", "list_label_values"} {
		if got := boundedOperation(op); got != op {
			t.Errorf("boundedOperation(%q) = %q, want %q", op, got, op)
		}
	}

	tel, reader, tp, recorder := newTestTelemetryHarness(t)
	ctx, span := tel.StartFetch(context.Background(), hostile, hostile)
	tel.SetSpanProvider(span, hostile)
	tel.MarkSpanError(span, hostile)
	tel.RecordFetchDuration(ctx, hostile, hostile, -time.Second)
	tel.RecordProviderRequest(ctx, hostile, hostile, 1)
	tel.RecordFactsEmitted(ctx, hostile, hostile, 1)
	tel.RecordRateLimited(ctx, hostile, 1)
	tel.RecordRetries(ctx, hostile, 1)
	tel.RecordRedactions(ctx, hostile, hostile, 1)
	tel.RecordStale(ctx, hostile, 1)
	tel.RecordProviderRequest(context.TODO(), hostile, hostile, 0)
	tel.RecordFactsEmitted(context.TODO(), hostile, hostile, 0)
	tel.RecordRateLimited(context.TODO(), hostile, 0)
	tel.RecordRetries(context.TODO(), hostile, 0)
	tel.RecordRedactions(context.TODO(), hostile, hostile, 0)
	tel.RecordStale(context.TODO(), hostile, 0)
	span.End()
	_ = tp.Shutdown(context.Background())

	snap := collectTestTelemetry(t, reader)
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("json.Marshal(snap) error = %v", err)
	}
	if strings.Contains(string(raw), "CANARY-SECRET") || strings.Contains(string(raw), "prom.internal") {
		t.Fatalf("telemetry JSON leaked hostile label: %s", string(raw))
	}
	for _, sp := range recorder.Ended() {
		for _, kv := range sp.Attributes() {
			if strings.Contains(kv.Value.AsString(), "CANARY-SECRET") {
				t.Fatalf("span attribute %s leaked hostile value %q", kv.Key, kv.Value.AsString())
			}
		}
	}

	nilTel, err := NewTelemetry(nil, nil)
	if err != nil || nilTel == nil {
		t.Fatalf("NewTelemetry(nil, nil) = (%v, %v), want non-nil, nil", nilTel, err)
	}
	var zeroTel *Telemetry
	zeroTel.SetSpanProvider(nil, ProviderPrometheus)
	zeroTel.MarkSpanOK(nil, StatusClassOK)
	zeroTel.MarkSpanError(nil, FailureTerminal)
	zeroTel.RecordFactsEmitted(context.Background(), ProviderPrometheus, FactKindObservedTarget, 1)
	zeroTel.RecordRateLimited(context.Background(), ProviderPrometheus, 1)
	zeroTel.RecordRetries(context.Background(), ProviderPrometheus, 1)
	zeroTel.RecordRedactions(context.Background(), ProviderPrometheus, RedactionReasonTenant, 1)
	zeroTel.RecordStale(context.Background(), ProviderPrometheus, 1)
	_ = metricContext(context.TODO())
}

// TestParseRequestRejectsHostileProtocolAndTraceContextWithoutEcho proves
// ParseRequest accepts valid W3C trace_context and never echoes hostile
// protocol_version, trace_context, or collector_kind strings in error messages.
func TestParseRequestRejectsHostileProtocolAndTraceContextWithoutEcho(t *testing.T) {
	t.Parallel()

	base, err := marshalSmokeRequest()
	if err != nil {
		t.Fatal(err)
	}

	var smokeReq Request
	if err := json.Unmarshal([]byte(base), &smokeReq); err != nil {
		t.Fatal(err)
	}
	smokeReq.TraceContext = &sdk.TraceContext{
		Traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		Tracestate:  "eshu=1",
	}
	validWithTrace, err := json.Marshal(smokeReq)
	if err != nil {
		t.Fatal(err)
	}
	req, err := ParseRequest(bytes.NewReader(validWithTrace))
	if err != nil {
		t.Fatalf("ParseRequest(valid trace_context) error = %v", err)
	}
	if req.TraceContext == nil || req.TraceContext.Traceparent == "" {
		t.Fatalf("TraceContext = %+v, want populated traceparent", req.TraceContext)
	}

	const canaryProto = "CANARY-HOSTILE-PROTOCOL-7711"
	badProto := strings.Replace(base, sdk.ProtocolVersionV1Alpha1, canaryProto, 1)
	_, err = ParseRequest(strings.NewReader(badProto))
	if !errors.Is(err, sdk.ErrUnsupportedProtocol) {
		t.Fatalf("ParseRequest(bad protocol) err = %v, want ErrUnsupportedProtocol", err)
	}
	if strings.Contains(err.Error(), canaryProto) {
		t.Fatalf("ParseRequest(bad protocol) error echoed hostile protocol: %q", err.Error())
	}

	const canaryTrace = "CANARY-HOSTILE-TRACE-8822"
	smokeReq.TraceContext = &sdk.TraceContext{Traceparent: canaryTrace}
	badTrace, err := json.Marshal(smokeReq)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ParseRequest(bytes.NewReader(badTrace))
	if !errors.Is(err, sdk.ErrInvalidRequest) {
		t.Fatalf("ParseRequest(bad trace_context) err = %v, want ErrInvalidRequest", err)
	}
	if strings.Contains(err.Error(), canaryTrace) {
		t.Fatalf("ParseRequest(bad trace_context) error echoed hostile traceparent: %q", err.Error())
	}

	const canaryKind = "CANARY-HOSTILE-KIND-9933"
	badKind := strings.Replace(base, `"collector_kind":"prometheus_mimir"`, `"collector_kind":"`+canaryKind+`"`, 1)
	_, err = ParseRequest(strings.NewReader(badKind))
	if err == nil || strings.Contains(err.Error(), canaryKind) {
		t.Fatalf("ParseRequest(bad collector_kind) err = %v, must fail without echoing %q", err, canaryKind)
	}
}
