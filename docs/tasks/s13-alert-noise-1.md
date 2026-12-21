# S13: alert rules: lint and detection delay

**Status:** In progress: items 1 and 4 are written. Open: items 2 and 3, and the lab seed for item 4.

**Done when:** lab alert rule findings (lint, detection delay, template roll-up, overlapping alerts) match ground truth.

## Before you start

Continuous-mode work pulled forward from the roadmap's "Next" section; it starts once the MVP's code is complete. All findings are report only with ready-to-apply snippets: tvt never edits a rule, and every signal an alert reads stays a hard keep. Read `docs/tasks/README.md` and `docs/architecture.md` first.

- S8 computes each alert's detection delay (item 5).
- tvt-lab's S13 seeds (`lab-backlog.md`).

Scope (Nov 28, 2026): tvt covers what it can learn from rule files and its own usage and cost evidence. Anything based on firing or paging history (how often an alert fires, whether anyone acted, thresholds against a baseline, delivery failures) moved to the separate Alert Quality Analyzer. tvt's `export` (S17) gives that tool each rule's signals and cost.

## Must have (in this order)

1. **Detection delay per alert** in the report (computed in S8): worst-case time to page, with the parts that make it up. Done Dec 20: a column in the HTML rules table, and an unmeasured part is named and makes the delay a lower bound (`TestDetectionDelayLab`).
2. **Static alert lint** (`tvt report --alerts`): runbook annotation present, reachable and changed within 90 days (git history of the runbook file); owner or team label; severity label; a summary that templates the instance and value; a `for` debounce; `keep_firing_for` on thresholds that hover. Rules on `predict_linear`, `deriv` or multiwindow burn rates are tagged leading, with the leading share per service beside SLO coverage. An opt-in minimum score can gate rule PRs in CI.
3. **Findings roll up by template.** Rules sharing a normalized expression and differing only in selectors are one template; lint findings are reported once per template with the instance count.
4. **Overlapping wildcard and specific alerts** on the same metric and target (from S14), found from the rule expressions alone, with the exclusion matcher to add to the wildcard. Done Dec 20: rule finding `overlaps_specific_alert`. A pair with several extra matchers gets `unless` advice, since no single matcher excludes it. Not covered: Loki and Grafana-managed alerts, and a ratio where only one side is narrowed.
