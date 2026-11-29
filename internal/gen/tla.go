package gen

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The tla target (docs/generation.md, TLA+): a TLA+ module and TLC model
// configuration per machine and per flow, and one module per object with
// rules, for bounded model checking with TLC. Off unless enabled. Each
// module is written line by line, every line recording the element it
// comes from (the trace), and every action or operator carries a
// "\* @df <element>" comment so a TLC counterexample's action names lead
// back to the model.

// Codes of the tla target's findings.
const (
	CodeTLAUntranslated   = "gen.tla_untranslated"    // part of a guard or rule is not TLA+: it is an unknown boolean
	CodeTLARounding       = "gen.tla_rounding"        // a decimal result finer than decimal_scale is an unknown boolean
	CodeTLAOptional       = "gen.tla_optional_field"  // a read of (or has() on) a field that is not required is an unknown boolean
	CodeTLAEmptyDomain    = "gen.tla_empty_domain"    // a field's or machine's set is empty within the bounds: TLC would explore nothing
	CodeTLATooLarge       = "gen.tla_too_large"       // a module over the size cap is not written
	CodeTLASourcesDropped = "gen.tla_sources_dropped" // a module over the size cap with its source comments is written without them
	CodeTLAOutOfRange     = "gen.tla_out_of_range"    // error: a value past TLC's integers (±2^31-1): the module is not written
	CodeTLAStateCollision = "gen.tla_state_collision" // error: a machine whose states share a status value, or whose status field is not text: its modules are not written
	CodeTLALiterals       = "gen.tla_literals"        // numeric literals past the cap are not added to Ints
	CodeTLAWide           = "gen.tla_wide"            // a rules module's class not narrowed for a cap (info)
)

// Bounds on the tla settings.
const (
	tlaIntLimit  = 1000 // int_min and int_max lie within ±1000
	tlaIntSpan   = 64   // int_max - int_min at most 64
	tlaMaxStrs   = 8
	tlaMaxList   = 4
	tlaMaxScale  = 6
	tlaScaleOff  = "off"
	tlaUnknownAt = "u"
	tlaMaxModule = 4 << 20 // bytes of one module: past it the module is not written
	tlaMaxNums   = 16      // numeric literals a module adds (with ±1) to Ints
	tlaMaxRuns   = 3       // runs of a flow one module interleaves
)

func tlaTarget() *Target {
	return &Target{
		Name:    TargetTLA,
		Summary: "TLA+: a module and TLC config per machine and flow, and per object with rules (bounded model checking; off unless enabled)",
		Off:     true, DefaultOutput: "gen/tla", Dir: true, Exts: []string{".tla", ".cfg"},
		Settings: []Setting{
			{Key: "int_min", Doc: "the smallest integer a check tries (-1000 to 1000)", def: fixed("-2"), check: checkInt(-tlaIntLimit, tlaIntLimit)},
			{Key: "int_max", Doc: "the largest integer a check tries (-1000 to 1000, at most 64 above int_min)", def: fixed("3"), check: checkInt(-tlaIntLimit, tlaIntLimit)},
			{Key: "string_values", Doc: "how many symbolic strings a check tries, beside the literals the expressions use (1 to 8)", def: fixed("2"), check: checkInt(1, tlaMaxStrs)},
			{Key: "list_max", Doc: "the longest list a check tries (0 to 4)", def: fixed("2"), check: checkInt(0, tlaMaxList)},
			{Key: "decimal_scale", Doc: "decimals and doubles as integers in units of 10^-N (0 to 6), or off: expressions on them are then unknown booleans", def: fixed(tlaScaleOff), check: checkScale},
			{Key: "time_ticks", Doc: "timestamps and durations as integer ticks of the unit since 2000-01-01T00:00:00Z (UTC), or off: expressions on them are then unknown booleans", Values: []string{"off", "day", "hour", "minute", "second"}, def: fixed("off")},
			{Key: "flows", Doc: "a module per flow", Values: []string{"false", "true"}, def: fixed("true")},
			{Key: "witnesses", Doc: "a .witness.cfg per module: one invariant per state (and flow end, and rule) that a check should violate, showing it reachable (satisfiable)", Values: []string{"false", "true"}, def: fixed("true")},
			{Key: "liveness", Doc: "AlwaysTerminates: under weak fairness every run of a machine with terminal states reaches one (any cycle violates it)", Values: []string{"false", "true"}, def: fixed("true")},
			{Key: "runs", Doc: "how many runs of each flow its module interleaves (1 to 3); instances marked shared are one aggregate across them", def: fixed("1"), check: checkInt(1, tlaMaxRuns)},
		},
		relate:   tlaRelate,
		generate: genTLA,
	}
}

func checkInt(lo, hi int) func(string) error {
	return func(v string) error {
		n, err := strconv.Atoi(v)
		if err != nil || n < lo || n > hi {
			return fmt.Errorf("give a whole number from %d to %d", lo, hi)
		}
		return nil
	}
}

