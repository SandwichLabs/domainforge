#!/usr/bin/env bash
# The gate scripts' own tests (task scripts:test), in a temporary directory:
#   - check-blobs.sh sees the working tree: an unstaged file grown over the
#     cap, an untracked one, an untracked binary fail; ignored files and
#     links do not; 80 % warns without failing;
#   - web-smoke.sh's flake rule on a scratch package: a fail-then-pass is
#     FLAKY and passes, a second flake of the same test within 20 runs
#     fails, one outside them does not, a test that always fails fails after
#     two reruns, and a build error fails with no rerun;
#   - gate.sh fresh, test-touched's filter: only the packages a passing
#     test or test-tui gate ran or found in the test cache; nothing for a
#     failed, missing or logless one;
#   - gate.sh deal, test-tui's shards: the longest names first, each to the
#     least loaded shard, unknown names as the mean.
#   - gate.sh orphans, test-tui's orphan check: a golden no shard's output
#     names is listed, one some shard read is not.
#   - gate.sh node, the node gates' check: .node-version's node runs
#     quietly, any other at the gate's minimum or later runs with a warning,
#     an older one or none refuses, saying why.
#   - tutorials.sh on a stub binary: sh blocks share one shell, sh norun and
#     text blocks never run, `# exit N` must be met, a failure names its block.
# tla-check.sh's runner (its pool, scopes and self-test) is tools/tlarun,
# tested by go test ./tools/tlarun. Needs jq and go.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
pass=0
fail=0
ok() {
	echo "ok   $*"
	pass=$((pass + 1))
}
bad() {
	echo "FAIL $*"
	fail=$((fail + 1))
}
expect_rc() { # WANT NAME CMD...
	local want=$1 name=$2 rc=0
	shift 2
	"$@" >"$T/out" 2>&1 || rc=$?
	if [[ $rc == "$want" ]]; then ok "$name"; else
		bad "$name (exit $rc, want $want)"
		tail -20 "$T/out"
	fi
}
has() { # NAME PATTERN: the last command's output matches
	if grep -Eq -- "$2" "$T/out"; then ok "$1"; else
		bad "$1 (no /$2/ in the output)"
		tail -20 "$T/out"
	fi
}
hasnt() {
	if grep -Eq -- "$2" "$T/out"; then
		bad "$1 (/$2/ in the output)"
		tail -20 "$T/out"
	else ok "$1"; fi
}

# --- check-blobs.sh over the working tree.
blobs=$ROOT/scripts/check-blobs.sh
r=$T/repo
mkdir "$r"
(
	cd "$r"
	git init -q
	git config user.email t@example.com
	git config user.name t
	head -c 1000 /dev/zero | tr '\0' a >small.txt
	echo 'ign*' >.gitignore
	git add small.txt .gitignore
	git commit -qm init
)
b() { (cd "$r" && MAX_BYTES=2000 "$blobs"); }
expect_rc 0 "blobs: a clean tree passes" b
head -c 3000 /dev/zero | tr '\0' a >"$r/small.txt"
expect_rc 1 "blobs: an unstaged file over the cap fails" b
has "blobs: names the unstaged file" 'small.txt \(3000 bytes\)'
git -C "$r" checkout -q small.txt
head -c 1700 /dev/zero | tr '\0' b >"$r/warn.txt"
expect_rc 0 "blobs: an untracked file at 85 % passes" b
has "blobs: and warns with its size" 'warning: warn.txt is 1700 bytes, 85 %'
rm "$r/warn.txt"
head -c 2500 /dev/zero | tr '\0' b >"$r/big file.txt"
expect_rc 1 "blobs: an untracked file over the cap fails" b
rm "$r/big file.txt"
head -c 5000 /dev/zero >"$r/ign.bin"
ln -s ign.bin "$r/link"
expect_rc 0 "blobs: an ignored file and a link to it pass" b
rm "$r/link"
printf '\0\1\2' >"$r/bin.dat"
expect_rc 1 "blobs: an untracked binary fails" b

# --- web-smoke.sh's flake rule.
m=$T/mod
mkdir "$m"
cat >"$m/go.mod" <<'EOF'
module flaketest

go 1.21
EOF
cat >"$m/flake_test.go" <<'EOF'
package flaketest

import (
	"os"
	"testing"
)

func TestStable(t *testing.T) {}

