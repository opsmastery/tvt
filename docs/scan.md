# tvt scan

`tvt scan` builds the usage graph: every signal your backends hold, what each costs, and every reader tvt can find. It only reads. Each run adds one scan to the database (`tvt.db` by default), and every other command works from that database or from the report built from it.

```sh
export TVT_GRAFANA_TOKEN=...   # Grafana service account, Viewer role (plus datasources:read)
tvt scan --grafana https://grafana.example.com \
  --prom https://prometheus.example.com --loki https://loki.example.com \
  --grafana-log '/var/lib/grafana/logs/grafana.log*' \
  --prom-query-log /prometheus/query.log \
  --loki-query-log '/var/log/loki/loki.log*' \
  --config tvt.yaml
```

## Flags

| Flag | Default | What |
| --- | --- | --- |
| `--source` | `grafana` | What to scan. `dynatrace` reads a Dynatrace environment instead: see [Dynatrace](#dynatrace) |
| `--grafana` | (required) | Grafana base URL: dashboards, library panels, datasources, alert rules |
| `--grafana-edition` | `oss` | `cloud` reads dashboard views from Grafana Cloud's Usage Insights, and sends `TVT_PROM_USER` and `TVT_LOKI_USER` with the tokens as basic auth. See [grafana-cloud.md](grafana-cloud.md) |
| `--prom` / `--mimir` | (one, for metrics) | The metrics backend. `--mimir` reads Mimir's cardinality API (`limits.cardinality_analysis_enabled: true`); `/prometheus` is appended if missing |
| `--loki` | | Loki: its alert and recording rules, stream volume, detected patterns for the largest streams, and per-level bytes for the largest streams with no level label |
| `--grafana-log` | | Grafana's log with `GF_SERVER_ROUTER_LOGGING=true`. Without it, no dashboard counts as viewed (OSS) |
| `--prom-query-log` | | Prometheus query log (`query_log_file`) |
| `--mimir-query-log` | | Mimir query-frontend log with query stats lines |
| `--thanos` | | Thanos Query Frontend in front of `--prom`. tvt sends its probe there, and a Prometheus signal is only as covered as the Thanos log. See [query-logs.md](query-logs.md#thanos-query-frontend) |
| `--thanos-query-log` | | Thanos Query Frontend log with slow query lines (`--query-frontend.log-queries-longer-than=-1s`) |
| `--loki-query-log` | | Loki's own log, with its `metrics.go` query lines |
| `--agent-telemetry` | | AI agents' own traces or logs as OTLP JSON (the Collector's `file` exporter). The queries their tool calls ran count as agent reads. See [Agent telemetry](#agent-telemetry) |
| `--probe-wait` | `30s` | How long to wait for tvt's probe query to show up in each query log |
| `--skip-probe` | | The query log and Grafana log files are archives (rebuilt from Loki, say), not live logs: send no probe, and count each file as covering only the time up to its last entry. See [query-logs.md](query-logs.md#rebuilding-a-30-day-log-from-loki-issue-228) |
| `--label-top` | `50` | Measure per-label cardinality for this many of the largest metrics |
| `--window` | `30` | The evidence window in days. Drops, label removals and stream reroutes wait until a scan's logs cover 90% of it (`min_coverage` in tvt.yaml) |
| `--deep` | | Dynatrace only. Also send billed queries over the logs and the spans, for volume per log source and per service. Refused without `--scan-budget-gib`. See [Deep scan](#deep-scan-billed-queries-under-a-budget) |
| `--scan-budget-gib` | `0` | Dynatrace only. The most GiB the `--deep` queries may scan in all, a whole number. `0` means no billed query. `scan_budget_gib` in `tvt.yaml` sets it too, and still sends nothing without `--deep` |
| `--config` | | `tvt.yaml` ([example](../examples/tvt.example.yaml)): external consumers, records, SLOs, runbooks and postmortems, ownership, pipelines (a Collector pipeline with `telemetry:` has its exporter rates read), and merged tvt PRs for the savings ledger |
| `--db` | `tvt.db` | The usage graph database. Created on the first scan; each run adds a scan |
| `--retries` | `3` | Retry a failed backend request this many times (0 to 10) before the scan fails |
| `--retry-backoff` | `1s` | Wait before the first retry; each later retry waits twice as long, with jitter |
| `--retry-max` | `30s` | The longest wait between retries. A `Retry-After` up to this long is honored |
| `--allow-insecure-token` | off | Send tokens over plain http to a host that isn't loopback. Don't |

Every log flag is repeatable and takes globs, and `.gz` files are read. Credentials come only from the environment: `TVT_GRAFANA_TOKEN`, `TVT_PROM_TOKEN`, `TVT_LOKI_TOKEN` (and `TVT_PROM_USER`, `TVT_LOKI_USER` for Grafana Cloud).

## What it reads

A reader is anything that would break or go blank if a signal went away. tvt finds them in six places:

- **Dashboards.** Every panel and variable query, parsed for the metrics, labels and streams it selects, with how it uses each label (filter, group, legend).
- **Dashboard views.** Grafana's router log (OSS) or Usage Insights (Cloud), so a dashboard nobody opened protects less than one people look at. tvt's own fetches are excluded by its login. If a view source is configured and dashboards exist but not one was viewed in a browser in the window, tvt doesn't trust the views: the source gets a gap, and every candidate a dashboard reads is held as `views` rather than recommended. A log tvt can't read views from (router logging off, another Grafana's log, Grafana 12's new route before tvt matched it) looks exactly like that.
- **Rules.** Prometheus, Mimir, Loki and Grafana alert and recording rules. A signal an alert reads is a hard keep.
- **Query logs.** Ad hoc and API queries from the Prometheus, Mimir and Loki logs. Rule evaluations are left out, and so are tvt's own queries.
- **Agent telemetry.** The queries AI agents ran through their tools, read from the agents' own traces and logs (`--agent-telemetry`).
- **tvt.yaml.** `external_consumers` for readers tvt can't see (a billing export, a partner's scrape).

A query such as `rate({job="shop"}[5m])` names no metric. For those in rules, dashboard panels, variables and annotations, and logged queries, the scan asks the backend which metrics carry the labels (a metadata read). A selector holding only template variables (`{handler="$handler"}`) leaves nothing to ask: it is read as every metric, assumed, and the `selectors` line counts it.

What a signal costs comes from the backends: series counts and per-label cardinality, stream bytes, and your price card ([pricecard.md](pricecard.md)).

## Dynatrace

`--source dynatrace` scans one Dynatrace environment on a platform token ([ADR 0015](adr/0015-dynatrace-on-a-platform-only-tenant.md)). Its signals are metric keys. It also shows what buckets, hosts and queries were billed (Storage, hosts and query spend, below). It reads no log or span content, and no classic dashboards. It sends no billed query unless you ask for a [deep scan](#deep-scan-billed-queries-under-a-budget). Cost is an estimate, checked against Dynatrace's own billing events (see Cost, Billed usage and Reconciliation below).

```sh
export DT_ENVIRONMENT=abc12345     # the abc12345 in abc12345.apps.dynatrace.com
export DT_PLATFORM_TOKEN=...       # a platform token, read scopes only
tvt scan --source dynatrace --window 30
```

`--grafana`, `--prom`, `--mimir`, `--loki` and the log file flags don't apply. `--db`, `--window`, `--config` and the retry flags do.

What it reads, all read-only:

| What | From | Becomes |
| --- | --- | --- |
| Metric keys and their series counts, as written in the last 9 days (Dynatrace answers this query for 10 days at most, whatever `--window` is) | One DQL query over the metrics table | Metric signals (`dt:metric:<key>`) |
| Anomaly detectors | Settings, schema `builtin:davis.anomaly-detectors` | Alerts: a hard keep on what they read |
| SLOs | The platform SLO API | A hard keep on what their indicator reads |
| Dashboards and notebooks you made | The Document API | Stored charts. A dashboard the query log shows opened is a viewed dashboard, and what it charts is `keep_high`. An unopened one is weak evidence. Opening a notebook runs no query, so a notebook counts only when its query was run. Ready-made documents that ship with an app are not readers |
| Executed queries | One DQL query over `dt.system.events`, grouped by query text and sender | See below |

A logged query counts by who sent it. One sent with a token is an ad hoc read. One sent from a Dynatrace app (a dashboard, a notebook, another app) is a view, so its metric is `keep_high`. The Dashboards app names the dashboard on each query, which is how tvt knows which dashboard was opened and when. One Dynatrace ran itself (a detector's evaluation, for example) is a dependency, so its metric is a hard keep even when tvt didn't list the stored reader behind it. tvt's own queries carry the client context `tvt` and are dropped: they never count as use. tvt asks Dynatrace for counts only, so no user is named in what it reads.

Places tvt does not read: a reader of a metric can also live where this scan does not look. tvt names each one as a gap on the `dynatrace readers` source, prints it, and shows it under every Dynatrace row in the report and in `tvt why`.

| Gap | When it is named | What it means |
| --- | --- | --- |
| `workflows` | The token may not list workflows (skipped, with Dynatrace's message), or it may and tvt does not read them yet. No workflows API at all is no gap | A query only a workflow runs is seen when it ran in the logged span, and not otherwise |
| `classic metric events` | The tenant has any. tvt counts them through the settings API and reads none | A metric only they alert on can look unread |
| `classic reads` | Always | Reads through the classic Metrics API and classic dashboards are not in Grail's query log, and a platform token cannot list classic dashboards. tvt cannot tell whether a tenant has them |
| `private documents` | Always | The Document API lists what the token's user may see. A dashboard or notebook private to someone else is not listed, so a metric only it charts can look unread. When the query log shows such a dashboard opened, the gap says how many: what they ran is kept through the log |
| A named dashboard or notebook | Its content was refused, or is in a shape tvt does not know | What it charts is unseen |

These gaps lower confidence. The coverage of `dynatrace readers` is the share of the places a reader can live that tvt read: anomaly detectors, SLOs, dashboards and notebooks, plus one for each gap above that names a whole surface. Each place counts the same whatever its size, and a place tvt lists counts for the share of its readers tvt read in full. On the trial tenant that was three of six, 0.5. That coverage multiplies into the confidence of every Dynatrace candidate, so a tenant with unread places ranks its candidates lower. It holds none: only a query log short of `min_coverage` does. Acknowledging a gap in `tvt.yaml` moves it in the report and does not raise the coverage.

Footprint: the scan ends with a `footprint` line, and the report carries the same figures ([report.md](report.md)): requests per API, writes (0: the client refuses anything but a GET or a DQL query before it is sent), bytes scanned and their cost at the card's query price at most, the 1 GiB cap on each query, and the sources skipped. After a deep scan it also says how many billed queries ran, what they scanned (and how much of that over spans) and the budget they ran under. Bytes scanned over spans are priced at the card's trace query price (`TRACE_QUERY`), and the line says they are not priced when the card has none: on the trial, Dynatrace billed the three span reads of Dec 28 as `Traces - Query`, for exactly the bytes Grail said they scanned (54,234,542).

Before anything else, the scan checks that the token can read all five sources. If it can't, the scan stops with Dynatrace's own message, which names the missing scope, and writes nothing. A scan that couldn't list one kind of reader would call that reader's metrics unread.

Every DQL query carries a scan limit and a record limit, and an answer that is partial, sampled or carries a warning fails the scan. The scan prints how many bytes its queries scanned. On the tenant ADR 0015 was written from, that was 0: neither query reads logs, spans or events.

The query log's coverage is the share of the window since its earliest logged query. A new tenant has hours or days of it, so every candidate is held until the log covers `min_coverage` of the window. tvt does not yet see a hole inside the logged span.

Cost: with `pricecard: dynatrace-dps` (or a card with your own `dynatrace:` rates) in `tvt.yaml`, every metric key is priced by the data points it ingested. It is an estimate. A built-in `dt.*` key is priced like a custom one unless the bill shows it wasn't billed (see Reconciliation below). See [pricecard.md](pricecard.md#dynatrace). Without such a card nothing is priced.

Billed usage: the scan also reads Dynatrace's billing usage events for the window (one more DQL query over `dt.system.events`, which scanned 0 bytes on that tenant) and stores what they add up to per capability, bucket, metric source and host, in the unit the rate card prices: data points, GiB, GiB-days, GiB scanned. With a card, each row is priced at the card's rate for the window. The `billing` line prints the total.

- These events are Dynatrace's near real-time estimate of the bill, not the invoice. Each stored row says so, and says how its figure was arrived at. On the trial tenant they matched the account's booked usage and cost for the same days.
- They arrive late. A metric ingest event showed up about four hours after the 15 minutes it bills.
- No event names a metric key or a log source. What a key costs is still tvt's attribution.
- tvt prices the four capabilities it has a recorded event for: metric ingest, and log ingest, retain and query. Any other capability in the events (host monitoring, traces) is stored with its event count and not priced, and says so.
- A token whose policy hides billing events reads none. The line then says nothing can be checked against the bill.

Storage, hosts and query spend: the scan also reads what the tenant's buckets hold and what they, its hosts and its queries were billed, and prints one `storage` line. The report shows the rows ([report.md](report.md#storage-hosts-and-query-spend-dynatrace-s24)). Nothing here is a signal or a recommendation: a finding is a question for an owner.

- **Buckets** come from the bucket definitions: table, retention, records and estimated size, with no query. The token needs `storage:bucket-definitions:read` for it. Without the scope the scan goes on, and the section says the buckets are missing. Billed ingest and retention per bucket come from the billing usage events, and billed queries per bucket from the query spend below. A bucket with no record and no bill is counted, not listed.
- **A bucket is questioned** only when no logged query read its table in the whole window and the query log covers at least `min_coverage` of it. The query log names the table a query read and masks the values it filtered on, so one read of `logs` is a possible read of every log bucket. A billed query names its bucket, and counts as a read of it. Metric buckets and the tenant's own `dt.system.events` are never questioned.
- **Log volume** is the count of log records per service, status and bucket, from Dynatrace's own free metric (`dt.log.status_per_entity_count`), over the 9 days Dynatrace answers metric queries for. It names no `log.source` and no size. A row's cost is its share of the bucket's records applied to the bucket's billed ingest: an estimate by count, not by bytes. What one log source inside a service costs needs a billed query over the logs, which only a deep scan sends (below).
- **Hosts** are the billed Full-Stack memory GiB-hours and Infrastructure and Foundation & Discovery host-hours per host, from Dynatrace's billing metrics. A host is shown under its entity ID. A Full-Stack host is always a question for its owner: tvt says whether any logged query read spans, and the log doesn't say for which host. On the tenant this was recorded from, the billing metrics name no host: its one OneAgent host's usage came back as a tenant total. When Full-Stack usage is billed that way, the scan sends one more query, over the Full-Stack billing events in `dt.system.events` (0 bytes scanned there), and each host's figure is the sum of its own events over the last 9 days. The metric is summed over whole days and the events to the minute, so on another tenant the two totals can differ by up to a day's usage. There, both were 52.0 GiB-hours. A tenant with no billed host is not asked. The reader is tested against that one host. No host in Infrastructure or Foundation & Discovery mode was recorded, and those modes have no billing event tvt knows: such usage with no host named fails the scan, as does a metric that names some hosts and not others.
- **Query spend** is the billed queries, joined to the query log on the query's ID and summed per query text and sender, the dearest first. The text stays in Dynatrace: tvt stores the first 12 hex digits of its SHA-256. tvt's own billed queries are in the list, marked as its own.
- **Levers** are printed with a question, least lossy first: a shorter retention, an OpenPipeline drop processor for the largest stream below WARN, and a OneAgent log ingest rule. Each says what it lowers, what it does not (an OpenPipeline drop leaves ingest cost as it is), and what can't be undone (a retention cut deletes data). A snippet that is a settings object is checked against the schema your tenant serves, one read per schema. One that doesn't pass, or whose schema the token may not read, is withheld. The check is of structure only. tvt applies nothing.

### Deep scan: billed queries under a budget

A default scan cannot see a log source: Dynatrace's free views stop at service and status. It cannot see which service writes the spans either. `--deep` sends the one kind of query that can, DQL over the `logs` and `spans` tables, which Dynatrace bills by the bytes scanned. It is off unless you turn it on, and it needs a budget.

```sh
tvt scan --source dynatrace --window 30 --deep --scan-budget-gib 5
```

- **What it sends.** One query per logs bucket that holds records, in bucket name order: records and content length per `log.source` over the window. Then one query per spans bucket that holds records, in bucket name order: the count of spans and the sum of their ingest sizes per service. Both return counts only. No log line, span, attribute value or trace ID leaves Dynatrace or is stored.
- **The token** needs `storage:logs:read` as well, and `storage:spans:read` when a spans bucket holds records. Without the scope for a bucket it reaches, the scan fails and writes nothing. The spans are read last, so a token with no `storage:spans:read` fails the scan after the queries over the logs were sent and billed.
- **The budget** is `--scan-budget-gib`, a whole number of GiB for all deep queries of the run together. `--deep` with no budget is refused before any request. `scan_budget_gib` in `tvt.yaml` sets the budget and does not turn deep on.
- **How the budget is held.** Logs and spans share the one budget, and the logs come first. The logs buckets are read by name, and a logs bucket's share is what is left of the budget divided by the logs buckets still to read: spans buckets take no part in that split, so the queries over the logs are the same on a tenant with spans as on one without. The spans buckets are read after them, by name, and split what the logs reads left over in the same way. Each query carries a scan limit of its bucket's share, never more than what is left, and a record limit. Grail takes a scan limit in whole GiB, so a query needs at least 1 GiB of budget left. When less is left, the remaining buckets are not read. So a budget of 1 GiB reads one bucket: with one logs bucket and one spans bucket, the logs are read and the spans bucket is a gap. Reading both takes a budget of 2: the logs query is then capped at 2 GiB, and the spans query at 1 GiB when the logs read left a whole GiB.
- **Sampling.** tvt estimates what a bucket's query would scan from the bucket's stored size and billed ingest. When that is over the bucket's share of the budget, the query reads one record in 10, 100, 1,000 or 10,000 (`samplingRatio`). Counts are then the sample's times the ratio, and a source or service with few records can be missing. When even one in 10,000 is too much, the bucket is not read.
- **A bucket not read is a gap,** printed and in the report, never an empty list. A query that stops at its scan limit is a gap too, and its scanned bytes are counted: Dynatrace bills them. Any other failure fails the scan.
- **Cost of a source** is its share of the content bytes read in its bucket, applied to the bucket's billed ingest. An estimate: Dynatrace bills a record by more than its content.
- **Which field names the service.** A span's service is its `dt.service.name`, the name Dynatrace gives the service, with `dt.smartscape.service`, its entity ID, beside it. A span with no `dt.service.name` is named by `service.name`, the attribute an OpenTelemetry SDK sets. Spans that carry none of the three are one row, "no service". On the tenant this was recorded from, every span came from OneAgent and carried the first two. No span sent over OTLP was there, so the `service.name` path is tested against a made-up answer only.
- **Size of a span** is `dt.ingest.size`, the bytes Dynatrace counts the span as on ingest. On that tenant every span carried it, and the sum (22,050,905 bytes over 21,419 spans) was within 0.2% of the ingested bytes in the trace ingest billing events read a second earlier (22,022,095 bytes, 21,391 spans). A service's share is of those bytes. When some spans carry no size, the share is by span count and the report says so. tvt estimates no bytes of its own.
- **Cost of a service's spans** is its share of the bucket's billed trace ingest, at the card's `TRACE_INGEST` price, and only that. The billing events say what was billed for trace ingest per bucket. When they bill no bytes, or none names the bucket, the rows carry volume and no cost and a note says which of the two it was. That is the case on the trial: its trace ingest events record ingested bytes under the host's Full-Stack licensing and bill none. The priced path is tested against a made-up billing row only. Nothing is priced from a list price times volume.
- **What it does not change.** No source or service is called unread and nothing is recommended from a deep scan. tvt's own queries carry its client context and never count as a read of the bucket. Events are not queried. The Billed usage row for trace ingest stays as it is, not priced.

On the trial tenant on Dec 24, 2026 the one query scanned 1.7 MB and found the three seeded sources.

Reconciliation: with a price card, the scan compares what it attributes in each capability with the billed total for the same days, and prints one `reconcile` line per capability. The two reconcile when they differ by at most `reconcile_tolerance` in `tvt.yaml`, a share of the billed total (default 0.05). Outside it the difference is stored and printed as unattributed. tvt never scales a signal's cost to make the totals meet.

- Metric ingest is billed as one total, and tvt counts data points per key, so the totals show which keys the bill holds. If the custom keys' data points alone match the bill, the built-in `dt.*` keys were not billed: they cost nothing in this scan and say why. If all keys together match, built-in keys are billed like custom ones. If neither matches, tvt can't tell which built-in keys were billed: every key stays priced by its own data points, and the difference is unattributed.
- A host in Full-Stack mode adds data points to the bill under the metric source `fullstack`, and no billing event says which keys they are of. When the custom keys match the bill only without them, they get a `reconcile` line of their own (`Metrics - Ingest & Process (fullstack)`), and the built-in keys are not priced and say why. On the trial tenant that was 1,482 data points next to 7,866 others.
- The comparison covers the days Dynatrace counts metric data points over (9 at most), not the whole window. The bill is read a second time for those days.
- Billing events arrive hours late, so tvt's count holds the newest hours and the billed one doesn't yet. On the trial tenant that was one round of the seed script: 8,093 counted on custom keys, 7,855 billed, 3.0 percent apart.
- Log ingest and retention are attributed to buckets, as the billing events name them, so they match the bill by construction. What a service or a log source inside a bucket costs is not billed apart and is not attributed further.
- Log query cost is attributed to the billed queries the query log holds under the same query ID. A billed query the log doesn't hold is unattributed.
- With no billing event at all there is nothing to compare, no `reconcile` line, and built-in keys stay priced like custom ones.

Billed usage: the scan also reads Dynatrace's billing usage events for the window (one more DQL query over `dt.system.events`, which scanned 0 bytes on that tenant) and stores what they add up to per capability, bucket, metric source and host, in the unit the rate card prices: data points, GiB, GiB-days, GiB scanned. With a card, each row is priced at the card's rate for the window. The `billing` line prints the total.

- These events are Dynatrace's near real-time estimate of the bill, not the invoice. Each stored row says so, and says how its figure was arrived at. On the trial tenant they matched the account's booked usage and cost for the same days.
- They arrive late. A metric ingest event showed up about four hours after the 15 minutes it bills.
- No event names a metric key or a log source. What a key costs is still tvt's attribution.
- tvt prices the four capabilities it has a recorded event for: metric ingest, and log ingest, retain and query. Any other capability in the events (host monitoring, traces) is stored with its event count and not priced, and says so.
- A token whose policy hides billing events reads none. The line then says nothing can be checked against the bill.


## Agent telemetry

AI agents now read telemetry too: an agent investigating an incident queries Prometheus, Mimir or Loki through an MCP server, a shell command or a fetch. When the query goes through a proxy, or to Grafana Cloud, which logs direct API queries without their text, the agent's own telemetry is the only record of what it read. Under the GenAI semantic conventions the query is in the `execute_tool` span's `gen_ai.tool.call.arguments`; coding agents also log it in their `tool_result` event's `tool_parameters` and `full_command`.

`--agent-telemetry` reads those files (one OTLP JSON export request per line, as the Collector's `file` exporter writes them; plain or `.gz`). For each tool call in the window it reads the query from an argument named for one (`query`, `expr`, `promql`, `logql`…), from a Prometheus or Loki API URL or a Grafana Explore link in any argument, and from `logcli`, `promtool` and `curl` command lines. The language comes from the argument, the URL, the command or the tool's name; a query that parses as both PromQL and LogQL counts as both. A call seen as a span and as a log event counts once.

Each query is an agent read, named for the agent (`service.name`), with the same weight and decay as an agent's query in a query log. A query over every metric name is still a sweep and keeps nothing on its own. Arguments a cap cut short still count for the names they spell out, as assumed reads, and the scan lists how many were capped as a gap. Agent telemetry isn't a log of every query, so it adds evidence but no coverage: a scan's confidence still rests on the query logs.

```yaml
# A Collector pipeline that writes agent telemetry for tvt.
exporters:
  file/agents:
    path: /var/lib/otelcol/agents.jsonl
    rotation: {max_megabytes: 100, max_backups: 10}
```

`tvt check` keeps this evidence from being cut: deleting the query argument from both the tool spans and their log events is refused (see [check.md](check.md)); capping it passes.

## The probe

A log that stopped being written looks exactly like a quiet one. So before collecting anything, each scan sends one marker query to every query log it can check (Prometheus `count(tvt_query_log_probe{nonce="..."})`, which selects nothing) and waits up to `--probe-wait` for it to appear. A log where it never shows is recorded as stale, its coverage is zero, and the signals it would have cleared stay held. Details in [query-logs.md](query-logs.md). Files rebuilt from an archive can't show the marker: scan them with `--skip-probe`.

Besides the probe, tvt runs two tagged Loki queries per large unlabelled stream (`sum by (detected_level, event_name)` of `bytes_over_time(...[1h])` and of `count_over_time(...[1h])`, `X-Query-Tags: Source=tvt-levels`), one attribute sample per large stream (the plain selector, up to 1,000 lines from the last hour, `Source=tvt-attrs`: only key names, sizes and distinct-value counts by hash are kept), and, on Grafana Cloud, the Usage Insights query. Each is dropped from usage by the readers.

## Scans from older versions

Each scan records the tvt version that wrote it (since schema 33). Scans from v0.1.0 or older don't. `tvt scan` notes how many the database holds, and `tvt report`, `tvt why` and `tvt propose` print a note when the scan they read is one of them. A scan from v0.1.0-rc3 or earlier predates rc4's fix that keeps incident-critical signals dormant, so some of its drops are wrong: scan again before acting on it. The same three commands note a v0.1.1 scan: that version recommended drops whatever the logs covered. The new scan reclassifies every signal. Reads the older scans stored still count, and they only ever keep a signal.

## Coverage and gaps

Every evidence source is stored with its coverage: the share of the window its data spans. A source you didn't configure is stored at zero, so the report can say what it couldn't see. `tvt report` and `tvt why` list these as evidence gaps. A signal is only called unread when the sources that could have shown a read cover the window.

That means both its backend's query log and the log that shows dashboard views (the Grafana router log, or Usage Insights) cover at least `min_coverage` of it (tvt.yaml, default 0.9). Until they do, the signal is held, never recommended for a drop, a label removal or a reroute, and the `scores` line counts it. A log you didn't give covers none of the window: without `--loki-query-log` every stream is held, and without a view log everything is. Lower `min_coverage` only if you accept that a reader in the uncovered part is missed.

## Backend failures

A backend that fails mid-scan fails the scan. A failure is a network error, a timeout, or an HTTP 429, 500, 502, 503 or 504. tvt retries the request with exponential backoff (`--retries`, `--retry-backoff`, `--retry-max`); each attempt has its own 60-second limit. If the backend still fails, later requests to it fail at once, and the scan exits 1 without writing anything. A partial scan could read a source it couldn't reach as "no reader", so tvt never writes one.

A refusal (any 4xx other than 429) from an endpoint the scan needs also fails it, without retries: an expired token, a missing permission or a wrong base URL. The error names the endpoint and the backend's answer.

A few endpoints may legitimately be missing, and a refusal there is recorded as an evidence gap instead:

| Endpoint | Why it may be missing |
| --- | --- |
| Prometheus `/api/v1/targets`, TSDB stats on `/metrics` | Cost inputs only; Mimir and Grafana Cloud don't serve them. tvt assumes a 1m interval and default storage values |
| Loki `/loki/api/v1/patterns` | The pattern ingester is off. Line findings are skipped |
| Loki `/loki/api/v1/series` | Older Loki. Volume keeps its first pass |
| Loki attribute sample (`Source=tvt-attrs`) | Enrichment only (attribute names and sizes) |
| The query-log probe | The log is recorded as unproven: coverage 0, and its signals stay held |
| Grafana `/api/datasources` (403), a deleted library panel (404) | Handled as before: a query that needs the list fails with an actionable error |
| A selector or quoted label name the backend rejects (400) | Treated as reading every metric, the conservative reading |

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | The scan was written |
| 1 | The scan failed, including a backend that stayed unavailable after its retries. Nothing was written: each run is one transaction, and collection finishes before the database is opened |
| 2 | Bad flags |

## Next

`tvt report` turns the latest scan into the ranked report ([report.md](report.md)). `tvt why <signal>` shows one signal's readers and evidence ([why.md](why.md)).
