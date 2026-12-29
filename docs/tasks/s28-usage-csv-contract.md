# S28: Usage CSV contract

**Status:** Done Dec 28, 2026 for item 1 (Datadog and Dynatrace).

**Done when:** a change to what `tvt usage` writes fails a test in tvt, and the copy in the Observability Migration Kit fails its reader test once it is refreshed.

## Before you start

Read `docs/tasks/README.md`, [usage.md](../usage.md) and [ADR 0014](../adr/0014-datadog-collector-asset-usage.md). `opsmk prune --usage` reads the CSV that `tvt usage` writes. Each tool passed its own tests while nothing checked the file between them.

## Must have (in this order)

1. **A golden usage CSV per vendor, written by the real command.** Done Dec 28, 2026. `testdata/contract/usage/datadog.csv` and `dynatrace.csv` are written by `tvt usage` at a fixed clock: the Dynatrace file from the recorded tenant answers, the Datadog file from a made-up account served by the test, since tvt holds no recorded Datadog answers. `TestUsageContractDatadog` and `TestUsageContractDynatrace` fail when the output differs by a byte, and `TestUsageContractShape` holds the header, the four columns, UTC times and the vendor prefix of the source. The CSV format did not change. `tvt usage` reads its clock through one variable so the test can fix it.

## Should have

- A recorded Datadog account in place of the made-up one, when one is captured.
- The same golden-file check for any later file another tool reads.
