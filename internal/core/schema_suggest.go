package core

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// SchemaSuggestIn is the input to schema suggest.
type SchemaSuggestIn struct {
	Object string `json:"object" arg:"object" jsonschema:"the object to map: Context.Object"`
	Type   string `json:"type,omitempty" flag:"type" jsonschema:"score the fields against this schema.org type's properties (default: the object's mapping; without one, rank types for the object)"`
	Limit  int    `json:"limit,omitempty" flag:"limit" short:"n" jsonschema:"candidates per field (default 3) or types (default 10); at most 50"`
}

// PropertySuggestion is one schema.org property proposed for a field.
type PropertySuggestion struct {
	ID       string   `json:"id" jsonschema:"the property: schema:orderDate"`
	Label    string   `json:"label" jsonschema:"its label"`
	From     string   `json:"from" jsonschema:"the type that defines it: the type itself or an ancestor"`
	Range    []string `json:"range" jsonschema:"types its values take"`
	Score    float64  `json:"score" jsonschema:"confidence, 0 to 1"`
	Name     float64  `json:"name" jsonschema:"the name and description part of the score, 0 to 1"`
	Semantic float64  `json:"semantic" jsonschema:"the embedding part of the score, 0 to 1 (0 when mode is keyword)"`
}

// FieldSuggestion is the mapping view of one field.
type FieldSuggestion struct {
	Field      string               `json:"field" jsonschema:"the field's name"`
	Type       string               `json:"type" jsonschema:"its type"`
	Schema     string               `json:"schema" jsonschema:"its current mapping, if any"`
	Custom     bool                 `json:"custom" jsonschema:"marked deliberately unmapped"`
	Identity   bool                 `json:"identity" jsonschema:"the object's identity field: only identifier properties are candidates"`
	Candidates []PropertySuggestion `json:"candidates" jsonschema:"the best properties, best first"`
}

// SchemaSuggestOut is the mapping view of an object.
type SchemaSuggestOut struct {
	For    string            `json:"for" jsonschema:"the object: Context.Object"`
	Schema string            `json:"schema" jsonschema:"the object's current mapping, if any"`
	Type   string            `json:"type" jsonschema:"the type whose properties the fields were scored against; empty when ranking types"`
	Mode   string            `json:"mode" jsonschema:"hybrid when embeddings were used, keyword when not"`
	Types  []SchemaHit       `json:"types" jsonschema:"without a type: schema.org types for the object, best first"`
	Fields []FieldSuggestion `json:"fields" jsonschema:"with a type: each field's best properties"`
}

const (
	defaultFieldCandidates = 3
	defaultTypeCandidates  = 10
	maxSuggestLimit        = 50
)

// SchemaSuggest proposes schema.org mappings for an object and its fields.
func SchemaSuggest() Op[SchemaSuggestIn, SchemaSuggestOut] {
	return Op[SchemaSuggestIn, SchemaSuggestOut]{
		Meta: Meta{Name: "schema.suggest", Path: []string{"schema", "suggest"}, Tool: "schema_suggest", ReadOnly: true,
			Summary: "Suggest schema.org mappings: types for an object, or for each field the best properties of a type, with confidence scores"},
		Run: runSchemaSuggest,
	}
}

