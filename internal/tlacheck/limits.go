package tlacheck

import "time"

// Limits caps the input and the run. Every cap fails fast with
// CodeTooLarge (CodeTimeout for MaxTime), never by exhausting memory or
// time. The zero value of a field means its default (DefaultLimits).
type Limits struct {
	// Input.
	MaxSourceBytes int // one module's text
	MaxConfigBytes int // one .cfg's text
	MaxTokens      int // one module's tokens
	MaxStringBytes int // one string literal
	MaxNesting     int // expression nesting, comments' nesting, LET and LAMBDA depth
	MaxModules     int // modules loaded through EXTENDS, the main one included
	MaxDefinitions int // definitions over every module loaded

	// Run.
	MaxStates    int64         // distinct states found
	MaxMemory    int64         // bytes the stored states take, as counted
	MaxSetSize   int64         // elements of one set (or function) enumerated or built
	MaxCallDepth int           // nested operator calls (RECURSIVE) during one evaluation
	MaxEvalDepth int           // nested evaluation of any kind (calls times nesting): the stack's bound
	MaxTime      time.Duration // the run's time; 0: no cap
}

// DefaultLimits are the caps a zero Limits field takes.
func DefaultLimits() Limits {
	return Limits{
		MaxSourceBytes: 16 << 20,
		MaxConfigBytes: 1 << 20,
		MaxTokens:      4 << 20,
		MaxStringBytes: 64 << 10,
		MaxNesting:     256,
		MaxModules:     64,
		MaxDefinitions: 1 << 16,
		MaxStates:      50_000_000,
		MaxMemory:      8 << 30,
		MaxSetSize:     10_000_000,
		MaxCallDepth:   5_000,
		MaxEvalDepth:   100_000,
	}
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	set := func(v *int, def int) {
		if *v <= 0 {
			*v = def
		}
	}
	set(&l.MaxSourceBytes, d.MaxSourceBytes)
	set(&l.MaxConfigBytes, d.MaxConfigBytes)
	set(&l.MaxTokens, d.MaxTokens)
	set(&l.MaxStringBytes, d.MaxStringBytes)
	set(&l.MaxNesting, d.MaxNesting)
	set(&l.MaxModules, d.MaxModules)
	set(&l.MaxDefinitions, d.MaxDefinitions)
	set(&l.MaxCallDepth, d.MaxCallDepth)
	set(&l.MaxEvalDepth, d.MaxEvalDepth)
	if l.MaxStates <= 0 {
		l.MaxStates = d.MaxStates
	}
	// State ids are int32: no cap beyond them.
	l.MaxStates = min(l.MaxStates, 1<<31-1)
	if l.MaxMemory <= 0 {
		l.MaxMemory = d.MaxMemory
	}
	if l.MaxSetSize <= 0 {
		l.MaxSetSize = d.MaxSetSize
	}
	return l
}
