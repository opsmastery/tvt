# S25: Dynatrace deep scan

**Status:** In progress: item 1 done Dec 24, 2026. Open: items 2 and 3.

**Done when:** a deep scan of the seeded tenant names each seeded log source with its volume, stays under its budget, and a default scan still sends no billed query.

## Before you start

Read `docs/tasks/README.md`, [ADR 0015](../adr/0015-dynatrace-on-a-platform-only-tenant.md) and [scan.md](../scan.md#deep-scan-billed-queries-under-a-budget). The invariants in S18's "Rules for every Dynatrace sprint" apply. A deep query is billed to the tenant's owner: run a new query shape against a tenant only with its owner's word, at the smallest budget, and record the bytes scanned in the pull request.

## Must have (in this order)

1. **`--deep` with a required `--scan-budget-gib`: log volume per `log.source` in each logs bucket.** Done Dec 24, 2026. One billed query per logs bucket with records, capped at its share of what is left of the budget, sampled when the bucket is too large for it. A bucket not read is a gap. Checked on the trial tenant: 1 query, 1,744,233 bytes scanned, the three seeded sources found.
2. **Span volume per service** under the same budget. Open. Needs `storage:spans:read` and a tenant that holds spans.
3. **Score the benchmark's `logs:` ground truth** from a deep scan's sources. Open.

## Should have

- A budget below 1 GiB. Grail takes a scan limit in whole GiB, so the smallest budget is 1 GiB and a query needs 1 GiB left.
- Size per source from stored bytes. Today a source's share is by content length.

## What was built

Item 1, in `pkg/collect/dynatrace/deep.go` and `cmd/tvt/scan_dynatrace_deep.go`. The report's `backend_usage.deep_scan` holds the result, with no change of report version or database schema. Fixtures: `testdata/dynatrace/query/deep_log_sources*`.

## Not built, and why

- **A log source is never called unread.** The query log names the table a query read, not the source, so a deep scan gives volume and cost, not a finding.
- **Events are not queried.** Nothing in the report needs them yet.
