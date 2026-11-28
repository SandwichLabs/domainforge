package exprlex

// The scanner: CEL's tokens with their spans in code points, exactly as
// CEL reads them. The editors' roles and InString, and the spans of a
// trace's nodes (internal/expr: cel-go's offsets are token anchors, not
// spans, and a string literal's stop is not reliable) are built on it.

// Token is one CEL token: its span in code points, [Start, End), its
// kind, and the index of the bracket that matches it (-1 for none).
// Unclosed marks a string literal that ends without its closing quote.
type Token struct {
	Start, End int
	Kind       Kind
	Match      int
	Unclosed   bool
}

// Kind is a token's kind.
type Kind uint8

// The kinds of token.
const (
	TokOther Kind = iota
	TokIdent
	TokNumber
	TokString
	TokOpen
	TokClose
	TokDot
	TokMinus
)

// Scan splits src into CEL tokens: whitespace and // comments are
// skipped; identifiers (also `quoted` ones), numbers (ints, uints, hex,
// floats with an exponent, .5), strings with their r, b, rb prefixes,
// single, double and triple quotes, escapes outside raw strings; the
// two-character operators; brackets, paired.
func Scan(src []rune) []Token { //nolint:gocognit // one flat case per kind of token
	var out []Token
	var stack []int
	add := func(start, end int, k Kind) {
		out = append(out, Token{Start: start, End: end, Kind: k, Match: -1})
	}
	addString := func(start, end int, closed bool) {
		out = append(out, Token{Start: start, End: end, Kind: TokString, Match: -1, Unclosed: !closed})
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
		case IsIdentStart(c):
			j := i
			for j < len(src) && IsIdentPart(src[j]) {
				j++
			}
			if j < len(src) && (src[j] == '"' || src[j] == '\'') && stringPrefix(src[i:j]) {
				raw := src[i] == 'r' || src[i] == 'R' || j-i == 2 && (src[i+1] == 'r' || src[i+1] == 'R')
				end, closed := stringEnd(src, j, raw)
				addString(i, end, closed)
				i = end
				continue
			}
			add(i, j, TokIdent)
			i = j
		case c == '`':
			j := i + 1
			for j < len(src) && src[j] != '`' && src[j] != '\n' {
				j++
			}
			if j < len(src) && src[j] == '`' {
				j++
			}
			add(i, j, TokIdent)
			i = j
		case c == '"' || c == '\'':
			end, closed := stringEnd(src, i, false)
			addString(i, end, closed)
			i = end
		case isDigit(c) || c == '.' && i+1 < len(src) && isDigit(src[i+1]) && !afterOperand(out):
			end := numberEnd(src, i)
			add(i, end, TokNumber)
			i = end
		case c == '(' || c == '[' || c == '{':
			stack = append(stack, len(out))
			add(i, i+1, TokOpen)
			i++
		case c == ')' || c == ']' || c == '}':
			add(i, i+1, TokClose)
			if n := len(stack); n > 0 {
				o := stack[n-1]
				stack = stack[:n-1]
				out[o].Match, out[len(out)-1].Match = len(out)-1, o
			}
			i++
		case c == '.':
			add(i, i+1, TokDot)
			i++
		case c == '-':
			add(i, i+1, TokMinus)
			i++
		case i+1 < len(src) && twoChar(c, src[i+1]):
			add(i, i+2, TokOther)
			i += 2
		default:
			add(i, i+1, TokOther)
			i++
		}
	}
	return out
}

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
func afterOperand(toks []Token) bool {
	if len(toks) == 0 {
		return false
	}
	switch toks[len(toks)-1].Kind {
	case TokIdent, TokNumber, TokString, TokClose:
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

// stringEnd is the end of the string literal whose quote is at i, and
// whether its closing quote was found: a triple quote ends at its triple,
// a single one at its quote (or the line's end, which CEL refuses);
// outside raw strings a backslash escapes the next code point.
func stringEnd(src []rune, i int, raw bool) (int, bool) {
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
			return j + 3, true
		case !triple && c == q:
			return j + 1, true
		case !triple && c == '\n':
			return j, false
		}
		j++
	}
	return len(src), false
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

// TokenAt is the index of the token that holds code point off, or -1.
func TokenAt(toks []Token, off int) int {
	lo, hi := 0, len(toks)
	for lo < hi {
		m := (lo + hi) / 2
		switch {
		case toks[m].End <= off:
			lo = m + 1
		case toks[m].Start > off:
			hi = m
		default:
			return m
		}
	}
	return -1
}
