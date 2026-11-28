package contract_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// codeShape is a problem code: lower snake case words, dot separated.
var codeShape = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

// emitted is what the Go source emits as problem codes: literal codes,
// and the prefixes of codes built at run time ("machine.event_" + x),
// each with the file:line of one site.
type emitted struct {
	codes    map[string]string
	prefixes map[string]string
	// severities is what each code is seen emitted with, where a site
	// names the severity (contract.SeverityError …) beside the code, or
	// passes the code to a helper that gives it a fixed one.
	severities map[string]map[string]bool
	// defined is each code's constants (model.CodeExists), by code;
	// reexports is the constants defined as another package's
	// (CodeX = model.CodeX), each with its site.
	defined   map[string][]string
	reexports map[string]string
}

// scanner holds the parsed source and what a first pass learns of it.
type scanner struct {
	fset  *token.FileSet
	files []*ast.File
	// takes is the functions with a parameter that takes a code, by
	// package and name (contract.Fail): the parameters' indexes.
	takes map[string][]int
	// consts is the code constants by package and name (model.CodeX).
	consts map[string]string
	// helperSev is the severity a helper gives every code passed to it.
	helperSev map[string]string
	e         emitted
}

// isCodeName reports whether an identifier names a problem code: Code,
// code, CodeX, codeX or XCode.
func isCodeName(n string) bool {
	if n == "code" || n == "Code" || strings.HasPrefix(n, "Code") || strings.HasSuffix(n, "Code") {
		return true
	}
	return strings.HasPrefix(n, "code") && len(n) > 4 && n[4] >= 'A' && n[4] <= 'Z'
}

// severityOf is the severity x names (contract.SeverityError, or
// SeverityError in package contract), else "".
func severityOf(x ast.Expr) string {
	var n string
	switch v := x.(type) {
	case *ast.SelectorExpr:
		n = v.Sel.Name
	case *ast.Ident:
		n = v.Name
	}
	switch n {
	case "SeverityError", "SeverityWarning", "SeverityInfo":
		return strings.ToLower(strings.TrimPrefix(n, "Severity"))
	}
	return ""
}

// namesSeverity reports whether any of args names a severity.
func namesSeverity(args []ast.Expr) bool {
	for _, a := range args {
		if severityOf(a) != "" {
			return true
		}
	}
	return false
}

// scanCodes walks the non-test Go source under the roots.
func scanCodes(roots ...string) (emitted, error) {
	s := &scanner{fset: token.NewFileSet(), takes: map[string][]int{}, consts: map[string]string{},
		helperSev: map[string]string{"contract.Fail": "error"},
		e: emitted{codes: map[string]string{}, prefixes: map[string]string{}, severities: map[string]map[string]bool{},
			defined: map[string][]string{}, reexports: map[string]string{}}}
	for _, root := range roots {
		if err := filepath.WalkDir(root, s.parse); err != nil {
			return emitted{}, err
		}
	}
	for _, f := range s.files {
		s.learn(f)
	}
	for range 3 { // helpers that pass their code on to another helper
		for _, f := range s.files {
			for _, decl := range f.Decls {
				if fd, ok := decl.(*ast.FuncDecl); ok && fd.Body != nil {
					s.learnHelper(f.Name.Name, fd)
				}
			}
		}
	}
	for _, f := range s.files {
		pkg := f.Name.Name
		ast.Inspect(f, func(n ast.Node) bool { s.visit(pkg, n); return true })
	}
	return s.e, nil
}

func (s *scanner) parse(p string, d fs.DirEntry, err error) error {
	if err != nil {
		return err
	}
	if d.IsDir() {
		if d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		return nil
	}
	// The registry itself is no site that emits a code.
	if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || strings.HasSuffix(filepath.ToSlash(p), "internal/contract/codes.go") {
		return nil
	}
	f, err := parser.ParseFile(s.fset, p, nil, 0)
	if err != nil {
		return err
	}
	s.files = append(s.files, f)
	return nil
}

// learn records f's code parameters and code constants.
func (s *scanner) learn(f *ast.File) {
	pkg := f.Name.Name
	for _, decl := range f.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		i := 0
		for _, fld := range fd.Type.Params.List {
			if len(fld.Names) == 0 {
				i++
			}
			for _, n := range fld.Names {
				if isCodeName(n.Name) {
					s.takes[pkg+"."+fd.Name.Name] = append(s.takes[pkg+"."+fd.Name.Name], i)
				}
				i++
			}
		}
	}
	s.learnConsts(f)
}

// learnConsts records f's code constants.
func (s *scanner) learnConsts(f *ast.File) {
	pkg := f.Name.Name
	ast.Inspect(f, func(n ast.Node) bool {
		v, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for i, name := range v.Names {
			if i >= len(v.Values) || !isCodeName(name.Name) {
				continue
			}
			switch x := v.Values[i].(type) {
			case *ast.BasicLit:
				if c, err := strconv.Unquote(x.Value); err == nil && x.Kind == token.STRING {
					s.consts[pkg+"."+name.Name] = c
					if strings.Contains(c, ".") && codeShape.MatchString(c) {
						s.e.defined[c] = append(s.e.defined[c], pkg+"."+name.Name)
					}
				}
			case *ast.SelectorExpr:
				if _, ok := x.X.(*ast.Ident); ok && isCodeName(x.Sel.Name) {
					s.e.reexports[pkg+"."+name.Name] = s.fset.Position(x.Pos()).String()
				}
			}
		}
		return true
	})
}

