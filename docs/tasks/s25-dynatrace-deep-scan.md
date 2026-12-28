# S25: Dynatrace deep scan

**Status:** In progress: item 1 done Dec 24, 2026, item 2 done Dec 28, 2026. Open: item 3.

**Done when:** a deep scan of the seeded tenant names each seeded log source with its volume, stays under its budget, and a default scan still sends no billed query.

## Before you start

Read `docs/tasks/README.md`, [ADR 0015](../adr/0015-dynatrace-on-a-platform-only-tenant.md) and [scan.md](../scan.md#deep-scan-billed-queries-under-a-budget). The invariants in S18's "Rules for every Dynatrace sprint" apply. A deep query is billed to the tenant's owner: run a new query shape against a tenant only with its owner's word, at the smallest budget, and record the bytes scanned in the pull request.

## Must have (in this order)

1. **`--deep` with a required `--scan-budget-gib`: log volume per `log.source` in each logs bucket.** Done Dec 24, 2026. One billed query per logs bucket with records, capped at its share of what is left of the budget, sampled when the bucket is too large for it. A bucket not read is a gap. Checked on the trial tenant: 1 query, 1,744,233 bytes scanned, the three seeded sources found.
2. **Span volume per service** under the same budget. Done Dec 28, 2026. One billed query per spans bucket with records, after the logs buckets, from what the logs reads left of the one budget: spans and the sum of `dt.ingest.size` per `dt.service.name` (else `service.name`) and `dt.smartscape.service`. Checked on the trial tenant the day after a OneAgent host was added: one service, 21,419 spans, 22,050,905 ingest bytes, 25,907,526 bytes scanned. The same read at one span in ten scanned 2,564,950 bytes. The trial's trace ingest billing events bill no bytes, so the rows carry no cost. The span reads themselves were billed as `Traces - Query` for the bytes Grail reported. A whole deep scan of the tenant at a budget of 2 GiB then ran to the end (with an earlier split that capped the logs query at 1 GiB, where it is 2 now): 43 requests, 0 writes, 2 billed queries, 49,272,054 bytes scanned, 31,284,297 of them over spans. Needs `storage:spans:read`.
3. **Score the benchmark's `logs:` ground truth** from a deep scan's sources. Open.

## Should have

- A budget below 1 GiB. Grail takes a scan limit in whole GiB, so the smallest budget is 1 GiB and a query needs 1 GiB left.
- Size per source from stored bytes. Today a source's share is by content length.

## What was built

Item 1, in `pkg/collect/dynatrace/deep.go` and `cmd/tvt/scan_dynatrace_deep.go`. The report's `backend_usage.deep_scan` holds the result, with no change of report version or database schema. Fixtures: `testdata/dynatrace/query/deep_log_sources*`.

Item 2, in the same two files. The result is in `backend_usage.deep_scan` as three optional fields (`span_services`, `span_queries`, `span_scanned_bytes`), again with no change of report version or database schema. Fixtures: `testdata/dynatrace/query/deep_span_*` and `platform/deep_span_bucket_definitions.json`.

What item 2 changed for item 1: nothing. The budget is split among the logs buckets first, as before, and the spans buckets split what is left after the logs reads. The queries over the logs, their sampling ratios and their scan limits are the same with and without spans buckets (`TestDeepScanLogsUnchangedBySpans`).

## Not built, and why

- **A log source is never called unread.** The query log names the table a query read, not the source, so a deep scan gives volume and cost, not a finding.
- **Events are not queried.** Nothing in the report needs them yet.
- **A service is never called unread, and a span is priced only from billed trace ingest.** Where the billing events bill no trace bytes, the rows have volume and no cost. The priced path has no recorded tenant answer behind it: it is tested against a made-up billing row.
- **Spans sent over OTLP were not on the tenant.** `service.name` is read as the name of a span with no `dt.service.name`, tested against a made-up answer.
- **A budget of 1 GiB reads one bucket.** A query needs a whole GiB left, so a tenant with one logs and one spans bucket needs a budget of 2 to read both.
- **A token without `storage:spans:read` fails the scan after the logs queries were sent.** The spans are read last. Whether to check the scope first, or to make it a gap, is open.
