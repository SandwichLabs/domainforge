package gen

// The eval target: an evaluator for the model's rules and field
// constraints, as one expression document (bundle.json) and a runtime
// that interprets it, checked against what DomainForge itself says
// (docs/generation.md, eval; docs/eval.md, Evaluating
// outside DomainForge). The Go runtime is internal/gen/evalrt, written
// out with its package clause replaced; the TypeScript one is
// internal/gen/evalrt/ts (eval_ts.go).

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Findings of the eval target.
const (
	CodeEvalUnsupported = "gen.eval_unsupported" // an expression the evaluator refuses (warning; error under strict)
	CodeEvalTooLarge    = "gen.eval_too_large"   // the bundle over 4 MiB: nothing is written (warning)
	CodeEvalUnloadable  = "gen.eval_unloadable"  // the bundle does not load in its runtime: nothing is written (warning)
)

// evalMaxFile caps each file the target writes.
const evalMaxFile = 4 << 20

// evalLanguages are the runtimes the target can write.
var evalLanguages = []string{"ts", "go"}

// evalRuntime is the Go runtime's source, written into the generated
// package: its files by name, so no test file is embedded
// (TestEval_EmbedsEveryRuntimeFile keeps the list whole).
//
//go:embed evalrt/comp.go evalrt/decimal.go evalrt/decops.go evalrt/document.go evalrt/eval.go evalrt/expr.go evalrt/ext.go evalrt/flow.go evalrt/machine.go evalrt/object.go evalrt/payload.go evalrt/regex.go evalrt/sort.go evalrt/time.go evalrt/value.go
var evalRuntime embed.FS

func evalTarget() *Target {
	bools := []string{"false", "true"}
	return &Target{
		Name:          TargetEval,
		Summary:       "Evaluator: the rules and field constraints as one expression document and a TypeScript and a Go runtime that check a state as DomainForge does (off unless enabled)",
		Off:           true,
		DefaultOutput: "gen/eval", Dir: true, Exts: []string{".json", ".go", ".ts"},
		Subdirs: []string{"go", "ts", "ts/runtime"},
		Settings: []Setting{
			{Key: "languages", Doc: "the runtimes to write, comma-separated: ts and go", def: fixed("ts,go"), check: checkLanguages},
			{Key: "go_package", Doc: "the Go package's name: an identifier", def: fixed("domaineval"), check: checkGoPackage},
			{Key: "tests", Doc: "write each runtime's test of every rule case (eval_test.go, eval.test.ts)", Values: bools, def: fixed("true")},
			{Key: "json_schema", Doc: "write ts/schemas.json: every object's JSON Schema 2020-12 under $defs, as the jsonschema target writes it with its defaults (with ts among the languages)", Values: bools, def: fixed("false")},
			{Key: "strict", Doc: "an expression the evaluator cannot evaluate exactly is an error and nothing is written (false: a warning, and it evaluates as unsupported)", Values: bools, def: fixed("false")},
		},
		generate: genEval,
	}
}

func checkLanguages(v string) error {
	seen := map[string]bool{}
	for _, l := range strings.Split(v, ",") {
		l = strings.TrimSpace(l)
		if !slices.Contains(evalLanguages, l) || seen[l] {
			return fmt.Errorf("give ts, go or both, comma-separated, each once")
		}
		seen[l] = true
	}
	return nil
}

