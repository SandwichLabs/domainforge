#!/usr/bin/env bash
# task doctor: what is installed against what the tasks and gates need,
# with versions (CONTRIBUTING.md, Requirements, is the same list). Each
# row is a tool, the version wanted, the one found, its status and what
# needs it:
#   ok        installed, at the version wanted
#   differs   installed at another version (runs, but CI's is the pin)
#   old       installed below the version needed
#   missing   not installed
# Exits 1 when a required tool (go, task, git) or one the fast tier needs
# (golangci-lint, jq, bash 4.4 or later, GNU coreutils and findutils) is
# missing or old; an optional tool (node, java, Chrome, gh) only disables
# what it is listed for, and the gate that needs it reads `skip (no TOOL)`.
#
#   scripts/doctor.sh          the table
#   scripts/doctor.sh --gnu    only the GNU check, quiet when it passes:
#                              scripts/gate.sh runs it before any gate
#
# Runs on the machines it diagnoses: bash 3.2, BSD tools, no jq. The pins
# are read where they are kept: go.mod, .node-version, ci.yml (the
# golangci-lint version), Taskfile.yml (Chrome) and tools/tlarun/jar.go.
set -u

ROOT=$(cd "$(dirname "$0")/.." && pwd)

# vge A B: A >= B, as dotted numbers (a missing part is 0).
vge() {
	awk -v a="$1" -v b="$2" 'BEGIN {
		na = split(a, x, "."); nb = split(b, y, "."); n = na > nb ? na : nb
		for (i = 1; i <= n; i++) { if ((x[i] + 0) > (y[i] + 0)) exit 0; if ((x[i] + 0) < (y[i] + 0)) exit 1 }
		exit 0
	}'
}

# gnu_check prints what of GNU coreutils and findutils the gates use is
# missing, one a line, by what each command must do (not by its name: a
# find that is not GNU's but takes the same options passes).
gnu_check() {
	command -v timeout >/dev/null && timeout -k 1 5 true 2>/dev/null || echo "timeout -k (coreutils)"
	command -v sha256sum >/dev/null || echo "sha256sum (coreutils)"
	[[ $(printf '1.10\n1.9\n' | sort -V 2>/dev/null | head -1) == 1.9 ]] || echo "sort -V (coreutils)"
	find "$ROOT" -maxdepth 0 -regextype posix-extended -regex '.*' -printf '' 2>/dev/null || echo "find -regextype, -printf (findutils)"
}

gnu_hint() {
	echo "the gates need GNU coreutils and findutils:"
	echo "  macOS: brew install coreutils findutils, then put their gnubin directories first on PATH"
	echo "  (Homebrew installs them as gtimeout, gfind, gsha256sum; gnubin has the plain names):"
	echo "  export PATH=\"\$(brew --prefix)/opt/coreutils/libexec/gnubin:\$(brew --prefix)/opt/findutils/libexec/gnubin:\$PATH\""
}

if [[ ${1:-} == --gnu ]]; then
	miss=$(gnu_check)
	[[ -z $miss ]] && exit 0
	echo "gate.sh: not found or not GNU: $(echo "$miss" | paste -sd, - | sed 's/,/, /g')"
	gnu_hint
	exit 1
fi
[[ $# -eq 0 ]] || {
	echo "usage: scripts/doctor.sh [--gnu]" >&2
	exit 2
}

bad=0
rows=
# row TOOL WANT FOUND STATUS CLASS NEEDS: one line of the table; a
# missing or old tool of CLASS required or gates sets the exit.
row() {
	rows="$rows$1	$2	$3	$4	$6
"
	case $4 in missing | old) [[ $5 == optional ]] || bad=1 ;; esac
}
first() { "$@" 2>&1 | head -1; }

# Go: go.mod's go line is the least version.
want=$(sed -n 's/^go \([0-9.]*\)$/\1/p' "$ROOT/go.mod")
if command -v go >/dev/null; then
	have=$(go env GOVERSION 2>/dev/null | sed 's/^go//')
	if vge "$have" "$want"; then st=ok; else st=old; fi
	row go "$want+" "$have" "$st" required "building, task test, every gate"
else row go "$want+" - missing required "building, task test, every gate"; fi

if command -v task >/dev/null; then
	have=$(task --version 2>/dev/null | sed 's/^Task version: //; s/^v//; s/ .*//')
	case $have in 3.*) st=ok ;; *) st=differs ;; esac
	row task v3 "$have" "$st" required "every task command"
else row task v3 - missing required "every task command"; fi

if command -v git >/dev/null; then
	row git any "$(git --version | sed 's/^git version //')" ok required "the blob check, the gates' tree keys"
