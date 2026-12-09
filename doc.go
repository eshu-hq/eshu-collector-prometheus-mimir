// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

// Package collector is the Eshu Prometheus-Mimir collector, extracted from
// the Eshu core repository (eshu-hq/eshu#8864, part of epic #6707).
//
// It runs through the Eshu component-extension host with the process runner:
// the host writes one bounded collector-sdk/v1alpha1 request to stdin and
// reads one result from stdout. A claim names one metric source scope; the
// collector reads bounded Prometheus-compatible metadata (targets on
// Prometheus, allowlisted label discovery on Mimir, rules and active alerts
// on both providers, and optional service-graph edges) and emits the six core
// observability kinds at schema 1.0.0. It is pre-release and holds no
// producer authority until its reviewed cutover.
//
// Boundary: this package imports only the published eshu-sdk modules
// (github.com/eshu-hq/eshu-sdk/collector,
// github.com/eshu-hq/eshu-sdk/factschema), the standard library, and its own
// internal helpers. It never imports go/internal, another collector
// implementation, or any core Postgres, graph, queue, lease, reducer, API,
// MCP, or workflow handle; the import-boundary test enforces this. The host,
// not this package, builds the core fact envelope, validates the result, and
// owns claims and commits.
//
// Structural redaction: sanitized PromQL expressions, extracted metric and
// structural label-matcher references, allowlisted low-cardinality labels and
// annotations, sanitized URLs (userinfo, query, and fragment stripped), active
// alerts, and optional service-graph rates are emitted alongside legacy
// presence flags and SHA-256 fingerprints. Metric PII, non-allowlisted labels
// and annotations, raw URL credentials, tenant IDs, target lastError messages,
// and bearer tokens never enter facts, source URIs, logs, or statuses.
// Credentials resolve from environment variables named in the activation
// config and never enter facts, source URIs, logs, or statuses.
package collector
