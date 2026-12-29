// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
	"github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract"
	"github.com/go-logr/logr"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	collector "github.com/eshu-hq/eshu-collector-prometheus-mimir"
)

const (
	collectorServiceName = "eshu-collector-prometheus-mimir"
	collectorComponent   = "collector"
	collectorRuntimeRole = "collector"
)

var otelGlobalsOnce sync.Once

// silenceOTELGlobals installs a noop OTEL global error handler and discards
// internal OTEL logr output so SDK/exporter internals never echo raw URLs,
// endpoints, or credentials to stderr.
func silenceOTELGlobals() {
	otelGlobalsOnce.Do(func() {
		otel.SetErrorHandler(otel.ErrorHandlerFunc(func(error) {}))
		otel.SetLogger(logr.Discard())
	})
}

type claimOptions struct {
	maxResultBytes         int
	disableGlobalProviders bool
	shutdownTimeout        time.Duration
	onRuntime              func(*sdkotel.CollectorRuntime)
}

func defaultClaimOptions() claimOptions {
	return claimOptions{
		maxResultBytes: collector.MaxResultBytes,
	}
}

func newCanonicalLogger(stderr io.Writer) *slog.Logger {
	b, _ := telemetrycontract.NewBootstrap(collectorServiceName)
	return telemetrycontract.NewLoggerWithWriter(b, collectorComponent, collectorRuntimeRole, stderr)
}

func resolveRequestTraceContext(tc *sdk.TraceContext, getenv func(string) string) *sdk.TraceContext {
	if tc != nil && strings.TrimSpace(tc.Traceparent) != "" {
		return tc
	}
	if getenv == nil {
		return nil
	}
	tp := strings.TrimSpace(getenv("TRACEPARENT"))
	if tp == "" {
		return nil
	}
	return &sdk.TraceContext{
		Traceparent: tp,
		Tracestate:  strings.TrimSpace(getenv("TRACESTATE")),
	}
}

type collectorTelemetryBackend struct {
	rt              *sdkotel.CollectorRuntime
	fallbackReader  *sdkmetric.ManualReader
	fallbackMP      *sdkmetric.MeterProvider
	fallbackTP      *sdktrace.TracerProvider
	logger          *slog.Logger
	shutdownTimeout time.Duration
}

func (b *collectorTelemetryBackend) collect(ctx context.Context) (*sdk.Telemetry, error) {
	if b.rt != nil {
		return b.rt.CollectTelemetry(ctx)
	}
	if b.fallbackReader == nil {
		return nil, nil
	}
	rt := &sdkotel.CollectorRuntime{ManualReader: b.fallbackReader}
	return rt.CollectTelemetry(ctx)
}

