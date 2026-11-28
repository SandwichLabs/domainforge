#!/usr/bin/env bash
# The gate scripts' own tests (task scripts:test), in a temporary directory:
#   - check-blobs.sh sees the working tree: an unstaged file grown over the
#     cap, an untracked one, an untracked binary fail; ignored files and
#     links do not; 80 % warns without failing;
#   - web-smoke.sh's flake rule on a scratch package: a fail-then-pass is
#     FLAKY and passes, a second flake of the same test within 20 runs
#     fails, one outside them does not, a test that always fails fails after
#     two reruns, and a build error fails with no rerun;
#   - gate.sh internal fresh, test-touched's filter: only the packages a passing
#     test or test-tui gate ran or found in the test cache; nothing for a
#     failed, missing or logless one;
#   - gate.sh internal deal, test-tui's shards: the longest names first, each to the
#     least loaded shard, unknown names as the mean.
#   - gate.sh internal orphans, test-tui's orphan check: a golden no shard's output
#     names is listed, one some shard read is not.
#   - gate.sh internal node, the node gates' check: .node-version's node runs
#     quietly, any other at the gate's minimum or later runs with a warning,
#     an older one or none refuses, saying why.
#   - tutorials.sh on a stub binary: sh blocks share one shell, sh norun and
#     text blocks never run, `# exit N` must be met, a failure names its block;
#     `sh db` blocks are skipped and counted without DOMAINFORGE_TUTORIAL_DB,
#     and with it run after one `db pull --from`, before the first of them;
#     the output check: a text block after a run sh block must be its
#     output (stderr too, no subset match), `…` elides lines or characters,
#     ULIDs, durations, blank runs and the scratch paths are masked, only
#     that pairing is compared (nocheck, after a text, yaml or skipped db
#     block is not), file= blocks are written, TUTORIALS_DUMP dumps; a
#     block of `…` alone is refused, a trailing `…` hiding an error: or
#     warning: line fails; a scratch directory reached through a link
#     inside its own target's path still reads as /home/you.
#   - db-release.sh on a stub gh (no network): uploads only the missing
#     database files, never with --clobber, the manifest last; a missing
#     release fails unless FIRST=1; a missing manifest fails; FROM dropping
#     a database fails; a manifest changed meanwhile stops it; a failed
#     manifest upload restores the base; a failed database upload stops
#     before the manifest; any non-404 gh failure is not "missing".
#   - gate.sh in a scratch repository: the key writes no object and is
#     git write-tree's as before; status picks the tier run (fast unless a
#     full-only gate has a result); a `skip (no TOOL)` fails the table
#     unless GATE_ALLOW_SKIP=1, a nothing-to-do skip passes; a failed
#     check's note names the failing task and its last line, a failed
#     tutorials gate's is tutorials.sh's reason; only the
#     public commands are in the usage;
#   - doctor.sh: --gnu tests what the commands do and says how on macOS;
#     a missing required tool exits 1, as does bash below 4.4; node's row
#     names the gates an older node cannot run; a jar without the pin
#     (cached or TLA2TOOLS_JAR) is never "cached ok";
#   - tools-mirror.sh on a stub gh: a jar without the pin is refused before
#     any gh call; a missing release fails unless FIRST=1, which creates it
#     (not the latest) and uploads the cached jar as tla2tools.jar; an asset
#     already there is never uploaded over; the pin is read from jar.go.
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

# --- gate.sh internal fresh: what test-touched may leave to test and test-tui.
g=$T/gates
mkdir "$g"
mod=$(cd "$ROOT" && go list -m)
printf '%s\n' "ok  	$mod/internal/gen	59.968s" "ok  	$mod/internal/diff	(cached)" \
	"ok  	$mod/internal/core	12.1s	coverage: 80.0% of statements" "ok  	$mod	1s" \
	"FAIL	$mod/internal/tui	3.2s" "ok  	example.com/other	2.0s" "--- FAIL: TestX (0.00s)" >"$g/test.log"
fresh() { "$ROOT/scripts/gate.sh" internal fresh "$g" >"$T/out" 2>&1; }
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

# --- gate.sh internal deal: test-tui's shards by the names' last seconds.
printf 'A\t10\nB\t6\nC\t5\nD\t1\n' >"$T/times"
printf '%s\n' A B C D E | "$ROOT/scripts/gate.sh" internal deal 2 "$T/times" >"$T/out" 2>&1
s0=$(awk -F'\t' '$1 == 0 { print $2 }' "$T/out" | sort | paste -sd' ')
s1=$(awk -F'\t' '$1 == 1 { print $2 }' "$T/out" | sort | paste -sd' ')
# A 10 to 0; B 6 to 1; E (unknown: the mean, 5.5) to 1; C 5 to 0; D 1 to 1.
if [[ $s0 == "A C" && $s1 == "B D E" ]]; then ok "gate deal: longest first, to the least loaded shard"; else bad "gate deal: got [$s0] [$s1]"; fi
printf '%s\n' A B C D E F G H | "$ROOT/scripts/gate.sh" internal deal 3 /nonexistent >"$T/out" 2>&1
if [[ $(cut -f1 "$T/out" | sort | uniq -c | awk '{print $1}' | paste -sd' ') == "3 3 2" && $(wc -l <"$T/out") -eq 8 ]]; then
	ok "gate deal: without times, every name once, evenly"
else bad "gate deal: without times got $(paste -sd' ' "$T/out")"; fi

# --- gate.sh internal orphans: the goldens no shard read (goldentest.Main's lines).
mkdir -p "$T/pkg/testdata/golden/sub"
touch "$T/pkg/testdata/golden/a.txt" "$T/pkg/testdata/golden/sub/b.txt" "$T/pkg/testdata/golden/orphan.txt"
printf '%s\n' '{"Action":"output","Package":"p","Output":"goldentest reads: testdata/golden/a.txt\n"}' \
	'{"Action":"output","Package":"p","Test":"TestX","Output":"goldentest reads: testdata/golden/orphan.txt\n"}' >"$T/s0.json"
