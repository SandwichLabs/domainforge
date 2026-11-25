package gen

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"cel.dev/cel-go/common/types"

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

// number records a numeric literal of an expression: Ints holds it and
// its neighbours, so a comparison with it is explored on both sides.
func (m *tlaModule) number(n int64) {
	if !m.inRange(n, "the literal") {
		return
	}
	if slices.Contains(m.nums, n) {
		return
	}
	if len(m.nums) >= tlaMaxNums {
		if !slices.Contains(m.dropped, n) {
			m.dropped = append(m.dropped, n)
		}
		return
	}
	m.nums = append(m.nums, n)
}

// lits are the values the literals add to Ints, sorted.
func (m *tlaModule) lits() []int64 {
	var out []int64
	add := func(v int64) {
		if (v < int64(m.b.intMin) || v > int64(m.b.intMax)) && tlcRange(v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	for _, n := range m.nums {
		add(n - 1)
		add(n)
		add(n + 1)
	}
	for _, n := range m.enumNums {
		add(n)
	}
	slices.Sort(out)
	return out
}

// tlcMax is the largest integer TLC computes with.
const tlcMax = 1<<31 - 1

func tlcRange(v int64) bool { return v >= -tlcMax && v <= tlcMax }

// inRange records a value past TLC's integers (the module is then not
// written) and reports whether v is within them.
func (m *tlaModule) inRange(v int64, what string) bool {
	if tlcRange(v) {
		return true
	}
	if t := fmt.Sprintf("%s %d", what, v); len(m.outRange) < 4 && !slices.Contains(m.outRange, t) {
		m.outRange = append(m.outRange, t)
	}
	return false
}

// rangeProblem says why the module is not written: a value TLC cannot
// hold. "" when there is none.
func (m *tlaModule) rangeProblem(src *Source) string {
	m.magnitudeProblems()
	if len(m.outRange) == 0 {
		return ""
	}
	return fmt.Sprintf("the tla module of %s needs %s, past TLC's integers (-%d to %d), so it is not written; lower the value or decimal_scale",
		tlaComment(src.Label), strings.Join(m.outRange, ", "), tlcMax, tlcMax)
}

// enumPass puts every enum value of the fields the module models into its
// pools before anything is computed from them (Ints, Strings, the
// empty-domain checks): integer values as integers and at the scale,
// decimal values at the scale and, when whole, as integers, strings
// through the one pool.
func (m *tlaModule) enumPass() {
	seen := map[*model.Object]bool{}
	var walk func(o *model.Object)
	walk = func(o *model.Object) {
		if seen[o] {
			return
		}
		seen[o] = true
		for _, f := range o.Fields {
			if !slices.Contains(m.used[o], f.Name) {
				continue
			}
			m.enumValues(f)
			if t := m.target(o, f); t != nil && !m.g.recursive[t] {
				walk(t)
			}
		}
	}
	for _, o := range slices.Clone(m.domOrd) {
		walk(o)
	}
}

func (m *tlaModule) enumValues(f *model.Field) {
	ft, err := model.ParseType(f.Type)
	if err != nil || len(f.Enum) == 0 {
		return
	}
	switch {
	case ft.Primitive == "integer" || ft.Primitive == "number" || ft.Primitive == "decimal":
		for _, e := range f.Enum {
			if r, ok := new(big.Rat).SetString(strings.TrimSpace(e)); ok {
				m.enumNumber(r)
			}
		}
	case ft.Primitive == "boolean" || ft.Primitive == "date" || ft.Primitive == "datetime" || ft.Primitive == "duration":
	case ft.Ref || ft.Primitive != "":
		for _, e := range f.Enum {
			m.vals.lit(e)
		}
	}
}

// enumNumber adds a numeric enum value to Ints in every unit it can meet:
// as an integer and at the scale, where it is whole.
func (m *tlaModule) enumNumber(r *big.Rat) {
	for _, sc := range []int{0, m.scale} {
		if sc < 0 {
			continue
		}
		x := new(big.Rat).Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(sc)), nil)))
		switch {
		case !x.IsInt():
		case !x.Num().IsInt64():
			m.outRange = append(m.outRange, "the enum value "+x.Num().String())
		case !m.inRange(x.Num().Int64(), "the enum value"):
		case !slices.Contains(m.enumNums, x.Num().Int64()):
			m.enumNums = append(m.enumNums, x.Num().Int64())
		}
	}
}

