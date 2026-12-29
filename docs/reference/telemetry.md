# Telemetry reference

This collector uses `github.com/eshu-hq/eshu-sdk/otel` (`BootstrapCollector`) to wire in-process OpenTelemetry metrics, distributed tracing, and canonical structured JSON logging for every `--sdk-stdio` claim invocation. The `seed` subcommand does not initialize telemetry.

## Stdout and stderr contract

- **`stdout`**: carries exactly one JSON `collector.Result` document terminated by a newline. No log lines, warnings, or OTEL diagnostics ever write to `stdout`.
- **`stderr`**: carries canonical trace-correlated JSON `slog` records (`timestamp`, `severity_text`, `severity_number`, `trace_id`, `span_id`, `service_name`, `service_namespace`, `component`, `runtime_role`, `message`, and a closed-set `reason` code). Raw error text from `BootstrapCollector`, `RequireProtocol`, HTTP transport errors, or `OTEL_EXPORTER_OTLP_ENDPOINT` is never echoed on `stderr`. Global OTEL diagnostics are silenced via a no-op `otel.ErrorHandler` and `logr.Discard()`.

## W3C trace context propagation

At claim start, `BootstrapCollector` extracts W3C Trace Context in this order:

1. `request.trace_context` (`traceparent` and optional `tracestate`) when provided in the stdin JSON request.
2. `TRACEPARENT` and `TRACESTATE` process environment variables when `request.trace_context` is absent.

All spans and canonical `stderr` log lines inherit the extracted parent trace context.

## Spans

| Span name | Scope | Parent | Bounded attributes | Failure handling |
| --- | --- | --- | --- | --- |
| `prometheus_mimir.observe` | One claimed Prometheus or Mimir observation (`Handler.Handle`) | Host W3C trace context | `provider`, `status_class` | Sets `codes.Error` with a closed-set failure class (`auth_denied`, `rate_limited`, `retryable`, `terminal`, `invalid_config`, `stale_claim`, `grant_denied`, `collector_kind_mismatch`, or `canceled`) |
| `prometheus_mimir.fetch` | One bounded Prometheus-compatible REST read (`HTTPClient.doJSON`) | `prometheus_mimir.observe` | `provider`, `operation`, `status_class` | Sets `codes.Error` with a closed-set failure class on transport, timeout, cancellation, or provider API errors |

Optional OTLP span export activates only when `OTEL_EXPORTER_OTLP_ENDPOINT` is set (`OTEL_EXPORTER_OTLP_PROTOCOL`: `grpc` or `http/protobuf`; `OTEL_EXPORTER_OTLP_INSECURE`: `true` for cleartext bare `host:port`). Shutdown flushes within `DefaultCollectorShutdownTimeout` (`500ms`) under `context.WithoutCancel(ctx)` and is always non-fatal so exporter outages cannot fail a claim.

## Metrics

Every metric uses the `eshu_dp_prometheus_mimir_` prefix declared in [manifest.yaml](../../manifest.yaml). Metrics are recorded into an in-process `sdkmetric.ManualReader`, converted with `CollectorRuntime.CollectTelemetry(context.WithoutCancel(ctx))`, and relayed to the host in `Result.Telemetry`.

| Metric name | OTEL instrument | Unit | Explicit buckets | Closed-set labels | Description |
| --- | --- | --- | --- | --- | --- |
| `eshu_dp_prometheus_mimir_fetch_duration_seconds` | `Float64Histogram` | `s` | `0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60` | `provider`, `status_class` | Observed REST metadata fetch duration in seconds |
| `eshu_dp_prometheus_mimir_provider_requests_total` | `Int64Counter` | — | — | `provider`, `status_class` | Bounded Prometheus/Mimir REST requests |
| `eshu_dp_prometheus_mimir_facts_emitted_total` | `Int64Counter` | — | — | `provider`, `fact_kind` | Emitted observability facts by fact kind |
| `eshu_dp_prometheus_mimir_rate_limited_total` | `Int64Counter` | — | — | `provider` | Provider responses hitting HTTP 429 rate limiting |
| `eshu_dp_prometheus_mimir_retries_total` | `Int64Counter` | — | — | `provider` | Bounded HTTP retry attempts |
| `eshu_dp_prometheus_mimir_redactions_total` | `Int64Counter` | — | — | `provider`, `reason` | Redactions applied (`metadata_redacted`, `tenant`) |
| `eshu_dp_prometheus_mimir_stale_total` | `Int64Counter` | — | — | `provider` | Targets and rules older than `stale_after` |

### Strict closed-set label allowlists

All metric labels and span attributes pass through explicit `switch` allowlists in [telemetry.go](../../telemetry.go):

- `provider`: `prometheus`, `mimir`, `unknown`
- `status_class`: `ok`, `partial`, `permission_hidden`, `unsupported`, `canceled`, `auth_denied`, `rate_limited`, `retryable`, `terminal`, `invalid_config`, `stale_claim`, `grant_denied`, `collector_kind_mismatch`, `other`
- `fact_kind`: the six declared `observability.*` fact kinds in [manifest.yaml](../../manifest.yaml), `other`
- `reason` (redactions): `metadata_redacted`, `tenant`
- `operation` (fetch span): `list_targets`, `list_label_values`, `list_rules`, `list_alerts`, `query_service_graph`, `unknown`

Target URLs, scrape URLs, endpoints, PromQL queries, tenant IDs, label values, bearer tokens, and raw error strings never appear in metric labels, span attributes, or stderr logs.

## Result byte cap and cancellation safety

- **Post-telemetry byte cap**: `MaxResultBytes` (64 MiB, aligned with the host `process.stdout_limit_bytes` default) is enforced *after* attaching `Result.Telemetry`. If attaching `Result.Telemetry` pushes the encoded result over the byte cap, `Result.Telemetry` is dropped (`nil`), a bounded canonical `WARN` (`reason: "telemetry_dropped_byte_cap"`) is written to `stderr`, and the facts survive intact. If facts alone exceed `MaxResultBytes`, the command fails closed with zero bytes on `stdout`.
- **Cancel-safe collect and shutdown**: Both `CollectTelemetry` and `Shutdown` execute with `context.WithoutCancel(ctx)`, so a canceled claim still snapshots pre-cancellation metrics and flushes spans without dropping trace context.
- **Bootstrap degradation**: If `BootstrapCollector` fails (for example due to an invalid `OTEL_EXPORTER_OTLP_ENDPOINT`), the collector logs a bounded canonical `WARN` (`reason: "otel_bootstrap_failed"` without echoing the endpoint), falls back to a local `ManualReader` meter provider and no-export tracer provider, and completes the claim normally.
