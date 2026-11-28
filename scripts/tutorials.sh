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
# records where the block starts, and `# exit N` lines made to check N.
extract() {
	awk -v file="$1" '
	function sq(s) { gsub(/\047/, "\047\\\047\047", s); return "\047" s "\047" }
	/^```/ {
		if (inblk) { inblk = 0; next }
		info = substr($0, 4); sub(/[ \t]+$/, "", info)
		if (info == "sh") { inblk = 1; print "__at=" sq(file ":" NR + 1) }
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
		echo '__at=start'
		extract "$f"
	} >"$work/run.sh"
	if (
		cd "$work/home"
		for v in $(env | sed -n 's/^\(DOMAINFORGE_[A-Z_]*\)=.*/\1/p'); do unset "$v"; done
		export PATH="$work/bin:$PATH" XDG_CONFIG_HOME="$work/config" XDG_DATA_HOME="$work/data" XDG_CACHE_HOME="$work/cache" NO_COLOR=1
		bash "$work/run.sh"
	) >"$work/out" 2>&1; then
		echo "ok   $name ($(grep -c "^__at='" "$work/run.sh") blocks)"
	else
		echo "FAIL $name" >&2
		tail -40 "$work/out" >&2
		status=1
	fi
	rm -rf "$work"
done
exit $status
