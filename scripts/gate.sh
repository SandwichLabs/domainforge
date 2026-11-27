#!/usr/bin/env bash
# The gates, in two tiers (CLAUDE.md, Working in this repo):
#
#   scripts/gate.sh fast                 the builder's, every round: check,
#                                        test, test-tui, tla-g-go,
#                                        test-touched, scripts
#   scripts/gate.sh full                 the lead's, once, on the final tree:
#                                        check, test, test-tui, tla-g, tla-h,
#                                        property, tui-smoke, web-smoke,
#                                        wasm-smoke, checkout, pele, eval-ts,
#                                        scripts
#   scripts/gate.sh fast|full --only GATE[,GATE]   only those gates, added
#                                        to the tree's table (each fits a
#                                        9-minute tool call)
#   scripts/gate.sh status [fast|full]   the table for the current tree
#                                        (default full); exits 1 unless
#                                        every gate of the tier passed
#   scripts/gate.sh fresh DIR            the packages (./dir) DIR's test
#                                        and test-tui ran fresh:
#                                        test-touched's filter, for
#                                        scripts-test.sh
#
# Each gate runs as its own step under a time limit, logs to
# dist/gates/<key>/<gate>.log and leaves its result in <gate>.result; the
# script then prints one table (gate, result, seconds, log, note: the first
# failing test, a FLAKY test, why a gate was skipped) and exits 1 if any
# gate of the tier failed or has not run. <key> is HEAD's short SHA, plus
# the working tree's hash when it differs from HEAD (staged, unstaged and
# untracked files): a table is the tree's it was run on, never HEAD's alone.
#
# The gates:
#   check         task check:static: task check less its test (blobs, fmt,
#                 tidy, gen:check, vet, lint, build, wasm)
#   test          task test's go test -race on every package but
#                 internal/tui
#   test-tui      the same on internal/tui, the long pole (serial tests,
#                 ~7 minutes in one process), as TUI_SHARDS (default 4)
#                 go test -run processes at once over go test -list's names;
#                 check, test and test-tui together are task check, test for
#                 test, each gate with its own clock (task check in one gate
#                 neared 540 s)
#   tla-g-go      the Go checker on the generated modules (TLA_CHECKER=go
#                 TLA_SCOPE=G)
#   test-touched  go test -race -count=1 on the packages the change against
#                 GATE_BASE (default origin/main) touches, and their direct
#                 importers, less those this tree's test or test-tui
#                 already ran fresh (passed, and its log has an ok line with
#                 a time, not "(cached)": the same go test -race, so the same
#                 coverage); skipped when no Go package changed or they ran
#                 them all
#   tla-g         TLC and the Go checker on the generated modules
#                 (TLA_CHECKER=both TLA_SCOPE=G)
#   tla-h         the same on docs/specs, when TLA_SCOPE=auto says the change
#                 touches what they model; skipped (a pass) otherwise
#   property      task test:property with PROPERTY_PARALLEL (default 8 here;
#                 CI's 2 stays the task's default)
#   tui-smoke     task tui:smoke
#   web-smoke     task web:smoke:gate (one run, the flake rule, run alone)
#   wasm-smoke    task wasm:smoke
#   checkout      scripts/checkout.sh dist/domainforge
#   pele          task docs:diagrams: every Mermaid diagram the docs target
#                 writes (checkout, spec/, the hostile fixture) through the
#                 pinned Pele under node; skipped (a pass) without node 22+
#   eval-ts       task eval:ts: the eval target's TypeScript runtime against
#                 the Go one (the T2 corpus, scripts/eval-ts.mjs), every
#                 emitted eval.test.ts under node --test, and the pinned tsc
#                 on every emitted module; skipped (a pass) without node 22.6+
#   scripts       scripts/scripts-test.sh (task scripts:test without its
#                 build): the gate scripts' own tests
#
# The binary is built once (task build) before the gates; the TLA+ and
# checkout gates use it, never a task with build as a dependency. Without
# --only, gates that do not contend run together (wasm-smoke, checkout,
# pele, eval-ts and scripts beside tla-g; test beside test-tui, after
# check, as task check runs them; tla-g-go and scripts beside test-touched,
# which follows test and test-tui: it reads their logs); check, tla-h,
# property, tui-smoke and web-smoke each run alone.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"

