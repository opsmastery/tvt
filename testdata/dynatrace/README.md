# Dynatrace fixtures

Scrubbed responses from a Dynatrace tenant, used to test the Dynatrace source offline.

- `scripts/capture-dynatrace-fixtures.sh` writes raw responses to `raw/`, which is gitignored.
- `go run ./internal/dtfixture/cmd/dtscrub` (with `DT_ENVIRONMENT` and `DT_ACCOUNT_UUID` set, so it knows what to hide) turns them into the files here: the environment ID, account, emails, user and host names, entity IDs, IPv4, IPv6 and MAC addresses and tokens are replaced with stable fake values. Addresses become ones from the ranges reserved for documentation (`192.0.2.0/24`, `2001:db8::/32`, `00:00:5e:00:53:xx`), and an entity ID becomes its type and a small number (`HOST-0000000000000001`).
- `go test ./pkg/dtfixture/` fails if a file here holds a token, an email outside `example.com`, an environment ID other than `abc12345`, an IP or MAC address outside the documentation ranges, an entity ID the scrubber did not number, or a host name under a host field (`host.name`, `hostname` and the like) that is not a fake. Addresses, entity IDs and host names are checked twice: over each file's text, and over each JSON file's decoded values. Neither check can know a name inside free text.

The files here come from a platform-only trial tenant seeded by `tvt-lab`'s `dynatrace/seed.sh`, captured Dec 19, 2026. `index.tsv` lists each request and its HTTP status: a 403 or 404 is an answer, kept on purpose. Three things were cut by hand after scrubbing: the contents of Dynatrace's ready-made documents are left out and the document list keeps the two seeded documents and four ready-made entries; the query log keeps the seed's queries and one sample per other source, with its `types` block cut to one entry; the `_execute.json` copies are left out. [ADR 0015](../../docs/adr/0015-dynatrace-on-a-platform-only-tenant.md) says what each file shows.

`query/query_log_summary_result.json` is the read tvt's query log reader sends, captured the same day and cut to the seed's queries, tvt's own and eight others. It names no user: the query asks for counts.

`query/query_log_summary_apps_result.json` is the same read on Dec 20, cut to the queries sent from Dynatrace apps, minutes after the seed dashboard and notebook were opened once in a browser. The dashboard's two tile queries are in it, with the dashboard's URL in `client.source`. The notebook is not: opening it ran nothing. Two hand edits after scrubbing: the dashboard's ID is set to the one `platform/documents.json` uses, and the app host label in the URL is replaced.

`query/metric_data_points_result.json` is the data point count for the nine `tvt.seed.*` keys on Dec 20, and `query/metric_data_points_builtin_0_result.json` to `_4_` the same count for the 43 `dt.*` keys of `metric_series_result.json`, ten keys to a query in sorted order (Grail refuses more than ten: `TOO_MANY_METRIC_KEYS_IN_TIMESERIES`). Only the records, types and the scan counters are kept.

## Cost, bucket, log and host captures (Dec 20, 2026)

Captured for S22 to S24 from the same tenant a day after the seed, with the read token and the account OAuth client. Each `query/<name>_request.json` holds the query sent.

