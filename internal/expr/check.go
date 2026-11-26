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
	checked, issues := compileSrc(env, src, nil)
	if issues != nil {
		return nil, issues
	}
	return checked.NativeRep(), nil
}

// CheckValue type-checks src as a value assignable to a field of type
// want, exactly as CompileValue checks an effect (the decimal rules with
// want as the root's expected type, assignability, the growth functions
// refused, the program built), and returns its checked AST.
func (c *Checker) CheckValue(vars []model.ExprVar, src string, want model.ExprType) (*ast.AST, []model.ExprIssue) {
	env, err := c.s.env(vars)
	if err != nil {
		return nil, []model.ExprIssue{{Message: err.Error()}}
	}
	checked, issues := checkSrc(env, src, valueCheck(want), "an effect", celType(want))
	if issues != nil {
		return nil, issues
	}
	// As compile: what CompileValue cannot build a program for, CheckValue
	// refuses too.
	if _, err := program(env, checked); err != nil {
		return nil, []model.ExprIssue{{Message: err.Error()}}
	}
	return checked.NativeRep(), nil
}