func runSchemaSuggest(ctx context.Context, d Deps, in SchemaSuggestIn) (Result[SchemaSuggestOut], error) {
	if in.Limit < 0 || in.Limit > maxSuggestLimit {
		return Result[SchemaSuggestOut]{}, contract.Fail(contract.ExitUsage, "schema.search.bad_limit",
			fmt.Sprintf("limit must be between 1 and %d, got %d", maxSuggestLimit, in.Limit), "")
	}
	p, _, err := loadProject(d)
	if err != nil {
		return Result[SchemaSuggestOut]{}, err
	}
	c, o, err := findObject(p, in.Object)
	if err != nil {
		return Result[SchemaSuggestOut]{}, err
	}
	if d.Schema == nil {
		return Result[SchemaSuggestOut]{}, fmt.Errorf("schema.suggest: no SchemaDB in Deps")
	}
	ref := objRef(c, o)
	out := SchemaSuggestOut{For: ref, Schema: o.Schema, Types: []SchemaHit{}, Fields: []FieldSuggestion{}}
	typ := in.Type
	if typ == "" {
		typ = o.Schema
	}
	if typ == "" {
		return suggestTypes(ctx, d, o, in.Limit, out)
	}
	if typ, err = TermID(typ); err != nil {
		return Result[SchemaSuggestOut]{}, err
	}
	matcher, ok := d.Schema.(PropertyMatcher)
	if !ok {
		return Result[SchemaSuggestOut]{}, contract.Fail(contract.ExitUnavailable, "db.unavailable",
			"this schema.org source cannot list a type's properties", "use the domainforge CLI")
	}
	texts := make([]string, len(o.Fields))
	for i, f := range o.Fields {
		texts[i] = fieldText(f)
	}
	m, err := matcher.MatchProperties(ctx, PropertyQuery{Type: typ, Texts: texts})
	if err != nil {
		return Result[SchemaSuggestOut]{}, err
	}
	if m.Type.Kind == "property" || m.Type.Kind == "member" {
		return Result[SchemaSuggestOut]{}, usage(CodeWrongKind,
			fmt.Sprintf("%s is a schema.org %s; give a type", typ, m.Type.Kind), "domainforge schema suggest "+quote(ref))
	}
	out.Type, out.Mode = m.Type.ID, ModeKeyword
	if m.Similarity != nil {
		out.Mode = ModeHybrid
	}
	limit := cmp.Or(in.Limit, defaultFieldCandidates)
	targets := fieldTargets(p, o)
	owner := append(nameTokens(o.Name), nameTokens(m.Type.Label)...)
	for i, f := range o.Fields {
		var sims []float64
		if m.Similarity != nil {
			sims = m.Similarity[i]
		}
		out.Fields = append(out.Fields, FieldSuggestion{
			Field: f.Name, Type: f.Type, Schema: f.Schema, Custom: f.Custom, Identity: f.Identity,
			Candidates: rankProperties(f, fieldContext{target: targets[f].schema, targetWords: targets[f].words, ownerWords: owner}, m.Properties, sims, limit),
		})
	}
	next := []string{}
	for _, fs := range out.Fields {
		// Identity fields are often internal keys: suggest lists identifier
		// candidates for them, but next does not push a mapping.
		if fs.Schema == "" && !fs.Custom && !fs.Identity && len(fs.Candidates) > 0 && fs.Candidates[0].Score >= nextFloor {
			next = append(next, "domainforge schema map "+quote(ref+"."+fs.Field)+" "+fs.Candidates[0].ID)
			break
		}
	}
	if o.Schema == "" {
		next = append([]string{"domainforge schema map " + quote(ref) + " " + out.Type}, next...)
	}
	probs := m.Problems
	if probs == nil {
		probs = []contract.Problem{}
	}
	return Result[SchemaSuggestOut]{Data: out, Problems: probs, Next: next}, nil
}

// suggestTypes ranks schema.org types for an object: a hybrid search on
// its name, description and field names, keeping types and enumerations.
func suggestTypes(ctx context.Context, d Deps, o *model.Object, limit int, out SchemaSuggestOut) (Result[SchemaSuggestOut], error) {
	limit = cmp.Or(limit, defaultTypeCandidates)
	words := []string{splitWords(o.Name)}
	if o.Description != "" {
		words = append(words, o.Description)
	}
	for _, f := range o.Fields {
		words = append(words, splitWords(f.Name))
	}
	res, err := d.Schema.Search(ctx, SearchQuery{Text: strings.Join(words, " "), Limit: min(limit*5, maxSearchLimit), Mode: ModeHybrid, Scope: ScopeType})
	if err != nil {
		return Result[SchemaSuggestOut]{}, err
	}
	out.Mode = res.Mode
	for _, h := range res.Hits {
		if h.Kind != "property" && h.Kind != "member" && len(out.Types) < limit {
			out.Types = append(out.Types, h)
		}
	}
	next := []string{}
	if len(out.Types) > 0 {
		top := out.Types[0].ID
		next = append(next, "domainforge schema suggest "+quote(out.For)+" --type "+top, "domainforge schema map "+quote(out.For)+" "+top)
	}
	probs := res.Problems
	if probs == nil {
		probs = []contract.Problem{}
	}
	return Result[SchemaSuggestOut]{Data: out, Problems: probs, Next: next}, nil
}

// fieldText is what a field is embedded as: its name in words, then its
// description.
func fieldText(f *model.Field) string {
	if f.Description == "" {
		return splitWords(f.Name)
	}
	return splitWords(f.Name) + ": " + f.Description
}

// heldObject is what a field that holds an object knows about it.
type heldObject struct {
	schema string   // its mapping, if any
	words  []string // its name and mapped type's label, in words
}