func checkScale(v string) error {
	if v == tlaScaleOff {
		return nil
	}
	if checkInt(0, tlaMaxScale)(v) != nil {
		return fmt.Errorf("give off or a whole number from 0 to %d", tlaMaxScale)
	}
	return nil
}

func tlaRelate(get func(string) string) (string, string) {
	lo, err1 := strconv.Atoi(get("int_min"))
	hi, err2 := strconv.Atoi(get("int_max"))
	switch {
	case err1 != nil || err2 != nil:
		return "", ""
	case lo > hi:
		return "int_min", fmt.Sprintf("is %d, above int_max (%d)", lo, hi)
	case hi-lo > tlaIntSpan:
		return "int_max", fmt.Sprintf("is %d, more than %d above int_min (%d): every integer between is tried", hi, tlaIntSpan, lo)
	}
	return "", ""
}

// tlaBounds are a run's settings.
type tlaBounds struct {
	intMin, intMax, strs, listMax, scale int // scale -1: off
	// dec is the module scale: scale, or a larger declared decimal scale
	// (decimalScale); -1 when decimals are not modelled at all.
	dec                        int
	flows, witnesses, liveness bool
	runs                       int   // runs of a flow one module interleaves
	ticks                      int64 // seconds per time tick (time_ticks); 0: off
}

func boundsOf(cfg *Config) tlaBounds {
	atoi := func(k string, def int) int {
		if n, err := strconv.Atoi(cfg.Get(k)); err == nil {
			return n
		}
		return def
	}
	b := tlaBounds{intMin: atoi("int_min", -2), intMax: atoi("int_max", 3), strs: atoi("string_values", 2),
		listMax: atoi("list_max", 2), scale: atoi("decimal_scale", -1), runs: atoi("runs", 1),
		flows: cfg.Get("flows") != "false", witnesses: cfg.Get("witnesses") != "false", liveness: cfg.Get("liveness") != "false"}
	if cfg.Get("decimal_scale") == tlaScaleOff {
		b.scale = -1
	}
	b.ticks = tlaTickUnits[cfg.Get("time_ticks")]
	return b
}

// describe is the header's statement of the bounds.
func (b tlaBounds) describe(effects, havoc bool) []string {
	change := "Transitions change only the state; fields keep their first value."
	switch {
	case havoc:
		change = "Transitions change the state and the fields their effects set; a field another machine of the object sets may change at any step; other fields keep their first value."
	case effects:
		change = "Transitions change the state and the fields their effects set; other fields keep their first value."
	}
	dec := "decimals and doubles are not modelled"
	switch {
	case b.dec >= 0 && b.scale < 0:
		dec = fmt.Sprintf("decimals with a declared scale are integers in units of 10^-%d (%s to %s), exactly; other decimals and doubles are not modelled",
			b.dec, scaledText(int64(b.intMin), b.dec), scaledText(int64(b.intMax), b.dec))
	case b.dec > b.scale:
		dec = fmt.Sprintf("decimals and doubles are integers in units of 10^-%d (%s to %s); a decimal with a declared scale exactly, any other explored only on that grid: a finer value (%s) is never tried",
			b.dec, scaledText(int64(b.intMin), b.dec), scaledText(int64(b.intMax), b.dec), finer(b.dec))
	case b.dec >= 0:
		dec = fmt.Sprintf("decimals and doubles are integers in units of 10^-%d (%s to %s), explored only on that grid: a finer value (%s) is never tried",
			b.dec, scaledText(int64(b.intMin), b.dec), scaledText(int64(b.intMax), b.dec), finer(b.dec))
	}
	if b.ticks > 0 {
		dec += fmt.Sprintf("; timestamps and durations are integer ticks of %d s from 2000-01-01T00:00:00Z (UTC), explored only on that grid", b.ticks)
	}
	return []string{
		fmt.Sprintf("Bounded check, not a proof: integers %d..%d and the literals the expressions use (with +-1), strings", b.intMin, b.intMax),
		fmt.Sprintf("from %d symbolic values and every string the module compares with (literals, enum and state values),", b.strs),
		fmt.Sprintf("lists of at most %d items; %s. The .cfg sets these bounds.", b.listMax, dec),
		"Unknown booleans (u_1, ...) stand for what is not translated: any value. A property that holds is",
		"trustworthy only in a module with no unknowns; witnesses and liveness in one with unknowns are optimistic.",
		change,
	}
}

// finer is a decimal one step finer than the scale: 0.005 at 2.
func finer(scale int) string {
	return "0." + strings.Repeat("0", scale) + "5"
}

