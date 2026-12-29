// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// Telemetry vocabulary preserved verbatim from the in-tree producer. The
// collector records these instruments in-process for Result.Telemetry replay
// and optional OTLP span export so dashboards and host relay stay on one
// vocabulary.
const (
	// SpanObserve wraps one claimed Prometheus/Mimir observation.
	SpanObserve = "prometheus_mimir.observe"
	// SpanFetch wraps one bounded Prometheus-compatible REST fetch.
	SpanFetch = "prometheus_mimir.fetch"
	// MetricFetchDuration is the fetch-duration histogram.
	MetricFetchDuration = "eshu_dp_prometheus_mimir_fetch_duration_seconds"
	// MetricProviderRequests counts bounded provider requests.
	MetricProviderRequests = "eshu_dp_prometheus_mimir_provider_requests_total"
	// MetricFactsEmitted counts emitted facts by fact kind.
	MetricFactsEmitted = "eshu_dp_prometheus_mimir_facts_emitted_total"
	// MetricRateLimited counts rate-limited provider responses.
	MetricRateLimited = "eshu_dp_prometheus_mimir_rate_limited_total"
	// MetricRetries counts bounded HTTP retries.
	MetricRetries = "eshu_dp_prometheus_mimir_retries_total"
	// MetricRedactions counts redacted fields.
	// #nosec G101 -- metric-name constant, not a credential
	MetricRedactions = "eshu_dp_prometheus_mimir_redactions_total"
	// MetricStale counts stale observations.
	MetricStale = "eshu_dp_prometheus_mimir_stale_total"
)

// MetricLabels lists the only dimensions metrics may carry: provider, status
// class, fact kind, and reason. Instance IDs, target URLs, label values, raw
// PromQL, tenant IDs, tenant headers, and token values must never appear in
// metric labels or span attributes.
const (
	LabelProvider    = "provider"
	LabelStatusClass = "status_class"
	LabelFactKind    = "fact_kind"
	LabelReason      = "reason"
	// AttrOperation is the bounded span attribute naming the REST endpoint class.
	AttrOperation = "operation"
)

// Bounded status_class values admitted on metrics and spans.
const (
	StatusClassOK               = "ok"
	StatusClassPartial          = "partial"
	StatusClassPermissionHidden = "permission_hidden"
	StatusClassUnsupported      = "unsupported"
	StatusClassCanceled         = "canceled"
	StatusClassOther            = "other"
)

// Bounded redaction reason values admitted on MetricRedactions.
const (
	RedactionReasonMetadata = "metadata_redacted"
	RedactionReasonTenant   = "tenant"
)

// Closed reason codes for canonical stderr logs. Raw errors, URLs, endpoints,
// PromQL queries, tokens, and untrusted inputs must never be logged.
const (
	ReasonInvalidFlags            = "invalid_flags"
	ReasonUnexpectedArgument      = "unexpected_argument"
	ReasonRequestParseFailed      = "request_parse_failed"
	ReasonOTELBootstrapFailed     = "otel_bootstrap_failed"
	ReasonOTLPInitFailed          = "otlp_init_failed"
	ReasonOTELCollectFailed       = "otel_collect_failed"
	ReasonOTELShutdownFailed      = "otel_shutdown_failed"
	ReasonOTELShutdownTimeout     = "otel_shutdown_timeout"
	ReasonOTELInternalWarning     = "otel_internal_warning"
	ReasonTelemetryDroppedByteCap = "telemetry_dropped_byte_cap"
	ReasonResultEncodeFailed      = "result_encode_failed"
	ReasonResultByteCapExceeded   = "result_byte_cap_exceeded"
	ReasonResultWriteFailed       = "result_write_failed"
	ReasonClaimCompleted          = "claim_completed"
	ReasonClaimPartial            = "claim_partial"
	ReasonClaimFailed             = "claim_failed"
)

// FetchDurationBuckets returns the explicit second-denominated bucket
// boundaries for MetricFetchDuration. It matches Eshu core's canonical
// prometheus_mimir histogram bounds and avoids OTEL's millisecond defaults.
func FetchDurationBuckets() []float64 {
	return []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
}

// MetricNames returns all seven collector-owned metric names in canonical
// order. Every name must carry MetricsPrefix.
func MetricNames() []string {
	return []string{
		MetricFetchDuration,
		MetricProviderRequests,
		MetricFactsEmitted,
		MetricRateLimited,
		MetricRetries,
		MetricRedactions,
		MetricStale,
	}
}

// Telemetry holds the live OTEL instruments and tracer for one collector claim.
// All methods are nil-safe so a zero-value Handler runs without telemetry wiring.
type Telemetry struct {
	tracer           trace.Tracer
	fetchDuration    metric.Float64Histogram
	providerRequests metric.Int64Counter
	factsEmitted     metric.Int64Counter
	rateLimited      metric.Int64Counter
	retries          metric.Int64Counter
	redactions       metric.Int64Counter
	stale            metric.Int64Counter
}