// learnHelper records the severity a function with a code parameter
// gives it: a problem it builds of the parameter with a fixed severity,
// or a call that passes it to such a helper.
func (s *scanner) learnHelper(pkg string, fd *ast.FuncDecl) {
	self := pkg + "." + fd.Name.Name
	if len(s.takes[self]) == 0 {
		return
	}
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.CompositeLit:
			if sv := paramSeverity(v); sv != "" {
				s.helperSev[self] = sv
			}
		case *ast.CallExpr:
			name := s.callee(pkg, v)
			sv, ok := s.helperSev[name]
			if !ok || name == self {
				return true
			}
			for _, i := range s.takes[name] {
				if id, ok := argAt(v, i).(*ast.Ident); ok && isCodeName(id.Name) {
					s.helperSev[self] = sv
				}
			}
		}
		return true
	})
}

// paramSeverity is the fixed severity of a composite literal whose code
// is a code parameter, else "".
func paramSeverity(v *ast.CompositeLit) string {
	var isParam bool
	var sv string
	for _, el := range v.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		k, _ := kv.Key.(*ast.Ident)
		switch {
		case k == nil:
		case k.Name == "Severity":
			sv = severityOf(kv.Value)
		case isCodeName(k.Name):
			id, ok := kv.Value.(*ast.Ident)
			isParam = ok && isCodeName(id.Name)
		}
	}
	if isParam {
		return sv
	}
	return ""
}

func argAt(c *ast.CallExpr, i int) ast.Expr {
	if i < len(c.Args) {
		return c.Args[i]
	}
	return nil
}

// callee is the key (pkg.Func) of the function a call calls: a
// package's (contract.Fail) when the selector names one with a code
// parameter, else the calling package's function or method.
func (s *scanner) callee(pkg string, c *ast.CallExpr) string {
	switch fn := c.Fun.(type) {
	case *ast.Ident:
		return pkg + "." + fn.Name
	case *ast.SelectorExpr:
		if x, ok := fn.X.(*ast.Ident); ok {
			if _, ok := s.takes[x.Name+"."+fn.Sel.Name]; ok {
				return x.Name + "." + fn.Sel.Name
			}
		}
		return pkg + "." + fn.Sel.Name
	}
	return ""
}

// visit records the codes a node emits.
func (s *scanner) visit(pkg string, n ast.Node) {
	switch v := n.(type) {
	case *ast.ValueSpec:
		for i, name := range v.Names {
			if isCodeName(name.Name) && i < len(v.Values) {
				s.add(v.Values[i])
			}
		}
	case *ast.KeyValueExpr:
		if k, ok := v.Key.(*ast.Ident); ok && isCodeName(k.Name) {
			s.add(v.Value)
		}
	case *ast.CompositeLit:
		for _, el := range v.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				if k, ok := kv.Key.(*ast.Ident); ok && isCodeName(k.Name) {
					s.seen(pkg, kv.Value, v.Elts)
				}
			}
		}
	case *ast.AssignStmt:
		for i, l := range v.Lhs {
			if id, ok := l.(*ast.Ident); ok && isCodeName(id.Name) && len(v.Rhs) == len(v.Lhs) {
				s.add(v.Rhs[i])
			}
		}
	case *ast.CallExpr:
		s.visitCall(pkg, v)
	}
}

// visitCall records the codes a call passes to a code parameter.
func (s *scanner) visitCall(pkg string, v *ast.CallExpr) {
	name := s.callee(pkg, v)
	sv, fixed := s.helperSev[name]
	fixed = fixed && !namesSeverity(v.Args)
	for _, i := range s.takes[name] {
		a := argAt(v, i)
		if a == nil {
			continue
		}
		s.add(a)
		s.seen(pkg, a, v.Args)
		if fixed {
			s.seen(pkg, a, []ast.Expr{ast.NewIdent("Severity" + strings.ToUpper(sv[:1]) + sv[1:])})
		}
	}
}

// add records x as a code, or as a code's prefix ("machine.event_" + x).
func (s *scanner) add(x ast.Expr) {
	switch v := x.(type) {
	case *ast.BasicLit:
		if c, err := strconv.Unquote(v.Value); v.Kind == token.STRING && err == nil && codeShape.MatchString(c) {
			if _, ok := s.e.codes[c]; !ok {
				s.e.codes[c] = s.fset.Position(v.Pos()).String()
			}
		}
	case *ast.BinaryExpr:
		l := v
		for {
			ll, ok := l.X.(*ast.BinaryExpr)
			if !ok {
				break
			}
			l = ll
		}
		if b, ok := l.X.(*ast.BasicLit); ok && b.Kind == token.STRING && v.Op == token.ADD {
			if p, err := strconv.Unquote(b.Value); err == nil && p != "" {
				if _, ok := s.e.prefixes[p]; !ok {
					s.e.prefixes[p] = s.fset.Position(b.Pos()).String()
				}
			}
		}
	}
}

// seen records the severity named among a site's expressions for the
// code x (a literal or a code constant).
func (s *scanner) seen(pkg string, x ast.Expr, site []ast.Expr) {
	var c string
	switch v := x.(type) {
	case *ast.BasicLit:
		c, _ = strconv.Unquote(v.Value)
	case *ast.Ident:
		c = s.consts[pkg+"."+v.Name]
	case *ast.SelectorExpr:
		if id, ok := v.X.(*ast.Ident); ok {
			c = s.consts[id.Name+"."+v.Sel.Name]
		}
	}
	if c == "" {
		return
	}
	for _, y := range site {
		if kv, ok := y.(*ast.KeyValueExpr); ok {
			y = kv.Value
		}
		if sv := severityOf(y); sv != "" {
			if s.e.severities[c] == nil {
				s.e.severities[c] = map[string]bool{}
			}
			s.e.severities[c][sv] = true
		}
	}
}