printf '%s\n' 'not json' '{"Action":"output","Package":"p","Output":"goldentest reads: testdata/golden/sub/b.txt\n"}' >"$T/s1.json"
"$ROOT/scripts/gate.sh" internal orphans "$T/pkg" "$T/s0.json" "$T/s1.json" >"$T/out" 2>&1
if [[ $(paste -sd' ' "$T/out") == "testdata/golden/orphan.txt" ]]; then ok "gate orphans: the golden no shard read, only it"; else bad "gate orphans: got $(paste -sd' ' "$T/out")"; fi

# --- gate.sh internal node: the node gates' check, a stub node.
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
	PATH="$T/nodebin:/usr/bin:/bin" "$ROOT/scripts/gate.sh" internal node "$min" >"$T/out" 2>&1 || rc=$?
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
tut 01-ok.md '# A\n```sh\nmkdir d && cd d\nX=1\n```\n```sh norun\nfalse\n```\n```text\nnot run\n```\n```sh\n[ "$(basename "$PWD")" = d ] && [ "$X" = 1 ]\ndomainforge missing   # exit 3\ndomainforge version\n```\n'
expect_rc 0 "tutorials: blocks share a shell; norun and text not run; # exit 3 met" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/01-ok.md"
has "tutorials: counts only sh blocks" '01-ok.md \(2 blocks, 0 outputs\)'
tut 02-wrong-exit.md '```sh\ndomainforge missing   # exit 1: wrong\n```\n'
expect_rc 1 "tutorials: a command that exits otherwise than marked fails" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/02-wrong-exit.md"
has "tutorials: says which exit it wanted" 'wanted exit 1, got 3'
tut 03-fails.md '```sh\ndomainforge version\n```\n\n```sh\ndomainforge missing\necho after\n```\n'
expect_rc 1 "tutorials: a failing command fails the tutorial" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/03-fails.md"
has "tutorials: names the block that failed" '03-fails.md:6'
hasnt "tutorials: stops at the failure" '^after$'

# `sh db` blocks: skipped (and counted) without DOMAINFORGE_TUTORIAL_DB;
# with it, the database is pulled once, just before the first of them, and
# they run. The stub logs every call.
printf '#!/bin/sh\necho "$*" >>%q\n' "$T/tut/calls" >"$T/tut/dflog"
chmod +x "$T/tut/dflog"
tut 04-db.md '```sh\ndomainforge first\n```\n```sh db\ndomainforge search one\n```\n```text nocheck\nout\n```\n```sh\ndomainforge middle\n```\n```sh db\ndomainforge search two\n```\n'
: >"$T/tut/calls"
expect_rc 0 "tutorials: db blocks are skipped without the variable" env -u DOMAINFORGE_TUTORIAL_DB "$ROOT/scripts/tutorials.sh" "$T/tut/dflog" "$T/tut/04-db.md"
has "tutorials: says how many db blocks it skipped" '04-db.md \(2 blocks, 0 outputs, 2 db blocks skipped'
if [[ $(cat "$T/tut/calls") == $'first\nmiddle' ]]; then ok "tutorials: no pull and no db block without the variable"; else
	bad "tutorials: calls without the variable: $(cat "$T/tut/calls")"
fi
: >"$T/tut/schema.db"
: >"$T/tut/calls"
expect_rc 0 "tutorials: db blocks run with the variable" env DOMAINFORGE_TUTORIAL_DB="$T/tut/schema.db" "$ROOT/scripts/tutorials.sh" "$T/tut/dflog" "$T/tut/04-db.md"
has "tutorials: counts the db blocks it ran" '04-db.md \(4 blocks, 0 outputs\)'
want=$(printf 'first\ndb pull --from %s\nsearch one\nmiddle\nsearch two' "$T/tut/schema.db")
if [[ $(cat "$T/tut/calls") == "$want" ]]; then ok "tutorials: the database is pulled once, before the first db block"; else
	bad "tutorials: calls with the variable: $(cat "$T/tut/calls")"
fi
expect_rc 1 "tutorials: a variable that names no .db file fails" env DOMAINFORGE_TUTORIAL_DB="$T/tut/missing.db" "$ROOT/scripts/tutorials.sh" "$T/tut/dflog" "$T/tut/04-db.md"
has "tutorials: says the variable is wrong" 'DOMAINFORGE_TUTORIAL_DB is not a readable .db file'
# A db pull that fails fails the tutorial before its first db block, with
# the pull's own output and the database it was given.
printf '#!/bin/sh\necho "$*" >>%q\n[ "$1 $2" != "db pull" ] || { echo "stub: pull refused"; exit 4; }\n' "$T/tut/calls" >"$T/tut/dfpullfail"
chmod +x "$T/tut/dfpullfail"
: >"$T/tut/calls"
expect_rc 1 "tutorials: a failing db pull fails the tutorial" env DOMAINFORGE_TUTORIAL_DB="$T/tut/schema.db" "$ROOT/scripts/tutorials.sh" "$T/tut/dfpullfail" "$T/tut/04-db.md"
has "tutorials: says the pull failed, naming the database" "db pull --from $T/tut/schema.db failed"
has "tutorials: shows the pull's output" 'stub: pull refused'
if [[ $(cat "$T/tut/calls") == "$(printf 'first\ndb pull --from %s' "$T/tut/schema.db")" ]]; then ok "tutorials: no db block runs after a failed pull"; else
	bad "tutorials: calls after a failed pull: $(cat "$T/tut/calls")"
fi

