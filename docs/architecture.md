# Architecture

```
 Grafana ──┐                                                  ┌─> report (HTML + JSON)
 Prom/Mimir├─> collect ─> parse ─> usage graph ─> cost ─> score┤
 Loki ─────┘                        (SQLite)                  └─> propose ─> PR
                                        │
                                        └─> .tvt/protect.json ─> check (CI)
```

1. **collect** reads cardinality, rules, dashboards, query logs and stream volumes through read-only interfaces (`pkg/collect`).
2. **parse** resolves each query to the metric names, labels and stream selectors it touches, including transitively through recording rules. The Dynatrace parsers (`pkg/parse/dql`, `pkg/parse/dtselector`) also export the query as a syntax tree for other tools ([syntax-tree.md](syntax-tree.md)).
3. **graph** stores signals, consumers, the references between them, and costs.
4. **cost** prices each signal with the customer's price card.
5. **score** classifies every signal (below), then ranks the candidates by `cost / (1 + usage weight) × confidence`.
6. **propose** writes config. **check** evaluates any config PR against the protection manifest and fails closed.

## Classes

Every scan stores a class on every signal (`score.Classify`, applied in `scan.Build`):

| Class | When | What tvt may do |
| --- | --- | --- |
| `hard_keep` | An alert (Prometheus, Mimir, Loki or Grafana-managed), a recording rule feeding one, an SLO or runbook query, or an external consumer declared in `tvt.yaml` reads it | Never recommend |
| `keep_high` | A dashboard viewed in the window shows it | Never recommend; `check` protects it like a hard keep |
| `dormant` | Nothing reads it, but its name says error, latency, saturation, queue depth or queue age, or an authorization outcome (the security-signal guard), its owner's tier is 0 or 1, a runbook or postmortem names it without querying it, or its owner has a `tvt.yaml` season the window missed | Ask the owner ("dormant: confirm" in the report); never a drop candidate |
| `candidate` | Everything else | Ranked by the weights below |

