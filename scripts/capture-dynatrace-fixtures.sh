#!/usr/bin/env bash
# Capture real Dynatrace API responses into testdata/dynatrace/raw/, so the
# Dynatrace source can be written and tested against what a tenant returns
# (S18). The raw directory is gitignored: responses hold tenant IDs, user
# emails and host names. Run the scrubber before anything is committed:
#
#   go run ./internal/dtfixture/cmd/dtscrub -in testdata/dynatrace/raw -out testdata/dynatrace
#
# Read-only. Every call is a GET, except two: POST query:execute, which
# starts a DQL read, and, when an OAuth client is set, the SSO token
# request. No settings, document or bucket is written.
#
# Cost: the default sections send DQL only to dt.system.events and to
# metrics, each query with a 1 GiB scan limit and a record limit. Neither
# scanned a byte on the tenant ADR 0015 was written from (see the
# scannedBytes it prints).
#
# The section "logs-billed" is not a default. It sends one fetch logs
# query, which Dynatrace bills per GiB scanned, over the window you give:
#
#   SECTIONS=logs-billed LOG_FROM=2026-12-20T15:15:00Z LOG_TO=2026-12-20T15:30:00Z \
#     scripts/capture-dynatrace-fixtures.sh
#
# The section "hosts" is not a default either. It is for a tenant with a
# OneAgent host (S26): the host billing metric, the Full-Stack billing
# events per host, the billing usage, the dimensions of the dt.billing.*
# and dt.host.* metrics, and the host monitoring settings. It costs what
# the default sections cost: its queries are on metrics and on
# dt.system.events, and the rest are settings GETs. Its files are named
# oneagent_*. A run writes a new index.tsv, so give it its own OUT:
#
#   SECTIONS=hosts OUT=/somewhere/outside/the/repo scripts/capture-dynatrace-fixtures.sh
#
# A host's answers name it in more ways than a tenant's: entity IDs, IPv4
# and IPv6 addresses, and the opaque IDs of its billing events. The
# scrubber replaces the first three. Hide the event IDs with -hide, and
# count what is left of every real value before anything is committed
# (testdata/dynatrace/README.md).
#
# The section "spans-billed" is not a default. It is for a tenant that
# holds spans (S25 item 2): the two reads a deep scan's span volume per
# service is tested against. Both are fetch spans queries, which Dynatrace
# bills per GiB scanned: the read tvt sends for one spans bucket over 30
# days, and the same read at one span in ten. It also sends two reads that
# cost nothing: the bucket definitions and the trace ingest billing events
# per bucket and licensing type. Its files are named deep_span_*. Run it
# with the bucket owner's word only, and give it its own OUT:
#
#   SECTIONS=spans-billed SPAN_BUCKET=default_spans OUT=/somewhere/outside/the/repo \
#     scripts/capture-dynatrace-fixtures.sh
#
#   DT_ENVIRONMENT           environment ID, the abc12345 in abc12345.apps.dynatrace.com
#   DT_PLATFORM_TOKEN        platform token (read scopes from the spec's tier A)
#   DT_API_TOKEN             classic access token (tier B)
#   DT_ACCOUNT_UUID, DT_OAUTH_CLIENT_ID, DT_OAUTH_CLIENT_SECRET   optional (tier C)
#   SECTIONS                 default "classic platform query cost account"
#   LOG_FROM, LOG_TO         the window of the billed log query (logs-billed only)
#   SPAN_BUCKET              the spans bucket of the billed span queries (spans-billed only)
#   OUT                      default testdata/dynatrace/raw
#
#   scripts/capture-dynatrace-fixtures.sh check     print the plan, send nothing
#   scripts/capture-dynatrace-fixtures.sh           capture
set -euo pipefail

MODE="${1:-capture}"
SECTIONS="${SECTIONS:-classic platform query cost account}"
OUT="${OUT:-testdata/dynatrace/raw}"
: "${DT_ENVIRONMENT:?set DT_ENVIRONMENT to the environment ID}"
case "$DT_ENVIRONMENT" in
  *[!a-z0-9]*) echo "DT_ENVIRONMENT must be the bare ID (lower-case letters and digits), not a URL" >&2; exit 2 ;;
