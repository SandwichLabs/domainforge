package core

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// SchemaSuggestIn is the input to schema suggest.
type SchemaSuggestIn struct {
	Object  string `json:"object,omitempty" arg:"object" jsonschema:"the object to map: Context.Object (leave it out for all or context)"`
	Type    string `json:"type,omitempty" flag:"type" jsonschema:"score the fields against this schema.org type's properties (default: the object's mapping; without one, rank types for the object); one object only"`
	Limit   int    `json:"limit,omitempty" flag:"limit" short:"n" jsonschema:"candidates per field (default 3) or types (default 10); at most 50"`
	All     bool   `json:"all,omitempty" flag:"all" jsonschema:"a batch: every unmapped object (its types) and every unmapped field of a mapped object (its properties), one row each in targets"`
	Context string `json:"context,omitempty" flag:"context" jsonschema:"a batch, as all, of this context's objects only"`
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

// SchemaSuggestOut is the mapping view of an object, or a batch's rows.
type SchemaSuggestOut struct {
	For     string            `json:"for" jsonschema:"the object: Context.Object; for a batch, its context (empty for all)"`
	Schema  string            `json:"schema" jsonschema:"the object's current mapping, if any"`
	Type    string            `json:"type" jsonschema:"the type whose properties the fields were scored against; empty when ranking types"`
	Mode    string            `json:"mode" jsonschema:"hybrid when embeddings were used (for a batch: for every row), keyword when not"`
	Types   []SchemaHit       `json:"types" jsonschema:"without a type: schema.org types for the object, best first"`
	Fields  []FieldSuggestion `json:"fields" jsonschema:"with a type: each field's best properties"`
	Batch   bool              `json:"batch" jsonschema:"true for a batch (all or context): the rows are in targets, and types and fields are empty"`
	Targets []SuggestTarget   `json:"targets" jsonschema:"a batch's rows, in model order: one per unmapped object and per unmapped field of a mapped object"`
}

// SuggestTarget is one row of a batch suggest: an unmapped object, with
// the types single suggest ranks for it, or an unmapped, non-custom field
// of a mapped object, with the candidates single suggest gives it.
type SuggestTarget struct {
	Target     string               `json:"target" jsonschema:"the element: Context.Object or Context.Object.field"`
	Kind       string               `json:"kind" jsonschema:"object (types ranked) or field (properties of its object's type ranked)"`
	Object     string               `json:"object" jsonschema:"the object: Context.Object"`
	Type       string               `json:"type" jsonschema:"for a field, its object's mapping, whose properties were scored; empty for an object"`
	FieldType  string               `json:"field_type" jsonschema:"for a field, its type"`
	Identity   bool                 `json:"identity" jsonschema:"for a field, the object's identity field: only identifier properties are candidates"`
	Mode       string               `json:"mode" jsonschema:"hybrid when embeddings were used for this row, keyword when not"`
	Types      []SchemaHit          `json:"types" jsonschema:"for an object, schema.org types, best first"`
	Candidates []PropertySuggestion `json:"candidates" jsonschema:"for a field, the best properties, best first"`
}

const (
	defaultFieldCandidates = 3
	defaultTypeCandidates  = 10
	maxSuggestLimit        = 50
	// MaxSuggestTargets is the most rows one batch suggest may have; past
	// it the batch fails before reading the database. It is under the
	// hosted API's cap on one match's texts (schemaapi.MaxTexts), so one
	// type's fields always fit one call.
	MaxSuggestTargets = 200
	// SuggestBudget bounds a batch suggest's database and embedding
	// calls; the rows it does not reach are left out, with a warning.
	SuggestBudget = 30 * time.Second
)

// Problem codes of a batch suggest.
const (
	CodeSuggestTooLarge   = "schema.suggest.too_large"  // a batch of more than MaxSuggestTargets rows (exit 2)
	CodeSuggestUnfinished = "schema.suggest.unfinished" // warning: the time budget ran out before some rows
)

// SchemaSuggest proposes schema.org mappings for an object and its fields.
func SchemaSuggest() Op[SchemaSuggestIn, SchemaSuggestOut] {
	return Op[SchemaSuggestIn, SchemaSuggestOut]{
		Meta: Meta{Name: "schema.suggest", Path: []string{"schema", "suggest"}, Tool: "schema_suggest", ReadOnly: true,
			Summary: "Suggest schema.org mappings: types for an object, or for each field the best properties of a type, with confidence scores; or a batch over every unmapped object and field"},
		Run: runSchemaSuggest,
	}
}

func runSchemaSuggest(ctx context.Context, d Deps, in SchemaSuggestIn) (Result[SchemaSuggestOut], error) {
	if in.Limit < 0 || in.Limit > maxSuggestLimit {
		return Result[SchemaSuggestOut]{}, usage(CodeSearchBadLimit,
			fmt.Sprintf("limit must be between 1 and %d, got %d", maxSuggestLimit, in.Limit), "")
	}
	batch := in.All || in.Context != ""
	switch {
	case in.All && in.Context != "":
		return Result[SchemaSuggestOut]{}, usage(CodeBadValue, "ask for all objects or one context's, not both", "domainforge schema suggest --all")
	case batch && in.Object != "":
		return Result[SchemaSuggestOut]{}, usage(CodeBadValue, "give one object, or ask for a batch (all or a context), not both", "domainforge schema suggest "+quote(in.Object))
	case batch && in.Type != "":
		return Result[SchemaSuggestOut]{}, usage(CodeBadValue, "a type applies to one object; a batch scores each mapped object against its own mapping", "domainforge schema suggest --all")
	case !batch && strings.TrimSpace(in.Object) == "":
		return Result[SchemaSuggestOut]{}, usage(CodeBadValue, "give the object to map, or ask for a batch (all or a context)", "domainforge schema suggest --all")
	}
	p, _, err := loadProject(d)
	if err != nil {
		return Result[SchemaSuggestOut]{}, err
	}
	if batch {
		return suggestBatch(ctx, d, p, in)
	}
	c, o, err := findObject(p, in.Object)
	if err != nil {
		return Result[SchemaSuggestOut]{}, err
	}
	if d.Schema == nil {
		return Result[SchemaSuggestOut]{}, fmt.Errorf("schema.suggest: no SchemaDB in Deps")
	}
	ref := objRef(c, o)
	out := SchemaSuggestOut{For: ref, Schema: o.Schema, Types: []SchemaHit{}, Fields: []FieldSuggestion{}, Targets: []SuggestTarget{}}
	typ := in.Type
	if typ == "" {
		typ = o.Schema
	}
	if typ == "" {
		types, mode, probs, err := rankTypes(ctx, d, o, in.Limit)
		if err != nil {
			return Result[SchemaSuggestOut]{}, err
		}
		out.Types, out.Mode = types, mode
		next := []string{}
		if len(out.Types) > 0 {
			top := out.Types[0].ID
			next = append(next, "domainforge schema suggest "+quote(out.For)+" --type "+top, "domainforge schema map "+quote(out.For)+" "+top)
		}
		return Result[SchemaSuggestOut]{Data: out, Problems: probs, Next: next}, nil
	}
	if typ, err = TermID(typ); err != nil {
		return Result[SchemaSuggestOut]{}, err
	}
	matcher, err := propertyMatcher(d)
	if err != nil {
		return Result[SchemaSuggestOut]{}, err
	}
	m, err := matcher.MatchProperties(ctx, PropertyQuery{Type: typ, Texts: fieldTexts(o.Fields)})
	if err != nil {
		return Result[SchemaSuggestOut]{}, err
	}
	if err := checkMatchedType(m, typ, ref); err != nil {
		return Result[SchemaSuggestOut]{}, err
	}
	out.Type, out.Mode = m.Type.ID, matchMode(m)
	out.Fields = scoreFields(model.Resolve(p), o, m, m.Similarity, o.Fields, cmp.Or(in.Limit, defaultFieldCandidates))
	next := []string{}
	for _, fs := range out.Fields {
		if proposeField(fs.Schema, fs.Custom, fs.Identity, fs.Candidates) {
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

// propertyMatcher is the schema.org seam's PropertyMatcher, or db.unavailable.
func propertyMatcher(d Deps) (PropertyMatcher, error) {
	matcher, ok := d.Schema.(PropertyMatcher)
	if !ok {
		return nil, contract.Fail(contract.ExitUnavailable, CodeDBUnavailable,
			"this schema.org source cannot list a type's properties", "use the domainforge CLI")
	}
	return matcher, nil
}

// checkMatchedType refuses a property or enumeration member given as the
// type to score against.
func checkMatchedType(m PropertyMatches, typ, ref string) error {
	if m.Type.Kind == "property" || m.Type.Kind == "member" {
		return usage(CodeWrongKind,
			fmt.Sprintf("%s is a schema.org %s; give a type", typ, m.Type.Kind), "domainforge schema suggest "+quote(ref))
	}
	return nil
}

func matchMode(m PropertyMatches) string {
	if m.Similarity != nil {
		return ModeHybrid
	}
	return ModeKeyword
}

// proposeField reports whether next proposes mapping a field to its best
// candidate. Identity fields are often internal keys: suggest lists
// identifier candidates for them, but next does not push a mapping.
func proposeField(schema string, custom, identity bool, cands []PropertySuggestion) bool {
	return schema == "" && !custom && !identity && len(cands) > 0 && cands[0].Score >= nextFloor
}

func fieldTexts(fields []*model.Field) []string {
	texts := make([]string, len(fields))
	for i, f := range fields {
		texts[i] = fieldText(f)
	}
	return texts
}

// scoreFields ranks m's properties for each of fields (some or all of
// o's); sims[i], when sims is not nil, is fields[i]'s row of similarities.
func scoreFields(r *model.Resolution, o *model.Object, m PropertyMatches, sims [][]float64, fields []*model.Field, limit int) []FieldSuggestion {
	targets := fieldTargets(r, o)
	owner := append(nameTokens(o.Name), nameTokens(m.Type.Label)...)
	out := make([]FieldSuggestion, 0, len(fields))
	for i, f := range fields {
		var row []float64
		if sims != nil {
			row = sims[i]
		}
		out = append(out, FieldSuggestion{
			Field: f.Name, Type: f.Type, Schema: f.Schema, Custom: f.Custom, Identity: f.Identity,
			Candidates: rankProperties(f, fieldContext{target: targets[f].schema, targetWords: targets[f].words, ownerWords: owner}, m.Properties, row, limit),
		})
	}
	return out
}

// rankTypes ranks schema.org types for an object: a hybrid search on its
// name, description and field names, keeping types and enumerations.
func rankTypes(ctx context.Context, d Deps, o *model.Object, limit int) ([]SchemaHit, string, []contract.Problem, error) {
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
		return nil, "", nil, err
	}
	types := []SchemaHit{}
	for _, h := range res.Hits {
		if h.Kind != "property" && h.Kind != "member" && len(types) < limit {
			types = append(types, h)
		}
	}
	probs := res.Problems
	if probs == nil {
		probs = []contract.Problem{}
	}
	return types, res.Mode, probs, nil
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
func fieldTargets(r *model.Resolution, o *model.Object) map[*model.Field]heldObject {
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