`hard_keep` and `keep_high` are both protected; they stay separate so the report can tell a declared dependency from "people look at it". Owners and tiers come from `ownership.owners` in `tvt.yaml` (first match; a label takes its metric's owner). A label nobody reads still takes `hard_keep` or `keep_high` when a protecting consumer keeps its metric's labels in the result (`refs.result_labels`: no aggregation, as in `rate(x[5m]) > 100`): removing it would merge series and change what the alert fires on or the viewed panel shows. It isn't counted as a read, so a raw ad hoc query protects nothing; `tvt why` lists such consumers as inferred readers.

A log stream signal is a selector, and selectors overlap: rerouting `{app="shop", component="api", level=~"warn|error"}` also moves the lines a viewed panel shows through `{app="shop", level=~"warn|error"}`. So a stream signal also takes the readers (read, hard keep, viewed; never a sweep) of every stream signal that selects a stream in common with it (`scan.StreamOverlaps`). That's decided over the volume API's streams; a selector that selects none of them is compared by its matchers, and a selector tvt can't read overlaps everything. `tvt why` lists those readers as inferred ("reads the same streams through …").

## Usage weights (defaults, tunable)

Weights rank candidates. A viewed dashboard never reaches ranking (it makes the signal `keep_high`), but its weight still applies to label candidates and to the report's evidence.

| Evidence | Class | Weight |
| --- | --- | --- |
| Alert, SLO, runbook, recording rule that feeds an alert, declared external consumer | declared | Hard keep (never scored) |
| Dashboard viewed in the window | observed | 5, halving every 15 days since the last view (protected: `keep_high`) |
| Ad hoc or agent query | observed | 2, halving every 15 days since last seen |
| Recording rule nothing protected reads | declared | 1, never decays |
| Dashboard not viewed in the window | declared | 0.5, never decays |
| Sweep (a query over every metric name, such as an agent's inventory) | observed | 0.25: says the signal exists, not that anyone needs it |
| Nothing | | 0 |

A signal's weight is its strongest single piece of evidence. Weights are not summed, so many weak references can't outvote "nobody looks at this", and every weight can be explained by one reference (`scores.strongest`).

Declared and incident evidence never decays: an alert evaluates its query whether anyone looks or not. Observed evidence decays from its last-seen date, and last-seen dates are kept indefinitely (`store.LastReads`), so a read that has rotated out of every log still counts, for less and less: "last read nine months ago" never turns into "never read", and never protects a signal either.

## Confidence

Confidence is how far the evidence can be trusted to have shown every reader, in 0..1:

- **window:** a scan whose `--window` is shorter than `window_days` (tvt.yaml, default 30) scores every candidate with confidence 0 (`held = window`). Nothing is recommended from less.
- **min_coverage:** a candidate is held (`held = coverage`, confidence 0) while its backend's query log or the dashboard view log covers less than `min_coverage` (tvt.yaml, default 0.9) of the window. The lower of the two decides, so a full query log never hides a view log that missed most of the window.
- **coverage:** the mean coverage of the usage logs that could have shown the signal read: its backend's query log (Prometheus, Mimir or Loki) and Grafana's router log, which shows dashboard views. An unconfigured log counts as 0; with neither, confidence is 0 (`held = coverage`).
- **age:** days since the signal first appeared ÷ 14, capped at 1. A signal tvt saw in its first scan of that backend predates tvt, so its age is unknown and costs nothing; one that first appears in a later scan is new (`held = new` in that scan).

Only `candidate` signals are scored. Each scan stores one row per candidate in `scores`: cost, usage weight, strongest evidence, confidence, priority and, when confidence is 0, why.

## Benchmark

`testdata/bench` turns tvt-lab's `ground-truth.yaml` into a versioned benchmark (S5). Each lab state is a frozen fixture snapshot; a state can be an overlay holding only the files that changed. `make bench` scans every state and scores two things separately, so a gain in one finding class can't hide a loss in another:

- **Evidence found:** of the readers and non-readers ground truth names (metrics, labels, streams), the rules, dashboard views, declared reads and query-log sources it expects, the share the scan resolved.
- **Recommendations:** precision and recall of what the report raises (a recommendation or a dormant "confirm" question) against each ground-truth class (keep, recommend or confirm). Raising the wrong kind is both a false positive and a false negative.

`testdata/bench/baseline.json` records the scores and the items each state still misses. A score below it fails CI. After a deliberate change, `make bench-update` re-records it, and the diff shows what moved. Bump `version` in `benchmark.yaml` when the scoring rules change.

## Scale (S5 item 7)

`cmd/tvt/scale_test.go` scans the lab with an avalanche-shaped Prometheus in place of its metrics: the metric and label naming of `prometheus-community/avalanche` (`avalanche_gauge_metric_mmmmm_0_<n>`, `series_id`, `cycle_id`, ten constant `label_key_kkkkk_<n>` labels), served from memory for tvt's cardinality, series and metadata calls. tvt only sees API answers, so this runs the same code as a real avalanche target. A real Prometheus holding millions of series needs several GB, more than the lab's 3.8 GB Podman VM. `TVT_SCALE_SERIES=<n> [TVT_SCALE_METRICS=<m>] go test ./cmd/tvt -run '^TestScanScale$' -v` prints a measured run.

Measured Nov 15 on the development Mac (Intel, 12 threads, under load), `--label-top 50`. Max RSS is the whole test process, including the in-process fixture servers; "allocated" includes the servers' JSON writing:

| Series | Metrics | Scan time | Peak heap | Max RSS | Allocated |
| --- | --- | --- | --- | --- | --- |
| 2,000,000 | 1,000 | 1.0 s | 5 MiB | 27 MB | 187 MiB |
| 4,000,000 | 1,000 | 1.7 s | 4 MiB | 27 MB | 344 MiB |
| 3,000,000 | 100 | 9.5 s | 6 MiB | 28 MB | 1,002 MiB |

Memory stays flat with series because nothing holds a series: TSDB status gives counts per metric, and `/api/v1/series` for the top metrics is decoded as a stream into label-value sets. Time and allocation follow the series read for the `--label-top` metrics (50 × 30,000 in the last row), not the total. Reusing one map per series decode (this item) cut that row from 11.3 s and 2.4 GB allocated. Hashing each label once instead of once per label (#281) then cut scan time on a run of that shape (2,000,000 series in 100 metrics, measured on Linux amd64) from about 10.9 s to 6.1 s with allocation unchanged; the table above predates it. The cost that's left is JSON decoding, so wide metrics are what to watch at partner scale. Not covered: Mimir's cardinality API, and the backends' own time to answer at that size.

`TestScanScaleRegression` runs on every build and in `make bench` (CI's benchmark job): 200,000 series as 100 metrics × 2,000, so the top 50 stream 100,000 series. It fails when allocation, or peak heap plus 16 MiB of sampling noise, more than doubles against `testdata/bench/scale.json` (`make bench-update` re-records it; scan time is recorded but never checked, since CI machines vary). It's skipped under `-race`. Mutation checks: keeping every decoded series fails it (peak heap 137 MiB against 3), and so does decoding each series four times (559 MiB allocated against 81).

## Design rules

- Read-only against every backend. Changes only happen through reviewed PRs. The only query tvt sends to a backend that logs queries is the query-log probe: a marker that selects no series or stream (PromQL for Prometheus and Mimir, LogQL for Loki), tagged `Source=tvt-probe`, which proves the log is written and is never counted as usage. The one other query is per-level bytes (S10 item 3): for the largest few streams whose level isn't a stream label, `sum by (detected_level) (bytes_over_time(<stream>[1h]))`, tagged `Source=tvt-levels` and likewise never counted as usage, because Loki's volume API can't split a stream by structured metadata.
- Credentials come from the environment and are never logged.
- Collectors are tested against recorded responses, so no live stack is needed.
- The JSON report is the internal API.
- `check` fails closed.

See `docs/adr/` for the decisions behind these.

## Vendor parity rule

The opsmastery tools in active development share one list of supported observability vendors. When an adapter in one of them gets a new vendor, the others with vendor adapters are updated in the same pass: code, specs, docs, tests, vendor lists, and README or support matrices. Tools that are not in active development are not part of the pass.

- In tvt, vendor adapters live in `pkg/collect/<vendor>/`, one subpackage per backend. A new vendor also touches the source flag in `cmd/tvt/scan.go` (and `cmd/tvt/usage.go` for usage exports), the price presets in `pkg/cost/presets/`, `docs/scan.md`, the README, and the lab in `opsmastery/tvt-lab` where the backend can be self-hosted.
- If a vendor does not apply to a tool in the pass, its docs say so, with the reason. "Not yet" is not a reason.
- A PR that adds a vendor links the matching PRs in the other repos in the pass.
