package tlacheck

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const spec1 = "Spec == Init /\\ [][Next]_x"

func cfgOf(lines ...string) string {
	return "SPECIFICATION Spec\nCHECK_DEADLOCK FALSE\n" + strings.Join(lines, "\n") + "\n"
}

// TLC's action semantics: conjuncts left to right, the first x' = e
// assigns and a later one compares, x' \in S branches, UNCHANGED, IF.
func TestCheck_ActionSemantics(t *testing.T) {
	for _, tc := range []struct {
		name, next string
		states     int64
	}{
		{"assign then condition", `x' = (x + 1) % 3 /\ x' /= 0`, 3},
		{"a second x' = e compares", `x' = 1 /\ x' = 2`, 1},
		{"x' \\in S branches", `x \in {0} /\ x' \in {1, 2, 3}`, 4},
		{"IF chooses the action", `IF x < 2 THEN x' = x + 1 ELSE x' = 0`, 3},
		{"\\E branches", `\E d \in {1, 2} : x < 4 /\ x' = x + d`, 6},
		{"UNCHANGED is x' = x", `UNCHANGED x`, 1},
		{"CASE in an action", `CASE x = 0 -> x' = 5 [] OTHER -> UNCHANGED x`, 2},
		{"LET in an action", `LET y == x + 1 IN x < 3 /\ x' = y`, 4},
		{"an action through definitions", `Step(1) \/ Step(2)`, 4},
	} {
		src := mod("VARIABLE x\nInit == x = 0\nStep(d) == x < 3 /\\ x' = x + d /\\ x' < 4\nNext == " + tc.next + "\n" + spec1)
		res, err := checkSrc(t, src, cfgOf(), Options{})
		require.NoError(t, err, tc.name)
		assert.Equal(t, Holds, res.Verdict, tc.name)
		assert.Equal(t, tc.states, res.Distinct, tc.name)
	}
}

func TestCheck_ActionErrors(t *testing.T) {
	for _, tc := range []struct{ vars, init, next, msg string }{
		{"x", "x = 0", `x' > 0 /\ x' = 1`, "x' is read before it is given a value"},
		{"x, y", "x = 0 /\\ y = 0", `x' = 1`, "does not give the variable y a value"},
		{"x, y", "x = 0", `UNCHANGED <<x, y>>`, "initial state does not give the variable y"},
		{"x", "x > 0 /\\ x = 1", `UNCHANGED x`, "read in Init before"},
	} {
		src := mod("VARIABLES " + tc.vars + "\nInit == " + tc.init + "\nNext == " + tc.next + "\nSpec == Init /\\ [][Next]_<<" + tc.vars + ">>")
		_, err := checkSrc(t, src, cfgOf(), Options{})
		requireCode(t, err, CodeEval, tc.next)
		assert.Contains(t, err.Error(), tc.msg)
	}
}

// Breadth first: a violated invariant's trace is a shortest one, named by
// action, whatever the order the actions are listed in.
func TestCheck_ShortestTrace(t *testing.T) {
	src := mod(`VARIABLE x
Init == x = 0
Slow == x < 10 /\ x' = x + 1
Jump == x = 1 /\ x' = 7
Next == Slow \/ Jump
Spec == Init /\ [][Next]_x
Inv == x /= 7`)
	res, err := checkSrc(t, src, cfgOf("INVARIANT Inv"), Options{})
	require.NoError(t, err)
	assert.Equal(t, Violated, res.Verdict)
	assert.Equal(t, "Inv", res.Check)
	assert.Equal(t, 3, res.Depth)
	require.Len(t, res.Trace, 3)
	var acts []string
	for _, s := range res.Trace {
		acts = append(acts, s.Action+"="+s.State[0].Value)
	}
	assert.Equal(t, []string{"=0", "Slow=1", "Jump=7"}, acts)
	assert.Equal(t, 6, res.Trace[2].Line, "Jump's line")

	res, err = checkSrc(t, src, cfgOf("INVARIANT Zero")+"", Options{})
	requireCode(t, err, CodeConfig, "an invariant the module does not define")
	_ = res

	src2 := strings.Replace(src, "Inv == x /= 7", "Inv == x /= 0", 1)
	res, err = checkSrc(t, src2, cfgOf("INVARIANT Inv"), Options{})
	require.NoError(t, err)
	assert.True(t, res.Initial, "an initial state violates it: no count, as TLC")
	assert.Equal(t, 1, res.Depth)
}

