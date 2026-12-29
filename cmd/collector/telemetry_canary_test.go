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
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	collector "github.com/eshu-hq/eshu-collector-prometheus-mimir"
)

// TestRunClaimSpanRecorderMarksCodesErrorOnProviderFailure verifies Trap 5
// end-to-end through cmd/collector: a provider 500 failure marks both
// prometheus_mimir.observe and prometheus_mimir.fetch with codes.Error and a
// bounded failure class description after Shutdown.
func TestRunClaimSpanRecorderMarksCodesErrorOnProviderFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	recorder := tracetest.NewSpanRecorder()
	var stdout, stderr bytes.Buffer
	reqBytes := smokeRequestWithTrace(t, smokeClaim(), smokeConfig(server.URL), &sdk.TraceContext{
		Traceparent: testTraceparent,
	})
	if err := runClaimWithOptions(context.Background(), nil, bytes.NewReader(reqBytes), &stdout, &stderr, noEnv, fixedNow, claimOptions{
		maxResultBytes:         collector.MaxResultBytes,
		disableGlobalProviders: true,
		onRuntime: func(rt *sdkotel.CollectorRuntime) {
			rt.TracerProvider.RegisterSpanProcessor(recorder)
		},
	}); err != nil {
		t.Fatalf("runClaimWithOptions() error = %v", err)
	}
	var result sdk.Result
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result.State != sdk.ResultRetryable {
		t.Fatalf("result.State = %q, want retryable", result.State)
	}
	if result.Telemetry == nil {
		t.Fatal("result.Telemetry = nil, want retry + request metrics on provider failure")
	}

	var sawObserveErr, sawFetchErr bool
	for _, sp := range recorder.Ended() {
		if sp.Status().Code != codes.Error || sp.Status().Description != collector.FailureRetryable {
			t.Errorf("span %s status = (%v, %q), want (Error, %q)", sp.Name(), sp.Status().Code, sp.Status().Description, collector.FailureRetryable)
		}
		if sp.Name() == collector.SpanObserve {
			sawObserveErr = true
		}
		if sp.Name() == collector.SpanFetch {
			sawFetchErr = true
		}
	}
	if !sawObserveErr || !sawFetchErr {
		t.Fatalf("post-shutdown spans: observeErr=%v fetchErr=%v, want both true", sawObserveErr, sawFetchErr)
	}
}

