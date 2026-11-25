// Package contract defines the wire contract every DomainForge front end
// speaks: the JSON envelope, problems, and process exit codes. It is plain Go
// with no dependencies so the core, the CLI, the MCP server and the wasm build
// can all share it. The human-readable spec is docs/contract.md; keep the two
// in step.
package contract

import (
	"errors"
	"fmt"
)

// Exit codes are part of the public CLI contract. Never renumber them.
const (
	ExitOK          = 0  // success
	ExitInvalid     = 1  // the model has validation errors, or a check did not pass
	ExitUsage       = 2  // bad flags, arguments or unknown command
	ExitNotFound    = 3  // a named project, object or schema term does not exist
	ExitUnavailable = 4  // the schema database or the model is unavailable
	ExitConflict    = 5  // a write conflicts with existing state
	ExitInternal    = 70 // a bug in DomainForge (sysexits EX_SOFTWARE)
)

// Severity of a problem.
type Severity string

// Severities, from most to least serious.
const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
	SeverityInfo    Severity = "info"
)

// Problem is one actionable finding. Hint, when set, holds the exact command
// that fixes it.
type Problem struct {
	Code     string   `json:"code" jsonschema:"stable machine-readable problem code, e.g. db.not_installed"`
	Severity Severity `json:"severity" jsonschema:"error, warning or info"`
	Message  string   `json:"message" jsonschema:"human-readable description"`
	Location string   `json:"location,omitempty" jsonschema:"where the problem is, e.g. a file path or object reference"`
	Hint     string   `json:"hint,omitempty" jsonschema:"the exact command that fixes the problem"`
	URI      string   `json:"uri,omitempty" jsonschema:"the model element's meta URI, when the problem is about one; its fragment finds the element whatever its file and line are now"`
	Field    string   `json:"field,omitempty" jsonschema:"which part of the element the problem is about, as a path within it, when that matters: aggregate, event or failures/0/event (a flow step's)"`
}

// Envelope is the one JSON shape written to stdout for --json output and
// returned as MCP structured content. Data is null exactly when OK is false;
// Problems and Next are never null.
type Envelope[T any] struct {
	OK       bool      `json:"ok" jsonschema:"true when the operation succeeded"`
	Data     *T        `json:"data" jsonschema:"the operation's result; null when ok is false"`
	Problems []Problem `json:"problems" jsonschema:"problems found, possibly alongside a successful result"`
	Next     []string  `json:"next" jsonschema:"likely follow-up commands"`
}

// Success builds an ok envelope.
func Success[T any](data T, problems []Problem, next []string) Envelope[T] {
	return Envelope[T]{OK: true, Data: &data, Problems: nonNil(problems), Next: nonNil(next)}
}

// Failure builds a not-ok envelope carrying the error's problems.
func Failure[T any](err error) Envelope[T] {
	return Envelope[T]{OK: false, Data: nil, Problems: ProblemsOf(err), Next: []string{}}
}

func nonNil[S ~[]E, E any](s S) S {
	if s == nil {
		return S{}
	}
	return s
}

// Error is an operation failure that carries an exit code and the problems
// to report. Core operations return it; front ends render it.
type Error struct {
	Exit     int
	Problems []Problem
	Err      error // optional underlying cause, for logs only
}

func (e *Error) Error() string {
	if len(e.Problems) > 0 {
		return e.Problems[0].Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("exit status %d", e.Exit)
}

func (e *Error) Unwrap() error { return e.Err }

// Fail builds an *Error with a single error-severity problem.
func Fail(exit int, code, message, hint string) *Error {
	return &Error{Exit: exit, Problems: []Problem{{
		Code: code, Severity: SeverityError, Message: message, Hint: hint,
	}}}
}

// Problems is a failure with exit code exit and the problems probs.
func Problems(exit int, probs []Problem) *Error { return &Error{Exit: exit, Problems: probs} }

// CodeCancelled is the problem code of a command cancelled while it ran
// (the playground's Cancel, a context cancelled under an operation).
const CodeCancelled = "run.cancelled"

// Cancelled is a cancelled run: exit 4, never an internal error.
func Cancelled(err error) *Error {
	return &Error{Exit: ExitUnavailable, Err: err, Problems: []Problem{{
		Code: CodeCancelled, Severity: SeverityError, Message: "cancelled",
	}}}
}

// Usage builds a usage error (exit 2) from err.
func Usage(err error) *Error {
	return &Error{Exit: ExitUsage, Err: err, Problems: []Problem{{
		Code: "usage", Severity: SeverityError, Message: err.Error(),
		Hint: "domainforge --help",
	}}}
}

// ExitCode maps err to a process exit code. A nil error is ExitOK; an error
// that is not an *Error is a bug and maps to ExitInternal.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Exit
	}
	return ExitInternal
}

// ProblemsOf returns the problems carried by err, or a single internal-error
// problem when err is not an *Error.
func ProblemsOf(err error) []Problem {
	if err == nil {
		return []Problem{}
	}
	var e *Error
	if errors.As(err, &e) && len(e.Problems) > 0 {
		return e.Problems
	}
	return []Problem{{Code: "internal", Severity: SeverityError, Message: err.Error()}}
}

// CodesOf is the codes of ps, in order: never nil.
func CodesOf(ps []Problem) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Code)
	}
	return out
}
