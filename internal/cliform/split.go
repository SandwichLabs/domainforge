package cliform

import (
	"errors"
	"strings"
)

// ErrUnterminated is Split's error for a quote that is never closed.
var ErrUnterminated = errors.New("unterminated quote")

// MaxLine caps the command lines Split takes (the playground's command bar).
const MaxLine = 64 << 10

// ErrTooLong is Split's error for a line over MaxLine bytes.
var ErrTooLong = errors.New("command line too long")

// Split reads one command line into its words the way a POSIX shell would,
// without expansions: single quotes are literal, double quotes keep
// \\ \" \$ \` and a backslash-newline as escapes, and a backslash outside
// quotes escapes the next character. A leading Program word is dropped, so
// Split(Line(args)) is args. It is the command bar's tokenizer (the browser
// playground calls it through the wasm bridge), so there is one.
func Split(line string) ([]string, error) {
	if len(line) > MaxLine {
		return nil, ErrTooLong
	}
	s := splitter{line: line}
	for s.i < len(line) {
		if err := s.step(); err != nil {
			return nil, err
		}
	}
	s.end()
	if len(s.words) > 0 && s.words[0] == Program {
		s.words = s.words[1:]
	}
	return s.words, nil
}

type splitter struct {
	line  string
	i     int
	words []string
	cur   strings.Builder
	in    bool // a word has started (an empty '' is a word)
}

func (s *splitter) end() {
	if s.in {
		s.words = append(s.words, s.cur.String())
	}
	s.cur.Reset()
	s.in = false
}

// step reads what starts at s.i.
func (s *splitter) step() error {
	c := s.line[s.i]
	s.i++
	switch c {
	case ' ', '\t', '\n', '\r':
		s.end()
	case '\'':
		s.in = true
		j := strings.IndexByte(s.line[s.i:], '\'')
		if j < 0 {
			return ErrUnterminated
		}
		s.cur.WriteString(s.line[s.i : s.i+j])
		s.i += j + 1
	case '"':
		s.in = true
		return s.double()
	case '\\':
		s.in = true
		if s.i < len(s.line) {
			if s.line[s.i] != '\n' {
				s.cur.WriteByte(s.line[s.i])
			}
			s.i++
		}
	default:
		s.in = true
		s.cur.WriteByte(c)
	}
	return nil
}

// double reads a double-quoted string after its opening quote.
func (s *splitter) double() error {
	for ; s.i < len(s.line); s.i++ {
		d := s.line[s.i]
		if d == '"' {
			s.i++
			return nil
		}
		if d == '\\' && s.i+1 < len(s.line) && strings.IndexByte("\\\"$`\n", s.line[s.i+1]) >= 0 {
			s.i++
			if s.line[s.i] != '\n' {
				s.cur.WriteByte(s.line[s.i])
			}
			continue
		}
		s.cur.WriteByte(d)
	}
	return ErrUnterminated
}
