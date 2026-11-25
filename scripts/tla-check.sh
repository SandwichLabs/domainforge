#!/bin/sh
# T1 exit check for the tla generation target: generate TLA+ for the
# checkout example (with tla enabled and decimal_scale 2) and for a
# hostile fixture (internal/gen/testdata/tla/hostile.yaml: names TLA+
# reserves, values its strings cannot hold, every flow ending) and the
# effects fixture (internal/gen/testdata/tla/effects.yaml) and the pilot's
# wide aggregate (internal/gen/testdata/tla/condo.yaml) into temporary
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
#     means a state cannot be reached);
#   - each line also carries the run's distinct-state count (and a violated
#     invariant's trace length), which must be exactly that too: a checker
#     that reaches the right verdict over the wrong state space fails
#     (scripts/tla-expect.txt's header says what each number is).
#
# Usage: scripts/tla-check.sh [path/to/domainforge]   (default dist/domainforge)
# `task tla:check` builds the binary and runs this. Needs Java 11 or later;
# without java it says so and exits 0. tla2tools.jar is downloaded once to
# data/tla/ (git-ignored; TLA2TOOLS_JAR overrides the path) and checked
# against its pinned SHA-256 before every run.
#
# The checker (docs/generation.md, Running TLC):
#   TLA_CHECKER=tlc    TLC alone (the default; the oracle): every number in
#                      the file must match;
#   TLA_CHECKER=go     the Go checker alone (no java), against the file;
#   TLA_CHECKER=both   each run through both: any disagreement fails, and
#                      TLC's result is compared with the file (`task
#                      tla:check:both`; needs java).
# The Go checker must match TLC (issue #50, exit criterion 1) on every
# verdict, every whole state space's count (a check that holds, a .cfg with
# no check, a violated PROPERTY) and every violated invariant's depth; a
# violated invariant's states= (how far TLC's BFS got, which depends on its
# successor order) is recorded but not compared for the Go checker.
# The Go checker is `go build ./tools/tlacheck` (internal/tlacheck), or
# TLA_GO_CHECKER, a command taking the same arguments (to try another
# checker through an adapter). It runs every run on every core
# (TLA_GO_WORKERS, default auto): its results, a violated invariant's
# states= too, are the same at any number of workers (it merges each BFS
# level in one fixed order), while TLC's violated runs stay on one worker.
# TLA_SCOPE=G checks only the generated modules (checkout, hostile,
# condo, effects, locks, locks3, differential, spec); TLA_SCOPE=H only the hand-written
# docs/specs; the default, all, checks both. TLA_SCOPE=auto is G, plus H
# when the change against TLA_BASE (default origin/main: its merge base with
# HEAD, against the working tree, untracked files included) touches what H
# models or checks it (H_PATHS below); all when the base cannot be read.
# `scripts/tla-check.sh --resolve-scope` prints what auto resolves to (G or
# all) and exits. CI runs both checkers on everything (`task
# tla:check:both`). TLA_ACTUAL=FILE writes what the runs found, in the
# file's format, to FILE (to update the counts; with go, its own violated
# invariants' states=).
#
# Parallel runs (docs/generation.md, Running TLC): every run on one worker
# (every violated run and every run of the generated modules) runs
# TLA_JOBS at a time (default half the cores, capped so that TLA_JOBS JVMs
# of TLA_XMX heap each, default 1g, fit in the available memory); each such
# TLC JVM gets -Xmx$TLA_XMX (a Go checker run keeps TLA_GO_WORKERS, every
# core by default). The runs that
# explore a hand-written spec's whole state space on every core (H's
# "holds") run after them, one at a time, as before, with no -Xmx. Each
# run's result is collected on its own and compared in the file's order, so
# the outcome does not depend on TLA_JOBS (TLA_JOBS=1 is the serial run).
set -eu

if [ "${1:-}" = --resolve-scope ]; then
	RESOLVE_ONLY=1
	shift
else
	RESOLVE_ONLY=
fi

# tla2tools.jar of the TLA+ v1.8.0 release (TLC2 2026.11.19, rev bc1b506).
JAR_URL=https://github.com/tlaplus/tlaplus/releases/download/v1.8.0/tla2tools.jar
JAR_SHA256=fdffef247f563ef6edbfd44958d2a82db79e7564e07cb673262d896353fa6713

