#!/usr/bin/env bash
# The tutorials' exit check: run every command a tutorial shows and compare
# what it prints with the output the tutorial shows, so a tutorial cannot
# drift from what DomainForge does. For each docs/tutorials/NN-*.md and
# README.md (or the files named), in a new empty directory with its own
# config and data directories (no database, no user config, no DOMAINFORGE_*
# variables) and `domainforge` on PATH as the binary given:
#   - every fenced block whose info string is exactly `sh` runs, in order, in
#     one bash process (so `cd` and variables carry from block to block), with
#     errexit, nounset and pipefail; a block marked `sh norun` is shown, never
#     run (building, installing, anything that needs a server or the network);
#   - a block marked `sh db` needs the schema.org database: it runs only when
#     DOMAINFORGE_TUTORIAL_DB names a .db file (the tutorials gate sets it to
#     the main checkout's data/v1/schemaorg-30.1.db when that exists; CI
#     leaves it unset). The runner then installs it with `domainforge db
#     pull --from "$DOMAINFORGE_TUTORIAL_DB"` once per tutorial, into the
#     tutorial's own data directory, just before its first `sh db` block.
#     Without it, `sh db` blocks are skipped and the run says how many;
#     plain `sh` blocks must not depend on them. Embeddings are never
#     configured, so `sh db` blocks see keyword search only;
#   - a block whose info string has a word `file=PATH` (```yaml file=model.yaml)
#     is written to PATH, relative to the directory the run is in, at that
#     point of the run;
#   - a one-line command ending in `# exit N` (or `# exit N: why`) must exit N,
#     and the run goes on;
#   - the output check: a block whose info string is exactly `text` and whose
#     last fenced block before it is an `sh` (or a run `sh db`) block, with
#     only prose between, shows that block's output, stdout and stderr
#     together. It must match what the block printed, line for line, after
#     the masks below; any other `text` block (after prose only, after
#     another text block, `sh norun` or a skipped `sh db`) is not compared,
#     and `text nocheck` opts one out (a listing that is not the output);
#   - a failure prints the tutorial, the line of the block and what differs
#     (or the command's output), and the check exits 1.
#
# The masks, applied to both the shown and the printed lines:
#   - a line that is `…` alone (indented or not) matches any number of
#     lines, none included: an elision. A shown block must have a line
#     that is not one (a block of elisions alone is refused), and the last
#     line's elision may not hide a printed line that starts with `error:`
#     or `warning:` (show it);
#   - `…` inside a line matches any run of characters on that line;
#   - every ULID (26 characters of Crockford's base 32, as in a meta URI)
#     reads <ULID>, so any identity matches any other;
#   - every duration (digits and a unit, ns, us, µs, ms or s, with no
#     letter, digit, `_`, `.` or `-` either side: 1.93ms, 12s) reads <dur>,
#     as does the number
#     after node --test's `duration_ms`;
#   - trailing blanks are dropped, a run of blanks after a line's first
#     non-blank reads as one (column widths move with path lengths), and
#     blank lines at the end of the output are dropped;
#   - on the printed side only, the run's scratch directories read as the
#     reader's: its home directory as /home/you, its config, data and cache
#     directories as /home/you/.config, /home/you/.local/share and
#     /home/you/.cache (the XDG defaults), and the scratch root as
#     /tmp/scratch. A tutorial shows those paths, never /tmp/tmp.X.
# Anything else that varies from run to run (a version, a date) is shown
# as `…` in the tutorial.
#
# Usage: scripts/tutorials.sh [path/to/domainforge] [FILE.md...]
# TUTORIALS_DUMP=DIR writes each compared block's printed output, with the
# path masks only, to DIR/<file>.<line>.txt (line: the text block's first
# line), for pasting into the tutorial when it changed on purpose.
# The tutorials gate runs it (scripts/gate.sh); so do task tutorials and CI.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
BIN=${1:-$ROOT/dist/domainforge}
[[ $# -gt 0 ]] && shift
case $BIN in /*) ;; *) BIN=$PWD/$BIN ;; esac
# Read before the DOMAINFORGE_* variables are cleared for each tutorial.
DB=${DOMAINFORGE_TUTORIAL_DB:-}
if [[ -n $DB ]]; then
	case $DB in /*) ;; *) DB=$PWD/$DB ;; esac
	[[ $DB == *.db && -f $DB && -r $DB ]] || {
		echo "tutorials: DOMAINFORGE_TUTORIAL_DB is not a readable .db file: $DB" >&2
		exit 1
	}
fi
DUMP=${TUTORIALS_DUMP:-}
if [[ -n $DUMP ]]; then
	mkdir -p "$DUMP"
	DUMP=$(cd "$DUMP" && pwd)
fi
[[ -x $BIN ]] || {
	echo "tutorials: no binary at $BIN (task build)" >&2
	exit 1
}
if [[ $# -gt 0 ]]; then
	files=("$@")
else
	shopt -s nullglob
	files=("$ROOT"/docs/tutorials/[0-9][0-9]-*.md "$ROOT/README.md")
fi
[[ ${#files[@]} -gt 0 ]] || {
	echo "tutorials: no tutorials found" >&2
	exit 1
}

# extract FILE WANT [NAME] prints the script (its places named NAME:line): each `sh` block's lines, after a line
# that records where the block starts and sends what follows to the block's
# own output file, and `# exit N` lines made to check N. A `sh db` block is
# the same after a call that installs the database once when there is one
# (DB set), else only a `#__dbskip` line that counts it. A `file=PATH` block
# becomes a heredoc into PATH. Each compared text block is written to
# WANT/N (N: the sh block's number), its first line to WANT/N.line.
extract() {
	awk -v file="${3:-$1}" -v want="$2" -v db="$([[ -n $DB ]] && echo 1)" '
	function sq(s) { gsub(/\047/, "\047\\\047\047", s); return "\047" s "\047" }
	function open_run(nr) { n++; print "__at=" sq(file ":" nr + 1); print "__blk " n; kind = "run" }
	/^```/ {
		if (inblk) {
			if (kind == "file") print "__DF_EOF__"
			if (kind == "want") close(want "/" n)
			prev = (kind == "run") ? "run" : (kind == "dbskip" ? "dbskip" : "")
			inblk = 0; kind = ""
			next
		}
		inblk = 1
		info = substr($0, 4); sub(/[ \t]+$/, "", info)
		path = ""
		if (match(info, /(^|[ \t])file=[^ \t]+/)) { path = substr(info, RSTART, RLENGTH); sub(/^[ \t]*file=/, "", path) }
		if (info == "sh") open_run(NR)
		else if (info == "sh db" && db) { open_run(NR); print "__dbpull" }
		else if (info == "sh db") { print "#__dbskip"; kind = "dbskip" }
		else if (path != "") { print "__at=" sq(file ":" NR + 1); print "cat >" sq(path) " <<\047__DF_EOF__\047"; kind = "file" }
		else if (info == "text" && prev == "run") {
			kind = "want"; printf "" > (want "/" n); print NR + 1 > (want "/" n ".line"); close(want "/" n ".line")
		} else kind = "other"
		next
	}
	inblk && kind == "want" { print > (want "/" n); next }
	inblk && kind == "file" { print; next }
	inblk && kind == "run" {
		if (match($0, /[ \t]+# exit [0-9]+([^0-9].*)?$/)) {
			cmd = substr($0, 1, RSTART - 1)
			e = substr($0, RSTART); sub(/^[ \t]+# exit /, "", e); sub(/[^0-9].*$/, "", e)
			print "__expect " e " " sq(cmd)
		} else print
	}
	' "$1"
}

# MASK is the awk program both sides go through (norm), and the matcher.
# Paths are replaced as text, never as a regular expression.
# shellcheck disable=SC2016 # awk's own $0
MASK='
function repl(s, from, to,    i, out) {
	if (from == "") return s
	out = ""
	while ((i = index(s, from)) > 0) { out = out substr(s, 1, i - 1) to; s = substr(s, i + length(from)) }
	return out s
}
function paths(s,    k) {
	for (k = 1; k <= npath; k++) s = repl(s, pfrom[k], pto[k])
	return s
}
function durs(s,    out, d) {
	# A duration (1.93ms, 12s): digits and a unit, no word character,
	# `.` or `-` either side (R-012s is not one).
	out = ""
	while (match(s, /[0-9]+(\.[0-9]+)?(ns|us|\302\265s|ms|s)/)) {
		d = substr(s, RSTART + RLENGTH, 1) (RSTART > 1 ? substr(s, RSTART - 1, 1) : "")
		if (d ~ /[A-Za-z0-9_.-]/) { out = out substr(s, 1, RSTART + RLENGTH - 1); s = substr(s, RSTART + RLENGTH); continue }
		out = out substr(s, 1, RSTART - 1) "<dur>"; s = substr(s, RSTART + RLENGTH)
	}
	s = out s
	sub(/duration_ms [0-9.]+/, "duration_ms <dur>", s)
	return s
}
function norm(s,    lead) {
	gsub(ULID, "<ULID>", s)
	s = durs(s)
	sub(/[ \t]+$/, "", s)
	match(s, /^[ \t]*/); lead = substr(s, 1, RLENGTH); s = substr(s, RLENGTH + 1)
	gsub(/[ \t]+/, " ", s)
	return lead s
}
function setup(    c, i, k, a, m) {
	c = "[0-9A-HJKMNP-TV-Z]"; ULID = ""
	for (i = 0; i < 26; i++) ULID = ULID c
	# Through the environment: an awk -v value may not hold a newline (BSD awk).
	m = split(ENVIRON["PATHMAP"], a, "\n")
	npath = 0
	for (k = 1; k + 1 <= m; k += 2) { npath++; pfrom[npath] = a[k]; pto[npath] = a[k + 1] }
}
'

