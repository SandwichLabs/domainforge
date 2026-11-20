//go:build !js

package tui

// rules are the set's entries.
func (e setEntry) rules() []ruleEntry {
	if e.o != nil {
		return objectRules(e.c, e.o)
	}
	var out []ruleEntry
	for _, o := range e.c.Objects {
		out = append(out, objectRules(e.c, o)...)
	}
	return out
}

// rwSets lists [1]'s rule sets: each context, then each of its objects
// that has a rule, a constrained field or a guard (those matching the
// filter, if any).
func (m *Model) rwSets() []setEntry {
	x := m.ruleIdx()
	var out []setEntry
	for _, i := range m.rwSetIDs() {
		out = append(out, x.sets[i])
	}
	return out
}
