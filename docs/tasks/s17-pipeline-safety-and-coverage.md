# S17: Pipeline safety and coverage

**Status:** Planned.

**Done when:** every seeded pipeline config change is reported with the right records in and out and the right broken readers, every seeded uninstrumented service is found, and `tvt export` round-trips the lab usage graph.

## Before you start

Gaps found in the November 2026 OpenTelemetry landscape review: tools already manage Collector fleets and score instrumentation, but nothing tells you what a pipeline change will do to your telemetry before it merges, or which services in your catalog send nothing at all. Everything here stays read-only against backends and report only, like the rest of tvt. Read `docs/tasks/README.md`, `docs/architecture.md` and `docs/check.md` first.

- S8 (`check`) and its OTTL reading (ADR 0012).
- The roadmap's `tvt propose --dry-run` item: this sprint generalizes it from tvt's own processors to any pipeline change.
- tvt-lab's S17 seeds (`lab-backlog.md`).

## Must have (in this order)

1. **`tvt check --replay` for any pipeline PR, not only tvt's.** Run a recorded telemetry sample through the pipeline config on the base branch and on the PR branch (OTel Collector and Alloy first, then Fluent Bit), and diff the output per signal: records in and out, metrics, labels and attributes added, renamed or removed, spans or log lines dropped, and the monthly cost change on the price card. Map every removed or renamed field to its readers in the usage graph and fail the check when a hard keep or viewed dashboard would break, with the reader named in the output. A config the pinned Collector version can't load fails with its own error before any replay.
2. **Sample recording for replay.** `tvt sample` captures a bounded, representative sample per pipeline (by service and signal, with errors and rare record shapes kept), redacts values matching the PII patterns in `tvt.yaml` before writing to disk, and stores it next to the protection manifest. The sample's age is shown on every replay; a sample older than the evidence window is a warning.
3. **Instrumentation coverage map.** Compare the services that should exist (Backstage `catalog-info.yaml`, Kubernetes workloads, an ownership map or a CMDB export) against the services sending each signal. Report: services sending nothing, services with metrics but no traces or no logs, traces that break at a service boundary (a client span with no matching server span), and `service.name` values that match nothing in the catalog. Each row names the owner and the signal that's missing. Report only.
4. **`tvt export`: the usage graph as a documented, versioned file.** Signals, readers (dashboards, rules, SLOs, queries, runbooks), owners, last read and cost, as JSON with a published schema and a version field, so other tools can use tvt's evidence without importing its code: for example, a migration tool retiring dashboards nobody views instead of translating them, or an alert analyzer seeing which signals each rule depends on. The export never includes query text from query logs unless `--include-queries` is set.

## Should have

5. **Instrumentation Score results where tvt already has the data.** Evaluate the open Instrumentation Score rules that tvt's scan can answer (missing `service.name`, high-cardinality span names, missing severity), report them per service beside the coverage map, and link to the rule definitions. Don't reimplement rules tvt can't evaluate from its own data.
6. **Replay in CI comments.** On a pipeline PR, `tvt check --replay` posts a short summary as a PR comment: records in and out, cost change, readers affected, and a link to the full report.
7. **`tvt check` on instrumentation PRs.** Pulled forward from the governance phase (second half of 2027). On an application PR, find new or changed telemetry in the diff: metric and span names, attributes, log fields, and spanmetrics dimensions in Collector config. Estimate the series each change would add from the attribute's observed value counts in the usage graph (or a declared bound when the attribute is new), price it on the price card, and post the estimate as a PR comment. Warn, never fail: this item reports cost, it doesn't enforce budgets. If the repo has a Weaver semantic-convention registry, diff the registry instead of the code. Record the estimate so the ledger can show cost avoided when the PR is changed before merge.
