package model

import (
	"time"
)

// valueShape is where a value's declared type makes a timestamp a date
// (docs/contract.md, Dates and other values): a date itself, a list's
// elements, an embedded object's fields. nil is no declared date anywhere
// below (a timestamp there is a datetime).
type valueShape struct {
	date   bool
	elem   *valueShape
	fields map[string]*valueShape
}

// maxShapeDepth caps embedded objects inside one another (a cycle is
// invalid, and refused elsewhere; this only bounds the walk).
const maxShapeDepth = 32

// objectShape is the shape of o's values, nil when o has no date at any
// depth.
func objectShape(r *Resolution, o *Object) *valueShape {
	return objectShapeAt(r, o, 0)
}

func objectShapeAt(r *Resolution, o *Object, depth int) *valueShape {
	if o == nil || depth > maxShapeDepth {
		return nil
	}
	var sh *valueShape
	for _, f := range o.Fields {
		t, err := ParseType(f.Type)
		if err != nil {
			continue
		}
		if fs := typeShape(r, o, t, depth); fs != nil {
			if sh == nil {
				sh = &valueShape{fields: map[string]*valueShape{}}
			}
			sh.fields[f.Name] = fs
		}
	}
	return sh
}

func typeShape(r *Resolution, owner *Object, t FieldType, depth int) *valueShape {
	var inner *valueShape
	switch {
	case t.Primitive == "date":
		inner = &valueShape{date: true}
	case t.Primitive == "" && !t.Ref && r != nil:
		inner = objectShapeAt(r, r.Object(owner, t.Target()), depth+1)
	}
	if inner == nil || !t.List {
		return inner
	}
	return &valueShape{elem: inner}
}

// shapedValue is v in its PayloadValue form, by sh.
func shapedValue(v any, sh *valueShape) any {
	if sh == nil {
		return PayloadValue(v)
	}
	switch x := v.(type) {
	case time.Time:
		if sh.date {
			return x.UTC().Format(time.DateOnly)
		}
	case []any:
		if sh.elem != nil {
			out := make([]any, len(x))
			for i, e := range x {
				out[i] = shapedValue(e, sh.elem)
			}
			return out
		}
	case map[string]any:
		if sh.fields != nil {
			out := make(map[string]any, len(x))
			for k, e := range x {
				out[k] = shapedValue(e, sh.fields[k])
			}
			return out
		}
	}
	return PayloadValue(v)
}

// field is the shape of a mapping's key k (nil for none).
func (sh *valueShape) field(k string) *valueShape {
	if sh == nil || sh.fields == nil {
		return nil
	}
	return sh.fields[k]
}
