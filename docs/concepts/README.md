# Concepts

## What this is

A pre-release collector that asks a Prometheus or Grafana Mimir target what it is scraping or discovering, which rules and active alerts it is running, and optionally its service-graph call rates, then turns the answers into facts for Eshu. Raw metric PII and credentials stay out of facts.

## Why it exists

Eshu wants the structural shape of your metric surface: which targets or discovered services, recording and alerting rules, active alerts, and optional runtime call edges an instance truly serves right now.

## The one difference to keep straight

Prometheus targets get their active scrape targets read (`/api/v1/targets?state=active`). Mimir targets skip `/api/v1/targets` (because Mimir does not expose scrape-target state) and instead run allowlisted structural label discovery (`/api/v1/label/{name}/values`). Both report their rules, active alerts, and optional service-graph edges.

## Claims, grants, and redaction

One claim names one metric target; the host validates and commits, and core owns admission and storage. All six kinds are core-owned, so host-side grants gate emission (with a fail-closed stub inside the handler as a seatbelt). Allowlisted structural labels/annotations, sanitized PromQL expressions, and query-stripped sanitized URLs are emitted alongside SHA-256 fingerprints; non-allowlisted labels, credentials, tenant IDs, and PII never enter a fact.

## Boundaries

It never writes to Prometheus or Mimir, never stores samples, holds no Postgres, graph, queue, lease, reducer, API, or MCP handle, and never imports Eshu core internals. It does not build the durable envelope or commit facts, and it never asks Mimir for scrape targets.
