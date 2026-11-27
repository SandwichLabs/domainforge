package expr

// The trace's token scanner: CEL's tokens with their spans in code points,
// for the spans of a trace's nodes (cel-go's offsets are token anchors,
// not spans, and a string literal's stop is not reliable).

// token is one CEL token: its span in code points, [start, end), and the
// index of the bracket that matches it (-1 for none).
type token struct {
	start, end int
	kind       tokKind
	match      int
}

type tokKind uint8

const (
	tokOther tokKind = iota
	tokIdent
	tokNumber
	tokString
	tokOpen
	tokClose
	tokDot
	tokMinus
)

// scanTokens splits src into CEL tokens: whitespace and // comments are
// skipped; identifiers (also `quoted` ones), numbers (ints, uints, hex,
// floats with an exponent, .5), strings with their r, b, rb prefixes,
// single, double and triple quotes, escapes outside raw strings; the
// two-character operators; brackets, paired.
func scanTokens(src []rune) []token { //nolint:gocognit // one flat case per kind of token
	var out []token
	var stack []int
	add := func(start, end int, k tokKind) {
		out = append(out, token{start: start, end: end, kind: k, match: -1})
	}
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			i++
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case isIdentStart(c):
			j := i
			for j < len(src) && isIdentPart(src[j]) {
				j++
			}
			if j < len(src) && (src[j] == '"' || src[j] == '\'') && stringPrefix(src[i:j]) {
				raw := src[i] == 'r' || src[i] == 'R' || j-i == 2 && (src[i+1] == 'r' || src[i+1] == 'R')
				end := stringEnd(src, j, raw)
				add(i, end, tokString)
				i = end
				continue
			}
			add(i, j, tokIdent)
			i = j
		case c == '`':
			j := i + 1
			for j < len(src) && src[j] != '`' && src[j] != '\n' {
				j++
			}
			if j < len(src) && src[j] == '`' {
				j++
			}
			add(i, j, tokIdent)
			i = j
		case c == '"' || c == '\'':
			end := stringEnd(src, i, false)
			add(i, end, tokString)
			i = end
		case isDigit(c) || c == '.' && i+1 < len(src) && isDigit(src[i+1]) && !afterOperand(out):
			end := numberEnd(src, i)
			add(i, end, tokNumber)
			i = end
		case c == '(' || c == '[' || c == '{':
			stack = append(stack, len(out))
			add(i, i+1, tokOpen)
			i++
		case c == ')' || c == ']' || c == '}':
			add(i, i+1, tokClose)
			if n := len(stack); n > 0 {
				o := stack[n-1]
				stack = stack[:n-1]
				out[o].match, out[len(out)-1].match = len(out)-1, o
			}
			i++
		case c == '.':
			add(i, i+1, tokDot)
			i++
		case c == '-':
			add(i, i+1, tokMinus)
			i++
		case i+1 < len(src) && twoChar(c, src[i+1]):
			add(i, i+2, tokOther)
			i += 2
		default:
			add(i, i+1, tokOther)
			i++
		}
	}
	return out
}

func isIdentStart(r rune) bool { return r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }
func isIdentPart(r rune) bool  { return isIdentStart(r) || isDigit(r) }
func isDigit(r rune) bool      { return r >= '0' && r <= '9' }

func twoChar(a, b rune) bool {
	switch string([]rune{a, b}) {
	case "==", "!=", "<=", ">=", "&&", "||":
		return true
	}
	return false
}

// afterOperand reports whether the last token ends an operand (an
// identifier, a literal, a closer): a '.' after it is a selection, not
// the start of a number.
func afterOperand(toks []token) bool {
	if len(toks) == 0 {
		return false
	}
	switch toks[len(toks)-1].kind {
	case tokIdent, tokNumber, tokString, tokClose:
		return true
	}
	return false
}

// stringPrefix reports whether p is a string literal's prefix: r, b, or
// both, in any case.
func stringPrefix(p []rune) bool {
	r, b := 0, 0
	for _, c := range p {
		switch c {
		case 'r', 'R':
			r++
		case 'b', 'B':
			b++
		default:
			return false
		}
	}
	return len(p) > 0 && r <= 1 && b <= 1
}

// stringEnd is the end of the string literal whose quote is at i: a
// triple quote ends at its triple, a single one at its quote (or the
// line's end, which CEL refuses); outside raw strings a backslash escapes
// the next code point.
func stringEnd(src []rune, i int, raw bool) int {
	q := src[i]
	triple := i+2 < len(src) && src[i+1] == q && src[i+2] == q
	j := i + 1
	if triple {
		j = i + 3
	}
	for j < len(src) {
		c := src[j]
		switch {
		case c == '\\' && !raw:
			j += 2
			continue
		case triple && c == q && j+2 < len(src) && src[j+1] == q && src[j+2] == q:
			return j + 3
		case !triple && c == q:
			return j + 1
		case !triple && c == '\n':
			return j
		}
		j++
	}
	return len(src)
}

// numberEnd is the end of the number at i: 0x hex, digits with a
// fraction and an exponent, and a u suffix.
func numberEnd(src []rune, i int) int { //nolint:gocognit // CEL's number grammar in one
	j := i
	if src[j] == '0' && j+1 < len(src) && (src[j+1] == 'x' || src[j+1] == 'X') {
		j += 2
		for j < len(src) && (isDigit(src[j]) || src[j] >= 'a' && src[j] <= 'f' || src[j] >= 'A' && src[j] <= 'F') {
			j++
		}
	} else {
		for j < len(src) && isDigit(src[j]) {
			j++
		}
		if j+1 < len(src) && src[j] == '.' && isDigit(src[j+1]) {
			j++
			for j < len(src) && isDigit(src[j]) {
				j++
			}
		}
		if j < len(src) && (src[j] == 'e' || src[j] == 'E') {
			k := j + 1
			if k < len(src) && (src[k] == '+' || src[k] == '-') {
				k++
			}
			if k < len(src) && isDigit(src[k]) {
				j = k
				for j < len(src) && isDigit(src[j]) {
					j++
				}
			}
		}
	}
	if j < len(src) && (src[j] == 'u' || src[j] == 'U') {
		j++
	}
	return j
}

// tokenAt is the index of the token that holds code point off, or -1.
func tokenAt(toks []token, off int) int {
	lo, hi := 0, len(toks)
	for lo < hi {
		m := (lo + hi) / 2
		switch {
		case toks[m].end <= off:
			lo = m + 1
		case toks[m].start > off:
			hi = m
		default:
			return m
		}
	}
	return -1
}
