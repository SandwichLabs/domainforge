package expr

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

const (
	goodUUID = "00000000-0000-4000-8000-000000000001"
	otherID  = "00000000-0000-4000-8000-0000000000c1"
)

// formatProject is the checkout example's Order with a field of each kind
// the formats apply to.
func formatProject(t testing.TB) (*model.Project, *model.Scope, *model.Context, *model.Object) {
	t.Helper()
	p := example(t)
	c, o := object(p, "Ordering", "Order")
	o.Fields = append(o.Fields,
		&model.Field{Name: "site", Type: "uri"},
		&model.Field{Name: "mail", Type: "string", Format: "email", Pattern: "^[a-z]"},
		&model.Field{Name: "ids", Type: "list uuid"},
		&model.Field{Name: "both", Type: "uuid", Format: "email"},
		&model.Field{Name: "same", Type: "uuid", Format: "uuid"},
		&model.Field{Name: "born", Type: "string", Format: "iri"},
		&model.Field{Name: "owners", Type: "list ref Customer"},
		&model.Field{Name: "n", Type: "integer", Format: "uuid"}, // rule.bad_constraint: a format on a number
	)
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	return p, sc, c, o
}

func issueTexts(fs model.InstanceFields) []string {
	var out []string
	for _, is := range fs.Issues {
		out = append(out, is.Path+":"+is.Kind+":"+is.Message)
	}
	return out
}

func TestFormat_IssuesAndOrder(t *testing.T) {
	p, sc, _, o := formatProject(t)
	ctx := context.Background()
	check := func(extra string) model.InstanceFields {
		m := payload(t, validOrder)
		m["id"] = goodUUID
		m["customer"] = otherID
		for k, v := range payload(t, "{"+extra+"}") {
			m[k] = v
		}
		fs, err := model.CheckInstance(ctx, p, sc, o, m)
		require.NoError(t, err)
		return fs
	}
	assert.Empty(t, check(`"site": "https://example.com/a?b=c", "mail": "a@b.co", "ids": ["`+goodUUID+`"], "same": "`+goodUUID+`", "born": "yesterday", "owners": ["`+otherID+`"]`).Issues)

	got := issueTexts(check(`"id": "o1", "customer": "c1", "site": "//example.com", "ids": ["` + goodUUID + `", "x"], "same": "no", "owners": ["` + otherID + `", "c2"]`))
	assert.Equal(t, []string{
		"id:format:id: it is not a valid uuid (8-4-4-4-12 hexadecimal digits, 36 characters)",
		"customer:format:customer: it is not a valid uuid, the format of Customer's identity (8-4-4-4-12 hexadecimal digits, 36 characters)",
		"site:format:site: it is not a valid uri (RFC 3986 with a scheme, at most 8192 characters)",
		"ids[1]:format:ids[1]: it is not a valid uuid (8-4-4-4-12 hexadecimal digits, 36 characters)",
		"same:format:same: it is not a valid uuid (8-4-4-4-12 hexadecimal digits, 36 characters)",
		"owners[1]:format:owners[1]: it is not a valid uuid, the format of Customer's identity (8-4-4-4-12 hexadecimal digits, 36 characters)",
	}, got, "field order, an element at its own path, agreeing type and format one check")

	// pattern, then format, both listed
	assert.Equal(t, []string{"mail:pattern", "mail:format"}, kindsOf(check(`"mail": "A"`), "mail"))
	// a type and a format that disagree: the type's, then the format's
	assert.Equal(t, []string{"both:format", "both:format"}, kindsOf(check(`"both": "x"`), "both"))
	assert.Equal(t, []string{"both:format"}, kindsOf(check(`"both": "`+goodUUID+`"`), "both"), "a uuid is no email")
	assert.Equal(t, []string{"both:format"}, kindsOf(check(`"both": "a@b.co"`), "both"), "an email is no uuid")
	// a format that is not checked, and one on a number: no issue
	assert.Empty(t, kindsOf(check(`"born": "x", "n": 1`), "born"))
	// a value that did not convert has no format issue
	assert.Equal(t, []string{"site:type"}, kindsOf(check(`"site": 5`), "site"))
}

func kindsOf(fs model.InstanceFields, path string) []string {
	var out []string
	for _, is := range fs.Issues {
		if is.Path == path || strings.HasPrefix(is.Path, path+"[") {
			out = append(out, is.Path+":"+is.Kind)
		}
	}
	return out
}

