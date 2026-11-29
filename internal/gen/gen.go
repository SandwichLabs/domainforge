// Package gen generates OpenAPI 3.1 and JSON Schema 2020-12 from a project
// model (docs/generation.md), with a trace from every line
// of the output back to the model element it came from.
//
// The package is plain Go and builds for GOOS=js. It never touches the
// filesystem: Generate returns files in memory, and Plan compares them with
// what a model.FS holds (core writes them, through the Files seam).
// Generation is deterministic: no timestamps, no identities and no build
// information in the bytes but the eval bundle's DomainForge version (no
// commit, no date), so a second run of one binary changes nothing.
package gen

import (
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// File is one generated file: its bytes and its trace.
type File struct {
	Path   string
	Target string
	Data   []byte
	// TLA is set on the tla target's modules and .cfgs: the model element
	// the module comes from and what its results can be trusted for.
	TLA *TLAModule
	r   rendered
}

// TLAModule is what a tla module's header says of its results, as data
// (docs/generation.md, TLA+): a check that holds is trustworthy only in a
// module with no unknowns and no inexact effects, and, when Bounded, only
// if its INVARIANT InBounds holds; witnesses and liveness there are
// optimistic.
type TLAModule struct {
	Module   string  // the module's name (the file's base name)
	Source   *Source // the machine, flow or object it models
	Unknowns int     // unknown booleans standing for what is not translated
	Inexact  int     // effects not exactly TLA+, taking any value of their field's domain
	Bounded  bool    // effects may leave the bounds: CONSTRAINT InBounds
	Notes    []string
	// Checks are the INVARIANTs and PROPERTYs its .cfg and .witness.cfg
	// name, in their order.
	Checks []TLACheck
	// Derived are checks no .cfg names, whose verdict gen check derives
	// from others (a rules module's Satisfiable_All over several parts).
	Derived []TLADerived
	// Splits are a rules module's rules worth splitting when a check of
	// it is past the checker's caps (tla_split.go).
	Splits []TLASplit
}

// TLASplit is a rule whose top-level && conjuncts read fields no other
// conjunct or rule reads together: as separate rules they would be more
// parts of the state space (docs/tla-checking.md, A rule to split).
type TLASplit struct {
	Rule      string // the rule's ID
	Conjuncts int    // its top-level conjuncts that read a top-level field
}

// TLADerived is a witness reached exactly when every check it is Of is
// reached: a rules module's Satisfiable_All, every rule at once, over
// parts with disjoint fields (docs/generation.md).
type TLADerived struct {
	Name   string
	Of     []string
	Source *Source
	// Unchecked, when set, is why the check has no verdict: a group past
	// the record cap, checked rule by rule (tla.group_unchecked).
	Unchecked string
}

// TLACheck is one check a tla module's .cfg names.
type TLACheck struct {
	Name    string  // TypeOK, Reachable_Paid
	Kind    string  // invariant or property
	Witness bool    // in the .witness.cfg: a check that should be violated, showing a state reachable
	Config  string  // the .cfg's path
	Source  *Source // the element it checks
}

// Lines is how many lines the file has.
func (f *File) Lines() int { return len(f.r.lines) }

// Line returns the JSON pointer of the most specific value on line n
// (1-based) and the source it comes from; ok is false outside the file.
func (f *File) Line(n int) (ptr string, src *Source, ok bool) {
	if n < 1 || n > len(f.r.lines) {
		return "", nil, false
	}
	return f.r.pointers[n-1], f.r.lines[n-1], true
}

// Pointer returns the source of the value at a JSON pointer ("" is the
// root), and the first line it is written on.
func (f *File) Pointer(ptr string) (src *Source, line int, ok bool) {
	src, ok = f.r.at[ptr]
	if !ok {
		return nil, 0, false
	}
	// A list item's mapping starts on its first key's line.
	line = slices.IndexFunc(f.r.pointers, func(p string) bool { return p == ptr || strings.HasPrefix(p, ptr+"/") }) + 1
	return src, line, true
}

// Output is a generation's files and findings: what the targets could not
// express, or express only as an extension (gen.* problems).
type Output struct {
	Files    []*File
	Findings []contract.Problem
	// Configs are the targets as they ran: PlanRun removes a stale file
	// only where its target writes now.
	Configs []*Config
	// TLARefused are the tla modules the target does not write (gen check
	// reports each as not checked).
	TLARefused []TLARefusal
	// Failed are the targets whose run failed, each with an error finding
	// saying why: such a target writes nothing (its files are removed),
	// the run exits 1 after writing the rest, and it is never up to date
	// (the eval target under strict, with an expression it refuses).
	Failed []string
}

// Generate runs each configured target on p (all of them, enabled or not:
// the caller picks). p should be validated first: generation is total, and
// a model with errors still generates, with findings for what it skipped.
// An error is a bug: two values or two files generated under one name.
func Generate(p *model.Project, cfgs []*Config) (out *Output, err error) {
	return generateWith(p, cfgs, rulesOpts{})
}

// rulesOpts are the tla rules modules' test switches (never package
// state): plain writes them as before groups and narrowing (the pin of
// TestTLA_PlainRulesModulesArePinned, and the fuzzer's before), and
// mutate breaks narrowing one way, for the fuzzer's self-test.
type rulesOpts struct {
	plain  bool
	mutate rulesMutation
}

// rulesMutation is one way to break narrowing (tests only).
type rulesMutation int

const (
	mutateNone         rulesMutation = iota
	mutateKOne                       // k is always 1
	mutateNoBounds                   // the bounds are not constants
	mutateArithmetic                 // arithmetic does not make a class wide
	mutateCounts                     // a count meeting a field does not make a class wide
	mutateOnePart                    // k is one part's, not the largest
	mutateNoListFactor               // a list's elements count once
)

func generateWith(p *model.Project, cfgs []*Config, opts rulesOpts) (out *Output, err error) {
	defer func() {
		if r := recover(); r != nil {
			k, ok := r.(duplicateKey)
			if !ok {
				panic(r)
			}
			out, err = nil, contract.Fail(contract.ExitInternal, "internal",
				fmt.Sprintf("generating wrote %q twice in one document; this is a bug in DomainForge", string(k)), "")
		}
	}()
	g := newGenerator(p)
	g.rules = opts
	out = &Output{Configs: cfgs}
	for _, cfg := range cfgs {
		out.Files = append(out.Files, cfg.Target.generate(g, cfg)...)
	}
	slices.SortFunc(out.Files, func(a, b *File) int { return strings.Compare(a.Path, b.Path) })
	seen := map[string]bool{}
	for _, f := range out.Files {
		if k := strings.ToLower(f.Path); seen[k] {
			return nil, contract.Fail(contract.ExitInternal, "internal",
				fmt.Sprintf("generating made %s twice; this is a bug in DomainForge", f.Path), "")
		} else {
			seen[k] = true
		}
	}
	out.Findings = g.findings
	out.TLARefused = g.tlaRefused
	out.Failed = g.failed
	return out, nil
}

// generator holds what every target shares: the model, its resolution, one
// Source per element, schema names and the findings so far.
type generator struct {
	p       *model.Project
	r       *model.Resolution
	src     *sources
	objects []objRef // every object a schema is generated for, in model order
	// imported are the imported objects this project embeds (and those
	// they embed), inlined in both schema targets with this project's
	// settings (docs/generation.md, Imports).
	imported []*model.Object
	names    map[*model.Object]string
	findings []contract.Problem
	seen     map[string]bool
	// tlaInfo and recursive are the tla target's, built on first use.
	tlaInfo   *tlaInfo
	recursive map[*model.Object]bool
	// reads are the fields each object's guards read (guardsRead).
	reads   map[*model.Object]map[string]bool
	tlaCap  int       // a module's byte cap (tests); 0 is tlaMaxModule
	docsCap int       // a docs page's byte cap (tests); 0 is docsMaxPage
	evalCap int       // the eval bundle's byte cap (tests); 0 is evalMaxFile
	rules   rulesOpts // the rules modules' test switches
	// tlaRefused are the tla modules not written, by name.
	tlaRefused []TLARefusal
	// failed are the targets whose run failed (Output.Failed).
	failed []string
}

// TLARefusal is a tla module the target does not write: its name, the
// element, and the finding that says why.
type TLARefusal struct {
	Module  string
	Source  *Source
	Code    string
	Message string
}

type objRef struct {
	c *model.Context
	o *model.Object
}

func newGenerator(p *model.Project) *generator {
	g := &generator{p: p, r: model.Resolve(p), src: newSources(p), names: map[*model.Object]string{}, seen: map[string]bool{}}
	g.src.r = g.r
	count := map[string]int{}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if o.Kind == model.KindService {
				continue // behaviour, not data: no schema
			}
			g.objects = append(g.objects, objRef{c, o})
			count[o.Name]++
		}
	}
	// A name two contexts share is qualified by its context (OrderingMoney),
	// so schema names, files and operation IDs stay unique. Names are
	// allocated through one set, compared ignoring case (file names on
	// macOS): unique names first, then the qualified ones, which take a
	// number when an object already has that name (PaymentsMoney2).
	used := map[string]bool{}
	for _, x := range g.objects {
		if count[x.o.Name] == 1 && !used[strings.ToLower(x.o.Name)] {
			g.names[x.o] = x.o.Name
			used[strings.ToLower(x.o.Name)] = true
		}
	}
	for _, x := range g.objects {
		if g.names[x.o] == "" {
			g.names[x.o] = allocate(used, x.c.Name+x.o.Name)
		}
	}
	// Imported objects take their import's name first (RLTOMoney), after
	// every local name, so a project without imports names nothing anew.
	g.imported = model.EmbeddedImports(p, g.r)
	for _, o := range g.imported {
		g.names[o] = allocate(used, g.r.ImportOf(o).Name+o.Name)
	}
	return g
}