else row git any - missing required "the blob check, the gates' tree keys"; fi

# golangci-lint: the version CI installs.
want=$(sed -n 's/^ *version: v\([0-9.]*\) *# golangci-lint.*$/\1/p' "$ROOT/.github/workflows/ci.yml" | head -1)
[[ -n $want ]] || want=$(sed -n 's/^ *version: v\([0-9.]*\)$/\1/p' "$ROOT/.github/workflows/ci.yml" | head -1)
if command -v golangci-lint >/dev/null; then
	have=$(golangci-lint --version 2>/dev/null | sed -n 's/.*version v\{0,1\}\([0-9][0-9.]*\).*/\1/p' | head -1)
	if [[ $have == "$want" ]]; then st=ok; else st=differs; fi
	row golangci-lint "v$want" "v$have" "$st" gates "task lint, task check, the check gate"
else row golangci-lint "v$want" - missing gates "task lint, task check, the check gate"; fi

if command -v jq >/dev/null; then
	row jq any "$(jq --version 2>/dev/null | sed 's/^jq-//')" ok gates "scripts/gate.sh, task example, task scripts:test"
else row jq any - missing gates "scripts/gate.sh, task example, task scripts:test"; fi

# bash: the one on PATH, which the scripts' #!/usr/bin/env bash runs. 4.4:
# gate.sh expands empty arrays ("${skip[@]}") under set -u, an unbound
# variable before it.
if command -v bash >/dev/null; then
	have=$(bash -c 'echo "${BASH_VERSINFO[0]}.${BASH_VERSINFO[1]}"')
	if vge "$have" 4.4; then st=ok; else st=old; fi
	row bash 4.4+ "$have" "$st" gates "scripts/gate.sh, the scripts' tests"
else row bash 4.4+ - missing gates "scripts/gate.sh, the scripts' tests"; fi

miss=$(gnu_check)
if [[ -z $miss ]]; then
	row "GNU coreutils, findutils" any found ok gates "scripts/gate.sh (timeout, find -printf, sort -V), task fetch:*"
else
	row "GNU coreutils, findutils" any "no $(echo "$miss" | sed 's/ (.*//' | paste -sd, - | sed 's/,/, /g')" missing gates "scripts/gate.sh (timeout, find -printf, sort -V), task fetch:*"
fi

# node: .node-version is CI's. Each gate has its own least version (as
# gate.sh's node_check): tutorials 22.18 (.ts files with no flag), eval-ts
# 22.6 (type stripping behind its flag), wasm-smoke and docs-diagrams 22.0.
want=$(tr -d '[:space:]v' <"$ROOT/.node-version")
needs="tutorials (22.18+), eval-ts (22.6+), wasm-smoke, docs-diagrams (22+)"
if command -v node >/dev/null; then
	have=$(node --version 2>/dev/null | sed 's/^v//')
	if [[ $have == "$want" ]]; then st=ok; elif vge "$have" 22.18; then st=differs; else st=old; fi
	if [[ $st == old ]]; then
		cannot=
		for g in tutorials:22.18 eval-ts:22.6 wasm-smoke:22.0 docs-diagrams:22.0; do
			vge "$have" "${g#*:}" || cannot="$cannot${cannot:+, }${g%%:*}"
		done
		needs="$needs; too old for $cannot"
	fi
	row node "$want" "$have" "$st" optional "$needs"
else row node "$want" - missing optional "$needs"; fi

if command -v java >/dev/null; then
	have=$(first java -version | sed -n 's/.*version "\([0-9][0-9.]*\).*/\1/p')
	major=${have%%.*}
	[[ $major != 1 ]] || major=$(echo "$have" | cut -d. -f2)
	if vge "${major:-0}" 11; then st=ok; else st=old; fi
	row java 11+ "${have:-?}" "$st" optional "TLC: task tla:check, the tla-g and tla-h gates"
else row java 11+ - missing optional "TLC: task tla:check, the tla-g and tla-h gates"; fi

# The pinned tla2tools.jar: in the shared cache, or downloaded on first use.
pin=$(sed -n 's/^[[:space:]]*jarSHA256[[:space:]]*=[[:space:]]*"\([0-9a-f]\{64\}\)"$/\1/p' "$ROOT/tools/tlarun/jar.go")
cache=${XDG_CACHE_HOME:-}
if [[ -z $cache ]]; then
	if [[ $(uname -s) == Darwin ]]; then cache=$HOME/Library/Caches; else cache=$HOME/.cache; fi