# compare WANT GOT: 0 when GOT's lines (masked) are WANT's (the pattern);
# else prints a diff of the two, masked, and returns 1.
compare() {
	local want=$1 got=$2 rc=0
	PATHMAP=$PATHMAP LC_ALL=C awk -v WANT="$want" -v GOT="$got" "$MASK"'
	function seg(p, o,    s, k, ns, pos, i) {
		# p matches o: p split at "…"; the first piece a prefix, the last a
		# suffix, the ones between in order.
		ns = split(p, s, ELL)
		if (ns == 1) return p == o
		if (substr(o, 1, length(s[1])) != s[1]) return 0
		pos = length(s[1]) + 1
		for (k = 2; k < ns; k++) {
			if (s[k] == "") continue
			i = index(substr(o, pos), s[k]); if (i == 0) return 0
			pos += i - 1 + length(s[k])
		}
		return length(o) - pos + 1 >= length(s[ns]) && substr(o, length(o) - length(s[ns]) + 1) == s[ns]
	}
	function m(i, j,    key, r) {
		key = i "," j
		if (key in memo) return memo[key]
		if (i > np) r = (j > no)
		else if (star[i] && i == np && strict) r = (j > lastbad)
		else if (star[i]) r = m(i + 1, j) || (j <= no && m(i, j + 1))
		else r = (j <= no && seg(P[i], O[j]) && m(i + 1, j + 1))
		memo[key] = r
		return r
	}
	BEGIN {
		setup(); ELL = "\342\200\246"
		while ((getline l < WANT) > 0) { l = norm(l); P[++np] = l; t = l; sub(/^[ \t]+/, "", t); star[np] = (t == ELL) }
		while ((getline l < GOT) > 0) O[++no] = norm(paths(l))
		while (np > 0 && P[np] == "") np--
		while (no > 0 && O[no] == "") no--
		for (i = 1; i <= np; i++) print P[i] > (WANT ".n")
		for (j = 1; j <= no; j++) print O[j] > (GOT ".n")
		close(WANT ".n"); close(GOT ".n")
		# A shown block of elisions alone checks nothing: refused.
		lit = 0
		for (i = 1; i <= np; i++) if (!star[i] && P[i] !~ /^[ \t]*$/) lit = 1
		if (!lit) { print "the output shown has no line but …: show at least one line it prints"; exit 2 }
		# A trailing … may not hide an error: or warning: line.
		for (j = 1; j <= no; j++) if (O[j] ~ /^(error|warning):/) lastbad = j
		strict = 1
		if (m(1, 1)) exit 0
		split("", memo); strict = 0
		if (m(1, 1)) {
			for (j = no; j > 0 && O[j] !~ /^(error|warning):/; j--) ;
			print "the trailing … hides a line that starts with error: or warning: (" O[j] "): show it"
		}
		exit 1
	}' || rc=$?
	if ((rc == 1)); then
		touch "$want.n" "$got.n"
		diff -u --label shown --label printed "$want.n" "$got.n" | head -60 || true
	fi
	rm -f "$want.n" "$got.n"
	return "$rc"
}

