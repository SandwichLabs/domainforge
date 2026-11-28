#!/usr/bin/env bash
# The gates, in two tiers (CLAUDE.md, Working in this repo):
#
#   scripts/gate.sh fast                 the builder's, every round: check,
#                                        test, test-tui, tla-g-go,
#                                        test-touched, scripts
#   scripts/gate.sh full                 the lead's, once, on the final tree:
#                                        check, test-noprop, test-tui, tla-g,
#                                        tla-h-opfs, tla-h-rest, property,
#                                        tui-smoke, web-smoke, wasm-smoke,
#                                        checkout, pele, eval-ts, scripts
#   scripts/gate.sh fast|full --only GATE[,GATE]   only those gates, added
#                                        to the tree's table (each fits a
#                                        9-minute tool call)
#   scripts/gate.sh status [fast|full]   the table for the current tree
#                                        (default full); exits 1 unless
#                                        every gate of the tier passed
#   scripts/gate.sh fresh DIR            the packages (./dir) DIR's test
#                                        and test-tui ran (or found in the
#                                        test cache): test-touched's
#                                        filter, for scripts-test.sh
#   scripts/gate.sh key                  the current tree's <key>
#   scripts/gate.sh deal K TIMES         test-tui's dealing of the names on
#                                        stdin to K shards, for
#                                        scripts-test.sh
#   scripts/gate.sh node MIN             the node gates' check (node_check):
#                                        runs (warning off the pin) at MIN
#                                        or later, exits 1 with the reason
#                                        below it, for scripts-test.sh
#   scripts/gate.sh orphans PKG JSON...  the goldens under PKG's
#                                        testdata/golden that no go test
#                                        -json output (JSON) says it read:
#                                        test-tui's orphan check, for
#                                        scripts-test.sh
#
# Each gate runs as its own step under a time limit, logs to
# dist/gates/<key>/<gate>.log and leaves its result in <gate>.result; the
# script then prints one table (gate, result, seconds, log, note: the first
# failing test, a FLAKY test, why a gate was skipped) and exits 1 if any
# gate of the tier failed or has not run. <key> is HEAD's short SHA, plus
# the working tree's hash when it differs from HEAD (staged, unstaged and
# untracked files): a table is the tree's it was run on, never HEAD's alone.
# Only the newest KEEP_TREES (default 30) tree directories are kept.
#
# The go test gates run go test -json: the log keeps the usual output, then
# the 20 slowest tests and subtests; <gate>.times lists every one (seconds,
# package, test, result). What is shared by every checkout of the
# repository (the worktrees too) lives in the main checkout's dist/gates
# (SHARED, beside the git common dir): web-smoke's flakes.log and
# tui-times.txt, the TUI tests' last seconds that test-tui's shards are
# dealt by.
#
# The gates:
#   check         task check:static: task check less its test (blobs, fmt,
#                 tidy, gen:check, vet, lint, build, wasm)
#   test          task test's go test -race on every package but
#                 internal/tui
#   test-noprop   the full tier's test: the same less TestProperty_, which
#                 the property gate runs in full (a superset); its own
#                 result, so it never stands in for the fast tier's test
#   test-tui      the same on internal/tui (serial tests, ~7 minutes in one
#                 process), as TUI_SHARDS (default 4) go test -run
#                 processes at once over go test -list's names, dealt by
#                 their last seconds (tui-times.txt: the longest first, each
#                 to the least loaded shard; unknown names count as the
#                 mean); check, test and test-tui together are task check,
#                 test for test, each gate with its own clock (task check in
#                 one gate neared 540 s)
#   tla-g-go      the Go checker on the generated modules (TLA_CHECKER=go
#                 TLA_SCOPE=G)
#   test-touched  go test -race on the packages the change against
#                 GATE_BASE (default origin/main) touches, and their direct
#                 importers, less those this tree's test or test-tui covered
#                 (passed, and its log has an ok line for the package, run
#                 or "(cached)": Go's test cache keys on the files and
#                 environment a test reads, as task test and CI trust; it
#                 does not track what a subprocess reads (node or tsc, sh,
#                 the built binary): the gates that depend on those, eval-ts,
#                 scripts, tui-smoke and web-smoke, run on their own with
#                 -count=1 or no go test cache, so they are unaffected);
#                 internal/tui through test-tui's shards; skipped when no Go
#                 package changed or they covered them all
#   tla-g         TLC and the Go checker on the generated modules
#                 (TLA_CHECKER=both TLA_SCOPE=G)
#   tla-h-opfs    the same on docs/specs/OpfsProjects.cfg (TLA_SCOPE=H-opfs),
#                 when TLA_SCOPE=auto says the change touches what docs/specs
#                 model; skipped (a pass) otherwise
#   tla-h-rest    the same on every other .cfg (TLA_SCOPE=H-rest); together
#                 they are tla-h, in two gates so neither nears its limit
#   property      task test:property with PROPERTY_PARALLEL (default 8 here;
#                 CI's 2 stays the task's default)
#   tui-smoke     task tui:smoke
#   web-smoke     task web:smoke:gate (one run, the flake rule, run alone)
#   wasm-smoke    task wasm:smoke
#   checkout      scripts/checkout.sh dist/domainforge, then
#                 scripts/tutorials.sh dist/domainforge (every docs/tutorials
#                 command; the evaluator sections need node 22.6+ and go;
#                 the `sh db` blocks run with the main checkout's
#                 data/v1/schemaorg-30.1.db when it exists, else are skipped)
#   pele          task docs:diagrams: every Mermaid diagram the docs target
#                 writes (checkout, spec/, the hostile fixture) through the
#                 pinned Pele under node; skipped (a pass, the reason in
#                 its note) without node 22+; another node than
#                 .node-version's runs with a warning
#   eval-ts       task eval:ts: the eval target's TypeScript runtime against
#                 the Go one (the T2 corpus, scripts/eval-ts.mjs), every
#                 emitted eval.test.ts under node --test, and the pinned tsc
#                 on every emitted module; as pele, from node 22.6
#   scripts       scripts/scripts-test.sh (task scripts:test without its
#                 build): the gate scripts' own tests
#
# CI (.github/workflows/ci.yml) runs the full tier's gates as its jobs (the
# map is in its header) and these, which no gate runs: govulncheck, task
# lint:openapi (network), the macOS legs of build-smoke and tui-smoke, and
# the property tests' default subset on pull requests. Node is the one
# .node-version pins, there (setup-node) and here (node_check: another node
# runs with a warning).
#
# The binary is built once (task build) before the gates; the TLA+ and
# checkout gates use it, never a task with build as a dependency. Without
# --only, gates that do not contend run together (wasm-smoke, checkout,
# pele, eval-ts and scripts beside tla-g; test (test-noprop) beside
# test-tui, after check, as task check runs them; tla-g-go and scripts
# beside test-touched, which follows test and test-tui: it reads their
# logs); check, tla-h-opfs, tla-h-rest, property, tui-smoke and web-smoke
# each run alone.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"

