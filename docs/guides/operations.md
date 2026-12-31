# Operating the Prometheus-Mimir collector

Running this collector is mostly a matter of getting the binary and manifest to the host, then reading result states with confidence. One difference from its siblings catches people out, so we'll put it up front where you can't miss it.

## How the host runs it

The extension host uses its `process` runner. One `collector-sdk/v1alpha1` Request arrives on stdin, the collector reads the target the claim names, and one Result leaves on stdout. No arguments (or `--sdk-stdio`) serves one claim. A second mode, `collector seed --dest DIR`, stages the binary and manifest for the host init container.

```bash
go run ./cmd/collector --sdk-stdio < request.example.json
```

[request.example.json](../../request.example.json) is a sanitized example request; point its `base_url` at a real Prometheus or Mimir endpoint (and keep the claim scope matching the target's `scope_id`) to collect real facts.

## Transport security (HTTPS rollout)

`targets[].base_url` requires `https://` for all non-loopback hosts. Cleartext `http://` is permitted only for loopback hosts (`localhost`, `127.0.0.0/8`, `::1`), such as local development or a loopback TLS-terminating sidecar proxy. Before upgrading an existing deployment whose activation points at a non-loopback `http://` endpoint, switch `base_url` to `https://` (or route through a loopback sidecar proxy) so client construction does not fail closed.

## Authentication

Provider credentials are environment references in the activation config, resolved at claim time and never logged, persisted, or emitted in facts:

- `token_env` sends `Authorization: Bearer <token>` on every provider request. Omit it for credential-free targets; there is no inline-token or basic-auth option.
- `tenant_id` / `tenant_id_env` sends `X-Scope-OrgID: <tenant>` on every provider request (`tenant_id_env` wins when set), for multi-tenant Mimir or gateways expecting that header.

Scope the token to read-only access to the endpoints this collector calls: `GET /api/v1/targets?state=active` (Prometheus), `GET /api/v1/label/{name}/values` (Mimir), `GET /api/v1/rules`, `GET /api/v1/alerts`, and `GET /api/v1/query` only when `collect_service_graph: true`. Direct Grafana Cloud Hosted Prometheus/Mimir endpoints expect HTTP Basic Auth (`<instance_id>:<token>`), not bare `Authorization: Bearer` plus `X-Scope-OrgID`, so reach them through an auth-terminating gateway/proxy that accepts Bearer auth and translates/injects Basic Auth upstream; the upstream credential needs the `metrics:read` access-policy scope. A `401`/`403` from the provider surfaces as a partial result with a permission-hidden coverage warning; a token or tenant variable named in config that resolves to nothing fails the claim closed before any network call.

## The image, and its seed subcommand

The `Dockerfile` builds one static binary at `/usr/local/bin/collector` on a distroless base with no shell, running as user `65532:65532`. The entrypoint is `/usr/local/bin/collector --sdk-stdio`, so the image serves a claim the moment you feed it stdin.

The binary also carries a `seed` subcommand for the component-extension host init container: `collector seed --dest DIR [--image-ref REF]` copies this binary and the embedded `manifest.yaml` into `DIR` (which it creates), so the host can install and enable the component. `--image-ref` is provenance logging only; the deployment side still owns how the binary and manifest reach the component home. The image-publish workflow mentions copying the published digest into an activation's `seed.image` key, and that key is host-side config, not something this binary parses.

Manifest identity: `dev.eshu.collector.prometheus-mimir`, version `0.2.0`, collector kind `prometheus_mimir`, platform `linux/amd64`, compatible core `>=0.0.5 <0.2.0`. The manifest's artifact image carries an all-zero placeholder digest. Use the digest from the publish job summary for anything real.

## Result states, translated

You'll meet four states, and each one suggests a different next move:

- `complete`: every read for the claimed target finished cleanly. Carry on.
- `partial`: facts plus coverage warnings, for endpoints the target hid from you or doesn't support. Useful data, honest caveats.
- `retryable`: try again later. Rate limits, transport errors, `5xx` responses, and stale claims land here.
- `terminal`: stop and fix. Permission failures, `bad_data` responses from the provider API, invalid config, a denied grant, or the wrong collector kind.

A failed claim emits no facts, which keeps your reasoning simple. Statuses carry a bounded failure class and counts only, never a provider body, a token, a tenant ID, or a scrape URL.

Telemetry is bootstrapped per claim via `eshu-sdk/otel` (`BootstrapCollector`). Names live in `telemetry.go` so the host, dashboards, and this collector share one vocabulary: spans `prometheus_mimir.observe` and `prometheus_mimir.fetch`, plus seven metrics under `eshu_dp_prometheus_mimir_` (the prefix `manifest.yaml` declares) relayed in `Result.Telemetry`. Canonical trace-correlated JSON logs go to `stderr` only, while `stdout` stays pure single-document JSON `Result`. The binary itself exposes no HTTP `/metrics` port. Full metric, span, bucket, and redaction details live in [docs/reference/telemetry.md](../reference/telemetry.md).

## Troubleshooting

Symptom first, cause second. That's how these usually unfold:

- Everything fails terminal right after a config edit. Check for borrowed keys from sibling examples, especially a `limits` stanza or `max_result_bytes`. Unknown keys fail closed here.
- Prometheus targets look fine but Mimir shows no scrape targets. That's correct behavior, not a bug. Mimir never calls `/api/v1/targets`; instead it runs allowlisted `/api/v1/label/{name}/values` discovery (emitting a discovery `observability.observed_target` when values are returned), alongside `/api/v1/rules`, `/api/v1/alerts`, and optional `/api/v1/query`.
- A target you disabled now errors like an unconfigured scope. Also by design. Disabled targets never get a client, so their claims have nowhere to land.
- Results keep coming back partial with hidden or unsupported warnings. Look at what the credential can actually see across the up to 4 read-only GET endpoint patterns per claim (`/api/v1/targets` on Prometheus or `/api/v1/label/{name}/values` per discovery label on Mimir, `/api/v1/rules`, `/api/v1/alerts`, and optional `/api/v1/query`), and confirm the target serves them under the configured `path_prefix`. A path prefix slip shows up exactly like this.
- Grants deny claims at activation time. Compare your grant registry against [grant.example.json](../../grant.example.json) for scope, version, and schema. One stale version string is enough.

When in doubt, run the collector locally against the same config with a recorded request. The result JSON tells you the state and class, and that's usually enough to pick a lane.

## Build, test, and release

```bash
make ci          # lint + test + race
make lint        # vet, golangci-lint, format diff, tidy diff, 500-line cap
make test        # go build ./... and go test ./... -count=1
make race        # race tests plus the coverage floor (94.7%)
make actionlint  # workflow lint
docker build -t eshu-collector-prometheus-mimir:local .
```

CI in `.github/workflows/ci.yml` is the authority, and `make ci` mirrors it locally. [CONTRIBUTING.md](../../CONTRIBUTING.md) spells out the local-checks contract if you want the fine print.

Images publish from `.github/workflows/image-publish.yml`. Note the name, because this repo has no `release.yml`. Pushes to `main` and version tags publish, pull requests publish nothing, and the workflow deploys nothing. A `main` push produces moving `main`, `latest`, and `sha-<long-sha>` tags on GHCR under the repository name. A version tag must look like `vMAJOR.MINOR.PATCH[-prerelease]`, match the manifest version check in the workflow, and point at the protected `main` head. Copy the digest from the job summary into your activation. The workflow signs and attests the image, and you'd do well to read its current steps before your runbook leans on the details.

## SDK pins

Exact pins from `go.mod`, with no `replace` directives and no `go.work`. The file wins if this page ever lags behind.

| Module | Pin |
| --- | --- |
| `github.com/eshu-hq/eshu-sdk/collector` | `v0.6.1-0.20261231031356-9fb3a9305f32` |
| `github.com/eshu-hq/eshu-sdk/factschema` | `v0.4.0` |
| `github.com/eshu-hq/eshu-sdk/otel` | `v0.1.0` |
| `github.com/eshu-hq/eshu-sdk/runtimecontract` | `v0.5.0` |
| `gopkg.in/yaml.v3` | `v3.0.1` |

Go version in `go.mod`: `1.26.12`.