# dump GOT OUT writes GOT with the path masks only (real identities kept).
dump() {
	PATHMAP=$PATHMAP LC_ALL=C awk "$MASK"'BEGIN { setup() } { print paths($0) }' "$1" >"$2"
}

status=0
for f in "${files[@]}"; do
	case $f in /*) ;; *) f=$PWD/$f ;; esac
	name=${f#"$ROOT"/}
	work=$(mktemp -d)
	mkdir -p "$work/bin" "$work/home" "$work/config" "$work/data" "$work/cache" "$work/want" "$work/got"
	# The project search walks up from the tutorial's directory: an empty
	# .git at the scratch root stops it there (git ignores an empty one),
	# so a leftover /tmp/domainforge.yaml never decides what a tutorial
	# acts on (docs/project-format.md, Finding the project).
	mkdir "$work/.git"
	ln -s "$BIN" "$work/bin/domainforge"
	# The scratch paths and what they read as, each as given and as the
	# kernel resolves it (macOS: /var is /private/var), longest first over
	# both: the given path can be inside the resolved one (/var/x in
	# /private/var/x), so replacing it first would leave /private/home/you.
	real=$(cd "$work" && pwd -P)
	PATHMAP=$(for w in "$work" "$real"; do
		printf '%s\t%s\n' "$w/home" /home/you "$w/config" /home/you/.config "$w/data" /home/you/.local/share "$w/cache" /home/you/.cache "$w" /tmp/scratch
	done | awk -F'\t' '{ print length($1) "\t" $0 }' | sort -t"$(printf '\t')" -k1,1nr | cut -f2- | tr '\t' '\n')
	{
		echo 'set -euo pipefail'
		# The runner's own messages go to fd 3, the run's log; each block's
		# output goes to its own file.
		echo 'exec 3>&2'
		# shellcheck disable=SC2016 # expanded by the tutorial's shell
		echo '__blk() { __cur=$__got/$1; exec >"$__cur" 2>&1; }'
		# shellcheck disable=SC2016
		echo '__fail() { { [[ -z ${__cur:-} ]] || tail -40 "$__cur"; echo "tutorials: $*"; } >&3; }'
		# shellcheck disable=SC2016
		echo '__expect() { local want=$1 rc=0; eval "$2" || rc=$?; [[ $rc == "$want" ]] || { __fail "$__at: wanted exit $want, got $rc: $2"; exit 1; }; }'
		# shellcheck disable=SC2016
		echo 'trap '\''__fail "failed in the block at $__at: $BASH_COMMAND"'\'' ERR'
		# shellcheck disable=SC2016
		echo '__dbpull() { [[ -z ${__dbdone:-} ]] || return 0; __dbdone=1; domainforge db pull --from "$__db" >"$__dblog" 2>&1 || { cat "$__dblog" >&3; __fail "$__at: db pull --from $__db failed"; exit 1; }; }'
		echo "__db=$(printf %q "$DB") __dblog=$(printf %q "$work/dbpull.log") __got=$(printf %q "$work/got")"
		echo '__at=start'
		extract "$f" "$work/want" "$name"
	} >"$work/run.sh"
	if (
		cd "$work/home"
		for v in $(env | sed -n 's/^\(DOMAINFORGE_[A-Z_]*\)=.*/\1/p'); do unset "$v"; done
		export PATH="$work/bin:$PATH" XDG_CONFIG_HOME="$work/config" XDG_DATA_HOME="$work/data" XDG_CACHE_HOME="$work/cache" NO_COLOR=1
		bash "$work/run.sh"
	) >"$work/out" 2>&1; then
		drift=0 checked=0
		for n in $(cd "$work/want" && ls | grep -v '\.line$' | sort -n); do
			w=$work/want/$n
			line=$(cat "$w.line")
			checked=$((checked + 1))
			[[ -f $work/got/$n ]] || : >"$work/got/$n"
			[[ -z $DUMP ]] || dump "$work/got/$n" "$DUMP/$(basename "$f").$line.txt"
			if ! d=$(compare "$w" "$work/got/$n"); then
				drift=$((drift + 1))
				echo "tutorials: $name:$line: the output shown differs from what the block before it printed:" >&2
				echo "$d" >&2
			fi
		done
		skipped=$(grep -c '^#__dbskip$' "$work/run.sh" || true)
		if ((drift == 0)); then
			echo "ok   $name ($(grep -c "^__blk " "$work/run.sh") blocks, $checked outputs$([[ $skipped == 0 ]] || echo ", $skipped db blocks skipped: set DOMAINFORGE_TUTORIAL_DB to run them"))"
		else
			echo "FAIL $name: $drift of $checked outputs differ" >&2
			status=1
		fi
	else
		echo "FAIL $name" >&2
		tail -40 "$work/out" >&2
		status=1
	fi
	rm -rf "$work"
done
exit $status