// offGrid reports whether a decimal field's enum has a value finer than
// the scale: its values cannot all be written, so a read of it is an
// unknown (gen.tla_rounding).
func (m *tlaModule) offGrid(f *model.Field) bool {
	ft, err := model.ParseType(f.Type)
	if err != nil || m.scale < 0 || len(f.Enum) == 0 || (ft.Primitive != "number" && ft.Primitive != "decimal") {
		return false
	}
	unit := new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(m.scale)), nil))
	for _, e := range f.Enum {
		r, ok := new(big.Rat).SetString(strings.TrimSpace(e))
		if !ok || !new(big.Rat).Mul(r, unit).IsInt() {
			return true
		}
	}
	return false
}

// within reports whether Ints has a value in lo..hi (nil: unbounded).
func (m *tlaModule) within(lo, hi *big.Int) bool {
	in := func(v int64) bool {
		x := big.NewInt(v)
		return (lo == nil || x.Cmp(lo) >= 0) && (hi == nil || x.Cmp(hi) <= 0)
	}
	l, h := int64(m.b.intMin), int64(m.b.intMax)
	if lo != nil && lo.IsInt64() && lo.Int64() > l {
		l = lo.Int64()
	}
	if hi != nil && hi.IsInt64() && hi.Int64() < h {
		h = hi.Int64()
	}
	if l <= h && in(l) {
		return true
	}
	return slices.ContainsFunc(m.lits(), in)
}

// scaledText writes n units of 10^-scale as a decimal.
func scaledText(n int64, scale int) string {
	return new(big.Rat).SetFrac(big.NewInt(n), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)).FloatString(scale)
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

// objectOf is the model object of a CEL struct type, or nil.
func (m *tlaModule) objectOf(ty *types.Type) *model.Object {
	if ty == nil || ty.Kind() != types.StructKind {
		return nil
	}
	return m.g.tla().byName[ty.TypeName()]
}

// recField is the record field of o's field name (and records it read).
func (m *tlaModule) recField(o *model.Object, name string) string {
	if m.readHook != nil {
		m.readHook(o, name)
	}
	if !slices.Contains(m.used[o], name) {
		m.used[o] = append(m.used[o], name)
	}
	if m.recs[o] == nil {
		m.recs[o], m.recSets[o] = map[string]string{}, newTLANames(false)
	}
	if r, ok := m.recs[o][name]; ok {
		return r
	}
	r := m.recSets[o].take(name)
	m.recs[o][name] = r
	return r
}

// useAll records every field of o as read (and of the objects it
// embeds): o is compared whole. False for a recursive type.
func (m *tlaModule) useAll(o *model.Object) bool {
	return m.useAllSeen(o, map[*model.Object]bool{})
}

func (m *tlaModule) useAllSeen(o *model.Object, seen map[*model.Object]bool) bool {
	if m.g.recursive[o] {
		return false
	}
	if seen[o] {
		return true
	}
	seen[o] = true
	for _, f := range o.Fields {
		m.recField(o, f.Name)
		if t := m.target(o, f); t != nil && !m.useAllSeen(t, seen) {
			return false
		}
	}
	return true
}

// useElems records the fields of a list's object elements as read.
func (m *tlaModule) useElems(ty *types.Type) {
	for ty != nil && ty.Kind() == types.ListKind && len(ty.Parameters()) == 1 {
		ty = ty.Parameters()[0]
	}
	if o := m.objectOf(ty); o != nil {
		m.useAll(o)
	}
}

// target is the object a field of o embeds (itself or as list items), or
// nil.
func (m *tlaModule) target(o *model.Object, f *model.Field) *model.Object {
	ft, err := model.ParseType(f.Type)
	if err != nil || ft.Ref || ft.Primitive != "" {
		return nil
	}
	return m.g.r.Object(o, ft.Target())
}

func (m *tlaModule) comparableObject(o *model.Object, seen map[*model.Object]bool) string {
	if m.g.recursive[o] {
		return whyRecursive
	}
	if seen[o] {
		return ""
	}
	seen[o] = true
	for _, f := range o.Fields {
		if !required(f) {
			return whyOptional // a value without it is another value
		}
		if m.offGrid(f) {
			return whyRounding
		}
		var et model.ExprType = model.FieldExprType(m.g.r, o, f.Type)
		for et.Kind == model.ExprList && et.Elem != nil {
			et = *et.Elem
		}
		switch et.Kind {
		case model.ExprString, model.ExprInt, model.ExprBool:
		case model.ExprDouble, model.ExprDecimal:
			if m.scale < 0 || m.unmodelledNumber(f) {
				return whyDecimal
			}
		case model.ExprTimestamp, model.ExprDuration:
			if !m.ticksOn() {
				return whyTime
			}
		case model.ExprObject:
			if t := m.target(o, f); t == nil {
				return whyDyn
			} else if why := m.comparableObject(t, seen); why != "" {
				return why
			}
		default:
			return whyDyn
		}
	}
	return ""
}

