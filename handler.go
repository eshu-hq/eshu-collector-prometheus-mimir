// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"go.opentelemetry.io/otel/trace"
)

// Handler runs one claim. The zero value is usable: it reads the process
// environment, the wall clock, and the real Prometheus-compatible HTTP
// client. Grant enforcement stays a fail-closed stub: attach an Authorizer
// to deny emission without a live grant; nil preserves the in-tree
// first-party behavior for parity and replay.
type Handler struct {
	// Getenv resolves credential environment variables; nil selects an
	// empty lookup at the call site in cmd/collector.
	Getenv func(string) string
	// Now supplies the clock; nil selects time.Now.
	Now func() time.Time
	// NewClient builds the evidence client; nil selects the HTTP client.
	NewClient ClientFactory
	// Authorizer enforces producer grants; nil skips the lookup.
	Authorizer GrantAuthorizer
	// Telemetry records bounded OTEL metrics and spans for this claim; nil disables recording.
	Telemetry *Telemetry
	// Logger receives bounded canonical JSON claim diagnostics; nil discards them.
	Logger *slog.Logger
}

func (h Handler) now() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

func (h Handler) getenv(key string) string {
	if h.Getenv != nil {
		return h.Getenv(key)
	}
	return ""
}

func (h Handler) newClient(target TargetConfig) (EvidenceClient, error) {
	if h.NewClient != nil {
		return h.NewClient(target)
	}
	return NewHTTPClient(HTTPClientConfig{BaseURL: target.BaseURL, Now: h.Now, Telemetry: h.Telemetry})
}

// Handle collects the metric target named by the claim and returns the SDK
// result the host validates and commits. It never returns facts together
// with a failure state, never lets a credential into a result, and echoes
// the claim unchanged so the host's identity check passes.
func (h Handler) Handle(ctx context.Context, request Request) sdk.Result {
	started := h.now()
	ctx, observeSpan := h.Telemetry.StartObserve(ctx)
	defer observeSpan.End()

	claim := request.Claim
	if claim.CollectorKind != "" && claim.CollectorKind != CollectorKind {
		return h.failClaim(ctx, observeSpan, "", claim, started, FailureCollectorKind, true)
	}
	if strings.TrimSpace(claim.Scope.ID) == "" || strings.TrimSpace(claim.GenerationID) == "" {
		return h.failClaim(ctx, observeSpan, "", claim, started, FailureInvalidConfig, true)
	}
	settings, err := ParseSettings(request.Config, claim.Scope.ID, h.getenv)
	if err != nil {
		var cfgErr ConfigError
		class := FailureInvalidConfig
		if errors.As(err, &cfgErr) {
			class = cfgErr.FailureClass()
		}
		if errors.Is(err, ErrScopeNotConfigured) {
			return h.failClaim(ctx, observeSpan, "", claim, started, FailureStaleClaim, false)
		}
		return h.failClaim(ctx, observeSpan, "", claim, started, class, true)
	}
	var target *TargetConfig
	for i := range settings.Targets {
		if settings.Targets[i].ScopeID == strings.TrimSpace(claim.Scope.ID) {
			target = &settings.Targets[i]
			break
		}
	}
	if target == nil {
		return h.failClaim(ctx, observeSpan, "", claim, started, FailureStaleClaim, false)
	}
	h.Telemetry.SetSpanProvider(observeSpan, target.Provider)
	if err := checkGrants(h.Authorizer, claim.Scope.ID, FactKinds()); err != nil {
		return h.failClaim(ctx, observeSpan, target.Provider, claim, started, FailureGrantDenied, true)
	}
	client, err := h.newClient(*target)
	if err != nil {
		return h.failClaim(ctx, observeSpan, target.Provider, claim, started, FailureInvalidConfig, true)
	}
	collected, err := client.CollectObservedMetadata(ctx, *target)
	h.recordCollectionCounters(ctx, target.Provider, collected)
	if err != nil {
		if ctx.Err() != nil {
			h.Telemetry.MarkSpanError(observeSpan, StatusClassCanceled)
			latency := latencyMillis(h.now().Sub(started))
			h.logClaimFailure(ctx, target.Provider, FailureRetryable, false, latency)
			return h.failureResult(claim, started, FailureRetryable, false, latency)
		}
		failure := classifiedProviderFailure(err)
		return h.failClaim(ctx, observeSpan, target.Provider, claim, started, failure.FailureClass(), failure.TerminalFailure())
	}
	observedAt := collected.ObservedAt.UTC()
	if observedAt.IsZero() {
		observedAt = started
	}
	envCtx := EnvelopeContext{
		ScopeID:             target.ScopeID,
		GenerationID:        claim.GenerationID,
		CollectorInstanceID: firstNonBlank(claim.InstanceID, claim.ComponentID),
		SourceInstanceID:    target.InstanceID,
		SourceKind:          normalizedProvider(target.Provider),
		SourceSystem:        firstNonBlank(claim.SourceSystem, SourceSystem),
		SourceURI:           target.BaseURL,
		ObservedAt:          observedAt,
	}
	facts, err := buildFacts(envCtx, collected)
	if err != nil {
		return h.failClaim(ctx, observeSpan, target.Provider, claim, started, FailureTerminal, true)
	}
	facts = dedupeFacts(facts)
	h.recordFactsEmitted(ctx, target.Provider, facts)
	latency := latencyMillis(h.now().Sub(started))
	state := sdk.ResultComplete
	statusClass := sdk.StatusComplete
	metricStatus := StatusClassOK
	logReason := ReasonClaimCompleted
	if collected.Stats.Partial || collected.Stats.Truncated {
		state = sdk.ResultPartial
		statusClass = sdk.StatusWarning
		metricStatus = StatusClassPartial
		logReason = ReasonClaimPartial
	}
	h.Telemetry.MarkSpanOK(observeSpan, metricStatus)
	h.logClaimSuccess(ctx, target.Provider, metricStatus, logReason, len(facts), len(collected.Warnings), latency)
	statuses := []sdk.Status{
		{
			Class:           statusClass,
			FactCount:       len(facts),
			WarningCount:    len(collected.Warnings),
			SourceLatencyMS: latency,
		},
	}
	if collected.Stats.RateLimits > 0 {
		statuses = append(statuses, sdk.Status{
			Class:           sdk.StatusWarning,
			FailureClass:    FailureRateLimited,
			SourceLatencyMS: latency,
		})
	}
	return sdk.Result{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		State:           state,
		Claim:           claim,
		Generation: sdk.Generation{
			ID:            claim.GenerationID,
			ObservedAt:    observedAt,
			FreshnessHint: factsFreshnessHint(facts),
		},
		Facts:    facts,
		Statuses: statuses,
	}
}

