# 0015. Dynatrace: what a platform-only tenant gives a read-only token

Date: 2026-12-19 · Status: accepted (Dec 19, with #258). The host rows were added Dec 28, 2026 (S26).

## Context

Everything the Dynatrace sprints (S18 to S24) assumed came from public docs. S18 says no later sprint may depend on a field, scope or endpoint without a recorded response. This ADR records what a SaaS trial tenant returned on Dec 19, 2026, after `tvt-lab`'s `dynatrace/seed.sh` gave it known metrics, logs and readers. The scrubbed responses are in `testdata/dynatrace/`, and `index.tsv` there lists each request with its HTTP status.

The tenant is on the latest Dynatrace with no classic apps. Its account cannot create classic access tokens: the Access Tokens app returns 403 to an account admin and no permission offers it. So the capture ran with a platform token and an OAuth client only. The classic tier of the design is untested.

Facts, each with its fixture:

| Question | Answer | Fixture |
|---|---|---|
| Do platform tokens reach classic endpoints through `/platform/classic/environment-api/v2`? | Settings yes, with `settings:objects:read` and `settings:schemas:read`. Metrics no: it asks for `environment-api:metrics:read`, which the platform token form does not offer. Classic SLOs, problems and entities ask for `environment-api:*` scopes too. | `platform/classic_metrics.json`, `platform/settings_*.json` |
| Classic dashboards with a platform token? | No. `/platform/classic/config/v1/dashboards` is 404 and `/api/config/v1` refuses the Bearer scheme. | `platform/classic_dashboards.json` |
| Where is the metric inventory then? | DQL: `metrics \| summarize series = count(), by: {metric.key}` with `storage:metrics:read` and `storage:buckets:read`. 52 keys, 0 bytes scanned. | `query/metric_series_result.json` |
| Metric alerts? | The schema `builtin:anomaly-detection.metric-events` has no objects and refuses new ones. Alerts are `builtin:davis.anomaly-detectors`: the query is DQL, in `value.analyzer.input[]` under the key `query`. | `platform/settings_builtin_davis_anomaly-detectors.json` |
| SLOs? | `/platform/slo/v1/slos` with `slo:slos:read`. The indicator is DQL in `customSli.indicator`. | `platform/slos.json` |
| Dashboards and Notebooks? | `/platform/document/v1/documents`, then `/{id}/content`. A Dashboard holds DQL in `tiles.<n>.query`; a Notebook in `sections[].state.input.value`. | `platform/documents.json`, `platform/document_1_content.json`, `platform/document_2_content.json` |
| Whose documents are they? | The tenant ships 436 ready-made documents. Each has an `originAppId`. The two seeded ones have `originAppId: null` and `isPrivate: true`. | `platform/documents.json` (two own, four ready-made kept) |
| Is reading `dt.system.events` billed? | No bytes scanned: `scannedBytes` 0 on all three queries, and no billing event names them. | `query/*_result.json` |
| What does a query event carry? | `query_string`, `table`, `bucket`, `user`, `user.email`, `scanned_bytes`, `scanned_records`, `scanned_data_points`, `status`, `client.source`, `client.application_context`, `client.client_context`, `query_start`, `query_end`. | `query/query_execution_events_result.json` |
| Does the client context header show up? | Yes. `dt-client-context: tvt-capture` is in `client.client_context`. | same |
| Is query text complete? | No. String literals are masked: `filter event.kind == "*"`, `startsWith(log.source, "*")`. Metric keys, field names and `by:` lists are intact. | same |
| Do alert evaluations appear as queries? | Yes. The detector's query ran 22 times in the captured window, with `client.source` set to the analyzer name and `client.client_context` naming `builtin:davis.anomaly-detectors`. Its `user` is the detector's actor, a person. | same |
| Metric ingest billing events, and are any per metric key? | None in the window. The only billing events were log ingest (per bucket, 15 minute windows, `billed_bytes`) and log query (per query, with `query_id` and `user.email`). Nothing is per metric key. The `dt.billing.*` metrics exist but none splits by metric key. | `query/billing_usage_events_result.json` |
| Are metric queries billed? | Scanned bytes were 0 and no billing event followed. A `fetch logs` query was billed (2,577 bytes). | same |
| Unit price file? | 404 at `/platform/storage/files/v1/files/dt/dps-cost-control/unit-prices`. | `platform/unit_prices.json` |
| Account API with an OAuth client (`account-uac-read`, `account-env-read`)? | Subscriptions and rate cards load. Cost and usage load but are empty on a new trial. The rate card prices metric ingest per data point and log ingest, retention and query per gibibyte. | `account/*.json` |
| Buckets? | `/platform/storage/management/v1/bucket-definitions` with the read token (the seed token, which lacks the bucket definition scope, got 403): name, table, `retentionDays`, records and estimated bytes. | `platform/bucket_definitions.json` |
| Does the host billing metric name the host? (Dec 28, after one OneAgent host in Full-Stack mode was added) | No. `dt.billing.full_stack_monitoring.usage` and its Infrastructure and Foundation & Discovery siblings carry no dimension. Grouped by `dt.entity.host`, the read answers one row: the tenant's 52.0 GiB-hours under a null host, with the flag `CLASSIC_ENTITY_MIGRATION_ADVISED`. 0 bytes scanned. | `query/oneagent_host_billing_result.json`, `query/oneagent_metric_dimensions_result.json` |
| What names the host then? | The Full-Stack Monitoring billing events in `dt.system.events`: `dt.smartscape.host` (type `smartscape_id`), with `billed_gibibyte_hours` per 15 minute window. Summed per host they give one host, 52 events and 52.0 GiB-hours, the metric's total. 0 bytes scanned. | `query/oneagent_host_billing_events_result.json`, `query/oneagent_billing_event_sample_result.json` |
| How do a host's own metrics name it? | Every `dt.host.*` series (63 series of 48 keys) carries `dt.smartscape.host` and `host.name`, and none carries `dt.entity.host`. | `query/oneagent_metric_dimensions_result.json` |
| What do the host monitoring settings hold? | No object: `builtin:host.monitoring.mode` and `builtin:host.monitoring` list none in the tenant. The value in effect for the host is the default: `{"monitoringMode":"FULL_STACK"}` (schema 1.3) and `{"enabled":true}` (schema 1.4), origin `default`. | `platform/oneagent_settings_*.json`, `platform/oneagent_effective_*.json` |
| What does a host add to the billing events? | Full-Stack Monitoring per host, Traces - Ingest & Process per bucket (zero billed bytes here), and metric ingest with `monitoring_source` `fullstack` beside `other`. | `query/oneagent_billing_usage_summary_result.json` |

Not measured: record, concurrency and timeout limits (no query came near them), a host in Infrastructure or Foundation & Discovery mode (the trial's one host runs Full-Stack), a tenant whose billing metric names its hosts, more than one host, anything on a tenant with classic apps, and Managed.

## Decision

1. **The platform tier is the base tier.** A scan must work with a platform token alone. The classic tier adds readers (classic dashboards, metric events, classic SLOs) when a classic token is given, and each is a named gap when the tenant has classic apps and no token.
2. **The metric inventory comes from DQL**, the `metrics` command grouped by `metric.key`, with a scan limit and a record limit. The classic metrics API is an optional second source for `billable`, `lastWritten` and dimension cardinalities.
3. **Declared readers on the platform tier are four DQL holders:** anomaly detectors, platform SLOs, Dashboard tiles and Notebook sections. All go through `pkg/parse/dql`. A query it cannot read is an assumed reader.
4. **A ready-made document is not a reader.** A document with an `originAppId` is counted and listed, and does not keep a metric. Otherwise every built-in metric looks read on every tenant. An own document always counts. A private document the scanning user cannot see is a gap.
5. **A query event is evidence of a read for the metric keys and tables in its text**, never for a string value. Since literals are masked, tvt cannot tell which log source, service or attribute value a query filtered on. Log streams are judged by bucket and by declared readers, and a masked filter on a bucket is an assumed reader of every stream in it.
6. **An alert evaluation is not a person's read.** Events whose `client.source` is an analyzer, or whose `client.client_context` names a settings schema, are attributed to the declared reader and never counted as ad hoc use. tvt's own events are found by its `dt-client-context` value and dropped.
7. **The default scan sends metric and `dt.system.events` queries only.** Both scanned nothing. Any `fetch logs`, spans or events query is billed and stays behind a flag that states the scan limit. The deep scan (S25) is that flag: it queries logs and, since S25 item 2, spans, under a required budget. Events are not queried.
8. **Cost per metric key is an estimate.** Dynatrace bills metric ingest per data point and records no per-key billing. tvt's figure is data points per key from DQL times the rate card price, labelled as an estimate, and reconciled with the account's usage when that has data. The unit price file is not a source. Without an OAuth client there is no price, and the report says so.

## Consequences

- S19's inventory reads DQL first. Its classic metrics path stays written against the docs until a tenant with classic tokens is captured, and is marked untested.
- S20 gains anomaly detectors and platform SLOs, and treats metric events, classic SLOs and classic dashboards as the classic tier.
- S21 must handle masked literals and system-run queries before it counts anything as a person's read.
- S22 cannot rely on billing events for metrics.
- `scripts/capture-dynatrace-fixtures.sh` now takes the tenant's own documents first, reads settings through the passthrough and captures the metric inventory query.
- The seed's logs are not judged yet: no fixture shows a log reader, and reading logs back is billed.
- Since Dec 28 (S26), the host reader takes a Full-Stack host from the billing events when the billing metric names none: one more query over `dt.system.events`, sent only then. Billed host usage that neither names fails the scan, as it did before: Infrastructure or Foundation & Discovery usage with no host, and a metric that names some hosts and not others.
