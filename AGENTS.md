# Agent Instructions

This repository holds the standalone Eshu Prometheus-Mimir collector (`github.com/eshu-hq/eshu-collector-prometheus-mimir`).

## Architecture and boundaries

- The collector runs under the Eshu component-extension host (`--sdk-stdio` process runner) and provides a `seed` subcommand for init-container staging.
- Import boundary: `boundary_test.go` enforces that this repository imports only published `eshu-sdk` modules (`collector`, `factschema`, `otel`, `runtimecontract`), OpenTelemetry (`go.opentelemetry.io/otel/...`), `github.com/go-logr/logr`, `gopkg.in/yaml.v3`, and the Go standard library. Never add `replace` directives to `go.mod` or import Eshu core internals or sibling collectors.
- Keep `manifest.yaml`, `contract.go`, `grant.example.json`, `telemetry.go`, and `docs/reference/` in lockstep.

## Telemetry and safety invariants

- `stdout` carries exactly one JSON `collector.Result` document per claim; never write logs or diagnostics to `stdout`.
- `stderr` carries canonical trace-correlated JSON `slog` lines only, using closed reason codes (`Reason*` in `telemetry.go`). Never echo raw untrusted inputs (`protocol_version`, flags, args), raw URLs, tokens, tenants, `OTEL_EXPORTER_OTLP_ENDPOINT`, or raw `err.Error()` from `BootstrapCollector`, `RequireProtocol`, `os.Open`, or HTTP clients.
- All seven `eshu_dp_prometheus_mimir_*` metrics and both spans (`prometheus_mimir.observe`, `prometheus_mimir.fetch`) enforce explicit `switch` closed-set allowlists on every label and attribute.
- `eshu_dp_prometheus_mimir_fetch_duration_seconds` must always configure `metric.WithExplicitBucketBoundaries(FetchDurationBuckets()...)` (seconds, never OTEL millisecond defaults).
- Enforce `MaxResultBytes` after attaching `Result.Telemetry`; if telemetry pushes the encoded result over budget, drop `result.Telemetry = nil` and log a bounded `WARN` (`telemetry_dropped_byte_cap`) so facts survive.
- Always pass `context.WithoutCancel(ctx)` to `CollectTelemetry` and `Shutdown`.

## Local verification

- Every `.go` file (including tests) must carry the MIT SPDX header (`// SPDX-License-Identifier: MIT` / `// Copyright (c) 2026 eshu-hq`), stay `<= 500` lines, and contain zero `//nolint` directives.
- Run `make ci` (vet, `golangci-lint`, `gofumpt` diff, `go mod tidy -diff`, 500-line cap, tests, `-race`, and coverage floor `94.7%`) before committing or pushing. Never weaken coverage floors or tests.
