# cmd/collector

Executable entrypoint for the Eshu Prometheus-Mimir collector.

## Modes

- **Claim execution (default or `--sdk-stdio`)**: reads one bounded `collector-sdk/v1alpha1` JSON request from `stdin`, bootstraps OpenTelemetry via `eshu-sdk/otel` (`BootstrapCollector`), executes `collector.Handler.Handle`, attaches the `ManualReader` telemetry snapshot to `Result.Telemetry` (enforcing `MaxResultBytes` with telemetry-drop fallback so facts survive), writes one JSON `collector.Result` to `stdout`, and emits canonical trace-correlated JSON `slog` lines to `stderr`.
- **Init-container staging (`seed`)**: delegates to `github.com/eshu-hq/eshu-sdk/collector/seed` to stage the collector binary and embedded `manifest.yaml` into `--dest`.

See [docs/reference/telemetry.md](../../docs/reference/telemetry.md) and [docs/guides/operations.md](../../docs/guides/operations.md) for wire, tracing, logging, and deployment details.
