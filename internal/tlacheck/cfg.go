package tlacheck

// The TLC configuration file (.cfg) of the subset: CONSTANT(S) with
// "C = value" (integers, strings, booleans, model values and sets of them)
// and "C <- Def", SPECIFICATION, or INIT and NEXT, INVARIANT(S),
// PROPERTY(IES), CONSTRAINT(S) and CHECK_DEADLOCK. SYMMETRY, VIEW, ALIAS,
// ACTION_CONSTRAINT and POSTCONDITION are refused by name.

// Config is a parsed .cfg.
type Config struct {
	Constants     []CfgConstant
	Spec          string
	Init, Next    string
	Invariants    []string
	Properties    []string
	Constraints   []string
	CheckDeadlock bool // TLC's default: on
}

// CfgConstant is one assignment: Name = Value, or Name <- Subst.
type CfgConstant struct {
	P     Pos
	Name  string
	Value *CfgValue
	Subst string
}

// CfgValue is a value a .cfg can write.
type CfgValue struct {
	Kind  string // "int", "string", "bool", "model", "set"
	Int   int64
	Str   string // a string, or a model value's name
	Bool  bool
	Elems []*CfgValue
}

// ParseConfig parses a .cfg's text; name is for positions.
func ParseConfig(name string, src []byte, lim Limits) (*Config, error) {
	lim = lim.withDefaults()
	if len(src) > lim.MaxConfigBytes {
		return nil, errf(CodeTooLarge, "%s is %d bytes, over the cap of %d", name, len(src), lim.MaxConfigBytes)
	}
	toks, err := lex(name, string(src), lim)
	if err != nil {
		return nil, err
	}
	c := &Config{CheckDeadlock: true}
	p := &cfgParser{toks: toks, name: name}
	if err := p.parse(c, lim); err != nil {
		return nil, err
	}
	return c, nil
}

type cfgParser struct {
	toks []token
	i    int
	name string
}

func (p *cfgParser) peek() token { return p.toks[p.i] }
func (p *cfgParser) next() token {
	t := p.toks[p.i]
	if t.kind != tkEOF {
		p.i++
	}
	return t
}

func section(t token) string {
	if t.kind != tkIdent && t.kind != tkKeyword {
		return ""
	}
	switch t.text {
	case "CONSTANT", "CONSTANTS", "INIT", "NEXT", "SPECIFICATION", "INVARIANT", "INVARIANTS",
		"PROPERTY", "PROPERTIES", "CONSTRAINT", "CONSTRAINTS", "ACTION_CONSTRAINT",
		"ACTION_CONSTRAINTS", "SYMMETRY", "VIEW", "ALIAS", "POSTCONDITION", "CHECK_DEADLOCK":
		return t.text
	}
	return ""
}

func (p *cfgParser) parse(c *Config, lim Limits) error {
	for {
		t := p.next()
		if t.kind == tkEOF {
			return nil
		}
		sec := section(t)
		var err error
		switch sec {
		case "":
			return errAt(CodeConfig, t.pos, "expected a .cfg keyword (CONSTANTS, SPECIFICATION, INVARIANT, ...), found %s", describe(t))
		case "SYMMETRY", "VIEW", "ALIAS", "ACTION_CONSTRAINT", "ACTION_CONSTRAINTS", "POSTCONDITION":
			return errAt(CodeUnsupported, t.pos, "%s is outside the subset", sec)
		case "CHECK_DEADLOCK":
			v := p.next()
			if v.kind != tkKeyword || (v.text != "TRUE" && v.text != "FALSE") {
				return errAt(CodeConfig, v.pos, "CHECK_DEADLOCK takes TRUE or FALSE")
			}
			c.CheckDeadlock = v.text == "TRUE"
		case "CONSTANT", "CONSTANTS":
			err = p.constants(c, lim)
		default:
			err = p.names(c, t, sec)
		}
		if err != nil {
			return err
		}
	}
}

