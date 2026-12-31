# eshu-collector-prometheus-mimir

This collector reads active scrape targets (Prometheus) or allowlisted structural label metadata (Grafana Mimir), recording and alerting rules, active alerts, and optional `traces_service_graph_request_total` edges from a Prometheus or Mimir target, emitting six core observability fact kinds (`observability.source_instance`, `observability.observed_target`, `observability.observed_rule`, `observability.active_alert`, `observability.service_graph_edge`, and `observability.coverage_warning`). Within Eshu's context graph, it links live alert rules, recording rules, active alerts, and scraped targets to the services and workloads they monitor across the delivery supply chain. Raw time-series samples, PII, credentials, and non-allowlisted labels or annotations never enter facts.

```mermaid
flowchart LR
    A["Prometheus or Mimir API"] --> B["This collector"]
    B --> C["Eshu extension host"]
    C --> D["Eshu core"]
```

In words: the provider answers, this collector translates, the host validates, and core stores. One claim (one bounded unit of work) names one metric target, and the collector reads just that target. For full platform architecture and collector setup, see the [central Eshu documentation](https://github.com/eshu-hq/eshu/blob/main/docs/public/index.md).

## Pick this up if…

Pick it up when Eshu should know which scrape targets (or Mimir structural labels), recording or alerting rules, active alerts, and optional service-graph edges a Prometheus or Mimir instance truly serves right now.

Put it back down if you want arbitrary metric series, ad-hoc PromQL, or a replacement for either system. It reads up to 4 read-only GET endpoint patterns per claim (`/api/v1/targets` on Prometheus or `/api/v1/label/{name}/values` per discovery label on Mimir, plus `/api/v1/rules`, `/api/v1/alerts`, and optionally `/api/v1/query` when `collect_service_graph: true`), and it writes nothing to the provider.

## Local quickstart

[request.example.json](request.example.json) is a sanitized host request with placeholder values. Replace `base_url` in its `config.targets` entry (and the claim scope to match) with your Prometheus or Mimir endpoint (`https://` is required for non-loopback hosts; `http://` is permitted only on loopback), then run:

```bash
go run ./cmd/collector --sdk-stdio < request.example.json
```

One request in, one result out on stdout, plus a `seed` subcommand that stages the binary and manifest for the host init container. With the placeholder host the provider is unreachable, so the result reports a retryable failure instead of facts; against a reachable target it returns the collected facts. Deployment details live in [docs/guides/operations.md](docs/guides/operations.md).

## Required permissions and least-privilege token scopes

Every request this collector sends is a read-only HTTP `GET`. It never writes metrics, edits rules, or calls admin endpoints. Credentials come from environment variables at claim time and never appear in facts, logs, or status output:

| Config key | Header sent | Behavior |
| --- | --- | --- |
| `token_env` | `Authorization: Bearer <token>` | Optional env var name. Omit for unauthenticated in-cluster targets; inline tokens and HTTP Basic Auth are not supported. |
| `tenant_id` / `tenant_id_env` | `X-Scope-OrgID: <tenant_id>` | Optional multi-tenant Mimir or gateway header. `tenant_id_env` overrides literal `tenant_id` when set. |

If `token_env` or `tenant_id_env` is configured but resolves empty, the claim fails closed before any network call. An HTTP `401` or `403` from a provider endpoint yields a `partial` result with a `permission_hidden` coverage warning.

Grant the bearer token or gateway identity read-only `GET` access only to the endpoints your target uses (under any configured `path_prefix`):

| Provider | Read-only GET endpoints | Purpose |
| --- | --- | --- |
| Prometheus (`provider: prometheus`) | `/api/v1/targets?state=active`, `/api/v1/rules`, `/api/v1/alerts` | Active scrape targets, recording and alerting rules, and active alerts. |
| Mimir (`provider: mimir`) | `/api/v1/label/{name}/values`, `/api/v1/rules`, `/api/v1/alerts` | Allowlisted structural label metadata discovery, rules, and active alerts scoped to `X-Scope-OrgID`. |
| Either (optional) | `/api/v1/query` | Required only when `collect_service_graph: true` (queries `traces_service_graph_request_total` rate). |

Direct Grafana Cloud Hosted Prometheus/Mimir endpoints require HTTP Basic Auth (`<instance_id>:<token>`), not bare `Authorization: Bearer` plus `X-Scope-OrgID`. Reach them through an auth-terminating proxy or gateway that accepts Bearer auth and injects Basic Auth upstream using a token scoped to `metrics:read`. Full details are in [docs/reference/configuration.md](docs/reference/configuration.md).

## Reading map

| Your goal | Go to |
| --- | --- |
| see how targets and rules become facts | [docs/architecture/README.md](docs/architecture/README.md) |
| look up the emitted fact kinds | [docs/reference/facts.md](docs/reference/facts.md) |
| configure Prometheus and Mimir targets | [docs/reference/configuration.md](docs/reference/configuration.md) |
| inspect metrics, spans, and stderr log contracts | [docs/reference/telemetry.md](docs/reference/telemetry.md) |
| ship it, watch it, fix it | [docs/guides/operations.md](docs/guides/operations.md) |

Files you'll open along the way: [request.example.json](request.example.json), [config.example.yaml](config.example.yaml), [grant.example.json](grant.example.json), [manifest.yaml](manifest.yaml), and the [Dockerfile](Dockerfile).

## Related repos

- [eshu](https://github.com/eshu-hq/eshu): core and the extension host that runs this collector.
- [eshu-sdk](https://github.com/eshu-hq/eshu-sdk): the collector and fact-schema modules pinned here.
- [eshu-deploy](https://github.com/eshu-hq/eshu-deploy): deployment wiring for Eshu components.
- Central Eshu docs: [Documentation Home](https://github.com/eshu-hq/eshu/blob/main/docs/public/index.md), [Start Here](https://github.com/eshu-hq/eshu/blob/main/docs/public/start-here.md), [Collector and Reducer Readiness](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/collector-reducer-readiness.md), and the [Repository Map](https://github.com/eshu-hq/eshu/blob/main/REPOSITORIES.md).

## One difference to keep straight

Prometheus and Mimir share most of this collector, but not all of it. Prometheus targets read active scrape targets from `GET /api/v1/targets?state=active`. Mimir targets skip `/api/v1/targets` entirely (because Mimir doesn't expose scrape-target state) and instead run allowlisted structural label discovery via `GET /api/v1/label/{name}/values`, emitting a Mimir discovery `observability.observed_target` when allowlisted values are present. Both providers read rules (`GET /api/v1/rules`), active alerts (`GET /api/v1/alerts`), and optional service-graph edges (`GET /api/v1/query` when `collect_service_graph: true`). If a Mimir activation shows no scrape targets, that's the design talking, not a bug you need to chase.

Manifest version today is `0.2.0` for collector kind `prometheus_mimir`.
Exact SDK pins and the publish flow sit in [docs/guides/operations.md](docs/guides/operations.md).
If a fact kind ever changes, the manifest and [docs/architecture/README.md](docs/architecture/README.md) change together.

## Developing

Run `make ci` before you push, and run the offline producer-fixture conformance check directly with:

```bash
go test ./... -run TestProducerFixtureConformance -count=1
```

[docs/guides/operations.md](docs/guides/operations.md) has the full local test, lint, and image build rundown near the end.

## Contributing, security, license

Contributions start at [CONTRIBUTING.md](CONTRIBUTING.md). The license is MIT, see [LICENSE](LICENSE). Report security problems privately through [GitHub Private Vulnerability Reporting](https://github.com/eshu-hq/eshu/security/advisories/new); see the [organization security policy](https://github.com/eshu-hq/.github/blob/main/SECURITY.md). Do not open a public issue for a vulnerability.
