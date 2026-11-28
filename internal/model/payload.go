package model

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/decimal"
)

// Payloads are sample data: a rule test's payload, an event's payload in a
// simulation. They are plain values: string, int64, decimal.Decimal (a
// number with a fraction, kept exactly as written, or a whole number past
// int64), float64 (from Go callers only), bool, nil, []any and
// map[string]any. Mapping keys are written sorted, and a whole
// number is an int64 however it was written (25.0 is 25), so a payload
// written by hand in another order or another notation reads the same and
// its file is normalised on the next write.

// payload reads a node as a payload value. Mapping keys must be strings;
// numbers must be finite.
func (d decoder) payload(n *yaml.Node, what string) any {
	return d.payloadAt(n, what, 0)
}

func (d decoder) payloadAt(n *yaml.Node, what string, depth int) any {
	n = deref(n)
	if n == nil {
		return nil
	}
	if depth > MaxPayloadDepth {
		d.fail(n, "%s nests more than %d levels deep", what, MaxPayloadDepth)
		return nil
	}
	switch n.Kind {
	case yaml.MappingNode:
		out := map[string]any{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := deref(n.Content[i]), n.Content[i+1]
			if k.Kind != yaml.ScalarNode {
				d.fail(k, "%s has a key that is not a string", what)
				continue
			}
			if _, dup := out[k.Value]; dup {
				d.fail(k, "%s sets %q twice", what, k.Value)
				continue
			}
			out[k.Value] = d.payloadAt(v, what+"."+k.Value, depth+1)
		}
		return out
	case yaml.SequenceNode:
		out := []any{}
		for _, c := range n.Content {
			out = append(out, d.payloadAt(c, what+" entries", depth+1))
		}
		return out
	case yaml.ScalarNode:
		return d.payloadScalar(n, what)
	}
	d.fail(n, "%s must be a value, a list or a mapping", what)
	return nil
}

// payloadScalar reads a scalar payload value: numbers exactly from their
// text (a fraction, or a whole number past int64, as a decimal).
func (d decoder) payloadScalar(n *yaml.Node, what string) any {
	switch n.Tag {
	case "!!null":
		return nil
	case "!!bool":
		var b bool
		if err := n.Decode(&b); err != nil {
			d.fail(n, "%s: %v", what, err)
		}
		return b
	case "!!int":
		return d.payloadInt(n, what)
	case "!!float":
		return d.payloadFloat(n, what)
	}
	return n.Value
}

func (d decoder) payloadInt(n *yaml.Node, what string) any {
	text := strings.ReplaceAll(n.Value, "_", "")
	v, err := strconv.ParseInt(text, 0, 64)
	if err == nil {
		return v
	}
	// Past int64: kept exactly as a decimal, for a decimal field.
	if big, derr := decimal.Parse(text); derr == nil {
		return big
	}
	d.fail(n, "%s: %q is not a whole number DomainForge can keep (it is too large)", what, n.Value)
	return nil
}

func (d decoder) payloadFloat(n *yaml.Node, what string) any {
	// Read from its text, exactly: 0.1 is 0.1, never the double
	// 0.1000000000000000055 (project-behaviour.md, Exact decimals).
	// A number the decimal type cannot hold (past 38 digits or places:
	// 1e-400, 45 places) is refused, never rounded to what a double holds.
	text := strings.ReplaceAll(n.Value, "_", "")
	if x, err := decimal.Parse(text); err == nil {
		return wholeDecimal(x)
	}
	var f float64
	if derr := n.Decode(&f); derr != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		d.fail(n, "%s: %q is not a finite number", what, n.Value)
		return nil
	}
	d.fail(n, "%s: %s cannot be kept exactly: a number has at most %d significant digits and %d places", what, short(n.Value), decimal.MaxDigits, decimal.MaxPlaces)
	return nil
}

// payloadMap reads a payload that must be a mapping (nil when absent).
func (d decoder) payloadMap(n *yaml.Node, what string) map[string]any {
	n = deref(n)
	if n == nil || isNull(n) {
		return nil
	}
	if n.Kind != yaml.MappingNode {
		d.fail(n, "%s must be a mapping of field names to values", what)
		return nil
	}
	m, _ := d.payload(n, what).(map[string]any)
	return m
}