FAST="check test test-tui tla-g-go test-touched scripts"
FULL="check test test-tui tla-g tla-h property tui-smoke web-smoke wasm-smoke checkout pele eval-ts scripts"
BASE=${GATE_BASE:-origin/main}

usage() {
	echo "usage: scripts/gate.sh fast|full [--only GATE[,GATE]] | status [fast|full] | fresh DIR" >&2
	exit 2
}

# limit GATE prints its time limit in seconds.
limit() {
	case $1 in
	tla-g-go | wasm-smoke | checkout | pele | eval-ts | scripts) echo 300 ;;
	tui-smoke) echo 360 ;;
	*) echo 540 ;;
	esac
}

# key prints the directory name of the current tree's results.
key() {
	local sha tree idx
	sha=$(git rev-parse --short=12 HEAD)
	idx=$(mktemp)
	cp "$(git rev-parse --git-path index)" "$idx"
	tree=$(GIT_INDEX_FILE=$idx git add -A . >/dev/null 2>&1 && GIT_INDEX_FILE=$idx git write-tree)
	rm -f "$idx"
	if [[ $tree == "$(git rev-parse 'HEAD^{tree}')" ]]; then
		echo "$sha"
	else
		echo "$sha-tree-${tree:0:12}"
	fi
}

# touched_packages prints the Go packages (./dir) the change against BASE
# touches and their direct importers.
touched_packages() {
	local mb changed dirs
	mb=$(git merge-base "$BASE" HEAD 2>/dev/null) || {
		echo "./..."
		return
	}
	changed=$({ git diff --name-only "$mb" -- && git ls-files --others --exclude-standard; } | grep '\.go$' || true)
	[[ -n $changed ]] || return 0
	dirs=$(echo "$changed" | while IFS= read -r f; do
		d=$(dirname "$f")
		compgen -G "$d/*.go" >/dev/null && echo "$d"
	done | sort -u)
	[[ -n $dirs ]] || return 0
	local mod pkgs paths
	mod=$(go list -m)
	pkgs=$(go list ./...)
	# The touched import paths that are packages of this build (not
	# testdata, not excluded by build tags), then every package importing
	# one of them.
	paths=$(echo "$dirs" | sed "s|^\.\$|$mod|; s|^|$mod/|; s|^$mod/$mod\$|$mod|" | grep -Fxf <(echo "$pkgs") || true)
	[[ -n $paths ]] || return 0
	{
		echo "$paths"
		go list -f '{{.ImportPath}}{{range .Imports}} {{.}}{{end}}{{range .TestImports}} {{.}}{{end}}{{range .XTestImports}} {{.}}{{end}}' ./... |
			awk -v want="$(echo "$paths" | tr '\n' ' ')" 'BEGIN { n = split(want, w, " "); for (i = 1; i <= n; i++) t[w[i]] = 1 }
				{ for (i = 2; i <= NF; i++) if ($i in t) { print $1; break } }'
	} | sort -u | sed "s|^$mod\$|.|; s|^$mod/|./|"
}

# fresh DIR prints the packages (./dir) DIR's test and test-tui ran rather
# than took from the test cache: an "ok <import path> <seconds>s" line in
# the gate's log, and only when that gate's .result says pass. Anything
# else (no result, a failed or killed gate, no log, a cached or FAIL line)
# prints nothing for it, so test-touched runs it: the filter fails closed.
fresh() {
	local dir=$1 mod g
	mod=$(go list -m)
	for g in test test-tui; do
		[[ -f $dir/$g.result && -f $dir/$g.log ]] || continue
		[[ $(cut -f2 "$dir/$g.result") == pass ]] || continue
		sed -n -E 's|^ok[[:space:]]+([^[:space:]]+)[[:space:]]+[0-9]+(\.[0-9]+)?s([[:space:]].*)?$|\1|p' "$dir/$g.log" |
			grep -E "^$mod(/|\$)" || true
	done | sed "s|^$mod\$|.|; s|^$mod/|./|" | sort -u
}