esac
LIVE="https://${DT_ENVIRONMENT}.live.dynatrace.com"
APPS="https://${DT_ENVIRONMENT}.apps.dynatrace.com"
ACCOUNT_API="https://api.dynatrace.com"
SSO="https://sso.dynatrace.com/sso/oauth2/token"
SCAN_LIMIT_GIB=1
RECORD_LIMIT=1000
SUMMARY_LIMIT=100000
BILLING_DAYS=35   # billing events: a full month and a margin
METRIC_DAYS=9     # Grail answers metric commands for the last 10 days only
SPAN_DAYS=30      # the window of a deep scan's span read: scan --window's default

command -v curl >/dev/null || { echo "missing curl" >&2; exit 1; }
command -v jq   >/dev/null || { echo "missing jq" >&2; exit 1; }
want() { case " $SECTIONS " in *" $1 "*) return 0 ;; esac; return 1; }
have() { eval "[ -n \"\${$1:-}\" ]"; }

if [ "$MODE" = check ]; then
  echo "environment:  $DT_ENVIRONMENT"
  echo "sections:     $SECTIONS"
  echo "output:       $OUT (gitignored)"
  for v in DT_PLATFORM_TOKEN DT_API_TOKEN DT_ACCOUNT_UUID DT_OAUTH_CLIENT_ID DT_OAUTH_CLIENT_SECRET; do
    if have "$v"; then echo "$v: set"; else echo "$v: not set"; fi
  done
  echo "DQL queries:  on dt.system.events and metrics only, each limited to ${SCAN_LIMIT_GIB} GiB scanned"
  if want hosts; then echo "hosts:        five more queries on metrics and dt.system.events, and up to four settings GETs"; fi
  if want logs-billed; then echo "BILLED:       one fetch logs query from ${LOG_FROM:-?} to ${LOG_TO:-?}, limited to ${SCAN_LIMIT_GIB} GiB scanned"; fi
  if want spans-billed; then echo "BILLED:       two fetch spans queries over the last ${SPAN_DAYS} days of ${SPAN_BUCKET:-?}, each limited to ${SCAN_LIMIT_GIB} GiB scanned"; fi
  echo "nothing was sent"
  exit 0
fi
[ "$MODE" = capture ] || { echo "usage: $0 [check]" >&2; exit 2; }

mkdir -p "$OUT/classic" "$OUT/platform" "$OUT/query" "$OUT/account"
INDEX="$OUT/index.tsv"
printf 'file\tstatus\tbytes\trequest\n' > "$INDEX"
FAILED=0

# get <classic|platform|account> <out file> <url> [curl args...]
# Saves the body whatever the status, and records the status: a 403 or 404
# is an answer the ADR needs, not a capture failure. Never prints a token.
get() {
  local kind="$1" out="$2" url="$3"; shift 3
  local auth status
  case "$kind" in
    classic)  auth="Authorization: Api-Token ${DT_API_TOKEN}" ;;
    platform) auth="Authorization: Bearer ${DT_PLATFORM_TOKEN}" ;;
    account)  auth="Authorization: Bearer ${ACCOUNT_TOKEN}" ;;
  esac
  status="$(curl -sS --max-redirs 0 -o "$OUT/$out" -w '%{http_code}' \
    -H "$auth" -H 'Accept: application/json' -H 'User-Agent: tvt-capture' "$@" "$url" || echo 000)"
  printf '%s\t%s\t%s\tGET %s\n' "$out" "$status" "$(wc -c < "$OUT/$out" 2>/dev/null | tr -d ' ' || echo 0)" "${url%%\?*}" >> "$INDEX"
  printf '  %s  %s\n' "$status" "$out"
  [ "$status" != 000 ] || FAILED=$((FAILED+1))
}

SETTINGS_SCHEMAS="builtin:anomaly-detection.metric-events builtin:davis.anomaly-detectors \
builtin:logmonitoring.schemaless-log-metric builtin:logmonitoring.log-events \
builtin:logmonitoring.log-storage-settings builtin:logmonitoring.log-custom-attributes \
builtin:openpipeline.logs.pipelines builtin:openpipeline.spans.pipelines \
builtin:host.monitoring.mode builtin:host.monitoring \
builtin:openpipeline.logs.routing builtin:openpipeline.logs.ingest-sources \
builtin:openpipeline.metrics.pipelines builtin:openpipeline.metrics.routing \
builtin:logmonitoring.custom-log-source-settings"
# The schemas a recommendation snippet is checked against (S24).
LEVER_SCHEMAS="builtin:host.monitoring.mode builtin:logmonitoring.log-storage-settings \
builtin:openpipeline.logs.pipelines builtin:openpipeline.logs.routing builtin:openpipeline.metrics.pipelines"

