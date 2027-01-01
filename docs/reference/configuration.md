# Configuring the Prometheus-Mimir collector

The host reads your activation file. `host` and `process` configure the host itself, while everything under `config` comes to this collector. [config.example.yaml](../../config.example.yaml) shows one Prometheus target and one Mimir target side by side with placeholder values, which makes it a handy starting point even if you only run one provider.

A word on identity before you fill anything in. Scope and instance IDs are baked into every stable fact key. If this activation replaces an existing metric feed, keep `targets[].scope_id`, `targets[].instance_id`, and `host.sourceSystem` (`prometheus_mimir`) equal to that feed's values, exactly as the example warns. Fresh values make Eshu treat the same feed as a new scope, and untangling that later is nobody's idea of fun.

## Target keys

| Key | What you'll want to know |
| --- | --- |
| `targets` | Required, with at least one enabled target. Unknown keys fail closed, so typos stop the show early. |
| `targets[].provider` | Required: `prometheus` or `mimir`. Prometheus reads `/api/v1/targets?state=active`; Mimir skips `/api/v1/targets` and runs allowlisted `/api/v1/label/{name}/values` discovery instead. |
| `targets[].scope_id` | Required. The claim scope selects the target. Duplicate scope IDs fail, thankfully. |
| `targets[].instance_id` | Required. Recorded as the fact source instance. |
| `targets[].base_url` | Required. The provider API origin. Requires `https://` for all non-loopback hosts; `http://` is permitted only for loopback hosts (`localhost`, `127.0.0.0/8`, `::1`, e.g., local development or a loopback sidecar proxy). |
| `targets[].path_prefix` | Optional, for providers mounted below a path. |
| `targets[].token_env` | Optional. Names the environment variable holding the Bearer token. Leave it out for credential-free targets, and never inline a token in the file. |
| `targets[].tenant_id` | Optional literal tenant ID. |
| `targets[].tenant_id_env` | Optional. Names the environment variable holding the tenant ID, and wins over `tenant_id`. |
| `targets[].resource_limit` | Bound on records read per resource class (up to `10000`). The example uses `100`, and `0` selects the code default. |
| `targets[].stale_after` | Freshness window. The Prometheus example uses `1h`. |
| `targets[].enabled` | Disabled targets drop out before any client is built. Their claims then fail like an unconfigured scope, so don't be surprised by that error after disabling one. |
| `targets[].declared_ids` | Declared rule IDs used as comparison hints. The example lists one, `parity.rules:ParityBurn`. |
| `targets[].observed_only_hint` | Companion hint for declared-vs-observed comparison, which core owns. |
| `targets[].discovery_labels` | Optional allowlisted structural labels for Mimir `/api/v1/label/{name}/values` discovery (defaults to `job`, `namespace`, `service`, `cluster`; permitted: `job`, `namespace`, `service`, `cluster`, `app`, `env`, `component`, `team`). |
| `targets[].collect_service_graph` | Optional boolean (`false` by default). When `true`, queries `traces_service_graph_request_total` via `/api/v1/query` into `observability.service_graph_edge` and degrades cleanly with a coverage warning if absent or unsupported. |
| `targets[].service_graph_window` | Optional rate window for service-graph queries (Go duration, defaults to `5m`, min `1s`, max `24h`). |

Here's a trap worth flagging in friendly terms: there's no `limits` stanza and no `max_result_bytes` key in this collector's config. Sibling collectors have them, which makes copy-paste tempting, but unknown keys get rejected here. The host's `process.stdout_limit_bytes` (64 MiB in the example) is the size guard you actually control.

## Credentials

Secrets travel by environment-variable name only. `token_env` and `tenant_id_env` name variables the collector process reads at claim time. Name a variable that resolves to nothing and the claim fails closed with an error that names the variable, never a value. Resolved credentials stay out of facts, source URIs, logs, and statuses.

The collector sends exactly two credential headers, and only when the corresponding config resolves to a value:

| Config key | Header sent | Notes |
| --- | --- | --- |
| `token_env` | `Authorization: Bearer <value of the named environment variable>` | Env-reference only; there is no inline-token or basic-auth option. Omit for credential-free targets. |
| `tenant_id` / `tenant_id_env` | `X-Scope-OrgID: <tenant value>` | `tenant_id_env` wins over the literal `tenant_id` when set. Used by multi-tenant Mimir or gateways expecting that header. |

Give the credential only the read access the collector's read-only GET endpoints need — up to 4 endpoint patterns per claim (`GET /api/v1/targets?state=active` on Prometheus, or `GET /api/v1/label/{name}/values` per discovery label on Mimir, plus `GET /api/v1/rules`, `GET /api/v1/alerts`, and optionally `GET /api/v1/query` when `collect_service_graph` is enabled). Direct Grafana Cloud Hosted Prometheus/Mimir endpoints expect HTTP Basic Auth (`<instance_id>:<token>`), not bare `Authorization: Bearer` plus `X-Scope-OrgID`, so reach them through an auth-terminating gateway/proxy that accepts Bearer auth and translates/injects Basic Auth upstream; the upstream credential needs the `metrics:read` access-policy scope. Plenty of in-cluster targets need no token at all, and that's fine. Just omit `token_env`.

## Grants

All six kinds are core-owned, so the host needs a live producer grant (core's permission to emit a kind it owns) per kind before it accepts these facts. [grant.example.json](../../grant.example.json) lists all six: scope `prometheus_mimir`, version `0.2.1`, schema `1.0.0`. A test, `manifest_grant_test.go`, keeps the manifest and that example locked together so they can't drift apart quietly.

Inside the collector, the handler carries a fail-closed grant stub (see `grant.go`). With an authorizer attached, a missing grant fails the claim terminal as grant-denied with no facts. The real enforcement lives with the host, which checks the live grant registry at install, at activation, and again at emission. Think of the stub as a seatbelt, not the brakes.