# TUI_PKG is test-tui's package; test runs every other one. Its tests are
# serial (no t.Parallel), so test-tui runs them in TUI_SHARDS go test
# processes at once, each a -run of every TUI_SHARDS-th top-level name.
TUI_PKG=./internal/tui
TUI_SHARDS=${TUI_SHARDS:-4}

# notui_packages prints the import paths of every package but TUI_PKG.
notui_packages() {
	local tui
	tui=$(go list "$TUI_PKG")
	go list ./... | grep -vxF "$tui"
}

# test_tui runs TUI_PKG's tests (task test's flags) in TUI_SHARDS shards,
# under the time limit $1, and fails unless every shard passed. The shards
# are the names go test -list prints, dealt round robin; each prints its
# own ok line, so fresh sees the package only when the gate passed.
test_tui() {
	local lim=$1 list names other n i re pids=() bad=0
	list=$(go test -list '.*' "$TUI_PKG") || {
		echo "$list"
		echo "gate.sh: go test -list failed"
		return 1
	}
	# Benchmarks do not run in go test without -bench; anything else
	# unexpected fails rather than go unrun.
	names=$(echo "$list" | grep -E '^(Test|Example|Fuzz)[[:alnum:]_]*$' || true)
	other=$(echo "$list" | grep -vE '^((Test|Example|Fuzz|Benchmark)[[:alnum:]_]*|ok[[:space:]].*)$' || true)
	if [[ -z $names || -n $other ]]; then
		echo "gate.sh: go test -list: no tests, or lines not a test name: $other"
		return 1
	fi
	n=$(echo "$names" | wc -l)
	echo "test-tui: $n top-level names in $TUI_SHARDS shards"
	for ((i = 0; i < TUI_SHARDS; i++)); do
		re=$(echo "$names" | awk -v k="$TUI_SHARDS" -v i="$i" 'NR % k == i' | paste -sd'|')
		[[ -n $re ]] || continue
		timeout -k 10 "$lim" go test -race -timeout 10m -run "^($re)\$" "$TUI_PKG" >"$dir/test-tui.$i.out" 2>&1 &
		pids+=($!)
	done
	for i in "${!pids[@]}"; do
		wait "${pids[$i]}" || bad=$?
		echo "-- shard $i"
		cat "$dir/test-tui.$i.out"
		rm -f "$dir/test-tui.$i.out"
	done
	return "$bad"
}

