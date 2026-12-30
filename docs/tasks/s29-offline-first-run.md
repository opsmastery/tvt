# S29: Offline first run

**Status:** Done Dec 29, 2026 for item 1. It ships with the next release.

**Done when:** the documented first run works from the release files alone, in a container with no network.

## Before you start

Read `docs/tasks/README.md`, [install.md](../install.md) and [release.md](../release.md), "Clean install check". Every documented first step needed Grafana and a metrics or logs backend, or the tvt-lab stack. So the clean install check could install tvt from the release files but had no documented step to run after it.

## Must have (in this order)

1. **A sample scan in the release archive.** Done Dec 29, 2026. Each archive holds `sample/tvt.db` and `sample/README.md`. The database is a scan of the recorded tvt-lab answers in `testdata/lab` at the fixed clock the lab tests use. It is not kept in Git: goreleaser's `before` hook writes it with `TestSampleScan`, and `make sample` does the same in a checkout. `TestSampleScan` runs on every `go test`: it builds the scan, runs `tvt report` and `tvt why` on it, fails if the file holds a local path, a fixture URL or the fixture token, and fails if `docs/install.md` shows other commands than the ones it ran. The file is the same byte for byte on every build of one version, and it names the release that built it: the scan's end time comes from the scan clock, and the hook passes the version. No command or flag changed. `tvt -h`, the README, [report.md](../report.md) and [why.md](../why.md) show the sample, and `tvt report` and `tvt why` name it when the database is missing.

## Should have

- The same first run for a Dynatrace scan, from the recorded tenant answers.
- The sample folder for the quick install, which keeps only the binary today.