func checkGoPackage(v string) error {
	if !token.IsIdentifier(v) || v == "_" || len(v) > MaxText || !isASCII(v) {
		return fmt.Errorf("give a Go identifier (letters, digits and _, not starting with a digit, not a keyword)")
	}
	if v == "main" {
		// A package main without func main does not build (go build:
		// "function main is undeclared"); every other identifier does.
		return fmt.Errorf("give a library package's name: a package main does not build without a func main")
	}
	return nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func evalWants(cfg *Config, lang string) bool {
	for _, l := range strings.Split(cfg.Get("languages"), ",") {
		if strings.TrimSpace(l) == lang {
			return true
		}
	}
	return false
}

// evalDoc is bundle.json as generation writes it (evalrt's document).
type evalDoc struct {
	Format      int    `json:"format"`
	Generator   string `json:"generator"`
	Model       string `json:"model"`
	Fingerprint string `json:"fingerprint"`
	// Imported names every object of a loaded import (Import:Ctx.Name),
	// when an object has machines: an event's name can resolve to one.
	Imported []string `json:"imported,omitempty"`
}

type evalObject struct {
	Name     string        `json:"name"`
	Kind     string        `json:"kind"`
	Fields   []evalField   `json:"fields"`
	Rules    []evalRule    `json:"rules"`
	Names    []evalName    `json:"names,omitempty"`
	Machines []evalMachine `json:"machines,omitempty"`
	src      *Source
	c        *model.Context
	o        *model.Object
}

type evalField struct {
	Name        string           `json:"name"`
	Type        model.ExprType   `json:"type"`
	Required    bool             `json:"required,omitempty"`
	Identity    bool             `json:"identity,omitempty"`
	Enum        []string         `json:"enum,omitempty"`
	EnumValues  []evalLit        `json:"enum_values,omitempty"`
	Constraints []evalConstraint `json:"constraints,omitempty"`
}

type evalLit struct {
	T string          `json:"t"`
	V json.RawMessage `json:"v,omitempty"`
}

type evalConstraint struct {
	Kind string   `json:"kind"`
	Expr evalExpr `json:"expr"`
	// Format and Message are a format constraint's: the format's name and
	// what an issue says ("it is not a valid uuid (...)"). Its expression
	// is the check of one value; a list field's is run on each element.
	Format  string `json:"format,omitempty"`
	Message string `json:"message,omitempty"`
}

type evalExpr struct {
	Src         string       `json:"src"`
	Reads       []string     `json:"reads,omitempty"`
	Deep        bool         `json:"deep,omitempty"`
	Node        *evalrt.Node `json:"node,omitempty"`
	Unsupported string       `json:"unsupported,omitempty"`
	TypeError   string       `json:"type_error,omitempty"`
}

type evalRule struct {
	ID           string     `json:"id"`
	Severity     string     `json:"severity"`
	Message      string     `json:"message"`
	Requirements []string   `json:"requirements"`
	Expr         *evalExpr  `json:"expr,omitempty"`
	Cases        []evalCase `json:"cases,omitempty"`
	src          *Source    `json:"-"`
}

type evalCase struct {
	Name    string          `json:"name,omitempty"`
	Expect  string          `json:"expect"`
	Payload json.RawMessage `json:"payload"`
}

// evalBuild is one run's bundle being built.
type evalBuild struct {
	g   *generator
	ck  *expr.Checker
	sc  *model.Scope
	vc  model.ValueCompiler // an effect's check (CompileValue), for lower's want
	cfg *Config
	// unsupported counts the expressions refused.
	unsupported int
	strict      bool
	// flowList is the bundle's flows; lineSrc each bundle.json line's
	// source (render's).
	flowList []*evalFlow
	lineSrc  []*Source
	// emptyOK names the objects whose empty state the Go runtime finds
	// ok: eval.test.ts's passing validates.
	emptyOK []string
}

// evalEmptyOK lists, in model order, the objects ev's CheckObject finds
// ok with the empty state: one check each, so linear in the model.
func evalEmptyOK(ev *evalrt.Evaluator, objs []*evalObject) []string {
	var out []string
	for _, o := range objs {
		if r, err := ev.CheckObject(o.Name, map[string]any{}); err == nil && r.OK {
			out = append(out, o.Name)
		}
	}
	return out
}

func genEval(g *generator, cfg *Config) []*File {
	b := &evalBuild{g: g, cfg: cfg, strict: cfg.Get("strict") == "true"}
	objects := model.ExprObjects(g.p, g.r)
	if ck, err := expr.NewChecker(objects); err == nil {
		b.ck = ck
	}
	if sc, err := model.NewScopeFor(expr.New(), objects); err == nil {
		b.sc = sc
	}
	if es, err := expr.New().NewScope(objects); err == nil {
		b.vc, _ = es.(model.ValueCompiler)
	}
	objs := b.objects()
	b.flowList = b.flows()
	data := b.render(objs)
	if b.strict && b.unsupported > 0 {
		// Each is an error finding: nothing is written, the target's files
		// are removed, and the run fails (Output.Failed).
		g.failed = append(g.failed, TargetEval)
		return nil
	}
	limit := evalMaxFile
	if g.evalCap > 0 {
		limit = g.evalCap
	}
	if len(data) > limit {
		g.find(CodeEvalTooLarge, contract.SeverityWarning, g.src.project, fmt.Sprintf(
			"the eval bundle would be %d bytes, over the cap of %d bytes, so the eval target writes nothing", len(data), limit))
		return nil
	}
	// What is written loads: the runtime's checks are the bundle's
	// contract, and a model past one of its caps gets no bundle rather
	// than one every runtime refuses.
	ev, err := evalrt.Load(data)
	if err != nil {
		g.find(CodeEvalUnloadable, contract.SeverityWarning, g.src.project,
			"the eval bundle would not load in the evaluator's runtime ("+err.Error()+"), so the eval target writes nothing")
		return nil
	}
	if evalWants(cfg, "ts") && cfg.Get("tests") == "true" {
		b.emptyOK = evalEmptyOK(ev, objs)
	}
	out := []*File{b.file("bundle.json", data)}
	if evalWants(cfg, "ts") {
		out = append(out, b.tsPackage(data, objs)...)
	}
	if evalWants(cfg, "go") {
		out = append(out, b.goPackage(data, objs)...)
	}
	// Every file within the cap, or none is written.
	for _, f := range out {
		if len(f.Data) > limit {
			g.find(CodeEvalTooLarge, contract.SeverityWarning, g.src.project, fmt.Sprintf(
				"the eval file %s would be %d bytes, over the cap of %d bytes, so the eval target writes nothing", f.Path, len(f.Data), limit))
			return nil
		}
	}
	// schemas.json is an extra: over the cap it alone is left out (as an
	// oversized docs page is stubbed), and the evaluator is still written.
	// Its finding is raised here: jsonSchemas drops the findings it makes.
	if evalWants(cfg, "ts") && cfg.Get("json_schema") == "true" {
		if f := b.jsonSchemas(); len(f.Data) > limit {
			g.find(CodeEvalTooLarge, contract.SeverityWarning, g.src.project, fmt.Sprintf(
				"the eval file %s would be %d bytes, over the cap of %d bytes, so it is not written (the rest of the eval target is)", f.Path, len(f.Data), limit))
		} else {
			out = append(out, f)
		}
	}
	return out
}

// objects lists every object the bundle holds: the local ones in model
// order (services too: their rules), then the imported objects they embed
// (whose fields a payload converts by).
func (b *evalBuild) objects() []*evalObject {
	g := b.g
	var out []*evalObject
	seen := map[string]bool{}
	add := func(c *model.Context, o *model.Object, name string, src *Source, local bool) {
		if seen[name] {
			return // a model that does not validate: the first wins
		}
		seen[name] = true
		eo := &evalObject{Name: name, Kind: o.Kind, Fields: []evalField{}, Rules: []evalRule{}, src: src, c: c, o: o}
		vars := model.InstanceVars(g.r, o)
		for _, f := range o.Fields {
			eo.Fields = append(eo.Fields, b.field(eo, o, f, vars))
		}
		if local {
			for _, rl := range o.Rules {
				eo.Rules = append(eo.Rules, b.rule(c, o, rl))
			}
			b.machines(eo, c, o)
		}
		out = append(out, eo)
	}
	for _, c := range g.p.Contexts {
		for _, o := range c.Objects {
			add(c, o, c.Name+"."+o.Name, g.src.object(c, o), true)
		}
	}
	for _, o := range g.imported {
		add(nil, o, g.r.ExprName(o), g.src.project, false)
	}
	return out
}

func (b *evalBuild) field(eo *evalObject, o *model.Object, f *model.Field, vars []model.ExprVar) evalField {
	t := model.FieldExpr(b.g.r, o, f)
	ef := evalField{Name: f.Name, Type: t, Required: f.Required, Identity: f.Identity, Enum: slices.Clone(f.Enum)}
	if len(f.Enum) > 0 {
		et := t
		if t.Kind == model.ExprList && t.Elem != nil {
			et = *t.Elem
		}
		ef.EnumValues = evalEnumValues(et, f.Enum)
	}
	for _, part := range model.ConstraintParts(f) {
		ex := b.lower(vars, part.Expr, nil, false, o)
		if ex.Unsupported != "" {
			b.refused(eo.src, fmt.Sprintf("the %s constraint of %s.%s", part.Kind, eo.Name, f.Name), ex.Unsupported)
		}
		ef.Constraints = append(ef.Constraints, evalConstraint{Kind: part.Kind, Expr: ex})
	}
	// The format checks, after the pattern's: each over one value, so a list
	// field's variable is typed as its element.
	if ffs := model.FieldFormats(b.g.r, o, f); len(ffs) > 0 {
		fv := slices.Clone(vars)
		for i := range fv {
			if fv[i].Name == f.Name {
				fv[i].Type = model.ExprType{Kind: model.ExprString}
			}
		}
		for _, ff := range ffs {
			ex := b.lower(fv, ff.CEL(f.Name), nil, false, o)
			if ex.Unsupported != "" {
				b.refused(eo.src, fmt.Sprintf("the format constraint of %s.%s", eo.Name, f.Name), ex.Unsupported)
			}
			ef.Constraints = append(ef.Constraints, evalConstraint{Kind: model.IssueFormat, Expr: ex, Format: ff.Name, Message: ff.Message(ff.Of)})
		}
	}
	return ef
}

// evalEnumValues are the enum's values read as t's type, by the parsers
// CheckInstance compares with (model.EnumValue): a value that does not
// read is left out, as it matches nothing.
func evalEnumValues(t model.ExprType, enum []string) []evalLit {
	out := []evalLit{}
	str := func(s string) json.RawMessage { b, _ := json.Marshal(s); return b }
	for _, e := range enum {
		v, ok := model.EnumValue(t, e)
		if !ok {
			continue
		}
		switch x := v.(type) {
		case string:
			out = append(out, evalLit{T: "string", V: str(x)})
		case int64:
			out = append(out, evalLit{T: "int", V: str(strconv.FormatInt(x, 10))})
		case float64:
			out = append(out, evalLit{T: "double", V: evalDouble(x)})
		case decimal.Decimal:
			out = append(out, evalLit{T: "decimal", V: str(x.String())})
		case bool:
			out = append(out, evalLit{T: "bool", V: json.RawMessage(strconv.FormatBool(x))})
		case time.Time:
			out = append(out, evalLit{T: "timestamp", V: str(x.Format(time.RFC3339Nano))})
		case time.Duration:
			out = append(out, evalLit{T: "duration", V: str(strconv.FormatInt(int64(x), 10))})
		}
	}
	return out
}

func (b *evalBuild) rule(c *model.Context, o *model.Object, rl *model.Rule) evalRule {
	er := evalRule{ID: rl.ID, Severity: rl.Severity, Message: rl.Message, Requirements: slices.Clone(rl.Requirements),
		src: b.g.src.rule(c, o, rl)}
	if er.Severity == "" {
		er.Severity = "error"
	}
	if er.Requirements == nil {
		er.Requirements = []string{}
	}
	if strings.TrimSpace(rl.Expression) != "" {
		ex := b.lower(model.RuleVars(b.g.r, c, o), rl.Expression, nil, true, o)
		if ex.Unsupported != "" {
			b.refused(er.src, "rule "+rl.ID, ex.Unsupported)
		}
		er.Expr = &ex
	}
	for _, t := range rl.Tests {
		er.Cases = append(er.Cases, evalCase{Name: t.Name, Expect: t.Expect, Payload: evalTyped(model.PayloadOrEmpty(t.Payload))})
	}
	return er
}

// lower lowers one expression over vars: its node, why it is refused, or
// why it does not type-check; with reads, the declared fields it reads
// (Check.Fields, as evalRule tests them). want nil is a boolean (a rule,
// a constraint, a guard); else a value assignable to a field of type
// *want (an effect), checked as CompileValue checks it (Checker.CheckValue).
func (b *evalBuild) lower(vars []model.ExprVar, src string, want *model.ExprType, reads bool, o *model.Object) evalExpr {
	ex := evalExpr{Src: src}
	if b.sc == nil || b.ck == nil || (want != nil && b.vc == nil) {
		ex.Unsupported = "expressions cannot be checked here"
		return ex
	}
	var fields []string
	deep := false
	if want == nil {
		chk, issues := b.sc.Compile(vars, src)
		if len(issues) > 0 {
			ex.TypeError = issues[0].Message
			return ex
		}
		fields, deep = chk.Fields(), chk.Deep()
	} else {
		ve, issues := b.vc.CompileValue(vars, src, *want)
		if len(issues) > 0 {
			ex.TypeError = issues[0].Message
			return ex
		}
		fields, deep = ve.Fields(), ve.Deep()
	}
	if reads {
		ex.Deep = deep
		for _, f := range fields {
			if model.FieldNamed(o, f) != nil {
				ex.Reads = append(ex.Reads, f)
			}
		}
	}
	for _, name := range []string{model.VarSelf, model.VarEvent} {
		if reads && model.FieldNamed(o, name) != nil {
			ex.Unsupported = "the object has a field named " + name + ", which shadows the variable"
			return ex
		}
	}
	a, iss := b.ck.Check(vars, src)
	if want != nil {
		a, iss = b.ck.CheckValue(vars, src, *want)
	}
	if len(iss) > 0 {
		ex.TypeError = iss[0].Message
		return ex
	}
	node, why := lowerEval(a)
	if why != "" {
		ex.Unsupported = why
		return ex
	}
	ex.Node = node
	return ex
}

func (b *evalBuild) refused(src *Source, what, why string) {
	b.unsupported++
	sev, then := contract.SeverityWarning, "it evaluates as unsupported"
	if b.strict {
		sev, then = contract.SeverityError, "under strict the eval target writes nothing (its files are removed) and the run fails"
	}
	b.g.find(CodeEvalUnsupported, sev, src, what+" is not supported by the evaluator ("+why+"): "+then)
}

// evalTyped writes a payload value losslessly: null, booleans, strings
// and lists as JSON, a number tagged ({"int": "…"}, {"dec": "…"},
// {"double": …}), a mapping as {"map": {…}}.
func evalTyped(v any) json.RawMessage {
	var buf bytes.Buffer
	evalWriteTyped(&buf, v)
	return buf.Bytes()
}

func evalWriteTyped(buf *bytes.Buffer, v any) {
	str := func(s string) {
		b, _ := json.Marshal(s)
		buf.Write(b)
	}
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		buf.WriteString(strconv.FormatBool(x))
	case string:
		str(x)
	case int:
		buf.WriteString(`{"int":"` + strconv.Itoa(x) + `"}`)
	case int64:
		buf.WriteString(`{"int":"` + strconv.FormatInt(x, 10) + `"}`)
	case float64:
		buf.WriteString(`{"double":`)
		buf.Write(evalDouble(x))
		buf.WriteString("}")
	case decimal.Decimal:
		buf.WriteString(`{"dec":"` + x.String() + `"}`)
	case []any:
		buf.WriteString("[")
		for i, e := range x {
			if i > 0 {
				buf.WriteString(",")
			}
			evalWriteTyped(buf, e)
		}
		buf.WriteString("]")
	case map[string]any:
		buf.WriteString(`{"map":{`)
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for i, k := range keys {
			if i > 0 {
				buf.WriteString(",")
			}
			str(k)
			buf.WriteString(":")
			evalWriteTyped(buf, x[k])
		}
		buf.WriteString("}}")
	default:
		// No payload type (a payload read from a file has none of these):
		// as its text, which the runtime reads as a string.
		str(fmt.Sprint(x))
	}
}

