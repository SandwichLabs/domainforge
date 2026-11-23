#!/bin/sh
# A stand-in Go checker for scripts/scripts-test.sh (TLA_GO_CHECKER): it
# answers each run with the line FAKE_EXPECT (scripts/tla-expect.txt) lists
# for it, after a random pause, so runs finish out of order and the test
# sees whether tla-check.sh's outcome depends on that order. FAKE_LIE names
# one run ("project/file.cfg CHECK") it answers wrongly (one state more).
#
# Usage, as tlacheck: fakecheck.sh -config FILE.cfg -workers N FILE.tla,
# in the run's directory, with TLA_RUN_LABEL naming the run (or in
# $WORK/vac, the self-test).
set -eu
cfg=$2
here=$(pwd)

# A pause of 0 to 49 ms.
ms=$(awk -v s="$$" 'BEGIN { srand(s); printf "%d", rand() * 50 }')
sleep "$(awk -v m="$ms" 'BEGIN { printf "%.3f", m / 1000 }')" 2>/dev/null || true

check=$(sed -n 's/^\(INVARIANT\|PROPERTY\) \([A-Za-z0-9_]*\)$/\2/p' "$cfg" | head -1)

# The self-test's module: Vac.other stops on Breaks, Vac.holds holds.
case $(basename "$here") in vac)
	case $cfg in
	Vac.other.cfg)
		echo '{"result":"violated","check":"Breaks","distinct_states":null,"depth":1}'
		exit 1
		;;
	*)
		echo '{"result":"holds","check":"Holds","distinct_states":1,"depth":null}'
		exit 0
		;;
	esac
	;;
esac

# tla-check.sh names the run (project/file.cfg) in TLA_RUN_LABEL.
label=$TLA_RUN_LABEL
line=$(grep -v '^[[:space:]]*\(#\|$\)' "$FAKE_EXPECT" | sed 's/[[:space:]]*#.*$//; s/[[:space:]][[:space:]]*/ /g' |
	awk -v l="$label" -v c="${check:--}" '$1 == l && $3 == c' | head -1)
if [ -z "$line" ]; then
	echo "fakecheck: no line for $label ${check:--}" >&2
	exit 3
fi
verdict=$(echo "$line" | cut -d' ' -f2)
states=$(echo "$line" | sed -n 's/.* states=\([0-9-]*\).*/\1/p')
depth=$(echo "$line" | sed -n 's/.* depth=\([0-9]*\).*/\1/p')
[ "$states" != - ] || states=null
[ -n "$depth" ] || depth=null
if [ "${FAKE_LIE:-}" = "$label ${check:--}" ] && [ "$states" != null ]; then
	states=$((states + 1))
fi
case $verdict in
violated)
	echo "{\"result\":\"violated\",\"check\":\"$check\",\"distinct_states\":$states,\"depth\":$depth}"
	exit 1
	;;
*)
	echo "{\"result\":\"holds\",\"check\":\"$check\",\"distinct_states\":$states,\"depth\":null}"
	;;
esac