// dom is the name of o's record domain (defined when the module is
// written, with the fields read by then).
func (m *tlaModule) dom(o *model.Object) string {
	if d, ok := m.doms[o]; ok {
		return d
	}
	c := m.g.r.ContextOf(o)
	name := o.Name
	if c != nil {
		name = c.Name + "_" + o.Name
	}
	if imp := m.g.r.ImportOf(o); imp != nil {
		name = imp.Name + "_" + name
	}
	d := m.names.take("D_" + name)
	m.doms[o] = d
	m.domOrd = append(m.domOrd, o)
	return d
}

// fieldDom is the set a field of o ranges over: its type within the
// bounds and its constraints (enum, min, max, min_length, max_length).
func (m *tlaModule) fieldDom(o *model.Object, f *model.Field) string {
	ft, err := model.ParseType(f.Type)
	if err != nil {
		return "Opaque"
	}
	elem := m.elemDom(o, f, ft)
	if !ft.List {
		return elem
	}
	if f.MinLength != nil || f.MaxLength != nil {
		lo, hi := 0, tlaMaxList
		if f.MinLength != nil {
			lo = *f.MinLength
		}
		if f.MaxLength != nil {
			hi = min(*f.MaxLength, tlaMaxList)
		}
		if lo > min(hi, m.b.listMax) {
			m.empty(o, f, fmt.Sprintf("its min_length %d is above its max_length or list_max (%d)", lo, m.b.listMax))
		}
		m.asserts = append(m.asserts, fmt.Sprintf("ASSUME Max2(0, %d) <= Min2(ListMax, %d)", min(lo, tlaMaxList+1), hi))
		return fmt.Sprintf("SeqsIn(%s, %d, %d)", elem, min(lo, tlaMaxList+1), hi)
	}
	return "Seqs(" + elem + ")"
}

func (m *tlaModule) elemDom(o *model.Object, f *model.Field, ft model.FieldType) string {
	// A field's enum is its domain, in the field's units.
	scaled := func(sc int) func(string) (string, bool) {
		return func(v string) (string, bool) {
			r, ok := new(big.Rat).SetString(strings.TrimSpace(v))
			if !ok {
				return "", false
			}
			x := new(big.Rat).Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(sc)), nil)))
			if !x.IsInt() || !x.Num().IsInt64() || !tlcRange(x.Num().Int64()) {
				return "", false
			}
			return intLit(x.Num().Int64()), true
		}
	}
	switch {
	case ft.Ref:
		if s := m.enumSet(f, func(v string) (string, bool) { return m.vals.lit(v), true }); s != "" {
			return s
		}
		return "Strings"
	case ft.Primitive != "":
		switch ft.Primitive {
		case "integer":
			if s := m.enumSet(f, scaled(0)); s != "" {
				return s
			}
			return m.rangeDom(o, f, 0)
		case "number", "decimal":
			return m.numberDom(o, f, scaled(m.scale))
		case "boolean":
			if s := m.enumSet(f, func(v string) (string, bool) {
				b, err := strconv.ParseBool(strings.TrimSpace(v))
				return map[bool]string{true: "TRUE", false: "FALSE"}[b], err == nil
			}); s != "" {
				return s
			}
			return "BOOLEAN"
		case "date", "datetime", "duration":
			return m.timeDom(o, f, ft)
		}
		if s := m.enumSet(f, func(v string) (string, bool) { return m.vals.lit(v), true }); s != "" {
			return s
		}
		return "Strings"
	}
	t := m.g.r.Object(o, ft.Target())
	if t == nil || m.g.recursive[t] {
		return "Opaque"
	}
	return m.dom(t)
}

// numberDom is a number's or decimal's set: its enum, else Ints in units
// of the scale within its bounds (a declared scale's multiples); Opaque
// when it is not modelled.
func (m *tlaModule) numberDom(o *model.Object, f *model.Field, conv func(string) (string, bool)) string {
	if m.scale < 0 || m.offGrid(f) || m.unmodelledNumber(f) {
		return "Opaque" // never read: a read is an unknown
	}
	if s := m.enumSet(f, conv); s != "" {
		return s
	}
	if sc := declaredScale(f); sc >= 0 && sc < m.scale {
		return m.multiplesOf(o, f, sc)
	}
	return m.rangeDom(o, f, m.scale)
}

