#!/bin/sh
# T1 exit check for the tla generation target: generate TLA+ for the
# checkout example (with tla enabled and decimal_scale 2) and for a
# hostile fixture (internal/gen/testdata/tla/hostile.yaml: names TLA+
# reserves, values its strings cannot hold, every flow ending) into
# temporary projects, then run TLC (SANY parses each module first) on every
# .cfg the target wrote, and compare what each run reports violated with
# scripts/tla-expect.txt, both ways:
#   - a parse error, a run that does not finish its state space, or any
#     TLC error other than a violated invariant or property fails;
#   - an invariant or property violated that the file does not list fails
#     (a genuine finding: fix the model, or list it with its reason);
#   - one listed that no run violates fails too (a Reachable_ witness that
#     holds means a state cannot be reached).
#
# Usage: scripts/tla-check.sh [path/to/domainforge]   (default dist/domainforge)
# `task tla:check` builds the binary and runs this. Needs Java 11 or later;
# without java it says so and exits 0. tla2tools.jar is downloaded once to
# data/tla/ (git-ignored; TLA2TOOLS_JAR overrides the path) and checked
# against its pinned SHA-256 before every run.
set -eu

# tla2tools.jar of the TLA+ v1.8.0 release (TLC2 2026.11.19, rev bc1b506).
JAR_URL=https://github.com/tlaplus/tlaplus/releases/download/v1.8.0/tla2tools.jar
JAR_SHA256=fdffef247f563ef6edbfd44958d2a82db79e7564e07cb673262d896353fa6713

ROOT=$(cd "$(dirname "$0")/.." && pwd)
BIN=${1:-$ROOT/dist/domainforge}
case $BIN in /*) ;; *) BIN=$PWD/$BIN ;; esac
EXPECT=$ROOT/scripts/tla-expect.txt
JAR=${TLA2TOOLS_JAR:-$ROOT/data/tla/tla2tools.jar}

if ! command -v java >/dev/null 2>&1; then
	echo "tla:check: skipped: java is not installed (TLC needs Java 11 or later)"
	exit 0
fi

sha() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

if [ ! -f "$JAR" ] || [ "$(sha "$JAR")" != "$JAR_SHA256" ]; then
	mkdir -p "$(dirname "$JAR")"
	echo "tla:check: downloading $JAR_URL"
	TMPJAR=$(mktemp "$(dirname "$JAR")/tla2tools.XXXXXX")
	if ! curl -fsSL --retry 3 -o "$TMPJAR" "$JAR_URL"; then
		rm -f "$TMPJAR"
		echo "tla:check: cannot download tla2tools.jar" >&2
		exit 1
	fi
	if [ "$(sha "$TMPJAR")" != "$JAR_SHA256" ]; then
		rm -f "$TMPJAR"
		echo "tla:check: tla2tools.jar does not have the pinned SHA-256 $JAR_SHA256" >&2
		exit 1
	fi
	mv "$TMPJAR" "$JAR"
fi

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
export XDG_CONFIG_HOME="$WORK/config" XDG_DATA_HOME="$WORK/data"
for v in $(env | sed -n 's/^\(DOMAINFORGE_[A-Z_]*\)=.*/\1/p'); do unset "$v"; done

step() {
	dir=$1
	shift
	"$BIN" --project "$dir" "$@" >"$WORK/step.out" 2>&1 || {
		echo "tla:check: failed: domainforge --project $dir $*" >&2
		cat "$WORK/step.out" >&2
		exit 1
	}
}

# The checkout example with tla enabled (it is off in the example), its
# decimals in cents: the output must be the Go golden byte for byte.
cp -R "$ROOT/examples/checkout" "$WORK/checkout"
step "$WORK/checkout" gen enable tla
step "$WORK/checkout" gen set tla decimal_scale 2
step "$WORK/checkout" gen all
if ! diff -r "$ROOT/internal/gen/testdata/tla/checkout" "$WORK/checkout/gen/tla" >"$WORK/golden.diff"; then
	echo "tla:check: the checkout example's TLA+ is not internal/gen/testdata/tla/checkout (go test ./internal/gen -update):" >&2
	cat "$WORK/golden.diff" >&2
	exit 1
fi

# The hostile fixture.
mkdir "$WORK/hostile"
step "$WORK/hostile" init Hostile --namespace com.example.hostile
step "$WORK/hostile" apply -f "$ROOT/internal/gen/testdata/tla/hostile.yaml"
step "$WORK/hostile" gen enable tla
step "$WORK/hostile" gen set tla decimal_scale 1
step "$WORK/hostile" gen tla

: >"$WORK/actual"
fail=0
for project in checkout hostile; do
	for cfg in "$WORK/$project"/gen/tla/*.cfg; do
		name=$(basename "$cfg")
		module=${name%%.*}
		out="$WORK/$project-$name.out"
		(cd "$(dirname "$cfg")" && timeout 600 java -XX:+UseParallelGC -cp "$JAR" tlc2.TLC -config "$name" -continue -workers 1 \
			-metadir "$WORK/meta-$project-$name" -cleanup "$module.tla") >"$out" 2>&1 || true
		if ! grep -Eq '^[0-9]+ states generated, [0-9]+ distinct states found, 0 states left on queue\.' "$out"; then
			echo "tla:check: $project/$name did not finish (a parse error, a TLC error or a timeout):" >&2
			grep -v '^\(/\\\| \|State [0-9]\)' "$out" | tail -40 >&2
			fail=1
			continue
		fi
		odd=$(grep '^Error:' "$out" | grep -Ev '^Error: (Invariant [A-Za-z0-9_]+ is violated( by the initial state:|\.)|Temporal (property [A-Za-z0-9_]+ was|properties were) violated\.|The behavior up to this point is:|The following behavior constitutes a counter-example:)$' || true)
		if [ -n "$odd" ]; then
			echo "tla:check: $project/$name: TLC reported an error:" >&2
			echo "$odd" | sort -u >&2
			fail=1
		fi
		sed -n 's/^Error: Invariant \([A-Za-z0-9_]*\) is violated.*/\1/p; s/^Error: Temporal property \([A-Za-z0-9_]*\) was violated\./\1/p; s/^Error: Temporal properties were violated\./(a temporal property)/p' "$out" |
			sort -u | sed "s|^|$project/$name |" >>"$WORK/actual"
	done
done
sort -u "$WORK/actual" -o "$WORK/actual"
grep -v '^\s*\(#\|$\)' "$EXPECT" | sed 's/[[:space:]]*#.*$//' | sort -u >"$WORK/expected"
if ! diff -u "$WORK/expected" "$WORK/actual" >"$WORK/diff"; then
	echo "tla:check: what TLC reports violated is not scripts/tla-expect.txt (- listed but not violated, + violated but not listed):" >&2
	cat "$WORK/diff" >&2
	fail=1
fi
[ "$fail" = 0 ] || exit 1
echo "tla:check: $(grep -c . "$WORK/actual") expected violations over $(ls "$WORK"/checkout/gen/tla/*.cfg "$WORK"/hostile/gen/tla/*.cfg | wc -l | tr -d ' ') TLC runs; every module parses"