ROOT=$(cd "$(dirname "$0")/.." && pwd)
BIN=${1:-$ROOT/dist/domainforge}
case $BIN in /*) ;; *) BIN=$PWD/$BIN ;; esac
EXPECT=$ROOT/scripts/tla-expect.txt
JAR=${TLA2TOOLS_JAR:-$ROOT/data/tla/tla2tools.jar}

CHECKER=${TLA_CHECKER:-tlc}
case $CHECKER in
tlc | go | both) ;;
*)
	echo "tla:check: TLA_CHECKER is tlc, go or both, not $CHECKER" >&2
	exit 2
	;;
esac

SCOPE=${TLA_SCOPE:-all}
[ -z "$RESOLVE_ONLY" ] || SCOPE=auto

# H_PATHS: what the hand-written specs model (the files they cite: the
# OPFS protocol, the page's and the TUI's session switch), the specs
# themselves, the Go checker and this script with its expect file. A path
# ending in / is a directory.
H_PATHS="docs/specs/ internal/tlacheck/ tools/tlacheck/ web/worker.js web/opfs.js web/session.js web/app.js web/projects.js internal/tui/model.go internal/tui/data.go internal/tui/input.go internal/tui/projects.go scripts/tla-check.sh scripts/tla-expect.txt scripts/testdata/tla/"

# resolve_auto prints G or all, and why on stderr.
resolve_auto() {
	base=${TLA_BASE:-origin/main}
	if ! mb=$(cd "$ROOT" && git merge-base "$base" HEAD 2>/dev/null); then
		echo "tla:check: TLA_SCOPE=auto: cannot find the merge base of $base and HEAD: all" >&2
		echo all
		return
	fi
	if ! changed=$(cd "$ROOT" && { git diff --name-only "$mb" -- && git ls-files --others --exclude-standard; }); then
		echo "tla:check: TLA_SCOPE=auto: cannot diff against $base: all" >&2
		echo all
		return
	fi
	hit=$(echo "$changed" | while IFS= read -r f; do
		for h in $H_PATHS; do
			case $h in
			*/) case $f in "$h"*) echo "$f" ;; esac ;;
			*) [ "$f" != "$h" ] || echo "$f" ;;
			esac
		done
	done | sort -u)
	if [ -n "$hit" ]; then
		echo "tla:check: TLA_SCOPE=auto: H runs too, the change against $base touches $(echo "$hit" | head -3 | tr '\n' ' ')" >&2
		echo all
	else
		echo "tla:check: TLA_SCOPE=auto: G only, the change against $base touches nothing H models" >&2
		echo G
	fi
}
if [ "$SCOPE" = auto ]; then
	SCOPE=$(resolve_auto)
	if [ -n "$RESOLVE_ONLY" ]; then
		echo "$SCOPE"
		exit 0
	fi
fi
case $SCOPE in
all) PROJECTS="checkout hostile condo effects locks locks3 differential spec specs" ;;
G) PROJECTS="checkout hostile condo effects locks locks3 differential spec" ;;
H) PROJECTS="specs" ;;
*)
	echo "tla:check: TLA_SCOPE is all, G, H or auto, not $SCOPE" >&2
	exit 2
	;;
esac

if ! command -v java >/dev/null 2>&1; then
	if [ "$CHECKER" = tlc ]; then
		echo "tla:check: skipped: java is not installed (TLC needs Java 11 or later)"
		exit 0
	fi
	if [ "$CHECKER" = both ]; then
		echo "tla:check: TLA_CHECKER=both needs java (TLC needs Java 11 or later)" >&2
		exit 1
	fi
fi

sha() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

if [ "$CHECKER" != go ] && { [ ! -f "$JAR" ] || [ "$(sha "$JAR")" != "$JAR_SHA256" ]; }; then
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

# The Go checker: TLA_GO_CHECKER, or tools/tlacheck built once.
GOCHECK=${TLA_GO_CHECKER:-}
if [ "$CHECKER" != tlc ] && [ -z "$GOCHECK" ]; then
	if ! (cd "$ROOT" && CGO_ENABLED=0 go build -o "$WORK/tlacheck" ./tools/tlacheck) >"$WORK/gobuild.out" 2>&1; then
		echo "tla:check: cannot build tools/tlacheck:" >&2
		cat "$WORK/gobuild.out" >&2
		exit 1
	fi
	GOCHECK=$WORK/tlacheck
