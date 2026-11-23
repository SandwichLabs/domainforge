package tlacheck

import (
	"fmt"
	"slices"
	"strings"
)

// The parser: TLA+'s precedence table (Specifying Systems, table 6) as a
// Pratt parser, with the alignment rule of bulleted /\ and \/ lists. A
// bullet at column c starts a list whose items end at the first token at a
// column <= c; one at exactly c with the same bullet starts the next item.
// At the top level a token at column 1 ends a definition, so a definition
// never runs into the next one.

type parser struct {
	toks   []token
	i      int
	fences []int
	depth  int
	lim    Limits
	module string
}

// bail is how the parser stops: a panic of *Error, recovered by parse.
type bail struct{ err *Error }

func (p *parser) fail(code string, at Pos, format string, args ...any) {
	panic(bail{errAt(code, at, format, args...)})
}

func (p *parser) peek() token {
	t := p.toks[p.i]
	if n := len(p.fences); n > 0 && t.kind != tkEOF && t.pos.Col <= p.fences[n-1] {
		return token{kind: tkEOF, text: "", pos: t.pos}
	}
	return t
}

// peekAt looks k tokens ahead, ignoring fences (for lookahead only).
func (p *parser) peekAt(k int) token {
	if p.i+k >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[p.i+k]
}

func (p *parser) advance() token {
	t := p.peek()
	if t.kind != tkEOF {
		p.i++
	}
	return t
}

func (p *parser) isOp(s string) bool {
	t := p.peek()
	return t.kind == tkOp && t.text == s
}

func (p *parser) isKw(s string) bool {
	t := p.peek()
	return t.kind == tkKeyword && t.text == s
}

func describe(t token) string {
	switch t.kind {
	case tkEOF:
		return "the end of the expression"
	case tkStr:
		return fmt.Sprintf("the string %q", t.text)
	case tkSep:
		return "----"
	case tkEnd:
		return "===="
	}
	return fmt.Sprintf("%q", t.text)
}

func (p *parser) expectOp(s string) token {
	t := p.peek()
	if t.kind != tkOp || t.text != s {
		p.fail(CodeParse, t.pos, "expected %q, found %s", s, describe(t))
	}
	p.i++
	return t
}

func (p *parser) expectKw(s string) token {
	t := p.peek()
	if t.kind != tkKeyword || t.text != s {
		p.fail(CodeParse, t.pos, "expected %s, found %s", s, describe(t))
	}
	p.i++
	return t
}

func (p *parser) ident() token {
	t := p.peek()
	if t.kind != tkIdent {
		p.fail(CodeParse, t.pos, "expected a name, found %s", describe(t))
	}
	p.i++
	return t
}

func (p *parser) enter(at Pos) {
	p.depth++
	if p.depth > p.lim.MaxNesting {
		p.fail(CodeTooLarge, at, "expressions nested more than %d deep", p.lim.MaxNesting)
	}
}

func (p *parser) leave() { p.depth-- }

// parseModule parses one module's tokens; name is the module the file must
// hold.
func parseModule(name string, toks []token, lim Limits) (m *moduleAST, err error) {
	p := &parser{toks: toks, lim: lim, module: name}
	defer func() {
		if r := recover(); r != nil {
			b, ok := r.(bail)
			if !ok {
				panic(r)
			}
			m, err = nil, b.err
		}
	}()
	return p.module_(name), nil
}

