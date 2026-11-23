package tlacheck

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

type tokKind uint8

const (
	tkEOF tokKind = iota
	tkIdent
	tkKeyword
	tkNum
	tkStr
	tkOp
	tkSep // ---- (four or more dashes)
	tkEnd // ==== (four or more equals signs)
)

type token struct {
	kind tokKind
	text string // the identifier, keyword, operator or the string's value
	num  int64
	pos  Pos
}

// keywords are TLA+'s reserved words: none is ever an identifier.
func isKeyword(s string) bool {
	switch s {
	case "ASSUME", "ASSUMPTION", "AXIOM", "BOOLEAN", "CASE", "CHOOSE", "CONSTANT", "CONSTANTS",
		"COROLLARY", "DOMAIN", "ELSE", "ENABLED", "EXCEPT", "EXTENDS", "FALSE", "IF", "IN",
		"INSTANCE", "LAMBDA", "LEMMA", "LET", "LOCAL", "MODULE", "OTHER", "PROPOSITION",
		"RECURSIVE", "STRING", "SUBSET", "THEN", "THEOREM", "TRUE", "UNCHANGED", "UNION",
		"VARIABLE", "VARIABLES", "WITH", "PROOF", "BY", "OBVIOUS", "OMITTED", "QED", "USE",
		"HIDE", "DEFINE", "DEF", "DEFS", "HAVE", "TAKE", "WITNESS", "PICK", "SUFFICES",
		"ACTION", "STATE", "TEMPORAL", "NEW", "ONLY":
		return true
	}
	return false
}

// backslashOps are the operators spelled with a backslash and letters.
func backslashOp(s string) (string, bool) {
	switch s {
	case `\in`, `\notin`, `\cup`, `\union`, `\cap`, `\intersect`, `\subseteq`, `\subset`,
		`\supseteq`, `\supset`, `\div`, `\o`, `\circ`, `\X`, `\times`, `\A`, `\E`, `\AA`,
		`\EE`, `\land`, `\lor`, `\lnot`, `\neg`, `\equiv`, `\leq`, `\geq`, `\cdot`, `\prec`,
		`\preceq`, `\succ`, `\succeq`, `\ll`, `\gg`, `\sim`, `\simeq`, `\approx`, `\cong`,
		`\doteq`, `\asymp`, `\propto`, `\sqsubset`, `\sqsubseteq`, `\sqsupset`, `\sqsupseteq`,
		`\sqcap`, `\sqcup`, `\uplus`, `\oplus`, `\ominus`, `\otimes`, `\oslash`, `\odot`,
		`\bigcirc`, `\bullet`, `\star`, `\wr`:
		return s, true
	}
	return "", false
}

type lexer struct {
	src    string
	module string
	i      int
	line   int
	lineAt int // byte offset of the current line's start
	colOff int // the byte offset colN counts runes up to, on this line
	colN   int
	lim    Limits
	toks   []token
}

// pos is the current position. Columns are counted from where the last
// count stopped, so a long line costs linear time, not quadratic.
func (l *lexer) pos() Pos {
	if l.colOff < l.lineAt || l.colOff > l.i {
		l.colOff, l.colN = l.lineAt, 0
	}
	l.colN += utf8.RuneCountInString(l.src[l.colOff:l.i])
	l.colOff = l.i
	return Pos{Module: l.module, Line: l.line, Col: l.colN + 1}
}

// lex splits a module's text into tokens, dropping comments.
func lex(module, src string, lim Limits) ([]token, error) {
	if len(src) > lim.MaxSourceBytes {
		return nil, errf(CodeTooLarge, "module %s is %d bytes, over the cap of %d", module, len(src), lim.MaxSourceBytes)
	}
	l := &lexer{src: src, module: module, line: 1, lim: lim}
	for {
		if err := l.skipSpace(); err != nil {
			return nil, err
		}
		if l.i >= len(l.src) {
			l.toks = append(l.toks, token{kind: tkEOF, pos: l.pos()})
			return l.toks, nil
		}
		if len(l.toks) >= lim.MaxTokens {
			return nil, errAt(CodeTooLarge, l.pos(), "module %s has more than %d tokens", module, lim.MaxTokens)
		}
		t, err := l.next()
		if err != nil {
			return nil, err
		}
		l.toks = append(l.toks, t)
	}
}