// TestFlaky fails while the file FLAKE_MARK does not exist, and makes it.
func TestFlaky(t *testing.T) {
	mark := os.Getenv("FLAKE_MARK")
	if _, err := os.Stat(mark); err != nil {
		_ = os.WriteFile(mark, nil, 0o600)
		t.Fatal("first run")
	}
}

func TestBroken(t *testing.T) {
	if os.Getenv("BROKEN") != "" {
		t.Fatal("always")
	}
}

func TestPanics(t *testing.T) {
	if os.Getenv("PANIC") != "" {
		panic("boom")
	}
}
EOF
ws() {
	WEB_SMOKE_DIR=$m WEB_SMOKE_PKG=. WEB_SMOKE_RUN='^Test' WEB_SMOKE_FLAGS='-count=1' \
		FLAKES_LOG=$T/flakes.log FLAKES_SHA=abc123 FLAKES_BRANCH=b1 FLAKE_MARK=$T/mark "$@" "$ROOT/scripts/web-smoke.sh"
}
expect_rc 0 "web-smoke: a fail-then-pass passes" ws
has "web-smoke: with a FLAKY line" '^FLAKY: TestFlaky \(failed, then passed on rerun 1\)'
hasnt "web-smoke: reruns only the failed test" 'rerun 1 of 2: .*TestStable'
if grep -q ' abc123 flaky TestFlaky branch=b1$' "$T/flakes.log" && grep -q ' abc123 run pass branch=b1$' "$T/flakes.log"; then
	ok "web-smoke: the log has the flake and the run"
else bad "web-smoke: the log lacks the flake or the run"; fi
rm "$T/mark"
expect_rc 1 "web-smoke: a second flake within 20 runs fails" ws
has "web-smoke: investigate a race" 'investigate a race: TestFlaky \(2 flakes'
# Twenty clean runs push the first two flakes out of the window.
for _ in $(seq 20); do echo "2026-01-01T00:00:00Z abc123 run pass branch=b1" >>"$T/flakes.log"; done
rm "$T/mark"
expect_rc 0 "web-smoke: a flake with the others outside the last 20 runs passes" ws
# Another branch's flakes (the log is shared by every worktree) never strike.
rm -f "$T/mark" "$T/flakes.log"
printf '2026-01-01T00:00:00Z def456 %s branch=b2\n' "flaky TestFlaky" "run pass" "flaky TestFlaky" "run pass" >"$T/flakes.log"
expect_rc 0 "web-smoke: another branch's flakes do not count" ws
rm -f "$T/mark"
expect_rc 1 "web-smoke: this branch's second flake still does" ws
rm -f "$T/mark" "$T/flakes.log"
touch "$T/mark"
expect_rc 1 "web-smoke: a test that always fails fails" ws env BROKEN=1
has "web-smoke: after two reruns" 'rerun 2 of 2: TestBroken'
has "web-smoke: naming it" '^FAIL: TestBroken \(failed every run\)'
rm -f "$T/flakes.log"
expect_rc 1 "web-smoke: a failure beside a panic fails" ws env BROKEN=1 PANIC=1
hasnt "web-smoke: with no rerun of the failure" 'rerun 1'
has "web-smoke: naming the panic" 'panicked, timed out'
echo 'package flaketest
func broken() { x }' >"$m/broken.go"
expect_rc 1 "web-smoke: a build error fails" ws
hasnt "web-smoke: with no rerun" 'rerun 1'
has "web-smoke: and says so" 'no failing test named|did not build'
rm "$m/broken.go"

# --- gate.sh fresh: what test-touched may leave to test and test-tui.
g=$T/gates
mkdir "$g"
mod=$(cd "$ROOT" && go list -m)
printf '%s\n' "ok  	$mod/internal/gen	59.968s" "ok  	$mod/internal/diff	(cached)" \
	"ok  	$mod/internal/core	12.1s	coverage: 80.0% of statements" "ok  	$mod	1s" \
	"FAIL	$mod/internal/tui	3.2s" "ok  	example.com/other	2.0s" "--- FAIL: TestX (0.00s)" >"$g/test.log"
fresh() { "$ROOT/scripts/gate.sh" fresh "$g" >"$T/out" 2>&1; }
printf 'test\tpass\t1\tlog\t\n' >"$g/test.result"
fresh
if [[ $(paste -sd' ' "$T/out") == ". ./internal/core ./internal/diff ./internal/gen" ]]; then
	ok "gate fresh: the packages a passing test ran or found cached, not failed or foreign ones"
