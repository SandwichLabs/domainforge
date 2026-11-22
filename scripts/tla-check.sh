#!/bin/sh
# T1 exit check for the tla generation target: generate TLA+ for the
# checkout example (with tla enabled and decimal_scale 2) and for a
# hostile fixture (internal/gen/testdata/tla/hostile.yaml: names TLA+
# reserves, values its strings cannot hold, every flow ending) into
# temporary projects, then run TLC (SANY parses each module first) on every
# .cfg the target wrote, and compare what each run reports violated with
# scripts/tla-expect.txt, both ways:
#   - a parse error, a false ASSUME (an empty domain, or the differential
#     module disagreeing with CEL), a run that does not finish its state
#     space or explores no state, or any TLC error other than a violated
#     invariant or property fails;
#   - every INVARIANT and PROPERTY of every .cfg is listed as "violated" or
#     "holds", and must be exactly that: a new violation is a finding (fix
#     the model, or list it with its reason), and a check that holds is
#     listed too, so a vacuous pass shows (a Reachable_ witness that holds
#     means a state cannot be reached).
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
# The differential module (internal/gen/testdata/tla/differential): CEL's
# own results as ASSUMEs; written by a Go test, so it is not regenerated.
mkdir -p "$WORK/differential/gen/tla"
cp "$ROOT"/internal/gen/testdata/tla/differential/* "$WORK/differential/gen/tla/"
# tlc runs one configuration and checks it finished over a state; its
# output is in $out.
tlc() {
	(cd "$1" && timeout 600 java -XX:+UseParallelGC -cp "$JAR" tlc2.TLC -config "$2" -continue -workers 1 \
		-metadir "$WORK/meta-$3" -cleanup "$4.tla") >"$out" 2>&1 || true
	# Finished, and over at least one state: a run with no initial state
	# (an empty domain) checks nothing and must not pass.
	states=$(sed -n 's/^[0-9][0-9]* states generated, \([0-9][0-9]*\) distinct states found, 0 states left on queue\.$/\1/p' "$out" | tail -1)
	if [ -z "$states" ] || [ "$states" -lt 1 ]; then
		echo "tla:check: $3 did not finish over a state (a parse error, a false ASSUME, an empty domain, a TLC error or a timeout):" >&2
		grep -v '^\(/\\\| \|State [0-9]\)' "$out" | tail -40 >&2
		return 1
	fi
	odd=$(grep '^Error:' "$out" | grep -Ev '^Error: (Invariant [A-Za-z0-9_]+ is violated( by the initial state:|\.)|Temporal property [A-Za-z0-9_]+ was violated\.|The behavior up to this point is:|The following behavior constitutes a counter-example:)$' || true)
	if [ -n "$odd" ]; then
		echo "tla:check: $3: TLC reported an error:" >&2
		echo "$odd" | sort -u >&2
		return 1
	fi
}

runs=0
for project in checkout hostile differential; do
	for cfg in "$WORK/$project"/gen/tla/*.cfg; do
		dir=$(dirname "$cfg")
		name=$(basename "$cfg")
		module=${name%%.*}
		checks=$(sed -n 's/^\(INVARIANT\|PROPERTY\) \([A-Za-z0-9_]*\)$/\1 \2/p' "$cfg")
		if [ -z "$checks" ]; then
			out="$WORK/$project-$name.out"
			runs=$((runs + 1))
			tlc "$dir" "$name" "$project/$name" "$module" || fail=1
			continue
		fi
		# One run per check: TLC reports one violated invariant per state,
		# so checked together, one can hide another.
		echo "$checks" | while read -r kind c; do
			one="$name.$c.cfg"
			grep -v '^\(INVARIANT\|PROPERTY\) ' "$cfg" | sed "s/^SPECIFICATION Spec\$/SPECIFICATION Spec\\
$kind $c/" >"$dir/$one"
			out="$WORK/$project-$one.out"
			if ! tlc "$dir" "$one" "$project/$name $c" "$module"; then
				echo fail >>"$WORK/failed"
				continue
			fi
			if grep -Eq "^Error: (Invariant $c is violated|Temporal property $c was violated)" "$out"; then
				echo "$project/$name violated $c" >>"$WORK/actual"
			else
				echo "$project/$name holds $c" >>"$WORK/actual"
			fi
		done
		runs=$((runs + $(echo "$checks" | grep -c .)))
	done
done
[ ! -s "$WORK/failed" ] || fail=1
sort -u "$WORK/actual" -o "$WORK/actual"
grep -v '^\s*\(#\|$\)' "$EXPECT" | sed 's/[[:space:]]*#.*$//' | sort -u >"$WORK/expected"
if ! diff -u "$WORK/expected" "$WORK/actual" >"$WORK/diff"; then
	echo "tla:check: what TLC reports is not scripts/tla-expect.txt (- listed, + found):" >&2
	cat "$WORK/diff" >&2
	fail=1
fi
[ "$fail" = 0 ] || exit 1
echo "tla:check: $(grep -c ' violated ' "$WORK/actual") checks violated and $(grep -c ' holds ' "$WORK/actual") holding as listed, over $runs TLC runs; every module parses and every run explores a state"
