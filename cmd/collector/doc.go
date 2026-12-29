// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

// Command collector is the Eshu Prometheus-Mimir collector binary.
//
// With no arguments (or --sdk-stdio) it serves one claim through the
// component-extension host process runner: it reads one bounded
// collector-sdk/v1alpha1 request from stdin, initializes OpenTelemetry via
// eshu-sdk/otel (W3C trace propagation, in-process ManualReader metrics
// relayed in Result.Telemetry, optional OTLP span export, and canonical
// trace-correlated JSON logs on stderr), and writes one single-document JSON
// result to stdout.
// The seed subcommand stages this binary and the embedded component manifest
// into the host init container directory.
package main