if want classic; then
  if have DT_API_TOKEN; then
    echo "classic API ($LIVE)"
    get classic classic/metrics_p1.json "$LIVE/api/v2/metrics" -G \
      --data-urlencode 'pageSize=500' \
      --data-urlencode 'fields=+billable,+lastWritten,+dimensionCardinalities,+created,+dimensionDefinitions,+impactRelevant,+rootCauseRelevant,+tags,+unit'
    next="$(jq -r '.nextPageKey // empty' "$OUT/classic/metrics_p1.json" 2>/dev/null || true)"
    if [ -n "$next" ]; then
      get classic classic/metrics_p2.json "$LIVE/api/v2/metrics" -G --data-urlencode "nextPageKey=$next"
    fi
    get classic classic/slo.json "$LIVE/api/v2/slo" -G --data-urlencode 'pageSize=500' --data-urlencode 'enabledSlos=all'
    get classic classic/settings_schemas.json "$LIVE/api/v2/settings/schemas"
    for s in $SETTINGS_SCHEMAS; do
      f="classic/settings_$(printf '%s' "$s" | tr ':.' '__').json"
      get classic "$f" "$LIVE/api/v2/settings/objects" -G \
        --data-urlencode "schemaIds=$s" --data-urlencode 'pageSize=500' \
        --data-urlencode 'fields=objectId,value,scope,schemaId,schemaVersion,modificationInfo'
      get classic "classic/schema_$(printf '%s' "$s" | tr ':.' '__').json" "$LIVE/api/v2/settings/schemas/$s"
    done
    get classic classic/dashboards.json "$LIVE/api/config/v1/dashboards"
    n=0
    for id in $(jq -r '.dashboards[]?.id' "$OUT/classic/dashboards.json" 2>/dev/null | head -20); do
      n=$((n+1)); get classic "classic/dashboard_${n}.json" "$LIVE/api/config/v1/dashboards/$id"
    done
    get classic classic/problems.json "$LIVE/api/v2/problems" -G --data-urlencode 'pageSize=50' --data-urlencode 'from=now-7d'
  else
    echo "classic API: skipped, DT_API_TOKEN is not set"
  fi
fi

if want platform; then
  if have DT_PLATFORM_TOKEN; then
    echo "platform API ($APPS)"
    get platform platform/bucket_definitions.json "$APPS/platform/storage/management/v1/bucket-definitions" -G \
      --data-urlencode 'add-fields=estimatedUncompressedBytes,records'
    get platform platform/slos.json "$APPS/platform/slo/v1/slos" -G --data-urlencode 'page-size=200'
    get platform platform/documents.json "$APPS/platform/document/v1/documents" -G --data-urlencode 'page-size=500'
    n=0
    # A tenant ships hundreds of ready-made documents, each with an originAppId.
    # The customer's own have none: take those first.
    for id in $(jq -r '[.documents[]? | select(.type == "dashboard" or .type == "notebook")] | sort_by(.originAppId != null) | .[].id' "$OUT/platform/documents.json" 2>/dev/null | head -20); do
      n=$((n+1)); get platform "platform/document_${n}_content.json" "$APPS/platform/document/v1/documents/$id/content"
    done
    get platform platform/openpipeline_configurations.json "$APPS/platform/openpipeline/v1/configurations"
    get platform platform/unit_prices.json "$APPS/platform/storage/files/v1/files/dt/dps-cost-control/unit-prices"
    # Do platform scopes reach the classic endpoints through /platform/classic/?
    get platform platform/classic_metrics.json "$APPS/platform/classic/environment-api/v2/metrics" -G --data-urlencode 'pageSize=10'
    get platform platform/classic_settings.json "$APPS/platform/classic/environment-api/v2/settings/objects" -G \
      --data-urlencode 'schemaIds=builtin:anomaly-detection.metric-events' --data-urlencode 'pageSize=10'
    get platform platform/classic_dashboards.json "$APPS/platform/classic/config/v1/dashboards"
    # Settings are readable through the passthrough with settings:objects:read.
    get platform platform/settings_schemas.json "$APPS/platform/classic/environment-api/v2/settings/schemas"
    for s in $SETTINGS_SCHEMAS; do
      get platform "platform/settings_$(printf '%s' "$s" | tr ':.' '__').json" "$APPS/platform/classic/environment-api/v2/settings/objects" -G \
        --data-urlencode "schemaIds=$s" --data-urlencode 'pageSize=500' \
        --data-urlencode 'fields=objectId,value,scope,schemaId,schemaVersion'
    done
    for s in $LEVER_SCHEMAS; do
      get platform "platform/schema_$(printf '%s' "$s" | tr ':.' '__').json" "$APPS/platform/classic/environment-api/v2/settings/schemas/$s"
    done
    for c in logs metrics; do
      get platform "platform/openpipeline_configuration_${c}.json" "$APPS/platform/openpipeline/v1/configurations/$c"
    done
    get platform platform/workflows.json "$APPS/platform/automation/v1/workflows"
  else
    echo "platform API: skipped, DT_PLATFORM_TOKEN is not set"
  fi