// NewTelemetry registers all seven eshu_dp_prometheus_mimir_* OTEL instruments
// on meter (using explicit second buckets on the duration histogram) and binds
// tracer for the observe and fetch spans.
func NewTelemetry(meter metric.Meter, tracer trace.Tracer) (*Telemetry, error) {
	t := &Telemetry{tracer: tracer}
	if meter == nil {
		return t, nil
	}

	var err error
	t.fetchDuration, err = meter.Float64Histogram(
		MetricFetchDuration,
		metric.WithDescription("Prometheus/Mimir observed metadata fetch duration by provider and status class"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(FetchDurationBuckets()...),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", MetricFetchDuration, err)
	}

	t.providerRequests, err = meter.Int64Counter(
		MetricProviderRequests,
		metric.WithDescription("Total Prometheus/Mimir provider requests by provider and status class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", MetricProviderRequests, err)
	}

	t.factsEmitted, err = meter.Int64Counter(
		MetricFactsEmitted,
		metric.WithDescription("Total live Prometheus/Mimir observability source facts emitted by provider and fact kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", MetricFactsEmitted, err)
	}

	t.rateLimited, err = meter.Int64Counter(
		MetricRateLimited,
		metric.WithDescription("Total Prometheus/Mimir provider requests that ended rate limited by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", MetricRateLimited, err)
	}

	t.retries, err = meter.Int64Counter(
		MetricRetries,
		metric.WithDescription("Total Prometheus/Mimir provider retry attempts by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", MetricRetries, err)
	}

	t.redactions, err = meter.Int64Counter(
		MetricRedactions,
		metric.WithDescription("Total live Prometheus/Mimir metadata redactions by provider and bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", MetricRedactions, err)
	}

	t.stale, err = meter.Int64Counter(
		MetricStale,
		metric.WithDescription("Total live Prometheus/Mimir stale observations by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", MetricStale, err)
	}

	return t, nil
}

// StartObserve starts the top-level prometheus_mimir.observe span for a claim.
func (t *Telemetry) StartObserve(ctx context.Context) (context.Context, trace.Span) {
	if t == nil || t.tracer == nil {
		return ctx, trace.SpanFromContext(ctx)
	}
	return t.tracer.Start(ctx, SpanObserve)
}

// StartFetch starts a bounded prometheus_mimir.fetch child span for one REST read.
func (t *Telemetry) StartFetch(ctx context.Context, provider, operation string) (context.Context, trace.Span) {
	if t == nil || t.tracer == nil {
		return ctx, trace.SpanFromContext(ctx)
	}
	return t.tracer.Start(ctx, SpanFetch, trace.WithAttributes(
		attribute.String(LabelProvider, boundedProvider(provider)),
		attribute.String(AttrOperation, boundedOperation(operation)),
	))
}

// SetSpanProvider records the closed-set provider attribute on a span.
func (t *Telemetry) SetSpanProvider(span trace.Span, provider string) {
	if t == nil || span == nil {
		return
	}
	span.SetAttributes(attribute.String(LabelProvider, boundedProvider(provider)))
}

// MarkSpanOK marks a span succeeded with a bounded status_class attribute.
func (t *Telemetry) MarkSpanOK(span trace.Span, statusClass string) {
	if t == nil || span == nil {
		return
	}
	span.SetAttributes(attribute.String(LabelStatusClass, boundedStatusClass(statusClass)))
	span.SetStatus(codes.Ok, "")
}

// MarkSpanError marks a span failed with codes.Error and a closed-set failure class.
func (t *Telemetry) MarkSpanError(span trace.Span, failureClass string) {
	if t == nil || span == nil {
		return
	}
	bounded := boundedFailureClass(failureClass)
	span.SetAttributes(attribute.String(LabelStatusClass, bounded))
	span.SetStatus(codes.Error, bounded)
}

// RecordFetchDuration records one bounded REST fetch duration in seconds.
func (t *Telemetry) RecordFetchDuration(ctx context.Context, provider, statusClass string, duration time.Duration) {
	if t == nil || t.fetchDuration == nil {
		return
	}
	secs := duration.Seconds()
	if secs < 0 {
		secs = 0
	}
	t.fetchDuration.Record(
		metricContext(ctx),
		secs,
		metric.WithAttributes(
			attribute.String(LabelProvider, boundedProvider(provider)),
			attribute.String(LabelStatusClass, boundedStatusClass(statusClass)),
		),
	)
}

// RecordProviderRequest increments MetricProviderRequests by count.
func (t *Telemetry) RecordProviderRequest(ctx context.Context, provider, statusClass string, count int64) {
	if t == nil || t.providerRequests == nil || count <= 0 {
		return
	}
	t.providerRequests.Add(
		metricContext(ctx),
		count,
		metric.WithAttributes(
			attribute.String(LabelProvider, boundedProvider(provider)),
			attribute.String(LabelStatusClass, boundedStatusClass(statusClass)),
		),
	)
}

// RecordFactsEmitted increments MetricFactsEmitted by count for a closed-set fact kind.
func (t *Telemetry) RecordFactsEmitted(ctx context.Context, provider, factKind string, count int64) {
	if t == nil || t.factsEmitted == nil || count <= 0 {
		return
	}
	t.factsEmitted.Add(
		metricContext(ctx),
		count,
		metric.WithAttributes(
			attribute.String(LabelProvider, boundedProvider(provider)),
			attribute.String(LabelFactKind, boundedFactKind(factKind)),
		),
	)
}

// RecordRateLimited increments MetricRateLimited by count.
func (t *Telemetry) RecordRateLimited(ctx context.Context, provider string, count int64) {
	if t == nil || t.rateLimited == nil || count <= 0 {
		return
	}
	t.rateLimited.Add(
		metricContext(ctx),
		count,
		metric.WithAttributes(attribute.String(LabelProvider, boundedProvider(provider))),
	)
}

// RecordRetries increments MetricRetries by count.
func (t *Telemetry) RecordRetries(ctx context.Context, provider string, count int64) {
	if t == nil || t.retries == nil || count <= 0 {
		return
	}
	t.retries.Add(
		metricContext(ctx),
		count,
		metric.WithAttributes(attribute.String(LabelProvider, boundedProvider(provider))),
	)
}

// RecordRedactions increments MetricRedactions by count for a closed-set reason.
func (t *Telemetry) RecordRedactions(ctx context.Context, provider, reason string, count int64) {
	if t == nil || t.redactions == nil || count <= 0 {
		return
	}
	t.redactions.Add(
		metricContext(ctx),
		count,
		metric.WithAttributes(
			attribute.String(LabelProvider, boundedProvider(provider)),
			attribute.String(LabelReason, boundedRedactionReason(reason)),
		),
	)
}

// RecordStale increments MetricStale by count.
func (t *Telemetry) RecordStale(ctx context.Context, provider string, count int64) {
	if t == nil || t.stale == nil || count <= 0 {
		return
	}
	t.stale.Add(
		metricContext(ctx),
		count,
		metric.WithAttributes(attribute.String(LabelProvider, boundedProvider(provider))),
	)
}

func metricContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithoutCancel(ctx)
}

