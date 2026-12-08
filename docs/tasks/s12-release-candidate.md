# S12: release candidate

**Status:** Done (Nov 21) for rc1. `v0.1.0-rc2` followed on Nov 23 and `v0.1.0-rc3` on Nov 27. The two clean-machine checks ran on rc3 on Dec 3 and passed (below). A lab scan on Dec 3 found a classification bug, fixed in #218, so `v0.1.0-rc4` followed on Dec 4, and `v0.1.0` on Dec 7 (below). Items 1 to 6 are done:

- **Item 1 (#170).** Reproducible builds: `-trimpath`, and the commit's time in `mod_timestamp`, `version.Date` and archive mtimes. CI's `reproducible` job builds every target twice from two checkout paths and diffs the hashes. Dependabot runs weekly for Go modules and actions. The release checklist is `docs/release.md`. Cosign signing, govulncheck and gitleaks were already in place.
- **Item 2 (#170).** `SECURITY.md` and `docs/install.md`.
- **Item 3 (#171).** Every command has a page: `docs/init.md`, scan, report, why, propose, check and confirm.
- **Item 4 (#171).** The README carries the claim.
- **Item 5 (#174).** `report.SensitiveName` sets `sensitive` on label and span-attribute rows (prompt, response, email, host_path), and the HTML shows it under the saving. On the live lab (Nov 21) it flagged `coding_agent_token_usage_total{user_email}`.
- **Item 6 (#175, with Sprint 2 item 9).** `internal/telemetry`, off unless `OTEL_*` asks for an exporter. Its spans and metrics follow `docs/telemetry.md`: `TVT_TELEMETRY_DETAIL=basic` keeps names, paths, queries and error text out; attributes are capped at 512 characters with a marker; no metric carries a per-scan or per-signal attribute.

Sprint 2 item 10's `tvt init` is #176. Item 8 (more Grafana evidence) is still open.

The two Dependabot PRs that waited at rc1 landed before rc2: #181 raised the Go minimum to 1.27 for `prometheus/common` v0.74, and #182 took #172's action bumps, with a release dry run on every PR that touches the release path.

**The rc1 release (Nov 21), checked by docs/install.md and docs/release.md:**

- The release workflow passed and published a pre-release with 6 archives, `checksums.txt`, `.sig` and `.pem`.
- **Fresh Linux** (a new `ubuntu:24.04` container on the Mac mini, arm64): cosign (latest, installed in the container) printed `Verified OK` for `checksums.txt`; `sha256sum --ignore-missing -c` passed; `tvt version` printed `tvt 0.1.0-rc1 (commit befb021, built 2026-11-21T14:31:18Z)`; `tvt report` rendered the live lab's latest scan to `report-linux.html` (201 KB). Cosign 3 calls `--certificate` and `--signature` deprecated in favour of `--bundle`; they still verify.
- **macOS** (the Mac mini's existing user, arm64, and the MacBook, amd64): checksums passed, `tvt version` matched, and `tvt report` wrote the same 201 KB page.
- **Reproducible:** `goreleaser build --clean --single-target` on a clean worktree of the tag gave the release's darwin/amd64 binary byte for byte (`ad9cf810...`).

Still open after rc1, for Jason (both done on rc3, below):
- A **fresh macOS user**: creating an account is a system change.
- **Opening the HTML report in a browser** on both machines: the pages were written and are in `~/rc1-verify` on the Mac mini (`report-mac.html`, `report-linux.html`), but nobody has looked at them yet.

**rc2 (Nov 23).** Tagged before the org rename. The release test plan passed on the lab and the Grafana Cloud test stack, except R3 and R4 (the clean-machine installs). The org rename then rewrote main's history, so rc2's commit is not an ancestor of main.

**Since rc2, on main:** the module path is `github.com/opsmastery/tvt` and the cosign identity names `opsmastery/tvt` (#208), docs cleanup (#209), CODEOWNERS (#210), and a bound on the diff's LCS table from code scanning (#211). The repo is public, so `go install` needs no `GOPRIVATE`.

**rc3 checks before the tag (Nov 27, main at 03b5f3a):**

- main is green on every job, and R1's release dry run passed on #208, the last PR to touch the release path.
- `make bench` passes; the baseline hasn't changed since rc2.
- R8: every flag in each command's `-h` is on its page. `version` had no page; `docs/version.md` adds it.
- R4 of the checklist, `lab-pr.sh patch` on the Mac mini with a main build (03b5f3a): the scan and report ran clean, every evidence gap was already acknowledged (32), and nothing new. The patch step wrote nothing at first, and still said it had: tvt-lab's `tvt.yaml` kept the old org in its four `repo:` lines, so the script's `--checkout github.com/opsmastery/tvt-lab` matched no pipeline and all 1,252 recommendations were skipped as "no --checkout", with exit 0. Fixed on both sides: tvt-lab #55 renames the repos, and `tvt propose` now refuses a `--checkout` no pipeline names, listing the repos `tvt.yaml` does name (with a hint when only the case differs). Rerun with the old name mapped: 1,164 drops written, all four configs valid in their own validators (Prometheus v3.5.0, Alloy v1.10.0, Fluent Bit 5.2.0, Collector contrib 0.165.0), and `tvt check --skip-confirmation` passes the patch. Without the flag, check refuses all 1,161 drops, each as `unconfirmed_drop`, as it should with no owner confirms recorded.

**rc3 after the tag (Nov 28):** R2: cosign printed `Verified OK` for `checksums.txt` and every archive matched it; `tvt version` printed `tvt 0.1.0-rc3 (commit cd3a243, built 2026-11-28T02:07:11Z)`. R6: linux/amd64 rebuilt from the tag gave the release's binary byte for byte (`2db5b373...`). R7: `go install github.com/opsmastery/tvt/cmd/tvt@latest` with no `GOPRIVATE` resolves v0.1.0-rc3.

**rc3 clean-machine checks (Dec 3), R3 and R4, by docs/install.md.** Downloaded from the release page with `curl`, with no `gh` login:

- **R3, macOS, a separate non-admin user** (`testuser` on the Mac mini, macOS 15.4.1, arm64; created Nov 22, never used for tvt, no Homebrew tools, no `gh` login): cosign v3.1.6 printed `Verified OK` for `checksums.txt` with `--bundle checksums.txt.sigstore.json` and the `opsmastery/tvt` identity; `shasum -a 256 --ignore-missing -c` passed; `tvt version` printed `tvt 0.1.0-rc3 (commit cd3a243, built 2026-11-28T02:07:11Z)`; `tvt report` on the lab's Nov 27 scan wrote `report-mac.html` (198,706 bytes: 50 recommendations of 4,872 candidates, 317.45 USD a month in metrics, 32 evidence gaps).
- **R4, fresh Linux** (a new `ubuntu:24.04` container, Ubuntu 24.04.5, under Podman on the Mac mini, arm64, as for rc1): the same cosign, `sha256sum --ignore-missing -c`, `tvt version` and report checks passed. `report-linux.html` is byte-identical to the macOS page. Not run in a Parallels VM on the MacBook.
- **Reproducible, darwin/arm64:** a `go build` with the `.goreleaser.yaml` flags (go1.27.4, `-trimpath`, the same ldflags) on a clean worktree of `v0.1.0-rc3`, on the MacBook (arm64), gave the release's `tvt` byte for byte (`514c31a9...`).
- **The report in a browser:** at 1280x900 every section renders (recommendations, evidence per service, dormant, intervals, level tiers, rules, pipelines, SLO coverage, query load, evidence sources), the evidence folds open, there are no console errors and no horizontal scroll, and the only external link is to GitHub. Also opened in Safari on the Mac mini.
- **Found:** `docs/install.md` downloads with `gh release download`, which a fresh user without a `gh` login can't run; the release page with `curl` works, and the guide should show it. Its examples still say `0.1.0-rc1`.

**Why rc4 (Dec 3).** A lab scan with rc3 had 405 more drops than Nov 27, all dormant on Nov 27 (error, latency, saturation, queue-depth signals). One logged query, `topk(8, count by (__name__) ({job="shop"}))`, names no metric, and tvt only resolved label-only selectors for rules and panels, so it assumed the query read every metric and that guess cleared dormant. #218: a guessed ad hoc read still protects but no longer clears dormant, label-only selectors in logged PromQL resolve through the backend, and a count over a resolved label-only selector is a sweep.

**Since rc3, on main:** #218, the install guide downloads with `curl` and installs without admin rights (#216), the install script `scripts/install.sh` attached to every release and covered by the signature (#217), the rc3 results (#215), modernc.org/sqlite 1.63.0 (#214) and cosign-installer 4.1.4 (#213). No schema change.

**rc4 checks before the tag (Dec 4, main at 1262f9e):**

- main is green on every job, and the release dry run passed on #217, the last PR to touch the release path, with an install from `file://dist` that requires the signature.
- No open Dependabot or code-scanning alert.
- `make bench` passes; the baseline hasn't changed since rc3. No command's flags changed, so the pages still match `-h`.
- `lab-pr.sh patch` on the Mac mini with a main build (e266fd7; #217 after it changes no scan code), against tvt-lab at 795b190: 1,801 dormant and 1,255 recommendations (Nov 27: 1,802 and 1,250; Dec 3 with rc3: 996 and 1,658). Of the 408 recommendations Dec 3 added, 4 remain, ordinary changes since Nov 27. The patch touches all four pipelines.
- One new evidence gap: the Loki stream `{deployment_environment_name="opsmk-lab", service_name="opsmk-telemetrygen", service_namespace="opsmk-lab"}` reaches the lab and no pipeline claims it. `tvt check` refuses the patch for it, as it should. With it acknowledged in a scratch copy of tvt-lab, `tvt check --skip-confirmation` passes (1,778 protected signals, 4 pipelines); without the flag, check refuses the drops as `unconfirmed_drop`. tvt-lab should map or acknowledge that stream.

**rc4 after the tag (Dec 4, `v0.1.0-rc4` on 80e4a54).** The release workflow passed and published a pre-release with nine assets: six archives, `checksums.txt`, `checksums.txt.sigstore.json` and `install.sh`.

- **R2,** as `testuser` on the Mac mini with cosign v3.1.6, downloaded with `curl`: cosign printed `Verified OK` for `checksums.txt` against the `opsmastery/tvt` release identity, the darwin/arm64 archive matched it, and `tvt version` printed `tvt 0.1.0-rc4 (commit 80e4a54, built 2026-12-05T00:28:09Z)`.
- **Install script,** same account: `curl -fsSL .../v0.1.0-rc4/install.sh | TVT_VERSION=0.1.0-rc4 TVT_VERIFY=strict sh` verified the signature and the checksum and installed the same binary, with a PATH hint for its directory.
- **R6:** a `go build` with the `.goreleaser.yaml` flags (go1.27.4, `-trimpath`, `CGO_ENABLED=0`, the same ldflags) on a clean worktree of the tag, on the MacBook (arm64), gave the release's darwin/arm64 binary byte for byte (`6bb080e0...`).
- **R7:** `go install github.com/opsmastery/tvt/cmd/tvt@v0.1.0-rc4` with no `GOPRIVATE` fetched it from the public proxy; it prints `tvt dev (commit none, built unknown)`, as docs/version.md says.

**Why v0.1.0 isn't on rc4's commit (Dec 7).** The release workflow didn't pass the pushed tag to goreleaser, so goreleaser took the first tag on the commit, and git sorts `v0.1.0-rc4` ahead of `v0.1.0`. A `v0.1.0` tag on `80e4a54` would have rebuilt rc4 (reproduced in a scratch clone with both tags set locally). A tag runs the workflow from its own commit, so the fix (#222, `GORELEASER_CURRENT_TAG` from the pushed tag) needed a new commit. No Go code, `go.mod`, `go.sum`, script or goreleaser config changed since rc4, so the rc4 lab results hold.

**v0.1.0 after the tag (Dec 7, `v0.1.0` on da19bb3).** main's CI passed on `da19bb3` first. The release workflow passed with goreleaser at `previous=v0.1.0-rc4 current=v0.1.0`, and published a release (not a pre-release) with the same nine assets. The rc4 release was left untouched, and `releases/latest` points to `v0.1.0`.

- **R2,** as `testuser` on the Mac mini (macOS 15.4.1, arm64) with cosign v3.1.6, downloaded with `curl`: cosign printed `Verified OK` for `checksums.txt` against the `opsmastery/tvt` release identity, the darwin/arm64 archive matched it, and `tvt version` printed `tvt 0.1.0 (commit da19bb3, built 2026-12-08T02:06:56Z)`.
- **Install script,** same account: `curl -fsSL .../v0.1.0/install.sh | TVT_VERSION=0.1.0 TVT_VERIFY=strict sh` verified the signature and the checksum and installed the same binary.
- **`releases/latest` one-liner,** same account: `curl -fsSL https://github.com/opsmastery/tvt/releases/latest/download/install.sh | sh` (with `TVT_INSTALL_DIR` set to a scratch directory) installed `tvt 0.1.0 (commit da19bb3, ...)`.
- **R6:** darwin/arm64 rebuilt with `goreleaser build --single-target` from a fresh clone of the tag on the MacBook gave the release's `tvt` byte for byte (`280b5161...`).
- **R7:** `go install github.com/opsmastery/tvt/cmd/tvt@latest` with no `GOPRIVATE` resolves `v0.1.0` from the public proxy; it prints `tvt dev (commit none, built unknown)`, as docs/version.md says.

**Done when:** `v0.1.0-rc1` is tagged, and the install guide works on a clean machine.

## Before you start

Read `docs/tasks/README.md`, `docs/architecture.md` and ADRs 0003, 0006 and 0007 first. The only writes tvt makes are Git branches and PRs in mapped pipeline repos; every backend stays read-only.

Part of the MVP (S7–S12). The MVP is done when `v0.1.0-rc1` is tagged; on the lab, `tvt propose` opens a draft PR for a seeded drop, `tvt check` passes it and fails a PR that would break any hard keep or record, the PR leaves draft only after a recorded owner confirmation, and the next `tvt scan` records the measured saving in the ledger.

- Sprint 2 items 8–10 (more Grafana evidence, self-observability, `tvt init` and `SECURITY.md`) are due by this sprint.

## Must have (in this order)

1. **Supply chain:** reproducible builds verified in CI, cosign-signed releases, govulncheck, gitleaks, Dependabot, and a release checklist in `docs/`.
2. **`SECURITY.md`** (Sprint 2 item 10, if not done) and an install guide checked against a clean install: a fresh macOS user and a fresh Linux VM, where `tvt version` runs and the cosign check verifies `checksums.txt`. The HTML report is opened in a browser on both, not only checked for content.
3. **Docs for every command.**
4. **The README claim:** "Every signal tvt marks unread had no reader in your evidence window, and every gap is listed. If you find a reader we missed, that's a bug, and the benchmark gets a new case."
5. **Sensitive content note.** In the report, unread attributes whose names mark them as prompts, responses, emails or host paths are flagged beside their saving. tvt reads key names and sizes only, never values.
6. **tvt's own telemetry stays lean.** Signal names and query text stay out of tvt's telemetry by default (the spec's detail level). When opted in, attributes are capped at 512 characters with a truncated marker, and no per-scan or per-signal identifier goes on a metric, so a tvt scan of its own telemetry finds nothing to cut.
