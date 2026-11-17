package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// parseJSON reads a JSON document into the same yaml.Node tree parse
// returns, so the strict decoders apply unchanged: keys keep their order
// (and repeats are caught), and nodes carry line numbers. encoding/json
// reads every JSON escape, including surrogate pairs, which YAML does not.
func (d decoder) parseJSON(data []byte) *yaml.Node {
	j := &jsonReader{data: data, dec: json.NewDecoder(bytes.NewReader(data))}
	j.dec.UseNumber()
	root, err := j.value()
	if err == nil {
		if _, terr := j.dec.Token(); !errors.Is(terr, io.EOF) {
			d.fail(&yaml.Node{Line: j.line(j.dec.InputOffset())}, "there is more after the JSON value")
			return nil
		}
	}
	if err != nil {
		line := 0
		var se *json.SyntaxError
		if errors.As(err, &se) {
			line = j.line(se.Offset)
		} else if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			line, err = j.line(int64(len(data))), errors.New("unexpected end of JSON input")
		}
		d.fail(&yaml.Node{Line: line}, "%s", strings.TrimPrefix(err.Error(), "json: "))
		return nil
	}
	return root
}

type jsonReader struct {
	data []byte
	dec  *json.Decoder
	nl   []int64 // offsets of the newlines in data, found once
}

// line is the line of the first token at or after offset.
func (j *jsonReader) line(off int64) int {
	if j.nl == nil {
		j.nl = []int64{}
		for i, b := range j.data {
			if b == '\n' {
				j.nl = append(j.nl, int64(i))
			}
		}
	}
	off = min(max(off, 0), int64(len(j.data)))
	for off < int64(len(j.data)) && strings.IndexByte(" \t\r\n,:", j.data[off]) >= 0 {
		off++
	}
	n, _ := slices.BinarySearch(j.nl, off) // newlines before off
	return 1 + n
}

func (j *jsonReader) value() (*yaml.Node, error) {
	line := j.line(j.dec.InputOffset())
	tok, err := j.dec.Token()
	if err != nil {
		return nil, err
	}
	scalar := func(tag, v string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: v, Line: line}
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: line}
			for j.dec.More() {
				kline := j.line(j.dec.InputOffset())
				k, err := j.dec.Token()
				if err != nil {
					return nil, err
				}
				ks, _ := k.(string)
				v, err := j.value()
				if err != nil {
					return nil, err
				}
				n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: ks, Line: kline}, v)
			}
			_, err := j.dec.Token()
			return n, err
		case '[':
			n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Line: line}
			for j.dec.More() {
				v, err := j.value()
				if err != nil {
					return nil, err
				}
				n.Content = append(n.Content, v)
			}
			_, err := j.dec.Token()
			return n, err
		}
	case string:
		return scalar("!!str", t), nil
	case json.Number:
		if strings.ContainsAny(string(t), ".eE") {
			return scalar("!!float", string(t)), nil
		}
		return scalar("!!int", string(t)), nil
	case bool:
		if t {
			return scalar("!!bool", "true"), nil
		}
		return scalar("!!bool", "false"), nil
	case nil:
		return scalar("!!null", "null"), nil
	}
	return nil, errors.New("unexpected JSON token")
}