fi

# dql <name> <query>: execute, poll until done, save every answer.
dql() {
  local name="$1" query="$2" records="${3:-$RECORD_LIMIT}" status token state i
  jq -n --arg q "$query" --argjson gib "$SCAN_LIMIT_GIB" --argjson n "$records" \
    '{query: $q, maxResultRecords: $n, defaultScanLimitGbytes: $gib, requestTimeoutMilliseconds: 30000, fetchTimeoutSeconds: 120}' \
    > "$OUT/query/${name}_request.json"
  status="$(curl -sS --max-redirs 0 -o "$OUT/query/${name}_execute.json" -w '%{http_code}' -X POST \
    -H "Authorization: Bearer ${DT_PLATFORM_TOKEN}" -H 'Accept: application/json' \
    -H 'Content-Type: application/json' -H 'User-Agent: tvt-capture' \
    -H 'dt-client-context: tvt-capture' \
    --data-binary "@$OUT/query/${name}_request.json" "$APPS/platform/storage/query/v1/query:execute" || echo 000)"
  printf '%s\t%s\t-\tPOST query:execute\n' "query/${name}_execute.json" "$status" >> "$INDEX"
  printf '  %s  query/%s_execute.json\n' "$status" "$name"
  [ "$status" != 000 ] || { FAILED=$((FAILED+1)); return 0; }
  cp "$OUT/query/${name}_execute.json" "$OUT/query/${name}_result.json"
  token="$(jq -r '.requestToken // empty' "$OUT/query/${name}_execute.json" 2>/dev/null || true)"
  state="$(jq -r '.state // empty' "$OUT/query/${name}_execute.json" 2>/dev/null || true)"
  i=0
  while [ -n "$token" ] && [ "$state" != SUCCEEDED ] && [ "$state" != FAILED ] && [ "$state" != CANCELLED ] && [ "$i" -lt 60 ]; do
    i=$((i+1)); sleep 2
    get platform "query/${name}_result.json" "$APPS/platform/storage/query/v1/query:poll" -G \
      --data-urlencode "request-token=$token" --data-urlencode 'request-timeout-milliseconds=10000' >/dev/null
    state="$(jq -r '.state // empty' "$OUT/query/${name}_result.json" 2>/dev/null || true)"
  done
  printf '        state=%s records=%s scannedBytes=%s notifications=%s\n' "${state:-none}" \
    "$(jq -r '.result.records | length' "$OUT/query/${name}_result.json" 2>/dev/null || echo '?')" \
    "$(jq -r '.result.metadata.grail.scannedBytes // "?"' "$OUT/query/${name}_result.json" 2>/dev/null || echo '?')" \
    "$(jq -r '.result.metadata.grail.notifications | length' "$OUT/query/${name}_result.json" 2>/dev/null || echo '?')"
}