// render writes bundle.json: the header on the first line, then one
// object a line.
func (b *evalBuild) render(objs []*evalObject) []byte {
	head := evalDoc{Format: evalrt.Format, Generator: "domainforge",
		Model: model.URIScheme + b.g.p.Namespace, Fingerprint: model.ImportFingerprint(b.g.p)}
	if slices.ContainsFunc(objs, func(o *evalObject) bool { return len(o.Machines) > 0 }) {
		head.Imported = b.evalImported()
	}
	var buf bytes.Buffer
	proj := b.g.src.project
	h := evalJSON(head)
	buf.Write(h[:len(h)-1]) // the header without its closing brace
	buf.WriteString(`,"objects":[` + "\n")
	b.lineSrc = []*Source{proj}
	for i, o := range objs {
		buf.Write(evalJSON(o))
		if i < len(objs)-1 {
			buf.WriteString(",")
		}
		buf.WriteString("\n")
		b.lineSrc = append(b.lineSrc, o.src)
	}
	if len(b.flowList) > 0 {
		buf.WriteString(`],"flows":[` + "\n")
		b.lineSrc = append(b.lineSrc, proj)
		for i, f := range b.flowList {
			buf.Write(evalJSON(f))
			if i < len(b.flowList)-1 {
				buf.WriteString(",")
			}
			buf.WriteString("\n")
			b.lineSrc = append(b.lineSrc, f.src)
		}
	}
	buf.WriteString("]}\n")
	b.lineSrc = append(b.lineSrc, proj)
	return buf.Bytes()
}