// extraPrelude writes the prelude operators only some modules use: the
// rounding operators and the civil-date ones.
func (m *tlaModule) extraPrelude(e *emitter, src *Source) {
	var ls []string
	if m.usesRound {
		ls = append(ls, tlaRoundPrelude...)
	}
	if m.usesCivil {
		ls = append(ls, tlaCivilPrelude...)
	}
	for _, l := range ls {
		e.line(src, "", l)
	}
}

// tlaRoundPrelude are the rounding operators of decimals.round and
// decimals.divide: a / b (b /= 0) rounded half away from zero, and half to
// even (internal/decimal.RoundDiv in TLA+).
var tlaRoundPrelude = []string{
	"RoundHalfUp(a, b) == IF 2 * Abs(TMod(a, b)) >= Abs(b) THEN TDiv(a, b) + (IF (a < 0) = (b < 0) THEN 1 ELSE -1) ELSE TDiv(a, b)",
	"RoundHalfEven(a, b) == IF 2 * Abs(TMod(a, b)) > Abs(b) \\/ (2 * Abs(TMod(a, b)) = Abs(b) /\\ TMod(TDiv(a, b), 2) /= 0) THEN TDiv(a, b) + (IF (a < 0) = (b < 0) THEN 1 ELSE -1) ELSE TDiv(a, b)",
}

// tlaLine is one line of a module, with its source.
type tlaLine struct {
	src  *Source
	text string
}

// tlaModule is one module being written: its names, the record types it
// models and which of their fields it reads, and its Strings pool.
type tlaModule struct {
	g     *generator
	b     tlaBounds
	scale int
	// magnitudes are the exact decimal expressions whose values are
	// checked against TLC's integers (checkMagnitude); usesRound adds the
	// rounding operators to the prelude.
	magnitudes []tlaMag
	usesRound  bool
	usesCivil  bool // the getters' civil-date operators (tla_time.go)
	// narrowConsts is each narrowed class's constant count (the fallback's
	// estimate).
	narrowConsts map[string]int
	names        *tlaNames
	strs         []string
	used         map[*model.Object][]string // the fields read, in first-read order
	recs         map[*model.Object]map[string]string
	recSets      map[*model.Object]*tlaNames
	doms         map[*model.Object]string
	domOrd       []*model.Object
	unknown      func() string
	unknowns     int // how many unknowns the module has named
	// unused are the named unknowns no text of the module holds (an
	// expression or a delivery past the cap, replaced by fewer).
	unused    int
	body      []tlaLine
	vals      *tlaValues   // enum values: those TLA+ strings cannot hold made writable, and distinct
	nums      []int64      // numeric literals of its expressions (in their units), at most tlaMaxNums
	dropped   []int64      // literals past tlaMaxNums, not added
	enumNums  []int64      // integer and decimal enum values, in every unit they meet (no cap)
	outRange  []string     // values past TLC's integers: the module is not written
	asserts   []string     // ASSUMEs the field sets being defined need (domains)
	witnesses map[int]bool // body lines that are a witness's comment: marked optimistic when it has unknowns
	// Effects (tla_effects.go): the field sets effects that are not exact
	// take any value of, the fields exact ones compute (TypeOK checks
	// them by type), each object's record of types, how many effects take
	// any value, and whether some effect can leave the bounds.
	fieldSets  map[*model.Object]map[string]string
	typed      map[*model.Object]map[string]bool
	typeDoms   map[*model.Object]string
	inexact    int
	bounded    bool
	hasEffects bool
	havoc      bool // fields another machine's effects set change at any step
	// holds are body lines that comment a check that should hold: marked
	// optimistic when exploration stops at the bounds.
	holds map[int]bool
	// citeAt marks the body lines that are source comments, and subject
	// the module's own element's sources (its header): dropped first when
	// the module would pass the size cap.
	citeAt  map[int]bool
	subject []model.Source
	// header are lines the module's header adds after the bounds (a
	// flow's runs).
	header []string
	// presence are the optional fields of each object whose record has
	// a presence flag (tla_effects.go, presField).
	presence map[*model.Object]map[string]bool
	// readHook, while a rules module translates, sees every field read
	// (tla_rules.go's atoms).
	readHook func(o *model.Object, name string)
	// A rules module's groups and narrowing (tla_rules.go): the fields its
	// records keep (nil: every field used), each narrowed field's set, the
	// narrowed sets' definitions, each kept field's set as written, and
	// lines written after the domains.
	keep      map[*model.Object]map[string]bool
	intsOf    map[tlaPair]string
	splits    []TLASplit // the rules worth splitting (tla_split.go)
	narrowDef []string
	fieldText map[*model.Object]map[string]string
	postDoms  func() []tlaLine
}

// held is how many unknowns the module's text holds: what its trust
// counts.
func (m *tlaModule) held() int { return m.unknowns - m.unused }

// tlaPreludeParams are the bound names the prelude uses: model names do
// not take them.
var tlaPreludeParams = strings.Fields(`a b n i s x S lo hi Initial Max2 Min2`)

