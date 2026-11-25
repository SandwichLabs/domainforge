#!/usr/bin/env bash
# The gate scripts' own tests (task scripts:test), in a temporary directory:
#   - check-blobs.sh sees the working tree: an unstaged file grown over the
#     cap, an untracked one, an untracked binary fail; ignored files and
#     links do not; 80 % warns without failing;
#   - tla-check.sh's pool: with a stand-in Go checker that answers each run
#     from scripts/tla-expect.txt after a random pause (so runs end out of
#     order), TLA_JOBS=1 and TLA_JOBS=16 pass with the same results, and
#     one wrong answer fails with the same report at both; TLA_SCOPE=auto
#     with a base that does not exist is all;
#   - web-smoke.sh's flake rule on a scratch package: a fail-then-pass is
#     FLAKY and passes, a second flake of the same test within 20 runs
#     fails, one outside them does not, a test that always fails fails after
#     two reruns, and a build error fails with no rerun;
#   - gate.sh fresh, test-touched's filter: only the packages a passing
#     check ran rather than took from the cache; nothing for a failed,
#     missing or logless check.
# Needs dist/domainforge (task build) for the tla part, jq and go.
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

# --- tla-check.sh's pool, against a stand-in checker.
if [[ -x $ROOT/dist/domainforge ]]; then
	tla() { # JOBS ACTUAL [env...]
		local jobs=$1 actual=$2
		shift 2
		env TLA_CHECKER=go TLA_SCOPE=all TLA_JOBS="$jobs" TLA_ACTUAL="$actual" \
			TLA_GO_CHECKER="$ROOT/scripts/testdata/tla/fakecheck.sh" FAKE_EXPECT="$ROOT/scripts/tla-expect.txt" \
			"$@" "$ROOT/scripts/tla-check.sh" "$ROOT/dist/domainforge"
	}
	expect_rc 0 "tla: one job passes" tla 1 "$T/a1"
	expect_rc 0 "tla: sixteen jobs pass" tla 16 "$T/a16"
	if cmp -s "$T/a1" "$T/a16"; then ok "tla: the results do not depend on TLA_JOBS"; else bad "tla: TLA_JOBS changed the results"; fi
	lie="checkout/Ordering_Order_lifecycle.cfg NoDeadEnd"
	if grep -q "^checkout/Ordering_Order_lifecycle.cfg holds NoDeadEnd states=864$" "$T/a1"; then
		expect_rc 1 "tla: a wrong count fails with sixteen jobs" tla 16 "$T/l16" FAKE_LIE="$lie"
		cp "$T/out" "$T/lie16"
		expect_rc 1 "tla: and with one" tla 1 "$T/l1" FAKE_LIE="$lie"
		# The diff's header names the temporary files: left out.
		if diff <(grep -Ev '^(\+\+\+|---) ' "$T/lie16") <(grep -Ev '^(\+\+\+|---) ' "$T/out"); then
			ok "tla: the failure's report does not depend on TLA_JOBS"
		else bad "tla: the failure's report depends on TLA_JOBS"; fi
		has "tla: the report names the wrong run" '^\+checkout/Ordering_Order_lifecycle.cfg holds NoDeadEnd states=865$'

	else
		bad "tla: no line $lie in the results to lie about"
	fi
	# TLA_SCOPE=auto against a scratch repository holding the script.
	a=$T/auto
	mkdir -p "$a/scripts" "$a/web" "$a/internal/tui" "$a/docs/specs"
	cp "$ROOT/scripts/tla-check.sh" "$a/scripts/"
	echo x >"$a/web/opfs.js"
	echo x >"$a/internal/tui/view.go"
	(cd "$a" && git init -q && git config user.email t@example.com && git config user.name t && git add -A && git commit -qm init)
	resolve() { (cd "$a" && TLA_BASE=HEAD scripts/tla-check.sh --resolve-scope 2>/dev/null); }
	[[ $(resolve) == G ]] && ok "tla: auto on a clean tree is G" || bad "tla: auto on a clean tree is not G"
	echo y >"$a/internal/tui/view.go"
	[[ $(resolve) == G ]] && ok "tla: auto with internal/tui/view.go changed is G" || bad "tla: auto with view.go changed is not G"
	echo y >"$a/web/opfs.js"
	[[ $(resolve) == all ]] && ok "tla: auto with web/opfs.js changed is all" || bad "tla: auto with web/opfs.js changed is not all"
	git -C "$a" checkout -q web/opfs.js
	echo x >"$a/docs/specs/X.tla"
	[[ $(resolve) == all ]] && ok "tla: auto with an untracked docs/specs file is all" || bad "tla: auto with an untracked spec is not all"
	expect_rc 0 "tla: auto with a base that does not exist" env TLA_BASE=no/such/ref "$ROOT/scripts/tla-check.sh" --resolve-scope
	has "tla: is all" '^all$'