func boundedProvider(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case ProviderPrometheus:
		return ProviderPrometheus
	case ProviderMimir:
		return ProviderMimir
	default:
		return "unknown"
	}
}

func boundedStatusClass(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case StatusClassOK:
		return StatusClassOK
	case StatusClassPartial:
		return StatusClassPartial
	case StatusClassPermissionHidden:
		return StatusClassPermissionHidden
	case StatusClassUnsupported:
		return StatusClassUnsupported
	case StatusClassCanceled:
		return StatusClassCanceled
	case FailureAuthDenied:
		return FailureAuthDenied
	case FailureRateLimited:
		return FailureRateLimited
	case FailureRetryable:
		return FailureRetryable
	case FailureTerminal:
		return FailureTerminal
	case FailureInvalidConfig:
		return FailureInvalidConfig
	case FailureStaleClaim:
		return FailureStaleClaim
	case FailureGrantDenied:
		return FailureGrantDenied
	case FailureCollectorKind:
		return FailureCollectorKind
	default:
		return StatusClassOther
	}
}

func boundedFailureClass(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case FailureAuthDenied:
		return FailureAuthDenied
	case FailureRateLimited:
		return FailureRateLimited
	case FailureRetryable:
		return FailureRetryable
	case FailureTerminal:
		return FailureTerminal
	case FailureInvalidConfig:
		return FailureInvalidConfig
	case FailureStaleClaim:
		return FailureStaleClaim
	case FailureGrantDenied:
		return FailureGrantDenied
	case FailureCollectorKind:
		return FailureCollectorKind
	case StatusClassCanceled:
		return StatusClassCanceled
	default:
		return FailureTerminal
	}
}

func boundedFactKind(value string) string {
	switch strings.TrimSpace(value) {
	case FactKindSourceInstance:
		return FactKindSourceInstance
	case FactKindObservedTarget:
		return FactKindObservedTarget
	case FactKindObservedRule:
		return FactKindObservedRule
	case FactKindActiveAlert:
		return FactKindActiveAlert
	case FactKindServiceGraphEdge:
		return FactKindServiceGraphEdge
	case FactKindCoverageWarning:
		return FactKindCoverageWarning
	default:
		return StatusClassOther
	}
}

func boundedRedactionReason(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case RedactionReasonMetadata:
		return RedactionReasonMetadata
	case RedactionReasonTenant:
		return RedactionReasonTenant
	default:
		return RedactionReasonMetadata
	}
}

func boundedOperation(value string) string {
	switch strings.TrimSpace(value) {
	case "list_targets", "list_rules", "list_alerts", "query_service_graph", "list_label_values":
		return strings.TrimSpace(value)
	default:
		return "unknown"
	}
}