FAST="check test test-tui tla-g-go test-touched scripts"
FULL="check test-noprop test-tui tla-g tla-h-opfs tla-h-rest property tui-smoke web-smoke wasm-smoke checkout pele eval-ts scripts"
BASE=${GATE_BASE:-origin/main}
KEEP_TREES=${KEEP_TREES:-30}

# shared_dir prints the main checkout's dist/gates (beside the git common
# dir, so every worktree finds the same one), or this checkout's when git
# has no such directory to name.
shared_dir() {
	local common
	common=$(git rev-parse --path-format=absolute --git-common-dir 2>/dev/null) || common=
	if [[ -n $common && $(basename "$common") == .git ]]; then
		echo "$(dirname "$common")/dist/gates"
	else
		echo "$ROOT/dist/gates"
	fi
}
SHARED=$(shared_dir)

# tutorial_db prints the schema.org database the tutorials' `sh db` blocks
# install (DOMAINFORGE_TUTORIAL_DB, scripts/tutorials.sh): the caller's if
# set, else the main checkout's data/v1/schemaorg-30.1.db (found as
# shared_dir finds dist/gates) when it exists, else nothing (they are
# skipped, as in CI).
tutorial_db() {
	if [[ -n ${DOMAINFORGE_TUTORIAL_DB:-} ]]; then
		echo "$DOMAINFORGE_TUTORIAL_DB"
		return
	fi
	local db
	db=$(dirname "$(dirname "$SHARED")")/data/v1/schemaorg-30.1.db
	[[ -f $db ]] && echo "$db"
	return 0
}

