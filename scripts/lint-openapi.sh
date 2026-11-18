#!/bin/sh
# Phase 5 exit test: the generated OpenAPI passes a third-party linter
# (Redocly CLI, recommended ruleset; rules turned off are in
# scripts/redocly.yaml with reasons), for the committed checkout output and
# for each setting variant, generated into a copy of the example.
#
# Usage: scripts/lint-openapi.sh [path/to/domainforge]   (default dist/domainforge)
# Needs node (npx) and the network. `task lint:openapi` builds and runs it.
set -eu

BIN=${1:-dist/domainforge}
ROOT=$(cd "$(dirname "$0")/.." && pwd)
REDOCLY="npx -y @redocly/cli@2.72.1"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
cp -R "$ROOT/examples/checkout" "$WORK/checkout"
export XDG_CONFIG_HOME="$WORK/config" XDG_DATA_HOME="$WORK/data"

files="$ROOT/examples/checkout/gen/openapi.yaml"
n=0
for set in "path_style=snake" "pagination=offset" "transitions=patch" "ids=ulid" "decimal=number" "strict_responses=true --set version=3.1.1"; do
	n=$((n + 1))
	# shellcheck disable=SC2086 # $set holds the --set arguments
	"$BIN" --project "$WORK/checkout" gen openapi --set $set --output "gen/variant-$n.yaml" --quiet >/dev/null
	files="$files $WORK/checkout/gen/variant-$n.yaml"
done
# shellcheck disable=SC2086 # one argument per file
$REDOCLY lint --config "$ROOT/scripts/redocly.yaml" $files
