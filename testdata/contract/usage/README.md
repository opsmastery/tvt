# Usage CSV contract files

`tvt usage` writes a CSV that `opsmk prune` (the Observability Migration Kit) reads. These files are that handoff, frozen: one per vendor, written by the real command.

| File | Written by | From |
|---|---|---|
| `datadog.csv` | `tvt usage` (the default source) | A small made-up account served by the test, with Audit Trail on. tvt holds no recorded Datadog answers. It has every kind (`monitor`, `dashboard`, `slo`) and every source the reader writes |
| `dynatrace.csv` | `tvt usage --source dynatrace` | The recorded tenant answers in `testdata/dynatrace` (ADR 0015) |

Both are written with the clock fixed at 2026-12-20T04:00:00Z, so a rerun gives the same bytes.

## What holds them

- Here: `TestUsageContractDatadog`, `TestUsageContractDynatrace` and `TestUsageContractShape` in `cmd/tvt/usage_contract_test.go`. They fail when the command's output differs from a file by a byte.
- In migration-kit: a copy of each file, recorded with the tvt commit and SHA-256 it came from, and a test that runs the `prune` reader on the copies.

## Changing the format

1. Change the writer and re-record: `go test ./cmd/tvt -run TestUsageContract -update-contract`.
2. Read the diff of these files. It is exactly what `opsmk prune` will see.
3. Say so in `CHANGELOG.md`, and refresh the copies in migration-kit in the same pass. Its reader test then says whether it can still read them.

Never edit these files by hand.