usage() {
	echo "usage: scripts/gate.sh fast|full [--only GATE[,GATE]] | status [fast|full] | fresh DIR | key | deal K TIMES | node MIN | orphans PKG JSON..." >&2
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

# prune_trees KEEP removes all but the newest KEEP_TREES tree directories
# of this checkout's dist/gates (by modification time; directories named
# as key names them only, never KEEP itself or the shared files).
prune_trees() {
	local keep=$1 d n=0
	while IFS= read -r d; do
		[[ $d != "$keep" ]] || continue
		n=$((n + 1))
		((n >= KEEP_TREES)) || continue
		rm -rf -- "$d"
	done < <(find "$ROOT/dist/gates" -mindepth 1 -maxdepth 1 -type d -regextype posix-extended \
		-regex '.*/[0-9a-f]{12}(-tree-[0-9a-f]{12})?' -printf '%T@\t%p\n' | sort -rn | cut -f2-)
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

# fresh DIR prints the packages (./dir) DIR's test and test-tui covered:
# an "ok <import path> <seconds>s" or "ok <import path> (cached)" line in
# the gate's log (Go's test cache vouches for a cached pass: it keys on
# the test binary, its flags and the files and environment it reads), and
# only when that gate's .result says pass. Anything else (no result, a
# failed or killed gate, no log, a FAIL line) prints nothing for it, so
# test-touched runs it: the filter fails closed.
fresh() {
	local dir=$1 mod g
	mod=$(go list -m)
	for g in test test-tui; do
		[[ -f $dir/$g.result && -f $dir/$g.log ]] || continue
		[[ $(cut -f2 "$dir/$g.result") == pass ]] || continue
		sed -n -E 's|^ok[[:space:]]+([^[:space:]]+)[[:space:]]+([0-9]+(\.[0-9]+)?s\|\(cached\))([[:space:]].*)?$|\1|p' "$dir/$g.log" |
			grep -E "^$mod(/|\$)" || true
	done | sed "s|^$mod\$|.|; s|^$mod/|./|" | sort -u
}

# gotest_report NAME JSON prints go test -json's output (JSON) as go test
# without -v prints it (each package's lines and build output, a failed
# test's output; -json alone logs every test's), lines that are not JSON
# as they are, then the 20 slowest tests (subtests too: a parallel
# test's own time leaves its subtests out); NAME.times keeps them
# all (seconds, package, test, result), slowest first.
gotest_report() {
	local name=$1 json=$2
	jq -Rsrj '[split("\n")[] | select(length > 0) | . as $l | (try fromjson catch null) as $e
			| if ($e | type) == "object" then $e else {raw: $l} end] as $ev
		| ([$ev[] | select(.Action == "fail" and .Test != null) | {key: "\(.Package) \(.Test)", value: true}] | from_entries) as $failed
		| $ev[] | if .raw then .raw + "\n"
			elif (.Action == "output" or .Action == "build-output") and (.Test == null or $failed["\(.Package) \(.Test)"]) then .Output
			else empty end' <"$json"
	jq -Rr 'fromjson? | select(type == "object" and (.Action == "pass" or .Action == "fail" or .Action == "skip") and .Test != null) | [(.Elapsed // 0), (.Package // "" | sub("^.*/"; "")), .Test, .Action] | @tsv' <"$json" |
		sort -t$'\t' -k1,1gr -k3,3 >"$dir/$name.times"
	echo "-- the 20 slowest tests (seconds, package, test, result; all of them in ${dir#"$ROOT"/}/$name.times)"
	head -20 "$dir/$name.times"
}

# gotest NAME LIMIT ARGS... runs go test -json ARGS under the time limit
# and reports it (gotest_report); its exit is go test's (or timeout's).
gotest() {
	local name=$1 lim=$2 rc=0
	shift 2
	timeout -k 10 "$lim" go test -json "$@" >"$dir/$name.json" 2>&1 || rc=$?
	gotest_report "$name" "$dir/$name.json"
	rm -f "$dir/$name.json"
	return "$rc"
}

# TUI_PKG is test-tui's package; test runs every other one. Its tests are
# serial (no t.Parallel), so test-tui runs them in TUI_SHARDS go test
# processes at once, each a -run of some of its top-level names.
TUI_PKG=./internal/tui
TUI_SHARDS=${TUI_SHARDS:-4}
TUI_TIMES=$SHARED/tui-times.txt

# notui_packages prints the import paths of every package but TUI_PKG.
notui_packages() {
	local tui
	tui=$(go list "$TUI_PKG")
	go list ./... | grep -vxF "$tui"
}

# deal K TIMES prints "shard<TAB>name" for each name on stdin: longest
# first (TIMES' seconds, "name<TAB>seconds"; a name it lacks counts as
# the mean, 1 s without any), each to the least loaded of K shards.
deal() {
	awk -v f="$2" 'BEGIN {
			FS = "\t"
			while ((getline l < f) > 0) { split(l, a, "\t"); if (a[2] + 0 > 0) { t[a[1]] = a[2] + 0; sum += a[2]; n++ } }
		}
		{ names[++m] = $1 }
		END { mean = n ? sum / n : 1; for (i = 1; i <= m; i++) printf "%f\t%s\n", (names[i] in t) ? t[names[i]] : mean, names[i] }' |
		sort -t$'\t' -k1,1gr -k2,2 |
		awk -F'\t' -v k="$1" '{ b = 0; for (i = 1; i < k; i++) if (load[i] < load[b]) b = i; load[b] += $1; print b "\t" $2 }'
}