func (h Handler) failClaim(
	ctx context.Context,
	span trace.Span,
	provider string,
	claim sdk.Claim,
	started time.Time,
	class string,
	terminal bool,
) sdk.Result {
	h.Telemetry.MarkSpanError(span, class)
	latency := latencyMillis(h.now().Sub(started))
	h.logClaimFailure(ctx, provider, class, terminal, latency)
	return h.failureResult(claim, started, class, terminal, latency)
}

func (h Handler) recordCollectionCounters(ctx context.Context, provider string, collected CollectionResult) {
	if h.Telemetry == nil {
		return
	}
	if collected.Stats.RateLimits > 0 {
		h.Telemetry.RecordRateLimited(ctx, provider, int64(collected.Stats.RateLimits))
	}
	if collected.Stats.Retries > 0 {
		h.Telemetry.RecordRetries(ctx, provider, int64(collected.Stats.Retries))
	}
	if collected.Stats.Redactions > 0 {
		h.Telemetry.RecordRedactions(ctx, provider, RedactionReasonMetadata, int64(collected.Stats.Redactions))
	}
	if collected.Source.TenantRedacted {
		h.Telemetry.RecordRedactions(ctx, provider, RedactionReasonTenant, 1)
	}
	if collected.Stats.Stale > 0 {
		h.Telemetry.RecordStale(ctx, provider, int64(collected.Stats.Stale))
	}
}

func (h Handler) recordFactsEmitted(ctx context.Context, provider string, facts []sdk.Fact) {
	if h.Telemetry == nil {
		return
	}
	counts := make(map[string]int64, len(FactKinds()))
	for _, fact := range facts {
		counts[fact.Kind]++
	}
	for _, kind := range FactKinds() {
		if count := counts[kind]; count > 0 {
			h.Telemetry.RecordFactsEmitted(ctx, provider, kind, count)
			delete(counts, kind)
		}
	}
	for kind, count := range counts {
		h.Telemetry.RecordFactsEmitted(ctx, provider, kind, count)
	}
}