- `query/billing_usage_events_result.json` replaces the Dec 19 file: 35 days of billing usage events, 34 records. The tenant now has four kinds: log ingest (15 minute windows, `billed_bytes`), log query (per query, `query_id`), log retain (one event an hour with the bucket's stored bytes) and metric ingest (`data_points`, `metric.type`, `monitoring_source`, per bucket and 15 minute window). The metric events were not there on Dec 19: they arrive hours after the window they bill. None names a metric key.
- `query/billing_usage_summary_result.json` is the read the billing reader sends: usage per capability, bucket, metric source and host.
- `query/query_spend_summary_result.json` is the read the query spend finding sends: billed query events joined to the query that ran, on `query_id`.
- `query/log_records_by_service_result.json` and `query/log_pipeline_records_result.json` are the free views of log volume: records per service and status, and records per pipeline and bucket. Neither names a `log.source`, and a `DEBUG` log level arrives with status `INFO`.
- `query/log_volume_by_source_result.json` is the one billed read here: `fetch logs` over 15 minutes, grouped by bucket and `log.source`. It scanned 102,586 bytes (320 records). The capture script sends it only with `SECTIONS=logs-billed`.
- `query/host_billing_result.json` is the billed host monitoring per host. The tenant has no OneAgent, so it holds one row of zeros. `platform/settings_builtin_host_monitoring_mode.json` is empty for the same reason: nothing here shows what a host's row looks like. The Dec 28 captures below do.
- `account/usage.json`, `account/cost.json`, `account/environments_usage.json` and `account/environments_cost.json` now hold data: usage and cost per capability and day. `account/subscription.json` is the subscription with its budget and capability list.
- `platform/bucket_definitions.json` replaces the Dec 19 file: four buckets now report records and estimated bytes.
- `platform/schema_*.json` are the settings schemas a recommendation snippet is checked against.
- Answers kept on purpose: `platform/workflows.json` is 403 (the token has no workflow scope) and `platform/openpipeline_configuration_*.json` are 404 (the per-configuration path does not exist: the list in `openpipeline_configurations.json` is the source).

Every query above but the log one read `dt.system.events` or metrics and scanned 0 bytes.

Read a scrubbed file before committing it. A name inside free text, such as a dashboard title, is hidden only when you pass it with `-hide`.

## Deep scan captures (Dec 24, 2026)

Captured for S25 from the same tenant with the read token. Both are billed reads of `logs`, sent with the owner's word.

- `query/deep_log_sources_result.json` is the read a deep scan sends for one bucket: records and content length per `log.source` in `default_logs` over 30 days. It scanned 1,744,233 bytes (5,441 records) and holds the three seeded sources.
- `query/deep_log_sources_sampled_result.json` is the same read at `samplingRatio: 10`. It scanned 164,126 bytes (512 records), the answer is marked `sampled`, and the source with one record is not in it.

## Deep scan span captures (Dec 28, 2026)

Captured for S25 item 2 from the same tenant with the read token, the day after the OneAgent host was added. `SECTIONS=spans-billed SPAN_BUCKET=default_spans` of the capture script sends them. Two are billed reads of `spans`, sent with the owner's word, each with a 1 GiB scan limit. The files are named `deep_span_*`, and no earlier fixture was replaced.

- `query/deep_span_services_result.json` is the read a deep scan sends for one spans bucket: the count of spans, how many carry `dt.ingest.size`, and the sum of those sizes, per `dt.service.name`, `service.name` and `dt.smartscape.service` in `default_spans` over 30 days. It scanned 25,907,526 bytes (21,420 records) and holds one row: 21,419 spans, all with a size, 22,050,905 bytes, `service.name` null. Every span on the tenant came from OneAgent on the one host and belongs to one Node.js service, which Dynatrace named after its listen address, `[::]:3000`. That is the service's name as detected, not an address of the machine, and it is kept.
- `query/deep_span_services_sampled_result.json` is the same read at `samplingRatio: 10`. It scanned 2,564,950 bytes (2,122 records), the answer is marked `sampled`, and it holds 2,121 spans and 2,181,969 bytes.
- `query/deep_span_trace_billing_result.json` is a read of the trace ingest billing events (`Traces - Ingest & Process`) in `dt.system.events`, not billed, 0 bytes scanned. One row: 56 events on `default_spans` with licensing type `fullstack-adaptive`, 22,022,095 ingested bytes, 21,391 ingested spans, and no event with `billed_bytes`. The scan does not send this query: it takes billed trace bytes from the billing usage read (`oneagent_billing_usage_summary_result.json` holds the same events as one row with zero billed bytes). It is here as the record that these events carry ingested and not billed bytes.
- `platform/deep_span_bucket_definitions.json` is the bucket definitions later the same day, with `default_spans` holding 20,407 records (retention 10 days) and `default_logs` 25,775. The Dec 20 `bucket_definitions.json` has the spans bucket empty.

One more billed read was sent before these and is not a fixture: a summary of the spans by bucket, source and service fields with 20 whole spans appended, to learn which field names the service and whether a span has a size. It scanned 25,762,066 bytes. Its answer holds span content and stayed outside the repo. Hours later the tenant's billing events held three `Traces - Query` events with 54,234,542 billed bytes in all: the scanned bytes of these three reads, to the byte.

What the scrub was checked for. The service's entity ID and the query IDs were replaced by the scrubber. The files hold no host name, IP address, trace ID or span ID: the queries return none. Every real value of the tenant found in the raw answers (environment ID, account, host name, IP addresses, entity IDs, query IDs) was counted in the scrubbed output, ignoring case: none was left. The only cut after scrubbing is the `_execute.json` copies.

Not captured: a span sent over OTLP (so no span named by `service.name`), a span with no service, a span with no `dt.ingest.size`, a tenant with more than one service or spans bucket, and a trace ingest billing event with billed bytes.

## OneAgent host captures (Dec 28, 2026)

Captured for S26 from the same tenant with the read token, after one host with OneAgent in Full-Stack mode was added to it on Dec 27. `SECTIONS=hosts` of the capture script sends them: five queries, each on metrics or on `dt.system.events`, and four settings GETs. Every query scanned 0 bytes. The files are named `oneagent_*`, and no earlier fixture was replaced.

- `query/oneagent_host_billing_result.json` is the read the host reader sends, the same query as `host_billing_request.json`. It holds one row: 52.0 Full-Stack GiB-hours under a null `dt.entity.host`, with the flag `CLASSIC_ENTITY_MIGRATION_ADVISED`. The billing metric names no host on this tenant.
- `query/oneagent_host_billing_events_result.json` is the second read the host reader sends when that happens: the Full-Stack Monitoring billing events summed per `dt.smartscape.host`. One host, 52 events, 52.0 GiB-hours, the metric's total. The two windows are not the same to the minute: the metric answered for whole days (Dec 19 to the end of Dec 28) and the events for the nine days up to the query.
- `query/oneagent_billing_event_sample_result.json` is three of those events as they are: `dt.smartscape.host` (type `smartscape_id`), `billed_gibibyte_hours`, and a 15 minute window in `usage.start` and `usage.end`. Their `event.id` values are opaque strings no pattern finds, so they were passed to the scrubber with `-hide` and read `SCRUBBED`.
- `query/oneagent_billing_usage_summary_result.json` is the read the billing reader sends, ten rows. New with the host: Full-Stack Monitoring (the one row that names a host), Traces - Ingest & Process on `default_spans` (zero billed bytes), and metric ingest with `monitoring_source` `fullstack` beside `other`. The event ingest, query and retain rows on `default_davis_custom_events` are not host monitoring.
- `query/oneagent_metric_dimensions_result.json` is the `metrics` listing of the `dt.billing.*` and `dt.host.*` series, 77 records: 14 billing keys and 63 series of 48 host keys. The host monitoring billing metrics carry no dimension at all. Every `dt.host.*` series names the host with `dt.smartscape.host` and `host.name`, and none has `dt.entity.host`. `dt.source_entity` is the series' own entity: the host, a disk or a network interface. The DNS series carry a `dnsServerIp`.
- `platform/oneagent_settings_builtin_host_monitoring_mode.json` and `platform/oneagent_settings_builtin_host_monitoring.json` are the objects of both schemas in the whole tenant: none.
- `platform/oneagent_effective_builtin_host_monitoring_mode.json` and `platform/oneagent_effective_builtin_host_monitoring.json` are the values in effect for the host (`settings/effectiveValues`, scope: the host): `{"monitoringMode":"FULL_STACK"}` under schema 1.3 and `{"enabled":true}` under schema 1.4, both with origin `default`. Nobody set the mode: Full-Stack is what a host gets. The schema fixture `platform/schema_builtin_host_monitoring_mode.json` is that version 1.3.

What the scrub was checked for. Beside the environment ID, the raw capture held the host's name, an IPv4 and an IPv6 address (the DNS servers the host asks: the scrubber had no IPv6 rule until this capture), four entity IDs (the host, two disks, one network interface), the query IDs, and the billing events' IDs. No MAC address was in it. Before the files were copied here, every real value of each kind and the account were counted in the scrubbed output, ignoring case: none was left. The raw files stayed outside the repo. The only cut after scrubbing is the `_execute.json` copies.

Not captured: a host in Infrastructure or Foundation & Discovery mode, a tenant whose billing metric names its hosts, and anything with more than one host.