# GOLDEN_READS starts the line goldentest.Main prints under
# DOMAINFORGE_GOLDEN_READS (goldentest.ReadsPrefix): the goldens one
# process compared.
GOLDEN_READS="goldentest reads:"

# golden_reads JSON prints the golden paths go test -json's output (JSON)
# says its process compared, one a line (Main prints one a line too: a
# long line could reach test2json in pieces).
golden_reads() {
	jq -Rr --arg p "$GOLDEN_READS" 'fromjson? | select(type == "object" and .Action == "output" and .Test == null)
		| .Output | select(startswith($p + " ")) | ltrimstr($p + " ") | rtrimstr("\n")' <"$1"
}

# golden_orphans PKG READS prints the files under PKG's testdata/golden
# (relative to PKG, as goldentest records them) that READS does not list.
golden_orphans() {
	local pkg=${1#./}
	[[ -d $pkg/testdata/golden ]] || return 0
	comm -23 <(find "$pkg/testdata/golden" -type f | sed "s|^$pkg/||" | LC_ALL=C sort) <(LC_ALL=C sort -u "$2")
}

# test_tui LIMIT NAME runs TUI_PKG's tests (task test's flags) in
# TUI_SHARDS shards under the time limit, logging as gate NAME, and fails
# unless every shard passed. The shards are the names go test -list
# prints, dealt by their last seconds (deal over TUI_TIMES, which the run
# then updates); each prints its own ok line, so fresh sees the package
# only when the gate passed.
test_tui() {
	local lim=$1 name=$2 list names other n i re dealt pids=() bad=0
	: >"$dir/$name.reads"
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
	dealt=$(echo "$names" | deal "$TUI_SHARDS" "$TUI_TIMES")
	echo "$name: $n top-level names in $TUI_SHARDS shards, dealt by ${TUI_TIMES/#"$HOME"/\~}"
	for ((i = 0; i < TUI_SHARDS; i++)); do
		re=$(echo "$dealt" | awk -F'\t' -v i="$i" '$1 == i { print $2 }' | paste -sd'|')
		[[ -n $re ]] || continue
		DOMAINFORGE_GOLDEN_READS=1 timeout -k 10 "$lim" go test -json -race -timeout 10m -run "^($re)\$" "$TUI_PKG" >"$dir/$name.$i.json" 2>&1 &
		pids+=("$i:$!")
	done
	local p
	for p in "${pids[@]}"; do
		i=${p%%:*}
		wait "${p#*:}" || bad=$?
		echo "-- shard $i"
		golden_reads "$dir/$name.$i.json" >>"$dir/$name.reads"
		gotest_report "$name.$i" "$dir/$name.$i.json" | sed '/^-- the 20 slowest/,$d' | { grep -v "^$GOLDEN_READS" || true; }
		rm -f "$dir/$name.$i.json"
	done
	# No shard runs every test, so goldentest.Main's orphan check runs in
	# none; each shard prints the goldens it compared instead, and a golden
	# none of them read fails the gate (only when they all passed: a failed
	# test may not have reached its golden).
	if ((bad == 0)); then
		local orphans
		orphans=$(golden_orphans "$TUI_PKG" "$dir/$name.reads")
		if [[ -n $orphans ]]; then
			echo "gate.sh: golden files no shard read (remove each, or restore the test that compared it):"
			echo "$orphans" | sed 's/^/  /'
			bad=1
		fi
	fi
	rm -f "$dir/$name.reads"
	# One .times for the gate, slowest first; then the shared seconds:
	# this run's for the names it ran, the last ones for the rest, only
	# names that still exist.
	for ((i = 0; i < TUI_SHARDS; i++)); do
		[[ ! -f $dir/$name.$i.times ]] || cat "$dir/$name.$i.times"
		rm -f "$dir/$name.$i.times"
	done | sort -t$'\t' -k1,1gr -k3,3 >"$dir/$name.times"
	echo "-- the 20 slowest tests (seconds, package, test, result; all of them in ${dir#"$ROOT"/}/$name.times)"
	head -20 "$dir/$name.times"
	mkdir -p "$SHARED"
	local tmp
	tmp=$(mktemp "$SHARED/.tui-times.XXXXXX")
	{
		awk -F'\t' '$4 == "pass" { print $3 "\t" $1 }' "$dir/$name.times"
		[[ ! -f $TUI_TIMES ]] || cat "$TUI_TIMES"
	} | awk -F'\t' -v names="$(echo "$names" | paste -sd' ')" 'BEGIN { n = split(names, a, " "); for (i = 1; i <= n; i++) want[a[i]] = 1 }
		($1 in want) && !($1 in seen) { seen[$1] = 1; print }' | sort >"$tmp"
	mv -f "$tmp" "$TUI_TIMES"
	return "$bad"
}

# node_check MIN is the node gates' one check. Node at .node-version
# (CI's setup-node reads the same file) runs quietly. Any other node at
# MIN (major.minor: 22.0 for pele, 22.6's type stripping for eval-ts) or
# later runs too, with a warning on stdout naming the pin (the gate's log
# keeps it). Below MIN, or with no node, it fails and prints
# why: the gate is then skip with that reason, never a silent pass.
node_check() {
	local min=$1 want have
	want=$(tr -d '[:space:]v' <"$ROOT/.node-version")
	have=$(node --version 2>/dev/null | sed 's/^v//') || have=
	if [[ -z $have ]] || [[ $(printf '%s\n%s.0\n' "$have" "$min" | sort -V | head -1) != "$min.0" && $have != "$min.0" ]]; then
		echo "node $min or later is not installed (found: ${have:-none}; .node-version pins $want)"
		return 1
	fi
	if [[ $have != "$want" ]]; then
		echo "warning: node $have is not the $want .node-version pins (CI runs $want); running with it"
	fi
	return 0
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
		test | test-noprop)
			# task test's go test, less TUI_PKG (and, in the full tier,
			# the property tests: the property gate runs them in full).
			local skip=()
			[[ $g == test ]] || skip=(-skip '^TestProperty_')
			if pkgs=$(notui_packages); then
				# shellcheck disable=SC2086 # one package a word
				gotest "$g" "$lim" -race -timeout 10m "${skip[@]}" $pkgs || rc=$?
			else
				echo "gate.sh: go list failed"
				rc=1
			fi
			;;
		test-tui) test_tui "$lim" "$g" || rc=$? ;;
		tla-g-go) TLA_TIMES=1 TLA_CHECKER=go TLA_SCOPE=G timeout -k 10 "$lim" scripts/tla-check.sh dist/domainforge || rc=$? ;;
		tla-g) TLA_TIMES=1 TLA_CHECKER=both TLA_SCOPE=G timeout -k 10 "$lim" scripts/tla-check.sh dist/domainforge || rc=$? ;;
		tla-h-opfs | tla-h-rest)
			scope=$(TLA_BASE=$BASE scripts/tla-check.sh --resolve-scope dist/domainforge) || scope=all
			if [[ $scope == G ]]; then
				echo "skipped: TLA_SCOPE=auto: nothing H models changed against $BASE"
				rc=skip
			else
				TLA_TIMES=1 TLA_CHECKER=both TLA_SCOPE=H-${g#tla-h-} timeout -k 10 "$lim" scripts/tla-check.sh dist/domainforge || rc=$?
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
				echo "test and test-tui covered: $(echo "$covered" | tr '\n' ' ')"
				pkgs=$left
			fi
			if [[ $rc == skip ]]; then
				:
			elif [[ -z $pkgs ]]; then
				echo "skipped: test and test-tui covered every touched package on this tree"
				rc=skip
			else
				echo "packages: $(echo "$pkgs" | tr '\n' ' ')"
				# internal/tui through the shards, beside the rest.
				local tuipid= rest
				rest=$(echo "$pkgs" | grep -vxF "$TUI_PKG" || true)
				if [[ $rest != "$pkgs" ]]; then
					test_tui "$lim" "$g-tui" >"$dir/$g-tui.out" 2>&1 &
					tuipid=$!
				fi
				if [[ -n $rest ]]; then
					# shellcheck disable=SC2086 # one package a word
					gotest "$g" "$lim" -race -timeout 10m $rest || rc=$?
				fi
				if [[ -n $tuipid ]]; then
					wait "$tuipid" || rc=$?
					cat "$dir/$g-tui.out"
					rm -f "$dir/$g-tui.out"
				fi
			fi
			;;
		property)
			PROPERTY_PARALLEL=${PROPERTY_PARALLEL:-8} timeout -k 10 "$lim" task test:property -- -json >"$dir/$g.json" 2>&1 || rc=$?
			gotest_report "$g" "$dir/$g.json"
			rm -f "$dir/$g.json"
			;;
		tui-smoke) timeout -k 10 "$lim" task tui:smoke || rc=$? ;;
		web-smoke) timeout -k 10 "$lim" task web:smoke:gate || rc=$? ;;
		wasm-smoke) timeout -k 10 "$lim" task wasm:smoke || rc=$? ;;
		checkout) { timeout -k 10 "$lim" scripts/checkout.sh dist/domainforge && DOMAINFORGE_TUTORIAL_DB=$(tutorial_db) timeout -k 10 "$lim" scripts/tutorials.sh dist/domainforge; } || rc=$? ;;
		scripts) timeout -k 10 "$lim" scripts/scripts-test.sh || rc=$? ;;
		pele)
			if why=$(node_check 22.0); then
				[[ -z $why ]] || echo "$why"
				timeout -k 10 "$lim" task docs:diagrams || rc=$?
			else
				echo "skipped: $why"
				rc=skip
			fi
			;;
		eval-ts)
			if why=$(node_check 22.6); then
				[[ -z $why ]] || echo "$why"
				timeout -k 10 "$lim" task eval:ts || rc=$?
			else
				echo "skipped: $why"
				rc=skip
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
key)
	[[ $# -eq 0 ]] || usage
	key
	exit 0
	;;
deal)
	[[ $# -eq 2 ]] || usage
	deal "$1" "$2"
	exit 0
	;;
node)
	[[ $# -eq 1 ]] || usage
	node_check "$1"
	exit $?
	;;
orphans)
	[[ $# -ge 1 ]] || usage
	pkg=$1
	shift
	reads=$(mktemp)
	for j in "$@"; do golden_reads "$j"; done >"$reads"
	golden_orphans "$pkg" "$reads"
	rm -f "$reads"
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

command -v jq >/dev/null || {
	echo "gate.sh: needs jq (the go test gates read go test -json)" >&2
	exit 2
}
dir="$ROOT/dist/gates/$(key)"
mkdir -p "$dir"
prune_trees "$dir"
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
	step test-noprop test-tui
	step tla-g wasm-smoke checkout pele eval-ts scripts
	step tla-h-opfs
	step tla-h-rest
	step property
	step tui-smoke
	step web-smoke
fi
table "$cmd" "$dir" "$only"
