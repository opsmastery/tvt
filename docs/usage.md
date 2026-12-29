# tvt usage

`tvt usage` reads when each Datadog monitor, dashboard and SLO was last used, and writes it as a CSV that `opsmk prune` (the Observability Migration Kit) reads to retire unused assets instead of migrating them. It only reads, and writes no `tvt.db`. The design is [ADR 0014](adr/0014-datadog-collector-asset-usage.md).

```sh
export DD_API_KEY=... DD_APP_KEY=...        # DD_SITE for a site other than datadoghq.com
tvt usage --out vendor-usage.csv
opsmk prune -i snapshot.json --usage vendor-usage.csv
```

For Dynatrace, see [Dynatrace](#dynatrace) below.

## Flags

| Flag | Default | What |
| --- | --- | --- |
| `--source` | `datadog` | The vendor to read: `datadog` or `dynatrace` |
| `--out` | `vendor-usage.csv` | The CSV to write; `-` for standard output (the summary then goes to standard error) |
| `--gaps` | off | List every asset without evidence |

## Credentials

`DD_API_KEY` and `DD_APP_KEY`, from the environment. The application key needs `monitors_read`, `dashboards_read` and `slos_read`, plus `audit_logs_read` for dashboard and SLO views (the account needs Audit Trail enabled). `DD_SITE` must be a Datadog domain (`datadoghq.eu`, `us5.datadoghq.com`, `ddog-gov.com` and so on). tvt follows no redirect, so the keys only go to Datadog.

## The CSV

```
kind,id,last_used,source
monitor,349997321,2026-11-30T21:51:49Z,datadog:last-state-change
slo,abc123,2026-12-10T12:00:00Z,datadog:slo-alerting-now
```

`last_used` is the latest time the asset could have been used, an upper bound. It is never empty, so an idle period in opsmk of any length can only keep an asset, never retire it wrongly.

| Source | Meaning | last_used |
| --- | --- | --- |
| `alerting-now` | The monitor is in Alert or Warn | The run time |
| `last-state-change` | The monitor is not alerting, so it cannot have alerted after its last state change | That change |
| `slo-alerting-now` | An SLO alert naming the SLO is alerting | The run time |
| `audit-view` | Someone opened the dashboard or SLO in a browser (Audit Trail) | The latest view |
| `audit-no-view` | Not opened in a browser since complete Audit Trail history starts | That start (the later of the oldest event kept and the last time Audit Trail was switched on), or the asset's creation if later |
| `dashboard-widget` | An SLO shown on a dashboard, by an SLO widget or an SLO list | The dashboard's `last_used` |

## Audit Trail

A view is the request the browser makes when someone opens a dashboard or an SLO, recorded by Audit Trail with the user's session. tvt's own reads use API keys and never count. Three things to know:

- Views through shared or public links, embeds and API keys are not recorded, so they do not count. An owner signs off every retirement in opsmk.
- The dashboard list page re-fetches recently opened dashboards, which count as views. That can only keep a dashboard.
- If Audit Trail is switched off now, or cannot be read, dashboards and SLOs are gaps; monitor rows are still written.
- History starts when Audit Trail was enabled. Until it covers opsmk's idle period, `audit-no-view` rows are recent and nothing is retired.

## Gaps

An asset tvt has no evidence for gets no row, and `opsmk prune` never retires an asset without a row. That is any monitor Datadog gives no last state change time for, and, when the key cannot read Audit Trail or it holds no events yet, every dashboard and every SLO without an SLO alert firing now. The summary counts them; `--gaps` lists each with the reason.

A monitor that never fires may still guard a rare failure. opsmk lists retirements for an owner to sign off; nothing is deleted.

## Dynatrace

```sh
export DT_ENVIRONMENT=abc12345 DT_PLATFORM_TOKEN=...   # as for tvt scan --source dynatrace
tvt usage --source dynatrace --out vendor-usage.csv
```

```
kind,id,last_used,source
dashboard,11111111-2222-4333-8444-555555555555,2026-12-20T03:46:09Z,dynatrace:query-log-view
```

One source so far:

| Source | Meaning | last_used |
| --- | --- | --- |
| `query-log-view` | Someone opened the dashboard: the Dashboards app ran its tiles' queries, and Dynatrace's query log names the dashboard on each | The latest such query in the last 30 days |

What gets no row, and so is never retired:

- A dashboard with no view in the query log. tvt does not yet write an upper bound for it, because it has not been shown that every way of opening a dashboard is logged.
- Anomaly detectors and SLOs. The log shows their evaluations, which are not use.
- Notebooks. Opening one runs no query, so the log shows no view.
- Ready-made dashboards and notebooks that ship with a Dynatrace app. They are not yours to retire.

`id` is the document ID. `opsmk prune` reads `dynatrace:` rows for a snapshot written by `opsmk extract --source dynatrace`, where the same document ID names the Dashboard. Both arrive in the migration-kit release after `v0.1.0-rc.3`. A usage file from another vendor than the snapshot's is refused.

## The CSV is a contract

`opsmk prune` reads this file, so its header, columns and value formats are held by a test on both sides.

- `testdata/contract/usage/datadog.csv` and `dynatrace.csv` are golden files, written by `tvt usage` itself at a fixed clock. `TestUsageContractDatadog` and `TestUsageContractDynatrace` fail when the command's output differs from them by a byte.
- The Observability Migration Kit keeps a copy of each file, with the tvt commit and SHA-256 it came from, and runs its `prune` reader on the copies.

To change the format on purpose: re-record with `go test ./cmd/tvt -run TestUsageContract -update-contract`, say so in the changelog, and refresh the copies in migration-kit in the same pass. [The folder's README](../testdata/contract/usage/README.md) says what each file is made from.