# The output check: a text block after an sh block (prose between or not)
# must be what the block printed, stdout and stderr, after the masks.
tut 05-out.md 'Run it:\n```sh\necho one\necho two >&2\n```\nIt prints:\n```text\none\ntwo\n```\n'
expect_rc 0 "tutorials: a text block after an sh block is its output, stderr too" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/05-out.md"
has "tutorials: counts the outputs it compared" '05-out.md \(1 blocks, 1 outputs\)'
tut 06-drift.md '```sh\necho one\necho changed\n```\n```text\none\ntwo\n```\n'
expect_rc 1 "tutorials: an output that differs fails" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/06-drift.md"
has "tutorials: names the text block that differs" '06-drift.md:6: the output shown differs'
has "tutorials: shows the shown line" '^-two$'
has "tutorials: shows the printed line" '^\+changed$'
tut 07-extra.md '```sh\necho one\necho new\n```\n```text\none\n```\n'
expect_rc 1 "tutorials: a printed line the text does not show fails (no subset match)" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/07-extra.md"
tut 08-elide.md '```sh\necho head; echo a; echo b; echo tail\n```\n```text\nhead\n  …\ntail\n```\n```sh\necho head; echo tail\n```\n```text\nhead\n…\ntail\n```\n```sh\necho "took 12 things in total"\n```\n```text\ntook … in total\n```\n'
expect_rc 0 "tutorials: a lone … matches any lines (none too); an inline … any characters" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/08-elide.md"
tut 09-elide-bad.md '```sh\necho "took 12 things"\n```\n```text\ntook … in total\n```\n'
expect_rc 1 "tutorials: an inline … still needs the text around it" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/09-elide-bad.md"
tut 10-masks.md '```sh\necho "uri: df://x#01ARZ3NDEKTSV4RRFFQ69G5FAV"\necho "ok (1.934136ms) and 12s, duration_ms 98.5"\nprintf "a    b   \\n"\necho "here: $PWD"\necho "config: $XDG_CONFIG_HOME/domainforge/config.yaml"\necho "data: $XDG_DATA_HOME/db"\necho\n```\n```text\nuri: df://x#01M8H7CW5YR1VJ6TAJTY98FN5S\nok (0.5ms) and 3s, duration_ms 1\na b\nhere: /home/you\nconfig: /home/you/.config/domainforge/config.yaml\ndata: /home/you/.local/share/db\n```\n'
expect_rc 0 "tutorials: ULIDs, durations, blank runs and the scratch paths are masked" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/10-masks.md"
tut 11-not-masked.md '```sh\necho "R-012s and 3sx"\n```\n```text\nR-099s and 4sx\n```\n'
expect_rc 1 "tutorials: a number before a word is no duration" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/11-not-masked.md"
tut 12-pairing.md '```sh\necho one\n```\n```text\none\n```\n```text\nnot compared: after a text block\n```\n```sh\necho two\n```\n```text nocheck\nnot compared: nocheck\n```\n```yaml\nx: 1\n```\n```text\nnot compared: after a yaml block\n```\n'
expect_rc 0 "tutorials: only a text block whose last block is a run sh block is compared" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/12-pairing.md"
has "tutorials: compared one output" '12-pairing.md \(2 blocks, 1 outputs\)'
tut 13-file.md '```yaml file=model.yaml\nname: x\n```\n```sh\ncat model.yaml\n```\n```text\nname: x\n```\n'
expect_rc 0 "tutorials: a file= block is written where the run is" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/13-file.md"
tut 14-dbtext.md '```sh db\necho db\n```\n```text\nnot compared without the database\n```\n```sh\necho one\n```\n```text\none\n```\n'
expect_rc 0 "tutorials: a text block after a skipped db block is not compared" env -u DOMAINFORGE_TUTORIAL_DB "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/14-dbtext.md"
has "tutorials: the plain block's output still is" '14-dbtext.md \(1 blocks, 1 outputs, 1 db blocks skipped'
mkdir -p "$T/tut/dump"
expect_rc 0 "tutorials: TUTORIALS_DUMP writes the printed output" env TUTORIALS_DUMP="$T/tut/dump" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/10-masks.md"
if grep -q '^uri: df://x#01ARZ3NDEKTSV4RRFFQ69G5FAV$' "$T/tut/dump/10-masks.md.11.txt" && grep -q '^here: /home/you$' "$T/tut/dump/10-masks.md.11.txt"; then
	ok "tutorials: the dump keeps identities and masks the paths"
else bad "tutorials: the dump: $(ls "$T/tut/dump"; cat "$T/tut/dump"/* 2>&1)"; fi
# The elision rules: a shown block of elisions alone is refused; a
# trailing … may not hide an error: or warning: line (a middle one may,
# and a trailing one may hide anything else).
tut 15-only-elision.md '```sh\necho one\n```\n```text\n…\n```\n'
expect_rc 1 "tutorials: a shown block of … alone is refused" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/15-only-elision.md"
has "tutorials: says it has no line but …" 'has no line but …'
tut 16-hidden-error.md '```sh\necho head; echo body; echo "error: boom"; echo tail\n```\n```text\nhead\n…\n```\n'
expect_rc 1 "tutorials: a trailing … may not hide an error: line" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/16-hidden-error.md"
has "tutorials: names the hidden line" 'hides a line that starts with error: or warning: \(error: boom\)'
tut 17-hidden-warning.md '```sh\necho head; echo "warning: careful"\n```\n```text\nhead\n…\n```\n'
expect_rc 1 "tutorials: nor a warning: line" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/17-hidden-warning.md"
tut 18-elision-ok.md '```sh\necho head; echo "error: shown"; echo "info: x"; echo "  error: indented"\n```\n```text\nhead\nerror: shown\n…\n```\n```sh\necho head; echo "error: in the middle"; echo tail\n```\n```text\nhead\n…\ntail\n```\n'
expect_rc 0 "tutorials: a trailing … after the error lines, or a middle one, passes" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/18-elision-ok.md"

# The scratch directory through a link whose target's path holds the
# link's own (macOS: /var/... is /private/var/...): each path reads as the
# reader's, the resolved one too, never /private/home/you.
mkdir -p "$T/p$T/v"
ln -s "$T/p$T/v" "$T/v"
tut 19-linked.md '```sh\necho "here: $(pwd -P)"\necho "as given: $PWD"\necho "config: $(cd "$XDG_CONFIG_HOME" && pwd -P)"\n```\n```text\nhere: /home/you\nas given: /home/you\nconfig: /home/you/.config\n```\n'
expect_rc 0 "tutorials: a scratch directory through a link reads as the reader's paths" env TMPDIR="$T/v" "$ROOT/scripts/tutorials.sh" "$T/tut/df" "$T/tut/19-linked.md"

