# 0014. A Datadog collector, starting with when each monitor, dashboard and SLO was last used

Date: 2026-12-10 · Status: proposed

## Context

The roadmap puts Datadog first among new backends (custom metrics, indexed logs, indexed spans). Before tvt can say a Datadog metric is unread, it has to know Datadog's readers (monitors, dashboards, SLOs) and whether anyone uses them. The Observability Migration Kit (`opsmk prune`) needs that second part now: a CSV of each Datadog asset's last use, so unused assets are retired instead of migrated. Its format is `kind,id,last_used,source`, kinds `monitor`, `dashboard` and `slo`, ids as Datadog gives them. An asset with no row is never retired; an empty `last_used` means "no use seen", compared against opsmk's own idle period.

What a read-only key can see, checked on a lab account on Dec 10, 2026:

- **Monitors** (`monitors_read`): `GET /api/v1/monitor` gives each monitor's `overall_state` and `overall_state_modified`, the time of its last state change.
- **Monitor alerts** (`events_read`): `GET /api/v2/events?filter[query]=source:alert` returns one event per transition, with the monitor id and the source and destination states. How long events are kept depends on the plan, and an event can arrive late or lack its source state.
- **Dashboard and SLO views**: only in Audit Trail (`audit_logs_read`, and Audit Trail enabled on the account, a paid add-on). The lab key got HTTP 403, so the shape of view events is not checked yet.
- **Dashboards** list `modified_at`, which is an edit, not a use.

## Decision

1. **A collector package, `pkg/collect/datadog`.** It reads monitors, dashboards and SLOs with GETs only, from the documented v1 and v2 APIs. Keys come from `DD_API_KEY` and `DD_APP_KEY` and go only in request headers; they are never logged or put in errors. `DD_SITE` must be a Datadog domain (`datadoghq.com`, `datadoghq.eu`, `ddog-gov.com` or a subdomain), and the client follows no redirects, because Go forwards custom headers like `DD-API-KEY` to the redirect target.
2. **`last_used` is the latest time the asset could have been used, never empty.** It is either a time tvt saw a use, or an upper bound from the evidence. So whatever idle period opsmk uses, a row can only keep an asset, never retire one wrongly. A missed use is a bug, as everywhere in tvt.
3. **A monitor is used when it alerts (Alert or Warn).** A monitor alerting now has `last_used` = the time of the run (`source: alerting-now`); the state is read live, so there is no reference-time flag. Any other monitor cannot have alerted after its last state change, so `last_used` is that change (`last-state-change`). A monitor without that time is a gap: its creation time is no bound, since nothing proves it never changed state. This is an upper bound however the state was reached. Alert events are not used: they can only move `last_used` earlier, and an event that is late, missing or without its source state would move it too far, past an alert that really happened. The cost is precision: a monitor quiet for months that went from OK to No Data yesterday is kept. A monitor that never fires may still guard a rare failure: opsmk lists retirements for an owner's sign-off, it never deletes.
4. **An SLO is used now when one of its SLO alerts is alerting now** (an `slo alert` monitor whose query names the SLO id: `slo-alerting-now`). An SLO alert that fired earlier is not a row: it is a lower bound on the SLO's use, since people may view the SLO every day, and views are not readable yet.
5. **Dashboards get no rows until Audit Trail is read.** Every dashboard and every SLO without a row is listed as a gap with the reason, in the command's output.
6. **A command, `tvt usage`,** reads Datadog and writes the CSV (`--out`, default `vendor-usage.csv`) and a summary of rows and gaps. It writes no `tvt.db`: the usage graph has no Datadog signals yet.

## Alternatives considered

- **Tightening monitors with alert events.** Tried and dropped in review: the latest alert event is only a safe bound when every event arrived and carries its source state, which the API does not promise.
- **Building the export in opsmk.** Rejected: tvt is where usage evidence lives, and the roadmap's Datadog backend needs the same reader.
- **An empty `last_used` for unused assets.** Rejected: opsmk compares it with its own idle period, which may be longer than the window tvt looked at.
- **Guessing Audit Trail's view events now.** Rejected until a key with `audit_logs_read` shows their shape.

## Consequences

- opsmk can retire monitors from tvt's evidence today, with a read key that needs no `events_read`. Dashboards and SLOs need Audit Trail, the next step.
- The next steps, in order: Audit Trail views for dashboards and SLOs; then Datadog metrics as signals in the usage graph, with these assets as their readers.