// evalJSON marshals v compactly, without escaping <, > and &.
func evalJSON(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic(fmt.Sprintf("encode the eval bundle: %v", err)) // a bug: every value is plain data
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

// file is one of the target's files, each line traced: bundle.json's
// object lines to their objects, everything else to the project.
func (b *evalBuild) file(name string, data []byte) *File {
	e := newEmitter()
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	for i, l := range lines {
		src := b.g.src.project
		if path.Base(name) == "bundle.json" && i < len(b.lineSrc) {
			src = b.lineSrc[i]
		}
		e.line(src, "", l)
	}
	return b.g.file(b.cfg.Output+"/"+name, TargetEval, e.done())
}

// goHeader is the generated-code line a Go file starts with.
func (b *evalBuild) goHeader() string {
	return "// Code generated by DomainForge from the model " + evalSafe(model.URIScheme+b.g.p.Namespace) +
		" (domainforge gen eval). DO NOT EDIT."
}

// evalSafe keeps the printable ASCII of s that a Go comment can hold.
func evalSafe(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r >= 0x7f {
			return -1
		}
		return r
	}, s)
}

// goPackage writes the Go package: bundle.json again (embedded), the
// runtime's files with their package clause replaced, bundle.go and the
// test.
func (b *evalBuild) goPackage(data []byte, objs []*evalObject) []*File {
	pkg := b.cfg.Get("go_package")
	out := []*File{b.file("go/bundle.json", data)}
	for _, rf := range evalRuntimeFiles() {
		out = append(out, b.file("go/"+rf.name, []byte(b.goHeader()+"\n\n"+evalRename(rf.src, pkg))))
	}
	out = append(out, b.file("go/bundle.go", b.bundleGo(pkg, objs)))
	if b.cfg.Get("tests") == "true" {
		out = append(out, b.file("go/eval_test.go", []byte(b.goHeader()+"\n\npackage "+pkg+evalTestBody)))
	}
	return out
}

