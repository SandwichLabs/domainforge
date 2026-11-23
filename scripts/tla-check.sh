#!/bin/sh
# T1 exit check for the tla generation target: generate TLA+ for the
# checkout example (with tla enabled and decimal_scale 2) and for a
# hostile fixture (internal/gen/testdata/tla/hostile.yaml: names TLA+
# reserves, values its strings cannot hold, every flow ending) and the
# effects fixture (internal/gen/testdata/tla/effects.yaml) into temporary
# projects, and for spec/ (DomainForge modelled in DomainForge),
# then run TLC (SANY parses each module first) on every .cfg the target
# wrote and on the hand-written specs in docs/specs/ (V1), and compare
# what each run reports violated with scripts/tla-expect.txt, both ways:
#   - a parse error, a false ASSUME (an empty domain, or the differential
#     module disagreeing with CEL), a run that explores no state or neither
#     reports its check violated nor finishes its state space, or any TLC
#     error other than a violated invariant or property fails;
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

# The effects fixture (internal/gen/testdata/tla/effects.yaml): effects
# that may leave the bounds, effects that are not TLA+, with: values and a
# later guard reading what effects wrote.
mkdir "$WORK/effects"
step "$WORK/effects" init Fx --namespace com.example.fx
step "$WORK/effects" apply -f "$ROOT/internal/gen/testdata/tla/effects.yaml"
step "$WORK/effects" gen tla

# spec/: DomainForge modelled in DomainForge, generated in a copy (gen tla
# runs while the target is off: tla stays off in spec/, as in the example,
# since gen: is no part of the export an apply round trip compares, and
# spec/ commits no generated output).
cp -R "$ROOT/spec" "$WORK/spec"
step "$WORK/spec" gen tla

# docs/specs/: the hand-written specifications of DomainForge's own
# protocols (the OPFS projects of the browser, the session switch), checked
# like the generated modules, one run per check of each .cfg.
mkdir -p "$WORK/specs/gen/tla"
cp "$ROOT"/docs/specs/*.tla "$ROOT"/docs/specs/*.cfg "$WORK/specs/gen/tla/"

: >"$WORK/actual"
fail=0
# The differential module (internal/gen/testdata/tla/differential): CEL's
# own results as ASSUMEs; written by a Go test, so it is not regenerated.
mkdir -p "$WORK/differential/gen/tla"
cp "$ROOT"/internal/gen/testdata/tla/differential/* "$WORK/differential/gen/tla/"
# tlc runs one configuration and checks it finished over a state; its
# output is in $out. Each run checks one invariant or property ($5, the
# check's name; "" for a .cfg with none), so TLC stops at its first
# violation (no -continue: the trace of every violating state of a large
# hand-written spec would take hours). A run passes when it reports that
# check violated, or no violation and its whole state space explored; one
# that stops on any other name (a check line the split below left in) is
# never a "holds".
tlc() {
	(cd "$1" && timeout 600 java -XX:+UseParallelGC -cp "$JAR" tlc2.TLC -config "$2" -workers "${workers:-1}" \
		-metadir "$WORK/meta-$3" -cleanup "$4.tla") >"$out" 2>&1 || true
	# Over at least one state: a run with no initial state (an empty
	# domain) checks nothing and must not pass.
	stats=$(sed -n 's/^[0-9][0-9]* states generated, \([0-9][0-9]*\) distinct states found, \([0-9][0-9]*\) states left on queue\.$/\1 \2/p' "$out" | tail -1)
	# An invariant violated by an initial state stops before any count: that
	# state is the one explored.
	if [ -z "$stats" ] && grep -Eq '^Error: Invariant [A-Za-z0-9_]+ is violated by the initial state:$' "$out"; then stats="1 1"; fi
	states=${stats%% *}
	left=${stats##* }
	violated=$(sed -n 's/^Error: Invariant \([A-Za-z0-9_]*\) is violated.*$/\1/p; s/^Error: Temporal property \([A-Za-z0-9_]*\) was violated\.$/\1/p' "$out" | sort -u)
	other=$(echo "$violated" | grep -vx -- "$5" | grep . || true)
	if [ -n "$other" ]; then
		echo "tla:check: $3 stopped on another check than ${5:-none}: $(echo "$other" | tr '\n' ' ')" >&2
		return 1
	fi
	if [ -z "$stats" ] || [ "$states" -lt 1 ] || { [ "$left" != 0 ] && [ -z "$violated" ]; }; then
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

# checks_of prints a .cfg's checks, one "KIND NAME" a line, and fails on a
# check line it does not read (INVARIANTS, several names on a line, a
# keyword alone with its names below): left in a one-check copy, TLC would
# check it too, and a run could stop on it.
checks_of() {
	bad=$(grep -E '^[[:space:]]*(INVARIANTS?|PROPERTY|PROPERTIES)([[:space:]]|$)' "$1" | grep -Ev '^(INVARIANT|PROPERTY) [A-Za-z0-9_]+$' || true)
	if [ -n "$bad" ]; then
		echo "tla:check: $1: a check line this script does not read (one INVARIANT or PROPERTY and one name a line): $bad" >&2
		return 1
	fi
	sed -n 's/^\(INVARIANT\|PROPERTY\) \([A-Za-z0-9_]*\)$/\1 \2/p' "$1"
}

# Self-test (scripts/testdata/tla/Vac*): a check line the parser does not
# read is refused, and a run that stops on another invariant than its own
# fails rather than reading as "holds".
mkdir "$WORK/vac"
cp "$ROOT"/scripts/testdata/tla/Vac* "$WORK/vac/"
if checks_of "$WORK/vac/Vac.cfg" >/dev/null 2>&1; then
	echo "tla:check: self-test: Vac.cfg's INVARIANTS line was read as checks" >&2
	exit 1
fi
out="$WORK/vac.out"
if tlc "$WORK/vac" Vac.other.cfg vac/Vac.other Vac Holds 2>/dev/null; then
	echo "tla:check: self-test: a run of Holds that stopped on Breaks passed" >&2
	exit 1
fi
if ! tlc "$WORK/vac" Vac.holds.cfg vac/Vac.holds Vac Holds; then
	echo "tla:check: self-test: Vac's Holds alone did not pass" >&2
	exit 1
fi

runs=0
for project in checkout hostile effects differential spec specs; do
	# The hand-written specs' state spaces are millions of states: every
	# core (TLC's result does not depend on how many workers explore it).
	workers=1
	[ "$project" = specs ] && workers=auto
	for cfg in "$WORK/$project"/gen/tla/*.cfg; do
		dir=$(dirname "$cfg")
		name=$(basename "$cfg")
		module=${name%%.*}
		if ! checks=$(checks_of "$cfg"); then
			fail=1
			continue
		fi
		if [ -z "$checks" ]; then
			out="$WORK/$project-$name.out"
			runs=$((runs + 1))
			tlc "$dir" "$name" "$project/$name" "$module" "" || fail=1
			continue
		fi
		# One run per check: TLC reports one violated invariant per state,
		# so checked together, one can hide another.
		echo "$checks" | while read -r kind c; do
			one="$name.$c.cfg"
			grep -v '^\(INVARIANT\|PROPERTY\) ' "$cfg" | sed "s/^SPECIFICATION Spec\$/SPECIFICATION Spec\\
$kind $c/" >"$dir/$one"
			out="$WORK/$project-$one.out"
			if ! tlc "$dir" "$one" "$project/$name $c" "$module" "$c"; then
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