if want query; then
  if have DT_PLATFORM_TOKEN; then
    echo "DQL ($APPS), ${SCAN_LIMIT_GIB} GiB scan limit, ${RECORD_LIMIT} records each"
    dql query_execution_events "fetch dt.system.events, scanLimitGBytes:${SCAN_LIMIT_GIB} | filter event.kind == \"QUERY_EXECUTION_EVENT\" | sort timestamp desc | limit ${RECORD_LIMIT}"
    # The metric inventory when the classic metrics API is out of reach.
    dql metric_series "metrics | summarize series = count(), by: {metric.key} | sort metric.key asc | limit ${RECORD_LIMIT}"
    # The read tvt's query log reader sends: grouped by text and sender, no user named.
    dql query_log_summary "fetch dt.system.events, from: now()-7d, scanLimitGBytes: ${SCAN_LIMIT_GIB} | filter event.kind == \"QUERY_EXECUTION_EVENT\" | fieldsAdd tvt_context = if(client.client_context == \"tvt\" or client.client_context == \"tvt-capture\", client.client_context) | summarize {runs = count(), first = min(timestamp), last = max(timestamp), users = countDistinct(user), failed = countIf(status != \"SUCCEEDED\"), scanned_bytes = sum(scanned_bytes)}, by: {query_string, table, client.source, client.application_context, tvt_context} | sort runs desc | limit ${RECORD_LIMIT}"
    dql billing_usage_events "fetch dt.system.events, from: now()-${BILLING_DAYS}d, scanLimitGBytes:${SCAN_LIMIT_GIB} | filter event.kind == \"BILLING_USAGE_EVENT\" | sort timestamp desc | limit ${RECORD_LIMIT}"
  else
    echo "DQL: skipped, DT_PLATFORM_TOKEN is not set"
  fi
fi

# The reads the cost, bucket, log and host findings send (S22, S24). All
# are on dt.system.events or metrics.
if want cost; then
  if have DT_PLATFORM_TOKEN; then
    echo "DQL for cost ($APPS), ${SCAN_LIMIT_GIB} GiB scan limit each"
    # Billed usage per capability, bucket, metric source and host.
    dql billing_usage_summary "fetch dt.system.events, from: now()-${BILLING_DAYS}d, scanLimitGBytes: ${SCAN_LIMIT_GIB} | filter event.kind == \"BILLING_USAGE_EVENT\" | dedup event.id | summarize {events = count(), billed_bytes = sum(toLong(billed_bytes)), data_points = sum(toLong(data_points)), gibibyte_hours = sum(toDouble(billed_gibibyte_hours)), first = min(timestamp), last = max(timestamp)}, by: {event.type, usage.bucket, monitoring_source, dt.smartscape.host} | sort event.type asc, usage.bucket asc | limit ${SUMMARY_LIMIT}" "$SUMMARY_LIMIT"
    # Billed queries joined to what ran them.
    dql query_spend_summary "fetch dt.system.events, from: now()-${BILLING_DAYS}d, scanLimitGBytes: ${SCAN_LIMIT_GIB} | filter event.kind == \"BILLING_USAGE_EVENT\" and isNotNull(query_id) | dedup event.id | fields query_id, capability = event.type, billed_bytes = toLong(billed_bytes) | join [fetch dt.system.events, from: now()-${BILLING_DAYS}d | filter event.kind == \"QUERY_EXECUTION_EVENT\" | fields query_id, query_string, table, bucket, source = client.source, app = client.application_context, context = client.client_context], on: {query_id}, kind: leftOuter, prefix: \"q.\" | summarize {queries = count(), billed_bytes = sum(billed_bytes)}, by: {capability, q.query_string, q.table, q.bucket, q.source, q.app, q.context} | sort billed_bytes desc | limit ${SUMMARY_LIMIT}" "$SUMMARY_LIMIT"
    # Log records per service and status: the only free view inside a bucket.
    dql log_records_by_service "timeseries records = sum(dt.log.status_per_entity_count), by: {service.name, status, orig.dt.system.bucket, dt.openpipeline.source}, from: now()-${METRIC_DAYS}d, interval: 24h | fields service.name, status, orig.dt.system.bucket, dt.openpipeline.source, records = arraySum(records) | limit ${SUMMARY_LIMIT}" "$SUMMARY_LIMIT"
    dql log_pipeline_records "timeseries records = sum(dt.sfm.openpipeline.pipelines_out.records), by: {configuration, bucket_name, pipeline_id, dt.openpipeline.source}, from: now()-${METRIC_DAYS}d, interval: 24h | filter configuration == \"logs\" | fields configuration, bucket_name, pipeline_id, dt.openpipeline.source, records = arraySum(records) | limit ${SUMMARY_LIMIT}" "$SUMMARY_LIMIT"
    # Billed host monitoring per host.
    dql host_billing "timeseries {full_stack = sum(dt.billing.full_stack_monitoring.usage), infrastructure = sum(dt.billing.infrastructure_monitoring.usage), foundation = sum(dt.billing.foundation_and_discovery.usage)}, by: {dt.entity.host}, union: true, from: now()-${METRIC_DAYS}d, interval: 24h | fields dt.entity.host, full_stack = arraySum(full_stack), infrastructure = arraySum(infrastructure), foundation = arraySum(foundation) | limit ${SUMMARY_LIMIT}" "$SUMMARY_LIMIT"
  else
    echo "DQL for cost: skipped, DT_PLATFORM_TOKEN is not set"
  fi