func (g *generator) newTLAModule(b tlaBounds) *tlaModule {
	b.dec = decimalScale(g.p, b.scale)
	m := &tlaModule{g: g, b: b, scale: b.dec, names: newTLANames(false, append(slices.Clone(tlaFixed), tlaPreludeParams...)...),
		used: map[*model.Object][]string{}, recs: map[*model.Object]map[string]string{}, recSets: map[*model.Object]*tlaNames{},
		doms: map[*model.Object]string{}, vals: newTLAValues(),
		fieldSets: map[*model.Object]map[string]string{}, typed: map[*model.Object]map[string]bool{}, typeDoms: map[*model.Object]string{},
		presence: map[*model.Object]map[string]bool{}}
	m.unknown = func() string {
		m.unknowns++
		return m.names.take(tlaUnknownAt + "_" + strconv.Itoa(m.unknowns))
	}
	return m
}

func (m *tlaModule) line(src *Source, text string) { m.body = append(m.body, tlaLine{src, text}) }

// cite writes an element's sources as comment lines (docs/generation.md,
// Sources), marked so a module over the cap can drop them.
func (m *tlaModule) cite(src *Source, srcs []model.Source) {
	for _, l := range tlaSourceLines(srcs) {
		if m.citeAt == nil {
			m.citeAt = map[int]bool{}
		}
		m.citeAt[len(m.body)] = true
		m.line(src, l)
	}
}

// render writes the module: the header, the prelude with the bounds, the
// record domains, the body and the end.
func (m *tlaModule) render(name string, src *Source) rendered {
	e := newEmitter()
	proj := m.g.src.project
	e.line(proj, "", "\\* "+tlaComment(header(m.g.p, TargetTLA)))
	for _, l := range m.b.describe(m.hasEffects, m.havoc) {
		e.line(proj, "", "\\* "+l)
	}
	doms := m.domains() // first: they record the literals' and fields' findings
	for _, l := range m.notes() {
		e.line(src, "", "\\* "+l)
	}
	e.line(src, "", "---- MODULE "+name+" ----")
	for _, l := range tlaSourceLines(m.subject) {
		e.line(src, citePtr, l)
	}
	e.line(src, "", "\\* @df "+tlaComment(src.Label))
	e.line(src, "", "EXTENDS Integers, Sequences, FiniteSets, TLC")
	e.line(src, "", "")
	e.line(src, "", "CONSTANTS IntMin, IntMax, Strings, ListMax")
	e.line(src, "", "")
	// The symbolic strings, fresh from the one pool, so none equals a
	// model value (s1~2 when the model has s1); then every string value
	// the module can compare a string with: its expressions' literals,
	// its enum values and its state values.
	var strs []string
	for i := 1; i <= m.b.strs; i++ {
		strs = append(strs, m.vals.fresh("s"+strconv.Itoa(i)))
	}
	for _, s := range m.vals.order {
		if !slices.Contains(strs, s) {
			strs = append(strs, s)
		}
	}
	scale := 1
	if m.scale > 0 {
		scale = int(math.Pow10(m.scale))
	}
	for _, l := range []string{
		"Default_IntMin == " + strconv.Itoa(m.b.intMin),
		"Default_IntMax == " + strconv.Itoa(m.b.intMax),
		"Default_Strings == {" + strings.Join(strs, ", ") + "}",
		"Default_ListMax == " + strconv.Itoa(m.b.listMax),
		"",
		"Lits == {" + joinInts(m.lits()) + "}",
		"Ints == (IntMin..IntMax) \\cup Lits",
		"ASSUME IntMin <= IntMax",
		"Within(lo, hi) == {n \\in Ints : lo <= n /\\ n <= hi}",
		"AtLeast(lo) == {n \\in Ints : lo <= n}",
		"AtMost(hi) == {n \\in Ints : n <= hi}",
		`Opaque == {"?"}`,
		"Scale == " + strconv.Itoa(scale),
		"Max2(a, b) == IF a > b THEN a ELSE b",
		"Min2(a, b) == IF a < b THEN a ELSE b",
		"Seqs(S) == UNION {[1..n -> S] : n \\in 0..ListMax}",
		"SeqsIn(S, lo, hi) == UNION {[1..n -> S] : n \\in Max2(0, lo)..Min2(ListMax, hi)}",
		"Range(s) == {s[i] : i \\in DOMAIN s}",
		"InSeq(x, s) == \\E i \\in DOMAIN s : s[i] = x",
		"RECURSIVE SumSeq(_)",
		"SumSeq(s) == IF s = << >> THEN 0 ELSE Head(s) + SumSeq(Tail(s))",
		"Abs(n) == IF n < 0 THEN -n ELSE n",
		"TDiv(a, b) == IF (a < 0) = (b < 0) THEN Abs(a) \\div Abs(b) ELSE -(Abs(a) \\div Abs(b))",
		"TMod(a, b) == a - b * TDiv(a, b)",
	} {
		e.line(src, "", l)
	}
	m.extraPrelude(e, src)
	if len(m.narrowDef) > 0 {
		for _, l := range tlaNarrowPrelude {
			e.line(src, "", l)
		}
		for _, l := range m.narrowDef {
			e.line(src, "", l)
		}
	}
	if len(doms) > 0 {
		e.line(src, "", "")
		for _, l := range doms {
			e.line(l.src, "", l.text)
		}
	}
	if m.postDoms != nil {
		for _, l := range m.postDoms() {
			e.line(l.src, "", l.text)
		}
	}
	for i, l := range m.body {
		text := l.text
		switch {
		case m.witnesses[i] && m.held() > 0:
			text += " (optimistic: this module has unknowns)"
		case m.witnesses[i] && m.inexact > 0:
			text += " (optimistic: effects here take any value)"
		}
		if (m.holds[i] || m.witnesses[i]) && m.bounded {
			text += " (trustworthy only if InBounds holds)"
		}
		e.line(l.src, citeOf(m.citeAt[i]), text)
	}
	e.line(src, "", "")
	e.line(src, "", "====")
	if len(m.dropped) > 0 {
		m.g.find(CodeTLALiterals, contract.SeverityWarning, src, fmt.Sprintf(
			"%s's expressions have more than %d numeric literals: %s are not added to Ints, so a comparison with them may be explored on one side only",
			tlaComment(src.Label), tlaMaxNums, joinInts(m.dropped)))
	}
	return e.done()
}

