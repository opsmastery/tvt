# S23: Dynatrace report, why and usage export

**Status:** In progress: `tvt usage --source dynatrace` writes each dashboard's last view from the query log (`dynatrace:query-log-view`). Unviewed dashboards, detectors, SLOs and notebooks get no row. `opsmk prune` reads the rows for a snapshot from `opsmk extract --source dynatrace` (migration-kit, after `v0.1.0-rc.3`). Item 1 is written: the report (version 12) has billed usage, attributed against billed and the footprint; the scan prints the footprint line (requests per API, writes, bytes scanned and their cost at most, the per-query cap, sources skipped; schema 36); and the gaps on `dynatrace readers` name workflows, classic metric events, classic reads, private documents and unreadable documents, lowering the confidence of every candidate. Item 2: `tvt why` works on Dynatrace signals and says what a cost rests on. Scan, report and why ran end to end on the trial tenant on Dec 20 (22 requests, 0 writes, 0 bytes scanned). Item 5 is written: the state `dynatrace` in `TestBenchmark` (`make bench`) scans the scrubbed fixtures and scores them against tvt-lab's `dynatrace/ground-truth.yaml`, vendored in `testdata/bench/dynatrace`. Baseline: evidence 13 of 13, precision 1.0, recall 0.6667 (2 of 3). The miss is `tvt.seed.classic_only.queue_depth`: ground truth calls it a drop on a platform-only tenant, and tvt holds it as dormant because its name says queue depth, so it asks the owner instead. The ground truth's `logs` section is not scored until S24 makes log signals. Item 3 is closed by decision (Dec 24, 2026): `tvt usage --source dynatrace` writes `dashboard` rows only. No recorded source says when an SLO or a detector was last used (the query log shows their evaluations, and an evaluation is not a use), and ADR 0014 lets no row have an empty `last_used`. So a detector or an SLO gets no row, and `opsmk prune` never retires an asset without a row. Item 4's `docs/dynatrace.md` is written. There is no scan budget flag: deep scans are not built, so the budget shown is the cap on each query.

**Done when:** the report runs end to end on a trial tenant, and the benchmark baseline is recorded.

## Before you start

Read `docs/tasks/README.md` and `docs/architecture.md` first. The Dynatrace source is read-only and report only in these sprints: no `propose`, `check` or `confirm` work. The invariants in S18's "Rules for every Dynatrace sprint" apply to each item.

## Must have (in this order)

1. **Report sections** for Dynatrace findings, the gaps list, and the footprint line: requests per API, GiB scanned by tvt, its cost at the card, the budget, sources skipped.
2. **`tvt why`** for Dynatrace signals.
3. **`tvt usage --source dynatrace`:** the `kind,id,last_used,source` CSV, with ADR 0014's rule that `last_used` is an upper bound and is never empty. Kinds: `dashboard`. `metric_event` and `slo` were planned and are not written, by decision: see the status above.
4. **Docs:** `docs/dynatrace.md`, and updates to `docs/scan.md`, `docs/usage.md`, `docs/init.md`, the README, CLI `-h` and the changelog.
5. **Benchmark:** a Dynatrace state in `testdata/bench` with ground truth, wired into `make bench`.