// TestRunClaimZeroSecretAndHostileInputEchoOnStderrAndStdout verifies Trap 6:
// hostile protocol_version, hostile flags/args, invalid OTEL_EXPORTER_OTLP_ENDPOINT,
// and unreachable OTEL_EXPORTER_OTLP_ENDPOINT containing secret tokens NEVER
// echo onto stderr, stdout, or returned errors.
func TestRunClaimZeroSecretAndHostileInputEchoOnStderrAndStdout(t *testing.T) {
	t.Run("hostile protocol_version", func(t *testing.T) {
		t.Parallel()
		const canary = "CANARY-HOSTILE-PROTOCOL-9911"
		var stdout, stderr bytes.Buffer
		err := runClaimWithOptions(context.Background(), nil, strings.NewReader(`{"protocol_version":"`+canary+`"}`), &stdout, &stderr, noEnv, fixedNow, claimOptions{
			maxResultBytes:         collector.MaxResultBytes,
			disableGlobalProviders: true,
		})
		if err == nil {
			t.Fatal("expected error for hostile protocol_version")
		}
		if stdout.Len() != 0 {
			t.Fatalf("stdout = %q, want empty", stdout.String())
		}
		for label, text := range map[string]string{"err": err.Error(), "stderr": stderr.String()} {
			if strings.Contains(text, canary) {
				t.Errorf("%s echoed hostile protocol_version canary %q: %s", label, canary, text)
			}
		}
		lines := decodeStderrJSONLines(t, stderr.Bytes())
		if len(lines) != 1 || lines[0][collector.LabelReason] != collector.ReasonRequestParseFailed {
			t.Fatalf("stderr lines = %v, want canonical request_parse_failed", lines)
		}
	})

	t.Run("hostile flags and positional args", func(t *testing.T) {
		t.Parallel()
		const flagCanary = "CANARY-BAD-FLAG-8822"
		const argCanary = "CANARY-BAD-ARG-7733"

		var out1, err1 bytes.Buffer
		e1 := runClaimWithOptions(context.Background(), []string{"--" + flagCanary}, strings.NewReader("{}"), &out1, &err1, noEnv, fixedNow, defaultClaimOptions())
		if e1 == nil || strings.Contains(e1.Error(), flagCanary) || strings.Contains(err1.String(), flagCanary) {
			t.Fatalf("flag rejection leaked canary: err=%v stderr=%s", e1, err1.String())
		}
		_ = decodeStderrJSONLines(t, err1.Bytes())

		var out2, err2 bytes.Buffer
		e2 := runClaimWithOptions(context.Background(), []string{argCanary}, strings.NewReader("{}"), &out2, &err2, noEnv, fixedNow, defaultClaimOptions())
		if e2 == nil || strings.Contains(e2.Error(), argCanary) || strings.Contains(err2.String(), argCanary) {
			t.Fatalf("arg rejection leaked canary: err=%v stderr=%s", e2, err2.String())
		}
		_ = decodeStderrJSONLines(t, err2.Bytes())
	})

	t.Run("invalid OTEL_EXPORTER_OTLP_ENDPOINT with secret token", func(t *testing.T) {
		const canary = "CANARY-OTLP-INVALID-6644"
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "ftp://user:"+canary+"@bad.invalid:4318/secret")

		server := stubPrometheus(t)
		var stdout, stderr bytes.Buffer
		reqBytes := smokeRequestWithTrace(t, smokeClaim(), smokeConfig(server.URL), &sdk.TraceContext{
			Traceparent: testTraceparent,
		})
		if err := runClaimWithOptions(context.Background(), nil, bytes.NewReader(reqBytes), &stdout, &stderr, noEnv, fixedNow, claimOptions{
			maxResultBytes:         collector.MaxResultBytes,
			disableGlobalProviders: true,
			shutdownTimeout:        100 * time.Millisecond,
		}); err != nil {
			t.Fatalf("runClaimWithOptions(invalid OTLP endpoint) error = %v", err)
		}
		if strings.Contains(stderr.String(), canary) || strings.Contains(stdout.String(), canary) {
			t.Fatalf("OTLP bootstrap error leaked canary %q (stderr=%s)", canary, stderr.String())
		}
		var result sdk.Result
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("decode degraded result: %v", err)
		}
		if len(result.Facts) == 0 || result.Telemetry == nil {
			t.Fatalf("degraded bootstrap lost facts or telemetry: facts=%d telemetry=%v", len(result.Facts), result.Telemetry != nil)
		}
		lines := decodeStderrJSONLines(t, stderr.Bytes())
		var sawDegraded bool
		for _, rec := range lines {
			if rec["severity_text"] == "WARN" && rec[collector.LabelReason] == collector.ReasonOTELBootstrapFailed {
				sawDegraded = true
			}
		}
		if !sawDegraded {
			t.Fatalf("stderr lacked bounded WARN for otel_bootstrap_failed: %s", stderr.String())
		}
	})

	t.Run("unreachable OTLP HTTP endpoint with secret in URL and path", func(t *testing.T) {
		const userCanary = "CANARY-OTLP-USER-5555"
		const pathCanary = "CANARY-OTLP-PATH-4444"
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://user:"+userCanary+"@127.0.0.1:1/"+pathCanary)
		t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/protobuf")

		server := stubPrometheus(t)
		var stdout, stderr bytes.Buffer
		reqBytes := smokeRequestWithTrace(t, smokeClaim(), smokeConfig(server.URL), &sdk.TraceContext{
			Traceparent: testTraceparent,
		})
		if err := runClaimWithOptions(context.Background(), nil, bytes.NewReader(reqBytes), &stdout, &stderr, noEnv, fixedNow, claimOptions{
			maxResultBytes:         collector.MaxResultBytes,
			disableGlobalProviders: true,
			shutdownTimeout:        150 * time.Millisecond,
		}); err != nil {
			t.Fatalf("runClaimWithOptions(unreachable OTLP) error = %v", err)
		}
		for _, canary := range []string{userCanary, pathCanary} {
			if strings.Contains(stderr.String(), canary) || strings.Contains(stdout.String(), canary) {
				t.Fatalf("OTLP shutdown error leaked canary %q (stderr=%s)", canary, stderr.String())
			}
		}
		_ = decodeStderrJSONLines(t, stderr.Bytes())
	})
}

