# eshu-collector-prometheus-mimir

This collector asks a Prometheus or Grafana Mimir target what it is scraping (or which allowlisted structural labels Mimir knows), which recording and alerting rules it is running, which alerts are active, and optionally which service-graph edges `traces_service_graph_request_total` reports. It turns the answers into six core observability fact kinds (`observability.source_instance`, `observability.observed_target`, `observability.observed_rule`, `observability.active_alert`, `observability.service_graph_edge`, and `observability.coverage_warning`) for Eshu. Raw time-series data, PII, credentials, and non-allowlisted labels or annotations never enter facts.

```mermaid
flowchart LR
    A["Prometheus or Mimir API"] --> B["This collector"]
    B --> C["Eshu extension host"]
    C --> D["Eshu core"]
```

In words: the provider answers, this collector translates, the host validates, and core stores. One claim (one bounded unit of work) names one metric target, and the collector reads just that target.

## Pick this up if…

Pick it up when Eshu should know which scrape targets (or Mimir structural labels), recording or alerting rules, active alerts, and optional service-graph edges a Prometheus or Mimir instance truly serves right now.

Put it back down if you want arbitrary metric series, ad-hoc PromQL, or a replacement for either system. It reads up to 4 read-only GET endpoint patterns per claim (`/api/v1/targets` on Prometheus or `/api/v1/label/{name}/values` per discovery label on Mimir, plus `/api/v1/rules`, `/api/v1/alerts`, and optionally `/api/v1/query` when `collect_service_graph: true`), and it writes nothing to the provider.

## Local quickstart

[request.example.json](request.example.json) is a sanitized host request with placeholder values. Replace `base_url` in its `config.targets` entry (and the claim scope to match) with your Prometheus or Mimir endpoint, then run:

```bash
go run ./cmd/collector --sdk-stdio < request.example.json
```

One request in, one result out on stdout, plus a `seed` subcommand that stages the binary and manifest for the host init container. With the placeholder host the provider is unreachable, so the result reports a retryable failure instead of facts; against a reachable target it returns the collected facts. Deployment details live in [docs/guides/operations.md](docs/guides/operations.md).

## Authentication

The collector only sends the headers its config names, over read-only GET requests:

- `token_env` names an environment variable whose value is sent as `Authorization: Bearer <token>`. Omit it for credential-free targets. There is no inline-token or basic-auth option.
- `tenant_id` (or `tenant_id_env`, which wins when set) is sent as `X-Scope-OrgID: <tenant_id>`, for multi-tenant Mimir or gateways expecting that header.

Give the token the minimum read-only access these endpoints need: `GET /api/v1/targets?state=active` (Prometheus), `GET /api/v1/label/{name}/values` (Mimir), `GET /api/v1/rules`, `GET /api/v1/alerts`, and `GET /api/v1/query` only when `collect_service_graph: true`. Direct Grafana Cloud Hosted Prometheus/Mimir endpoints expect HTTP Basic Auth (`<instance_id>:<token>`), not bare `Authorization: Bearer` plus `X-Scope-OrgID`, so reach them through an auth-terminating gateway/proxy that accepts the bearer token and translates/injects Basic Auth upstream; the upstream token needs the `metrics:read` access-policy scope. Full details are in [docs/reference/configuration.md](docs/reference/configuration.md).

## Reading map

| Your goal | Go to |
| --- | --- |
| see how targets and rules become facts | [docs/architecture/README.md](docs/architecture/README.md) |
| look up the emitted fact kinds | [docs/reference/facts.md](docs/reference/facts.md) |
| configure Prometheus and Mimir targets | [docs/reference/configuration.md](docs/reference/configuration.md) |
| ship it, watch it, fix it | [docs/guides/operations.md](docs/guides/operations.md) |

Files you'll open along the way: [request.example.json](request.example.json), [config.example.yaml](config.example.yaml), [grant.example.json](grant.example.json), [manifest.yaml](manifest.yaml), and the [Dockerfile](Dockerfile).

## Related repos

- [eshu](https://github.com/eshu-hq/eshu): core and the extension host that runs this collector.
- [eshu-sdk](https://github.com/eshu-hq/eshu-sdk): the collector and fact-schema modules pinned here.
- [eshu-deploy](https://github.com/eshu-hq/eshu-deploy): deployment wiring for Eshu components.
- [Collector and Reducer Readiness](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/collector-reducer-readiness.md), [Start Here](https://github.com/eshu-hq/eshu/blob/main/docs/public/start-here.md), and the 31-repo [Repository Map](https://github.com/eshu-hq/eshu/blob/main/REPOSITORIES.md).

## One difference to keep straight

Prometheus and Mimir share most of this collector, but not all of it. Prometheus targets read active scrape targets from `GET /api/v1/targets?state=active`. Mimir targets skip `/api/v1/targets` entirely (because Mimir doesn't expose scrape-target state) and instead run allowlisted structural label discovery via `GET /api/v1/label/{name}/values`, emitting a Mimir discovery `observability.observed_target` when allowlisted values are present. Both providers read rules (`GET /api/v1/rules`), active alerts (`GET /api/v1/alerts`), and optional service-graph edges (`GET /api/v1/query` when `collect_service_graph: true`). If a Mimir activation shows no scrape targets, that's the design talking, not a bug you need to chase.

Manifest version today is `0.1.3` for collector kind `prometheus_mimir`.
Exact SDK pins and the publish flow sit in [docs/guides/operations.md](docs/guides/operations.md).
If a fact kind ever changes, the manifest and [docs/architecture/README.md](docs/architecture/README.md) change together.

## Developing

Run `make ci` before you push. [docs/guides/operations.md](docs/guides/operations.md) has the full rundown near the end.

## Contributing, security, license

Contributions start at [CONTRIBUTING.md](CONTRIBUTING.md). The license is MIT, see [LICENSE](LICENSE). Report security problems privately through [GitHub Private Vulnerability Reporting](https://github.com/eshu-hq/eshu/security/advisories/new); see the [organization security policy](https://github.com/eshu-hq/.github/blob/main/SECURITY.md). Do not open a public issue for a vulnerability.
