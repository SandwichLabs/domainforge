package contract_test

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// constDef is one package-level code constant: CodeX = "area.name".
type constDef struct {
	name  string          // CodeX
	dir   string          // its package's directory
	at    string          // file:line
	build constraint.Expr // its file's build constraint with the file name's GOOS/GOARCH; nil when none
}

// constScan is the code constants under some roots: each code's
// definitions, and each re-export (a code constant defined as another:
// CodeX = model.CodeX, CodeX = CodeY, pkg.CodeX + "").
type constScan struct {
	defs      map[string][]constDef
	reexports []string
}

// scanConstants reads the non-test Go files under roots (testdata and dot
// directories skipped, internal/contract/codes.go, the registry, too).
func scanConstants(roots ...string) (constScan, error) {
	cs := constScan{defs: map[string][]constDef{}}
	fset := token.NewFileSet()
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p != root && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || strings.HasSuffix(filepath.ToSlash(p), "internal/contract/codes.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, p, nil, 0)
			if err != nil {
				return err
			}
			build, err := fileConstraint(p)
			if err != nil {
				return err
			}
			cs.learn(fset, f, filepath.Dir(p), build)
			return nil
		})
		if err != nil {
			return constScan{}, err
		}
	}
	return cs, nil
}

func (cs *constScan) learn(fset *token.FileSet, f *ast.File, dir string, build constraint.Expr) {
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || (gd.Tok != token.CONST && gd.Tok != token.VAR) {
			continue
		}
		for _, spec := range gd.Specs {
			if v, ok := spec.(*ast.ValueSpec); ok {
				cs.learnSpec(fset, v, dir, build)
			}
		}
	}
}

// learnSpec records one package-level declaration's code constants.
func (cs *constScan) learnSpec(fset *token.FileSet, v *ast.ValueSpec, dir string, build constraint.Expr) {
	for i, name := range v.Names {
		if i >= len(v.Values) || !isCodeName(name.Name) {
			continue
		}
		at := fset.Position(name.Pos()).String()
		if c, ok := stringConst(v.Values[i]); ok {
			if strings.Contains(c, ".") && codeShape.MatchString(c) {
				cs.defs[c] = append(cs.defs[c], constDef{name: name.Name, dir: dir, at: at, build: build})
			}
			continue
		}
		if namesCodeConst(v.Values[i]) {
			cs.reexports = append(cs.reexports, name.Name+" ("+at+")")
		}
	}
}

// stringConst is x's value when x is a string literal or a sum of them.
func stringConst(x ast.Expr) (string, bool) {
	switch v := x.(type) {
	case *ast.BasicLit:
		if v.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(v.Value)
		return s, err == nil
	case *ast.ParenExpr:
		return stringConst(v.X)
	case *ast.BinaryExpr:
		if v.Op != token.ADD {
			return "", false
		}
		a, ok1 := stringConst(v.X)
		b, ok2 := stringConst(v.Y)
		return a + b, ok1 && ok2
	}
	return "", false
}

// namesCodeConst reports whether x refers to a code constant: CodeY,
// pkg.CodeY, inside any expression.
func namesCodeConst(x ast.Expr) bool {
	found := false
	ast.Inspect(x, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.SelectorExpr:
			found = found || isCodeName(v.Sel.Name)
			return false
		case *ast.Ident:
			found = found || isCodeName(v.Name)
		}
		return !found
	})
	return found
}

// knownOS and knownArch are the GOOS and GOARCH values a file name's
// suffix implies (go/build's lists); unixOS the ones the unix tag holds.
var (
	knownOS   = strings.Fields("aix android darwin dragonfly freebsd hurd illumos ios js linux nacl netbsd openbsd plan9 solaris wasip1 windows zos")
	knownArch = strings.Fields("386 amd64 amd64p32 arm arm64 loong64 mips mipsle mips64 mips64le ppc64 ppc64le riscv64 s390x wasm")
	unixOS    = strings.Fields("aix android darwin dragonfly freebsd hurd illumos ios linux netbsd openbsd solaris")
)

// fileConstraint is p's //go:build line ANDed with the GOOS and GOARCH its
// name implies (x_js.go, x_linux_amd64.go); nil when it has neither.
func fileConstraint(p string) (constraint.Expr, error) {
	fh, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	var x constraint.Expr
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(l, "package ") {
			break
		}
		if constraint.IsGoBuild(l) {
			if x, err = constraint.Parse(l); err != nil {
				return nil, fmt.Errorf("%s: %w", p, err)
			}
		}
	}
	parts := strings.Split(strings.TrimSuffix(filepath.Base(p), ".go"), "_")
	and := func(tag string) {
		if x == nil {
			x = &constraint.TagExpr{Tag: tag}
		} else {
			x = &constraint.AndExpr{X: x, Y: &constraint.TagExpr{Tag: tag}}
		}
	}
	if n := len(parts); n > 1 {
		last := parts[n-1]
		switch {
		case slices.Contains(knownOS, last):
			and(last)
		case slices.Contains(knownArch, last):
			and(last)
			if n > 2 && slices.Contains(knownOS, parts[n-2]) {
				and(parts[n-2])
			}
		}
	}
	return x, nil
}

