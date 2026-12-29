# S24: Dynatrace logs, buckets, hosts and recommendations

**Status:** Built, with the gaps listed under "What was built".

**Done when:** findings match the seeded ground truth and each lever's snippet passes a schema check against the fixture settings schemas.

## Before you start

Read `docs/tasks/README.md` and `docs/architecture.md` first. The Dynatrace source is read-only and report only in these sprints: no `propose`, `check` or `confirm` work. The invariants in S18's "Rules for every Dynatrace sprint" apply to each item.

## Must have (in this order)

1. **Bucket inventory,** retention and size from bucket definitions, with billed ingest, retain and query per bucket.
2. **Log source volume inside a bucket** from free metric queries only. If S18 shows no free source for this, report bucket level only and say so.
3. **Host monitoring modes** with billed hours, and the owner question for hosts on the full mode where nobody reads traces.
4. **Query spend findings** from query billing events.
5. **Recommendation text and snippets** for each lever. Each states what it reduces and what it does not. A pipeline log drop must say that ingest cost does not change. A retention cut must say that it deletes data. Nothing is applied.

## What was built

All five items, in `pkg/collect/dynatrace/buckets.go` and `schema.go`, `cmd/tvt/scan_dynatrace_usage.go`, and the report's `backend_usage` section (version 13, schema 37). See [scan.md](../scan.md#dynatrace) and [report.md](../report.md).

1. Buckets: done. A bucket is questioned only when no logged query read its table in the whole window and the query log covers `min_coverage` of it.
2. Log volume: per service, status and bucket, from the free record count. S18 found no free view per `log.source`, so there is none, and the report says so. Cost per row is a share by record count, not bytes.
3. Hosts: the reader and the owner question are built. No tenant with OneAgent was recorded in this sprint, so both were tested against a made-up answer. [S26](s26-dynatrace-oneagent-host.md) recorded one on Dec 28, 2026: its billing metric names no host, which the reader refused, so the reader now takes a Full-Stack host from the billing events. Both are tested against that fixture. The made-up answer stays for what was not recorded: a metric that names its hosts, and the other two modes.
4. Query spend: done, per query text (as a digest) and sender.
5. Levers: retention, OpenPipeline drop, OneAgent log ingest rule, host monitoring mode. The three settings snippets pass the recorded schemas, and at scan time each is checked against the schema the tenant serves.

## Not built, and why

- **The benchmark's `logs:` ground truth is not scored.** It names log sources (`tvt-seed-debug`, `tvt-seed-audit`), and a default scan can't see a log source. On the trial tenant all seeded logs sit in one bucket that was queried, so the right answer there is no question, and that is what the scan gives.
- **No `--deep` scan** in this sprint. Built since as [S25](s25-dynatrace-deep-scan.md) item 1: a billed query per logs bucket, under a required scan budget.
- **No included allotment, and no "wrong tier" comparison** between retention with and without included queries. The rate card read doesn't give allotments.
- **No span volume per service.**
- **The schema check is structural.** It can't tell whether a matcher is valid DQL or whether the pipeline it goes into exists.