func (p *parser) module_(name string) *moduleAST {
	// Text before the module header is ignored, as TLC does.
	start := -1
	for i := 0; i+1 < len(p.toks); i++ {
		if p.toks[i].kind == tkSep && p.toks[i+1].kind == tkKeyword && p.toks[i+1].text == "MODULE" {
			start = i
			break
		}
	}
	if start < 0 {
		p.fail(CodeParse, Pos{Module: name, Line: 1, Col: 1}, "no ---- MODULE %s ---- header", name)
	}
	p.i = start + 2
	nt := p.ident()
	if nt.text != name {
		p.fail(CodeParse, nt.pos, "the file holds module %s, not %s", nt.text, name)
	}
	if p.peek().kind != tkSep {
		p.fail(CodeParse, p.peek().pos, "expected ---- after MODULE %s", name)
	}
	p.i++
	m := &moduleAST{Name: name, P: nt.pos}
	if p.isKw("EXTENDS") {
		p.i++
		for {
			m.Extends = append(m.Extends, p.ident().text)
			if !p.isOp(",") {
				break
			}
			p.i++
		}
	}
	for {
		t := p.peek()
		switch {
		case t.kind == tkEnd:
			return m
		case t.kind == tkEOF:
			p.fail(CodeParse, t.pos, "module %s has no ==== end", name)
		case t.kind == tkSep:
			if p.peekAt(1).kind == tkKeyword && p.peekAt(1).text == "MODULE" {
				p.fail(CodeUnsupported, t.pos, "a module inside a module")
			}
			p.i++
		default:
			p.unit(m)
		}
	}
}

func (p *parser) unit(m *moduleAST) {
	t := p.peek()
	if t.kind == tkKeyword {
		switch t.text {
		case "CONSTANT", "CONSTANTS":
			p.i++
			m.Constants = append(m.Constants, p.declList(true)...)
			return
		case "VARIABLE", "VARIABLES":
			p.i++
			m.Variables = append(m.Variables, p.declList(false)...)
			return
		case "ASSUME", "ASSUMPTION":
			p.i++
			if p.peek().kind == tkIdent && p.peekAt(1).kind == tkOp && p.peekAt(1).text == "==" {
				p.i += 2
			}
			p.fences = append(p.fences, 1)
			m.Assumes = append(m.Assumes, p.expr(0))
			p.fences = p.fences[:len(p.fences)-1]
			return
		case "RECURSIVE":
			p.i++
			m.Recursive = append(m.Recursive, p.declList(true)...)
			return
		case "LOCAL", "INSTANCE", "AXIOM", "THEOREM", "LEMMA", "PROPOSITION", "COROLLARY", "PROOF", "USE", "HIDE":
			p.fail(CodeUnsupported, t.pos, "%s is outside the subset", t.text)
		}
	}
	if t.kind == tkIdent {
		d := p.def(m.Name, true)
		m.Defs = append(m.Defs, d)
		return
	}
	if t.kind == tkOp {
		p.fail(CodeUnsupported, t.pos, "user-defined prefix, infix and postfix operators (%s) are outside the subset", t.text)
	}
	p.fail(CodeParse, t.pos, "expected a definition, found %s", describe(t))
}

// declList reads "a, b(_, _), c" (arity only where allowed).
func (p *parser) declList(arity bool) []decl {
	var out []decl
	for {
		t := p.ident()
		d := decl{P: t.pos, Name: t.text}
		if arity && p.isOp("(") {
			p.i++
			for {
				p.expectOp("_")
				d.Arity++
				if !p.isOp(",") {
					break
				}
				p.i++
			}
			p.expectOp(")")
		}
		out = append(out, d)
		if !p.isOp(",") {
			return out
		}
		p.i++
	}
}

// def reads Name == e, Name(p, q) == e or f[x \in S] == e.
func (p *parser) def(module string, top bool) *Def {
	t := p.ident()
	d := &Def{P: t.pos, Name: t.text, Module: module}
	var fnBounds []Bound
	switch {
	case p.isOp("("):
		p.i++
		for {
			pt := p.ident()
			if p.isOp("(") {
				p.fail(CodeUnsupported, pt.pos, "operators as parameters (%s(_)) are outside the subset", pt.text)
			}
			d.Params = append(d.Params, pt.text)
			if !p.isOp(",") {
				break
			}
			p.i++
		}
		p.expectOp(")")
	case p.isOp("["):
		p.i++
		fnBounds = p.bounds()
		p.expectOp("]")
	}
	nt := p.peek()
	if nt.kind == tkOp && nt.text != "==" {
		p.fail(CodeUnsupported, nt.pos, "user-defined infix and postfix operators (%s) are outside the subset", nt.text)
	}
	p.expectOp("==")
	if p.isKw("INSTANCE") {
		p.fail(CodeUnsupported, p.peek().pos, "INSTANCE is outside the subset")
	}
	if top {
		p.fences = append(p.fences, 1)
	}
	body := p.expr(0)
	if top {
		p.fences = p.fences[:len(p.fences)-1]
	}
	if fnBounds != nil {
		body = &FuncCons{P: t.pos, Bounds: fnBounds, Body: body}
	}
	d.Body = body
	return d
}