else bad "gate fresh: got $(paste -sd' ' "$T/out")"; fi
printf 'test\tfail\t1\tlog\t\n' >"$g/test.result"
fresh
if [[ ! -s $T/out ]]; then ok "gate fresh: nothing after a failed test"; else bad "gate fresh: a failed test left $(paste -sd' ' "$T/out")"; fi
rm "$g/test.result"
fresh
if [[ ! -s $T/out ]]; then ok "gate fresh: nothing without a result"; else bad "gate fresh: no result left $(paste -sd' ' "$T/out")"; fi
printf 'test\tpass\t1\tlog\t\n' >"$g/test.result"
mv "$g/test.log" "$g/test.log.keep"
fresh
if [[ ! -s $T/out ]]; then ok "gate fresh: nothing without a log"; else bad "gate fresh: no log left $(paste -sd' ' "$T/out")"; fi
mv "$g/test.log.keep" "$g/test.log"
# test-tui's log counts beside test's, under the same rule.
printf '%s\n' "ok  	$mod/internal/tui	351.2s" >"$g/test-tui.log"
printf 'test-tui\tpass\t1\tlog\t\n' >"$g/test-tui.result"
fresh
if [[ $(paste -sd' ' "$T/out") == ". ./internal/core ./internal/diff ./internal/gen ./internal/tui" ]]; then
	ok "gate fresh: a passing test-tui adds the packages it ran"
else bad "gate fresh: with test-tui got $(paste -sd' ' "$T/out")"; fi
printf 'test\tfail\t1\tlog\t\n' >"$g/test.result"
fresh
if [[ $(paste -sd' ' "$T/out") == "./internal/tui" ]]; then
	ok "gate fresh: a passing test-tui counts after a failed test"
else bad "gate fresh: test-tui beside a failed test got $(paste -sd' ' "$T/out")"; fi
printf 'test-tui\tfail\t1\tlog\t\n' >"$g/test-tui.result"
fresh
if [[ ! -s $T/out ]]; then ok "gate fresh: nothing after a failed test-tui"; else bad "gate fresh: a failed test-tui left $(paste -sd' ' "$T/out")"; fi
printf 'test-tui\tpass\t1\tlog\t\n' >"$g/test-tui.result"
printf '%s\n' "ok  	$mod/internal/tui	(cached)" >"$g/test-tui.log"
fresh
if [[ $(paste -sd' ' "$T/out") == "./internal/tui" ]]; then ok "gate fresh: a cached test-tui counts"; else bad "gate fresh: a cached test-tui got $(paste -sd' ' "$T/out")"; fi
# check's log (gen:check's go test, not -race) never counts.
printf '%s\n' "ok  	$mod/tools/opgen	3.1s" >"$g/check.log"
printf 'check\tpass\t1\tlog\t\n' >"$g/check.result"
fresh
if [[ $(paste -sd' ' "$T/out") == "./internal/tui" ]]; then ok "gate fresh: nothing from check's log"; else bad "gate fresh: check's log left $(paste -sd' ' "$T/out")"; fi

# --- gate.sh deal: test-tui's shards by the names' last seconds.
printf 'A\t10\nB\t6\nC\t5\nD\t1\n' >"$T/times"
printf '%s\n' A B C D E | "$ROOT/scripts/gate.sh" deal 2 "$T/times" >"$T/out" 2>&1
s0=$(awk -F'\t' '$1 == 0 { print $2 }' "$T/out" | sort | paste -sd' ')
s1=$(awk -F'\t' '$1 == 1 { print $2 }' "$T/out" | sort | paste -sd' ')
# A 10 to 0; B 6 to 1; E (unknown: the mean, 5.5) to 1; C 5 to 0; D 1 to 1.
if [[ $s0 == "A C" && $s1 == "B D E" ]]; then ok "gate deal: longest first, to the least loaded shard"; else bad "gate deal: got [$s0] [$s1]"; fi
printf '%s\n' A B C D E F G H | "$ROOT/scripts/gate.sh" deal 3 /nonexistent >"$T/out" 2>&1
if [[ $(cut -f1 "$T/out" | sort | uniq -c | awk '{print $1}' | paste -sd' ') == "3 3 2" && $(wc -l <"$T/out") -eq 8 ]]; then
	ok "gate deal: without times, every name once, evenly"
else bad "gate deal: without times got $(paste -sd' ' "$T/out")"; fi

