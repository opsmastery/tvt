# S20: Dynatrace declared readers and the selector parser

**Status:** In progress: item 1 written. For a platform-only tenant (ADR 0015), anomaly detectors (item 2), platform SLOs (item 3) and Dashboard and Notebook documents (item 4) are read and resolved to metric references, and the fixture ground truth resolves in the package tests. Open: log metrics, log events and pipeline rules (item 2), the classic tier (metric events, classic SLOs, classic dashboards), item 5, and turning readers into consumers in `tvt.db`.

**Done when:** every seeded dependency in the fixture ground truth resolves and none of its signals is a candidate.

## Before you start

Read `docs/tasks/README.md` and `docs/architecture.md` first. The Dynatrace source is read-only and report only in these sprints: no `propose`, `check` or `confirm` work. The invariants in S18's "Rules for every Dynatrace sprint" apply to each item.

## Must have (in this order)

1. **Selector parser.** `pkg/parse/dtselector`: the metric selector grammar, returning keys and the dimensions filtered, split or merged by. An unparseable selector returns an error and the keys it could find.
2. **Readers from Settings:** metric events, anomaly detectors, log metrics, log events and pipeline extraction rules. Each is a consumer with references, class hard keep.
3. **SLOs,** classic and platform.
4. **Classic dashboards** with their last-viewed time, and the documents the token can see. A document tvt can list but not read is a gap.
5. **Built-in metrics** Dynatrace marks as impact or root-cause relevant class as hard keep.