// info is what gen check needs of the module: its element, trust and
// checks.
func (tm tlaMod) info(name, base string, src *Source, witnesses bool) *TLAModule {
	info := tm.trust
	info.Module, info.Source, info.Notes = name, src, tm.notes
	info.Splits = tm.splits
	info.Checks = tlaChecks(tm.checks, base+".cfg", false)
	if witnesses && len(tm.wit) > 0 {
		info.Checks = append(info.Checks, tlaChecks(tm.wit, base+".witness.cfg", true)...)
		info.Derived = tm.derived
	}
	return &info
}

// tlaChecks are the checks among a .cfg's lines.
func tlaChecks(lines []tlaLine, cfg string, witness bool) []TLACheck {
	var out []TLACheck
	for _, l := range lines {
		kind, name, _ := strings.Cut(l.text, " ")
		switch kind {
		case "INVARIANT":
			out = append(out, TLACheck{Name: name, Kind: "invariant", Witness: witness, Config: cfg, Source: l.src})
		case "PROPERTY":
			out = append(out, TLACheck{Name: name, Kind: "property", Witness: witness, Config: cfg, Source: l.src})
		}
	}
	return out
}

// trust is what the module's results can be trusted for, as data.
func (m *tlaModule) trust() TLAModule {
	return TLAModule{Unknowns: m.held(), Inexact: m.inexact, Bounded: m.bounded}
}

// notes are what the module's header (and its .cfgs') say of it beyond
// the bounds: its unknowns, and the literals it left out of Ints.
func (m *tlaModule) notes() []string {
	out := slices.Clone(m.header)
	if m.held() > 0 {
		out = append(out, "This module has unknowns: what holds here may not hold for the model, and its witnesses are optimistic.")
	} else if m.inexact > 0 {
		out = append(out, "Effects here that are not exactly TLA+ take any value of their field's domain: what holds here may not hold for the model, and its witnesses are optimistic.")
	}
	if m.bounded {
		out = append(out, "Effects here compute values that may leave the bounds: TLC explores only states within them (CONSTRAINT InBounds). Every check here, a witness too, is trustworthy only if INVARIANT InBounds holds (no reachable state left the bounds); otherwise it is optimistic.")
	}
	if len(m.dropped) > 0 {
		out = append(out, fmt.Sprintf("Numeric literals past the %d the bounds take, not in Ints (comparisons with them may be explored on one side only): %s",
			tlaMaxNums, tlaComment(joinInts(m.dropped))))
	}
	return out
}

func joinInts(vs []int64) string {
	var out []string
	for _, v := range vs {
		out = append(out, intLit(v))
	}
	return strings.Join(out, ", ")
}

// witness is a witness's comment line: marked optimistic when the module
// has unknowns.
// holdWitness is the comment line of a check that should hold, marked
// optimistic as a witness is (unknowns) and when exploration stops at the
// bounds.
func (m *tlaModule) holdWitness(src *Source, text string) {
	if m.holds == nil {
		m.holds = map[int]bool{}
	}
	m.holds[len(m.body)] = true
	m.witness(src, text)
}

