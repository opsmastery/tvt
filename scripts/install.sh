#!/bin/sh
# Install tvt from a GitHub release, verified before it is installed.
#
#   curl -fsSL https://github.com/opsmastery/tvt/releases/latest/download/install.sh | sh
#
# What it does, in order (docs/install.md):
#   1. Picks the archive for this OS and architecture (Linux or macOS, amd64 or arm64).
#   2. Downloads it with checksums.txt and checksums.txt.sigstore.json.
#   3. If cosign is installed, checks that checksums.txt was signed by tvt's
#      release workflow. With TVT_VERIFY=strict, no cosign means no install.
#   4. Always checks the archive's SHA-256 against checksums.txt.
#   5. Installs tvt to /usr/local/bin if it can write there, else ~/.local/bin.
#      It never runs sudo.
#
# Settings, all optional, as environment variables (put them after the pipe:
# `curl ... | TVT_VERSION=0.1.0 sh`):
#   TVT_VERSION      a release, with or without the leading v (default: the latest)
#   TVT_INSTALL_DIR  where to put tvt (default: see 5 above)
#   TVT_VERIFY       auto (default): cosign if installed; strict: cosign required
#   TVT_BASE_URL     where the release files are (default: the GitHub release);
#                    for a mirror, or file:// for a local build

set -eu

REPO=opsmastery/tvt
IDENTITY='https://github.com/opsmastery/tvt/'
ISSUER=https://token.actions.githubusercontent.com

say() { printf 'tvt install: %s\n' "$*" >&2; }
die() { say "error: $*"; exit 1; }

command -v curl >/dev/null 2>&1 || die "curl is required"
command -v tar >/dev/null 2>&1 || die "tar is required"

verify=${TVT_VERIFY:-auto}
case $verify in
auto | strict) ;;
*) die "TVT_VERIFY must be auto or strict, not '$verify'" ;;
esac
if [ "$verify" = strict ] && ! command -v cosign >/dev/null 2>&1; then
	die "TVT_VERIFY=strict needs cosign: https://docs.sigstore.dev/cosign/system_config/installation/"
fi

case $(uname -s) in
Darwin) os=darwin ;;
Linux) os=linux ;;
*) die "no install script for $(uname -s): see https://github.com/$REPO/blob/main/docs/install.md" ;;
esac

case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) die "no build for $(uname -m): builds are amd64 and arm64" ;;
esac

version=${TVT_VERSION:-}
if [ -z "$version" ]; then
	# The latest release (never a pre-release) redirects to .../releases/tag/vX.Y.Z.
	# Following the redirect needs no API call, so no rate limit or token.
	url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest") ||
		die "can't reach github.com to find the latest release"
	case $url in
	*/releases/tag/v*) version=${url##*/tag/} ;;
	*) die "no stable release yet: set TVT_VERSION to a pre-release from https://github.com/$REPO/releases" ;;
	esac
fi
version=${version#v}
base=${TVT_BASE_URL:-https://github.com/$REPO/releases/download/v$version}
archive=tvt_${version}_${os}_${arch}.tar.gz

tmp=$(mktemp -d 2>/dev/null || mktemp -d -t tvt-install)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM

fetch() { curl -fsSL --proto '=https,file' -o "$tmp/$1" "$base/$1"; }

say "downloading tvt $version for $os/$arch"
fetch "$archive" || die "can't download $base/$archive (is $version a release?)"
fetch checksums.txt || die "can't download $base/checksums.txt"

# 3. The signature. Releases up to v0.1.0-rc1 have no bundle; they verify by
# hand with --certificate and --signature (docs/install.md).
have_bundle=no
fetch checksums.txt.sigstore.json 2>/dev/null && have_bundle=yes
if command -v cosign >/dev/null 2>&1 && [ $have_bundle = yes ]; then
	cosign verify-blob --bundle "$tmp/checksums.txt.sigstore.json" \
		--certificate-identity-regexp "$IDENTITY" \
		--certificate-oidc-issuer "$ISSUER" \
		"$tmp/checksums.txt" >/dev/null 2>"$tmp/cosign.err" || {
		cat "$tmp/cosign.err" >&2
		die "checksums.txt is not signed by tvt's release workflow: not installing"
	}
	say "signature verified: checksums.txt was signed by tvt's release workflow"
elif [ "$verify" = strict ]; then
	if [ $have_bundle = yes ]; then
		die "TVT_VERIFY=strict needs cosign: https://docs.sigstore.dev/cosign/system_config/installation/"
	fi
	die "TVT_VERIFY=strict, but $version has no checksums.txt.sigstore.json"
else
	say "signature not checked (no cosign; install it, or set TVT_VERIFY=strict to require it)"
fi

# 4. The checksum, always.
want=$(awk -v f="$archive" '$2 == f || $2 == "*" f { print $1; exit }' "$tmp/checksums.txt")
[ -n "$want" ] || die "$archive is not in checksums.txt"
if command -v sha256sum >/dev/null 2>&1; then
	got=$(sha256sum "$tmp/$archive" | awk '{ print $1 }')
elif command -v shasum >/dev/null 2>&1; then
	got=$(shasum -a 256 "$tmp/$archive" | awk '{ print $1 }')
else
	die "need sha256sum or shasum to check the download"
fi
[ "$got" = "$want" ] || die "$archive does not match checksums.txt (got $got, want $want): not installing"
say "checksum matches checksums.txt"

# 5. Install.
tar -xzf "$tmp/$archive" -C "$tmp" tvt || die "can't extract tvt from $archive"
dir=${TVT_INSTALL_DIR:-}
if [ -z "$dir" ]; then
	if [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
		dir=/usr/local/bin
	else
		dir=$HOME/.local/bin
	fi
fi
mkdir -p "$dir" || die "can't create $dir (set TVT_INSTALL_DIR)"
[ -w "$dir" ] || die "can't write to $dir (set TVT_INSTALL_DIR, or run as a user who can)"
# Copy next to the target, then rename, so a running tvt is never half-written.
if ! { cp "$tmp/tvt" "$dir/tvt.tmp.$$" && chmod 0755 "$dir/tvt.tmp.$$" && mv -f "$dir/tvt.tmp.$$" "$dir/tvt"; }; then
	rm -f "$dir/tvt.tmp.$$"
	die "can't install to $dir/tvt"
fi

installed=$("$dir/tvt" version) || die "$dir/tvt was installed but does not run"
say "installed $installed to $dir/tvt"
case ":$PATH:" in
*":$dir:"*) ;;
*) say "$dir is not on your PATH; add it: export PATH=\"$dir:\$PATH\"" ;;
esac