func (p *cfgParser) constants(c *Config, lim Limits) error {
	for p.peek().kind == tkIdent && section(p.peek()) == "" {
		n := p.next()
		op := p.next()
		switch {
		case op.kind == tkOp && op.text == "=":
			v, err := p.value(0, lim)
			if err != nil {
				return err
			}
			c.Constants = append(c.Constants, CfgConstant{P: n.pos, Name: n.text, Value: v})
		case op.kind == tkOp && op.text == "<-":
			s := p.next()
			if s.kind == tkOp && s.text == "[" {
				return errAt(CodeUnsupported, s.pos, "a substitution from another module (<- [M] D) is outside the subset")
			}
			if s.kind != tkIdent {
				return errAt(CodeConfig, s.pos, "expected a definition's name after <-, found %s", describe(s))
			}
			c.Constants = append(c.Constants, CfgConstant{P: n.pos, Name: n.text, Subst: s.text})
		default:
			return errAt(CodeConfig, op.pos, "expected = or <- after %s, found %s", n.text, describe(op))
		}
		if p.peek().kind == tkOp && p.peek().text == "," {
			p.next()
		}
	}
	return nil
}

func (p *cfgParser) names(c *Config, t token, sec string) error {
	var names []string
	for p.peek().kind == tkIdent && section(p.peek()) == "" {
		names = append(names, p.next().text)
	}
	if len(names) == 0 {
		return errAt(CodeConfig, t.pos, "%s names nothing", sec)
	}
	one := func(dst *string) error {
		if len(names) != 1 || *dst != "" {
			return errAt(CodeConfig, t.pos, "%s names one definition, once", sec)
		}
		*dst = names[0]
		return nil
	}
	switch sec {
	case "INIT":
		return one(&c.Init)
	case "NEXT":
		return one(&c.Next)
	case "SPECIFICATION":
		return one(&c.Spec)
	case "INVARIANT", "INVARIANTS":
		c.Invariants = append(c.Invariants, names...)
	case "PROPERTY", "PROPERTIES":
		c.Properties = append(c.Properties, names...)
	case "CONSTRAINT", "CONSTRAINTS":
		c.Constraints = append(c.Constraints, names...)
	}
	return nil
}

func (p *cfgParser) value(depth int, lim Limits) (*CfgValue, error) {
	if depth > lim.MaxNesting {
		return nil, errAt(CodeTooLarge, p.peek().pos, "values nested more than %d deep", lim.MaxNesting)
	}
	t := p.next()
	switch {
	case t.kind == tkNum:
		return &CfgValue{Kind: "int", Int: t.num}, nil
	case t.kind == tkOp && t.text == "-" && p.peek().kind == tkNum:
		n := p.next()
		return &CfgValue{Kind: "int", Int: -n.num}, nil
	case t.kind == tkStr:
		return &CfgValue{Kind: "string", Str: t.text}, nil
	case t.kind == tkKeyword && (t.text == "TRUE" || t.text == "FALSE"):
		return &CfgValue{Kind: "bool", Bool: t.text == "TRUE"}, nil
	case t.kind == tkIdent && section(t) == "":
		return &CfgValue{Kind: "model", Str: t.text}, nil
	case t.kind == tkOp && t.text == "{":
		v := &CfgValue{Kind: "set"}
		if p.peek().kind == tkOp && p.peek().text == "}" {
			p.next()
			return v, nil
		}
		for {
			e, err := p.value(depth+1, lim)
			if err != nil {
				return nil, err
			}
			v.Elems = append(v.Elems, e)
			sep := p.next()
			if sep.kind == tkOp && sep.text == "}" {
				return v, nil
			}
			if sep.kind != tkOp || sep.text != "," {
				return nil, errAt(CodeConfig, sep.pos, "expected , or } in a set, found %s", describe(sep))
			}
		}
	}
	return nil, errAt(CodeConfig, t.pos, "expected a value (a number, a string, TRUE, FALSE, a model value or a set), found %s", describe(t))
}

func (v *CfgValue) value() Value {
	switch v.Kind {
	case "int":
		return checkInt(v.Int)
	case "string":
		return Str(v.Str)
	case "bool":
		return Bool(v.Bool)
	case "model":
		return Model(v.Str)
	}
	vs := make([]Value, len(v.Elems))
	for i, e := range v.Elems {
		vs[i] = e.value()
	}
	return newSet(vs)
}