fi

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

# The pilot's wide aggregate (internal/gen/testdata/tla/condo.yaml, issue
# #59): a rules module in parts with narrowed integers.
mkdir "$WORK/condo"
step "$WORK/condo" init Condo --namespace com.example.condo
step "$WORK/condo" apply -f "$ROOT/internal/gen/testdata/tla/condo.yaml"
step "$WORK/condo" gen enable tla
step "$WORK/condo" gen tla

# The effects fixture (internal/gen/testdata/tla/effects.yaml): effects
# that may leave the bounds, effects that are not TLA+, with: values and a
# later guard reading what effects wrote.
mkdir "$WORK/effects"
step "$WORK/effects" init Fx --namespace com.example.fx
step "$WORK/effects" apply -f "$ROOT/internal/gen/testdata/tla/effects.yaml"
step "$WORK/effects" gen tla

# The locks fixtures (internal/gen/testdata/tla/locks.yaml at runs 2,
# locks3.yaml at runs 3): holds and releases across interleaved runs
# (docs/generation.md, Locks in several runs), the compensation skip
# deciding in Skip against SkipUnheld.
mkdir "$WORK/locks" "$WORK/locks3"
step "$WORK/locks" init Lk --namespace com.example.lk
step "$WORK/locks" apply -f "$ROOT/internal/gen/testdata/tla/locks.yaml"
step "$WORK/locks" gen set tla runs 2
step "$WORK/locks" gen tla
step "$WORK/locks3" init Lk3 --namespace com.example.lk3
step "$WORK/locks3" apply -f "$ROOT/internal/gen/testdata/tla/locks3.yaml"
step "$WORK/locks3" gen set tla runs 3
step "$WORK/locks3" gen tla

# spec/: DomainForge modelled in DomainForge, generated in a copy (gen tla
# runs while the target is off: tla stays off in spec/, as in the example,
# since gen: is no part of the export an apply round trip compares, and
# spec/ commits no generated output).
# Its flows are checked as two tabs (REQ-039 G3): runs 2, set in the copy
# (gen: is no part of the export round trip spec/ keeps).
cp -R "$ROOT/spec" "$WORK/spec"
step "$WORK/spec" gen set tla runs 2
step "$WORK/spec" gen tla