# --- db-release.sh on a stub gh: a release's assets are files under
# $GHS/assets, every call is logged to $GHS/calls.
mkdir -p "$T/ghbin"
cat >"$T/ghbin/gh" <<'EOF'
#!/usr/bin/env bash
# A stub gh for db-release.sh: the release db-v1 of $GHS.
set -euo pipefail
echo "$*" >>"$GHS/calls"
case "$1 ${2:-}" in
"api repos/O/r/releases/tags/db-v1")
	if [[ -n ${STUB_API_FAIL:-} ]]; then echo "gh: Server Error (HTTP $STUB_API_FAIL)" >&2; exit 1; fi
	[[ -f $GHS/release ]] || { echo "gh: Not Found (HTTP 404)" >&2; exit 1; }
	echo '{"id":7,"tag_name":"db-v1"}' ;;
"api --paginate")
	[[ $3 == repos/O/r/releases/7/assets ]] || exit 98
	# Two pages, as --paginate prints them: one array after another.
	names=$(ls "$GHS/assets" 2>/dev/null || true)
	starters=$(ls "$GHS/starter" 2>/dev/null || true)
	{ for n in $names; do jq -n --arg n "$n" '{name: $n, state: "uploaded"}'; done
	  for n in $starters; do jq -n --arg n "$n" '{name: $n, state: "starter"}'; done; } | jq -s '.[0:1]'
	{ for n in $names; do jq -n --arg n "$n" '{name: $n, state: "uploaded"}'; done
	  for n in $starters; do jq -n --arg n "$n" '{name: $n, state: "starter"}'; done; } | jq -s '.[1:]' ;;
"release create")
	[[ " $* " == *" --latest=false "* ]] || exit 97
	touch "$GHS/release"; mkdir -p "$GHS/assets" ;;
"release download")
	dir=${@: -1}
	[[ -f $GHS/assets/manifest.json ]] || { echo "no assets match the file pattern" >&2; exit 1; }
	[[ ! -e $dir/manifest.json ]] || { echo "file exists" >&2; exit 1; }
	cp "$GHS/assets/manifest.json" "$dir/manifest.json"
	n=$(($(cat "$GHS/downloads" 2>/dev/null || echo 0) + 1)); echo $n >"$GHS/downloads"
	if [[ -n ${STUB_RACE:-} && $n == 1 ]]; then echo ' ' >>"$GHS/assets/manifest.json"; fi ;;
"release upload")
	f=$6; name=$(basename "$f"); clobber=0
	[[ " $* " == *" --clobber "* ]] && clobber=1
	if [[ -e $GHS/assets/$name || -e $GHS/starter/$name ]]; then
		[[ $clobber == 1 ]] || { echo "asset under the same name already exists" >&2; exit 1; }
		rm -f "$GHS/assets/$name" # --clobber deletes first
	fi
	if [[ ,${STUB_FAIL_UPLOAD:-}, == *",$name,"* ]]; then
		[[ $name != manifest.json || -z ${STUB_RESTORE_OK:-} || ! -e $GHS/failed-once ]] || { cp "$f" "$GHS/assets/$name"; exit 0; }
		touch "$GHS/failed-once"; echo "upload failed" >&2; exit 1
	fi
	cp "$f" "$GHS/assets/$name" ;;
"auth token")
	echo stub-token ;;
*)
	echo "UNKNOWN gh $*" >&2; exit 99 ;;
esac
EOF
chmod +x "$T/ghbin/gh"
printf '#!/bin/sh\necho "pull $* url=$DOMAINFORGE_DB_URL token=${GH_TOKEN:+set} cfg=$XDG_CONFIG_HOME" >>"$GHS/pulls"\n[ -z "$STUB_PULL_FAIL" ]\n' >"$T/ghbin/domainforge"
chmod +x "$T/ghbin/domainforge"
# man DIR VERSION:PATH:SHA...: write DIR/manifest.json.
man() {
	local dir=$1 latest="" args=()
	shift
	for e in "$@"; do args+=("$e"); latest=${e%%:*}; done
	printf '%s\n' "${args[@]}" | jq -R 'split(":") | {schemaorg_version: .[0], path: .[1], sha256: .[2]}' |
		jq -s --arg l "$latest" '{format: 1, latest: $l, databases: .}' >"$dir/manifest.json"
}
# dbfile DIR NAME: a fake database file; prints its SHA-256.
dbfile() {
	echo "db $2" >"$1/$2"
	sha256sum "$1/$2" | cut -d' ' -f1
}
GHS=$T/ghs
export GHS
rel() { # a fresh release with database A published, and FROM with A and B
	rm -rf "$GHS" "$T/from"
	mkdir -p "$GHS/assets" "$T/from/v1"
	touch "$GHS/release"
	shaA=$(dbfile "$GHS/assets" a.db.zst)
	cp "$GHS/assets/a.db.zst" "$T/from/v1/"
	shaB=$(dbfile "$T/from/v1" b.db.zst)
	man "$GHS/assets" "29.0:a.db.zst:$shaA"
	man "$T/from/v1" "29.0:a.db.zst:$shaA" "30.1:b.db.zst:$shaB"
}
dbr() { # run db-release.sh on the stub
	env PATH="$T/ghbin:$PATH" GH="$T/ghbin/gh" DOMAINFORGE="$T/ghbin/domainforge" REPO=O/r OUT="$T/out-rel" \
		KEEP_DIR="$T/keep" GH_TOKEN= GITHUB_TOKEN= "$@" "$ROOT/scripts/db-release.sh"
}
calls() { cat "$GHS/calls" 2>/dev/null || true; }
uploads() { calls | grep '^release upload' | awk '{print $6 " " ($7 == "" ? "-" : $7)}' | sed "s|.*/||" | paste -sd' '; }

rel
expect_rc 0 "db-release: FROM publishes" dbr FROM="$T/from"
if [[ $(uploads) == "b.db.zst - manifest.json --clobber" ]]; then
	ok "db-release: uploads only the missing database, without --clobber, then the manifest with it"