# --- gate.sh orphans: the goldens no shard read (goldentest.Main's lines).
mkdir -p "$T/pkg/testdata/golden/sub"
touch "$T/pkg/testdata/golden/a.txt" "$T/pkg/testdata/golden/sub/b.txt" "$T/pkg/testdata/golden/orphan.txt"
printf '%s\n' '{"Action":"output","Package":"p","Output":"goldentest reads: testdata/golden/a.txt\n"}' \
	'{"Action":"output","Package":"p","Test":"TestX","Output":"goldentest reads: testdata/golden/orphan.txt\n"}' >"$T/s0.json"
printf '%s\n' 'not json' '{"Action":"output","Package":"p","Output":"goldentest reads: testdata/golden/sub/b.txt\n"}' >"$T/s1.json"
"$ROOT/scripts/gate.sh" orphans "$T/pkg" "$T/s0.json" "$T/s1.json" >"$T/out" 2>&1
if [[ $(paste -sd' ' "$T/out") == "testdata/golden/orphan.txt" ]]; then ok "gate orphans: the golden no shard read, only it"; else bad "gate orphans: got $(paste -sd' ' "$T/out")"; fi

# --- gate.sh node: the pele and eval-ts gates' node check, a stub node.
mkdir -p "$T/nodebin"
want=$(tr -d '[:space:]v' <"$ROOT/.node-version")
for c in "v$want:22.6:0:quiet" "v22.99.0:22.6:0:warn" "v24.1.0:22.6:0:warn" "v22.6.0:22.6:0:warn" \
	"v22.5.0:22.6:1:why" "v22.5.0:22.0:0:warn" "v21.7.0:22.0:1:why" "none:22.0:1:why"; do
	IFS=: read -r v min want_rc expect <<<"$c"
	rm -f "$T/nodebin/node"
	if [[ $v != none ]]; then
		printf '#!/bin/sh\necho %s\n' "$v" >"$T/nodebin/node"
		chmod +x "$T/nodebin/node"
	fi
	# PATH holds only the stub (and what bash, sed, sort and tr need): no
	# other node.
	rc=0
	PATH="$T/nodebin:/usr/bin:/bin" "$ROOT/scripts/gate.sh" node "$min" >"$T/out" 2>&1 || rc=$?
	if [[ $v == none ]] && { [[ -x /usr/bin/node ]] || [[ -x /bin/node ]]; }; then
		continue # a system node would answer: the case cannot be set up here
	fi
	got=quiet
	[[ ! -s $T/out ]] || got=warn
	grep -q 'not installed' "$T/out" && got=why
	if [[ $rc == "$want_rc" && $got == "$expect" ]]; then
		ok "gate node: $v against $min exits $rc ($got)"
	else
		bad "gate node: $v against $min exits $rc ($got), want $want_rc ($expect): $(cat "$T/out")"
	fi
done

# --- tutorials.sh: sh blocks run in order in one shell, sh norun and other
# blocks never, `# exit N` must exit N, a failing command fails. The binary
# is a stub: exit 3 for `missing`, 0 otherwise.
mkdir -p "$T/tut"
printf '#!/bin/sh\n[ "$1" = missing ] && exit 3\necho "stub $*"\n' >"$T/tut/df"
chmod +x "$T/tut/df"
tut() { # NAME BODY: write a tutorial
	printf '%b' "$2" >"$T/tut/$1"
}
tut 01-ok.md '# A\n```sh\nmkdir d && cd d\nX=1\n```\n```text\nnot run\n```\n```sh norun\nfalse\n```\n```sh\n[ "$(basename "$PWD")" = d ] && [ "$X" = 1 ]\ndomainforge missing   # exit 3\ndomainforge version\n```\n'
expect_rc 0 "tutorials: blocks share a shell; norun and text not run; # exit 3 met" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/01-ok.md"
has "tutorials: counts only sh blocks" '01-ok.md \(2 blocks\)'
tut 02-wrong-exit.md '```sh\ndomainforge missing   # exit 1: wrong\n```\n'
expect_rc 1 "tutorials: a command that exits otherwise than marked fails" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/02-wrong-exit.md"
has "tutorials: says which exit it wanted" 'wanted exit 1, got 3'
tut 03-fails.md '```sh\ndomainforge version\n```\n\n```sh\ndomainforge missing\necho after\n```\n'
expect_rc 1 "tutorials: a failing command fails the tutorial" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/03-fails.md"
has "tutorials: names the block that failed" '03-fails.md:6'
hasnt "tutorials: stops at the failure" '^after$'

echo "scripts-test: $pass passed, $fail failed"
[[ $fail == 0 ]]