// CONSTRAINT: a state it fails is generated and checked against the
// invariants, then dropped (not counted, not explored), as in TLC: x' = x
// + 1 under x < 3 finds 3 distinct states, and x < 3 as an invariant is
// violated at the dropped x = 3.
func TestCheck_Constraint(t *testing.T) {
	src := mod("VARIABLE x\nInit == x = 0\nNext == x' = x + 1\n" + spec1 + "\nC == x < 3")
	res, err := checkSrc(t, src, cfgOf("CONSTRAINT C"), Options{})
	require.NoError(t, err)
	assert.Equal(t, Holds, res.Verdict)
	assert.Equal(t, int64(3), res.Distinct)
	assert.Equal(t, int64(3), res.Generated)

	res, err = checkSrc(t, src, cfgOf("CONSTRAINT C", "INVARIANT C"), Options{})
	require.NoError(t, err)
	assert.Equal(t, Violated, res.Verdict)
	assert.Equal(t, 4, res.Depth)
}

func TestCheck_EnabledIgnoresTheConstraint(t *testing.T) {
	src := mod("VARIABLE x\nInit == x = 0\nNext == x < 5 /\\ x' = x + 1\n" + spec1 + "\nC == x < 3\nLive == ENABLED Next\nMoves == ENABLED (Next /\\ x' /= x)")
	res, err := checkSrc(t, src, cfgOf("CONSTRAINT C", "INVARIANT Live"), Options{})
	require.NoError(t, err)
	assert.Equal(t, Holds, res.Verdict, "x = 2 can step to x = 3, which the constraint drops")
	src = strings.Replace(src, "C == x < 3", "C == TRUE", 1)
	res, err = checkSrc(t, src, cfgOf("INVARIANT Moves"), Options{})
	require.NoError(t, err)
	assert.Equal(t, Violated, res.Verdict)
	assert.Equal(t, 6, res.Depth, "x = 5 has no step")
}

func TestCheck_Assume(t *testing.T) {
	src := mod("CONSTANT N\nASSUME N > 2\nVARIABLE x\nInit == x = N\nNext == UNCHANGED x\n" + spec1)
	res, err := checkSrc(t, src, cfgOf()+"CONSTANT N = 3\n", Options{})
	require.NoError(t, err)
	assert.Equal(t, int64(1), res.Distinct)
	_, err = checkSrc(t, src, cfgOf()+"CONSTANT N = 1\n", Options{})
	requireCode(t, err, CodeAssume)
	_, err = checkSrc(t, src, cfgOf(), Options{})
	requireCode(t, err, CodeConfig, "N has no value")
	_, err = checkSrc(t, src, cfgOf()+"CONSTANT N = 3 M = 1\n", Options{})
	requireCode(t, err, CodeConfig, "M is no constant")
}

// Constants: values, model values, substitutions, and a definition the
// .cfg replaces.
func TestCheck_Constants(t *testing.T) {
	src := mod("CONSTANTS S, None, Lo\nVARIABLE x\nDefault_Lo == -2\nPick == S\nInit == x \\in S \\cup {None} /\\ Lo = -2\nNext == UNCHANGED x\n" + spec1 + "\nTypeOK == x \\in Pick \\cup {None}")
	res, err := checkSrc(t, src, cfgOf("INVARIANT TypeOK")+"CONSTANTS\n  S = {a, b}\n  None = None\n  Lo <- Default_Lo\n", Options{})
	require.NoError(t, err)
	assert.Equal(t, int64(3), res.Distinct)
	res, err = checkSrc(t, src+"", cfgOf("INVARIANT TypeOK")+"CONSTANTS S = {a, b} None = None Lo <- Default_Lo Pick <- Other\n", Options{})
	requireCode(t, err, CodeConfig, "Other is not defined")
	_ = res
}

func TestCheck_DeadlockAndEmptyInit(t *testing.T) {
	src := mod("VARIABLE x\nInit == x = 0\nNext == x < 2 /\\ x' = x + 1\n" + spec1)
	_, err := checkSrc(t, src, "SPECIFICATION Spec\n", Options{})
	requireCode(t, err, CodeDeadlock, "TLC checks deadlock by default")
	src = mod("VARIABLE x\nInit == x \\in {}\nNext == UNCHANGED x\n" + spec1)
	_, err = checkSrc(t, src, cfgOf(), Options{})
	requireCode(t, err, CodeNoState)
}

