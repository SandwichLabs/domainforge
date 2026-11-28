package model

import (
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Levenshtein is the edit distance between a and b, by rune.
func Levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

// maxNearest is the longest name Nearest compares, in bytes.
const maxNearest = 64

// Nearest is the candidate closest to word, compared ignoring case, when
// one is close enough to be a typo of it (docs/project-format.md, Hints):
// a distance of at most 1 for a word of up to 4 runes, at most 2 above
// that. The smallest distance wins; a tie goes to the earlier candidate,
// so callers list what should win a tie first. "" when none is near, or
// the word is over 64 bytes.
func Nearest(word string, candidates []string) string {
	if word == "" || len(word) > maxNearest {
		return ""
	}
	limit := 1
	if utf8.RuneCountInString(word) > 4 {
		limit = 2
	}
	w := strings.ToLower(word)
	best, bestD := "", limit+1
	for _, c := range candidates {
		if c == word || len(c) > maxNearest {
			continue
		}
		if d := Levenshtein(w, strings.ToLower(c)); d < bestD {
			best, bestD = c, d
		}
	}
	return best
}

// TopKeys reads a domainforge.yaml's bytes as the loader does (one
// document, no list or mapping alias, never expanded) and returns its
// top-level keys. ok is false when it is not YAML, holds more than one
// document, or is not a mapping. The project search reads a parent's
// file with it (docs/project-format.md, Finding the project).
func TopKeys(data []byte) (keys []string, ok bool) {
	var probs []contract.Problem
	root := decoder{file: ProjectFile, probs: &probs}.parse(data)
	if root == nil || len(probs) > 0 || root.Kind != yaml.MappingNode {
		return nil, false
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		keys = append(keys, root.Content[i].Value)
	}
	return keys, true
}

// GenOutputs reads a domainforge.yaml's bytes as the loader does and
// returns the outputs its gen: section sets (relative to the project, as
// written); nil when it does not read. init's refusal inside another
// project's outputs reads them (docs/project-format.md, Finding the
// project, Nesting).
func GenOutputs(data []byte) []string {
	var probs []contract.Problem
	d := decoder{file: ProjectFile, probs: &probs}
	root := d.parse(data)
	if root == nil || len(probs) > 0 || root.Kind != yaml.MappingNode {
		return nil
	}
	top := d.mapping(root, ProjectFile)
	var out []string
	for _, t := range decodeGen(d, top["gen"]) {
		if t.Output != "" {
			out = append(out, t.Output)
		}
	}
	return out
}
