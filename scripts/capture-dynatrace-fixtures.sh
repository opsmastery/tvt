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
# Cost: three DQL queries read dt.system.events and one lists metric series,
# with a 1 GiB scan limit and a 1,000 record limit each. Whether Dynatrace bills them is one of the
# things this capture measures (see the scannedBytes it prints).
#
#   DT_ENVIRONMENT           environment ID, the abc12345 in abc12345.apps.dynatrace.com
#   DT_PLATFORM_TOKEN        platform token (read scopes from the spec's tier A)
#   DT_API_TOKEN             classic access token (tier B)
#   DT_ACCOUNT_UUID, DT_OAUTH_CLIENT_ID, DT_OAUTH_CLIENT_SECRET   optional (tier C)
#   SECTIONS                 default "classic platform query account"
#   OUT                      default testdata/dynatrace/raw
#
#   scripts/capture-dynatrace-fixtures.sh check     print the plan, send nothing
#   scripts/capture-dynatrace-fixtures.sh           capture
set -euo pipefail

MODE="${1:-capture}"
SECTIONS="${SECTIONS:-classic platform query account}"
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
  echo "DQL queries:  4, each limited to ${SCAN_LIMIT_GIB} GiB scanned and ${RECORD_LIMIT} records"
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
builtin:host.monitoring.mode builtin:host.monitoring"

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
  else
    echo "platform API: skipped, DT_PLATFORM_TOKEN is not set"
  fi
fi

# dql <name> <query>: execute, poll until done, save every answer.
dql() {
  local name="$1" query="$2" status token state i
  jq -n --arg q "$query" --argjson gib "$SCAN_LIMIT_GIB" --argjson n "$RECORD_LIMIT" \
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
    dql billing_usage_events "fetch dt.system.events, scanLimitGBytes:${SCAN_LIMIT_GIB} | filter event.kind == \"BILLING_USAGE_EVENT\" | sort timestamp desc | limit ${RECORD_LIMIT}"
  else
    echo "DQL: skipped, DT_PLATFORM_TOKEN is not set"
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
