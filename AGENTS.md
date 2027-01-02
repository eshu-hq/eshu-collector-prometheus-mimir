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

## Shared Dependencies & Anti-Duplication (eshu-sdk & eshu-parser)

- **Current shared modules in `go.mod`:** `github.com/eshu-hq/eshu-sdk/collector`, `github.com/eshu-hq/eshu-sdk/factschema`, `github.com/eshu-hq/eshu-sdk/otel`, `github.com/eshu-hq/eshu-sdk/runtimecontract`.
- **Pull as needed — never add unused deps, never reinvent:** only add a module to `go.mod` when this repository actually needs that capability, and consume the canonical module instead of writing local substitutes:
  - OpenTelemetry, Prometheus, W3C trace propagation, canonical stderr JSON logs (sanitized OTEL SDK errors): `github.com/eshu-hq/eshu-sdk/otel` (`BootstrapService`, `BootstrapCollector`)
  - Collector stdio protocol, `cli`, `result`, paging, streaming, scope cursors, SSRF HTTP transport, URL/value redaction, conformance: `github.com/eshu-hq/eshu-sdk/collector` (and `eshu-sdk/collectorpack` for declarative HTTP packs)
  - Typed fact payloads, JSON Schemas, `StableID`, `docfacts`, fixtures: `github.com/eshu-hq/eshu-sdk/factschema`
  - Shared runtime/auth, truth, scope, query contracts, telemetry constants, `redact`, `exactdeadcode`: `github.com/eshu-hq/eshu-sdk/runtimecontract`
  - `{data, truth, error}` wire envelopes, `httpwire.EnvelopeMIME`, `resultshape`, `codegraph` DTOs: `github.com/eshu-hq/eshu-sdk/wirecontract` (never deprecated `eshu-sdk/apicontract`)
  - Pure-Go analysis engines (`cfg`, `taint`, `summary`, `valueflow`), fingerprints, TOML/manifest/Terraform classifiers & provider schemas: `github.com/eshu-hq/eshu-sdk/parsercontract`, `github.com/eshu-hq/eshu-sdk/terraformschema`
  - Full tree-sitter/HCL/IaC/Dockerfile/lockfile/SCIP parsing (requires CGO): `github.com/eshu-hq/eshu-parser`
  - Rule packs, extension registry index, alpha reducer plugins, `workflow.v1` protocol: `eshu-sdk/rulepack`, `eshu-sdk/registry`, `eshu-sdk/reducer`, `eshu-sdk/workflowv1`
- **Repo boundaries & enforcement:** Pure-Go (`CGO_ENABLED=0`) boundary: never import CGO `github.com/eshu-hq/eshu-parser`, `github.com/tree-sitter/*`, or `go-sitter-forest` directly; use pure-Go `eshu-sdk/parsercontract` / `eshu-sdk/terraformschema` when parser contracts or provider schemas are needed. `shared_deps_boundary_test.go` scans non-test Go files only (`*_test.go` exempt) and runs under the `test` and `race` CI lanes (while `boundary` runs `TestImportBoundaryRejectsCoreAndCrossCollectorImports`). Pulling any additional `eshu-sdk/*` module also requires updating `allowedImportPrefixes` in `boundary_test.go`, and `github.com/eshu-hq/eshu-mcp/localmcp` is outside this standalone collector's allowlist. Enforced mechanically by `shared_deps_boundary_test.go` (non-test Go files only; stdlib AST check banning deprecated `eshu-sdk/apicontract`, direct `go.opentelemetry.io/otel/exporters/*` or `sdk{metric,trace}.New*Provider` setup outside `eshu-sdk/otel`, direct `tree-sitter` / `go-sitter-forest` imports, and CGO `github.com/eshu-hq/eshu-parser` imports). Count-ratcheted legacy files (no new violations permitted; see inline migration references in the boundary test): `cmd/collector/telemetry.go` (2 legacy OTEL provider setup).