func (l *lexer) newline() {
	l.line++
	l.lineAt = l.i
}

func (l *lexer) skipSpace() error {
	for l.i < len(l.src) {
		c := l.src[l.i]
		switch {
		case c == '\n':
			l.i++
			l.newline()
		case c == ' ' || c == '\t' || c == '\r' || c == '\f':
			l.i++
		case strings.HasPrefix(l.src[l.i:], `\*`):
			for l.i < len(l.src) && l.src[l.i] != '\n' {
				l.i++
			}
		case strings.HasPrefix(l.src[l.i:], "(*"):
			if err := l.blockComment(); err != nil {
				return err
			}
		default:
			return nil
		}
	}
	return nil
}

// blockComment skips a (* ... *) comment, which nests.
func (l *lexer) blockComment() error {
	start := l.pos()
	depth := 0
	for l.i < len(l.src) {
		switch {
		case strings.HasPrefix(l.src[l.i:], "(*"):
			depth++
			if depth > l.lim.MaxNesting {
				return errAt(CodeTooLarge, start, "comments nested more than %d deep", l.lim.MaxNesting)
			}
			l.i += 2
		case strings.HasPrefix(l.src[l.i:], "*)"):
			depth--
			l.i += 2
			if depth == 0 {
				return nil
			}
		case l.src[l.i] == '\n':
			l.i++
			l.newline()
		default:
			l.i++
		}
	}
	return errAt(CodeParse, start, "a comment that is never closed")
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isDigit(c byte) bool  { return c >= '0' && c <= '9' }
func isIdentChar(c byte) bool {
	return isLetter(c) || isDigit(c) || c == '_'
}

func (l *lexer) prevIs(texts ...string) bool {
	if len(l.toks) == 0 {
		return false
	}
	p := l.toks[len(l.toks)-1]
	if p.kind != tkOp {
		return false
	}
	for _, t := range texts {
		if p.text == t {
			return true
		}
	}
	return false
}

func (l *lexer) next() (token, error) {
	p := l.pos()
	rest := l.src[l.i:]
	c := rest[0]
	switch {
	case strings.HasPrefix(rest, "----"):
		for l.i < len(l.src) && l.src[l.i] == '-' {
			l.i++
		}
		return token{kind: tkSep, text: "----", pos: p}, nil
	case strings.HasPrefix(rest, "===="):
		for l.i < len(l.src) && l.src[l.i] == '=' {
			l.i++
		}
		return token{kind: tkEnd, text: "====", pos: p}, nil
	case c == '"':
		return l.str(p)
	case isDigit(c):
		return l.number(p)
	case c == '_' && l.i > 0 && (l.src[l.i-1] == ']' || l.src[l.i-1] == '>') && l.prevIs("]", ">>"):
		// The subscript of [A]_v and <<A>>_v.
		l.i++
		return token{kind: tkOp, text: "_", pos: p}, nil
	case c == '_' && (l.i+1 >= len(l.src) || !isIdentChar(l.src[l.i+1])):
		l.i++
		return token{kind: tkOp, text: "_", pos: p}, nil
	case isLetter(c) || c == '_':
		j := l.i
		for j < len(l.src) && isIdentChar(l.src[j]) {
			j++
		}
		word := l.src[l.i:j]
		if (strings.HasPrefix(word, "WF_") || strings.HasPrefix(word, "SF_")) && len(word) > 3 {
			l.i += 3
			return token{kind: tkOp, text: word[:3], pos: p}, nil
		}
		if word == "WF_" || word == "SF_" {
			l.i = j
			return token{kind: tkOp, text: word, pos: p}, nil
		}
		if !strings.ContainsFunc(word, func(r rune) bool { return r < 128 && isLetter(byte(r)) }) {
			return token{}, errAt(CodeParse, p, "%q is not an identifier (it has no letter)", word)
		}
		l.i = j
		if isKeyword(word) {
			return token{kind: tkKeyword, text: word, pos: p}, nil
		}
		return token{kind: tkIdent, text: word, pos: p}, nil
	case c == '\\':
		return l.backslash(p)
	}
	return l.punct(p)
}

func (l *lexer) str(p Pos) (token, error) {
	var b strings.Builder
	j := l.i + 1
	for {
		if j >= len(l.src) || l.src[j] == '\n' {
			return token{}, errAt(CodeParse, p, "a string that is never closed")
		}
		c := l.src[j]
		if c == '"' {
			j++
			break
		}
		if c == '\\' {
			if j+1 >= len(l.src) {
				return token{}, errAt(CodeParse, p, "a string that is never closed")
			}
			switch l.src[j+1] {
			case '"':
				b.WriteByte('"')
			case '\\':
				b.WriteByte('\\')
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case 'f':
				b.WriteByte('\f')
			default:
				return token{}, errAt(CodeParse, p, "the escape \\%c in a string", l.src[j+1])
			}
			j += 2
			continue
		}
		b.WriteByte(c)
		j++
		if b.Len() > l.lim.MaxStringBytes {
			return token{}, errAt(CodeTooLarge, p, "a string literal over %d bytes", l.lim.MaxStringBytes)
		}
	}
	l.i = j
	return token{kind: tkStr, text: b.String(), pos: p}, nil
}

func (l *lexer) number(p Pos) (token, error) {
	j := l.i
	for j < len(l.src) && isDigit(l.src[j]) {
		j++
	}
	if j+1 < len(l.src) && l.src[j] == '.' && isDigit(l.src[j+1]) {
		return token{}, errAt(CodeUnsupported, p, "real numbers (%s...): the Reals module is outside the subset", l.src[l.i:j+2])
	}
	if j < len(l.src) && isLetter(l.src[j]) {
		return token{}, errAt(CodeParse, p, "%q is not a number or an identifier", l.src[l.i:j+1])
	}
	text := l.src[l.i:j]
	l.i = j
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n > maxInt {
		return token{}, errAt(CodeOverflow, p, "the number %s is past TLC's integers (-2147483648 to 2147483647)", text)
	}
	return token{kind: tkNum, text: text, num: n, pos: p}, nil
}

func (l *lexer) backslash(p Pos) (token, error) {
	rest := l.src[l.i:]
	if strings.HasPrefix(rest, `\/`) {
		l.i += 2
		return token{kind: tkOp, text: `\/`, pos: p}, nil
	}
	j := l.i + 1
	for j < len(l.src) && isLetter(l.src[j]) {
		j++
	}
	if j == l.i+1 {
		l.i++
		return token{kind: tkOp, text: `\`, pos: p}, nil
	}
	word := l.src[l.i:j]
	op, ok := backslashOp(word)
	if !ok {
		if len(word) >= 2 && (word[1] == 'b' || word[1] == 'o' || word[1] == 'h') && j < len(l.src) && isDigit(l.src[j]) {
			return token{}, errAt(CodeUnsupported, p, "numbers in base 2, 8 or 16 (%s...)", word)
		}
		return token{}, errAt(CodeParse, p, "unknown operator %s", word)
	}
	l.i = j
	return token{kind: tkOp, text: op, pos: p}, nil
}

func (l *lexer) punct(p Pos) (token, error) {
	rest := l.src[l.i:]
	// Longest first, so that the lexer takes the longest match.
	for _, op := range [...]string{
		"-+->", "<=>", "|->", "...", "::=", "==", "=>", "=<", "<=", ">=", "/=", "/\\", "<<", ">>",
		"<>", "<-", "->", "~>", "[]", "..", "::", ":=", "++", "--", "**", "//", "^^", "||", "&&",
		"$$", "##", "%%", "@@", "!!", "??", "|-", "-|", "|=", "=|", ":>", "<:", "^+", "^*", "^#",
		"=", "<", ">", "+", "-", "*", "/", "%", "^", "#", "~", "(", ")", "[", "]", "{", "}", ",",
		":", ".", "!", "@", "'", "|", "&", "$", "?",
	} {
		if strings.HasPrefix(rest, op) {
			l.i += len(op)
			return token{kind: tkOp, text: op, pos: p}, nil
		}
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return token{}, errAt(CodeParse, p, "unexpected character %q", r)
}
