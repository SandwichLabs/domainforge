package tlacheck

import (
	"errors"
	"fmt"
)

// Problem codes of the errors the checker returns (docs/contract.md,
// Problems). Each is the code of a run that checked nothing trustworthy.
const (
	// CodeParse: a module or .cfg that does not lex, parse or resolve (an
	// unknown name, a name defined twice, a wrong number of arguments).
	CodeParse = "tla.parse"
	// CodeUnsupported: a construct outside the subset (docs/generation.md,
	// The Go checker), refused by name, never checked approximately.
	CodeUnsupported = "tla.unsupported"
	// CodeConfig: a .cfg that names what the module does not declare, or
	// leaves a constant without a value.
	CodeConfig = "tla.config"
	// CodeModuleNotFound: an EXTENDS of a module the resolver does not have.
	CodeModuleNotFound = "tla.extends_not_found"
	// CodeAssume: an ASSUME that is false (or not a boolean).
	CodeAssume = "tla.assume_false"
	// CodeEval: an evaluation error TLC would stop on: values of different
	// kinds compared, a function applied outside its domain, a record
	// without the field, a division by zero, a successor not completely
	// specified, an infinite set enumerated.
	CodeEval = "tla.eval"
	// CodeOverflow: an integer past TLC's 32 bits (-2^31 to 2^31-1).
	CodeOverflow = "tla.overflow"
	// CodeTooLarge: a cap on the input (size, nesting, tokens, modules) or
	// on the run (states, memory, a set's size, recursion) was reached.
	CodeTooLarge = "tla.too_large"
	// CodeTimeout: the run's time cap was reached.
	CodeTimeout = "tla.timeout"
	// CodeCanceled: the run's context was canceled (Options.Context).
	CodeCanceled = "tla.cancelled"
	// CodeDeadlock: a reachable state with no successor while the .cfg
	// checks deadlock (TLC's default; CHECK_DEADLOCK FALSE turns it off).
	CodeDeadlock = "tla.deadlock"
	// CodeNoState: the specification has no initial state in the model, so
	// a check would hold vacuously.
	CodeNoState = "tla.no_initial_state"
)

// Error is what every failure of the checker is: a problem code, a message
// and, when known, where in which module.
type Error struct {
	Code    string
	Message string
	Module  string
	Line    int
	Col     int
	// Space marks a CodeTooLarge whose cause is the size of the state
	// space: its distinct states, their memory or one set's size (not an
	// input's size, nesting, tokens, definitions or actions). A model that
	// is smaller reaches fewer of them.
	Space bool
}

func (e *Error) Error() string {
	if e.Module != "" && e.Line > 0 {
		return fmt.Sprintf("%s: line %d, col %d of module %s: %s", e.Code, e.Line, e.Col, e.Module, e.Message)
	}
	return e.Code + ": " + e.Message
}

// CodeOf returns the problem code of err, or "" when it is no *Error.
func CodeOf(err error) string {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Code
	}
	return ""
}

func errf(code string, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// errSpace is a CodeTooLarge from the size of the state space (Space).
func errSpace(format string, args ...any) *Error {
	e := errf(CodeTooLarge, format, args...)
	e.Space = true
	return e
}

// IsSpaceCap reports whether err is a cap on the size of the state space
// (distinct states, memory, one set's size).
func IsSpaceCap(err error) bool {
	e, ok := errors.AsType[*Error](err)
	return ok && e.Space
}

func errAt(code string, p Pos, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Module: p.Module, Line: p.Line, Col: p.Col}
}

// Pos is a position in a module: 1-based line and column (in runes).
type Pos struct {
	Module string
	Line   int
	Col    int
}

func (p Pos) String() string {
	return fmt.Sprintf("line %d, col %d of module %s", p.Line, p.Col, p.Module)
}
