# S19: Dynatrace client, preflight and metric inventory

**Status:** In progress: item 1 written. Item 3's platform read is written (`MetricInventory`, a bounded DQL query, per ADR 0015) and item 4's mock serves the fixtures in the package tests. Open: preflight and `tvt init` (item 2), writing the inventory to `tvt.db` through `tvt scan --source dynatrace` (item 3), and the classic Metrics API fields, which no fixture covers yet.

**Done when:** a scan against the mock lists every fixture metric with its billable flag, last written time and cardinality, and the preflight test covers each missing-scope case.

## Before you start

Read `docs/tasks/README.md` and `docs/architecture.md` first. The Dynatrace source is read-only and report only in these sprints: no `propose`, `check` or `confirm` work. The invariants in S18's "Rules for every Dynatrace sprint" apply to each item.

## Must have (in this order)

1. **Client.** `pkg/collect/dynatrace/client.go`: environment validation and the host allow-list, platform and classic auth, a transport guard that refuses writes, no redirects, retry on 429 and 5xx through `internal/httpx`, a typed `HTTPError`, `Forbidden(err)`, and `nextPageKey` paging.
2. **Preflight.** Detect the environment kind, report which sources each credential can read, and list each missing scope with what it would unlock. `tvt init` gains the Dynatrace questions and prints the IAM policy text.
3. **Metric inventory** from the Metrics API descriptor fields S18 confirmed, mapped onto the existing signal model (metric key as the metric, dimensions as labels). `tvt scan --source dynatrace` writes them to `tvt.db`, with the schema migration.
4. **Mock server** for the endpoints used so far, serving the fixtures, for end-to-end tests.