// TestBoundedOTELLogWriterSanitizesAllInternalMessages pins the internal OTEL
// log bridge across all closed reason mappings and malformed/nil inputs.
func TestBoundedOTELLogWriterSanitizesAllInternalMessages(t *testing.T) {
	t.Parallel()

	var nilWriter *boundedOTELLogWriter
	if n, err := nilWriter.Write([]byte("ignored")); err != nil || n != len("ignored") {
		t.Fatalf("nilWriter.Write() = (%d, %v), want (%d, nil)", n, err, len("ignored"))
	}

	var buf bytes.Buffer
	w := &boundedOTELLogWriter{dst: &buf}
	if _, err := w.Write([]byte("not-json")); err != nil {
		t.Fatalf("Write(not-json) error = %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("non-JSON input wrote %q, want empty", buf.String())
	}

	const secret = "CANARY-INTERNAL-ERR-2211"
	cases := map[string]string{
		"disabling OTLP trace export after initialization error": collector.ReasonOTLPInitFailed,
		"non-fatal collector telemetry shutdown error":           collector.ReasonOTELShutdownFailed,
		"collector telemetry shutdown timed out":                 collector.ReasonOTELShutdownTimeout,
		"unexpected otel sdk note":                               collector.ReasonOTELInternalWarning,
	}
	for msg, wantReason := range cases {
		buf.Reset()
		line, _ := json.Marshal(map[string]any{
			"timestamp":     "2026-10-01T12:00:00Z",
			"severity_text": "WARN",
			"trace_id":      testTraceID,
			"message":       msg,
			"error":         "dial tcp https://user:" + secret + "@otel:4318",
		})
		if _, err := w.Write(line); err != nil {
			t.Fatalf("Write(%q) error = %v", msg, err)
		}
		if strings.Contains(buf.String(), secret) {
			t.Fatalf("boundedOTELLogWriter leaked secret for %q: %s", msg, buf.String())
		}
		lines := decodeStderrJSONLines(t, buf.Bytes())
		if len(lines) != 1 || lines[0][collector.LabelReason] != wantReason {
			t.Fatalf("boundedOTELLogWriter(%q) = %v, want reason %q", msg, lines, wantReason)
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("CANARY-STDOUT-WRITE-SECRET")
}

// TestRunClaimWriteFailureLogsBoundedReasonWithoutEcho proves a stdout write
// failure emits a bounded canonical JSON error on stderr without echoing raw OS error text.
func TestRunClaimWriteFailureLogsBoundedReasonWithoutEcho(t *testing.T) {
	t.Parallel()

	server := stubPrometheus(t)
	var stderr bytes.Buffer
	reqBytes := smokeRequestWithTrace(t, smokeClaim(), smokeConfig(server.URL), nil)
	err := runClaimWithOptions(context.Background(), nil, bytes.NewReader(reqBytes), failingWriter{}, &stderr, noEnv, fixedNow, claimOptions{
		maxResultBytes:         collector.MaxResultBytes,
		disableGlobalProviders: true,
	})
	if err == nil {
		t.Fatal("expected stdout write error")
	}
	if strings.Contains(err.Error(), "CANARY-STDOUT-WRITE-SECRET") || strings.Contains(stderr.String(), "CANARY-STDOUT-WRITE-SECRET") {
		t.Fatalf("stdout write failure leaked raw error: err=%v stderr=%s", err, stderr.String())
	}
	lines := decodeStderrJSONLines(t, stderr.Bytes())
	var sawWriteErr bool
	for _, rec := range lines {
		if rec[collector.LabelReason] == collector.ReasonResultWriteFailed {
			sawWriteErr = true
		}
	}
	if !sawWriteErr {
		t.Fatalf("stderr lacked result_write_failed: %s", stderr.String())
	}
}