func (b *collectorTelemetryBackend) shutdown(ctx context.Context) error {
	if b.rt != nil {
		return b.rt.Shutdown(ctx)
	}
	timeout := b.shutdownTimeout
	if timeout <= 0 {
		timeout = sdkotel.DefaultCollectorShutdownTimeout
	}
	flushCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var errs []error
	if b.fallbackTP != nil {
		if err := b.fallbackTP.Shutdown(flushCtx); err != nil {
			errs = append(errs, err)
		}
	}
	if b.fallbackMP != nil {
		if err := b.fallbackMP.Shutdown(flushCtx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func bootstrapCollectorRuntime(
	ctx context.Context,
	sdkReq sdk.Request,
	stderr io.Writer,
	opts claimOptions,
) (context.Context, *collectorTelemetryBackend, *collector.Telemetry) {
	tracedCtx, rt, err := sdkotel.BootstrapCollector(ctx, sdkotel.CollectorConfig{
		ServiceName:            collectorServiceName,
		ServiceVersion:         collector.GrantVersion,
		Component:              collectorComponent,
		RuntimeRole:            collectorRuntimeRole,
		LogWriter:              &boundedOTELLogWriter{dst: stderr},
		ShutdownTimeout:        opts.shutdownTimeout,
		DisableGlobalProviders: opts.disableGlobalProviders,
	}, sdkReq)
	if err != nil {
		tracedCtx = sdkotel.ExtractTraceContext(ctx, sdkReq.TraceContext)
		logger := newCanonicalLogger(stderr)
		logger.WarnContext(
			context.WithoutCancel(tracedCtx),
			"collector telemetry bootstrap degraded",
			slog.String(collector.LabelReason, collector.ReasonOTELBootstrapFailed),
		)
		reader := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		tp := sdktrace.NewTracerProvider()
		backend := &collectorTelemetryBackend{
			fallbackReader:  reader,
			fallbackMP:      mp,
			fallbackTP:      tp,
			logger:          logger,
			shutdownTimeout: opts.shutdownTimeout,
		}
		tel, telErr := collector.NewTelemetry(mp.Meter(collectorServiceName), tp.Tracer(collectorServiceName))
		if telErr != nil {
			logger.WarnContext(
				context.WithoutCancel(tracedCtx),
				"collector telemetry instruments unavailable",
				slog.String(collector.LabelReason, collector.ReasonOTELBootstrapFailed),
			)
		}
		return tracedCtx, backend, tel
	}

	// Keep BootstrapCollector's internal shutdown logger behind boundedOTELLogWriter
	// while routing this collector's own strictly bounded logs directly to stderr.
	rt.Logger = telemetrycontract.NewLoggerWithWriter(rt.Bootstrap, collectorComponent, collectorRuntimeRole, stderr)
	if opts.onRuntime != nil {
		opts.onRuntime(rt)
	}
	tel, telErr := collector.NewTelemetry(rt.Meter(""), rt.Tracer(""))
	if telErr != nil {
		rt.Logger.WarnContext(
			context.WithoutCancel(tracedCtx),
			"collector telemetry instruments unavailable",
			slog.String(collector.LabelReason, collector.ReasonOTELBootstrapFailed),
		)
	}
	return tracedCtx, &collectorTelemetryBackend{rt: rt, logger: rt.Logger}, tel
}

func finalizeTelemetry(
	ctx context.Context,
	logger *slog.Logger,
	collectFn func(context.Context) (*sdk.Telemetry, error),
	shutdownFn func(context.Context) error,
) *sdk.Telemetry {
	withoutCancel := context.WithoutCancel(ctx)
	var snapshot *sdk.Telemetry
	if collectFn != nil {
		var err error
		snapshot, err = collectFn(withoutCancel)
		if err != nil {
			snapshot = nil
			if logger != nil {
				logger.WarnContext(
					withoutCancel,
					"collector telemetry snapshot failed",
					slog.String(collector.LabelReason, collector.ReasonOTELCollectFailed),
				)
			}
		}
	}
	if shutdownFn != nil {
		if err := shutdownFn(withoutCancel); err != nil && logger != nil {
			logger.WarnContext(
				withoutCancel,
				"collector telemetry shutdown failed",
				slog.String(collector.LabelReason, collector.ReasonOTELShutdownFailed),
			)
		}
	}
	return snapshot
}

func encodeResultWithByteCap(
	ctx context.Context,
	logger *slog.Logger,
	result sdk.Result,
	maxResultBytes int,
) ([]byte, error) {
	encoded, err := json.Marshal(result)
	if err != nil {
		if logger != nil {
			logger.ErrorContext(
				context.WithoutCancel(ctx),
				"encode collector result failed",
				slog.String(collector.LabelReason, collector.ReasonResultEncodeFailed),
			)
		}
		return nil, errors.New("encode result")
	}
	if maxResultBytes > 0 && len(encoded)+1 > maxResultBytes && result.Telemetry != nil {
		result.Telemetry = nil
		if logger != nil {
			logger.WarnContext(
				context.WithoutCancel(ctx),
				"dropping result telemetry to stay within result byte cap",
				slog.String(collector.LabelReason, collector.ReasonTelemetryDroppedByteCap),
			)
		}
		encoded, err = json.Marshal(result)
		if err != nil {
			return nil, errors.New("encode result")
		}
	}
	if maxResultBytes > 0 && len(encoded)+1 > maxResultBytes {
		if logger != nil {
			logger.ErrorContext(
				context.WithoutCancel(ctx),
				"collector result exceeds byte cap",
				slog.String(collector.LabelReason, collector.ReasonResultByteCapExceeded),
			)
		}
		return nil, errors.New("result exceeds byte cap")
	}
	return append(encoded, '\n'), nil
}

// boundedOTELLogWriter sanitizes internal JSON warnings emitted by
// eshu-sdk/otel (such as OTLP init or shutdown errors that could include
// raw OTLP endpoint URLs or credentials), forwarding only safe canonical
// metadata and a closed reason code.
type boundedOTELLogWriter struct {
	dst io.Writer
}

func (w *boundedOTELLogWriter) Write(p []byte) (int, error) {
	if w == nil || w.dst == nil {
		return len(p), nil
	}
	var raw map[string]any
	if err := json.Unmarshal(p, &raw); err != nil {
		return len(p), nil
	}
	reason, message := boundedOTELMessage(raw["message"])
	safe := map[string]any{
		"message": message,
		"reason":  reason,
	}
	for _, key := range []string{
		"timestamp",
		"severity_text",
		"severity_number",
		"trace_id",
		"span_id",
		"service_name",
		"service_namespace",
		"component",
		"runtime_role",
	} {
		if val, ok := raw[key]; ok {
			safe[key] = val
		}
	}
	line, err := json.Marshal(safe)
	if err != nil {
		return len(p), nil
	}
	_, _ = w.dst.Write(append(line, '\n'))
	return len(p), nil
}

func boundedOTELMessage(raw any) (string, string) {
	msg, _ := raw.(string)
	switch strings.TrimSpace(msg) {
	case "disabling OTLP trace export after initialization error":
		return collector.ReasonOTLPInitFailed, "OTLP trace export disabled"
	case "non-fatal collector telemetry shutdown error":
		return collector.ReasonOTELShutdownFailed, "collector telemetry shutdown degraded"
	case "collector telemetry shutdown timed out":
		return collector.ReasonOTELShutdownTimeout, "collector telemetry shutdown timed out"
	default:
		return collector.ReasonOTELInternalWarning, "collector telemetry runtime warning"
	}
}