# docs/specs/: the hand-written specifications of DomainForge's own
# protocols (the OPFS projects of the browser, the session switch), checked
# like the generated modules, one run per check of each .cfg.
mkdir -p "$WORK/specs/gen/tla"
cp "$ROOT"/docs/specs/*.tla "$ROOT"/docs/specs/*.cfg "$WORK/specs/gen/tla/"

: >"$WORK/actual"
: >"$WORK/partial"
JVMOPTS=
fail=0
# The differential module (internal/gen/testdata/tla/differential): CEL's
# own results as ASSUMEs; written by a Go test, so it is not regenerated.
mkdir -p "$WORK/differential/gen/tla"
cp "$ROOT"/internal/gen/testdata/tla/differential/* "$WORK/differential/gen/tla/"

# result VERDICT NAME KIND STATES DEPTH prints a run's result as a line of
# scripts/tla-expect.txt has it after the .cfg: "holds NAME states=N",
# "violated NAME states=N depth=D" for an invariant (D the trace's length
# in states; states=- when an initial state violates it: TLC prints no
# count then), "violated NAME states=N" for a property, and "finishes -
# states=N" for a .cfg with no check.
result() {
	case $1 in
	holds) echo "holds $2 states=$4" ;;
	finishes) echo "finishes - states=$4" ;;
	violated)
		if [ "$3" = INVARIANT ]; then echo "violated $2 states=$4 depth=$5"; else echo "violated $2 states=$4"; fi
		;;
	esac
}

# tlc runs one configuration and checks it finished over a state; its
# output is in $out. Each run checks one invariant or property ($5, the
# check's name; "" for a .cfg with none; $6 its kind), so TLC stops at its
# first violation (no -continue: the trace of every violating state of a
# large hand-written spec would take hours). A run passes when it reports
# that check violated, or no violation and its whole state space explored;
# one that stops on any other name (a check line the split below left in)
# is never a "holds". It sets $res to the run's result line. Runs of one
# module may run at once (the pool), so each run has a directory of its own
# (runjob copies the modules there), where TLC writes its trace module
# (*_TTrace_<seconds>.tla, which two runs of one module could otherwise
# both write); its state files are in its own -metadir. Neither
# -noGenerateSpecTE nor -teSpecOutDir will do: the first changes the
# distinct-state count TLC reports at a violation (125609 for
# SessionSwitch.before's KeysSeeTheEditorsFile, not 101494), and with the
# second TLC 1.8.0 fails writing the trace module.
tlc() {
	res=
	# shellcheck disable=SC2086 # JVMOPTS is empty or one -Xmx option
	(cd "$1" && timeout 600 java -XX:+UseParallelGC $JVMOPTS -cp "$JAR" tlc2.TLC -config "$2" -workers "${workers:-1}" \
		-metadir "$WORK/meta-$3" -cleanup "$4.tla") >"$out" 2>&1 || true
	# Over at least one state: a run with no initial state (an empty
	# domain) checks nothing and must not pass.
	stats=$(sed -n 's/^[0-9][0-9]* states generated, \([0-9][0-9]*\) distinct states found, \([0-9][0-9]*\) states left on queue\.$/\1 \2/p' "$out" | tail -1)
	# An invariant violated by an initial state stops before any count: that
	# state is the one explored, and TLC reports no count (states=-).
	init=
	if [ -z "$stats" ] && grep -Eq '^Error: Invariant [A-Za-z0-9_]+ is violated by the initial state:$' "$out"; then
		stats="1 1"
		init=1
	fi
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
	[ -z "$init" ] || states=-
	if [ -z "$5" ]; then
		res=$(result finishes "" "" "$states")
	elif [ -n "$violated" ]; then
		# The trace's length: its last "State N:".
		depth=$(sed -n 's/^State \([0-9][0-9]*\): .*$/\1/p' "$out" | tail -1)
		[ -z "$init" ] || depth=1
		res=$(result violated "$5" "$6" "$states" "${depth:-?}")
	else
		res=$(result holds "$5" "$6" "$states")
	fi
}

# gocheck runs one configuration through the Go checker (docs/generation.md,
# Running TLC: `tlacheck -config FILE.cfg -workers N FILE.tla` in the
# module's directory, printing one line of JSON; N is TLA_GO_WORKERS, every
# core by default, whatever TLC's run uses) and sets $res as tlc does.
gocheck() {
	res=
	rc=0
	# shellcheck disable=SC2086 # TLA_GO_CHECKER may be a command with arguments
	(cd "$1" && timeout 600 $GOCHECK -config "$2" -workers "${gworkers:-${TLA_GO_WORKERS:-auto}}" "$4.tla") >"$out.go" 2>"$out.go.err" || rc=$?
	line=$(grep '^{' "$out.go" | tail -1)
	field() { echo "$line" | sed -n "s/.*\"$1\": *\"\{0,1\}\([A-Za-z0-9_]*\)\"\{0,1\}.*/\1/p"; }
	gresult=$(field result)
	gcheck=$(field check)
	gstates=$(field distinct_states)
	gdepth=$(field depth)
	[ "$gstates" != null ] || gstates=-
	case $gresult:$rc in
	holds:0 | violated:1) ;;
	*)
		echo "tla:check: $3: the Go checker failed (exit $rc, result ${gresult:-none}):" >&2
		tail -n 20 "$out.go" "$out.go.err" >&2
		return 1
		;;
	esac
	if [ "$gresult" = violated ] && [ "$gcheck" != "$5" ]; then
		echo "tla:check: $3: the Go checker stopped on another check than ${5:-none}: $gcheck" >&2
		return 1
	fi
	case $gstates in '' | *[!0-9-]*)
		echo "tla:check: $3: the Go checker's distinct_states is not a number: $line" >&2
		return 1
		;;
	esac
	if [ -z "$5" ]; then
		res=$(result finishes "" "" "$gstates")
	elif [ "$gresult" = violated ]; then
		res=$(result violated "$5" "$6" "$gstates" "${gdepth:-?}")
	else
		res=$(result holds "$5" "$6" "$gstates")
	fi
}