fi

# The reads a host's row, its question and its lever come from (S26), for
# a tenant with a OneAgent host. Every query is on metrics or on
# dt.system.events, and the rest are settings GETs. Files are named
# oneagent_*, so the captures of a tenant with no host are kept.
if want hosts; then
  if have DT_PLATFORM_TOKEN; then
    echo "hosts ($APPS), ${SCAN_LIMIT_GIB} GiB scan limit each"
    # Billed host monitoring from the billing metrics, as the host reader asks.
    dql oneagent_host_billing "timeseries {full_stack = sum(dt.billing.full_stack_monitoring.usage), infrastructure = sum(dt.billing.infrastructure_monitoring.usage), foundation = sum(dt.billing.foundation_and_discovery.usage)}, by: {dt.entity.host}, union: true, from: now()-${METRIC_DAYS}d, interval: 24h | fields dt.entity.host, full_stack = arraySum(full_stack), infrastructure = arraySum(infrastructure), foundation = arraySum(foundation) | limit ${SUMMARY_LIMIT}" "$SUMMARY_LIMIT"
    # The billing events of Full-Stack Monitoring per host: they name the
    # host when the billing metric does not.
    dql oneagent_host_billing_events "fetch dt.system.events, from: now()-${METRIC_DAYS}d, scanLimitGBytes: ${SCAN_LIMIT_GIB} | filter event.kind == \"BILLING_USAGE_EVENT\" and event.type == \"Full-Stack Monitoring\" | dedup event.id | summarize {events = count(), gibibyte_hours = sum(toDouble(billed_gibibyte_hours))}, by: {dt.smartscape.host} | sort dt.smartscape.host asc | limit ${SUMMARY_LIMIT}" "$SUMMARY_LIMIT"
    # Three of those events as they are: the fields one carries.
    dql oneagent_billing_event_sample "fetch dt.system.events, from: now()-${METRIC_DAYS}d, scanLimitGBytes: ${SCAN_LIMIT_GIB} | filter event.kind == \"BILLING_USAGE_EVENT\" and event.type == \"Full-Stack Monitoring\" | sort timestamp desc | limit 3"
    # Billed usage per capability, bucket, metric source and host, as the billing reader asks.
    dql oneagent_billing_usage_summary "fetch dt.system.events, from: now()-${BILLING_DAYS}d, scanLimitGBytes: ${SCAN_LIMIT_GIB} | filter event.kind == \"BILLING_USAGE_EVENT\" | dedup event.id | summarize {events = count(), billed_bytes = sum(toLong(billed_bytes)), data_points = sum(toLong(data_points)), gibibyte_hours = sum(toDouble(billed_gibibyte_hours)), first = min(timestamp), last = max(timestamp)}, by: {event.type, usage.bucket, monitoring_source, dt.smartscape.host} | sort event.type asc, usage.bucket asc | limit ${SUMMARY_LIMIT}" "$SUMMARY_LIMIT"
    # The dimensions the billing metrics and the host metrics carry: how a host is named.
    dql oneagent_metric_dimensions "metrics from: now()-${METRIC_DAYS}d | filter startsWith(metric.key, \"dt.billing.\") or startsWith(metric.key, \"dt.host.\") | sort metric.key asc | limit ${RECORD_LIMIT}"
    # The monitoring mode settings: the objects, and for the first billed
    # host the value in effect, which is the schema's default when the host
    # has no object of its own.
    host="$(jq -r '[.result.records[]?."dt.smartscape.host" | select(. != null)][0] // empty' "$OUT/query/oneagent_host_billing_events_result.json" 2>/dev/null || true)"
    for s in builtin:host.monitoring.mode builtin:host.monitoring; do
      f="$(printf '%s' "$s" | tr ':.' '__')"
      get platform "platform/oneagent_settings_${f}.json" "$APPS/platform/classic/environment-api/v2/settings/objects" -G \
        --data-urlencode "schemaIds=$s" --data-urlencode 'pageSize=500' \
        --data-urlencode 'fields=objectId,value,scope,schemaId,schemaVersion'
      if [ -n "$host" ]; then
        get platform "platform/oneagent_effective_${f}.json" "$APPS/platform/classic/environment-api/v2/settings/effectiveValues" -G \
          --data-urlencode "schemaIds=$s" --data-urlencode "scope=$host" \
          --data-urlencode 'fields=value,origin,schemaId,schemaVersion'
      fi
    done
    [ -n "$host" ] || echo "  no billing event names a host: the effective settings were not read"
  else
    echo "hosts: skipped, DT_PLATFORM_TOKEN is not set"
  fi
