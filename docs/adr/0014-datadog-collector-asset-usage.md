# 0014. A Datadog collector, starting with when each monitor, dashboard and SLO was last used

Date: 2026-12-10 · Status: proposed

## Context

The roadmap puts Datadog first among new backends (custom metrics, indexed logs, indexed spans). Before tvt can say a Datadog metric is unread, it has to know Datadog's readers (monitors, dashboards, SLOs) and whether anyone uses them. The Observability Migration Kit (`opsmk prune`) needs that second part now: a CSV of each Datadog asset's last use, so unused assets are retired instead of migrated. Its format is `kind,id,last_used,source`, kinds `monitor`, `dashboard` and `slo`, ids as Datadog gives them. An asset with no row is never retired; an empty `last_used` means "no use seen", compared against opsmk's own idle period.

What a read-only key can see, checked on a lab account on Dec 10, 2026:

- **Monitors** (`monitors_read`): `GET /api/v1/monitor` gives each monitor's `overall_state` and `overall_state_modified`, the time of its last state change.
- **Monitor alerts** (`events_read`): `GET /api/v2/events?filter[query]=source:alert` returns one event per transition, with the monitor id and `monitor.transition.destination_state` (`Alert`, `Warn`, `OK`, `No Data`). How long events are kept depends on the plan.
- **Dashboard and SLO views**: only in Audit Trail (`audit_logs_read`, and Audit Trail enabled on the account, a paid add-on). The lab key got HTTP 403, so the shape of view events is not checked yet.
- **Dashboards** list `modified_at`, which is an edit, not a use.

## Decision

1. **A collector package, `pkg/collect/datadog`.** It reads monitors, dashboards and SLOs with GETs only, from the documented v1 and v2 APIs. Keys come from `DD_API_KEY` and `DD_APP_KEY` and go only in request headers; they are never logged or put in errors. `DD_SITE` must be a Datadog domain (`datadoghq.com`, `datadoghq.eu`, `ddog-gov.com` or a subdomain), and the client follows no redirects, because Go forwards custom headers like `DD-API-KEY` to the redirect target.
2. **`last_used` is the latest time the asset could have been used, never empty.** It is either a time tvt saw a use, or an upper bound from the evidence. So a longer idle period in opsmk than tvt's window can only keep an asset, never retire one wrongly. A missed use is a bug, as everywhere in tvt.
3. **A monitor is used when it alerts (Alert or Warn).** Rules, in order:
   - alerting now: `last_used` is the scan time (`source: alerting-now`);
   - an event in the event window that moved into or out of Alert or Warn: the latest one's time (`alert-event`); the monitor was alerting up to then;
   - otherwise the time of the last state change, or creation (`state-unchanged` when it is older than the event window, `no-alert-event` when inside it). A monitor not alerting now cannot have been alerting after its last change, so this is an upper bound either way.
   The event window is the shorter of `--window` and `--event-retention` (default 15 days, so a plan that keeps events longer only needs the flag raised). A monitor that never fires may still guard a rare failure: opsmk lists retirements for an owner's sign-off, it never deletes.
4. **An SLO is used when one of its SLO alerts fired** (an `slo alert` monitor whose query names the SLO id), at that alert's time (`slo-alert`). An SLO whose alerts did not fire gets no row: views are not readable yet, so silence is not evidence.
5. **Dashboards get no rows until Audit Trail is read.** Every dashboard and every SLO without a row is listed as a gap with the reason, in the command's output.
6. **A command, `tvt usage`,** reads Datadog and writes the CSV (`--out`, default `vendor-usage.csv`) and a summary of rows and gaps. It writes no `tvt.db`: the usage graph has no Datadog signals yet.

## Alternatives considered

- **Building the export in opsmk.** Rejected: tvt is where usage evidence lives, and the roadmap's Datadog backend needs the same reader.
- **An empty `last_used` for unused assets.** Rejected: opsmk compares it with its own idle period, which may be longer than the window tvt looked at.
- **Guessing Audit Trail's view events now.** Rejected until a key with `audit_logs_read` shows their shape.

## Consequences

- opsmk can retire monitors from tvt's evidence today. Dashboards and SLOs need Audit Trail, the next step.
- The next steps, in order: Audit Trail views for dashboards and SLOs; then Datadog metrics as signals in the usage graph, with these assets as their readers.
