# 0014. A Datadog collector, starting with when each monitor, dashboard and SLO was last used

Date: 2026-12-10 · Status: accepted (Dec 10, with #225; amended Dec 10 for Audit Trail views)

## Context

The roadmap puts Datadog first among new backends (custom metrics, indexed logs, indexed spans). Before tvt can say a Datadog metric is unread, it has to know Datadog's readers (monitors, dashboards, SLOs) and whether anyone uses them. The Observability Migration Kit (`opsmk prune`) needs that second part now: a CSV of each Datadog asset's last use, so unused assets are retired instead of migrated. Its format is `kind,id,last_used,source`, kinds `monitor`, `dashboard` and `slo`, ids as Datadog gives them. An asset with no row is never retired; an empty `last_used` means "no use seen", compared against opsmk's own idle period.

What a read-only key can see, checked on a lab account on Dec 10, 2026:

- **Monitors** (`monitors_read`): `GET /api/v1/monitor` gives each monitor's `overall_state` and `overall_state_modified`, the time of its last state change.
- **Monitor alerts** (`events_read`): `GET /api/v2/events?filter[query]=source:alert` returns one event per transition, with the monitor id and the source and destination states. How long events are kept depends on the plan, and an event can arrive late or lack its source state.
- **Dashboard and SLO views** (`audit_logs_read`, with Audit Trail enabled on the account, a paid add-on): opening a dashboard or an SLO in a browser makes the page `GET /api/v1/dashboard/<id>` or `GET /api/v1/slo/<id>` (and `/history`), and Audit Trail records that request with `auth_method: SESSION`. Checked on the lab account on Dec 10 with three dashboards and three SLOs opened by hand: every one matched, and nothing else did. The SLO page's own URL keeps the id in its query string, so page views are not used. The dashboard list page also re-fetches recently opened dashboards.
- **Dashboards** list `modified_at`, which is an edit, not a use.

## Decision

1. **A collector package, `pkg/collect/datadog`.** It reads monitors, dashboards and SLOs with GETs only, from the documented v1 and v2 APIs. Keys come from `DD_API_KEY` and `DD_APP_KEY` and go only in request headers; they are never logged or put in errors. `DD_SITE` must be a Datadog domain (`datadoghq.com`, `datadoghq.eu`, `ddog-gov.com` or a subdomain), and the client follows no redirects, because Go forwards custom headers like `DD-API-KEY` to the redirect target.
2. **`last_used` is the latest time the asset could have been used, never empty.** It is either a time tvt saw a use, or an upper bound from the evidence. So whatever idle period opsmk uses, a row can only keep an asset, never retire one wrongly. A missed use is a bug, as everywhere in tvt.
3. **A monitor is used when it alerts (Alert or Warn).** A monitor alerting now has `last_used` = the time of the run (`source: alerting-now`); the state is read live, so there is no reference-time flag. Any other monitor cannot have alerted after its last state change, so `last_used` is that change (`last-state-change`). A monitor without that time is a gap: its creation time is no bound, since nothing proves it never changed state. This is an upper bound however the state was reached. Alert events are not used: they can only move `last_used` earlier, and an event that is late, missing or without its source state would move it too far, past an alert that really happened. The cost is precision: a monitor quiet for months that went from OK to No Data yesterday is kept. A monitor that never fires may still guard a rare failure: opsmk lists retirements for an owner's sign-off, it never deletes.
4. **An SLO alerting now is used now** (an `slo alert` monitor alerting, whose query names the SLO id: `slo-alerting-now`). An SLO alert that fired earlier is not evidence: it is a lower bound on the SLO's use.
5. **Dashboards and SLOs from Audit Trail views.** A view is a request matching `@evt.name:Request @auth_method:SESSION @http.method:GET` on `/api/v1/dashboard/*` or `/api/v1/slo/*` whose path segment is a real asset id (list and search paths match no asset). tvt's own reads use API keys and never match. `last_used` is the latest view (`audit-view`), or, with none, the start of complete history (`audit-no-view`): it was not viewed since, so its last use is no later. An asset created after that start is bounded by its creation instead. An SLO shown on a dashboard (an `slo` widget naming it, groups included, or any `slo_list` or powerpack widget) is at least as used as that dashboard (`dashboard-widget`): people may watch an SLO only there. If any dashboard's widgets cannot be read, SLOs (other than one alerting now) are gaps, since one watched only there could look unused. Complete history starts at the later of the oldest event Datadog keeps and the last time Audit Trail was switched on (`audit_trail_state`), since a stretch with Audit Trail off would hide views. If the last switch turned it off, or Audit Trail cannot be read for any reason (a 429 or a 5xx included), dashboards and SLOs are gaps and monitor rows are still written. The list page's re-fetches of recent dashboards count as views: that only makes `last_used` later, never earlier. Views through shared or public links, embeds and API keys are not in Audit Trail; the summary says so, and an owner signs off every retirement. Without `audit_logs_read`, or with no events yet, every dashboard and SLO (other than one alerting now) is a gap with the reason.
6. **A command, `tvt usage`,** reads Datadog and writes the CSV (`--out`, default `vendor-usage.csv`) and a summary of rows and gaps. It writes no `tvt.db`: the usage graph has no Datadog signals yet.

## Alternatives considered

- **Tightening monitors with alert events.** Tried and dropped in review: the latest alert event is only a safe bound when every event arrived and carries its source state, which the API does not promise.
- **Building the export in opsmk.** Rejected: tvt is where usage evidence lives, and the roadmap's Datadog backend needs the same reader.
- **An empty `last_used` for unused assets.** Rejected: opsmk compares it with its own idle period, which may be longer than the window tvt looked at.
- **Guessing Audit Trail's view events before seeing them.** Rejected: the shape was read from a lab account first (decision 5).
- **Page view events** (`User Session`, `page_view`). Rejected: an SLO's page path is `/slo/manage` for every SLO, with the id only in the query string, which is not recorded.

## Consequences

- opsmk can retire monitors, dashboards and SLOs from tvt's evidence. Dashboards and SLOs need a key with `audit_logs_read` and as much Audit Trail history as the idle period: until then the start of history is recent, and nothing is retired.
- The next step: Datadog metrics as signals in the usage graph, with these assets as their readers.