func (m *tlaModule) witness(src *Source, text string) {
	if m.witnesses == nil {
		m.witnesses = map[int]bool{}
	}
	m.witnesses[len(m.body)] = true
	m.body = append(m.body, tlaLine{src, text})
}

// tlaCfg writes a TLC model configuration: the bounds, the specification
// and what to check.
func (g *generator) tlaCfg(b tlaBounds, src *Source, checks []tlaLine, notes []string, effects, havoc bool) rendered {
	e := newEmitter()
	proj := g.src.project
	e.line(proj, "", "\\* "+tlaComment(header(g.p, TargetTLA)))
	b.dec = decimalScale(g.p, b.scale)
	for _, l := range b.describe(effects, havoc) {
		e.line(proj, "", "\\* "+l)
	}
	for _, l := range notes {
		e.line(src, "", "\\* "+l)
	}
	e.line(src, "", "CONSTANTS")
	for _, k := range []string{"IntMin", "IntMax", "Strings", "ListMax"} {
		e.line(src, "", "  "+k+" <- Default_"+k)
	}
	e.line(src, "", "SPECIFICATION Spec")
	for _, c := range checks {
		e.line(c.src, "", c.text)
	}
	e.line(src, "", "CHECK_DEADLOCK FALSE")
	return e.done()
}

// tlaInfo is what every tla module shares, built once per generation.
type tlaInfo struct {
	ck          *expr.Checker
	byName      map[string]*model.Object // Context.Object
	enumStrings map[string]bool          // every enum value in the project: never a literal past the cap
}

func (g *generator) tla() *tlaInfo {
	if g.tlaInfo != nil {
		return g.tlaInfo
	}
	ti := &tlaInfo{byName: map[string]*model.Object{}, enumStrings: map[string]bool{}}
	for _, c := range g.p.Contexts {
		for _, o := range c.Objects {
			ti.byName[c.Name+"."+o.Name] = o
			for _, f := range o.Fields {
				for _, e := range f.Enum {
					ti.enumStrings[e] = true
				}
			}
		}
	}
	// The imported objects this project embeds, by Import:Context.Object
	// (their expression type's name): read like a local object's.
	for _, o := range g.imported {
		ti.byName[g.r.ExprName(o)] = o
		for _, f := range o.Fields {
			for _, e := range f.Enum {
				ti.enumStrings[e] = true
			}
		}
	}
	if ck, err := expr.NewChecker(model.ExprObjects(g.p, g.r)); err == nil {
		ti.ck = ck
	}
	g.tlaInfo = ti
	g.recursive = recursiveObjects(g.p, g.r, g.imported)
	return ti
}

func (g *generator) checker() *expr.Checker { return g.tla().ck }

// recursiveObjects are the objects that embed themselves, directly or
// through others (as a field or list items; a ref is an identity): their
// values have no finite domain, so they are not modelled.
func recursiveObjects(p *model.Project, r *model.Resolution, imported []*model.Object) map[*model.Object]bool {
	edges := map[*model.Object][]*model.Object{}
	all := slices.Clone(imported)
	for _, c := range p.Contexts {
		all = append(all, c.Objects...)
	}
	for _, o := range all {
		{
			for _, f := range o.Fields {
				ft, err := model.ParseType(f.Type)
				if err != nil || ft.Ref || ft.Primitive != "" {
					continue
				}
				if t := r.Object(o, ft.Target()); t != nil {
					edges[o] = append(edges[o], t)
				}
			}
		}
	}
	out := map[*model.Object]bool{}
	for _, o := range all {
		{
			seen := map[*model.Object]bool{}
			stack := slices.Clone(edges[o])
			for len(stack) > 0 {
				x := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if x == o {
					out[o] = true
					break
				}
				if !seen[x] {
					seen[x] = true
					stack = append(stack, edges[x]...)
				}
			}
		}
	}
	return out
}

// tlaMod is one module with its .cfg checks and witnesses.
type tlaMod struct {
	mod         rendered
	checks, wit []tlaLine
	notes       []string // the module's header notes, repeated in its .cfgs
	effects     bool     // some transition's effects set fields
	havoc       bool     // another machine's effects set fields of the record
	skip        string   // why the module is not written (said as a finding)
	skipCode    string   // its code (default gen.tla_state_collision)
	trust       TLAModule
	derived     []TLADerived // checks gen check derives from others (a rules module's Satisfiable_All)
	splits      []TLASplit   // the rules worth splitting (tla_split.go)
}

// skipFinding is the code and severity of a refused module's finding:
// gen.tla_state_collision by default (an error); gen.tla_too_large is a
// warning, as a module over the size cap is.
func (tm tlaMod) skipFinding() (string, contract.Severity) {
	switch tm.skipCode {
	case "":
		return CodeTLAStateCollision, contract.SeverityError
	case CodeTLATooLarge:
		return CodeTLATooLarge, contract.SeverityWarning
	}
	return tm.skipCode, contract.SeverityError
}

