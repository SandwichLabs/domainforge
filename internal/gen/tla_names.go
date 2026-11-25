package gen

import (
	"fmt"
	"strconv"
	"strings"
)

// Names in a TLA+ module. Model names are identifiers when the model is
// valid, but a dry run generates from a model with errors too, so every
// name is escaped: what is not an ASCII letter, digit or underscore
// becomes an underscore, a name with no letter gets one, and a name TLA+
// reserves (a keyword, an operator of the modules the specs extend, a
// WF_/SF_ prefix, a name the generator defines itself) is prefixed with
// x_. Each module allocates its identifiers through one used-set, so two
// names that escape alike take a number (Draft_2).

// tlaReserved are the words a module must not define: TLA+'s keywords, the
// operators of the standard modules the generated specs extend (Naturals,
// Integers, Sequences, FiniteSets, TLC) and of the modules a user might add
// beside them (Reals, Bags), and the names of the standard modules (a
// module file of that name would shadow it).
var tlaReserved = func() map[string]bool {
	words := strings.Fields(`ASSUME ASSUMPTION AXIOM BOOLEAN CASE CHOOSE CONSTANT CONSTANTS COROLLARY DOMAIN ELSE
		ENABLED EXCEPT EXTENDS FALSE IF IN INSTANCE LAMBDA LEMMA LET LOCAL MODULE NEW OBVIOUS OMITTED OTHER PROOF
		PROPOSITION PROVE QED RECURSIVE STATE STRING SUBSET SUFFICES TAKE TEMPORAL THEN THEOREM TRUE UNCHANGED UNION
		USE VARIABLE VARIABLES WITH WITNESS HAVE HIDE DEF DEFINE DEFS BY ACTION ONLY PICK
		Nat Int Real Infinity Seq Len Append Head Tail SubSeq SelectSeq IsFiniteSet Cardinality
		Print PrintT Assert JavaTime TLCGet TLCSet Permutations SortSeq RandomElement Any ToString TLCEval
		TLCModelValue TLCCache TLCDefer TLCNoOp TLCFP Trace Bags BagToSet SetToBag BagIn EmptyBag CopiesIn
		Naturals Integers Sequences FiniteSets TLC Reals Bags RealTime TLCExt Json Randomization Functions Toolbox`)
	m := map[string]bool{}
	for _, w := range words {
		m[w] = true
	}
	return m
}()

// tlaFixed are the names every generated module defines (the prelude and
// the specification's parts): model names never take them.
var tlaFixed = strings.Fields(`IntMin IntMax Strings ListMax Default_IntMin Default_IntMax Default_Strings Default_ListMax
	Ints Opaque Seqs SeqsIn Range InSeq SumSeq TDiv TMod Abs Scale RoundHalfUp RoundHalfEven CivilDoe CivilYoe CivilDoy CivilMp CivilDay CivilMonth CivilYear vars Init Next Spec TypeOK NoDeadEnd NoTrap
	States Terminal Labels Lits Within AtLeast AtMost AlwaysTerminates NeverStuck DoneMeansTerminal Object AllRules Satisfiable_All Narrow WithinOf AtLeastOf AtMostOf Reachable_done Reachable_failed Reachable_interrupted Reachable_all_done
	InBounds Initial Max2 Min2 LockHeldByItsRun`)

// tlaIdent escapes name as a TLA+ identifier (not yet allocated).
func tlaIdent(name string) string {
	var b strings.Builder
	letter := false
	for i := range len(name) {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			letter = true
			b.WriteByte(c)
		case c >= '0' && c <= '9' || c == '_':
			b.WriteByte(c)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= 120 {
			break // a name is at most 128 bytes in a valid model; keep identifiers short whatever it says
		}
	}
	out := b.String()
	if !letter {
		out = "x" + out
	}
	if tlaReserved[out] || strings.HasPrefix(out, "WF_") || strings.HasPrefix(out, "SF_") {
		out = "x_" + out
	}
	return out
}

// tlaNames is one module's (or one record type's) used-set.
type tlaNames struct {
	used map[string]bool
	fold bool // compare ignoring case (module and file names)
}

func newTLANames(fold bool, taken ...string) *tlaNames {
	n := &tlaNames{used: map[string]bool{}, fold: fold}
	for _, t := range taken {
		n.used[n.key(t)] = true
	}
	return n
}

func (n *tlaNames) key(s string) string {
	if n.fold {
		return strings.ToLower(s)
	}
	return s
}

// take allocates name (escaped), or name_2, name_3… when it is taken.
func (n *tlaNames) take(name string) string {
	base := tlaIdent(name)
	out := base
	for i := 2; n.used[n.key(out)] || tlaReserved[out]; i++ {
		out = base + "_" + strconv.Itoa(i)
	}
	n.used[n.key(out)] = true
	return out
}

// tlaString writes s as a TLA+ string literal, or ok false when it holds
// anything but printable ASCII (TLA+ strings have no escape for it).
func tlaString(s string) (string, bool) {
	var b strings.Builder
	b.WriteByte('"')
	for i := range len(s) {
		c := s[i]
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c >= 0x20 && c < 0x7f:
			b.WriteByte(c)
		default:
			return "", false
		}
	}
	b.WriteByte('"')
	return b.String(), true
}

// tlaComment makes s safe in a \* comment: one line of printable ASCII,
// with no block comment delimiters, at most 200 bytes.
func tlaComment(s string) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if c < 0x20 || c >= 0x7f {
			c = '?'
		}
		b.WriteByte(c)
		if b.Len() >= 200 {
			b.WriteString("...")
			break
		}
	}
	return strings.NewReplacer("(*", "( *", "*)", "* )").Replace(b.String())
}

// tlaValues allocates distinct TLA+ string literals for model values (a
// machine's state values): a value that is printable ASCII is itself, any
// other is escaped to one that is and made distinct.
type tlaValues struct {
	used  map[string]bool
	by    map[string]string
	order []string // every literal allocated, in order
}

func newTLAValues() *tlaValues { return &tlaValues{used: map[string]bool{}, by: map[string]string{}} }

func (v *tlaValues) lit(s string) string {
	if l, ok := v.by[s]; ok {
		return l
	}
	return v.fresh(s)
}

// fresh allocates a literal for s distinct from every other, even one
// for the same s (a step named done beside the flow's end done).
func (v *tlaValues) fresh(s string) string {
	l, ok := tlaString(s)
	if !ok || v.used[l] {
		base := tlaComment(s)
		base = strings.NewReplacer(`"`, "_", `\`, "_").Replace(base)
		for i := 1; ; i++ {
			cand := `"` + base + `"`
			if i > 1 || !ok {
				cand = fmt.Sprintf(`"%s~%d"`, base, i)
			}
			if !v.used[cand] {
				l = cand
				break
			}
		}
	}
	v.used[l] = true
	v.order = append(v.order, l)
	if _, ok := v.by[s]; !ok {
		v.by[s] = l
	}
	return l
}
