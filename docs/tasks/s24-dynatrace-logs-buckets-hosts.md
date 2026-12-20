# S24: Dynatrace logs, buckets, hosts and recommendations

**Status:** Planned.

**Done when:** findings match the seeded ground truth and each lever's snippet passes a schema check against the fixture settings schemas.

## Before you start

Read `docs/tasks/README.md` and `docs/architecture.md` first. The Dynatrace source is read-only and report only in these sprints: no `propose`, `check` or `confirm` work. The invariants in S18's "Rules for every Dynatrace sprint" apply to each item.

## Must have (in this order)

1. **Bucket inventory,** retention and size from bucket definitions, with billed ingest, retain and query per bucket.
2. **Log source volume inside a bucket** from free metric queries only. If S18 shows no free source for this, report bucket level only and say so.
3. **Host monitoring modes** with billed hours, and the owner question for hosts on the full mode where nobody reads traces.
4. **Query spend findings** from query billing events.
5. **Recommendation text and snippets** for each lever. Each states what it reduces and what it does not. A pipeline log drop must say that ingest cost does not change. A retention cut must say that it deletes data. Nothing is applied.
