package core

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

// InProcessJSON is data's JSON with the in-process fields added: the
// fields tagged json:"-" that front ends calling core in process read
// (FileChange.Old/New, GenFile.Hunks/Data/FullDiff), each under the name
// its inproc tag gives, next to its struct's JSON fields. The playground's
// bridge returns it beside stdout when a run asks for it, since the page
// cannot call core in process. Bytes are base64, as encoding/json writes
// them; a nil field is left out.
func InProcessJSON(data any) ([]byte, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("encode the data: %w", err)
	}
	var tree any
	if err := json.Unmarshal(b, &tree); err != nil {
		return nil, fmt.Errorf("decode the data: %w", err)
	}
	if err := addInProcess(reflect.ValueOf(data), tree); err != nil {
		return nil, err
	}
	return json.Marshal(tree)
}

// addInProcess walks v and its JSON tree side by side, setting each
// inproc-tagged field in the object its struct encoded to.
func addInProcess(v reflect.Value, node any) error {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Struct:
		obj, ok := node.(map[string]any)
		if !ok {
			return nil // a struct with its own MarshalJSON
		}
		return addStruct(v, obj)
	case reflect.Slice, reflect.Array:
		arr, ok := node.([]any)
		if !ok || len(arr) != v.Len() {
			return nil // []byte, or a type with its own encoding
		}
		for i := range arr {
			if err := addInProcess(v.Index(i), arr[i]); err != nil {
				return err
			}
		}
	case reflect.Map:
		obj, ok := node.(map[string]any)
		if !ok || v.Type().Key().Kind() != reflect.String {
			return nil
		}
		for _, k := range v.MapKeys() {
			if child, ok := obj[k.String()]; ok {
				if err := addInProcess(v.MapIndex(k), child); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func addStruct(v reflect.Value, obj map[string]any) error {
	t := v.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		fv := v.Field(i)
		if name, ok := f.Tag.Lookup("inproc"); ok {
			if fv.Kind() == reflect.Slice && fv.IsNil() || fv.IsZero() {
				continue
			}
			b, err := json.Marshal(fv.Interface())
			if err != nil {
				return fmt.Errorf("encode %s: %w", name, err)
			}
			obj[name] = json.RawMessage(b)
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			if err := addInProcess(fv, obj); err != nil { // embedded: its fields are inlined
				return err
			}
			continue
		}
		if name == "" {
			name = f.Name
		}
		if child, ok := obj[name]; ok {
			if err := addInProcess(fv, child); err != nil {
				return err
			}
		}
	}
	return nil
}