# run_gate GATE runs one gate and writes its .log and .result.
run_gate() {
	local g=$1 dir=$2 log rc=0 start end secs note=
	log="$dir/$g.log"
	local lim
	lim=$(limit "$g")
	start=$(date +%s)
	{
		echo "== gate $g, limit ${lim}s, $(date -u +%Y-%m-%dT%H:%M:%SZ), tree $(basename "$dir")"
		case $g in
		check) timeout -k 10 "$lim" task check:static || rc=$? ;;
		test)
			# task test's go test, less TUI_PKG.
			if pkgs=$(notui_packages); then
				# shellcheck disable=SC2086 # one package a word
				timeout -k 10 "$lim" go test -race -timeout 10m $pkgs || rc=$?
			else
				echo "gate.sh: go list failed"
				rc=1
			fi
			;;
		test-tui) test_tui "$lim" || rc=$? ;;
		tla-g-go) TLA_CHECKER=go TLA_SCOPE=G timeout -k 10 "$lim" scripts/tla-check.sh dist/domainforge || rc=$? ;;
		tla-g) TLA_CHECKER=both TLA_SCOPE=G timeout -k 10 "$lim" scripts/tla-check.sh dist/domainforge || rc=$? ;;
		tla-h)
			scope=$(TLA_BASE=$BASE scripts/tla-check.sh --resolve-scope dist/domainforge) || scope=all
			if [[ $scope == G ]]; then
				echo "skipped: TLA_SCOPE=auto: nothing H models changed against $BASE"
				rc=skip
			else
				TLA_CHECKER=both TLA_SCOPE=H timeout -k 10 "$lim" scripts/tla-check.sh dist/domainforge || rc=$?
			fi
			;;
		test-touched)
			pkgs=$(touched_packages)
			if [[ -z $pkgs ]]; then
				echo "skipped: no Go package changed against $BASE"
				rc=skip
			elif [[ $pkgs != ./... ]] && ran=$(fresh "$dir") && [[ -n $ran ]] &&
				left=$(comm -23 <(echo "$pkgs" | sort -u) <(echo "$ran")) &&
				covered=$(comm -12 <(echo "$pkgs" | sort -u) <(echo "$ran")) &&
				[[ -n $covered ]]; then
				echo "touched: $(echo "$pkgs" | tr '\n' ' ')"
				echo "test and test-tui ran fresh: $(echo "$covered" | tr '\n' ' ')"
				pkgs=$left
			fi
			if [[ $rc == skip ]]; then
				:
			elif [[ -z $pkgs ]]; then
				echo "skipped: test and test-tui ran every touched package fresh on this tree"
				rc=skip
			else
				echo "packages: $(echo "$pkgs" | tr '\n' ' ')"
				# shellcheck disable=SC2086 # one package a word
				timeout -k 10 "$lim" go test -race -count=1 $pkgs || rc=$?
			fi
			;;
		property) PROPERTY_PARALLEL=${PROPERTY_PARALLEL:-8} timeout -k 10 "$lim" task test:property || rc=$? ;;
		tui-smoke) timeout -k 10 "$lim" task tui:smoke || rc=$? ;;
		web-smoke) timeout -k 10 "$lim" task web:smoke:gate || rc=$? ;;
		wasm-smoke) timeout -k 10 "$lim" task wasm:smoke || rc=$? ;;
		checkout) timeout -k 10 "$lim" scripts/checkout.sh dist/domainforge || rc=$? ;;
		scripts) timeout -k 10 "$lim" scripts/scripts-test.sh || rc=$? ;;
		pele)
			major=$(node --version 2>/dev/null | sed -n 's/^v\([0-9][0-9]*\)\..*/\1/p')
			if [[ -z $major || $major -lt 22 ]]; then
				echo "skipped: node 22 or later is not installed (found: $(node --version 2>/dev/null || echo none))"
				rc=skip
			else
				timeout -k 10 "$lim" task docs:diagrams || rc=$?
			fi
			;;
		eval-ts)
			# Type stripping (a .ts module under node) came in 22.6.
			major=$(node --version 2>/dev/null | sed -n 's/^v\([0-9][0-9]*\)\..*/\1/p')
			minor=$(node --version 2>/dev/null | sed -n 's/^v[0-9][0-9]*\.\([0-9][0-9]*\)\..*/\1/p')
			if [[ -z $major || $major -lt 22 || ($major -eq 22 && ${minor:-0} -lt 6) ]]; then
				echo "skipped: node 22.6 or later is not installed (found: $(node --version 2>/dev/null || echo none))"
				rc=skip
			else
				timeout -k 10 "$lim" task eval:ts || rc=$?
			fi
			;;
		*)
			echo "unknown gate $g"
			rc=2
			;;
		esac
		echo "== exit $rc"
	} >"$log" 2>&1
	end=$(date +%s)
	secs=$((end - start))
	local result=pass
	case $rc in
	0) ;;
	skip)
		result=skip
		note=$(grep -m1 '^skipped: ' "$log" | sed 's/^skipped: //')
		;;
	124 | 137) result=fail note="over the ${lim}s limit" ;;
	*) result=fail ;;
	esac
	if [[ $result == fail && -z $note ]]; then
		note=$(grep -m1 -E -- '--- FAIL: |^FAIL: |investigate a race|^tla:check: |^task: Failed|level=error' "$log" | cut -c1-100 || true)
	fi
	if [[ $g == web-smoke ]]; then
		local fl
		fl=$(grep '^FLAKY: ' "$log" | sed 's/^FLAKY: \([^ ]*\).*/\1/' | paste -sd' ' || true)
		[[ -z $fl ]] || note="${note:+$note; }FLAKY: $fl"
	fi
	printf '%s\t%s\t%s\t%s\t%s\n' "$g" "$result" "$secs" "${log#"$ROOT"/}" "$note" >"$dir/$g.result"
}

