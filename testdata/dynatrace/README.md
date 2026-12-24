# Dynatrace fixtures

Scrubbed responses from a Dynatrace tenant, used to test the Dynatrace source offline.

- `scripts/capture-dynatrace-fixtures.sh` writes raw responses to `raw/`, which is gitignored.
- `go run ./internal/dtfixture/cmd/dtscrub` (with `DT_ENVIRONMENT` and `DT_ACCOUNT_UUID` set, so it knows what to hide) turns them into the files here: the environment ID, account, emails, user and host names, entity IDs, IP addresses and tokens are replaced with stable fake values.
- `go test ./pkg/dtfixture/` fails if a file here holds a token, an email outside `example.com` or an environment ID other than `abc12345`.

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
- `query/host_billing_result.json` is the billed host monitoring per host. The tenant has no OneAgent, so it holds one row of zeros. `platform/settings_builtin_host_monitoring_mode.json` is empty for the same reason: nothing here shows what a host's row looks like.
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
