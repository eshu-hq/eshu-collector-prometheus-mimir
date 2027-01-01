# Contributing

The test suite is the product contract: the parity, boundary, manifest, and
collector smoke tests must stay green. Never weaken them to land a change.

Credentials travel by env reference, never inline. The handler resolves
token and tenant variables through its env seam; tests inject a stub.
Never log a token, tenant ID, URL, or provider body.

## Local checks

You need Go (see `go.mod`) and `golangci-lint` v2.13.0.

```sh
make ci   # lint + test + race, the whole local contract
```

`make lint` runs `go vet`, whole-repo `golangci-lint run` (config in
`.golangci.yml`, org lint set; no baselines), the gofumpt format check,
`go mod tidy -diff`, and the 500-line cap on `.go` files. `make race`
also enforces the statement-coverage floor (`COVERAGE_FLOOR`, at 94.7%,
above the 90% target; it may only rise). `make actionlint` mirrors
the actionlint lane.

## CI lanes

`.github/workflows/ci.yml` is a thin caller: a `changes` job first, so a
PR only pays for lanes its paths can affect, then a `lanes` job that runs
the lane bodies inside the pinned `eshu-hq/.github` reusable
(go-collector-ci.yml at an exact SHA), then the `ci-complete` aggregator,
the only required check. Go sources run `lint`, `test`, `race`,
`boundary`, `govulncheck`, and `gosec`; fixtures and embedded config
(`testdata/**`, JSON, `manifest.yaml`, `grant.example.json`) run `test`
only; shell scripts run `shell` (vacuous until the first script lands);
`Dockerfile` and `.dockerignore` changes run `image`, a no-push build that
also proves the non-root user and digest-pinned bases; dependency changes
run `govulncheck`; workflow changes run `actionlint`
plus the Go lanes. `docs-check` runs on every PR, including docs-only
ones.

Weekly, `govulncheck` and `gosec` run on a schedule and fail red on
findings; triage rides the run page and the uploaded SARIF artifact.
Neither lane uploads to the Security tab nor files an issue: the reusable
runs on `contents: read` (fork safety), so automated per-scan filing is
not enabled in the reusable workflow. Dependabot proposes weekly grouped
`gomod` and `github-actions` bumps.

The manifest pins a digest-qualified GHCR image reference
(`@sha256:<64-hex>`). After tagging a release and verifying the pushed
GHCR image and attestations, a follow-up PR pins the published release
digest in `manifest.yaml` for registry publication.