type evalSourceFile struct {
	name, src string
}

// evalRuntimeFiles are the runtime's source files (not its tests), by
// name.
func evalRuntimeFiles() []evalSourceFile {
	var out []evalSourceFile
	entries, _ := fs.ReadDir(evalRuntime, "evalrt")
	for _, en := range entries {
		n := en.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		data, err := fs.ReadFile(evalRuntime, "evalrt/"+n)
		if err != nil {
			panic(fmt.Sprintf("read the eval runtime: %v", err)) // embedded: a bug
		}
		out = append(out, evalSourceFile{name: n, src: string(data)})
	}
	return out
}

// evalRename replaces the runtime's package clause (and the package
// comment's name) with pkg.
func evalRename(src, pkg string) string {
	lines := strings.Split(src, "\n")
	for i, l := range lines {
		switch {
		case l == "package evalrt":
			lines[i] = "package " + pkg
		case strings.HasPrefix(l, "// Package evalrt "):
			lines[i] = "// Package " + pkg + " " + strings.TrimPrefix(l, "// Package evalrt ")
		}
	}
	return strings.Join(lines, "\n")
}

// evalReserved are the runtime's package-level names, which bundle.go's
// constants must not take: a copy of evalReservedNames, for the caller to
// add to.
func evalReserved() map[string]bool { return maps.Clone(evalReservedNames()) }