// fieldTargets maps each field that holds an object (embedded, ref or
// list) to that object.
func fieldTargets(p *model.Project, o *model.Object) map[*model.Field]heldObject {
	r := model.Resolve(p)
	out := map[*model.Field]heldObject{}
	for _, f := range o.Fields {
		t, err := model.ParseType(f.Type)
		if err != nil || t.Primitive != "" {
			continue
		}
		if target := r.Object(o, t.Target()); target != nil {
			words := nameTokens(target.Name)
			if target.Schema != "" {
				words = append(words, nameTokens(strings.TrimPrefix(target.Schema, "schema:"))...)
			}
			out[f] = heldObject{schema: target.Schema, words: words}
		}
	}
	return out
}

// Scoring (docs/project-format.md, schema suggest). For a field f and a
// property p:
//
//	name     = max(cover, levsim)
//	cover    = (shared words / f's words) · (shared words / p's label words),
//	           so one shared word of three ("id" in paymentMethodId) is weak
//	levsim   = 1 - lev(f.name, p.label) / longer length when above 0.7 (a
//	           near spelling), else 0
//	desc     = share of f's words (name, description, and the name and mapped
//	           type of the object it holds) found in p's label or description
//	lexical  = 0.85·name + 0.15·desc
//	semantic = clamp((cos(embed(f), p's stored vector) - 0.25) / 0.5, 0, 1)
//	score    = 0.5·lexical + 0.5·semantic   (lexical alone without embeddings)
//	         + 0.3 when p's range holds the mapped type of the object f
//	           holds (embedded, ref or list), or
//	         + 0.1 when it holds f's primitive as a data type (datetime is
//	           schema:DateTime, string schema:Text, ...);
//	           a bonus only when lexical or semantic is above 0; capped at 1
//
// A candidate needs a score of 0.2. An identity field (identity: true) gets
// only identifier properties, with a name part of at least 0.6: identifier,
// sku, or a label ending in id, number or code whose other words name the
// object or its type (orderNumber for an Order, productID for a Product),
// never another thing's ID (taxID, paymentMethodId).
//
// Words are names split at case changes, digits and underscores, lower
// case, with a plural s and a past -ed dropped; lev is the edit distance of
// the lower-case names. Cosines between short texts sit around 0.25 when
// unrelated and rarely pass 0.75, hence the rescaling.
const (
	weightName       = 0.85
	weightDesc       = 0.15
	weightSemantic   = 0.5
	cosFloor         = 0.25
	cosSpan          = 0.5
	rangeBonus       = 0.1
	objectRangeBonus = 0.3
	levMin           = 0.7
	candidateFloor   = 0.2
	identityName     = 0.6
	// nextFloor is the score a top candidate needs for suggest to propose
	// mapping it in next.
	nextFloor = 0.6
)

// fieldContext is what scoring knows besides the field and the property.
type fieldContext struct {
	target      string   // the mapped type of the object the field holds
	targetWords []string // that object's name and mapped type, in words
	ownerWords  []string // the field's object's name and the type's label, in words
}

func rankProperties(f *model.Field, fc fieldContext, props []PropertyCandidate, sims []float64, limit int) []PropertySuggestion {
	out := []PropertySuggestion{}
	fieldWords := nameTokens(f.Name)
	textWords := append(contentWords(f.Name+" "+f.Description), fc.targetWords...)
	rng := rangeOf(f.Type, fc.target)
	for j, p := range props {
		if f.Identity && !identifierLike(p, fc.ownerWords) {
			continue
		}
		name := nameSimilarity(fieldWords, f.Name, p.Label)
		if f.Identity {
			name = max(name, identityName) // it passed identifierLike
		}
		lexical := weightName*name + weightDesc*overlap(textWords, append(nameTokens(p.Label), contentWords(p.Description)...))
		score, sem := lexical, 0.0
		if sims != nil {
			sem = clamp01((sims[j] - cosFloor) / cosSpan)
			score = (1-weightSemantic)*lexical + weightSemantic*sem
		}
		if score > 0 && rng.id != "" && slices.Contains(p.Range, rng.id) {
			score += rng.bonus
		}
		score = round3(clamp01(score))
		if score < candidateFloor {
			continue
		}
		out = append(out, PropertySuggestion{
			ID: p.ID, Label: p.Label, From: p.From, Range: nonNilStrings(p.Range),
			Score: score, Name: round3(lexical), Semantic: round3(sem),
		})
	}
	slices.SortStableFunc(out, func(a, b PropertySuggestion) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), strings.Compare(a.ID, b.ID))
	})
	return out[:min(limit, len(out))]
}

