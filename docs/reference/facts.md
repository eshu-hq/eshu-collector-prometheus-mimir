# Facts reference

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

The structural redaction line is firm. Metric PII, non-allowlisted labels and annotations, credentials in scrape/generator/runbook URLs, target error text, tenant IDs, and bearer tokens never enter a fact. Sanitized PromQL redacts non-allowlisted label matchers and comments, sanitized URLs strip userinfo, query parameters, and fragments, and legacy SHA-256 fingerprints remain alongside the structured fields.

## SDK pins

Exact pins from `go.mod`, with no `replace` directives and no `go.work`. The file wins if this page ever lags behind.

| Module | Pin |
| --- | --- |
| `github.com/eshu-hq/eshu-sdk/collector` | `v0.5.0` |
| `github.com/eshu-hq/eshu-sdk/factschema` | `v0.2.0` |
| `github.com/eshu-hq/eshu-sdk/otel` | `v0.1.0` |
| `github.com/eshu-hq/eshu-sdk/runtimecontract` | `v0.5.0` |
| `gopkg.in/yaml.v3` | `v3.0.1` |

Go version in `go.mod`: `1.26.12`.

The manifest ([manifest.yaml](../../manifest.yaml)) stays the source of truth for this list. If a fact kind ever changes, the manifest and this page change together.
