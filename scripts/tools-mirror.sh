#!/usr/bin/env bash
# task tools:mirror: upload the pinned tla2tools.jar to this repository's
# release tools-v1, where tools/tlarun downloads it from (issue #117:
# upstream's v1.8.0 replaces its asset in place, so the pinned build is
# kept here). From the maintainer's machine, with gh signed in with write
# access.
#
#   JAR=path                   the jar to upload (default: the shared cache,
#                              then data/tla/tla2tools.jar, the first with
#                              the pinned SHA-256)
#   FIRST=1                    create the release when it does not exist
#
# The jar must have the SHA-256 tools/tlarun/jar.go pins (jarSHA256); any
# other is refused. An asset already there is left alone (never --clobber):
# the pin says what it must be, and tlarun checks it on every download.
# The release is created with --latest=false, so db-v1 stays the latest.
#
# Seams for scripts/scripts-test.sh: GH (gh), REPO, PIN_FILE (the Go file
# holding jarSHA256), CACHE_DIR (the user cache directory).
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
GH=${GH:-gh}
REPO=${REPO:-SandwichLabs/domainforge}
TAG=tools-v1
ASSET=tla2tools.jar
PIN_FILE=${PIN_FILE:-$ROOT/tools/tlarun/jar.go}
FIRST=${FIRST:-}
JAR=${JAR:-}

die() {
	echo "tools-mirror: $*" >&2
	exit 1
}

sha256() {
	if command -v sha256sum >/dev/null; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

pin=$(sed -n 's/^[[:space:]]*jarSHA256[[:space:]]*=[[:space:]]*"\([0-9a-f]\{64\}\)"$/\1/p' "$PIN_FILE")
[[ ${#pin} == 64 ]] || die "no jarSHA256 = \"<64 hex digits>\" in $PIN_FILE"

if [[ -z $JAR ]]; then
	cache=${CACHE_DIR:-${XDG_CACHE_HOME:-}}
	if [[ -z $cache ]]; then
		if [[ $(uname -s) == Darwin ]]; then cache=$HOME/Library/Caches; else cache=$HOME/.cache; fi
	fi
	for c in "$cache/domainforge-tla/$pin/$ASSET" "$ROOT/data/tla/$ASSET"; do
		if [[ -f $c && $(sha256 "$c") == "$pin" ]]; then
			JAR=$c
			break
		fi
	done
	[[ -n $JAR ]] || die "no $ASSET with the pinned SHA-256 $pin in $cache/domainforge-tla/$pin/ or data/tla/: set JAR=path to one"
fi
[[ -f $JAR ]] || die "JAR=$JAR is not a file"
got=$(sha256 "$JAR")
[[ $got == "$pin" ]] || die "$JAR has SHA-256 $got, not the pinned $pin (tools/tlarun/jar.go): refusing to mirror it"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
err=$tmp/gh.err
if ! "$GH" release view "$TAG" --repo "$REPO" --json tagName >/dev/null 2>"$err"; then
	if ! grep -qi 'not found' "$err"; then
		cat "$err" >&2
		die "cannot read the release $TAG of $REPO"
	fi
	[[ $FIRST == 1 ]] || die "$REPO has no release $TAG: run with FIRST=1 to create it"
	"$GH" release create "$TAG" --repo "$REPO" --latest=false --title "Pinned tools" \
		--notes "Exact copies of the build tools this repository pins by SHA-256 (tools/tlarun/jar.go). $ASSET: TLC2 2026.11.19 (rev bc1b506), SHA-256 $pin." ||
		die "cannot create the release $TAG"
fi
names=$("$GH" release view "$TAG" --repo "$REPO" --json assets --jq '.assets[].name') || die "cannot list the assets of $TAG"
if grep -qxF "$ASSET" <<<"$names"; then
	echo "tools-mirror: $REPO's release $TAG already has $ASSET; nothing to do (tlarun checks its SHA-256 on every download)"
	exit 0
fi
# The asset's name is the file's: upload a copy named $ASSET.
cp "$JAR" "$tmp/$ASSET"
"$GH" release upload "$TAG" "$tmp/$ASSET" --repo "$REPO" || die "cannot upload $JAR to $TAG"
echo "tools-mirror: uploaded $JAR (SHA-256 $pin) to $REPO's release $TAG as $ASSET"