// evalReservedNames parses the embedded runtime once a process (it is the
// same for every bundle, and parsing it took most of a small generation).
var evalReservedNames = sync.OnceValue(func() map[string]bool {
	out := map[string]bool{"New": true, "bundleJSON": true}
	fset := token.NewFileSet()
	for _, rf := range evalRuntimeFiles() {
		f, err := parser.ParseFile(fset, rf.name, rf.src, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil {
					out[d.Name.Name] = true
				}
			case *ast.GenDecl:
				for _, sp := range d.Specs {
					switch sp := sp.(type) {
					case *ast.TypeSpec:
						out[sp.Name.Name] = true
					case *ast.ValueSpec:
						for _, n := range sp.Names {
							out[n.Name] = true
						}
					}
				}
			}
		}
	}
	return out
})

// evalIdent is the Go identifier of a name under a prefix, distinct from
// every one in used (which it extends).
func evalIdent(used map[string]bool, prefix, name string) string {
	var sb strings.Builder
	sb.WriteString(prefix)
	up := true
	for _, r := range name {
		if r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			if up {
				sb.WriteRune(unicode.ToUpper(r))
			} else {
				sb.WriteRune(r)
			}
			up = false
			continue
		}
		up = true
	}
	base := sb.String()
	id := base
	for i := 2; used[id]; i++ {
		id = base + "_" + strconv.Itoa(i)
	}
	used[id] = true
	return id
}

