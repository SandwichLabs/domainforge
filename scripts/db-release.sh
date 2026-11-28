#!/usr/bin/env bash
# task db:release: publish a schema database to the repository's db-v1
# GitHub release (docs/schema-db.md, Publishing a database). From the
# maintainer's machine, with gh signed in with write access.
#
#   MODEL=path/to/model.gguf   build with tools/dbbuild against the release's manifest
#   FROM=DIR                   publish DIR/v1/manifest.json and its .db.zst files as they are
#   FIRST=1                    create the release when it does not exist
#   EMBED_URL=…                dbbuild's embeddings server (MODEL only)
#
# The steps: 1. read the base manifest (a missing release fails unless
# FIRST=1; a missing manifest always fails); 2. build, or check FROM keeps
# every base database; 3. upload only the database files the release lacks
# (never --clobber); 4. re-read the manifest, stop if it changed, upload the
# new one with --clobber (restoring the base on failure); 5. pull what was
# published into a scratch data directory through github://.
#
# The base manifest is kept in KEEP_DIR/release-base-<time>/manifest.json
# (dist/ by default), outside OUT, which each run clears; the script never
# deletes it, and every recovery message names it.
#
# Seams for scripts/scripts-test.sh: GH (gh), DOMAINFORGE (the built binary),
# DBBUILD (go run ./tools/dbbuild), REPO, OUT, KEEP_DIR. Never set -x: the verify pull
# carries a token in its environment.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
GH=${GH:-gh}
DOMAINFORGE=${DOMAINFORGE:-$ROOT/dist/domainforge}
DBBUILD=${DBBUILD:-go run ./tools/dbbuild}
REPO=${REPO:-SandwichLabs/domainforge}
TAG=db-v1
OUT=${OUT:-$ROOT/dist/release}
KEEP_DIR=${KEEP_DIR:-$ROOT/dist}
MODEL=${MODEL:-}
FROM=${FROM:-}
FIRST=${FIRST:-}
EMBED_URL=${EMBED_URL:-}

die() {
	echo "db-release: $*" >&2
	exit 1
}
say() { echo "db-release: $*" >&2; }

command -v jq >/dev/null || die "jq is required"
if [[ -n $MODEL && -n $FROM ]] || [[ -z $MODEL && -z $FROM ]]; then
	die "set exactly one of MODEL=path/to/model.gguf (build) or FROM=DIR (publish DIR/v1 as it is)"
fi
[[ $REPO =~ ^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$ ]] || die "REPO must be OWNER/REPO"

rm -rf "$OUT"
mkdir -p "$OUT/base" "$OUT/new" "$OUT/check"

# gh_api PATH...: gh api's output on stdout; exit 4 on a 404 (only that is
# "missing"), 1 on any other failure.
gh_api() {
	local err=$OUT/gh-api.err rc=0
	"$GH" api "$@" 2>"$err" || rc=$?
	if [[ $rc == 0 ]]; then return 0; fi
	if grep -q 'HTTP 404' "$err"; then return 4; fi
	cat "$err" >&2
	return 1
}

# kept_hint: where earlier runs kept their base manifests, for a message.
kept_hint() {
	local last
	last=$(ls -d "$KEEP_DIR"/release-base-*/manifest.json 2>/dev/null | sort | tail -1 || true)
	if [[ -n $last ]]; then
		echo "if a publish failed after deleting it, restore the base it kept: $GH release upload $TAG --repo $REPO $last --clobber"
	else
		echo "no kept base manifest is in $KEEP_DIR"
	fi
}

# uploaded RELEASE_ID: the names of the release's uploaded assets, one a line.
uploaded() {
	gh_api --paginate "repos/$REPO/releases/$1/assets" >"$OUT/assets.json" || die "cannot list the assets of release $TAG"
	jq -r '.[] | select(.state == "uploaded") | .name' "$OUT/assets.json"
}

# --- 1. The base manifest.
rc=0
gh_api "repos/$REPO/releases/tags/$TAG" >"$OUT/release.json" || rc=$?
base=$OUT/base/manifest.json
create=0
if [[ $rc == 4 ]]; then
	[[ $FIRST == 1 ]] || die "$REPO has no release $TAG; FIRST=1 creates it (for the very first publish only)"
	create=1 # just before the first upload, once the build and checks pass
	have_base=0
	id=
