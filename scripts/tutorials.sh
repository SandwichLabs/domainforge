#!/usr/bin/env bash
# The tutorials' exit check: run every command a tutorial shows, so a tutorial
# cannot drift from what DomainForge does. For each docs/tutorials/NN-*.md (or
# the files named), in a new empty directory with its own config and data
# directories (no database, no user config, no DOMAINFORGE_* variables) and
# `domainforge` on PATH as the binary given:
#   - every fenced block whose info string is exactly `sh` runs, in order, in
#     one bash process (so `cd` and variables carry from block to block), with
#     errexit, nounset and pipefail; a block marked `sh norun` is shown, never
#     run (building, installing, anything that needs a database, a server or
#     the network);
#   - a block marked `sh db` needs the schema.org database: it runs only when
#     DOMAINFORGE_TUTORIAL_DB names a .db file (the checkout gate sets it to
#     the main checkout's data/v1/schemaorg-30.1.db when that exists; CI
#     leaves it unset). The runner then installs it with `domainforge db
#     pull --from "$DOMAINFORGE_TUTORIAL_DB"` once per tutorial, into the
#     tutorial's own data directory, just before its first `sh db` block.
#     Without it, `sh db` blocks are skipped and the run says how many;
#     plain `sh` blocks must not depend on them. Embeddings are never
#     configured, so `sh db` blocks see keyword search only;
#   - a one-line command ending in `# exit N` (or `# exit N: why`) must exit N,
#     and the run goes on;
#   - a failure prints the tutorial, the line of the block and the command's
#     output, and the check exits 1.
#
# Usage: scripts/tutorials.sh [path/to/domainforge] [docs/tutorials/NN-x.md...]
# The checkout gate runs it after scripts/checkout.sh (scripts/gate.sh).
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
[[ -x $BIN ]] || {
	echo "tutorials: no binary at $BIN (task build)" >&2
	exit 1
}
if [[ $# -gt 0 ]]; then
	files=("$@")
else
	shopt -s nullglob
	files=("$ROOT"/docs/tutorials/[0-9][0-9]-*.md)
fi
[[ ${#files[@]} -gt 0 ]] || {
	echo "tutorials: no tutorials found" >&2
	exit 1
}

# extract FILE prints the script: each `sh` block's lines, after a line that
# records where the block starts, and `# exit N` lines made to check N. A
# `sh db` block is the same after a call that installs the database once
# when there is one (DB set), else only a `#__dbskip` line that counts it.
extract() {
	awk -v file="$1" -v db="$([[ -n $DB ]] && echo 1)" '
	function sq(s) { gsub(/\047/, "\047\\\047\047", s); return "\047" s "\047" }
	/^```/ {
		if (inblk) { inblk = 0; next }
		info = substr($0, 4); sub(/[ \t]+$/, "", info)
		if (info == "sh") { inblk = 1; print "__at=" sq(file ":" NR + 1) }
		else if (info == "sh db" && db) { inblk = 1; print "__at=" sq(file ":" NR + 1); print "__dbpull" }
		else if (info == "sh db") { print "#__dbskip"; other = !other }
		else { other = !other }
		next
	}
	inblk {
		if (match($0, /[ \t]+# exit [0-9]+([^0-9].*)?$/)) {
			cmd = substr($0, 1, RSTART - 1)
			n = substr($0, RSTART); sub(/^[ \t]+# exit /, "", n); sub(/[^0-9].*$/, "", n)
			print "__expect " n " " sq(cmd)
		} else print
	}
	' "$1"
}

status=0
for f in "${files[@]}"; do
	name=${f#"$ROOT"/}
	work=$(mktemp -d)
	mkdir -p "$work/bin" "$work/home" "$work/config" "$work/data" "$work/cache"
	# The project search walks up from the tutorial's directory: an empty
	# .git at the scratch root stops it there (git ignores an empty one),
	# so a leftover /tmp/domainforge.yaml never decides what a tutorial
	# acts on (docs/project-format.md, Finding the project).
	mkdir "$work/.git"
	ln -s "$BIN" "$work/bin/domainforge"
	{
		echo 'set -euo pipefail'
		# shellcheck disable=SC2016 # expanded by the tutorial's shell
		echo '__expect() { local want=$1 rc=0; eval "$2" || rc=$?; [[ $rc == "$want" ]] || { echo "tutorials: $__at: wanted exit $want, got $rc: $2" >&2; exit 1; }; }'
		# shellcheck disable=SC2016
		echo 'trap '\''echo "tutorials: failed in the block at $__at: $BASH_COMMAND" >&2'\'' ERR'
		# shellcheck disable=SC2016
		echo '__dbpull() { [[ -z ${__dbdone:-} ]] || return 0; __dbdone=1; domainforge db pull --from "$__db" >"$__dblog" 2>&1 || { cat "$__dblog" >&2; echo "tutorials: $__at: db pull --from $__db failed" >&2; exit 1; }; }'
		echo "__db=$(printf %q "$DB") __dblog=$(printf %q "$work/dbpull.log")"
		echo '__at=start'
		extract "$f"
	} >"$work/run.sh"
	if (
		cd "$work/home"
		for v in $(env | sed -n 's/^\(DOMAINFORGE_[A-Z_]*\)=.*/\1/p'); do unset "$v"; done
		export PATH="$work/bin:$PATH" XDG_CONFIG_HOME="$work/config" XDG_DATA_HOME="$work/data" XDG_CACHE_HOME="$work/cache" NO_COLOR=1
		bash "$work/run.sh"
	) >"$work/out" 2>&1; then
		skipped=$(grep -c '^#__dbskip$' "$work/run.sh" || true)
		echo "ok   $name ($(grep -c "^__at='" "$work/run.sh") blocks$([[ $skipped == 0 ]] || echo ", $skipped db blocks skipped: set DOMAINFORGE_TUTORIAL_DB to run them"))"
	else
		echo "FAIL $name" >&2
		tail -40 "$work/out" >&2
		status=1
	fi
	rm -rf "$work"
done
exit $status