else bad "db-release: uploads were [$(uploads)]"; fi
if cmp -s "$GHS/assets/manifest.json" "$T/from/v1/manifest.json"; then ok "db-release: the new manifest is published"; else bad "db-release: the manifest is not FROM's"; fi
if grep -Eqx "pull db pull --version 30.1 url=github://O/r token=set cfg=/.+/config" "$GHS/pulls" && [[ $(wc -l <"$GHS/pulls") == 1 ]] &&
	! grep -q "cfg=${XDG_CONFIG_HOME:-$HOME/.config}\$" "$GHS/pulls"; then
	ok "db-release: checks by pulling the published version through github:// with a token, in a scratch config"
else bad "db-release: the check pull was [$(cat "$GHS/pulls" 2>/dev/null)]"; fi
if calls | grep -Eq 'delete|UNKNOWN'; then bad "db-release: a delete or unknown gh call: $(calls)"; else ok "db-release: deletes nothing"; fi
expect_rc 0 "db-release: a second run passes" dbr FROM="$T/from"
if [[ $(uploads) == "b.db.zst - manifest.json --clobber manifest.json --clobber" ]]; then
	ok "db-release: a second run uploads no database again"
else bad "db-release: second run uploads [$(uploads)]"; fi

rel
rm -rf "$GHS/release" "$GHS/assets"
expect_rc 1 "db-release: a missing release fails" dbr FROM="$T/from"
has "db-release: saying FIRST=1 creates it" 'FIRST=1 creates it'
if calls | grep -q '^release \(create\|upload\)'; then bad "db-release: created or uploaded without FIRST"; else ok "db-release: creates and uploads nothing"; fi
rm -f "$GHS/calls"
expect_rc 0 "db-release: FIRST=1 creates the release" dbr FROM="$T/from" FIRST=1
if calls | grep -q '^release create db-v1 .*--latest=false' && [[ $(uploads) == "a.db.zst - b.db.zst - manifest.json --clobber" ]]; then
	ok "db-release: not marked latest, every database then the manifest"
else bad "db-release: FIRST=1 calls [$(calls | paste -sd'|')]"; fi

rel
rm "$GHS/assets/manifest.json"
expect_rc 1 "db-release: a release without a manifest fails" dbr FROM="$T/from" FIRST=1
has "db-release: saying it would drop databases" 'no uploaded manifest.json'
if [[ -z $(uploads) ]]; then ok "db-release: and uploads nothing"; else bad "db-release: uploaded [$(uploads)]"; fi

rel
man "$T/from/v1" "30.1:b.db.zst:$shaB"
expect_rc 1 "db-release: FROM dropping a published database fails" dbr FROM="$T/from"
has "db-release: naming it" 'missing: 29.0 a.db.zst'
rel
man "$T/from/v1" "29.0:a.db.zst:${shaB}" "30.1:b.db.zst:$shaB"
expect_rc 1 "db-release: FROM changing a published database's SHA-256 fails" dbr FROM="$T/from"
if [[ -z $(uploads) ]]; then ok "db-release: before any upload"; else bad "db-release: uploaded [$(uploads)]"; fi

rel
expect_rc 1 "db-release: a manifest changed meanwhile stops it" dbr FROM="$T/from" STUB_RACE=1
has "db-release: saying another publish ran" 'another publish ran meanwhile'
if [[ $(uploads) == "b.db.zst -" ]]; then ok "db-release: the manifest is not uploaded"; else bad "db-release: uploads [$(uploads)]"; fi

rel
cp "$GHS/assets/manifest.json" "$T/base-copy.json"
rm -rf "$T/keep"
expect_rc 1 "db-release: a failed manifest upload fails" dbr FROM="$T/from" STUB_FAIL_UPLOAD=manifest.json STUB_RESTORE_OK=1
has "db-release: restoring the base" 'restoring the base manifest'
if cmp -s "$GHS/assets/manifest.json" "$T/base-copy.json"; then ok "db-release: the base manifest is back"; else bad "db-release: the base manifest was not restored"; fi
rel
cp "$GHS/assets/manifest.json" "$T/base-copy.json"
expect_rc 1 "db-release: a failed restore fails" dbr FROM="$T/from" STUB_FAIL_UPLOAD=manifest.json
has "db-release: printing the line to run by hand, with the kept base" "release upload db-v1 --repo O/r $T/keep/release-base-[0-9TZ]+-[0-9]+/manifest.json --clobber"
kept=$(grep -Eo "$T/keep/release-base-[^ ]+/manifest.json" "$T/out" | tail -1)
# The double failure left the release without a manifest (--clobber deleted it).
expect_rc 1 "db-release: a rerun after a double failure fails" dbr FROM="$T/from"
has "db-release: naming the kept base to restore" "restore the base it kept: .*release upload db-v1 --repo O/r $kept --clobber"
if [[ -n $kept ]] && cmp -s "$kept" "$T/base-copy.json"; then ok "db-release: the kept base survives the rerun"; else bad "db-release: the kept base [$kept] is gone or changed"; fi
rm -rf "$T/keep"

rel
expect_rc 1 "db-release: a failed check pull fails" dbr FROM="$T/from" STUB_PULL_FAIL=1
has "db-release: printing the rollback line with the kept base" "roll back.*|release upload db-v1 --repo O/r $T/keep/release-base-[^ ]+/manifest.json --clobber"
if grep -Eq "^  .*release upload db-v1 --repo O/r $T/keep/release-base-[^ ]+/manifest.json --clobber" "$T/out"; then ok "db-release: the rollback line is exact"; else bad "db-release: no exact rollback line"; fi

# FIRST=1 creates the release only once the checks pass.
rel
rm -rf "$GHS/release" "$GHS/assets"
echo tampered >"$T/from/v1/b.db.zst"
expect_rc 1 "db-release: FIRST=1 with a bad file fails" dbr FROM="$T/from" FIRST=1
if calls | grep -q '^release create'; then bad "db-release: created a release before the checks passed"; else ok "db-release: and creates no release"; fi