elif [[ $rc != 0 ]]; then
	die "cannot read release $TAG of $REPO (not a 404, so not treated as missing)"
else
	have_base=1
	id=$(jq -r '.id' "$OUT/release.json")
	[[ $id =~ ^[0-9]+$ ]] || die "release $TAG has no numeric id"
fi
kept=
if [[ $have_base == 1 ]]; then
	uploaded "$id" >"$OUT/have.txt"
	if ! grep -qx 'manifest.json' "$OUT/have.txt"; then
		die "release $TAG has no uploaded manifest.json; refusing to publish a manifest that would drop its databases ($(kept_hint); otherwise a publish may be replacing it: run again)"
	fi
	"$GH" release download "$TAG" --repo "$REPO" --pattern manifest.json --dir "$OUT/base" ||
		die "cannot download the base manifest"
	jq -e '.databases | type == "array"' "$base" >/dev/null || die "the base manifest does not read"
	kept=$KEEP_DIR/release-base-$(date -u +%Y%m%dT%H%M%SZ)-$$/manifest.json
	mkdir -p "$(dirname "$kept")"
	cp "$base" "$kept"
	say "base manifest: $(jq -r '[.databases[].schemaorg_version] | join(", ")' "$base") (kept in $kept)"
fi

# --- 2. The new manifest.
if [[ -n $MODEL ]]; then
	basearg=$base
	[[ $have_base == 1 ]] || basearg=$OUT/base/none.json # missing: no base
	(cd "$ROOT" && $DBBUILD -out "$OUT/build" ${EMBED_URL:+-embed-url "$EMBED_URL"} -model "$MODEL" -base-manifest "$basearg")
	files=$OUT/build/v1