// bounds reads "x, y \in S, z \in T".
func (p *parser) bounds() []Bound {
	var out []Bound
	for {
		if p.isOp("<<") {
			p.fail(CodeUnsupported, p.peek().pos, "tuples of bound names (<<x, y>> \\in S) are outside the subset")
		}
		var names []string
		for {
			names = append(names, p.ident().text)
			if !p.isOp(",") {
				break
			}
			p.i++
		}
		if !p.isOp(`\in`) {
			p.fail(CodeUnsupported, p.peek().pos, "unbounded quantifiers and binders (no \\in S) are outside the subset")
		}
		p.i++
		set := p.expr(0)
		out = append(out, Bound{Names: names, Set: set})
		if !p.isOp(",") {
			return out
		}
		p.i++
	}
}

type infix struct {
	op    string // canonical spelling
	prec  int
	assoc int // 0 none, 1 left, 2 junction
}

func infixOf(t token) (infix, bool) {
	if t.kind != tkOp {
		return infix{}, false
	}
	switch t.text {
	case "=>":
		return infix{"=>", 1, 0}, true
	case "<=>", `\equiv`:
		return infix{"<=>", 2, 0}, true
	case "~>", "-+->":
		return infix{t.text, 2, 0}, true
	case `/\`, `\land`:
		return infix{`/\`, 3, 2}, true
	case `\/`, `\lor`:
		return infix{`\/`, 3, 2}, true
	case "=":
		return infix{"=", 5, 0}, true
	case "/=", "#":
		return infix{"/=", 5, 0}, true
	case "<", ">", ">=", `\in`, `\notin`, `\subseteq`, `\subset`, `\supseteq`, `\supset`:
		return infix{t.text, 5, 0}, true
	case "<=", "=<", `\leq`:
		return infix{"<=", 5, 0}, true
	case `\geq`:
		return infix{">=", 5, 0}, true
	case `\prec`, `\preceq`, `\succ`, `\succeq`, `\ll`, `\gg`, `\sim`, `\simeq`, `\approx`, `\cong`,
		`\doteq`, `\asymp`, `\propto`, `\sqsubset`, `\sqsubseteq`, `\sqsupset`, `\sqsupseteq`, "|-", "-|", "|=", "=|", ":=", "::=":
		return infix{t.text, 5, 0}, true
	case "@@":
		return infix{"@@", 6, 1}, true
	case ":>", "<:":
		return infix{t.text, 7, 0}, true
	case `\cup`, `\union`:
		return infix{`\cup`, 8, 1}, true
	case `\cap`, `\intersect`:
		return infix{`\cap`, 8, 1}, true
	case `\`:
		return infix{`\`, 8, 0}, true
	case "..", "...":
		return infix{t.text, 9, 0}, true
	case "+", "++", `\oplus`:
		return infix{t.text, 10, 1}, true
	case `\X`, `\times`:
		return infix{`\X`, 10, 1}, true
	case "-", "--", `\ominus`, "%", "%%", "|", "||":
		return infix{t.text, 11, 1}, true
	case "*", "**", "/", "//", `\div`, `\o`, `\circ`, "&", "&&", `\cdot`, `\otimes`, `\oslash`, `\odot`, `\bigcirc`, `\bullet`, `\star`,
		"!!", "##", "$", "$$", "??", `\sqcap`, `\sqcup`, `\uplus`, `\wr`:
		op := t.text
		if op == `\circ` {
			op = `\o`
		}
		return infix{op, 13, 1}, true
	case "^", "^^":
		return infix{t.text, 14, 0}, true
	}
	return infix{}, false
}

func (p *parser) expr(min int) Expr {
	at := p.peek().pos
	p.enter(at)
	defer p.leave()
	lhs := p.prefix()
	junction := ""
	var chain *Junction // the chain of /\ or \/ this call builds
	for {
		t := p.peek()
		if e, ok := p.postfix(lhs, t, min); ok {
			lhs = e
			continue
		}
		in, ok := infixOf(t)
		if !ok || in.prec < min {
			return lhs
		}
		p.i++
		rhs := p.expr(in.prec + 1)
		switch in.assoc {
		case 2:
			if junction != "" && junction != in.op {
				p.fail(CodeParse, t.pos, "/\\ and \\/ mixed without parentheses")
			}
			junction = in.op
			if chain != nil && lhs == Expr(chain) {
				chain.Items = append(chain.Items, rhs)
			} else {
				chain = &Junction{P: lhs.pos(), Or: in.op == `\/`, Items: []Expr{lhs, rhs}}
				lhs = chain
			}
		case 1:
			lhs = &OpApp{P: t.pos, Op: in.op, Args: []Expr{lhs, rhs}}
		default:
			lhs = &OpApp{P: t.pos, Op: in.op, Args: []Expr{lhs, rhs}}
			if n, ok := infixOf(p.peek()); ok && n.prec == in.prec && n.assoc == 0 {
				p.fail(CodeParse, p.peek().pos, "%s and %s chained without parentheses", in.op, n.op)
			}
		}
	}
}

// postfix is x', f[a] and r.field, which bind tightest.
func (p *parser) postfix(lhs Expr, t token, min int) (Expr, bool) {
	if t.kind != tkOp {
		return nil, false
	}
	switch t.text {
	case "'":
		if 15 < min {
			return nil, false
		}
		p.i++
		return &OpApp{P: t.pos, Op: "'", Args: []Expr{lhs}}, true
	case "[":
		if 16 < min {
			return nil, false
		}
		p.i++
		args := p.exprList()
		p.expectOp("]")
		return &FuncApp{P: t.pos, Fn: lhs, Args: args}, true
	case ".":
		if 16 < min {
			return nil, false
		}
		p.i++
		return &FieldAcc{P: t.pos, Rec: lhs, Field: p.fieldName()}, true
	case "^+", "^*", "^#":
		p.fail(CodeUnsupported, t.pos, "the postfix operator %s is outside the subset", t.text)
	}
	return nil, false
}

// exprList reads "e, e, ...".
func (p *parser) exprList() []Expr {
	var out []Expr
	for {
		out = append(out, p.expr(0))
		if !p.isOp(",") {
			return out
		}
		p.i++
	}
}

// fieldName reads a record's field name (a keyword is one too: r.type).
func (p *parser) fieldName() string {
	f := p.peek()
	if f.kind != tkIdent && f.kind != tkKeyword {
		p.fail(CodeParse, f.pos, "expected a field name, found %s", describe(f))
	}
	p.i++
	return f.text
}

func (p *parser) prefix() Expr {
	t := p.peek()
	switch t.kind {
	case tkNum:
		p.i++
		return &NumLit{P: t.pos, V: t.num}
	case tkStr:
		p.i++
		return &StrLit{P: t.pos, V: t.text, val: Str(t.text)}
	case tkIdent:
		p.i++
		id := &Ident{P: t.pos, Name: t.text}
		if p.isOp("(") {
			p.i++
			for {
				if p.isKw("LAMBDA") {
					id.Args = append(id.Args, p.lambda())
				} else {
					id.Args = append(id.Args, (p.expr(0)))
				}
				if !p.isOp(",") {
					break
				}
				p.i++
			}
			p.expectOp(")")
		}
		return id
	case tkKeyword:
		return p.keyword(t)
	case tkOp:
		return p.prefixOp(t)
	}
	p.fail(CodeParse, t.pos, "expected an expression, found %s", describe(t))
	return nil
}

func (p *parser) keyword(t token) Expr {
	switch t.text {
	case "TRUE", "FALSE":
		p.i++
		return &BoolLit{P: t.pos, V: t.text == "TRUE"}
	case "BOOLEAN", "STRING":
		p.i++
		return &SetConst{P: t.pos, Name: t.text}
	case "IF":
		p.i++
		c := (p.expr(0))
		p.expectKw("THEN")
		a := (p.expr(0))
		p.expectKw("ELSE")
		b := (p.expr(0))
		return &IfExpr{P: t.pos, Cond: c, Then: a, Else: b}
	case "CASE":
		p.i++
		ce := &CaseExpr{P: t.pos}
		for {
			if p.isKw("OTHER") {
				p.i++
				p.expectOp("->")
				ce.Other = (p.expr(0))
				break
			}
			g := (p.expr(0))
			p.expectOp("->")
			v := (p.expr(0))
			ce.Arms = append(ce.Arms, CaseArm{Guard: g, Val: v})
			if !p.isOp("[]") {
				break
			}
			p.i++
		}
		return ce
	case "LET":
		p.i++
		le := &LetExpr{P: t.pos}
		for !p.isKw("IN") {
			nt := p.peek()
			switch {
			case nt.kind == tkKeyword && nt.text == "RECURSIVE":
				p.i++
				for _, d := range p.declList(true) {
					le.Defs = append(le.Defs, &Def{P: d.P, Name: d.Name, Recursive: true, Module: p.module, Params: make([]string, d.Arity)})
				}
			case nt.kind == tkIdent:
				d := p.def(p.module, false)
				d.Body = (d.Body)
				d.let = true
				le.Defs = append(le.Defs, d)
			default:
				p.fail(CodeParse, nt.pos, "expected a definition or IN in LET, found %s", describe(nt))
			}
		}
		p.i++
		le.Body = (p.expr(0))
		return le
	case "LAMBDA":
		p.fail(CodeUnsupported, t.pos, "LAMBDA outside an operator's argument")
	case "ENABLED", "UNCHANGED":
		p.i++
		return &OpApp{P: t.pos, Op: t.text, Args: []Expr{(p.expr(4))}}
	case "SUBSET", "UNION":
		p.i++
		return &OpApp{P: t.pos, Op: t.text, Args: []Expr{(p.expr(8))}}
	case "DOMAIN":
		p.i++
		return &OpApp{P: t.pos, Op: t.text, Args: []Expr{(p.expr(9))}}
	case "CHOOSE":
		p.fail(CodeUnsupported, t.pos, "CHOOSE is outside the subset")
	}
	p.fail(CodeParse, t.pos, "unexpected %s", t.text)
	return nil
}

func (p *parser) lambda() Expr {
	t := p.expectKw("LAMBDA")
	l := &Lambda{P: t.pos}
	for {
		l.Params = append(l.Params, p.ident().text)
		if !p.isOp(",") {
			break
		}
		p.i++
	}
	p.expectOp(":")
	l.Body = (p.expr(0))
	return l
}

func (p *parser) prefixOp(t token) Expr {
	switch t.text {
	case "(":
		p.i++
		e := (p.expr(0))
		p.expectOp(")")
		return e
	case "{":
		return p.set()
	case "<<":
		return p.tuple()
	case "[":
		return p.bracket()
	case `\A`, `\E`:
		p.i++
		q := &Quant{P: t.pos, All: t.text == `\A`}
		q.Bounds = p.bounds()
		p.expectOp(":")
		q.Body = (p.expr(0))
		return q
	case `\AA`, `\EE`:
		p.fail(CodeUnsupported, t.pos, "the temporal quantifier %s is outside the subset", t.text)
	case "~", `\lnot`, `\neg`:
		p.i++
		return &OpApp{P: t.pos, Op: "~", Args: []Expr{(p.expr(4))}}
	case "-":
		p.i++
		return &OpApp{P: t.pos, Op: "-.", Args: []Expr{(p.expr(12))}}
	case "[]", "<>":
		p.i++
		return &OpApp{P: t.pos, Op: t.text, Args: []Expr{(p.expr(4))}}
	case "WF_", "SF_":
		p.i++
		sub := p.subscript()
		p.expectOp("(")
		a := (p.expr(0))
		p.expectOp(")")
		return &Fair{P: t.pos, Strong: t.text == "SF_", Sub: sub, Action: a}
	case `/\`, `\/`, `\land`, `\lor`:
		return p.bullets(t)
	case "@":
		p.i++
		return &At{P: t.pos}
	}
	p.fail(CodeParse, t.pos, "expected an expression, found %s", describe(t))
	return nil
}

// bullets reads an aligned list of /\ or \/ items.
func (p *parser) bullets(first token) Expr {
	op := first.text
	switch op {
	case `\land`:
		op = `/\`
	case `\lor`:
		op = `\/`
	}
	col := first.pos.Col
	j := &Junction{P: first.pos, Or: op == `\/`}
	for {
		p.i++ // the bullet
		p.fences = append(p.fences, col)
		item := (p.expr(0))
		p.fences = p.fences[:len(p.fences)-1]
		j.Items = append(j.Items, item)
		t := p.peek()
		if t.kind != tkOp || t.pos.Col != col {
			break
		}
		same := t.text == op || (op == `/\` && t.text == `\land`) || (op == `\/` && t.text == `\lor`)
		if !same {
			break
		}
	}
	return j
}

// subscript is the v of [A]_v, <<A>>_v and WF_v(A): a name or a tuple.
func (p *parser) subscript() Expr {
	t := p.peek()
	if t.kind == tkIdent {
		p.i++
		return &Ident{P: t.pos, Name: t.text}
	}
	if t.kind == tkOp && t.text == "<<" {
		return p.tuple()
	}
	p.fail(CodeUnsupported, t.pos, "a subscript other than a name or a tuple")
	return nil
}

func (p *parser) set() Expr {
	t := p.expectOp("{")
	if p.isOp("}") {
		p.i++
		return &SetEnum{P: t.pos}
	}
	first := (p.expr(0))
	if p.isOp(":") {
		p.i++
		if in, ok := first.(*OpApp); ok && in.Op == `\in` {
			switch lhs := in.Args[0].(type) {
			case *Ident:
				if lhs.Args == nil {
					pred := (p.expr(0))
					p.expectOp("}")
					return &SetFilter{P: t.pos, Name: lhs.Name, Set: in.Args[1], Pred: pred}
				}
			case *TupleLit:
				p.fail(CodeUnsupported, lhs.P, "set filters over tuples ({<<x, y>> \\in S : P}) are outside the subset")
			}
		}
		bs := p.bounds()
		p.expectOp("}")
		return &SetMap{P: t.pos, Elem: first, Bounds: bs}
	}
	s := &SetEnum{P: t.pos, Elems: []Expr{first}}
	for p.isOp(",") {
		p.i++
		s.Elems = append(s.Elems, (p.expr(0)))
	}
	p.expectOp("}")
	return s
}

func (p *parser) tuple() Expr {
	t := p.expectOp("<<")
	tl := &TupleLit{P: t.pos}
	if !p.isOp(">>") {
		for {
			tl.Elems = append(tl.Elems, (p.expr(0)))
			if !p.isOp(",") {
				break
			}
			p.i++
		}
	}
	p.expectOp(">>")
	if p.isOp("_") {
		p.i++
		if len(tl.Elems) != 1 {
			p.fail(CodeParse, t.pos, "<<A>>_v takes one action")
		}
		return &AngleAction{P: t.pos, Action: tl.Elems[0], Sub: p.subscript()}
	}
	return tl
}

func (p *parser) bracket() Expr {
	t := p.expectOp("[")
	a, b := p.peekAt(0), p.peekAt(1)
	if a.kind == tkIdent || a.kind == tkKeyword {
		switch {
		case b.kind == tkOp && b.text == "|->":
			return p.recordLit(t)
		case b.kind == tkOp && b.text == ":":
			return p.recordSet(t)
		case a.kind == tkIdent && b.kind == tkOp && (b.text == `\in` || b.text == ","):
			fc := &FuncCons{P: t.pos}
			fc.Bounds = p.bounds()
			p.expectOp("|->")
			fc.Body = p.expr(0)
			p.expectOp("]")
			return fc
		}
	}
	if a.kind == tkOp && a.text == "<<" {
		p.refuseTupleBinder(a)
	}
	e := p.expr(0)
	switch {
	case p.isOp("->"):
		p.i++
		rng := p.expr(0)
		p.expectOp("]")
		return &FuncSet{P: t.pos, Dom: e, Rng: rng}
	case p.isKw("EXCEPT"):
		p.i++
		return p.except(t, e)
	case p.isOp("]"):
		p.i++
		if p.isOp("_") {
			p.i++
			return &BoxAction{P: t.pos, Action: e, Sub: p.subscript()}
		}
		p.fail(CodeParse, t.pos, "[e] is not an expression ([A]_v needs its subscript)")
	}
	p.fail(CodeParse, p.peek().pos, "expected ->, EXCEPT or ] in brackets, found %s", describe(p.peek()))
	return nil
}

func (p *parser) recordLit(t token) Expr {
	r := &RecordLit{P: t.pos}
	for {
		at := p.peek().pos
		name := p.fieldName()
		if slices.Contains(r.Names, name) {
			p.fail(CodeParse, at, "the field %s twice in a record", name)
		}
		p.expectOp("|->")
		r.Names = append(r.Names, name)
		r.Vals = append(r.Vals, p.expr(0))
		if !p.isOp(",") {
			break
		}
		p.i++
	}
	p.expectOp("]")
	order := make([]int, len(r.Names))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return strings.Compare(r.Names[a], r.Names[b]) })
	r.sorted = make([]string, len(r.Names))
	r.slot = make([]int, len(r.Names))
	for i, j := range order {
		r.sorted[i] = r.Names[j]
		r.slot[j] = i
	}
	return r
}

func (p *parser) recordSet(t token) Expr {
	r := &RecordSet{P: t.pos}
	for {
		at := p.peek().pos
		name := p.fieldName()
		if slices.Contains(r.Names, name) {
			p.fail(CodeParse, at, "the field %s twice in a set of records", name)
		}
		p.expectOp(":")
		r.Names = append(r.Names, name)
		r.Sets = append(r.Sets, p.expr(0))
		if !p.isOp(",") {
			break
		}
		p.i++
	}
	p.expectOp("]")
	return r
}

// refuseTupleBinder refuses [<<x, y>> \in S |-> e]: names and commas
// between << and >>, then \in.
func (p *parser) refuseTupleBinder(a token) {
	for k := p.i + 1; k < len(p.toks); k++ {
		tk := p.toks[k]
		switch {
		case tk.kind == tkIdent || tk.kind == tkOp && tk.text == ",":
			continue
		case tk.kind == tkOp && tk.text == ">>":
			if k+1 < len(p.toks) && p.toks[k+1].kind == tkOp && p.toks[k+1].text == `\in` {
				p.fail(CodeUnsupported, a.pos, "tuples of bound names ([<<x, y>> \\in S |-> e]) are outside the subset")
			}
		}
		return
	}
}

// except reads the clauses of [f EXCEPT !.a = e, ![i] = e2].
func (p *parser) except(t token, fn Expr) Expr {
	ex := &Except{P: t.pos, Fn: fn}
	for {
		p.expectOp("!")
		var u ExceptUpd
		for {
			if p.isOp(".") {
				p.i++
				u.Path = append(u.Path, ExceptStep{Field: p.fieldName()})
				continue
			}
			if !p.isOp("[") {
				break
			}
			bt := p.advance()
			idx := p.exprList()
			p.expectOp("]")
			var ix Expr = idx[0]
			if len(idx) > 1 {
				ix = &TupleLit{P: bt.pos, Elems: idx}
			}
			u.Path = append(u.Path, ExceptStep{Index: ix})
		}
		if len(u.Path) == 0 {
			p.fail(CodeParse, p.peek().pos, "expected .field or [index] after !")
		}
		p.expectOp("=")
		u.Val = p.expr(0)
		ex.Updates = append(ex.Updates, u)
		if !p.isOp(",") {
			break
		}
		p.i++
	}
	p.expectOp("]")
	return ex
}