// payloadNode writes a payload value: keys sorted, strings tagged !!str so
// they read back as strings, floats with a decimal point so they read back
// as floats.
func payloadNode(v any) *yaml.Node {
	switch x := v.(type) {
	case nil:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	case bool:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(x)}
	case int64:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.FormatInt(x, 10)}
	case int:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(x)}
	case float64:
		if w, ok := wholeNumber(x).(int64); ok {
			return payloadNode(w)
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: formatFloat(x)}
	case decimal.Decimal:
		if w, ok := wholeDecimal(x).(int64); ok {
			return payloadNode(w)
		}
		if x.IsInt() {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: x.String()}
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: x.String()}
	case string:
		return strNode(x)
	case []any:
		s := seqNode(len(x) == 0 || scalarsOnly(x))
		for _, e := range x {
			s.Content = append(s.Content, payloadNode(e))
		}
		return s
	case map[string]any:
		m := mapNode()
		keys := make([]string, 0, len(x))
		vals := make([]any, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			vals = append(vals, x[k])
		}
		// A small mapping of plain values reads best on one line:
		// price: {amount: 10.0, currency: EUR}.
		if len(x) == 0 || (len(x) <= 4 && scalarsOnly(vals) && scalarsOnly(anys(keys))) {
			m.Style = yaml.FlowStyle
		}
		for _, k := range keys {
			put(m, k, payloadNode(x[k]))
		}
		return m
	}
	return strNode(fmt.Sprint(v))
}

func anys(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func scalarsOnly(xs []any) bool {
	for _, x := range xs {
		switch x := x.(type) {
		case []any, map[string]any:
			return false
		case string:
			if needsDoubleQuotes(x) || strings.ContainsAny(x, "\n,[]{}#") {
				return false
			}
		}
	}
	return true
}

// wholeNumber is f as an int64 when it is a whole number (25.0 is 25), so
// a payload reads the same from YAML and from JSON, which cannot tell them
// apart; expressions convert numbers to the declared type anyway.
func wholeNumber(f float64) any {
	if f == math.Trunc(f) && math.Abs(f) < 1<<53 {
		return int64(f)
	}
	return f
}

// wholeDecimal is d as an int64 when it is a whole number that fits (25.0
// is 25), like wholeNumber; any other value stays an exact decimal.
func wholeDecimal(d decimal.Decimal) any {
	if d.IsInt() {
		if n, err := d.Int64(); err == nil {
			return n
		}
	}
	return d
}

// formatFloat writes a float so YAML reads it back as the same float.
func formatFloat(f float64) string {
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if !strings.ContainsAny(s, ".eEn") { // n: Inf, NaN (refused on read)
		s += ".0"
	}
	return s
}

// ClonePayload deep-copies a payload value.
func ClonePayload(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = ClonePayload(e)
		}
		return out
	case map[string]any:
		return clonePayloadMap(x)
	}
	return v
}

func clonePayloadMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, e := range m {
		out[k] = ClonePayload(e)
	}
	return out
}

// ParsePayload reads sample data given as text, YAML or JSON (JSON is
// read as JSON when it starts with '{' or '['), as a payload value. Empty
// text is nil. Problems name what as the file.
func ParsePayload(text, what string) (any, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	if len(text) > MaxPayloadText {
		return nil, contract.Fail(contract.ExitUsage, CodeTooLarge,
			fmt.Sprintf("%s is too large: %d bytes of text, at most %d", what, len(text), MaxPayloadText), "")
	}
	if t := strings.TrimLeft(text, " \t\r\n\ufeff"); t != "" && t[0] == '@' {
		// No JSON or YAML value starts with @ (YAML reserves it): this is a
		// file reference, which only a payload flag reads, and only with
		// the @ first (docs/contract.md, Payloads from a file).
		return nil, contract.Fail(contract.ExitUsage, CodePayload,
			what+" starts with @: a payload flag reads @FILE; give the payload's JSON or YAML itself", "")
	}
	var probs []contract.Problem
	d := decoder{file: what, probs: &probs}
	var root *yaml.Node
	if t := strings.TrimLeft(text, " \t\r\n\ufeff"); t != "" && (t[0] == '{' || t[0] == '[') {
		var jsonProbs []contract.Problem
		root = decoder{file: what, probs: &jsonProbs}.parseJSON([]byte(text))
		if len(jsonProbs) > 0 {
			var yamlProbs []contract.Problem
			root = decoder{file: what, probs: &yamlProbs}.parse([]byte(text))
			if len(yamlProbs) > 0 {
				probs = append(probs, jsonProbs...)
			}
		}
	} else {
		root = d.parse([]byte(text))
	}
	var v any
	if root != nil {
		v = d.payload(root, what)
	}
	if len(probs) > 0 {
		for i := range probs {
			probs[i].Code = CodePayload
		}
		return nil, contract.Problems(contract.ExitUsage, capProblems(probs))
	}
	if err := CheckPayload(v, what); err != nil {
		return nil, contract.Fail(contract.ExitUsage, CodeTooLarge, err.Error(), "")
	}
	return v, nil
}

// CodePayload is a sample payload given on the command line or over MCP
// that does not read (exit 2).
const CodePayload = "model.bad_payload"

// short is a value's text for a message, cut at 40 characters.
func short(s string) string {
	if len(s) > 40 {
		return strconv.Quote(s[:40]) + "…"
	}
	return strconv.Quote(s)
}