# table TIER DIR [GATES] prints the tier's table and returns 1 unless every
# gate passed. With GATES (a --only run), its exit is those gates' alone;
# the table still shows the whole tier.
table() {
	local tier=$1 dir=$2 ran=${3:-} gates bad=0
	if [[ $tier == fast ]]; then gates=$FAST; else gates=$FULL; fi
	echo "gates ($tier) for $(basename "$dir") on $(git rev-parse --short=12 HEAD)"
	local rows g counts
	rows=$(printf 'GATE\tRESULT\tSECONDS\tLOG\tNOTE')
	for g in $gates; do
		counts=1
		[[ -z $ran || " $ran " == *" $g "* ]] || counts=
		if [[ -f $dir/$g.result ]]; then
			rows+=$'\n'$(cat "$dir/$g.result")
			case $(cut -f2 "$dir/$g.result") in pass | skip) ;; *) [[ -z $counts ]] || bad=1 ;; esac
		else
			rows+=$'\n'$(printf '%s\tnot run\t-\t-\t' "$g")
			[[ -z $counts ]] || bad=1
		fi
	done
	echo "$rows" | column -t -s $'\t'
	return $bad
}

[[ $# -ge 1 ]] || usage
cmd=$1
shift
case $cmd in
status)
	tier=${1:-full}
	[[ $tier == fast || $tier == full ]] || usage
	dir="$ROOT/dist/gates/$(key)"
	table "$tier" "$dir"
	exit $?
	;;
fresh)
	[[ $# -eq 1 ]] || usage
	fresh "$1"
	exit 0
	;;
fast) all=$FAST ;;
full) all=$FULL ;;
*) usage ;;
esac

only=
if [[ ${1:-} == --only ]]; then
	[[ -n ${2:-} ]] || usage
	only=$(echo "$2" | tr ',' ' ')
	for g in $only; do
		[[ " $all " == *" $g "* ]] || {
			echo "gate.sh: $g is not a $cmd gate ($all)" >&2
			exit 2
		}
	done
elif [[ $# -gt 0 ]]; then
	usage
fi

dir="$ROOT/dist/gates/$(key)"
mkdir -p "$dir"
if [[ -z $only ]]; then
	# A whole run starts a fresh table for the tree.
	for g in $all; do rm -f "$dir/$g.result"; done
fi
want() { [[ -z $only || " $only " == *" $1 "* ]]; }

# Build once; every gate below uses dist/domainforge as it is.
if ! task build >"$dir/build.log" 2>&1; then
	echo "gate.sh: task build failed (${dir#"$ROOT"/}/build.log)" >&2
	exit 1
fi

# step GATE...: the named gates (those wanted) together, then wait.
step() {
	local pids=() g
	for g in "$@"; do
		want "$g" || continue
		echo "gate.sh: running $g" >&2
		run_gate "$g" "$dir" &
		pids+=($!)
	done
	for p in "${pids[@]+"${pids[@]}"}"; do wait "$p" || true; done
}

if [[ $cmd == fast ]]; then
	step check
	step test test-tui
	step tla-g-go test-touched scripts
else
	step check
	step test test-tui
	step tla-g wasm-smoke checkout pele eval-ts scripts
	step tla-h
	step property
	step tui-smoke
	step web-smoke
fi
table "$cmd" "$dir" "$only"
