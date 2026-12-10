# tvt usage

`tvt usage` reads when each Datadog monitor, dashboard and SLO was last used, and writes it as a CSV that `opsmk prune` (the Observability Migration Kit) reads to retire unused assets instead of migrating them. It only reads, and writes no `tvt.db`. The design is [ADR 0014](adr/0014-datadog-collector-asset-usage.md).

```sh
export DD_API_KEY=... DD_APP_KEY=...        # DD_SITE for a site other than datadoghq.com
tvt usage --out vendor-usage.csv
opsmk prune -i snapshot.json --usage vendor-usage.csv
```

## Flags

| Flag | Default | What |
| --- | --- | --- |
| `--source` | `datadog` | The vendor to read |
| `--out` | `vendor-usage.csv` | The CSV to write; `-` for standard output (the summary then goes to standard error) |
| `--window` | `90` | How far back to look for use, in days |
| `--event-retention` | `15` | Days of events the account keeps. Alert history is trusted over the shorter of this and `--window`; raise it if your plan keeps events longer |
| `--now` | now | Reference time, RFC 3339 |
| `--gaps` | off | List every asset without evidence |

## Credentials

`DD_API_KEY` and `DD_APP_KEY`, from the environment. The application key needs `monitors_read`, `dashboards_read`, `slos_read` and `events_read`. `DD_SITE` must be a Datadog domain (`datadoghq.eu`, `us5.datadoghq.com`, `ddog-gov.com` and so on). tvt follows no redirect, so the keys only go to Datadog.

## The CSV

```
kind,id,last_used,source
monitor,349997321,2026-11-30T21:51:49Z,datadog:no-alert-event
slo,abc123,2026-12-05T00:00:00Z,datadog:slo-alert
```

`last_used` is the latest time the asset could have been used: a use tvt saw, or an upper bound from the evidence. It is never empty, so an idle period in opsmk longer than tvt's window can only keep an asset, never retire it wrongly.

| Source | Meaning | last_used |
| --- | --- | --- |
| `alerting-now` | The monitor is in Alert or Warn | The run time |
| `alert-event` | An event in the event window that moved into or out of Alert or Warn | The latest one's time: the monitor was alerting up to then |
| `state-unchanged` | No such event, and the state has not changed since before the event window | That last state change (or creation) |
| `no-alert-event` | No such event, and the state changed inside the event window | That last state change |
| `slo-alert` | An SLO alert naming the SLO fired | The alert's time |

## Gaps

An asset tvt has no evidence for gets no row, and `opsmk prune` never retires an asset without a row. Today that is every dashboard, and every SLO whose alerts did not fire: their views are in Datadog Audit Trail, which tvt does not read yet. The summary counts them; `--gaps` lists each with the reason.

A monitor that never fires may still guard a rare failure. opsmk lists retirements for an owner to sign off; nothing is deleted.
