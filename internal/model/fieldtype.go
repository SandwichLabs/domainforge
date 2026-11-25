package model

import (
	"fmt"
	"slices"
	"strings"
)

// Primitives lists the primitive field types.
func Primitives() []string {
	return []string{
		"string", "text", "integer", "number", "decimal", "boolean",
		"date", "datetime", "duration", "uuid", "uri", "email",
	}
}

// IsPrimitive reports whether name is a primitive field type.
func IsPrimitive(name string) bool { return slices.Contains(Primitives(), name) }

// FieldType is a parsed field type:
//
//	string                a primitive
//	Money                 an object of the same context, embedded
//	Ordering.Money        an object of another context, embedded
//	ref Customer          holds a Customer's identity
//	RLTO:Leasing.Money    an object of an import (always Context.Object)
//	list T                a list of any of the above
type FieldType struct {
	List      bool   // list T
	Ref       bool   // ref X
	Primitive string // set for a primitive; Context and Name are then empty
	Import    string // the import's name, for an imported object
	Context   string // the qualifying context name, when written
	Name      string // the object name
}

// Target is the object as written, qualified when it was: the key a
// reference has in meta.refs. It is "" for a primitive.
func (t FieldType) Target() string {
	if t.Import != "" {
		return t.Import + ":" + t.Context + "." + t.Name
	}
	if t.Context != "" {
		return t.Context + "." + t.Name
	}
	return t.Name
}

// String writes the type back in its canonical form.
func (t FieldType) String() string {
	var parts []string
	if t.List {
		parts = append(parts, "list")
	}
	if t.Ref {
		parts = append(parts, "ref")
	}
	if t.Primitive != "" {
		parts = append(parts, t.Primitive)
	} else {
		parts = append(parts, t.Target())
	}
	return strings.Join(parts, " ")
}

// ParseType parses a field type. It checks only the form; whether an object
// name exists is resolution's job.
func ParseType(s string) (FieldType, error) {
	var t FieldType
	toks := strings.Fields(s)
	if len(toks) > 0 && toks[0] == "list" {
		t.List, toks = true, toks[1:]
	}
	if len(toks) > 0 && toks[0] == "ref" {
		t.Ref, toks = true, toks[1:]
	}
	if len(toks) != 1 {
		return FieldType{}, fmt.Errorf("type %q is not a primitive, an object name, ref X or list T", s)
	}
	name := toks[0]
	if IsPrimitive(name) {
		if t.Ref {
			return FieldType{}, fmt.Errorf("type %q: ref needs an object, not the primitive %s", s, name)
		}
		t.Primitive = name
		return t, nil
	}
	if imp, rest, found := strings.Cut(name, ":"); found {
		ctx, obj, qualified := strings.Cut(rest, ".")
		if !IsIdentifier(imp) || !qualified || !IsIdentifier(ctx) || !IsIdentifier(obj) {
			return FieldType{}, fmt.Errorf("type %q: %s is not an imported object's name (Import:Context.Object)", s, name)
		}
		t.Import, t.Context, t.Name = imp, ctx, obj
		return t, nil
	}
	ctx, obj, qualified := strings.Cut(name, ".")
	if !qualified {
		ctx, obj = "", name
	}
	if (qualified && !IsIdentifier(ctx)) || !IsIdentifier(obj) {
		return FieldType{}, fmt.Errorf("type %q: %s is not an object name", s, name)
	}
	t.Context, t.Name = ctx, obj
	return t, nil
}

// setTarget sets the object a type names from a target as Target writes
// it (Import:Context.Object, Context.Object or Object).
func (t *FieldType) setTarget(target string) {
	t.Import = ""
	if imp, rest, ok := SplitImport(target); ok {
		t.Import, target = imp, rest
	}
	t.Context, t.Name, _ = cutQualified(target)
}
