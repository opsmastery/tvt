#!/usr/bin/env bash
# Local CI for this repo. Runs on this machine, not on a GitHub runner.
# Run it with `make ci` or scripts/ci.sh; the pre-push hook (if enabled) runs it too.
set -euo pipefail
cd "$(dirname "$0")/.."
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT
step() { printf '\n== %s\n' "$*"; }
need() { command -v "$1" >/dev/null 2>&1 || { echo "missing tool: $1 ($2)" >&2; exit 1; }; }

need go "https://go.dev/dl"
step "go version"; go version

step "lint";  make lint
step "race tests"; make race
step "build"; make build
step "smoke"; ./bin/tvt version

step "benchmark gate"; make bench

step "goreleaser config"
need goreleaser "brew install goreleaser"
goreleaser check

step "reproducible build (committed HEAD, two clones in different directories)"
need goreleaser "brew install goreleaser"
git clone -q . "$TMP/a"; mkdir -p "$TMP/b"; git clone -q . "$TMP/b/nested"
(cd "$TMP/a" && goreleaser build --snapshot --clean)
go clean -cache
(cd "$TMP/b/nested" && goreleaser build --snapshot --clean)
(cd "$TMP/a/dist" && find . -type f -name 'tvt*' | sort | xargs shasum -a 256) > "$TMP/a.sum"
(cd "$TMP/b/nested/dist" && find . -type f -name 'tvt*' | sort | xargs shasum -a 256) > "$TMP/b.sum"
cat "$TMP/a.sum"; diff "$TMP/a.sum" "$TMP/b.sum"

step "govulncheck"
need govulncheck "go install golang.org/x/vuln/cmd/govulncheck@latest"
govulncheck ./...

step "gitleaks (full history)"
need gitleaks "brew install gitleaks"
gitleaks git . --redact --verbose --exit-code 1

printf "\nlocal CI passed\n"