func (h Handler) logClaimSuccess(ctx context.Context, provider, statusClass, reason string, factCount, warningCount, latencyMS int) {
	if h.Logger == nil {
		return
	}
	h.Logger.InfoContext(metricContext(ctx), "collector claim finished",
		slog.String(LabelReason, reason),
		slog.String(LabelProvider, boundedProvider(provider)),
		slog.String(LabelStatusClass, boundedStatusClass(statusClass)),
		slog.Int("fact_count", factCount),
		slog.Int("warning_count", warningCount),
		slog.Int("source_latency_ms", latencyMS),
	)
}

func (h Handler) logClaimFailure(ctx context.Context, provider, failureClass string, terminal bool, latencyMS int) {
	if h.Logger == nil {
		return
	}
	h.Logger.WarnContext(metricContext(ctx), "collector claim failed",
		slog.String(LabelReason, ReasonClaimFailed),
		slog.String(LabelProvider, boundedProvider(provider)),
		slog.String(LabelStatusClass, boundedFailureClass(failureClass)),
		slog.Bool("terminal", terminal),
		slog.Int("source_latency_ms", latencyMS),
	)
}

func buildFacts(ctx EnvelopeContext, result CollectionResult) ([]sdk.Fact, error) {
	stats := result.Stats
	stats.Targets = len(result.Targets)
	stats.Rules = len(result.Rules)
	stats.Alerts = len(result.Alerts)
	stats.ServiceGraphEdges = len(result.ServiceGraphEdges)
	stats.Warnings = len(result.Warnings)
	out := make([]sdk.Fact, 0, 1+len(result.Targets)+len(result.Rules)+len(result.Alerts)+len(result.ServiceGraphEdges)+len(result.Warnings))
	source, err := newSourceInstanceFact(ctx, result.Source, stats)
	if err != nil {
		return nil, err
	}
	out = append(out, source)
	for _, target := range result.Targets {
		fact, err := newObservedTargetFact(ctx, target)
		if err != nil {
			return nil, err
		}
		out = append(out, fact)
	}
	for _, rule := range result.Rules {
		fact, err := newObservedRuleFact(ctx, rule)
		if err != nil {
			return nil, err
		}
		out = append(out, fact)
	}
	for _, alert := range result.Alerts {
		fact, err := newActiveAlertFact(ctx, alert)
		if err != nil {
			return nil, err
		}
		out = append(out, fact)
	}
	for _, edge := range result.ServiceGraphEdges {
		fact, err := newServiceGraphEdgeFact(ctx, edge)
		if err != nil {
			return nil, err
		}
		out = append(out, fact)
	}
	for _, warning := range result.Warnings {
		fact, err := newCoverageWarningFact(ctx, warning)
		if err != nil {
			return nil, err
		}
		out = append(out, fact)
	}
	return out, nil
}

// dedupeFacts collapses facts that share a kind and stable key, keeping the
// last occurrence at the position of the first. The host validator rejects a
// conflicting duplicate outright, so collapsing here keeps a repeated warning
// from failing the whole claim.
func dedupeFacts(facts []sdk.Fact) []sdk.Fact {
	index := make(map[string]int, len(facts))
	out := make([]sdk.Fact, 0, len(facts))
	for _, fact := range facts {
		key := fact.Kind + "\x00" + fact.StableKey
		if at, ok := index[key]; ok {
			out[at] = fact
			continue
		}
		index[key] = len(out)
		out = append(out, fact)
	}
	return out
}

func (h Handler) failureResult(claim sdk.Claim, started time.Time, class string, terminal bool, latency int) sdk.Result {
	state := sdk.ResultRetryable
	if terminal {
		state = sdk.ResultTerminal
	}
	observedAt := h.now()
	if !started.IsZero() {
		observedAt = started
	}
	return sdk.Result{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		State:           state,
		Claim:           claim,
		// Failed claims emit no facts and carry no freshness hint.
		Generation: sdk.Generation{
			ID:         claim.GenerationID,
			ObservedAt: observedAt,
		},
		Statuses: []sdk.Status{
			{
				Class:           sdk.StatusFailure,
				FailureClass:    class,
				SourceLatencyMS: latency,
			},
		},
	}
}

func latencyMillis(d time.Duration) int {
	ms := d.Milliseconds()
	if ms < 0 {
		return 0
	}
	if ms > 1<<31-1 {
		return 1<<31 - 1
	}
	return int(ms)
}