// timeDom is a timestamp's or duration's set, in ticks (a date's whole
// days); Opaque with time_ticks off.
func (m *tlaModule) timeDom(o *model.Object, f *model.Field, ft model.FieldType) string {
	if !m.ticksOn() {
		return "Opaque"
	}
	d := m.rangeDom(o, f, 0)
	if ft.Primitive == "date" && m.ticksPerDay() > 1 {
		// A date is a UTC midnight: whole days of ticks.
		d = "{x \\in " + d + " : x % " + strconv.FormatInt(m.ticksPerDay(), 10) + " = 0}"
		m.asserts = append(m.asserts, "ASSUME "+d+" /= {}")
	}
	return d
}

// enumSet is f's enum as a set, or "" when it has none or a value does
// not convert.
func (m *tlaModule) enumSet(f *model.Field, conv func(string) (string, bool)) string {
	if len(f.Enum) == 0 {
		return ""
	}
	var vs []string
	for _, e := range f.Enum {
		v, ok := conv(e)
		if !ok {
			return ""
		}
		if !slices.Contains(vs, v) {
			vs = append(vs, v)
		}
	}
	return "{" + strings.Join(vs, ", ") + "}"
}

// rangeDom is Ints within f's min and max, scaled by 10^scale (from
// the bound's decimal text, exactly: no float arithmetic), with a finding
// when no value is left.
func (m *tlaModule) rangeDom(o *model.Object, f *model.Field, scale int) string {
	return m.rangeDomOr(o, f, scale, false)
}

// rangeDomOr is rangeDom; with more, the caller adds values to the set,
// so an empty one is not reported here.
func (m *tlaModule) rangeDomOr(o *model.Object, f *model.Field, scale int, more bool) string {
	base := "Ints"
	if n := m.intsOf[tlaPair{o, f.Name}]; n != "" {
		base = n // narrowed (tla_rules.go)
	}
	if f.Min == nil && f.Max == nil {
		return base
	}
	lo, hi := m.fieldBounds(f, scale)
	if !more && !m.within(lo, hi) {
		m.empty(o, f, fmt.Sprintf("its min and max leave none of the integers %d..%d and the expressions' literals", m.b.intMin, m.b.intMax))
	}
	d := base
	of := func(op string) string {
		if base == "Ints" {
			return op + "("
		}
		return op + "Of(" + base + ", "
	}
	switch {
	case lo != nil && hi != nil:
		d = of("Within") + intLit(lo.Int64()) + ", " + intLit(hi.Int64()) + ")"
	case lo != nil:
		d = of("AtLeast") + intLit(lo.Int64()) + ")"
	case hi != nil:
		d = of("AtMost") + intLit(hi.Int64()) + ")"
	}
	if d != base {
		m.asserts = append(m.asserts, "ASSUME "+d+" /= {}")
	}
	return d
}

// fieldBounds are f's min and max in units of 10^-scale, from the bound's
// decimal text, rounded inward (nil: none, or not a TLC integer).
func (m *tlaModule) fieldBounds(f *model.Field, scale int) (lo, hi *big.Int) {
	unit := new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil))
	bound := func(v *float64, up bool) *big.Int {
		r, ok := decimalRat(*v)
		if !ok {
			return nil
		}
		r.Mul(r, unit)
		q := new(big.Int).Quo(r.Num(), r.Denom()) // toward zero
		if !r.IsInt() && (r.Sign() > 0) == up {
			q.Add(q, big.NewInt(int64(r.Sign())))
		}
		if !q.IsInt64() || !m.inRange(q.Int64(), "the bound") {
			return nil
		}
		return q
	}
	if f.Min != nil {
		lo = bound(f.Min, true)
	}
	if f.Max != nil {
		hi = bound(f.Max, false)
	}
	return lo, hi
}

// empty records that a field's set is empty within the bounds.
func (m *tlaModule) empty(o *model.Object, f *model.Field, why string) {
	src := m.g.src.project
	if c := m.g.r.ContextOf(o); c != nil {
		src = m.g.src.field(c, o, f)
	}
	m.g.find(CodeTLAEmptyDomain, contract.SeverityWarning, src,
		fmt.Sprintf("field %s.%s can take no value in the tla target's bounds: %s; TLC stops at the module's ASSUME rather than check nothing (widen them: gen set tla int_min, int_max or list_max)", o.Name, f.Name, why))
}