# An entry the new manifest adds is checked even when its asset exists.
rel
cp "$T/from/v1/b.db.zst" "$GHS/assets/b.db.zst"
echo tampered >"$T/from/v1/b.db.zst"
expect_rc 1 "db-release: a new entry whose asset exists is still checked locally" dbr FROM="$T/from"
has "db-release: by its SHA-256" 'b.db.zst has SHA-256'
rel
man "$T/from/v1" "29.0:a.db.zst:$shaA" "29.1:a.db.zst:$shaB"
expect_rc 1 "db-release: a new entry reusing a published name with another SHA-256 fails" dbr FROM="$T/from"
has "db-release: saying so" 'a.db.zst is published with SHA-256'
if [[ -z $(uploads) ]]; then ok "db-release: before any upload"; else bad "db-release: uploaded [$(uploads)]"; fi

rel
expect_rc 1 "db-release: a failed database upload fails" dbr FROM="$T/from" STUB_FAIL_UPLOAD=b.db.zst
if calls | grep -q 'upload .*manifest.json'; then bad "db-release: the manifest was uploaded after a failed database"; else ok "db-release: before the manifest"; fi
rel
mkdir -p "$GHS/starter" && mv "$GHS/assets/a.db.zst" "$GHS/starter/"
expect_rc 1 "db-release: a starter asset of the same name is not skipped" dbr FROM="$T/from"
rel
echo tampered >"$T/from/v1/b.db.zst"
expect_rc 1 "db-release: a local file that does not match its SHA-256 fails" dbr FROM="$T/from"

rel
expect_rc 1 "db-release: a gh failure other than 404 is not missing" dbr FROM="$T/from" FIRST=1 STUB_API_FAIL=500
if calls | grep -q '^release create'; then bad "db-release: created a release on a 500"; else ok "db-release: creates nothing on a 500"; fi
expect_rc 1 "db-release: MODEL and FROM together are refused" dbr FROM="$T/from" MODEL=x.gguf

# MODEL builds with dbbuild against the base manifest (a stub dbbuild).
rel
cat >"$T/ghbin/dbbuild" <<'EOF'
#!/usr/bin/env bash
# A stub dbbuild: -out DIR ... -base-manifest FILE; adds 31.0 to the base.
set -euo pipefail
echo "dbbuild $*" >>"$GHS/calls"
while [[ $# -gt 0 ]]; do case $1 in -out) out=$2; shift 2 ;; -base-manifest) base=$2; shift 2 ;; *) shift ;; esac; done
mkdir -p "$out/v1"
echo "db c" >"$out/v1/c.db.zst"
sha=$(sha256sum "$out/v1/c.db.zst" | cut -d' ' -f1)
jq --arg s "$sha" '.latest = "31.0" | .databases += [{schemaorg_version: "31.0", path: "c.db.zst", sha256: $s}]' "$base" >"$out/v1/manifest.json"
EOF
chmod +x "$T/ghbin/dbbuild"
expect_rc 0 "db-release: MODEL builds and publishes" dbr MODEL=/m.gguf DBBUILD="$T/ghbin/dbbuild"
if calls | grep -q "^dbbuild -out .* -model /m.gguf -base-manifest .*/base/manifest.json" && [[ $(uploads) == "c.db.zst - manifest.json --clobber" ]] &&
	grep -q 'version 31.0' "$GHS/pulls"; then
	ok "db-release: MODEL passes -base-manifest and uploads only the new file"
else bad "db-release: MODEL calls [$(calls | paste -sd'|')]"; fi

# --- gate.sh in a scratch repository (a copy of the scripts): the key,
# the table's rules and the notes, with a stub task and node.
G=$T/gr
mkdir -p "$G/scripts" "$G/stub"
cp "$ROOT/scripts/gate.sh" "$ROOT/scripts/doctor.sh" "$G/scripts/"
cp "$ROOT/.node-version" "$G/"
printf 'dist/\n' >"$G/.gitignore"
echo one >"$G/a.txt"
(cd "$G" && git init -q && git add -A && git -c user.name=t -c user.email=t@t commit -qm init)
gkey() { (cd "$G" && scripts/gate.sh internal key); }
objs() { (cd "$G" && git count-objects -v | sed -n 's/^count: //p'); }
k0=$(gkey)
if [[ $k0 == "$(cd "$G" && git rev-parse --short=12 HEAD)" ]]; then ok "gate key: a clean tree is HEAD's short SHA"; else bad "gate key: clean tree $k0"; fi
echo two >"$G/b.txt"
echo changed >"$G/a.txt"
before=$(objs)
k1=$(gkey)
if [[ $before == "$(objs)" ]]; then ok "gate key: computing it writes no object"; else bad "gate key: objects $before then $(objs)"; fi
# The old computation (git add -A on a copy of the index, writing objects).
oldtree=$(cd "$G" && idx=$(mktemp) && cp .git/index "$idx" && GIT_INDEX_FILE=$idx git add -A . && GIT_INDEX_FILE=$idx git write-tree && rm -f "$idx")
if [[ $k1 == "${k0}-tree-${oldtree:0:12}" ]]; then ok "gate key: a changed tree's hash is git write-tree's, as before"; else bad "gate key: $k1, want ${k0}-tree-${oldtree:0:12}"; fi
(cd "$G" && rm b.txt && git checkout -q a.txt)

# The table, from result files: tab-separated gate, result, seconds, log, note.
res() { # GATE RESULT [NOTE]
	printf '%s\t%s\t1\tdist/gates/x/%s.log\t%s\n' "$1" "$2" "$1" "${3:-}" >"$GD/$1.result"
}
GD=$G/dist/gates/$(gkey)
mkdir -p "$GD"
for g in check test test-tui tla-g-go test-touched scripts; do res "$g" pass; done
res test-touched skip "no Go package changed against origin/main"
expect_rc 0 "gate status: with only fast results, the fast tier, a nothing-to-do skip passing" env -C "$G" scripts/gate.sh status
has "gate status: says the tier" '^gates \(fast\)'
for g in check test-noprop test-tui tla-g tla-h-opfs tla-h-rest property tui-smoke web-smoke wasm-smoke example tutorials docs-diagrams eval-ts scripts; do res "$g" pass; done
res tla-h-opfs skip "TLA_SCOPE=auto: nothing H models changed"
expect_rc 0 "gate status: a full-only result picks the full tier" env -C "$G" scripts/gate.sh status
has "gate status: says the full tier" '^gates \(full\)'
res eval-ts "skip (no node)" "node 22.6 or later is not installed"
expect_rc 1 "gate status: a gate skipped for want of a tool fails the table" env -C "$G" scripts/gate.sh status full
has "gate status: shows the tool" 'eval-ts +skip \(no node\)'
has "gate status: says how to pass" 'GATE_ALLOW_SKIP=1'
expect_rc 0 "gate status: GATE_ALLOW_SKIP=1 counts it as passed" env -C "$G" GATE_ALLOW_SKIP=1 scripts/gate.sh status full
expect_rc 0 "gate status: the fast tier still on request" env -C "$G" scripts/gate.sh status fast
expect_rc 2 "gate: the seams are not commands" env -C "$G" scripts/gate.sh key
has "gate: the usage names only the public commands" '^usage: scripts/gate.sh fast\|full \[--only GATE\[,GATE\]\] \| status \[fast\|full\]$'

# A run, through a stub task (build passes; check:static fails as task
# fails a dependency) and a node too old for docs-diagrams.
cat >"$G/stub/task" <<'EOF'
#!/bin/sh
case $1 in
build) exit 0 ;;
check:static)
	echo 'task: [blobs] scripts/check-blobs.sh'
	echo 'binary file in the working tree: tla2tools.jar'
	echo 'task: Failed to run task "check:static": task: Failed to run task "blobs": exit status 1'
	exit 201 ;;