// evalConstBlock writes one const (...) block, its "=" aligned as gofmt
// does (the emitted Go is gofmt-clean: TestEval_GoOutputIsGofmtClean).
func evalConstBlock(sb *strings.Builder, used map[string]bool, comment, prefix string, names []string) {
	ids := make([]string, len(names))
	width := 0
	for i, n := range names {
		ids[i] = evalIdent(used, prefix, n)
		width = max(width, len(ids[i]))
	}
	sb.WriteString("\n" + comment + "\nconst (\n")
	for i, n := range names {
		sb.WriteString("\t" + ids[i] + strings.Repeat(" ", width-len(ids[i])) + " = " + strconv.Quote(n) + "\n")
	}
	sb.WriteString(")\n")
}

// bundleGo is bundle.go: the embedding, New, and a constant per object
// and rule.
func (b *evalBuild) bundleGo(pkg string, objs []*evalObject) []byte {
	used := evalReserved()
	var sb strings.Builder
	sb.WriteString(b.goHeader() + "\n\npackage " + pkg + "\n\n")
	sb.WriteString("import _ \"embed\"\n\n")
	sb.WriteString("// bundleJSON is the model's expression document.\n//\n//go:embed bundle.json\nvar bundleJSON []byte\n\n")
	sb.WriteString("// New loads the model's bundle.\nfunc New() (*Evaluator, error) { return Load(bundleJSON) }\n")
	if len(objs) > 0 {
		names := make([]string, len(objs))
		for i, o := range objs {
			names[i] = o.Name
		}
		evalConstBlock(&sb, used, "// The model's objects, by qualified name.", "Object", names)
	}
	if len(b.flowList) > 0 {
		names := make([]string, len(b.flowList))
		for i, f := range b.flowList {
			names[i] = f.Name
		}
		evalConstBlock(&sb, used, "// The model's flows, by qualified name.", "Flow", names)
	}
	var rules []string
	seen := map[string]bool{}
	for _, o := range objs {
		for _, r := range o.Rules {
			if !seen[r.ID] {
				seen[r.ID] = true
				rules = append(rules, r.ID)
			}
		}
	}
	if len(rules) > 0 {
		evalConstBlock(&sb, used, "// The model's rules, by ID.", "Rule", rules)
	}
	return []byte(sb.String())
}