// identifierLike reports whether p can identify the object itself: its
// values are text or URLs and it is identifier, sku, or a label ending in
// id, number or code whose other words all name the object or its type.
func identifierLike(p PropertyCandidate, ownerWords []string) bool {
	if !slices.Contains(p.Range, "schema:Text") && !slices.Contains(p.Range, "schema:URL") {
		return false
	}
	words := nameTokens(p.Label)
	switch {
	case len(words) == 0:
		return false
	case len(words) == 1:
		return words[0] == "identifier" || words[0] == "sku"
	}
	last := words[len(words)-1]
	if last != "id" && last != "number" && last != "code" {
		return false
	}
	owner := set(ownerWords)
	for _, w := range words[:len(words)-1] {
		if !owner[w] {
			return false
		}
	}
	return true
}

// valueType is the schema.org type a field's values have, and what a
// property whose range holds it earns.
type valueType struct {
	id    string
	bonus float64
}

// rangeOf is the schema.org type a field's values have: the mapping of the
// object it holds (a strong hint), or a primitive's data type (a weak one).
func rangeOf(fieldType, target string) valueType {
	t, err := model.ParseType(fieldType)
	if err != nil {
		return valueType{}
	}
	if t.Primitive == "" {
		return valueType{target, objectRangeBonus}
	}
	return valueType{map[string]string{
		"string": "schema:Text", "text": "schema:Text", "email": "schema:Text", "uuid": "schema:Text",
		"integer": "schema:Integer", "number": "schema:Number", "decimal": "schema:Number",
		"boolean": "schema:Boolean", "date": "schema:Date", "datetime": "schema:DateTime",
		"duration": "schema:Duration", "uri": "schema:URL",
	}[t.Primitive], rangeBonus}
}

// nameTokens splits an identifier into lower-case words: placedAt is
// [placed at], HTTPServer is [http server], order_id is [order id]. A plural
// s is dropped (items is item).
func nameTokens(name string) []string {
	var words []string
	for _, w := range strings.Split(model.Kebab(name), "-") {
		if w != "" {
			words = append(words, singular(w))
		}
	}
	return words
}

// singular drops a plural s and a past -ed: items is item, ordered is
// order.
func singular(w string) string {
	if len(w) > 4 && strings.HasSuffix(w, "ed") && !strings.HasSuffix(w, "eed") {
		return w[:len(w)-2]
	}
	if len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") {
		return w[:len(w)-1]
	}
	return w
}

// contentWords are the words of free text, minus stopwords, singular.
func contentWords(text string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		for _, t := range nameTokens(w) {
			if !stopword[t] {
				out = append(out, t)
			}
		}
	}
	return out
}

var stopword = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`a an and are as at be by can do does for from has have how i in into
		is it its of on or our that the their them they this to us was we what when where which who why will with you your`) {
		m[singular(w)] = true
	}
	return m
}()

// nameSimilarity compares a field name with a property label.
func nameSimilarity(fieldWords []string, field, label string) float64 {
	labelWords := nameTokens(label)
	cover := 0.0
	if nf, nl := len(set(fieldWords)), len(set(labelWords)); nf > 0 && nl > 0 {
		shared := float64(len(intersect(fieldWords, labelWords)))
		cover = shared / float64(nf) * shared / float64(nl)
	}
	a, b := strings.ToLower(field), strings.ToLower(label)
	lev := 0.0
	if n := max(len(a), len(b)); n > 0 {
		lev = 1 - float64(levenshtein(a, b))/float64(n)
	}
	if lev <= levMin {
		lev = 0 // unrelated words of similar length still share letters
	}
	return max(cover, lev)
}

// overlap is the share of a's words that b has.
func overlap(a, b []string) float64 {
	as := set(a)
	if len(as) == 0 {
		return 0
	}
	return float64(len(intersect(a, b))) / float64(len(as))
}

func set(ws []string) map[string]bool {
	m := make(map[string]bool, len(ws))
	for _, w := range ws {
		m[w] = true
	}
	return m
}

func intersect(a, b []string) map[string]bool {
	bs := set(b)
	out := map[string]bool{}
	for _, w := range a {
		if bs[w] {
			out[w] = true
		}
	}
	return out
}

func levenshtein(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func clamp01(x float64) float64 { return math.Max(0, math.Min(1, x)) }

func round3(x float64) float64 { return math.Round(x*1e3) / 1e3 }
