<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/tvt-logo-dark.svg">
    <img src="docs/brand/tvt-logo-light.svg" alt="tvt" height="64">
  </picture>
</p>

# tvt: Telemetry Value Tracker

`tvt` finds the metrics, labels, log streams and span attributes that cost money but nobody uses. It then opens a pull request that drops, downsamples or reroutes them. It works across vendors and keeps humans in charge of every change.

- **Measure use.** Reads dashboards, alert and recording rules, and query logs to build a usage graph.
- **Price it.** Attaches ingest and storage cost to every series and stream, using your own price card.
- **Act on it.** Generates OTel Collector or Prometheus relabel config as a PR. `tvt check` blocks any change that would break an alert, SLO or viewed dashboard.

Every signal tvt marks unread had no reader in your evidence window, and every gap is listed. If you find a reader we missed, that's a bug, and the benchmark gets a new case.

> Status: v0.1.0, the first release (see [releases](https://github.com/opsmastery/tvt/releases) for the latest). Works on Prometheus (also behind Thanos Query Frontend), Mimir, Loki and Grafana (OSS and Cloud), and writes changes for Prometheus, Alloy, the OpenTelemetry Collector and Fluent Bit. See [docs/ROADMAP.md](docs/ROADMAP.md).
>
> Dynatrace is early and only in the v0.2.0 pre-releases, not in a stable release yet. Use `v0.2.0-rc3` or later ([install a pre-release](docs/install.md#quick-install-linux-and-macos) with `TVT_VERSION`). `tvt scan --source dynatrace` reads metric keys and their readers on a platform token ([dynatrace.md](docs/dynatrace.md)). With a Dynatrace price card it estimates what each key costs and checks the total against Dynatrace's billing events. It also shows what each bucket, host and query was billed, and asks about a log bucket nothing read. It reads no log or span content, sends no billed query unless you ask for one with `--deep` and a scan budget, and applies no change. Datadog is read by `tvt usage` only.

## Install

On Linux or macOS, `curl -fsSL https://github.com/opsmastery/tvt/releases/latest/download/install.sh | sh` downloads the latest release, checks its checksum (and its signature, when cosign is installed) and puts `tvt` on your PATH. To do it by hand, see [docs/install.md](docs/install.md). Or, with Go 1.27+, `go install github.com/opsmastery/tvt/cmd/tvt@latest`.

To see a report before you connect anything, use the sample scan in the release archive. It needs no backend, no token and no network ([docs/install.md](docs/install.md#4-first-run-without-a-backend)):

```sh
tvt report --db sample/tvt.db                           # report.html and report.json
tvt why --db sample/tvt.db shop_cart_operations_total
```

## Commands

| Command | What it does | Docs |
| --- | --- | --- |
| `tvt init` | Tests each backend's access and logs, then writes `tvt.yaml`. Read-only | [init.md](docs/init.md) |
| `tvt scan` | Builds the usage graph from your backends and logs. Read-only | [scan.md](docs/scan.md) |
| `tvt report` | The ranked savings report, HTML and JSON, with every gap listed | [report.md](docs/report.md) |
| `tvt why <signal>` | Every reader of one signal, and the evidence | [why.md](docs/why.md) |
| `tvt propose` | Config changes as a patch per pipeline repo, or a draft PR | [propose.md](docs/propose.md) |
| `tvt check` | The CI gate: refuses a change that breaks an alert, SLO, viewed dashboard or record | [check.md](docs/check.md) |
| `tvt confirm` | Records an owner's confirm, dismiss or keep on the PR | [confirm.md](docs/confirm.md) |
| `tvt usage` | Writes when each Datadog monitor, dashboard and SLO was last used, or each Dynatrace dashboard was last opened, for `opsmk prune` | [usage.md](docs/usage.md) |
| `tvt pricecard import` | Reads your negotiated Dynatrace rate card from the Account Management API and writes it as a price card | [pricecard.md](docs/pricecard.md#dynatrace) |
| `tvt version` | The version, commit and build date | [version.md](docs/version.md) |

```sh
tvt init --grafana https://grafana.example.com --prom https://prometheus.example.com --loki https://loki.example.com
tvt scan --config tvt.yaml --grafana https://grafana.example.com --prom https://prometheus.example.com --loki https://loki.example.com
tvt report                                              # report.html and report.json
tvt why shop_cart_operations_total
tvt propose --config tvt.yaml --checkout github.com/acme/pipes=../pipes
tvt check --base origin/main                            # in the pipeline repo's CI
```

Credentials come from the environment (`TVT_GRAFANA_TOKEN`, `TVT_PROM_TOKEN`, `TVT_LOKI_TOKEN`, `GITHUB_TOKEN`), never from flags, and only go over https or to a loopback host. tvt never writes to a backend: its only writes are Git branches and draft PRs in the repos you map (GITHUB_TOKEN: contents and pull requests write on those repos, see [docs/propose.md](docs/propose.md)). See [SECURITY.md](SECURITY.md).

## Develop

Requires Go 1.27+.

```sh
make            # lint, test, build -> bin/tvt
make race       # tests with the race detector
```

Collector tests run against recorded API responses in `testdata/lab/` through `internal/testutil`, which fails any test that sends a write or a query. The golden tests in `cmd/tvt` check scan output against tvt-lab's `ground-truth.yaml`. CI also checks that builds are reproducible, runs `goreleaser check`, govulncheck and gitleaks, and Dependabot proposes updates weekly.

To scan Mimir instead, start the lab with `make up-mimir` and pass `--mimir http://localhost:9009` in place of `--prom`.

### Releases

A `v*` tag builds reproducible archives for Linux, macOS and Windows (amd64 and arm64) with goreleaser and signs `checksums.txt` with cosign (keyless). Tags with a suffix such as `v0.1.0-rc1` publish a pre-release. The checklist is [docs/release.md](docs/release.md).

Run it against [tvt-lab](../tvt-lab), a Podman Grafana stack seeded with known waste and known dependencies:

```sh
(cd ../tvt-lab && make export-logs)   # copies query.log and grafana.log* to ../tvt-lab/lab-logs
./bin/tvt scan --grafana http://localhost:3000 --prom http://localhost:9090 --loki http://localhost:3100 \
  --prom-query-log ../tvt-lab/lab-logs/query.log --grafana-log '../tvt-lab/lab-logs/grafana.log*'
```

The lab's logs cover only the time it has run, so a fresh lab's candidates are held until the logs cover 90% of the window. To see recommendations sooner, pass a `--config` file with a lower `min_coverage`.

Tokens (`TVT_GRAFANA_TOKEN`, `TVT_PROM_TOKEN`, `TVT_LOKI_TOKEN`) are only sent over https, or over http to a loopback host such as the lab. For any other plain-http URL, `tvt scan` exits with a usage error unless you pass `--allow-insecure-token`.

## Layout

| Path | What |
| --- | --- |
| `cmd/tvt` | CLI entry point |
| `pkg/collect` | Read-only backend interfaces; one subpackage per backend |
| `pkg/parse` | PromQL / LogQL reference extraction |
| `pkg/graph` | Usage graph model and SQLite schema |
| `pkg/scan` | Collector output to graph rows (I/O-free) |
| `pkg/store` | SQLite usage graph store |
| `pkg/cost` | Price card and cost model |
| `pkg/score` | Value scoring, shared with Legacy Bridge |
| `pkg/propose` | Config generation |
| `pkg/check` | Pre-merge safety gate |
| `pkg/report` | JSON and HTML report |
| `pkg/vcs` | GitHub / GitLab PRs |
| `docs/adr` | Architecture decisions |

## License

Apache 2.0