# check runs one configuration through the checker TLA_CHECKER names and
# sets $res; with both, TLC's and the Go checker's results must be equal.
check() {
	case $CHECKER in
	tlc) tlc "$@" ;;
	go) gocheck "$@" ;;
	both)
		tlc "$@" || return 1
		tres=$res
		gocheck "$@" || return 1
		if [ "$(echo "$tres" | order_free)" != "$(echo "$res" | order_free)" ]; then
			echo "tla:check: $3: TLC and the Go checker disagree: TLC \"$tres\", Go \"$res\"" >&2
			return 1
		fi
		# A violated invariant's partial count may differ: recorded, not
		# compared. TLC's line is the run's result, checked against the file.
		[ "$tres" = "$res" ] || echo "$3: TLC $tres, Go $res" >>"${partial:-$WORK/partial}"
		res=$tres
		;;
	esac
}

# order_free masks what depends on the checker's successor order: a
# violated invariant's states= (how many distinct states its BFS had found
# when it stopped), never states=- (an initial state) nor any other count.
order_free() {
	sed 's/^\(.* \)\{0,1\}\(violated [A-Za-z0-9_]* \)states=[0-9][0-9]* depth=/\1\2states=* depth=/'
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

# Self-test (scripts/testdata/tla/Vac*), of the TLC path: a check line the
# parser does not read is refused, and a run that stops on another
# invariant than its own fails rather than reading as "holds".
mkdir "$WORK/vac"
cp "$ROOT"/scripts/testdata/tla/Vac* "$WORK/vac/"
if checks_of "$WORK/vac/Vac.cfg" >/dev/null 2>&1; then
	echo "tla:check: self-test: Vac.cfg's INVARIANTS line was read as checks" >&2
	exit 1
fi
runs=0
if [ "$CHECKER" != tlc ]; then
	out="$WORK/vac.go.out"
	if gocheck "$WORK/vac" Vac.other.cfg vac/Vac.other Vac Holds INVARIANT 2>/dev/null; then
		echo "tla:check: self-test: a Go checker run of Holds that stopped on Breaks passed" >&2
		exit 1
	fi
	if ! gocheck "$WORK/vac" Vac.holds.cfg vac/Vac.holds Vac Holds INVARIANT; then
		echo "tla:check: self-test: the Go checker's run of Vac's Holds alone did not pass" >&2
		exit 1
	fi
fi
if [ "$CHECKER" != go ]; then
	out="$WORK/vac.out"
	if tlc "$WORK/vac" Vac.other.cfg vac/Vac.other Vac Holds INVARIANT 2>/dev/null; then
		echo "tla:check: self-test: a run of Holds that stopped on Breaks passed" >&2
		exit 1
	fi
	if ! tlc "$WORK/vac" Vac.holds.cfg vac/Vac.holds Vac Holds INVARIANT; then
		echo "tla:check: self-test: Vac's Holds alone did not pass" >&2
		exit 1
	fi
fi

# The job list: one line a run, "N CLASS DIR CFG MODULE KIND CHECK LABEL"
# (tab-separated; KIND and CHECK are "-" for a .cfg with no check). CLASS
# is "one" for a run on one worker, pooled TLA_JOBS at a time, or "all"
# for a hand-written spec's whole state space on every core, run alone
# after the pool. The one-check copies of each .cfg are written here, so
# the runs only read the module directory.
: >"$WORK/jobs"
n=0
for project in $PROJECTS; do
	for cfg in "$WORK/$project"/gen/tla/*.cfg; do
		dir=$(dirname "$cfg")
		name=$(basename "$cfg")
		module=${name%%.*}
		if ! checks=$(checks_of "$cfg"); then
			fail=1
			continue
		fi
		# One worker: TLC's counts at a violation, and its traces, depend on
		# how many workers explore (a run stops at the first violation any
		# worker finds), so the counts in the file are one worker's.
		if [ -z "$checks" ]; then
			n=$((n + 1))
			printf '%s\tone\t%s\t%s\t%s\t-\t-\t%s\n' "$n" "$dir" "$name" "$module" "$project/$name" >>"$WORK/jobs"
			continue
		fi
		# One run per check: TLC reports one violated invariant per state,
		# so checked together, one can hide another.
		while read -r kind c; do
			one="$name.$c.cfg"
			grep -v '^\(INVARIANT\|PROPERTY\) ' "$cfg" | sed "s/^SPECIFICATION Spec\$/SPECIFICATION Spec\\
$kind $c/" >"$dir/$one"
			# The hand-written specs' state spaces are millions of states: a
			# check the file lists as holding explores all of it on every
			# core (the distinct-state count of a whole state space does not
			# depend on the workers), one listed violated on one worker.
			class=one
			if [ "$project" = specs ] && ! grep -q "^$project/$name violated $c\\( \\|\$\\)" "$EXPECT"; then class=all; fi
			n=$((n + 1))
			printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$n" "$class" "$dir" "$one" "$module" "$kind" "$c" "$project/$name" >>"$WORK/jobs"
		done <<EOF_CHECKS
$checks
EOF_CHECKS
	done
done
runs=$n

# How many pooled runs at once: TLA_JOBS, or half the cores capped by the
# memory TLA_JOBS JVMs of TLA_XMX heap (plus about 512 MiB off-heap and
# JVM overhead each) need of what is available.
ncpu=$(getconf _NPROCESSORS_ONLN 2>/dev/null || nproc 2>/dev/null || echo 2)
XMX=${TLA_XMX:-1g}
case $XMX in
*[gG]) xmx_mib=$((${XMX%?} * 1024)) ;;
*[mM]) xmx_mib=${XMX%?} ;;
*)
	echo "tla:check: TLA_XMX is a size in m or g (as java's -Xmx), not $XMX" >&2
	exit 2
	;;
esac
if [ -n "${TLA_JOBS:-}" ]; then
	JOBS=$TLA_JOBS
	case $JOBS in '' | *[!0-9]* | 0)
		echo "tla:check: TLA_JOBS is a positive number, not $JOBS" >&2
		exit 2
		;;
	esac
else
	JOBS=$((ncpu / 2))
	[ "$JOBS" -ge 1 ] || JOBS=1
	if [ "$CHECKER" != go ] && [ -r /proc/meminfo ]; then
		avail_mib=$(($(sed -n 's/^MemAvailable: *\([0-9]*\) kB$/\1/p' /proc/meminfo) / 1024))
		cap=$((avail_mib / (xmx_mib + 512)))
		[ "$cap" -ge 1 ] || cap=1
		[ "$JOBS" -le "$cap" ] || JOBS=$cap
	fi
fi
# A pooled Go checker run gets every core too (TLA_GO_WORKERS, default
# auto): measured on H (32 cores), cores/TLA_JOBS workers each was slower
# (187 s) than every core each (164 s), since the long runs then finish on
# one or two workers while the rest of the pool is idle.
POOL_GO_WORKERS=${TLA_GO_WORKERS:-auto}

# runjob N runs the job list's line N and leaves its outcome in
# $WORK/res/N: "ok RESULT-LINE" or "fail", with what it printed in
# $WORK/res/N.err and the Go checker's differing partial count, under
# both, in $WORK/res/N.partial.
mkdir "$WORK/res" "$WORK/out" "$WORK/run"
runjob() {
	trap - EXIT INT TERM
	line=$(sed -n "${1}p" "$WORK/jobs")
	IFS='	' read -r _ class dir one module kind c label <<EOF_JOB
$line
EOF_JOB
	[ "$kind" != - ] || kind=
	[ "$c" != - ] || c=
	out="$WORK/out/$1.out"
	partial="$WORK/res/$1.partial"
	# A directory of the run's own: the modules (a module EXTENDS others in
	# its directory) and its one-check .cfg.
	mkdir "$WORK/run/$1"
	cp "$dir"/*.tla "$dir/$one" "$WORK/run/$1/"
	dir=$WORK/run/$1
	# The run's name in the file (project/file.cfg), for a stand-in checker
	# (scripts/testdata/tla/fakecheck.sh).
	TLA_RUN_LABEL=$label
	export TLA_RUN_LABEL
	if [ "$class" = all ]; then
		workers=auto
		gworkers=${TLA_GO_WORKERS:-auto}
		JVMOPTS=
	else
		workers=1
		gworkers=$POOL_GO_WORKERS
		JVMOPTS="-Xmx$XMX"
	fi
	if [ -z "$c" ]; then
		tag=$label
	else
		tag="$label $c"
	fi
	if check "$dir" "$one" "$tag" "$module" "$c" "$kind"; then
		echo "ok $label $res" >"$WORK/res/$1"
	else
		echo fail >"$WORK/res/$1"
	fi
}

# The pool: a FIFO holds TLA_JOBS tokens; each run takes one and gives it
# back when it ends, however it ends.
mkfifo "$WORK/tokens"
exec 3<>"$WORK/tokens"
i=0
while [ "$i" -lt "$JOBS" ]; do
	echo >&3
	i=$((i + 1))
done
trap 'kill $(jobs -p) 2>/dev/null; exit 130' INT TERM
for j in $(awk -F'\t' '$2 == "one" {print $1}' "$WORK/jobs"); do
	read -r _ <&3
	(
		trap - EXIT INT TERM
		(runjob "$j") 2>"$WORK/res/$j.err" || true
		echo >&3
	) &
done
wait
exec 3>&-
for j in $(awk -F'\t' '$2 == "all" {print $1}' "$WORK/jobs"); do
	(runjob "$j") 2>"$WORK/res/$j.err" || true
done
trap - INT TERM

# Collect in the job list's order, so what is printed does not depend on
# which run finished first.
j=1
while [ "$j" -le "$runs" ]; do
	[ ! -s "$WORK/res/$j.err" ] || cat "$WORK/res/$j.err" >&2
	r=$(cat "$WORK/res/$j" 2>/dev/null || true)
	case $r in
	"ok "*) echo "${r#ok }" >>"$WORK/actual" ;;
	fail) fail=1 ;;
	*)
		echo "tla:check: run $j ($(sed -n "${j}p" "$WORK/jobs" | cut -f8,7 | tr '\t' ' ')) reported nothing" >&2
		fail=1
		;;
	esac
	[ ! -s "$WORK/res/$j.partial" ] || cat "$WORK/res/$j.partial" >>"$WORK/partial"
	j=$((j + 1))
done
sort -u "$WORK/actual" -o "$WORK/actual"
[ -z "${TLA_ACTUAL:-}" ] || cp "$WORK/actual" "$TLA_ACTUAL"
grep -v '^\s*\(#\|$\)' "$EXPECT" | sed 's/[[:space:]]*#.*$//; s/[[:space:]][[:space:]]*/ /g' | sort -u >"$WORK/expected"
case $SCOPE in
G) grep -v '^specs/' "$WORK/expected" >"$WORK/expected.scope" || true ;;
H) grep '^specs/' "$WORK/expected" >"$WORK/expected.scope" || true ;;
all) cp "$WORK/expected" "$WORK/expected.scope" ;;
esac
mv "$WORK/expected.scope" "$WORK/expected"
# The Go checker alone answers for the order-free numbers only (above);
# TLC (tlc, and both, whose result is TLC's) for every number.
if [ "$CHECKER" = go ]; then
	order_free <"$WORK/expected" >"$WORK/expected.cmp"
	order_free <"$WORK/actual" >"$WORK/actual.cmp"