else
	bad "tla: dist/domainforge is missing (task build)"
fi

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
		FLAKES_LOG=$T/flakes.log FLAKES_SHA=abc123 FLAKE_MARK=$T/mark "$@" "$ROOT/scripts/web-smoke.sh"
}
expect_rc 0 "web-smoke: a fail-then-pass passes" ws
has "web-smoke: with a FLAKY line" '^FLAKY: TestFlaky \(failed, then passed on rerun 1\)'
hasnt "web-smoke: reruns only the failed test" 'rerun 1 of 2: .*TestStable'
if grep -q ' abc123 flaky TestFlaky$' "$T/flakes.log" && grep -q ' abc123 run pass$' "$T/flakes.log"; then
	ok "web-smoke: the log has the flake and the run"
else bad "web-smoke: the log lacks the flake or the run"; fi
rm "$T/mark"
expect_rc 1 "web-smoke: a second flake within 20 runs fails" ws
has "web-smoke: investigate a race" 'investigate a race: TestFlaky \(2 flakes'
# Twenty clean runs push the first two flakes out of the window.
for _ in $(seq 20); do echo "2026-01-01T00:00:00Z abc123 run pass" >>"$T/flakes.log"; done
rm "$T/mark"
expect_rc 0 "web-smoke: a flake with the others outside the last 20 runs passes" ws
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

# --- gate.sh fresh: what test-touched may leave to check.
g=$T/gates
mkdir "$g"
mod=$(cd "$ROOT" && go list -m)
printf '%s\n' "ok  	$mod/internal/gen	59.968s" "ok  	$mod/internal/diff	(cached)" \
	"ok  	$mod/internal/core	12.1s	coverage: 80.0% of statements" "ok  	$mod	1s" \
	"FAIL	$mod/internal/tui	3.2s" "ok  	example.com/other	2.0s" "--- FAIL: TestX (0.00s)" >"$g/check.log"
fresh() { "$ROOT/scripts/gate.sh" fresh "$g" >"$T/out" 2>&1; }
printf 'check\tpass\t1\tlog\t\n' >"$g/check.result"
fresh
if [[ $(paste -sd' ' "$T/out") == ". ./internal/core ./internal/gen" ]]; then
	ok "gate fresh: the packages a passing check ran, not cached, failed or foreign ones"
else bad "gate fresh: got $(paste -sd' ' "$T/out")"; fi
printf 'check\tfail\t1\tlog\t\n' >"$g/check.result"
fresh
if [[ ! -s $T/out ]]; then ok "gate fresh: nothing after a failed check"; else bad "gate fresh: a failed check left $(paste -sd' ' "$T/out")"; fi
rm "$g/check.result"
fresh
if [[ ! -s $T/out ]]; then ok "gate fresh: nothing without a result"; else bad "gate fresh: no result left $(paste -sd' ' "$T/out")"; fi
printf 'check\tpass\t1\tlog\t\n' >"$g/check.result"
rm "$g/check.log"
fresh
if [[ ! -s $T/out ]]; then ok "gate fresh: nothing without a log"; else bad "gate fresh: no log left $(paste -sd' ' "$T/out")"; fi

echo "scripts-test: $pass passed, $fail failed"
[[ $fail == 0 ]]