fi

# One billed query: log volume per source inside each bucket.
if want logs-billed; then
  : "${LOG_FROM:?logs-billed needs LOG_FROM, the start of the window (RFC 3339)}"
  : "${LOG_TO:?logs-billed needs LOG_TO, the end of the window (RFC 3339)}"
  if have DT_PLATFORM_TOKEN; then
    echo "BILLED DQL ($APPS): fetch logs from $LOG_FROM to $LOG_TO, ${SCAN_LIMIT_GIB} GiB scan limit"
    dql log_volume_by_source "fetch logs, from: \"${LOG_FROM}\", to: \"${LOG_TO}\", scanLimitGBytes: ${SCAN_LIMIT_GIB} | summarize {records = count(), content_bytes = sum(stringLength(content))}, by: {dt.system.bucket, log.source, service.name, loglevel, status} | sort records desc | limit ${SUMMARY_LIMIT}" "$SUMMARY_LIMIT"
  else
    echo "BILLED DQL: skipped, DT_PLATFORM_TOKEN is not set"
  fi
fi

# Span volume per service inside one spans bucket (S25 item 2): the read
# a deep scan sends, whole and at one span in ten. Both are billed. The
# bucket definitions and the trace ingest billing events are not.
if want spans-billed; then
  : "${SPAN_BUCKET:?spans-billed needs SPAN_BUCKET, the spans bucket to read}"
  case "$SPAN_BUCKET" in
    *[!a-z0-9_-]*) echo "SPAN_BUCKET must be a bucket name (lower-case letters, digits, _ and -)" >&2; exit 2 ;;
  esac
  if have DT_PLATFORM_TOKEN; then
    echo "span volume ($APPS): bucket definitions and trace ingest billing events, not billed"
    get platform platform/deep_span_bucket_definitions.json "$APPS/platform/storage/management/v1/bucket-definitions" -G \
      --data-urlencode 'add-fields=estimatedUncompressedBytes,records'
    # What Dynatrace recorded as trace ingest per bucket and licensing type,
    # and whether any of it is billed: a span's cost is a share of billed
    # trace ingest, and there is none to share when no event bills a byte.
    dql deep_span_trace_billing "fetch dt.system.events, from: now()-${BILLING_DAYS}d, scanLimitGBytes: ${SCAN_LIMIT_GIB} | filter event.kind == \"BILLING_USAGE_EVENT\" and event.type == \"Traces - Ingest & Process\" | dedup event.id | summarize {events = count(), ingested_bytes = sum(toLong(ingested_bytes)), ingested_spans = sum(toLong(ingested_spans)), billed_bytes = sum(toLong(billed_bytes)), with_billed_bytes = countIf(isNotNull(billed_bytes))}, by: {usage.bucket, licensing_type} | sort usage.bucket asc, licensing_type asc | limit ${SUMMARY_LIMIT}" "$SUMMARY_LIMIT"
    echo "BILLED DQL ($APPS): fetch spans over the last ${SPAN_DAYS} days of ${SPAN_BUCKET}, ${SCAN_LIMIT_GIB} GiB scan limit each"
    # The query text is DeepSpanServicesQuery's (pkg/collect/dynatrace/deep.go):
    # a test compares the two.
    dql deep_span_services "fetch spans, from: now()-${SPAN_DAYS}d, scanLimitGBytes: ${SCAN_LIMIT_GIB} | filter dt.system.bucket == \"${SPAN_BUCKET}\" | summarize {spans = count(), sized = countIf(isNotNull(dt.ingest.size)), ingest_bytes = sum(dt.ingest.size)}, by: {dt.service.name, service.name, dt.smartscape.service} | limit ${SUMMARY_LIMIT}" "$SUMMARY_LIMIT"
    dql deep_span_services_sampled "fetch spans, from: now()-${SPAN_DAYS}d, samplingRatio: 10, scanLimitGBytes: ${SCAN_LIMIT_GIB} | filter dt.system.bucket == \"${SPAN_BUCKET}\" | summarize {spans = count(), sized = countIf(isNotNull(dt.ingest.size)), ingest_bytes = sum(dt.ingest.size)}, by: {dt.service.name, service.name, dt.smartscape.service} | limit ${SUMMARY_LIMIT}" "$SUMMARY_LIMIT"
  else
    echo "BILLED DQL: skipped, DT_PLATFORM_TOKEN is not set"
  fi