else
	cp "$WORK/expected" "$WORK/expected.cmp"
	cp "$WORK/actual" "$WORK/actual.cmp"
fi
if ! diff -u "$WORK/expected.cmp" "$WORK/actual.cmp" >"$WORK/diff"; then
	echo "tla:check: what the runs report is not scripts/tla-expect.txt (- listed, + found; the verdict and the counts must both match):" >&2
	cat "$WORK/diff" >&2
	fail=1
fi
[ "$fail" = 0 ] || exit 1
case $CHECKER in
tlc) by="TLC" ;;
go) by="the Go checker (a violated invariant's states= not compared)" ;;
both)
	np=0
	[ ! -s "$WORK/partial" ] || np=$(grep -c . "$WORK/partial")
	by="TLC and the Go checker, which agree on every verdict, whole-state-space count and depth ($np violated invariants' partial counts differ: recorded, not compared)"
	;;
esac
case $SCOPE in
G) by="$by, scope G (the generated modules; docs/specs left out)" ;;
H) by="$by, scope H (docs/specs only)" ;;
esac
echo "tla:check: $(grep -c ' violated ' "$WORK/actual") checks violated and $(grep -c ' holds ' "$WORK/actual") holding as listed, with their distinct-state counts, over $runs runs by $by; every module parses and every run explores a state"