// allocate takes name from used, or name2, name3… when it is taken
// (ignoring case).
func allocate(used map[string]bool, name string) string {
	out := name
	for i := 2; used[strings.ToLower(out)]; i++ {
		out = fmt.Sprintf("%s%d", name, i)
	}
	used[strings.ToLower(out)] = true
	return out
}

// find records a finding once (by code, element and message).
func (g *generator) find(code string, sev contract.Severity, src *Source, msg string) {
	p := contract.Problem{Code: code, Severity: sev, Message: msg}
	if src != nil {
		p.URI = src.URI
		p.Location = src.File
		if src.Line > 0 {
			p.Location = posLoc(model.Pos{File: src.File, Line: src.Line})
		}
		if lbl := strings.SplitN(src.Label, " ", 2); len(lbl) == 2 {
			p.Location += " (" + lbl[1] + ")"
		}
	}
	key := code + "\x00" + p.URI + "\x00" + msg
	if g.seen[key] {
		return
	}
	g.seen[key] = true
	g.findings = append(g.findings, p)
}

// header is the note every generated file carries: it is generated, from
// which model, and how to regenerate it.
func header(p *model.Project, target string) string {
	return "Generated by DomainForge from the model " + model.URIScheme + p.Namespace +
		". Do not edit: change the model and run `domainforge gen " + target + "`."
}

func (g *generator) file(path, target string, r rendered) *File {
	return &File{Path: path, Target: target, Data: r.data, r: r}
}

// withComment prepends YAML comment lines to r, traced to src.
func withComment(r rendered, src *Source, lines ...string) rendered {
	e := newEmitter()
	for _, l := range lines {
		e.line(src, "", "# "+l)
	}
	e.buf.Write(r.data)
	e.lines = append(e.lines, r.lines...)
	e.pointers = append(e.pointers, r.pointers...)
	e.at = r.at
	return e.done()
}