// kept reports whether a rules module's records keep o's field (every
// field, outside one), and records its set as written.
func (m *tlaModule) kept(o *model.Object, name, set string) bool {
	if m.keep != nil && !m.keep[o][name] {
		return false
	}
	if m.fieldText != nil {
		if m.fieldText[o] == nil {
			m.fieldText[o] = map[string]string{}
		}
		m.fieldText[o][name] = set
	}
	return true
}

// typedSet is the set TypeOK checks a field against: by type for a field
// an exact effect computes, else its domain d.
func (m *tlaModule) typedSet(o *model.Object, f *model.Field, d string) string {
	if m.typed[o][f.Name] {
		return m.typeSet(o, f)
	}
	return d
}

// domains writes the record domains the module uses, each after those it
// is made of.
func (m *tlaModule) domains() []tlaLine {
	m.enumPass()
	var out []tlaLine
	done := map[*model.Object]bool{}
	var def func(o *model.Object)
	def = func(o *model.Object) {
		if done[o] {
			return
		}
		done[o] = true
		var parts, typed []string
		m.asserts = nil
		var asserts []string
		var sets []tlaLine
		for _, f := range o.Fields {
			if !slices.Contains(m.used[o], f.Name) {
				continue
			}
			d := m.fieldDom(o, f)
			asserts, m.asserts = append(asserts, m.asserts...), nil
			if t := m.target(o, f); t != nil && !m.g.recursive[t] {
				def(t)
			}
			if !m.kept(o, f.Name, d) {
				continue // read only under an unknown: in no record, its ASSUME kept
			}
			parts = append(parts, m.recField(o, f.Name)+" : "+d)
			typed = append(typed, m.recField(o, f.Name)+" : "+m.typedSet(o, f, d))
			if n, ok := m.fieldSets[o][f.Name]; ok {
				sets = append(sets, tlaLine{nil, n + " == " + d})
			}
		}
		flags := m.presenceParts(o)
		parts, typed = append(parts, flags...), append(typed, flags...)
		c := m.g.r.ContextOf(o)
		src := m.g.src.project
		if c != nil {
			src = m.g.src.object(c, o)
		}
		body := "Opaque"
		if len(parts) > 0 {
			body = "[" + strings.Join(parts, ", ") + "]"
		}
		out = append(out, tlaLine{src, "\\* @df " + tlaComment(src.Label)}, tlaLine{src, m.dom(o) + " == " + body})
		for _, l := range sets {
			out = append(out, tlaLine{src, l.text})
		}
		if n, ok := m.typeDoms[o]; ok {
			out = append(out, tlaLine{src, n + " == [" + strings.Join(typed, ", ") + "]"})
		}
		// Each field's set is non-empty (so the record set is), asserted
		// field by field: TLC never builds the product to check it.
		for _, a := range slices.Compact(asserts) {
			out = append(out, tlaLine{src, a})
		}
	}
	// Domains named while defining others are added to domOrd as they go.
	for i := 0; i < len(m.domOrd); i++ {
		def(m.domOrd[i])
	}
	return out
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

// eventOf is the event object a transition of o names, or nil.
func (g *generator) eventOf(o *model.Object, t *model.Transition) *model.Object {
	if t.Event == "" {
		return nil
	}
	return g.r.Object(o, t.Event)
}

// stateProblem says why a machine cannot be modelled with its status
// field's value as its state: two states share one value (Placed and
// placed, OnHold and On_Hold: machine simulate tells them apart, a value
// cannot), or the field is not text (its value is not a state name). ""
// when it can.
func (g *generator) stateProblem(c *model.Context, o *model.Object, mc *model.Machine) string {
	ref := c.Name + "." + model.MachineRef(o, mc)
	if f := model.FieldNamed(o, mc.Field); f != nil {
		ft, err := model.ParseType(f.Type)
		if err != nil || ft.List || ft.Ref || !slices.Contains([]string{"string", "text", "uuid", "uri", "email"}, ft.Primitive) {
			return fmt.Sprintf("%s is bound to %s.%s, which is not text, so its states are not values of it: the tla target writes no module of it (machine.field_type)", ref, o.Name, f.Name)
		}
	}
	for _, other := range o.Machines {
		if other != mc && other.Field != "" && other.Field == mc.Field {
			return fmt.Sprintf("%s and %s.%s are both bound to %s.%s, so one value would be two machines' states: the tla target writes no module of either (machine.shared_field)",
				ref, c.Name, model.MachineRef(o, other), o.Name, mc.Field)
		}
	}
	by := map[string][]string{}
	var order []string
	for _, s := range mc.States {
		v := model.StateValue(o, mc, s.Name)
		if by[v] == nil {
			order = append(order, v)
		}
		by[v] = append(by[v], s.Name)
	}
	for _, v := range order {
		if len(by[v]) > 1 {
			return fmt.Sprintf("%s's states %s share the status value %q, so the tla target cannot tell them apart and writes no module of it; give each its own value (machine.state_mismatch)",
				ref, strings.Join(by[v], " and "), v)
		}
	}
	return ""
}

// statusVars maps each machine's status field to its state variable.
func statusVars(o *model.Object, vars map[*model.Machine]string) map[string]string {
	out := map[string]string{}
	for _, mc := range o.Machines {
		if v, ok := vars[mc]; ok && mc.Field != "" && model.FieldNamed(o, mc.Field) != nil {
			if _, taken := out[mc.Field]; !taken {
				out[mc.Field] = v
			}
		}
	}
	return out
}

// tlaMachine writes a machine's module.
func (g *generator) tlaMachine(b tlaBounds, c *model.Context, o *model.Object, mc *model.Machine, name string) tlaMod {
	m := g.newTLAModule(b)
	msrc := g.src.machine(c, o, mc)
	vals := m.vals
	if why := g.stateProblem(c, o, mc); why != "" {
		return tlaMod{skip: why}
	}
	status := m.names.take("status")
	self := m.names.take("self")
	env := tlaEnv{self: o, selfVar: self, status: statusVars(o, map[*model.Machine]string{mc: status}), present: m.presentFunc(o, self)}
	stateVal := func(s string) string { return vals.lit(model.StateValue(o, mc, s)) }

	// The actions first: their guards decide which fields are read.
	type action struct {
		t    *model.Transition
		name string
		text string
		upd  string // with effects: the whole step, guard and record update under one \E
	}
	var acts []action
	readsSelf := false
	for _, t := range mc.Transitions {
		tsrc := g.src.transition(c, o, mc, t)
		an := m.names.take(t.From + "_" + t.Event + "_" + t.To)
		guard, upd := g.machineAction(m, b, tsrc, c, o, mc, t, env, func() string { return "(" + status + "' = " + stateVal(t.To) + ")" })
		acts = append(acts, action{t: t, name: an, text: guard, upd: upd})
	}
	readsSelf = readsSelf || len(m.used[o]) > 0
	havoc := g.havocFields(m, o, mc)
	vars := []string{status}
	if readsSelf {
		vars = append(vars, self)
	}
	frozen := vars[1:]

	var states, terminal, initial []string
	for _, s := range mc.States {
		v := stateVal(s.Name)
		states = append(states, v)
		if s.Terminal {
			terminal = append(terminal, v)
		}
		if s.Initial {
			initial = append(initial, v)
		}
	}
	set := func(vs []string) string { return "{" + strings.Join(slices.Compact(slices.Clone(vs)), ", ") + "}" }
	m.line(msrc, "")
	m.line(msrc, "\\* @df "+tlaComment(msrc.Label))
	m.line(msrc, "States == "+set(states))
	m.line(msrc, "Terminal == "+set(terminal))
	m.line(msrc, "Initial == "+set(initial))
	m.line(msrc, "ASSUME Initial /= {}")
	if len(initial) == 0 {
		g.find(CodeTLAEmptyDomain, contract.SeverityWarning, msrc, fmt.Sprintf(
			"%s has no initial state: its tla module's ASSUME fails and TLC explores nothing", c.Name+"."+model.MachineRef(o, mc)))
	}
	m.line(msrc, "")
	m.line(msrc, "VARIABLES "+strings.Join(vars, ", "))
	m.line(msrc, "vars == "+tlaTuple(vars)+"")
	m.line(msrc, "")
	typeOK := "(" + status + " \\in States)"
	init := "(" + status + " \\in Initial)"
	if readsSelf {
		d := m.dom(o)
		td := d
		if len(m.typed[o]) > 0 {
			td = m.typeDom(o)
		}
		typeOK += " /\\ (" + self + " \\in " + td + ")"
		init = strings.Join(append([]string{init, "(" + self + " \\in " + d + ")"}, m.presenceInit(o, self, nil)...), " /\\ ")
	}
	m.line(msrc, "TypeOK == "+typeOK)
	m.line(msrc, "Init == "+init)
	if m.bounded {
		m.line(msrc, "\\* Effects may compute values outside the bounds: TLC explores only states within them.")
		m.line(msrc, "InBounds == "+self+" \\in "+m.dom(o))
	}
	var names []string
	for _, a := range acts {
		tsrc := g.src.transition(c, o, mc, a.t)
		m.line(tsrc, "")
		m.cite(tsrc, a.t.Sources)
		m.line(tsrc, "\\* @df "+tlaComment(tsrc.Label))
		m.line(tsrc, a.name+" ==")
		if a.upd != "" {
			m.line(tsrc, "  ("+status+" = "+stateVal(a.t.From)+") /\\")
			m.line(tsrc, "  "+a.upd)
			names = append(names, a.name)
			continue
		}
		m.line(tsrc, "  ("+status+" = "+stateVal(a.t.From)+") /\\")
		if a.text != "" {
			m.line(tsrc, "  "+a.text+" /\\")
		}
		last := "  (" + status + "' = " + stateVal(a.t.To) + ")"
		if u := unchanged(frozen); u != "" {
			last += " /\\ " + u
		}
		m.line(tsrc, last)
		names = append(names, a.name)
	}
	move := g.nextActions(m, msrc, o, havoc, names, self, status)
	m.line(msrc, "Spec == Init /\\ [][Next]_vars /\\ WF_vars("+move+")")
	m.line(msrc, "")
	// NoDeadEnd counts a transition back to the same state as a way on;
	// NoTrap does not, so a state whose only way on is a self loop (for
	// every value of the fields) violates it alone.
	m.holdWitness(msrc, "\\* A state that is not terminal can always fire a transition (NoDeadEnd), and one to another state (NoTrap: a self loop is no way out).")
	m.line(msrc, "NoDeadEnd == ("+status+" \\in Terminal) \\/ (ENABLED "+move+")")
	m.line(msrc, "NoTrap == ("+status+" \\in Terminal) \\/ ENABLED ("+move+" /\\ "+status+"' /= "+status+")")
	checks := []tlaLine{{msrc, "INVARIANT TypeOK"}, {msrc, "INVARIANT NoDeadEnd"}, {msrc, "INVARIANT NoTrap"}}
	if m.bounded {
		checks = append([]tlaLine{{msrc, "CONSTRAINT InBounds"}, {msrc, "INVARIANT InBounds"}}, checks...)
	}
	if b.liveness && len(terminal) > 0 {
		m.holdWitness(msrc, "\\* Every run ends in a terminal state: any cycle through two or more states violates it "+selfLoop(m.hasEffects)+".")
		m.line(msrc, "AlwaysTerminates == <>("+status+" \\in Terminal)")
		checks = append(checks, tlaLine{msrc, "PROPERTY AlwaysTerminates"})
	}
	var wit []tlaLine
	if b.witnesses {
		wit = g.reachable(m, c, o, mc, status, stateVal)
		if m.bounded && len(wit) > 0 {
			wit = append([]tlaLine{{msrc, "CONSTRAINT InBounds"}}, wit...)
		}
	}
	m.subject = mc.Sources
	mod := m.render(name, msrc)
	if why := m.rangeProblem(msrc); why != "" {
		return tlaMod{skip: why, skipCode: CodeTLAOutOfRange}
	}
	return tlaMod{mod: mod, checks: checks, wit: wit, notes: m.notes(), effects: m.hasEffects, havoc: m.havoc, trust: m.trust()}
}

// nextActions writes Next: the machine's transitions, and with havoc
// fields (another machine's effects set them) one action each that sets
// it to any value of its domain; it returns the action the checks are
// about (Move with havoc, else Next).
func (g *generator) nextActions(m *tlaModule, msrc *Source, o *model.Object, havoc []*model.Field, names []string, self, status string) string {
	move := "Next"
	if len(havoc) > 0 {
		// The fields the object's other machines' effects set may change
		// at any step: one action each, any value of its domain. Move is
		// this machine's own transitions, which the checks are about.
		move = m.names.take("Move")
		var hs []string
		for _, f := range havoc {
			h := m.names.take("Havoc_" + f.Name)
			n := m.names.take("v_" + f.Name)
			m.line(msrc, "")
			m.line(msrc, "\\* @df "+tlaComment(msrc.Label)+": another machine of "+tlaComment(o.Name)+" may set "+tlaComment(f.Name))
			m.line(msrc, h+" ==")
			m.line(msrc, "  (\\E "+n+" \\in "+m.fieldSet(o, f)+" : "+self+"' = ["+self+" EXCEPT !."+m.recField(o, f.Name)+" = "+n+"]) /\\ UNCHANGED "+status)
			hs = append(hs, h)
		}
		m.line(msrc, "")
		m.line(msrc, "\\* @df "+tlaComment(msrc.Label))
		m.disjunction(move, msrc, names)
		m.disjunction("Next", msrc, append([]string{move}, hs...))
	} else {
		m.line(msrc, "")
		m.line(msrc, "\\* @df "+tlaComment(msrc.Label))
		m.disjunction("Next", msrc, names)
	}
	return move
}

// havocFields are the fields of the record that another machine of o
// sets in an effect, in field order: in a machine module they may change
// at any step.
func (g *generator) havocFields(m *tlaModule, o *model.Object, mc *model.Machine) []*model.Field {
	set := map[string]bool{}
	for _, other := range o.Machines {
		if other == mc {
			continue
		}
		for _, t := range other.Transitions {
			for _, name := range t.EffectFields() {
				if code, _ := model.EffectTarget(o, name); code == "" {
					set[name] = true
				}
			}
		}
	}
	var out []*model.Field
	for _, f := range o.Fields {
		if set[f.Name] && slices.Contains(m.used[o], f.Name) {
			out = append(out, f)
		}
	}
	if len(out) > 0 {
		m.inexact++
		m.havoc = true
	}
	return out
}

// selfLoop says what a self loop is to AlwaysTerminates: a stutter, unless
// effects change the record.
func selfLoop(effects bool) string {
	if effects {
		return "(a self loop is a stutter only when its effects change nothing)"
	}
	return "(a self loop is a stutter)"
}

// machineAction translates a transition's guard and effects: the guard
// alone (under its \E), or with effects the whole move, guard, the state's
// change (to) and the record update under one \E.
func (g *generator) machineAction(m *tlaModule, b tlaBounds, tsrc *Source, c *model.Context, o *model.Object, mc *model.Machine, t *model.Transition, env tlaEnv, to func() string) (string, string) {
	effects := hasEffects(o, t)
	if strings.TrimSpace(t.Guard) == "" && !effects {
		return "", ""
	}
	ev := g.eventOf(o, t)
	genv := env
	if ev != nil {
		genv.event, genv.eventText = ev, m.names.take("ev")
	}
	res := tlaResult{text: "TRUE"}
	if strings.TrimSpace(t.Guard) != "" {
		res = m.translate(model.GuardVars(g.r, c, o, t), t.Guard, genv)
		g.report(tsrc, "the guard of transition "+c.Name+"."+model.MachineRef(o, mc)+"/"+t.Key(), res, b.scale)
	}
	var eff tlaUpdate
	if effects {
		eff = m.effectsOf(c, o, mc, t, genv, env.selfVar)
	}
	var binds []string
	if res.event || eff.event {
		binds = append(binds, genv.eventText+" \\in "+m.dom(ev))
	}
	binds = append(binds, unknownBinds(res.unknowns)...)
	if eff.text == "" {
		return quant(binds, paren(res.text)), ""
	}
	return "", quant(append(binds, eff.binds...), conj(res.text, to(), eff.text))
}

// reachable writes a machine's Reachable_<State> witnesses, one per
// state value.
func (g *generator) reachable(m *tlaModule, c *model.Context, o *model.Object, mc *model.Machine, status string, stateVal func(string) string) []tlaLine {
	var wit []tlaLine
	for _, s := range mc.States {
		ssrc := g.src.state(c, o, mc, s)
		v := stateVal(s.Name)
		wn := m.names.take("Reachable_" + s.Name)
		m.witness(ssrc, "\\* @df "+tlaComment(ssrc.Label)+": violated when reachable")
		m.line(ssrc, wn+" == ~("+status+" = "+v+")")
		wit = append(wit, tlaLine{ssrc, "INVARIANT " + wn})
	}
	return wit
}

// disjunction writes name == a \/ b \/ …, one per line (FALSE for none).
func (m *tlaModule) disjunction(name string, src *Source, items []string) {
	if len(items) == 0 {
		m.line(src, name+" == FALSE")
		return
	}
	m.line(src, name+" ==")
	for i, it := range items {
		sep := " \\/"
		if i == len(items)-1 {
			sep = ""
		}
		m.line(src, "  "+it+sep)
	}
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
	return tlaMod{mod: mod, checks: []tlaLine{{osrc, "INVARIANT TypeOK"}}, wit: rm.wit, notes: m.notes(), trust: m.trust(), derived: rm.derived}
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
