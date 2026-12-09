// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"fmt"
	"math"
	"strings"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	observabilityv1 "github.com/eshu-hq/eshu-sdk/factschema/observability/v1"
)

// newActiveAlertFact converts one bounded live alert into an active-alert
// SDK fact.
func newActiveAlertFact(ctx EnvelopeContext, alert ActiveAlert) (sdk.Fact, error) {
	if err := validateEnvelopeContext(ctx); err != nil {
		return sdk.Fact{}, err
	}
	alertID := strings.TrimSpace(alert.AlertUID)
	if alertID == "" {
		return sdk.Fact{}, fmt.Errorf("metric alert identity must not be blank")
	}
	payload := basePayload(ctx, OutcomeObserved, FreshnessCurrent)
	payload["resource_class"] = ResourceClassAlert
	if alert.Redacted {
		payload["alert_redacted"] = true
	}
	setRedactionState(payload)

	observedAtStr := normalizedObservedAt(ctx.ObservedAt).Format(time.RFC3339Nano)
	if err := mergeContractPayload(payload, func() (map[string]any, error) {
		return factschema.EncodeObservabilityActiveAlert(observabilityv1.ActiveAlert{
			SourceInstanceID:      ctx.SourceInstanceID,
			AlertUID:              alertID,
			Provider:              stringPtr(sourceKind(ctx)),
			Fingerprint:           optionalStringPtr(alert.Fingerprint),
			RuleUID:               optionalStringPtr(alert.RuleUID),
			RuleName:              optionalStringPtr(alert.RuleName),
			GroupName:             optionalStringPtr(alert.GroupName),
			State:                 optionalStringPtr(alert.State),
			Severity:              optionalStringPtr(alert.Severity),
			Labels:                alert.Labels,
			Annotations:           alert.Annotations,
			ActiveAt:              optionalTimePtr(alert.ActiveAt),
			SanitizedGeneratorURL: optionalStringPtr(alert.SanitizedGeneratorURL),
			Value:                 optionalStringPtr(alert.Value),
			ObservedAt:            &observedAtStr,
		})
	}); err != nil {
		return sdk.Fact{}, err
	}
	stableKey := stableFactKey(FactKindActiveAlert, ctx.GenerationID, map[string]any{
		"source_instance_id": ctx.SourceInstanceID,
		"scope_id":           ctx.ScopeID,
		"alert_uid":          alertID,
	})
	return observabilityFact(ctx, FactKindActiveAlert, stableKey, payload, alertID), nil
}

// newServiceGraphEdgeFact converts one bounded runtime service-graph edge
// into a service-graph-edge SDK fact.
func newServiceGraphEdgeFact(ctx EnvelopeContext, edge ServiceGraphEdge) (sdk.Fact, error) {
	if err := validateEnvelopeContext(ctx); err != nil {
		return sdk.Fact{}, err
	}
	clientService := strings.TrimSpace(edge.ClientService)
	serverService := strings.TrimSpace(edge.ServerService)
	if clientService == "" || serverService == "" {
		return sdk.Fact{}, fmt.Errorf("service graph edge client_service and server_service must not be blank")
	}
	if err := validateServiceGraphNumerics(edge); err != nil {
		return sdk.Fact{}, err
	}

	payload := basePayload(ctx, OutcomeObserved, FreshnessCurrent)
	payload["resource_class"] = ResourceClassServiceGraph
	setRedactionState(payload)

	observedAtStr := normalizedObservedAt(ctx.ObservedAt).Format(time.RFC3339Nano)
	if err := mergeContractPayload(payload, func() (map[string]any, error) {
		return factschema.EncodeObservabilityServiceGraphEdge(observabilityv1.ServiceGraphEdge{
			SourceInstanceID: ctx.SourceInstanceID,
			ClientService:    clientService,
			ServerService:    serverService,
			Provider:         stringPtr(sourceKind(ctx)),
			ClientNamespace:  optionalStringPtr(edge.ClientNamespace),
			ServerNamespace:  optionalStringPtr(edge.ServerNamespace),
			ConnectionType:   optionalStringPtr(edge.ConnectionType),
			RequestRate:      edge.RequestRate,
			ErrorRate:        edge.ErrorRate,
			RequestCount:     edge.RequestCount,
			ErrorCount:       edge.ErrorCount,
			P95LatencyMs:     edge.P95LatencyMs,
			WindowSeconds:    edge.WindowSeconds,
			ObservedAt:       &observedAtStr,
		})
	}); err != nil {
		return sdk.Fact{}, err
	}

	clientNS := strings.TrimSpace(edge.ClientNamespace)
	serverNS := strings.TrimSpace(edge.ServerNamespace)
	connType := strings.TrimSpace(edge.ConnectionType)
	stableKey := stableFactKey(FactKindServiceGraphEdge, ctx.GenerationID, map[string]any{
		"source_instance_id": ctx.SourceInstanceID,
		"scope_id":           ctx.ScopeID,
		"client_service":     clientService,
		"server_service":     serverService,
		"client_namespace":   clientNS,
		"server_namespace":   serverNS,
		"connection_type":    connType,
	})
	recordID := clientService + "->" + serverService
	return observabilityFact(ctx, FactKindServiceGraphEdge, stableKey, payload, recordID), nil
}

func validateServiceGraphNumerics(edge ServiceGraphEdge) error {
	for name, val := range map[string]*float64{
		"request_rate":   edge.RequestRate,
		"error_rate":     edge.ErrorRate,
		"p95_latency_ms": edge.P95LatencyMs,
	} {
		if val == nil {
			continue
		}
		if math.IsNaN(*val) || math.IsInf(*val, 0) || *val < 0 {
			return fmt.Errorf("service graph edge %s must be finite and non-negative", name)
		}
	}
	for name, val := range map[string]*int64{
		"request_count": edge.RequestCount,
		"error_count":   edge.ErrorCount,
	} {
		if val != nil && *val < 0 {
			return fmt.Errorf("service graph edge %s must be non-negative", name)
		}
	}
	if edge.WindowSeconds != nil && *edge.WindowSeconds <= 0 {
		return fmt.Errorf("service graph edge window_seconds must be positive")
	}
	return nil
}

func optionalTimePtr(value time.Time) *string {
	if value.IsZero() {
		return nil
	}
	formatted := value.UTC().Format(time.RFC3339Nano)
	return &formatted
}