// <>P under weak fairness: an SCC of ~P states with a fair cycle.
func TestCheck_Liveness(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		cfgExtra   string
		verdict    Verdict
		stutter    bool
	}{
		{"reached under WF", "Init == x = 0\nNext == x < 2 /\\ x' = x + 1\nSpec == Init /\\ [][Next]_x /\\ WF_x(Next)\nP == <>(x = 2)", "", Holds, false},
		{"stutters without fairness", "Init == x = 0\nNext == x < 2 /\\ x' = x + 1\nSpec == Init /\\ [][Next]_x\nP == <>(x = 2)", "", Violated, true},
		{"a cycle of two states", "Init == x = 0\nNext == x' = 1 - x\nSpec == Init /\\ [][Next]_x /\\ WF_x(Next)\nP == <>(x = 5)", "", Violated, false},
		{"stuck where nothing is enabled", "Init == x = 0\nNext == x < 1 /\\ x' = x + 1\nSpec == Init /\\ [][Next]_x /\\ WF_x(Next)\nP == <>(x = 5)", "", Violated, true},
		{"enabled past the constraint: no fair stutter", "Init == x = 0\nNext == x' = x + 1\nSpec == Init /\\ [][Next]_x /\\ WF_x(Next)\nC == x < 3\nP == <>(x = 10)", "CONSTRAINT C", Holds, false},
		{"P at the start", "Init == x = 0\nNext == x' = 1 - x\nSpec == Init /\\ [][Next]_x\nP == <>(x = 0)", "", Holds, false},
	} {
		src := mod("VARIABLE x\n" + tc.body)
		res, err := checkSrc(t, src, cfgOf("PROPERTY P", tc.cfgExtra), Options{})
		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.verdict, res.Verdict, tc.name)
		if res.Verdict == Violated {
			assert.Equal(t, tc.stutter, res.Stutter, tc.name)
			assert.NotEmpty(t, res.Trace, tc.name)
			assert.Equal(t, "property", res.Kind)
		}
	}
}

// WF_vars(A) for an A other than Next: Havoc's steps are not A's, so a
// cycle of them is unfair while Move is enabled (generation.md: a sibling
// machine's effects).
func TestCheck_FairnessOfASubAction(t *testing.T) {
	body := `VARIABLES x, y
vars == <<x, y>>
Init == x = 0 /\ y = 0
Move == x = 0 /\ x' = 1 /\ UNCHANGED y
Havoc == y' = 1 - y /\ UNCHANGED x
Next == Move \/ Havoc
P == <>(x = 1)
`
	res, err := checkSrc(t, mod(body+"Spec == Init /\\ [][Next]_vars /\\ WF_vars(Move)"), cfgOf("PROPERTY P"), Options{})
	require.NoError(t, err)
	assert.Equal(t, Holds, res.Verdict, "Move stays enabled on the Havoc cycle")
	assert.Equal(t, int64(4), res.Distinct)
	res, err = checkSrc(t, mod(body+"Spec == Init /\\ [][Next]_vars /\\ WF_vars(Next)"), cfgOf("PROPERTY P"), Options{})
	require.NoError(t, err)
	assert.Equal(t, Violated, res.Verdict, "Havoc's steps are Next's")
	assert.False(t, res.Stutter)
	assert.Equal(t, int64(4), res.Distinct, "a property's count is the whole state space's")
}

func TestCheck_RefusesOutsideTheSubset(t *testing.T) {
	two := "VARIABLES x, y\nInit == x = 0 /\\ y = 0\nNext == UNCHANGED <<x, y>>\n"
	for _, tc := range []struct{ body, cfg, msg string }{
		{two + "Spec == Init /\\ [][Next]_x", cfgOf(), "not every variable"},
		{two + "Spec == Init /\\ [][Next]_<<x, y>> /\\ WF_x(Next)", cfgOf(), "not every variable"},
		{two + "Spec == Init /\\ [][Next]_<<x, y>>\nP == []<>(x = 0)", cfgOf("PROPERTY P"), "not <>P"},
		{two + "Spec == Init /\\ [][Next]_<<x, y>>\nP == <>[](x = 0)", cfgOf("PROPERTY P"), "not <>P"},
		{two + "Spec == Init /\\ [][Next]_<<x, y>>\nI == x' = x", cfgOf("INVARIANT I"), "not a state predicate"},
		{two + "Spec == Init /\\ [][Next]_<<x, y>> /\\ []<>(x = 0)", cfgOf(), "outside the subset"},
		{two + "Spec == Init /\\ [][Next]_<<x, y>>", cfgOf() + "SYMMETRY S\n", "SYMMETRY"},
		{two + "Spec == Init /\\ [][Next]_<<x, y>>", cfgOf() + "VIEW V\n", "VIEW"},
	} {
		_, err := checkSrc(t, mod(tc.body), tc.cfg, Options{})
		requireCode(t, err, CodeUnsupported, tc.body)
		assert.Contains(t, err.Error(), tc.msg, tc.body)
	}
}

