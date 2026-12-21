# S22: Dynatrace cost

**Status:** In progress: item 1 (the `dynatrace:` block, strict, `docs/pricecard.md`) and item 2 (preset `dynatrace-dps`, read from the public rate card on Dec 20, 2026) are written. Every metric key is priced by data points ingested (`sum(key, rollup: count)`, checked on the tenant for custom keys; ten keys to a query, Grail's limit). Built-in `dt.*` keys are priced like custom ones and say so, unless the bill of the same days shows they were not billed (item 5). Item 3 is written: `tvt pricecard import --source dynatrace` reads the rate card in force from the Account Management API, checked on the trial tenant on Dec 20. Item 4 is written: the scan reads billing usage events per capability, bucket, metric source and host (schema 34, `billed_usage`), each row with how its figure was arrived at. On the trial tenant the rows equal the account's booked usage and cost for the same days. Host monitoring and trace events were never seen, so they are stored unpriced. Item 5 is written: per capability, what tvt attributes against the billed total for the same days, tolerance `reconcile_tolerance` in `tvt.yaml` (default 0.05), the difference stored as unattributed (schema 35, `reconciliations`) and never spread over signals. Metric ingest reconciles on the fixtures (8,093 counted on custom keys, 7,855 billed), which also shows the built-in `dt.*` keys were not billed, so they cost nothing there. The log capabilities have no signal yet and show as unattributed until S24. Open: included allotments, and host monitoring and trace capabilities (no recorded billing event). Fixtures for items 3 to 5 were captured on Dec 20 (`testdata/dynatrace/README.md`): the tenant now returns metric ingest billing events and account usage per capability.

**Done when:** every fixture signal has a cost on both the preset and an imported card, and the reconciliation test fails when attribution is deliberately skewed.

## Before you start

Read `docs/tasks/README.md` and `docs/architecture.md` first. The Dynatrace source is read-only and report only in these sprints: no `propose`, `check` or `confirm` work. The invariants in S18's "Rules for every Dynatrace sprint" apply to each item.

## Must have (in this order)

1. **Price card:** a `dynatrace:` block keyed by capability, strict decoding, documented in `docs/pricecard.md`.
2. **Preset** `dynatrace-dps` in `pkg/cost/presets` with `source` and `as_of`, each number re-read from Dynatrace's public pages on the day it is added. The report labels it an estimate.
3. **`tvt pricecard import --source dynatrace`:** the customer's rate card from the Account Management API. The OAuth token is held in memory only.
4. **Billing usage events** per capability, bucket and host, with the attribution method stored next to each cost.
5. **Reconciliation** per capability against the billing total, tolerance from `tvt.yaml` (default 5 percent). Outside it, the remainder is reported as unattributed.