fi
# Each copy is hashed as tlarun's resolveJar would: TLA2TOOLS_JAR without
# the pin is refused; a cache or data/tla copy without it is passed over.
sha256() {
	if command -v sha256sum >/dev/null; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi
}
download="TLC: downloaded on first use (GH_TOKEN, GITHUB_TOKEN or gh signed in)"
if [[ -n ${TLA2TOOLS_JAR:-} && -f $TLA2TOOLS_JAR ]]; then
	if [[ $(sha256 "$TLA2TOOLS_JAR") == "$pin" ]]; then
		row tla2tools.jar "${pin:0:12}" "TLA2TOOLS_JAR" ok optional "TLC"
	else
		row tla2tools.jar "${pin:0:12}" "TLA2TOOLS_JAR, another SHA-256" old optional "TLC refuses it: unset TLA2TOOLS_JAR, or point it at the pinned jar"
	fi
elif [[ -f $cache/domainforge-tla/$pin/tla2tools.jar && $(sha256 "$cache/domainforge-tla/$pin/tla2tools.jar") == "$pin" ]]; then
	row tla2tools.jar "${pin:0:12}" cached ok optional "TLC"
elif [[ -f $ROOT/data/tla/tla2tools.jar && $(sha256 "$ROOT/data/tla/tla2tools.jar") == "$pin" ]]; then
	row tla2tools.jar "${pin:0:12}" "data/tla" ok optional "TLC (copied into the shared cache on first use)"
elif [[ -f $cache/domainforge-tla/$pin/tla2tools.jar || -f $ROOT/data/tla/tla2tools.jar ]]; then
	row tla2tools.jar "${pin:0:12}" "another SHA-256" ok optional "$download; the copy found is not the pinned one"
else
	row tla2tools.jar "${pin:0:12}" "not yet" ok optional "$download"
fi

# Chrome: DOMAINFORGE_CHROME, else the pinned build task fetch:chrome
# installs (linux64).
cv=$(sed -n 's/^ *CHROME_VERSION: *\([0-9.]*\).*/\1/p' "$ROOT/Taskfile.yml")
if [[ -n ${DOMAINFORGE_CHROME:-} ]]; then
	if [[ -x $DOMAINFORGE_CHROME ]]; then st=ok; else st=missing; fi
	row chrome "$cv" "DOMAINFORGE_CHROME" "$st" optional "web:smoke, the web-smoke gate"
elif [[ $(uname -s) == Linux ]]; then
	if [[ -x $HOME/.cache/domainforge-chrome/$cv/chrome-headless-shell-linux64/chrome-headless-shell ]]; then
		row chrome "$cv" "$cv" ok optional "web:smoke, the web-smoke gate"
	else
		row chrome "$cv" "not fetched" ok optional "web:smoke fetches it (task fetch:chrome)"
	fi
else
	row chrome "$cv" - missing optional "web:smoke: set DOMAINFORGE_CHROME (the pinned build is linux64 only)"
fi
if [[ -r /proc/sys/kernel/apparmor_restrict_unprivileged_userns && $(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns) == 1 ]]; then
	row "chrome sandbox" "userns" restricted old optional "web:smoke: sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0"
fi

if command -v gh >/dev/null; then
	if gh auth status >/dev/null 2>&1; then st=ok; have="signed in"; else st=differs; have="not signed in"; fi
	row gh "signed in" "$have" "$st" optional "db pull from github://, task db:release, the tla2tools.jar download"
else row gh "signed in" - missing optional "db pull from github://, task db:release, the tla2tools.jar download"; fi

printf '%s' "$rows" | awk -F'\t' '
	BEGIN { h[1] = "TOOL"; h[2] = "WANT"; h[3] = "FOUND"; h[4] = "STATUS"; h[5] = "NEEDED BY" }
	{ n++; for (i = 1; i <= 5; i++) { c[n, i] = $i; if (length($i) > w[i]) w[i] = length($i) } }
	END {
		for (i = 1; i <= 4; i++) if (length(h[i]) > w[i]) w[i] = length(h[i])
		printf "%-" w[1] "s  %-" w[2] "s  %-" w[3] "s  %-" w[4] "s  %s\n", h[1], h[2], h[3], h[4], h[5]
		for (r = 1; r <= n; r++) printf "%-" w[1] "s  %-" w[2] "s  %-" w[3] "s  %-" w[4] "s  %s\n", c[r, 1], c[r, 2], c[r, 3], c[r, 4], c[r, 5]
	}'
if [[ -n $miss ]]; then
	echo
	gnu_hint
fi
if ((bad)); then
	echo
	echo "doctor: a required tool, or one the fast tier needs, is missing or old (CONTRIBUTING.md, Requirements)"
	exit 1
fi
