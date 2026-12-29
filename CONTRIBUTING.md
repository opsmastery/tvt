# Contributing

Thanks for helping with tvt. The most useful report is a wrong recommendation: a signal tvt called unread that something reads. That is a bug, and the benchmark gets a new case.

- **Set up your clone once:** `make hooks`. It turns on the git hooks.
- **Before you open a pull request:** run `make ci` (or `scripts/ci.sh`). It runs on your machine, and the pre-push hook runs the same script. Paste the last lines of its output in the pull request.
- **Tests:** every change adds or updates tests.
- **Docs:** a change in behavior updates the README, `docs/` and the command's `-h` text in the same pull request.
- **One change per pull request.** Open an issue first for anything large. Work in progress is listed in [docs/tasks](docs/tasks/README.md).

## Rules that don't bend

- **Backends are read-only.** `internal/testutil` fails any collector test that sends a write.
- **Fail closed.** If tvt can't prove a signal is unused, it keeps it.
- **Synthetic data only.** No real telemetry, tokens or customer names in tests, fixtures or issues.

[docs/architecture.md](docs/architecture.md) explains how the code fits together, and has the rule for adding a vendor. Decisions that are hard to reverse get a record in `docs/adr/`.

Commits use Conventional Commits, for example `fix(scan): handle an empty result`.

New dependencies must use a permissive license (MIT, BSD, Apache-2.0, ISC or similar). By contributing you agree your work is licensed under Apache-2.0.

Report security problems privately, as [SECURITY.md](SECURITY.md) describes.
