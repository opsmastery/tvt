# Release checklist

A `v*` tag runs `.github/workflows/release.yml`: lint, the race suite, then goreleaser builds archives for Linux, macOS and Windows (amd64 and arm64), writes `checksums.txt`, signs it with cosign (keyless, through the workflow's GitHub OIDC identity) into `checksums.txt.sigstore.json` and publishes the GitHub release. A tag with a suffix (`v0.1.0-rc1`) publishes a pre-release.

## Before the tag

1. **main is green.** Every job on the last main commit passed: `test`, `benchmark`, `reproducible`, `release-config`, `vulncheck`, `secrets`, and `release-dry-run` on the last PR that touched the release path.
2. **No open Dependabot or govulncheck finding** that affects a shipped package. Merge or dismiss each with a reason.
3. **The benchmark baseline is current.** `make bench` passes, and any change to `testdata/bench/baseline.json` since the last tag was reviewed on purpose.
4. **The live lab agrees.** On the Mac mini, `./scripts/lab-pr.sh patch` runs a scan, a report and a propose against the lab without error, and `tvt check` passes the patch. Note anything new in its gaps.
5. **Docs match the binary.** Every command's `-h` matches its page in `docs/` (init, scan, report, why, propose, check, confirm, version), and the README's command list is current.
6. **The schema is frozen.** If `SchemaVersion` moved since the last tag, `pkg/store/testdata/schema/vN.sql` exists and the upgrade test passes from the previous release's version.
7. **Release notes.** Write the highlights, any schema upgrade, and any change to what tvt reads (a new query, endpoint or log) at the top of the release, since goreleaser's changelog is commit titles only.
8. **The changelog is current.** `CHANGELOG.md` has a section for the new version, dated, with what was under Unreleased, and the compare links at the bottom are updated.
9. **The clean install check passes on a local build.** See [Clean install check](#clean-install-check). The release files do not exist before the tag, so this run uses a local build of the commit you are about to tag.

## Tag

```sh
git checkout main && git pull --ff-only
git tag -a v0.1.0-rc1 -m "v0.1.0-rc1"
git push origin v0.1.0-rc1
gh run watch "$(gh run list --workflow release --limit 1 --json databaseId -q '.[0].databaseId')"
```

Never move or reuse a tag. A bad release gets a new tag (`-rc2`), and the bad one is marked in its notes.

A stable tag can go on a release candidate's commit (`v0.1.0` on `v0.1.0-rc4`'s): the workflow passes the pushed tag to goreleaser as `GORELEASER_CURRENT_TAG`, so it builds that tag and not the other one on the commit. A tag runs the workflow from its own commit, so this holds only for commits after rc4; on rc4's commit or earlier, a stable tag would rebuild the rc.

## After the tag

The workflow publishes the release as soon as it is built. It is not a draft, so every check below runs on a release that is already public. If one fails, cut a new tag and mark the bad release in its notes.

1. **Run the clean install check on the release's files**, first of all. See [Clean install check](#clean-install-check). Paste its output into the sprint's task doc.
2. **Verify the release as a user would**, following [install.md](install.md) on a clean machine for each OS you claim: a fresh macOS user and a fresh Linux VM.
   - `cosign verify-blob` on `checksums.txt` prints `Verified OK`.
   - `sha256sum --ignore-missing -c checksums.txt` passes for the archive.
   - `tvt version` prints the tag and commit.
   - The install script installs the tag: `curl -fsSL https://github.com/opsmastery/tvt/releases/download/<tag>/install.sh | TVT_VERSION=<tag> TVT_VERIFY=strict sh` (and, for a stable release, the `releases/latest` one-liner from install.md).
   - Scan the lab, write `report.html`, and open it in a browser. Look at it; don't only grep it.
3. **Reproduce one binary.** On a clean checkout of the tag, `goreleaser build --clean --single-target` gives the same SHA-256 as the `tvt` in that platform's release archive.
4. **Record it.** Note the machines, OS versions and results in the sprint's task doc.

## Clean install check

The check answers one question: can a person install this release with the release files and [install.md](install.md), and nothing else? It is run by someone, or by a run, that did not write the release. It has two stages.

1. **Download, with the network on.** Fetch the archive for the platform, `install.sh`, `checksums.txt` and `checksums.txt.sigstore.json` from the release. Verify the signature and the checksums as in [install.md](install.md#2-verify), `install.sh` included. A release with no signature fails here.
2. **Run, with no network.** Start a new container from a plain base image pinned by digest that has `curl` and `tar`, with `--network none` and only the downloaded files mounted read-only. Mount no clone of this repository. In it, install with the release's own script, ask every command for its help, and do the first run without a backend from [install.md](install.md#4-first-run-without-a-backend):

   ```sh
   docker run --rm --network none -v "$PWD/files":/dl:ro -w /tmp buildpack-deps@sha256:<digest> sh -ec '
     TVT_VERSION=<tag> TVT_BASE_URL=file:///dl TVT_INSTALL_DIR=/usr/local/bin sh /dl/install.sh
     tvt version
     for c in init scan report why propose check confirm usage pricecard version; do tvt "$c" -h >/dev/null; done
     tar -xzf /dl/tvt_<version>_linux_<arch>.tar.gz sample
     tvt report --db sample/tvt.db
     tvt why --db sample/tvt.db shop_cart_operations_total'
   ```

   Take the command list from `tvt -h`, so a new command is not missed.

The check passes only when every command exits 0, `tvt version` prints the tag, and `tvt report` writes `report.html` and `report.json` with at least one recommendation. If the install needs a file or a tool that [install.md](install.md) does not name, it fails: fix the docs or the release, never the check.

Run it twice. Before the tag, on a local build: `goreleaser release --snapshot --clean --skip=sign` writes the archives and `checksums.txt` into `dist/`, and `scripts/install.sh` is copied next to them. The signature step is left out and said so. After the tag, on the release's files.

Limits:

- **It does not run a scan.** A scan needs Grafana and a metrics or logs backend, and tvt-lab needs its own stack. The check runs the report and `tvt why` on the sample scan in the archive, which the release built from recorded answers. The lab scan in step 2 above is still the proof that a scan works.
- **Releases up to `v0.2.0-rc2` have no sample scan.** On those the check stops at install, version and help, and its result is "not runnable", not "pass".
- A container checks the Linux archives only. macOS and Windows are checked by hand, as step 2 says.

Checked on `v0.2.0-rc2` on 2026-12-28, for linux/arm64 and linux/amd64 (emulated): the signature and both checksums verify, `install.sh` installs from the downloaded files with no network, `tvt version` prints `0.2.0-rc2`, and all 10 commands answer `-h`. The same steps pass on a local snapshot build of main.
