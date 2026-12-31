# Dynatrace

tvt reads one Dynatrace environment and shows which metric keys nobody reads, what they cost, and what your buckets, hosts and queries were billed. It is read-only and report only: there is no `propose`, `check` or `confirm` for Dynatrace, and tvt applies nothing.

Dynatrace support is early. It is only in the v0.2.0 pre-releases, not in a stable release yet, so install `v0.2.0-rc3` or later ([install.md](install.md#quick-install-linux-and-macos)). It was built against one trial tenant with no classic apps and, since late December 2026, one OneAgent host in Full-Stack mode ([ADR 0015](adr/0015-dynatrace-on-a-platform-only-tenant.md)). Read "What it can't see" before you act on a result.

## Set up

```sh
export DT_ENVIRONMENT=abc12345     # the abc12345 in abc12345.apps.dynatrace.com
export DT_PLATFORM_TOKEN=...       # a platform token, read scopes only
tvt init --source dynatrace        # checks the token, writes tvt.yaml
tvt scan --source dynatrace --window 30
tvt report
```

`tvt init` and `tvt scan` both start by checking that the token can read each source. A source it can't read fails with Dynatrace's own message, which names the missing scope. The token needs read access to Grail metrics and system events, settings, SLOs, documents and bucket definitions. It needs no write scope, and tvt would not use one.

## Commands

| Command | What it does for Dynatrace | Page |
| --- | --- | --- |
| `tvt init --source dynatrace` | Checks the token against each source and writes `tvt.yaml` | [init.md](init.md#dynatrace) |
| `tvt scan --source dynatrace` | Reads metric keys, their readers, the query log, billed usage, buckets, hosts and query spend | [scan.md](scan.md#dynatrace) |
| `tvt report` | Adds billed usage, reconciliation, storage and the scan's footprint | [report.md](report.md) |
| `tvt why <signal>` | Shows the evidence, the gaps and the cost basis for one metric key | [why.md](why.md) |
| `tvt usage --source dynatrace` | Writes when each dashboard was last opened | [usage.md](usage.md#dynatrace) |
| `tvt pricecard import --source dynatrace` | Reads your negotiated rate card from the Account Management API | [pricecard.md](pricecard.md#dynatrace) |

## What it reads

- **Metric keys** and their series counts, for the 9 days Dynatrace answers metric queries for.
- **Readers:** anomaly detectors, SLOs, and the dashboards and notebooks you made.
- **The query log:** which metrics and tables were queried, by whom, and which dashboard was opened.
- **Billed usage:** Dynatrace's billing usage events, per capability, bucket, metric source and host.
- **Storage:** bucket definitions, log record counts per service and status, billed host monitoring per host, and billed queries.

## What it costs you

A default scan sends about 30 requests and no billed query (a deep scan does, on request and under a budget: see below). It reads no log, span or event content. On the trial tenant its queries scanned 0 bytes. Every DQL query carries a 1 GiB scan limit and a record limit, and the scan ends with a `footprint` line you can check against your own audit log: requests per API, writes (always 0), bytes scanned, and any source skipped.

tvt's own queries are tagged and never count as a read of anything.

## How cost is worked out

Set `pricecard: dynatrace-dps` in `tvt.yaml` for list prices, or import your own rates. Metric keys are priced by the data points each ingested. Dynatrace bills metric ingest as one total, so tvt compares its counts with the bill and reports the difference. It never scales a key's cost to make the totals meet. Log ingest and retention are shown per bucket as billed, and log query cost per billed query. See [scan.md](scan.md#dynatrace), Reconciliation.

Every figure is Dynatrace's near real-time estimate of the bill, not the invoice.

## What it can't see

Each of these is named in the scan output and the report where it applies.

- **Classic reads.** Reads through the classic Metrics API and classic dashboards are not in Grail's query log, and a platform token can't list classic dashboards. A metric read only there can look unread.
- **Private documents.** A dashboard or notebook private to another user is not listed for your token.
- **Workflows,** when the token may not list them.
- **A short query log.** Until the log covers `min_coverage` of the window (default 90 percent), every candidate is held and no bucket is questioned.
- **Log sources.** Log volume is per service and status, by record count. What one `log.source` costs needs a billed query over the logs. A default scan sends none. `tvt scan --source dynatrace --deep --scan-budget-gib N` sends one per logs bucket, capped by the budget, and shows volume and an estimated cost per source ([scan.md](scan.md#deep-scan-billed-queries-under-a-budget)).
- **Which bucket a query read.** The query log names the table, so one read of `logs` counts as a possible read of every log bucket.
- **Spans.** A default scan reads no span volume. A deep scan sends one billed query per spans bucket under the same budget and shows spans and ingest bytes per service, named by `dt.service.name` (or `service.name`). No span content, attribute value or trace ID is read. A service's spans carry a cost only when the billing events bill trace ingest for the bucket. On the trial they billed none (the host is in Full-Stack mode), so its rows show volume and no cost. It was recorded from OneAgent spans of one service: spans sent over OTLP were not there.
- **Hosts.** A host is shown under its entity ID, the only name the billing data carries. The host reader is tested against one recorded host, in Full-Stack mode. That tenant's billing metric named no host, so tvt took the host from its Full-Stack billing events, with one more query that scanned 0 bytes. No host in Infrastructure or Foundation & Discovery mode was recorded: if such usage is billed and names no host, the scan fails and says so. It does not guess a host.
- **Included allotments.** The rate card read gives prices, not what your subscription includes.

A gap never turns into "unused". When tvt can't tell, it holds the signal and says why.
