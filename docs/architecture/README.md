# Architecture

Prometheus and Mimir speak nearly the same dialect, so one collector handles both. It reads active scrape targets on Prometheus, allowlisted structural label values on Mimir, rules and active alerts on both, and optional service-graph rates when enabled, then reports the shape of your observability surface. Raw time-series samples, PII, credentials, and non-allowlisted labels or annotations stay home.

## The lay of the land

Provider API into this collector, collector into the extension host, host into Eshu core. The host hands over one claim, validates the result, and owns claims and commits. Core owns admission, projection, and persistence. This collector minds the provider conversation and the translation into facts.

## One claim's journey

```mermaid
sequenceDiagram
    participant Host as Extension host
    participant Col as Collector
    participant Proxy as Auth proxy (Grafana Cloud)
    participant API as Prometheus / Mimir
    Host->>Col: claim + config (stdin)
    Col->>Col: resolve token_env, tenant_id_env, check grant
    Col->>Proxy: Bearer + optional X-Scope-OrgID
    alt provider == prometheus
        Proxy->>API: GET /api/v1/targets?state=active
    else provider == mimir
        Proxy->>API: GET /api/v1/label/{name}/values
    end
    Proxy->>API: GET /api/v1/rules, /api/v1/alerts
    opt collect_service_graph == true
        Proxy->>API: GET /api/v1/query (service graph)
    end
    API-->>Col: metadata (metrics:read)
    Col-->>Host: Result on stdout (facts + warnings)
```

Direct Grafana Cloud Hosted Prometheus/Mimir endpoints require HTTP Basic Auth (`<instance_id>:<token>`), so place an auth-terminating proxy that accepts Bearer tokens in front of this collector.

The claim names a scope, config resolves that scope to one target, and credentials resolve from the environment before any network call. Prometheus targets get asked for active scrape targets (`GET /api/v1/targets?state=active`). Mimir targets skip `/api/v1/targets` (because Mimir exposes no scrape-target state) and instead run allowlisted structural label discovery (`GET /api/v1/label/{name}/values`, one request per discovery label). Both providers then get asked for rules (`GET /api/v1/rules`) and active alerts (`GET /api/v1/alerts`), and optionally service-graph rates (`GET /api/v1/query`) when `collect_service_graph: true` — up to 4 read-only GET endpoint patterns per claim. A failed claim emits no facts at all, so you never have to wonder whether a result is half one thing and half another.

## Facts you'll receive

This table mirrors the `emittedFacts` in `manifest.yaml`. Keep them in step: update both, or neither. Every kind carries schema `1.0.0` and confidence `reported`, meaning the provider reported it directly.

| Fact kind | One per… | Provider read behind it |
| --- | --- | --- |
| `observability.source_instance` | configured metric target | your config entry |
| `observability.observed_target` | live scrape target (Prometheus) or allowlisted structural label discovery (Mimir) | `GET /api/v1/targets?state=active` or `GET /api/v1/label/{name}/values` |
| `observability.observed_rule` | live recording or alerting rule with sanitized PromQL, metric/label refs, and allowlisted metadata | `GET /api/v1/rules` |
| `observability.active_alert` | live firing or pending alert with allowlisted labels/annotations | `GET /api/v1/alerts` |
| `observability.service_graph_edge` | optional runtime service-to-service call edge (`collect_service_graph: true`) | `GET /api/v1/query` (`traces_service_graph_request_total`) |
| `observability.coverage_warning` | gap worth knowing about | any read above that hit a wall |

Warnings cover hidden data, unsupported endpoints, throttling, truncation, and stale evidence. You get facts plus warnings for those, because most of the picture still beats none of it.

The structural redaction line is firm. Sanitized PromQL expressions (non-allowlisted label matchers and comments redacted), extracted metric and structural label-matcher references, allowlisted low-cardinality labels and annotations, sanitized URLs (userinfo, query parameters, and fragments stripped), active alerts, and optional service-graph rates are emitted alongside legacy SHA-256 fingerprints and presence flags. Metric PII, non-allowlisted labels and annotations, credentials in scrape/generator/runbook URLs, target error text, tenant IDs, and bearer tokens never enter a fact.

## Lines it draws

This collector never writes to Prometheus or Mimir and never stores raw time-series samples. It holds no Postgres, graph, queue, lease, reducer, API, or MCP handle, and it never imports Eshu core internals. `boundary_test.go` enforces that boundary on every test run. MCP, by the way, is a separate Eshu surface entirely, so don't look for query tools here. The collector doesn't build the durable envelope or commit facts either. And it never asks Mimir for `/api/v1/targets` — it uses allowlisted label discovery on Mimir instead. That last one sounds small until you've debugged a collector that did.

Parity evidence lives in `testdata/` alongside the parity tests, if you ever need to prove this extraction still behaves like the producer it came from. Regenerate fixtures only from their original source, never from this package's own output. That way lies self-fulfilling tests.
