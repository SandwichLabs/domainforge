package tlacheck

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// mod wraps definitions in a module M extending the standard modules.
func mod(body string) string {
	return "---- MODULE M ----\nEXTENDS Integers, Sequences, FiniteSets\n" + body + "\n====\n"
}

func readerOf(mods map[string]string) Reader {
	return func(name string) ([]byte, error) {
		if src, ok := mods[name]; ok {
			return []byte(src), nil
		}
		return nil, fmt.Errorf("no module %s: %w", name, fs.ErrNotExist)
	}
}

func loadSrc(src string, lim Limits) (*Spec, error) {
	return Load("M", readerOf(map[string]string{"M": src}), lim)
}

// evalConst evaluates a constant expression in module M (with extra
// definitions before it).
func evalConst(defs, expr string, lim Limits) (v Value, err error) {
	sp, err := loadSrc(mod(defs+"\nE == "+expr), lim)
	if err != nil {
		return nil, err
	}
	m := newMachine(sp, lim.withDefaults(), time.Now)
	defer func() {
		if x := recover(); x != nil {
			p, ok := x.(evalPanic)
			if !ok {
				panic(x)
			}
			v, err = nil, p.err
		}
	}()
	return m.eval(&Ident{Name: "E", ref: ref{kind: refDef, def: sp.defs["E"]}}, nil), nil
}

// checkSrc model-checks module M's text with a .cfg's text.
func checkSrc(t *testing.T, src, cfg string, opts Options) (*Result, error) {
	t.Helper()
	sp, err := loadSrc(src, opts.Limits)
	if err != nil {
		return nil, err
	}
	c, err := ParseConfig("M.cfg", []byte(cfg), opts.Limits)
	if err != nil {
		return nil, err
	}
	return Check(sp, c, opts)
}

func requireCode(t *testing.T, err error, code string, msgAndArgs ...any) {
	t.Helper()
	require.Error(t, err, msgAndArgs...)
	require.Equal(t, code, CodeOf(err), append([]any{"%v"}, err)...)
}

// sexpr prints a parsed expression as an s-expression, for the parser's
// tests.
func sexpr(e Expr) string {
	switch e := e.(type) {
	case *Ident:
		if e.Args == nil {
			return e.Name
		}
		return sList(e.Name, e.Args...)
	case *NumLit:
		return fmt.Sprint(e.V)
	case *StrLit:
		return fmt.Sprintf("%q", e.V)
	case *BoolLit:
		if e.V {
			return "TRUE"
		}
		return "FALSE"
	case *SetConst:
		return e.Name
	case *OpApp:
		return sList(e.Op, e.Args...)
	case *Junction:
		op := `/\`
		if e.Or {
			op = `\/`
		}
		return sList(op, e.Items...)
	case *IfExpr:
		return sList("IF", e.Cond, e.Then, e.Else)
	case *SetEnum:
		return sList("set", e.Elems...)
	case *TupleLit:
		return sList("tuple", e.Elems...)
	case *FuncSet:
		return sList("->", e.Dom, e.Rng)
	case *At:
		return "@"
	case *FuncApp:
		return sList("apply", append([]Expr{e.Fn}, e.Args...)...)
	case *FieldAcc:
		return "(. " + sexpr(e.Rec) + " " + e.Field + ")"
	case *Lambda:
		return "(LAMBDA " + strings.Join(e.Params, ",") + " " + sexpr(e.Body) + ")"
	case *BoxAction:
		return sList("[]_", e.Action, e.Sub)
	case *AngleAction:
		return sList("<<>>_", e.Action, e.Sub)
	case *Fair:
		return sList("WF_", e.Sub, e.Action)
	}
	return sexprBinders(e)
}

func sList(head string, es ...Expr) string {
	parts := []string{head}
	for _, x := range es {
		parts = append(parts, sexpr(x))
	}
	return "(" + strings.Join(parts, " ") + ")"
}

func sBounds(bs []Bound) string {
	var parts []string
	for _, b := range bs {
		parts = append(parts, strings.Join(b.Names, ",")+" "+sexpr(b.Set))
	}
	return "[" + strings.Join(parts, "; ") + "]"
}

func sPairs(names []string, sep string, vals []Expr) string {
	var parts []string
	for i, n := range names {
		parts = append(parts, n+sep+sexpr(vals[i]))
	}
	return strings.Join(parts, " ")
}

func sexprBinders(e Expr) string {
	switch e := e.(type) {
	case *CaseExpr:
		var arms []string
		for _, a := range e.Arms {
			arms = append(arms, sexpr(a.Guard)+" -> "+sexpr(a.Val))
		}
		if e.Other != nil {
			arms = append(arms, "OTHER -> "+sexpr(e.Other))
		}
		return "(CASE " + strings.Join(arms, " [] ") + ")"
	case *LetExpr:
		var defs []string
		for _, d := range e.Defs {
			defs = append(defs, d.Name+" == "+sexpr(d.Body))
		}
		return "(LET " + strings.Join(defs, "; ") + " IN " + sexpr(e.Body) + ")"
	case *Quant:
		q := `\E`
		if e.All {
			q = `\A`
		}
		return "(" + q + " " + sBounds(e.Bounds) + " " + sexpr(e.Body) + ")"
	case *SetFilter:
		return "(filter " + e.Name + " " + sexpr(e.Set) + " " + sexpr(e.Pred) + ")"
	case *SetMap:
		return "(map " + sexpr(e.Elem) + " " + sBounds(e.Bounds) + ")"
	case *RecordLit:
		return "(record " + sPairs(e.Names, "=", e.Vals) + ")"
	case *RecordSet:
		return "(recordset " + sPairs(e.Names, ":", e.Sets) + ")"
	case *FuncCons:
		return "(fn " + sBounds(e.Bounds) + " " + sexpr(e.Body) + ")"
	case *Except:
		var parts []string
		for _, u := range e.Updates {
			p := "!"
			for _, s := range u.Path {
				if s.Index == nil {
					p += "." + s.Field
				} else {
					p += "[" + sexpr(s.Index) + "]"
				}
			}
			parts = append(parts, p+"="+sexpr(u.Val))
		}
		return "(except " + sexpr(e.Fn) + " " + strings.Join(parts, " ") + ")"
	}
	return fmt.Sprintf("?%T", e)
}

// parseDef parses module M's text and returns definition name's body.
func parseDef(t *testing.T, body, name string) (Expr, error) {
	t.Helper()
	toks, err := lex("M", mod(body), DefaultLimits())
	if err != nil {
		return nil, err
	}
	m, err := parseModule("M", toks, DefaultLimits())
	if err != nil {
		return nil, err
	}
	for _, d := range m.Defs {
		if d.Name == name {
			return d.Body, nil
		}
	}
	t.Fatalf("no definition %s", name)
	return nil, nil
}
