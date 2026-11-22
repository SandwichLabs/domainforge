package expr

import (
	"fmt"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// Checker type-checks expressions and hands back CEL's checked AST, with
// the macro calls it expanded (all, exists, map…) recorded, for
// translators (the tla generation target reads it; it never evaluates).
// Its environment is NewScope's, so an expression checks here exactly as
// validate checks it.
type Checker struct {
	s *scope
}

// NewChecker builds a checker over the project's object types.
func NewChecker(objects map[string][]model.ExprField) (*Checker, error) {
	sc, err := Engine{}.NewScope(objects)
	if err != nil {
		return nil, err
	}
	s, ok := sc.(*scope)
	if !ok {
		return nil, fmt.Errorf("build the expression environment: unexpected scope %T", sc)
	}
	base, err := s.base.Extend(cel.EnableMacroCallTracking())
	if err != nil {
		return nil, fmt.Errorf("build the expression environment: %w", err)
	}
	return &Checker{s: &scope{base: base, objects: objects, envs: map[string]*cel.Env{}}}, nil
}

// Check type-checks src as a boolean expression over vars and returns its
// checked AST, or the issues that keep it from checking.
func (c *Checker) Check(vars []model.ExprVar, src string) (*ast.AST, []model.ExprIssue) {
	env, err := c.s.env(vars)
	if err != nil {
		return nil, []model.ExprIssue{{Message: err.Error()}}
	}
	checked, iss := env.Compile(src)
	if iss != nil && iss.Err() != nil {
		var out []model.ExprIssue
		for _, e := range iss.Errors() {
			out = append(out, model.ExprIssue{Message: e.Message, Line: e.Location.Line(), Column: e.Location.Column() + 1})
		}
		return nil, out
	}
	return checked.NativeRep(), nil
}