esac
exit 3
EOF
printf '#!/bin/sh\necho v18.0.0\n' >"$G/stub/node"
chmod +x "$G/stub/task" "$G/stub/node"
expect_rc 1 "gate run: a failed check and a node skip fail" env -C "$G" PATH="$G/stub:$PATH" scripts/gate.sh full --only check,docs-diagrams
has "gate run: the check note names the task and its reason" 'check +fail .*blobs: binary file in the working tree: tla2tools.jar'
has "gate run: the tool skip" 'docs-diagrams +skip \(no node\) .*node 22.0 or later is not installed'
expect_rc 0 "gate run: GATE_ALLOW_SKIP=1 passes a tool skip alone" env -C "$G" PATH="$G/stub:$PATH" GATE_ALLOW_SKIP=1 scripts/gate.sh full --only docs-diagrams
# The tutorials gate's note is tutorials.sh's reason (its first
# `tutorials: ` line, naming the tutorial and the block), with a node at
# its minimum (22.18) and a stub binary.
cp "$ROOT/scripts/tutorials.sh" "$G/scripts/"
mkdir -p "$G/docs/tutorials" "$G/dist" "$G/node22"
printf '#!/bin/sh\necho v22.18.0\n' >"$G/node22/node"
printf '#!/bin/sh\necho "stub $*"\n' >"$G/dist/domainforge"
chmod +x "$G/node22/node" "$G/dist/domainforge"
: >"$G/README.md"
printf '```sh\ndomainforge version\n```\n```text\nnot what it prints\n```\n' >"$G/docs/tutorials/01-drift.md"
expect_rc 1 "gate run: a tutorial that drifts fails its gate" env -C "$G" PATH="$G/node22:$G/stub:$PATH" DOMAINFORGE_TUTORIAL_DB= scripts/gate.sh full --only tutorials
has "gate run: the tutorials note is the reason, naming the block" 'tutorials +fail .*tutorials: docs/tutorials/01-drift.md:5: the output shown differs'
printf '```sh\ndomainforge version\nfalse\n```\n' >"$G/docs/tutorials/01-drift.md"
expect_rc 1 "gate run: a tutorial whose command fails fails its gate" env -C "$G" PATH="$G/node22:$G/stub:$PATH" DOMAINFORGE_TUTORIAL_DB= scripts/gate.sh full --only tutorials
has "gate run: the note names the failed block, not the FAIL line" 'tutorials +fail .*tutorials: failed in the block at docs/tutorials/01-drift.md:2'
rm -rf "$G/docs" "$G/README.md" "$G/node22" "$G/scripts/tutorials.sh"

# doctor.sh: --gnu by what the commands do, a missing required tool fails.
D=$T/doc
mkdir -p "$D/bin"
for c in bash sh awk sed head cat tr cut paste uname sort dirname find sha256sum grep env; do
	p=$(command -v "$c") && ln -sf "$p" "$D/bin/$c"