// Caps: a state explosion, memory, time and a huge initial set fail fast
// with a problem code.
func TestCheck_Caps(t *testing.T) {
	explode := mod("VARIABLES x, y\nInit == x = 0 /\\ y = 0\nNext == x' \\in 0..1000 /\\ y' \\in 0..1000\nSpec == Init /\\ [][Next]_<<x, y>>")
	_, err := checkSrc(t, explode, cfgOf(), Options{Limits: Limits{MaxStates: 5000}})
	requireCode(t, err, CodeTooLarge)
	assert.Contains(t, err.Error(), "5000 distinct states")

	_, err = checkSrc(t, explode, cfgOf(), Options{Limits: Limits{MaxMemory: 100_000}})
	requireCode(t, err, CodeTooLarge)
	assert.Contains(t, err.Error(), "bytes")

	// A clock that moves a second each time it is read: the cap is hit
	// after a bounded number of reads, never by waiting.
	now := time.Unix(0, 0)
	clock := func() time.Time {
		now = now.Add(time.Second)
		return now
	}
	_, err = checkSrc(t, explode, cfgOf(), Options{Limits: Limits{MaxTime: time.Minute}, Clock: clock})
	requireCode(t, err, CodeTimeout)

	big := mod("VARIABLE x\nInit == x \\in [1..30 -> 1..30]\nNext == UNCHANGED x\n" + spec1)
	_, err = checkSrc(t, big, cfgOf(), Options{})
	requireCode(t, err, CodeTooLarge)

	// Calls times nesting: a recursion under expressions nested to the
	// parser's cap, at default limits, stops at the evaluation-depth cap,
	// never by overflowing the stack.
	nested := strings.Repeat("(1 + ", 120) + "F(n - 1)" + strings.Repeat(")", 120)
	stack := mod("RECURSIVE F(_)\nF(n) == IF n = 0 THEN 0 ELSE " + nested + "\nVARIABLE x\nInit == x = F(4900)\nNext == UNCHANGED x\n" + spec1)
	_, err = checkSrc(t, stack, cfgOf(), Options{})
	requireCode(t, err, CodeTooLarge)
	assert.Contains(t, err.Error(), "evaluation nested more than")

	deep := mod("RECURSIVE F(_)\nF(n) == IF n = 0 THEN 0 ELSE 1 + F(n - 1)\nVARIABLE x\nInit == x = F(1000000)\nNext == UNCHANGED x\n" + spec1)
	_, err = checkSrc(t, deep, cfgOf(), Options{})
	requireCode(t, err, CodeTooLarge)
}

func TestConfig_Parse(t *testing.T) {
	c, err := ParseConfig("M.cfg", []byte(`\* a comment
CONSTANTS
  IntMin <- Default_IntMin
  N = 3
  S = {a, "b", 1, TRUE}
  M = -2
SPECIFICATION Spec
INVARIANT TypeOK
INVARIANTS A B
PROPERTY Live
CONSTRAINT InBounds
CHECK_DEADLOCK FALSE
`), Limits{})
	require.NoError(t, err)
	assert.Equal(t, "Spec", c.Spec)
	assert.Equal(t, []string{"TypeOK", "A", "B"}, c.Invariants)
	assert.Equal(t, []string{"Live"}, c.Properties)
	assert.Equal(t, []string{"InBounds"}, c.Constraints)
	assert.False(t, c.CheckDeadlock)
	require.Len(t, c.Constants, 4)
	assert.Equal(t, "Default_IntMin", c.Constants[0].Subst)
	assert.Equal(t, `{TRUE, 1, "b", a}`, Format(c.Constants[2].Value.value()))
	assert.Equal(t, Int(-2), c.Constants[3].Value.value())

	for _, tc := range []struct{ src, code string }{
		{"SYMMETRY Perms\n", CodeUnsupported},
		{"ACTION_CONSTRAINT A\n", CodeUnsupported},
		{"CHECK_DEADLOCK MAYBE\n", CodeConfig},
		{"SPECIFICATION A B\n", CodeConfig},
		{"INVARIANT\n", CodeConfig},
		{"CONSTANT N <- [M] D\n", CodeUnsupported},
		{"bogus\n", CodeConfig},
		{"CONSTANT S = " + strings.Repeat("{", 1000), CodeTooLarge},
	} {
		_, err := ParseConfig("M.cfg", []byte(tc.src), Limits{})
		requireCode(t, err, tc.code, tc.src)
	}
	_, err = ParseConfig("M.cfg", []byte(strings.Repeat("\\* x\n", 1<<18)), Limits{MaxConfigBytes: 1 << 10})
	requireCode(t, err, CodeTooLarge)
}
