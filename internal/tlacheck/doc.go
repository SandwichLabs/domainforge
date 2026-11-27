// Package tlacheck is a model checker for the TLA+ DomainForge's tla target
// emits (issue #50): plain Go, CGO_ENABLED=0, building for GOOS=js, with no
// package-level state and no filesystem of its own (modules come through a
// Reader). It checks a specification the way TLC does, and is held to
// TLC's results on every generated module (internal/gen's
// TestTLA_GoCheckerAgreesWithTLC; scripts/tla-check.sh with
// TLA_CHECKER=both).
//
// The layers, each in its file:
//
//   - lex.go, parse.go: TLA+'s tokens and precedence, with the alignment
//     rule of bulleted /\ and \/ lists; resolve.go: EXTENDS, names,
//     definitions before use, levels; cfg.go: the .cfg.
//   - value.go, sets.go, fp.go: values with TLC's semantics (32-bit
//     integers, records and sequences as functions in one canonical form,
//     lazy sets that test membership without enumerating, 64-bit
//     fingerprints); builtins.go: Naturals, Integers, Sequences, FiniteSets.
//   - eval.go, action.go: expressions, and actions as TLC enumerates them
//     (the first x' = e assigns, x' \in S branches, UNCHANGED, ENABLED).
//   - check.go: setup, ASSUME, the checks; bfs.go: breadth-first search,
//     level synchronous over parallel workers whose successors are merged
//     in one fixed order (results do not depend on the workers), with
//     CONSTRAINT, invariants, shortest traces and caps; store.go: the
//     states as canonical byte encodings in a chunked arena, found by a
//     64-bit fingerprint every match of which is confirmed by bytes (no
//     collision merges two states); liveness.go: <>P under weak fairness
//     by strongly connected components, with no tableau.
//
// Anything outside the subset is refused by name (CodeUnsupported), never
// checked approximately; every input and every run is capped (Limits).
// docs/tla-checking.md, The Go checker, lists the subset, the semantics and
// the caps.
package tlacheck
