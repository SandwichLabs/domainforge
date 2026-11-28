#!/usr/bin/env bash
# The playground's browser tests once, with the flake rule (docs/playground.md,
# The exit test): run the suite; rerun only the tests that failed (by name),
# up to twice; a test that fails and then passes is a flake, recorded in the
# flake log (date, SHA, test) and printed in a FLAKY line. The run passes
# only when every test passed at least once and no test has two or more
# flakes recorded within the log's last 20 runs (then: "investigate a race:
# TEST"; past flakes were real races, so a retry must never hide one).
# A failure no test is named for (a build error, a panic, the timeout)
# fails at once, with no rerun.
#
# `task web:smoke:gate` runs this with the pinned Chrome (gate.sh full's
# web-smoke); `task web:smoke` (CI) is the plain run.
#
# Settings, for the script's own test (scripts/scripts-test.sh):
#   WEB_SMOKE_DIR    where go test runs (the repository's root)
#   WEB_SMOKE_PKG    the package (./internal/playground/)
#   WEB_SMOKE_RUN    the first run's -run pattern (^TestBrowser)
#   WEB_SMOKE_FLAGS  go test's other flags (-tags browser -count=1 -parallel 4 -timeout 10m)
#   FLAKES_LOG       the log (default the main checkout's dist/gates/flakes.log,
#                    beside the git common dir, so every worktree's runs count
#                    in one window; `task clean` there removes it)
#   FLAKES_SHA       the SHA recorded (git rev-parse --short=12 HEAD)
#   FLAKES_BRANCH    the branch recorded (the checked-out one; detached: the SHA)
#
# The log has one line a run ("DATE SHA run pass|fail branch=B") and one a
# flake ("DATE SHA flaky TEST branch=B"), written before its run's line;
# the window counts branch B's lines only (lines from before the branch
# was recorded count for none). Once a race is fixed, delete that test's
# flaky lines of that branch only (grep -v " flaky TEST branch=B$").
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "${WEB_SMOKE_DIR:-$ROOT}"
PKG=${WEB_SMOKE_PKG:-./internal/playground/}
RUN=${WEB_SMOKE_RUN:-^TestBrowser}
read -r -a FLAGS <<<"${WEB_SMOKE_FLAGS:--tags browser -count=1 -parallel 4 -timeout 10m}"
common=$(git -C "$ROOT" rev-parse --path-format=absolute --git-common-dir 2>/dev/null || true)
if [[ -n $common && $(basename "$common") == .git ]]; then
	shared=$(dirname "$common")/dist/gates
else
	shared=$ROOT/dist/gates
fi
LOG=${FLAKES_LOG:-$shared/flakes.log}
SHA=${FLAKES_SHA:-$(git rev-parse --short=12 HEAD 2>/dev/null || echo none)}
BRANCH=${FLAKES_BRANCH:-$(git symbolic-ref --short -q HEAD 2>/dev/null || echo "$SHA")}
BRANCH=branch=${BRANCH//[[:space:]]/_}
WINDOW=20
RERUNS=2

command -v jq >/dev/null || {
	echo "web-smoke: needs jq" >&2
	exit 2
}
mkdir -p "$(dirname "$LOG")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# attempt N PATTERN runs go test -json; prints the output and leaves in
# $work/N.fail the top-level tests that started and did not pass (a fail,
# or no end at all: a panic or the timeout stops them) and in $work/N.pass
# those that passed.
attempt() {
	local n=$1 pattern=$2 rc=0
	go test -json "${FLAGS[@]}" -run "$pattern" "$PKG" >"$work/$n.json" 2>"$work/$n.stderr" || rc=$?
	cat "$work/$n.stderr" >&2
	jq -rj 'select(.Action == "output") | .Output' <"$work/$n.json" >"$work/$n.out" || true
	cat "$work/$n.out"
	top='select(.Test != null and (.Test | contains("/") | not))'
	jq -r "$top | select(.Action == \"run\") | .Test" <"$work/$n.json" | sort -u >"$work/$n.run"
	jq -r "$top | select(.Action == \"pass\" or .Action == \"skip\") | .Test" <"$work/$n.json" | sort -u >"$work/$n.pass"
	comm -23 "$work/$n.run" "$work/$n.pass" >"$work/$n.fail"
	# A failure with no test named, a panic, the timeout or a build error
	# is not a flake candidate: it fails the run at once.
	if grep -Eq '^panic: |^\[build failed\]|\[setup failed\]|^FAIL.*\[build failed\]' "$work/$n.out" "$work/$n.stderr"; then
		echo "web-smoke: go test panicked, timed out or did not build: no rerun" >&2
		return 2
	fi
	if [[ $rc != 0 && ! -s $work/$n.fail ]]; then
		echo "web-smoke: go test failed with no failing test named (exit $rc): a build error, a panic or the timeout; no rerun" >&2
		return 2
	fi
	if [[ $rc == 0 && -s $work/$n.fail ]]; then
		echo "web-smoke: go test passed but some tests did not: $(tr '\n' ' ' <"$work/$n.fail")" >&2
	fi
	return 0
}

record() { printf '%s %s %s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$SHA" "$*" "$BRANCH" >>"$LOG"; }

result=pass
if ! attempt 0 "$RUN"; then
	record run fail
	exit 1
fi
failing=$(cat "$work/0.fail")
flaky=
i=1
while [[ -n $failing && $i -le $RERUNS ]]; do
	pattern="^($(echo "$failing" | paste -sd '|'))\$"
	echo "web-smoke: rerun $i of $RERUNS: $(echo "$failing" | tr '\n' ' ')" >&2
	if ! attempt "$i" "$pattern"; then
		result=fail
		break
	fi
	passed=$(comm -12 <(echo "$failing") "$work/$i.pass")
	for t in $passed; do
		flaky="$flaky $t"
		echo "FLAKY: $t (failed, then passed on rerun $i)"
		record flaky "$t"
	done
	failing=$(comm -23 <(echo "$failing") "$work/$i.pass")
	i=$((i + 1))
done
if [[ -n $failing ]]; then
	result=fail
	for t in $failing; do echo "FAIL: $t (failed every run)"; done
fi
record run "$result"

# The two-strike rule over this branch's last WINDOW runs, this one
# included: another branch's flakes (the log is shared by every worktree)
# never strike here.
strikes=$(awk -v w="$WINDOW" -v br="$BRANCH" '
	$NF == br { line[++n] = $0; if ($3 == "run") runs[++nr] = n }
	END {
		start = (nr > w) ? runs[nr - w] + 1 : 1
		for (k = start; k <= n; k++) { split(line[k], f, " "); if (f[3] == "flaky") c[f[4]]++ }
		for (t in c) if (c[t] >= 2) print t, c[t]
	}' "$LOG" | sort)
if [[ -n $strikes ]]; then
	while read -r t c; do
		echo "web-smoke: investigate a race: $t ($c flakes in the last $WINDOW runs, $LOG)" >&2
	done <<<"$strikes"
	result=fail
fi
if [[ $result == pass ]]; then
	echo "web-smoke: pass${flaky:+ (flaky:$flaky)}"
	exit 0
fi
echo "web-smoke: fail" >&2
exit 1
