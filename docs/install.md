# Install

tvt is one static binary for Linux, macOS and Windows (amd64 and arm64). Download a release, verify it, then run it.

## Quick install (Linux and macOS)

```sh
curl -fsSL https://github.com/opsmastery/tvt/releases/latest/download/install.sh | sh
```

The script (`scripts/install.sh`, shipped with every release and covered by its signed `checksums.txt`) does steps 1 to 3 below: it downloads the archive for your machine, checks the cosign signature if `cosign` is installed, always checks the SHA-256, and installs `tvt` to `/usr/local/bin` if you can write there, else `~/.local/bin`. It never runs `sudo`. Settings go after the pipe:

```sh
curl -fsSL https://github.com/opsmastery/tvt/releases/latest/download/install.sh | TVT_VERIFY=strict sh
```

| Variable | Default | |
| --- | --- | --- |
| `TVT_VERSION` | the latest release | a release such as `0.1.2` (pre-releases only this way) |
| `TVT_INSTALL_DIR` | `/usr/local/bin` if writable, else `~/.local/bin` | where `tvt` goes |
| `TVT_VERIFY` | `auto`: the signature is checked when `cosign` is installed | `strict`: no `cosign`, no install |
| `TVT_BASE_URL` | the GitHub release | a mirror, or `file://` for a local build |

To read the script before it runs, download it first:

```sh
curl -fsSLO https://github.com/opsmastery/tvt/releases/latest/download/install.sh
less install.sh
sh install.sh
```

Or do it by hand, as below.

## 1. Download

Pick the archive for your machine from the [releases page](https://github.com/opsmastery/tvt/releases), or fetch it with `curl` (no GitHub login needed):

```sh
VERSION=0.1.2              # the tag without its leading v
OS=darwin                  # or linux
ARCH=arm64                 # or amd64
BASE=https://github.com/opsmastery/tvt/releases/download/v$VERSION
for f in "tvt_${VERSION}_${OS}_${ARCH}.tar.gz" checksums.txt checksums.txt.sigstore.json; do
  curl -fsSLO "$BASE/$f"
done
```

With the [GitHub CLI](https://cli.github.com/) signed in, `gh` does the same:

```sh
gh release download "v$VERSION" --repo opsmastery/tvt \
  --pattern "tvt_${VERSION}_${OS}_${ARCH}.tar.gz" \
  --pattern 'checksums.txt*'
```

You now have the archive, `checksums.txt` and `checksums.txt.sigstore.json` (the signature and its certificate in one Sigstore bundle). Releases up to v0.1.0-rc1 have `checksums.txt.sig` and `checksums.txt.pem` instead; verify those with `--certificate checksums.txt.pem --signature checksums.txt.sig` in place of `--bundle`.

## 2. Verify

Install [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) (`brew install cosign` on macOS, or the single binary for your platform from its [releases](https://github.com/sigstore/cosign/releases)). Check that `checksums.txt` was signed by this repository's release workflow, then that the archive matches it:

```sh
cosign verify-blob --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp 'https://github.com/opsmastery/tvt/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
# Verified OK

shasum -a 256 --ignore-missing -c checksums.txt     # macOS
sha256sum --ignore-missing -c checksums.txt         # Linux
# tvt_0.1.2_darwin_arm64.tar.gz: OK
```

Stop if either check fails: the archive isn't the one the release workflow built.

Builds are reproducible, so you can also rebuild a tag yourself and compare. On a clean checkout of the tag, `goreleaser build --clean --single-target` (no `--snapshot`, so the version matches) writes a binary under `dist/` with the same SHA-256 as the `tvt` inside the release archive. Use the Go version in `go.mod`.

## 3. Install

```sh
tar -xzf "tvt_${VERSION}_${OS}_${ARCH}.tar.gz" tvt
sudo install -m 0755 tvt /usr/local/bin/tvt    # or anywhere on your PATH
tvt version
# tvt 0.1.2 (commit abc1234, built 2026-12-15T10:00:00Z)
```

Without admin rights, install it in your home directory instead, and add that directory to your PATH if it isn't there:

```sh
mkdir -p ~/.local/bin && install -m 0755 tvt ~/.local/bin/tvt
export PATH="$HOME/.local/bin:$PATH"           # add to ~/.zshrc or ~/.bashrc to keep it
```

On macOS, a file downloaded with a browser is quarantined and Gatekeeper refuses the unsigned binary. Files fetched with `gh` or `curl` aren't. For a browser download, after verifying it:

```sh
xattr -d com.apple.quarantine tvt
```

On Windows, unzip `tvt_${VERSION}_windows_amd64.zip` and run `tvt.exe version`. Verify with `cosign` the same way, and `Get-FileHash -Algorithm SHA256` for the archive.

From source, with Go 1.27 or later: `go install github.com/opsmastery/tvt/cmd/tvt@latest` (the version shows as `dev`).

## 4. First run without a backend

Every release archive from v0.2.0-rc3 on holds a sample scan, `sample/tvt.db`, so the first report needs no backend, no token and no network. The latest full release, v0.1.2, has none, and its `tvt` is too old to read the sample. Until v0.2.0 ships, do steps 1 to 3 again with `VERSION=0.2.0-rc3`, so the archive and the installed `tvt` are both that release. Then unpack the `sample` folder and run:

```sh
tar -xzf "tvt_${VERSION}_${OS}_${ARCH}.tar.gz" sample
tvt report --db sample/tvt.db
tvt why --db sample/tvt.db shop_cart_operations_total
```

On Windows the `sample` folder comes out with the rest when you unzip the archive. Run the same two commands with `tvt.exe` from the unzipped folder.

`tvt report` writes `report.html` and `report.json` in the current folder, and `tvt why` shows every reader of one metric with the evidence behind it. The quick install keeps only the binary, so download the archive as in step 1 to get the sample. Until v0.2.0 ships, the quick install also needs `TVT_VERSION=0.2.0-rc3` to install a `tvt` that reads it.

The sample is a scan of [tvt-lab](https://github.com/opsmastery/tvt-lab), built by the release from recorded answers at a fixed scan time. Its logs cover less than 1% of the scan window and the report says so, so read it as an example of the report, not as a result. `sample/README.md` in the archive says more.

## 5. First run on your stack

tvt needs read access to Grafana and to your metrics or logs backend. Tokens come from the environment, never from flags. `tvt init` checks the access and the logs first ([init.md](init.md)):

```sh
export TVT_GRAFANA_TOKEN=...      # Grafana service account, Viewer role
tvt init --grafana https://grafana.example.com --prom https://prometheus.example.com
tvt scan --config tvt.yaml --grafana https://grafana.example.com --prom https://prometheus.example.com
tvt report --html report.html --json report.json
open report.html                  # macOS; xdg-open on Linux
```

The report is one self-contained HTML file with no scripts or external assets. See [scan.md](scan.md) for the evidence a scan reads and [report.md](report.md) for what the report shows.

To try a live scan without your own stack, run [tvt-lab](https://github.com/opsmastery/tvt-lab), a local Grafana stack seeded with known waste and known readers.

## Uninstall

```sh
sudo rm /usr/local/bin/tvt
```

tvt keeps nothing outside the files you name: the scan database (`tvt.db` by default) and the reports.