// The identity a ref holds is the first identity field; none, or an
// identity of another type, checks nothing.
func TestFormat_RefsUseTheFirstIdentity(t *testing.T) {
	p, _, c, _ := formatProject(t)
	_, cust := object(p, "Ordering", "Customer")
	r := model.Resolve(p)
	ref := &model.Field{Name: "who", Type: "ref Customer"}
	_, order := object(p, "Ordering", "Order")
	got := model.FieldFormats(r, order, ref)
	require.Len(t, got, 1)
	assert.Equal(t, "uuid", got[0].Name)
	assert.Equal(t, "Customer", got[0].Of)

	cust.Fields = append(cust.Fields, &model.Field{Name: "code", Type: "email", Identity: true})
	r = model.Resolve(p)
	got = model.FieldFormats(r, order, ref)
	require.Len(t, got, 1)
	assert.Equal(t, "uuid", got[0].Name, "the first of two decides")
	assert.Contains(t, validateCodes(p), model.CodeMultipleIdentity)

	for _, f := range cust.Fields {
		f.Identity = false
	}
	assert.Empty(t, model.FieldFormats(model.Resolve(p), order, ref), "no identity: nothing")
	cust.Fields[0].Identity = true
	cust.Fields[0].Type = "integer"
	assert.Empty(t, model.FieldFormats(model.Resolve(p), order, ref), "an integer identity: nothing")
	assert.Empty(t, model.FieldFormats(nil, order, ref), "no resolution: nothing")
	_ = c
}

func validateCodes(p *model.Project) []string {
	var out []string
	for _, pr := range validate(p) {
		out = append(out, pr.Code)
	}
	return out
}

// A value of any size the payload allows is the one format issue, never a
// constraint_error: the cap is checked before the expression, in core and
// in rule test's CEL alike.
func TestFormat_HostileValuesAreBounded(t *testing.T) {
	p, sc, c, o := formatProject(t)
	ctx := context.Background()
	for _, n := range []int{37, 9000, 28000} {
		m := payload(t, validOrder)
		m["id"], m["customer"] = goodUUID, otherID
		m["site"] = "http://a/" + strings.Repeat("%41", n/3)
		m["mail"] = "a@" + strings.Repeat("b", n)
		fs, err := model.CheckInstance(ctx, p, sc, o, m)
		require.NoError(t, err)
		for _, is := range fs.Issues {
			assert.NotEqual(t, model.IssueConstraintError, is.Kind, is.Message)
		}
		assert.NotContains(t, strings.Join(issueTexts(fs), "\n"), strings.Repeat("b", 50), "a value is never quoted")
	}
	// rule test's CEL on the field says what CheckInstance does: fail
	// exactly on a format issue, never an error, on any size.
	for _, name := range []string{"site", "mail", "ids", "both", "owners"} {
		f := model.FieldNamed(o, name)
		if !f.HasConstraints() {
			f.MinLength = new(0) // a field's row needs a constraint; the format is in it too
		}
		e, iss := model.FieldCheck(p, sc, c, o, f)
		require.Empty(t, iss, name)
		vals := []any{"http://a/b", "//a/b", "a@b.co", "a", goodUUID, "x", strings.Repeat("a", 30000), "http://a/" + strings.Repeat("a", 30000)}
		for _, v := range vals {
			var val any = v
			switch name {
			case "ids", "owners":
				val = []any{v}
			}
			m := map[string]any{name: val}
			got, err := model.CheckInstance(ctx, p, sc, o, m)
			require.NoError(t, err)
			broken := false
			for _, is := range got.Issues {
				if is.Path == name || strings.HasPrefix(is.Path, name+"[") {
					assert.NotEqual(t, model.IssueConstraintError, is.Kind, is.Message)
					broken = broken || is.Kind == model.IssueFormat || is.Kind == model.IssueConstraint || is.Kind == model.ConstraintPattern
				}
			}
			res := model.Evaluate(ctx, e, model.ObjectVars(m))
			assert.NotEqual(t, model.ResultError, res.Result, "%s: %s", name, res.Error)
			assert.Equal(t, broken, res.Result == model.ResultFail, "%s = %.20v: rule test %s", name, v, res.Result)
		}
	}
}

func TestFormat_ValidateProblems(t *testing.T) {
	p, _, _, o := formatProject(t)
	model.FieldNamed(o, "born").Enum = []string{"x"}
	model.FieldNamed(o, "site").Enum = []string{"http://a", "nope"}
	probs := validate(p)
	var msgs []string
	for _, pr := range probs {
		msgs = append(msgs, pr.Code+" "+string(pr.Severity)+" "+pr.Message)
	}
	all := strings.Join(msgs, "\n")
	assert.Contains(t, all, "model.format_unchecked info Order.born: the format iri is not checked")
	assert.Contains(t, all, "rule.bad_constraint warning Order.both is an uuid, but its format is email: a value must be valid in both")
	assert.Contains(t, all, `rule.bad_constraint warning Order.site has the format uri, but its enum has "nope", which is not valid in it`)
	assert.Equal(t, 1, strings.Count(all, "model.format_unchecked"), "once per field")
	assert.NotContains(t, all, "Order.same is a uuid, but", "agreeing")
}