fi

if want account; then
  if have DT_ACCOUNT_UUID && have DT_OAUTH_CLIENT_ID && have DT_OAUTH_CLIENT_SECRET; then
    echo "account API ($ACCOUNT_API)"
    # The token answer is read into a variable and never written to disk.
    ACCOUNT_TOKEN="$(curl -sS --max-redirs 0 -X POST "$SSO" \
      --data-urlencode 'grant_type=client_credentials' \
      --data-urlencode "client_id=${DT_OAUTH_CLIENT_ID}" \
      --data-urlencode "client_secret=${DT_OAUTH_CLIENT_SECRET}" \
      --data-urlencode 'scope=account-uac-read account-env-read' \
      --data-urlencode "resource=urn:dtaccount:${DT_ACCOUNT_UUID}" | jq -r '.access_token // empty' || true)"
    if [ -n "$ACCOUNT_TOKEN" ]; then
      get account account/subscriptions.json "$ACCOUNT_API/sub/v2/accounts/${DT_ACCOUNT_UUID}/subscriptions"
      get account account/rate_cards.json "$ACCOUNT_API/sub/v1/accounts/${DT_ACCOUNT_UUID}/rate-cards"
      sub="$(jq -r '.data[0].uuid // empty' "$OUT/account/subscriptions.json" 2>/dev/null || true)"
      if [ -n "$sub" ]; then
        get account account/subscription.json "$ACCOUNT_API/sub/v2/accounts/${DT_ACCOUNT_UUID}/subscriptions/${sub}"
        from="$(date -u -v-30d +%Y-%m-%dT00:00:00Z 2>/dev/null || date -u -d '30 days ago' +%Y-%m-%dT00:00:00Z)"
        to="$(date -u +%Y-%m-%dT%H:00:00Z)"
        get account account/environments_cost.json "$ACCOUNT_API/sub/v3/accounts/${DT_ACCOUNT_UUID}/subscriptions/${sub}/environments/cost" -G \
          --data-urlencode "startTime=$from" --data-urlencode "endTime=$to"
        get account account/environments_usage.json "$ACCOUNT_API/sub/v3/accounts/${DT_ACCOUNT_UUID}/subscriptions/${sub}/environments/usage" -G \
          --data-urlencode "startTime=$from" --data-urlencode "endTime=$to"
        get account account/cost.json "$ACCOUNT_API/sub/v2/accounts/${DT_ACCOUNT_UUID}/subscriptions/${sub}/cost"
        get account account/usage.json "$ACCOUNT_API/sub/v2/accounts/${DT_ACCOUNT_UUID}/subscriptions/${sub}/usage"
      fi
    else
      echo "  no access token: check the OAuth client and its scopes"; FAILED=$((FAILED+1))
    fi
  else
    echo "account API: skipped, DT_ACCOUNT_UUID or the OAuth client is not set"
  fi
fi

echo
echo "index: $INDEX"
awk -F'\t' 'NR > 1 { n[$2]++ } END { for (s in n) printf "  HTTP %s: %d\n", s, n[s] }' "$INDEX" | sort
if [ "$FAILED" -gt 0 ]; then echo "$FAILED request(s) got no answer"; exit 1; fi
echo "next: go run ./internal/dtfixture/cmd/dtscrub -in $OUT -out testdata/dynatrace"