// genTLA writes a module per machine, per flow (with flows: true) and per
// object with expression rules, each with its .cfg (and .witness.cfg).
func genTLA(g *generator, cfg *Config) []*File {
	b := boundsOf(cfg)
	b.dec = decimalScale(g.p, b.scale)
	g.tla()
	files := newTLANames(true, "Integers", "Naturals", "Sequences", "FiniteSets", "TLC", "Reals", "Bags", "TLCExt",
		"Json", "Randomization", "Functions", "Toolbox", "RealTime")
	var out []*File
	emit := func(name string, src *Source, tm tlaMod) {
		base := cfg.Output + "/" + name
		if tm.skip != "" {
			code, sev := tm.skipFinding()
			g.find(code, sev, src, tm.skip)
			g.tlaRefused = append(g.tlaRefused, TLARefusal{Module: name, Source: src, Code: code, Message: tm.skip})
			return
		}
		limit := tlaMaxModule
		if g.tlaCap > 0 {
			limit = g.tlaCap
		}
		tm.mod = g.fitCites(src, tm.mod, limit)
		if n := len(tm.mod.data); n > limit {
			msg := fmt.Sprintf("the tla module of %s would be %d bytes, over the %d MiB cap, so it is not written", tlaComment(src.Label), n, tlaMaxModule>>20)
			g.find(CodeTLATooLarge, contract.SeverityWarning, src, msg)
			g.tlaRefused = append(g.tlaRefused, TLARefusal{Module: name, Source: src, Code: CodeTLATooLarge, Message: msg})
			return
		}
		info := tm.info(name, base, src, b.witnesses)
		withInfo := func(f *File) *File { f.TLA = info; return f }
		out = append(out, withInfo(g.file(base+".tla", TargetTLA, tm.mod)),
			withInfo(g.file(base+".cfg", TargetTLA, g.tlaCfg(b, src, tm.checks, tm.notes, tm.effects, tm.havoc))))
		if b.witnesses && len(tm.wit) > 0 {
			out = append(out, withInfo(g.file(base+".witness.cfg", TargetTLA, g.tlaCfg(b, src, tm.wit, tm.notes, tm.effects, tm.havoc))))
		}
	}
	for _, c := range g.p.Contexts {
		for _, o := range c.Objects {
			for _, mc := range o.Machines {
				name := files.take(c.Name + "_" + o.Name + "_" + mc.Name)
				emit(name, g.src.machine(c, o, mc), g.tlaMachine(b, c, o, mc, name))
			}
		}
	}
	if b.flows {
		for _, c := range g.p.Contexts {
			for _, f := range c.Flows {
				name := files.take(c.Name + "_" + f.Name)
				emit(name, g.src.flow(c, f), g.tlaFlow(b, c, f, name))
			}
		}
	}
	for _, c := range g.p.Contexts {
		for _, o := range c.Objects {
			if !slices.ContainsFunc(o.Rules, func(r *model.Rule) bool { return strings.TrimSpace(r.Expression) != "" }) {
				continue
			}
			name := files.take(c.Name + "_" + o.Name + "_rules")
			emit(name, g.src.object(c, o), g.tlaRules(b, c, o, name))
		}
	}
	return out
}

// report records a translation's findings: one per cause of its
// unknowns (an optional field, rounding, anything else).
func (g *generator) report(src *Source, what string, res tlaResult, scale int) {
	var other []string
	for _, r := range res.reasons {
		switch r {
		case whyOptional:
			g.find(CodeTLAOptional, contract.SeverityWarning, src, fmt.Sprintf(
				"%s reads a field that is not required (or asks has() of one): a value may leave it out, and reading it then is an error, so the tla target checks that part as an unknown boolean", what))
		case whyPresence:
			g.find(CodeTLAOptional, contract.SeverityWarning, src, fmt.Sprintf(
				"%s reads a field that is not required, which an effect sets: the tla target reads it exactly once an effect (or the instance's with:) has set it, and before that checks that part as an unknown boolean", what))
		case whyTicks:
			g.find(CodeTLACoarseTicks, contract.SeverityWarning, src, fmt.Sprintf(
				"%s meets a timestamp or duration literal that is not a whole number of ticks of time_ticks: the tla target checks that part as an unknown boolean; a finer unit translates it", what))
		case whyRounding:
			g.find(CodeTLARounding, contract.SeverityWarning, src, fmt.Sprintf(
				"%s computes with decimals where CEL's binary doubles may round, or meets a literal or a decimal enum value finer than 10^-%d: the tla target checks that part as an unknown boolean", what, scale))
		default:
			other = append(other, r)
		}
	}
	if len(other) > 0 {
		g.find(CodeTLAUntranslated, contract.SeverityWarning, src,
			fmt.Sprintf("%s is not all TLA+ (%s): the tla target checks it as an unknown boolean, true or false at will", what, strings.Join(other, "; ")))
	}
}