done
expect_rc 1 "doctor --gnu: no timeout fails" env PATH="$D/bin" "$ROOT/scripts/doctor.sh" --gnu
has "doctor --gnu: names it" 'not found or not GNU: timeout -k \(coreutils\)'
has "doctor --gnu: says how on macOS" 'brew install coreutils findutils'
expect_rc 1 "doctor: a missing required tool exits 1" env PATH="$D/bin" "$ROOT/scripts/doctor.sh"
has "doctor: lists go as missing" '^go +[0-9.]+\+ +- +missing'
has "doctor: says why it fails" 'a required tool, or one the fast tier needs, is missing'
expect_rc 0 "doctor --gnu: passes quietly here" "$ROOT/scripts/doctor.sh" --gnu
if [[ ! -s $T/out ]]; then ok "doctor --gnu: prints nothing when it passes"; else bad "doctor --gnu: printed $(cat "$T/out")"; fi
# doctor.sh in a scratch root (its pins copied), with stub bash and node
# first on PATH (doctor itself runs under this bash): bash 4.3 is old,
# node's row names the gates a 22.10 cannot run, and a cached jar without
# the pin is not "cached".
DR=$D/root
mkdir -p "$DR/scripts" "$DR/tools/tlarun" "$DR/.github/workflows" "$D/old" "$D/xdg"
cp "$ROOT/scripts/doctor.sh" "$DR/scripts/"
cp "$ROOT/go.mod" "$ROOT/.node-version" "$ROOT/Taskfile.yml" "$DR/"
cp "$ROOT/.github/workflows/ci.yml" "$DR/.github/workflows/"
cp "$ROOT/tools/tlarun/jar.go" "$DR/tools/tlarun/"
printf '#!/bin/sh\necho 4.3\n' >"$D/old/bash"
printf '#!/bin/sh\necho v22.4.0\n' >"$D/old/node"
chmod +x "$D/old/bash" "$D/old/node"
drpin=$(sed -n 's/^[[:space:]]*jarSHA256[[:space:]]*=[[:space:]]*"\([0-9a-f]\{64\}\)"$/\1/p' "$DR/tools/tlarun/jar.go")
mkdir -p "$D/xdg/domainforge-tla/$drpin"
echo "not the pinned jar" >"$D/xdg/domainforge-tla/$drpin/tla2tools.jar"
expect_rc 1 "doctor: bash 4.3 fails" env PATH="$D/old:$PATH" XDG_CACHE_HOME="$D/xdg" TLA2TOOLS_JAR= "$BASH" "$DR/scripts/doctor.sh"
has "doctor: bash below 4.4 is old" '^bash +4\.4\+ +4\.3 +old'
has "doctor: node's row names what it cannot run" '^node .* old .*too old for tutorials, eval-ts$'
has "doctor: a cached jar without the pin is not cached" '^tla2tools.jar +[0-9a-f]{12} +another SHA-256 +ok'
hasnt "doctor: nor reads as cached" '^tla2tools.jar +[0-9a-f]{12} +cached'
echo "a jar" >"$D/xdg/mine.jar"
expect_rc 1 "doctor: TLA2TOOLS_JAR without the pin" env PATH="$D/old:$PATH" XDG_CACHE_HOME="$D/xdg" TLA2TOOLS_JAR="$D/xdg/mine.jar" "$BASH" "$DR/scripts/doctor.sh"
has "doctor: says TLC refuses it" '^tla2tools.jar .*TLA2TOOLS_JAR, another SHA-256 +old +TLC refuses it'

# --- tools-mirror.sh on a stub gh: the release tools-v1 of $TMS, its
# assets files under $TMS/release, every call logged to $TMS/calls.
TMS=$T/tms
mkdir -p "$TMS/bin" "$TMS/cache" "$TMS/root"
cat >"$TMS/bin/gh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
echo "$*" >>"$TMS/calls"
case "$1 $2" in
"release view")
	[[ -d $TMS/release ]] || { echo "release not found" >&2; exit 1; }
	if [[ " $* " == *" --json assets "* ]]; then ls "$TMS/release"; else echo '{"tagName":"tools-v1"}'; fi ;;
"release create")
	[[ " $* " == *" --latest=false "* ]] || exit 97
	mkdir -p "$TMS/release" ;;
"release upload")
	[[ ! -e $TMS/release/$(basename "$4") ]] || { echo "already exists" >&2; exit 1; }
	cp "$4" "$TMS/release/" ;;
*) echo "UNKNOWN gh $*" >&2; exit 99 ;;
esac
EOF
chmod +x "$TMS/bin/gh"
echo "the pinned jar" >"$TMS/pinned.jar"
tmsha=$(sha256sum "$TMS/pinned.jar" | cut -d' ' -f1)
printf 'const (\n\tjarSHA256   = "%s"\n)\n' "$tmsha" >"$TMS/pin.go"
tm() { env TMS="$TMS" GH="$TMS/bin/gh" REPO=O/r PIN_FILE="$TMS/pin.go" CACHE_DIR="$TMS/cache" "$@" "$ROOT/scripts/tools-mirror.sh"; }
expect_rc 1 "tools-mirror: no jar with the pin anywhere fails" tm
has "tools-mirror: says where it looked" "no tla2tools.jar with the pinned SHA-256 $tmsha"
echo "another build" >"$TMS/other.jar"
expect_rc 1 "tools-mirror: a jar without the pin is refused" tm JAR="$TMS/other.jar"
has "tools-mirror: names both SHAs" "not the pinned $tmsha .*refusing to mirror it"
if [[ ! -e $TMS/calls ]]; then ok "tools-mirror: no gh call before the jar is checked"; else bad "tools-mirror: gh called: $(cat "$TMS/calls")"; fi
expect_rc 1 "tools-mirror: a missing release fails without FIRST=1" tm JAR="$TMS/pinned.jar"
has "tools-mirror: says to set FIRST=1" 'no release tools-v1: run with FIRST=1'
mkdir -p "$TMS/cache/domainforge-tla/$tmsha"
cp "$TMS/pinned.jar" "$TMS/cache/domainforge-tla/$tmsha/tla2tools.jar"
expect_rc 0 "tools-mirror: FIRST=1 creates the release and uploads the cached jar" tm FIRST=1
if [[ -f $TMS/release/tla2tools.jar ]] && cmp -s "$TMS/release/tla2tools.jar" "$TMS/pinned.jar" && grep -q '^release create tools-v1 --repo O/r --latest=false' "$TMS/calls"; then
	ok "tools-mirror: the asset is the pinned jar, named tla2tools.jar, the release not the latest"
else bad "tools-mirror: release [$(ls "$TMS/release" 2>&1)] calls [$(paste -sd'|' "$TMS/calls")]"; fi
: >"$TMS/calls"
expect_rc 0 "tools-mirror: an asset already there is left alone" tm JAR="$TMS/pinned.jar"
has "tools-mirror: says nothing is to do" 'already has tla2tools.jar; nothing to do'
if grep -q 'upload\|--clobber' "$TMS/calls"; then bad "tools-mirror: uploaded again: $(paste -sd'|' "$TMS/calls")"; else ok "tools-mirror: never uploads over an asset"; fi
if [[ $(sed -n 's/^[[:space:]]*jarSHA256[[:space:]]*=[[:space:]]*"\([0-9a-f]\{64\}\)"$/\1/p' "$ROOT/tools/tlarun/jar.go") =~ ^[0-9a-f]{64}$ ]]; then
	ok "tools-mirror: reads the pin from tools/tlarun/jar.go"
else bad "tools-mirror: no pin in tools/tlarun/jar.go"; fi

echo "scripts-test: $pass passed, $fail failed"
[[ $fail == 0 ]]
