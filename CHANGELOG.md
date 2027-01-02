# Changelog

Notable changes to tvt. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and tvt uses [semantic versioning](https://semver.org/). Each release's notes on the [releases page](https://github.com/opsmastery/tvt/releases) say more, including what to do after upgrading.

## [Unreleased]

### Changed

- `scripts/gated-nightly.sh`: a run whose `git pull` fails is now a FAIL, even when the tests pass on the checked-out commit. Before, it printed one line and could report PASS on a stale clone night after night.

### Fixed

- A Dynatrace scan of a tenant with a Full-Stack host no longer prices every built-in `dt.*` metric as if it were billed. The host's metric data points are on the bill under no metric key, and counting them with the rest kept the custom keys from matching it, so the cost and savings of built-in metrics were far too high. Those points now have a `reconcile` line of their own, and built-in keys are not priced when the custom keys match the bill without them (S26-2).

## [0.2.0-rc3] - 2026-12-29

A release candidate. Changes since `v0.2.0-rc2`.

### Added

- A sample scan in every release archive, `sample/tvt.db`, so the first report needs no backend, no token and no network: `tvt report --db sample/tvt.db` and `tvt why --db sample/tvt.db shop_cart_operations_total`. The release builds it from the recorded tvt-lab answers at a fixed scan time, and a test runs the documented commands on it and fails if the file names the machine that built it or differs between two builds. No command or flag changed. `tvt -h` shows the command, and `tvt report` and `tvt why` name the sample when the database is missing ([install.md](docs/install.md), S29-1).
- A contract test for the usage CSV that `opsmk prune` reads. `testdata/contract/usage/` holds one golden file per vendor, written by `tvt usage` itself at a fixed clock, and a test fails when the command's output differs from it by a byte. The Observability Migration Kit keeps a copy of each file and runs its reader on it. The CSV format is unchanged (S28-1).
- `tvt scan --source dynatrace --deep` also reads span volume per service: one billed query per spans bucket that holds records, after the logs buckets and under the same `--scan-budget-gib`. It returns the count of spans and the sum of their ingest sizes (`dt.ingest.size`) per service, never a span, an attribute value or a trace ID. A service is named by `dt.service.name`, else `service.name`, and spans with no service are a row of their own. A service's spans are priced only from the bucket's billed trace ingest: where the billing events bill none, the rows show volume and no cost and the report says why. The budget is shared and the logs come first: the logs buckets split it exactly as before, and the spans buckets split what the logs reads left over, so the queries over the logs do not change on a tenant with spans. A spans bucket the budget does not reach is a named gap. The token needs `storage:spans:read` when a spans bucket holds records. `backend_usage.deep_scan` gains the optional `span_services`, `span_queries` and `span_scanned_bytes`, with no report version or schema change (S25-2).
- `dql.ParseTree` and `dtselector.ParseTree`: the Dynatrace parsers export a syntax tree for other Go tools, with a source span on every node and an `opaque` node for anything they do not understand. `Parse` is unchanged. The JSON form is `tvt.syntaxtree/v1`, and `pkg/parse/syntaxtree` holds the golden file both sides test against ([syntax-tree.md](docs/syntax-tree.md), S27-1).
- `tvt scan --source dynatrace --deep --scan-budget-gib N`: an opt-in deep scan that sends billed queries over the logs, one per logs bucket, for volume and an estimated cost per `log.source`. The budget is required and held: each query is capped at what is left of it, a bucket too large for its share is sampled, and a bucket that can't be read under it is a named gap. A default scan still sends no billed query. `scan_budget_gib` in `tvt.yaml` sets the budget. The report's `backend_usage` gains `deep_scan` (S25-1).

### Changed

- The Dynatrace fixture scrubber (`pkg/dtfixture`) replaces IPv6 and MAC addresses as well, with ones from the documentation ranges. Its check now also fails on an IP or MAC address outside those ranges, an entity ID the scrubber did not number, and a host name under a host field that is not a fake (S26-1).

### Fixed

- A Dynatrace scan no longer fails on a tenant whose host billing metric names no host. One recorded tenant with a OneAgent host in Full-Stack mode answers that way. The scan now takes each Full-Stack host from the Full-Stack billing events, with one more query over `dt.system.events` that is sent only then. The host reader is tested against that tenant's recorded answers (S26-1).

## [0.2.0-rc2] - 2026-12-23

A release candidate. Changes since `v0.2.0-rc1`.

### Added

- A Dynatrace scan shows storage, hosts and query spend: what each Grail bucket holds and was billed, log records per service and status, billed host monitoring per host, and the billed queries by sender. A log bucket nothing read in the window is a question for its owner, with the levers that would lower its cost, what each leaves unchanged and what can't be undone. Setting snippets are checked against the schema your tenant serves. Nothing is recommended or applied. The report is version 13, the database schema 37 (#279).
- The report has Dynatrace sections, the scan's own footprint and named gaps (#274).
- A rule finding, `overlaps_specific_alert`: a wildcard alert that fires for targets a more specific alert on the same metric already covers, with the matcher to add to the wildcard (#275).
- `pkg/collect/dynatrace`: `Options.ClientContext` lets another Go tool that imports the read-only client send its own name in the `dt-client-context`, `X-Query-Tags` and `User-Agent` headers. The default is still `tvt` (#276).
- A Dynatrace overview page in the docs (#280).

### Changed

- `scan` hashes each label once when it reads per-label cardinality from Prometheus, so wide metrics scan faster: a 2,000,000-series test scan that reads 1,000,000 series went from about 10.9 s to 6.1 s. Results are unchanged (#281).
- The Dynatrace fixture scrubber is importable as `pkg/dtfixture` (it was `internal/dtfixture`), so another tool that keeps Dynatrace fixtures can run the same check. The `dtscrub` command has not moved (#278).

### Fixed

- The fixture scrubber no longer treats the Dynatrace user `system` as a person. It used to replace the word everywhere after seeing it, which turned `dt.system.events` into `dt.user-1.events` in later fixtures (#278).

## [0.2.0-rc1] - 2026-12-21

A release candidate. Changes since `v0.1.2`.

### Added

- `scan --thanos-query-log` reads Thanos Query Frontend's log, so reads that go through Thanos count. `--thanos` is where tvt sends its probe. Behind Thanos, a Prometheus signal is only as covered as the weaker of the two logs (#250).
- Dynatrace, early. `tvt init --source dynatrace` checks that a platform token can read each source. `tvt scan --source dynatrace` reads metric keys, their readers and the query log, and prices keys by data points ingested with a `dynatrace:` price card or the `dynatrace-dps` preset. `tvt usage --source dynatrace` writes when each dashboard was last opened. It reads no logs or spans and proposes no change yet (#254 to #268).
- `tvt pricecard import --source dynatrace` writes a price card from your negotiated Dynatrace rate card, read from the Account Management API (#270).
- A Dynatrace scan reads the billing usage events and prints what was billed per capability (#271). With a price card, it then compares its own estimate with that bill. A difference past `reconcile_tolerance` in `tvt.yaml` (default 0.05) is shown as unattributed, never spread over the signals. When the bill holds only the custom keys, built-in `dt.*` keys cost nothing and say why (#272).
- The report's rules table shows each alert's worst-case time to page and the parts that add up to it. A part tvt couldn't measure is named as unknown and the delay reads "at least", where the JSON used to count it as zero (#273).

### Changed

- An unread authorization-outcome counter (login, auth, permission denied and the like) or queue-age gauge is dormant, a question for its owner, not a drop candidate (#247).

### Fixed

- Query text over 1 MiB is treated as a query that doesn't parse, which keeps the conservative reading. This clears code scanning alert 4 (#248).

## [0.1.2] - 2026-12-15

Rescan after upgrading: v0.1.1 could recommend drops it had too little evidence for (#245).

### Changed

- A drop, label removal or stream reroute is held until each log that could show a read covers 90% of the window. Set `min_coverage` in `tvt.yaml` to change it (#242).
- Recording-rule outputs are never proposed as drops. A rule whose output nothing reads is listed under `rules` with the fix "remove the rule" (#243).
- Rows that tie on savings rank by active series, not by name (#244).

### Fixed

- A panel selecting only by a template variable, on a dashboard nobody viewed, no longer clears dormant protection from error and latency metrics (#241).
- Label-only selectors in dashboard variables and annotations are resolved through the backend. The scan counts the selectors it can't resolve (#244).
- A claim says when a reader is only a guess, and gives active series, not a saving of 0.00, when there is no price card (#244).

## [0.1.1] - 2026-12-15

Rescan after upgrading: several fixes change which signals are marked unread (#228). The store moves from schema 31 to 33 on first open.

### Added

- `scan --skip-probe` reads query logs rebuilt from an archive such as Loki. Their coverage ends at the file's last entry (#236).
- `scan --agent-telemetry` counts the queries AI agents' tool calls ran as agent reads (#230).
- `tvt usage` writes when each Datadog monitor, dashboard and SLO was last used, for `opsmk prune` (ADR 0014, #225, #226).
- Each scan records the tvt version that wrote it. `report`, `why` and `propose` note a scan from an older version (#237).

### Changed

- Readers on datasource types tvt doesn't parse get one header gap per type, which can be acknowledged by type (#238).
- A large query log is parsed once, and rules are priced from an index (#235).

### Fixed

- Grafana 12 dashboard views are counted from the router log. v0.1.0 read them as 0 (#229).
- If dashboards exist but no browser view was read, candidates a dashboard reads are held as `views` (#233).
- `ALERTS`, `ALERTS_FOR_STATE`, and rule outputs tvt didn't scan are never proposed as drops (#232).
- Templated runbook links such as `/d/sre-svc-{{ $labels.service }}` protect every dashboard whose uid matches (#239).

### Security

- Go 1.27.5 and golang.org/x/net v0.64.0 clear a govulncheck finding (#234).

## [0.1.0] - 2026-12-07

The first release: `init`, `scan`, `report`, `why`, `propose`, `check` and `confirm`. It reads Prometheus, Mimir, Loki and Grafana (OSS and Grafana Cloud), and writes changes for Prometheus, Alloy, the OpenTelemetry Collector and Fluent Bit. Schema version 31.

[Unreleased]: https://github.com/opsmastery/tvt/compare/v0.2.0-rc3...HEAD
[0.2.0-rc3]: https://github.com/opsmastery/tvt/compare/v0.2.0-rc2...v0.2.0-rc3
[0.2.0-rc2]: https://github.com/opsmastery/tvt/compare/v0.2.0-rc1...v0.2.0-rc2
[0.2.0-rc1]: https://github.com/opsmastery/tvt/compare/v0.1.2...v0.2.0-rc1
[0.1.2]: https://github.com/opsmastery/tvt/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/opsmastery/tvt/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/opsmastery/tvt/releases/tag/v0.1.0
