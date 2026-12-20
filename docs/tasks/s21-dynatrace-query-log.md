# S21: Dynatrace query log and the DQL extractor

**Status:** In progress: item 1 written. Items 2 and 3 are written as a read (`QueryLog`, `ObservedReads`): queries are grouped by text and sender class (own, system, app, API), tvt's own are dropped, and the fixture ground truth resolves in the package tests. Open: normalizing query text, naming the app class (dashboard, notebook, workflow) once a fixture shows those app IDs, sweep detection, window coverage for `min_coverage`, and writing reads to `tvt.db`. App queries are now classed before system ones, and the Dashboards app's `client.source` gives the dashboard a query came from (`DashboardView`), so a dashboard's last view is known (fixture of Dec 20).

**Done when:** the fixture query log produces the expected reads, tvt's own queries are absent, and a deliberately unparseable query protects its tables.

## Before you start

Read `docs/tasks/README.md` and `docs/architecture.md` first. The Dynatrace source is read-only and report only in these sprints: no `propose`, `check` or `confirm` work. The invariants in S18's "Rules for every Dynatrace sprint" apply to each item.

## Must have (in this order)

1. **DQL extractor.** `pkg/parse/dql`: a reference extractor, not an evaluator. `timeseries` and `metrics` (keys, `by:` dimensions, filter fields), `fetch` with bucket and field filters, `load`, pipes and subqueries. An unknown command makes the query an assumed reader of what it names.
2. **Query execution events become observed reads,** grouped by normalized query text, tagged with the client class (dashboard, notebook, workflow, API, other), with first and last seen. Sweeps are detected as in the existing scorer.
3. **Exclude tvt's own reads.** Coverage for the query log is computed for the window, so `min_coverage` works as it does for Grafana.