// quant is "\E x \in S, u_1 \in BOOLEAN : body" over the bound names
// given, or body alone.
func quant(binds []string, body string) string {
	if len(binds) == 0 {
		return body
	}
	return "(\\E " + strings.Join(binds, ", ") + " : " + body + ")"
}

func unknownBinds(us []string) []string {
	var out []string
	for _, u := range us {
		out = append(out, u+" \\in BOOLEAN")
	}
	return out
}

func tlaTuple(vs []string) string {
	if len(vs) == 1 {
		return vs[0]
	}
	return "<<" + strings.Join(vs, ", ") + ">>"
}

// unchanged is UNCHANGED over vs, or "" when there are none.
func unchanged(vs []string) string {
	if len(vs) == 0 {
		return ""
	}
	return "UNCHANGED " + tlaTuple(vs)
}

// drop leaves out the empty parts (and TRUE) of a conjunction.
func drop(parts ...string) []string {
	var out []string
	for _, p := range parts {
		if p != "" && p != "TRUE" {
			out = append(out, p)
		}
	}
	return out
}

// conj is the parenthesised conjunction of the parts that are not empty
// (TRUE for none).
func conj(parts ...string) string {
	ps := drop(parts...)
	switch len(ps) {
	case 0:
		return "TRUE"
	case 1:
		return paren(ps[0])
	}
	return "(" + strings.Join(ps, " /\\ ") + ")"
}

// tlaRules writes an object's rules module: each rule with an expression
// as an operator over a record of the object's fields (and its unknowns),
// and a specification whose states are every such record within the
// bounds, so a witness shows each rule, and all together, satisfiable.
func (g *generator) tlaRules(b tlaBounds, c *model.Context, o *model.Object, name string) tlaMod {
	m := g.newTLAModule(b)
	osrc := g.src.object(c, o)
	rm := &rulesModule{g: g, m: m, b: b, c: c, o: o, osrc: osrc, self: m.names.take("self"), param: m.names.take("o")}
	env := tlaEnv{self: o, selfVar: rm.param, selfText: rm.param, atoms: !g.rules.plain}
	for _, r := range o.Rules {
		if strings.TrimSpace(r.Expression) == "" {
			continue
		}
		rsrc := g.src.rule(c, o, r)
		res := m.translate(model.RuleVars(g.r, c, o), r.Expression, env)
		g.report(rsrc, "rule "+r.ID, res, b.scale)
		rm.ops = append(rm.ops, ruleOp{r: r, name: m.names.take(strings.ReplaceAll(r.ID, "-", "")), unknowns: res.unknowns, text: res.text, atoms: res.atoms})
	}
	rm.plan()
	rm.head()
	rm.rules()
	m.subject = o.Sources
	mod := m.render(name, osrc)
	if why := m.rangeProblem(osrc); why != "" {
		return tlaMod{skip: why, skipCode: CodeTLAOutOfRange}
	}
	return tlaMod{mod: mod, checks: []tlaLine{{osrc, "INVARIANT TypeOK"}}, wit: rm.wit, notes: m.notes(), trust: m.trust(), derived: rm.derived, splits: m.splits}
}

// citePtr marks a rendered source comment line (its pointer, cleared by
// plainCites before a module is written), so withoutCites can drop them.
const citePtr = "\x00cite"

func citeOf(cite bool) string {
	if cite {
		return citePtr
	}
	return ""
}

// fitCites is a module as written: without its source comment lines when
// only they take it past the cap (gen.tla_sources_dropped), and with their
// marks cleared.
func (g *generator) fitCites(src *Source, mod rendered, limit int) rendered {
	if n := len(mod.data); n > limit {
		if stripped := withoutCites(mod); len(stripped.data) < n && len(stripped.data) <= limit {
			g.find(CodeTLASourcesDropped, contract.SeverityWarning, src, fmt.Sprintf(
				"the tla module of %s would be %d bytes with its source comments, over the %d MiB cap, so it is written without them", tlaComment(src.Label), n, tlaMaxModule>>20))
			mod = stripped
		}
	}
	return plainCites(mod)
}

// withoutCites is a rendered module without its source comment lines.
func withoutCites(r rendered) rendered {
	e := newEmitter()
	lines := strings.SplitAfter(string(r.data), "\n")
	for i, src := range r.lines {
		if r.pointers[i] == citePtr {
			continue
		}
		e.line(src, r.pointers[i], strings.TrimSuffix(lines[i], "\n"))
	}
	out := e.done()
	out.at = r.at
	return out
}

// plainCites clears the marks of source comment lines.
func plainCites(r rendered) rendered {
	for i, p := range r.pointers {
		if p == citePtr {
			r.pointers[i] = ""
		}
	}
	return r
}
