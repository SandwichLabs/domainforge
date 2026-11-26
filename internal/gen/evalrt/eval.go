// Package evalrt is the Go runtime of DomainForge's eval generation
// target: it evaluates a model's rules and field constraints, lowered
// into an expression document (bundle.json), with no CEL and no
// DomainForge. Its results are defined as projections of what DomainForge
// says for the same input (docs/project-behaviour.md, Evaluating outside
// DomainForge): what it cannot evaluate exactly it calls unsupported,
// never a guess.
//
// The package uses the standard library only. The eval target writes its
// source files into a generated package, with this package clause
// replaced, beside the bundle and its embedding (docs/generation.md,
// eval).
package evalrt

import "fmt"

// Error kinds.
const (
	KindAbsent       = "absent"
	KindNoOverload   = "no_overload"
	KindOverflow     = "overflow"
	KindDivideByZero = "divide_by_zero"
	KindIndex        = "index"
	KindNoSuchKey    = "no_such_key"
	KindBadValue     = "bad_value"
	KindTooLarge     = "too_large"
	KindRange        = "range"
	KindScale        = "scale"
	KindTooCostly    = "too_costly"
	KindUnsupported  = "unsupported"
	KindTypeError    = "type_error"
)

// Error is an evaluation's error: a kind, and a message in this runtime's
// own words (not DomainForge's, nor cel-go's).
type Error struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Kind + ": " + e.Message }

func errorf(kind, format string, args ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// noOverload is an operator or function given values of types it does
// not take; an error among them is the result instead.
func noOverload(fn string, args ...Value) *Error {
	for _, a := range args {
		if e, ok := a.(*Error); ok {
			return e
		}
	}
	names := make([]string, len(args))
	for i, a := range args {
		names[i] = typeName(a)
	}
	return errorf(KindNoOverload, "no such overload: %s%v", fn, names)
}