// exclusive reports whether no build satisfies both a and b: no
// assignment of their tags with at most one GOOS and one GOARCH, and unix
// set exactly when the GOOS is a unix one, makes both true.
func exclusive(a, b constraint.Expr) bool {
	if a == nil || b == nil {
		return false
	}
	seen := map[string]bool{}
	collect := func(tag string) bool { seen[tag] = true; return true }
	a.Eval(collect)
	b.Eval(collect)
	tags := make([]string, 0, len(seen))
	for t := range seen {
		tags = append(tags, t)
	}
	sort.Strings(tags)
	if len(tags) > 16 {
		return false // too many to try: count them as overlapping
	}
	for mask := range 1 << len(tags) {
		on := func(tag string) bool {
			i := slices.Index(tags, tag)
			return i >= 0 && mask&(1<<i) != 0
		}
		oses, arches, unixOn := 0, 0, false
		for _, t := range tags {
			if !on(t) {
				continue
			}
			switch {
			case slices.Contains(knownOS, t):
				oses++
				unixOn = unixOn || slices.Contains(unixOS, t)
			case slices.Contains(knownArch, t):
				arches++
			}
		}
		if oses > 1 || arches > 1 || (oses == 1 && on("unix") != unixOn) {
			continue
		}
		if a.Eval(on) && b.Eval(on) {
			return false
		}
	}
	return true
}

// problems are the codes defined more than once (two packages, or two
// constants in files one build can hold together) and the re-exports.
func (cs constScan) problems() []string {
	var out []string
	for code, defs := range cs.defs {
		for i := range defs {
			for j := i + 1; j < len(defs); j++ {
				a, b := defs[i], defs[j]
				if a.dir == b.dir && exclusive(a.build, b.build) {
					continue // one build holds one of them
				}
				out = append(out, fmt.Sprintf("%s is defined twice: %s (%s) and %s (%s)", code, a.name, a.at, b.name, b.at))
			}
		}
	}
	for _, r := range cs.reexports {
		out = append(out, r+" re-exports another code constant: use that one")
	}
	sort.Strings(out)
	return out
}

// A code has at most one constant, and none is defined as another
// (docs/contract.md, Problems: where a code's constant goes).
func TestCodes_OneConstant(t *testing.T) {
	cs, err := scanConstants("../../internal", "../../cmd", "../../tools")
	require.NoError(t, err)
	require.NotEmpty(t, cs.defs["model.exists"], "the scan finds the code constants")
	assert.Empty(t, cs.problems(), "keep one constant per code, in the package nearest to every one that emits it")
}

// The check's own cases: packages are told apart by directory, files no
// one build holds together may each define a code, and an alias in any
// form is a re-export.
func TestCodes_OneConstantCases(t *testing.T) {
	write := func(t *testing.T, root string, files map[string]string) {
		t.Helper()
		for p, src := range files {
			require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(root, p), []byte(src), 0o644))
		}
	}
	for name, c := range map[string]struct {
		files map[string]string
		want  []string // substrings, one per problem
	}{
		"two main packages in two directories": {map[string]string{
			"a/main.go": "package main\n\nconst CodeX = \"x.y\"\n",
			"b/main.go": "package main\n\nconst CodeZ = \"x.z\"\n",
		}, nil},
		"one code in two main packages": {map[string]string{
			"a/main.go": "package main\n\nconst CodeX = \"x.y\"\n",
			"b/main.go": "package main\n\nconst CodeX = \"x.y\"\n",
		}, []string{"x.y is defined twice"}},
		"js and not js": {map[string]string{
			"p/foo_js.go":    "package p\n\nconst CodeX = \"x.y\"\n",
			"p/foo_other.go": "//go:build !js\n\npackage p\n\nconst CodeX = \"x.y\"\n",
		}, nil},
		"linux and darwin by file name": {map[string]string{
			"p/foo_linux.go":  "package p\n\nconst CodeX = \"x.y\"\n",
			"p/foo_darwin.go": "package p\n\nconst CodeX = \"x.y\"\n",
		}, nil},
		"unix and linux overlap": {map[string]string{
			"p/a.go":         "//go:build unix\n\npackage p\n\nconst CodeX = \"x.y\"\n",
			"p/foo_linux.go": "package p\n\nconst CodeY = \"x.y\"\n",
		}, []string{"x.y is defined twice"}},
		"two names in one package": {map[string]string{
			"p/a.go": "package p\n\nconst (\n\tCodeX = \"x.y\"\n\tCodeY = \"x.\" + \"y\"\n)\n",
		}, []string{"x.y is defined twice"}},
		"aliases": {map[string]string{
			"p/a.go": "package p\n\nimport \"m/q\"\n\nconst (\n\tCodeA = \"x.a\"\n\tCodeB = CodeA\n\tCodeC = q.CodeX + \"\"\n\tCodeD = q.CodeX\n)\n",
		}, []string{"CodeB", "CodeC", "CodeD"}},
		"a local var is no constant": {map[string]string{
			"p/a.go": "package p\n\nconst CodeA = \"x.a\"\n\nfunc f() string {\n\tvar code = CodeA\n\treturn code\n}\n",
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, c.files)
			cs, err := scanConstants(root)
			require.NoError(t, err)
			got := cs.problems()
			require.Len(t, got, len(c.want), "%v", got)
			for i, w := range c.want {
				assert.Contains(t, got[i], w)
			}
		})
	}
}