// evalTestBody is eval_test.go after its package clause: every rule case
// through TestRule (a case the evaluator does not support is skipped,
// saying why).
const evalTestBody = `

import (
	"fmt"
	"testing"
)

// TestRuleCases runs every rule case of the model through TestRule.
func TestRuleCases(t *testing.T) {
	ev, err := New()
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range ev.Cases() {
		t.Run(fmt.Sprintf("%d_%s", i+1, c.Rule), func(t *testing.T) {
			res, err := ev.TestRule(c.Rule, c.Payload)
			if err != nil {
				t.Fatal(err)
			}
			if res.Result == ResultUnsupported {
				t.Skipf("rule %s case %q: unsupported: %v", c.Rule, c.Name, res.Error)
			}
			if res.Result != c.Expect {
				t.Errorf("rule %s case %q expects %s but gives %s (%v)", c.Rule, c.Name, c.Expect, res.Result, res.Error)
			}
		})
	}
}

// TestMachineExamples replays every machine example (one step from a
// state on an event, with an empty state and payload) through Simulate:
// the outcome and state DomainForge gave.
func TestMachineExamples(t *testing.T) {
	ev, err := New()
	if err != nil {
		t.Fatal(err)
	}
	for i, x := range ev.MachineExamples() {
		t.Run(fmt.Sprintf("%d_%s_%s", i+1, x.Machine, x.Event), func(t *testing.T) {
			res, err := ev.Simulate(SimInput{Object: x.Object, Machine: x.Machine, From: x.From, Events: []SimEvent{{Name: x.Event}}})
			if xe, ok := err.(*Error); ok && xe.Kind == KindUnsupported {
				t.Skipf("%s %s: unsupported: %v", x.Object, x.Machine, xe)
			}
			if err != nil {
				t.Fatal(err)
			}
			st := res.Steps[0]
			for _, p := range st.Machines {
				if p.Reason == ReasonUnsupported {
					t.Skipf("%s %s from %s on %s: unsupported", x.Object, x.Machine, x.From, x.Event)
				}
			}
			if st.Outcome != x.Outcome || res.Final != x.To {
				t.Errorf("%s %s from %s on %s expects %s to %s but gives %s to %s", x.Object, x.Machine, x.From, x.Event, x.Outcome, x.To, st.Outcome, res.Final)
			}
		})
	}
}

// TestFlowExamples replays every flow example (a run with no inputs, or
// with an interruption before the first step) through RunFlow: the end
// DomainForge gave.
func TestFlowExamples(t *testing.T) {
	ev, err := New()
	if err != nil {
		t.Fatal(err)
	}
	for i, x := range ev.FlowExamples() {
		t.Run(fmt.Sprintf("%d_%s", i+1, x.Flow), func(t *testing.T) {
			in := FlowInput{Flow: x.Flow}
			if x.Interrupt > 0 {
				in.Interrupt = &FlowInterrupt{When: x.Interrupt, At: x.InterruptAt}
			}
			res, err := ev.RunFlow(in)
			if xe, ok := err.(*Error); ok && xe.Kind == KindUnsupported {
				t.Skipf("%s: unsupported: %v", x.Flow, xe)
			}
			if err != nil {
				t.Fatal(err)
			}
			if flowUnsupported(res) {
				t.Skipf("%s: a guard or effect is unsupported", x.Flow)
			}
			if res.Status != x.Status || res.At != x.At {
				t.Errorf("%s expects %s at %d but gives %s at %d", x.Flow, x.Status, x.At, res.Status, res.At)
			}
		})
	}
}

// flowUnsupported reports a run where the evaluator refused a guard or
// an effect.
func flowUnsupported(res FlowRun) bool {
	var ms []MachineStep
	for _, s := range res.Steps {
		ms = append(ms, s.Machines...)
		for _, p := range s.Instances {
			ms = append(ms, p.Machines...)
		}
		if s.Failure != nil {
			for _, d := range s.Failure.Deliveries {
				ms = append(ms, d.Machines...)
			}
		}
	}
	if res.Interruption != nil {
		for _, d := range res.Interruption.Deliveries {
			ms = append(ms, d.Machines...)
		}
	}
	for _, m := range ms {
		if m.Reason == ReasonUnsupported {
			return true
		}
	}
	return false
}
`
