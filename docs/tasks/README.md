# Task lists

From Sprint 3 on, sprints are two working days, each with one theme. They're ordered to keep the riskiest promise safe: the report first, the benchmark in CI before any writer exists, and the `check` safety gate before owners can confirm drops. Each sprint is done when its "done when" holds on the lab.

| Sprint | File | Theme | Done when | Status |
| --- | --- | --- | --- | --- |
| S1 | [s01](s01-collectors-store-scan.md) | Collectors, store, `tvt scan`, test groundwork | Each item merged with CI green; `tvt scan` runs on the live lab | Done Nov 10 (`v0.0.1-rc.1`) |
| S2 | [s02](s02-references-query-logs-hard-keeps.md) | References, query logs, hard keeps, SLOs and runbooks | Every seeded dependency resolves and no hard keep is misclassified | Done Nov 16; open: item 8 (more Grafana evidence), 13, and item 11's Adaptive Metrics usage counts. Items 9 and 10 landed with S12 |
| S3 | [s03](s03-cost-and-scoring.md) | Cost and scoring core | Every lab signal has a monthly cost on two price cards; the simulated agent sweep keeps nothing on its own | Done Nov 14 |
| S4 | [s04](s04-report-v1.md) | Report v1 | First report in under 30 minutes on the lab | Done Nov 14 |
| S5 | [s05](s05-benchmark-and-log-findings.md) | Benchmark and log findings | Benchmark baseline recorded; a deliberately broken parser change fails CI | Done Nov 15 |
| S6 | [s06](s06-rules-query-cost-slos-pipelines.md) | Rules, query cost, SLOs, pipelines | All rule and pipeline findings match ground truth; the report runs on the Grafana Cloud test stack | Done Nov 16 (item 6 on the Grafana Cloud test stack, `docs/grafana-cloud.md`) |
| S7 | [s07](s07-writers.md) | Writers | `propose` opens a draft PR against the lab pipelines repo for each writer kind | Done (PRs #93–#134): the done-when passed on the live lab Nov 18 (M7) |
| S8 | [s08](s08-check-safety-gate.md) | `check`, the safety gate | Every unsafe case in ground truth is refused, with the reason in the `check` output | Must haves done Nov 18 (PRs #135–#138); should haves open (gated lab suite, SnowOps) |
| S9 | [s09](s09-owner-workflow.md) | Owner workflow | A lab drop goes from draft to ready only after a recorded confirmation, and changing its evidence reopens it | Done Nov 21 (PRs #139–#156): the done-when passed on the live lab |
| S10 | [s10](s10-reduce-before-drop.md) | Reduce before drop | For each lab finding, `propose` picks the least-lossy action that `check` accepts | In progress: items 1 to 6 done (PRs #146–#164, #180, #190) and item 7 part one (#189); open: item 7's cap and one-copy writers, the Collector and VictoriaMetrics tenant tiers |
| S11 | [s11](s11-savings-ledger.md) | Savings ledger | The MVP gate is rehearsed on the lab: merge a tvt PR, and the next scan records measured savings | Done Nov 22 (PRs #168–#194): the lab rehearsal measured the merged PR's saving |
| S12 | [s12](s12-release-candidate.md) | Release candidate | `v0.1.0-rc1` is tagged, and the install guide works on a clean machine | Done Nov 21 for rc1, rc2 released Nov 23, rc3 Nov 27; the clean-machine checks passed on rc3 Dec 3; rc4 Dec 4 (checks passed); v0.1.0 released Dec 7 on da19bb3 (checks passed) |
| S13 | [s13](s13-alert-noise-1.md) | Alert rules: lint and detection delay | Lab alert rule findings match ground truth | In progress: items 1 and 4; open: items 2 and 3 |
| S14 | [s14](s14-alert-noise-2.md) | Alert noise II | n/a | Moved Nov 28 to the Alert Quality Analyzer (firing history); overlapping alerts went to S13 |
| S15 | [s15](s15-agents-and-history.md) | Agents and history | `--as-of` shows each lab state with no leakage, and MCP and CLI answers match | In progress: item 7 (scan and check); open: items 1–6, item 7's `propose` cap |
| S16 | [s16](s16-collector-and-conventions.md) | Collector and conventions | Seeded Collector and rename cases are reported correctly | Planned |
| S17 | [s17](s17-pipeline-safety-and-coverage.md) | Pipeline safety and coverage | Seeded pipeline changes and uninstrumented services are reported correctly; `tvt export` round-trips the lab graph | Planned |
| S18 | [s18](s18-dynatrace-tenant-spike.md) | Dynatrace tenant spike and fixtures | An ADR records which Dynatrace API facts hold on a real tenant, and scrubbed fixtures are in `testdata/dynatrace/` | In progress: items 1 to 4 done on a platform-only trial tenant (Dec 19); open: a capture from a tenant with classic access tokens, and the limits the trial never reached |
| S19 | [s19](s19-dynatrace-client-and-inventory.md) | Dynatrace client, preflight and metric inventory | A scan against the mock lists every fixture metric with its billable flag, last written time and cardinality, and the preflight test covers each missing-scope case | In progress: the client, the preflight and the inventory are written and wired into `tvt scan`; open: the classic tier, dimensions as label signals, bytes scanned stored per scan |
| S20 | [s20](s20-dynatrace-declared-readers.md) | Dynatrace declared readers and the selector parser | Every seeded dependency in the fixture ground truth resolves and none of its signals is a candidate | In progress: item 1 and the platform side of items 2 to 4 written; open: log metrics, log events and pipeline rules (item 2), the classic tier, item 5 |
| S21 | [s21](s21-dynatrace-query-log.md) | Dynatrace query log and the DQL extractor | The fixture query log produces the expected reads, tvt's own queries are absent, and a deliberately unparseable query protects its tables | In progress: items 1 to 3 written; the file's Status line lists what is open |
| S22 | [s22](s22-dynatrace-cost.md) | Dynatrace cost | Every fixture signal has a cost on both the preset and an imported card, and the reconciliation test fails when attribution is deliberately skewed | In progress: items 1 to 5 written; open: included allotments, and host monitoring and trace capabilities |
| S23 | [s23](s23-dynatrace-report-and-usage.md) | Dynatrace report, why and usage export | The report runs end to end on a trial tenant, and the benchmark baseline is recorded | In progress: items 1, 2 and 5 written and item 3 closed; the file's Status line has the detail |
| S24 | [s24](s24-dynatrace-logs-buckets-hosts.md) | Dynatrace logs, buckets, hosts and recommendations | Findings match the seeded ground truth and each lever's snippet passes a schema check against the fixture settings schemas | Built, with the gaps listed in the file |
| S25 | [s25](s25-dynatrace-deep-scan.md) | Dynatrace deep scan | A deep scan names each seeded log source with its volume and stays under its budget; a default scan sends no billed query | In progress: items 1 and 2 done (Dec 24, Dec 28); open: item 3 |
| S26 | [s26](s26-dynatrace-oneagent-host.md) | Dynatrace OneAgent host | The host reader, question and lever are tested against what a tenant with a OneAgent host returned, and nothing that names that host is in the repo | Done Dec 28 (item 1); open: the should-have items |
| S27 | [s27](s27-syntax-tree-export.md) | Syntax tree export | Another Go module decodes the golden file and walks the trees of the seeded Dynatrace queries, and the parsers return those trees | Done Dec 28 (item 1) |

## How these files are written

Every task file follows the same shape, so status can be read the same way everywhere.

- **File name:** one file per sprint, `sNN-<theme>.md`, the theme in lowercase words joined by hyphens. Lab seeds go in `lab-backlog.md`, decisions in `docs/adr/`.
- **Top of the file:** `# SNN: theme`, then a `**Status:**` line, then a `**Done when:**` line, before anything else.
- **Status values:** Planned, Next, In progress, or Done with the date and the PRs. Open carry-overs are named on the same line ("Done Nov 16; open: items 8–10").
- **Sections:** `## Before you start` (what to read and what must be merged first), `## Must have (in this order)`, `## Should have`, in that order. Sprint-specific sections (Grafana Cloud, groundwork for the next sprint) go after them.
- **Items:** numbered, one bold sentence first, then a short done note when it applies ("Done Nov 17 for patches; open: PRs"), then the spec. What shipped in detail is recorded in the PRs and release notes, not repeated here.
- **No schedule.** Done dates are history and stay. Planned dates, partners and pricing stay out of the repo.
- **The table above** is the index. Change a sprint's row in the same PR that changes its file's Status line.

Lab seeds for every sprint are collected in [lab-backlog.md](lab-backlog.md), so tvt-lab and its `ground-truth.yaml` can run a sprint ahead of the code.

**Rules for every item:** one branch and one PR per numbered item, `--base main`. Tests first or alongside. Keep the read-only guarantee against backends (`internal/testutil` fails any non-GET); the only writes are Git branches and PRs in mapped pipeline repos. Update `testdata/lab/ground-truth.yaml` when a lab seed changes. Nothing from internal planning (pricing, partners, schedules) goes in the repo.

**Never cut `check`.** It is the safety promise. When a sprint runs long, cut from its "should have" items, then push its last must-have to the next sprint.
