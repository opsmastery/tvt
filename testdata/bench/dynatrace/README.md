# Dynatrace benchmark state

`ground-truth.yaml` is tvt-lab's `dynatrace/ground-truth.yaml` at commit `5a1174a`, unchanged: what tvt should conclude about a tenant seeded by tvt-lab's `dynatrace/seed.sh`.

The state has no fixtures of its own. It scans the scrubbed captures in `testdata/dynatrace` (see that folder's README), and the scan clock at 2026-12-20T04:00Z. The query log answer is the two recorded cuts of that one read joined: the seed's API queries (`query/query_log_summary_result.json`) and the queries Dynatrace's apps sent when the seed dashboard was opened (`query/query_log_summary_apps_result.json`). The tenant's own answer held both.

`TestBenchmark` scores it as the state `dynatrace` (`cmd/tvt/benchmark_dynatrace_test.go`), and `make bench` runs it with the lab states. The score is recorded in `../baseline.json`.

What is scored:

- Evidence: each metric's class and readers against its ground-truth class, the `build` dimension no reader uses, each ground-truth gap named by the scan, and that nothing is recommended from a query log that covers hours.
- Recommendations: which metrics tvt would raise as unread once the log covers the window (a candidate with no reader), against the ground truth's `drop_metric`.

What is not scored yet: the `logs` section. tvt makes no Dynatrace log signal until S24.

Update the copy only together with tvt-lab, and re-record with `make bench-update`.