else
	files=$FROM/v1
	[[ -f $files/manifest.json ]] || die "$files/manifest.json does not exist"
	if [[ $have_base == 1 ]]; then
		dropped=$(jq -r --slurpfile new "$files/manifest.json" '
			.databases[] | . as $b
			| select([$new[0].databases[] | select(.path == $b.path and .sha256 == $b.sha256)] | length == 0)
			| "\(.schemaorg_version) \(.path)"' "$base")
		[[ -z $dropped ]] || die "FROM's manifest does not list every published database (same path and SHA-256); missing: $dropped"
	fi
fi
cp "$files/manifest.json" "$OUT/new/manifest.json"
new=$OUT/new/manifest.json
jq -e '.databases | type == "array" and length > 0' "$new" >/dev/null || die "the new manifest lists no databases"
if jq -r '.databases[].path' "$new" | grep -Ev '^[A-Za-z0-9._-]+$' | grep -q . ||
	jq -r '.databases[].path' "$new" | grep -q '\.\.'; then
	die "the new manifest has a path that is not a plain asset name"
fi

# --- 3. Upload the database files the release lacks, never replacing one.
# First check every entry: one the new manifest adds over the base must be
# a local file with its SHA-256 (even when an asset of that name exists),
# and must not reuse a base entry's name with another SHA-256.
if [[ -n $id ]]; then uploaded "$id" >"$OUT/have.txt"; else : >"$OUT/have.txt"; fi
[[ $have_base == 1 ]] || echo '{"databases":[]}' >"$base"
todo=()
published=()
while IFS=$'\t' read -r version path sha; do
	inbase=$(jq -r --arg p "$path" '[.databases[] | select(.path == $p) | .sha256] | first // ""' "$base")
	if [[ -n $inbase && $inbase != "$sha" ]]; then
		die "$path is published with SHA-256 $inbase, but the new manifest says $sha"
	fi
	f=$files/$path
	if [[ -z $inbase ]]; then
		[[ -f $f ]] || die "$path is new but not in $files"
		got=$(sha256sum "$f" | cut -d' ' -f1)
		[[ $got == "$sha" ]] || die "$f has SHA-256 $got, but the manifest says $sha"
		published+=("$version")
	fi
	if grep -qxF -- "$path" "$OUT/have.txt"; then
		say "$path is published already"
		continue
	fi
	[[ -f $f ]] || die "$path is neither in release $TAG nor in $files"
	got=$(sha256sum "$f" | cut -d' ' -f1)
	[[ $got == "$sha" ]] || die "$f has SHA-256 $got, but the manifest says $sha"
	todo+=("$f")
done < <(jq -r '.databases[] | [.schemaorg_version, .path, .sha256] | @tsv' "$new")
if [[ $create == 1 ]]; then
	say "creating release $TAG (not marked latest)"
	"$GH" release create "$TAG" --repo "$REPO" --title "Schema database (format v1)" --latest=false \
		--notes "The schema.org database for domainforge db pull (db.url github://$REPO). Published by task db:release; never edit by hand." >/dev/null
	gh_api "repos/$REPO/releases/tags/$TAG" >"$OUT/release.json" || die "cannot read release $TAG after creating it"
	id=$(jq -r '.id' "$OUT/release.json")
	[[ $id =~ ^[0-9]+$ ]] || die "release $TAG has no numeric id"
fi
for f in "${todo[@]}"; do
	say "uploading $(basename "$f")"
	"$GH" release upload "$TAG" --repo "$REPO" "$f" || die "uploading $(basename "$f") failed; the manifest was not changed (a failed upload can leave a starter asset of that name: delete it on GitHub, then run again)"
done

# --- 4. The manifest, last, if nobody else published meanwhile.
if [[ $have_base == 1 ]]; then
	"$GH" release download "$TAG" --repo "$REPO" --pattern manifest.json --dir "$OUT/check" ||
		die "cannot download the manifest again to check it"
	cmp -s "$base" "$OUT/check/manifest.json" ||
		die "the release's manifest changed since this run read it (another publish ran meanwhile); run again"
else
	uploaded "$id" >"$OUT/have.txt"
	! grep -qx 'manifest.json' "$OUT/have.txt" ||
		die "a manifest.json appeared on the new release (another publish ran meanwhile); run again"
fi
say "uploading manifest.json"
if ! "$GH" release upload "$TAG" --repo "$REPO" "$new" --clobber; then
	if [[ $have_base == 1 ]]; then
		say "the manifest upload failed; restoring the base manifest"
		if ! "$GH" release upload "$TAG" --repo "$REPO" "$kept" --clobber; then
			say "restoring failed too; restore it by hand (the kept base is never deleted):"
			echo "  $GH release upload $TAG --repo $REPO $kept --clobber" >&2
		fi
	fi
	die "the manifest upload failed"
fi

# --- 5. Pull what was published, through github://, into a scratch data
# directory with no user config.
if [[ ${#published[@]} == 0 ]]; then
	published=("$(jq -r '.latest' "$new")")
fi
token=${GH_TOKEN:-${GITHUB_TOKEN:-}}
if [[ -z $token ]]; then
	token=$("$GH" auth token --hostname github.com 2>/dev/null) || token=
fi
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
for v in "${published[@]}"; do
	say "checking: db pull --version $v from github://$REPO"
	(cd "$scratch" && env -u DOMAINFORGE_CONFIG -u GITHUB_TOKEN \
		HOME="$scratch" XDG_CONFIG_HOME="$scratch/config" XDG_DATA_HOME="$scratch/data" XDG_CACHE_HOME="$scratch/cache" \
		DOMAINFORGE_DB_URL="github://$REPO" DOMAINFORGE_DB_DIR="$scratch/db" GH_TOKEN="$token" \
		"$DOMAINFORGE" db pull --version "$v") || {
		if [[ -n $kept ]]; then
			say "the new manifest is live; to roll back to the base manifest:"
			echo "  $GH release upload $TAG --repo $REPO $kept --clobber" >&2
		else
			say "the new manifest is live and there was none before; to withdraw it, delete the manifest.json asset of release $TAG on GitHub"
		fi
		die "the check pull of $v failed"
	}
done
say "published $(jq -r '[.databases[].schemaorg_version] | join(", ")' "$new") to $REPO release $TAG"
