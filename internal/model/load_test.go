package model

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
	"github.com/SandwichLabs/domainforge/internal/textsafe/textsafetest"
)

const minimalProject = "project:\n  name: Shop\n  namespace: com.example.shop\n"

func withProject(files map[string]string) *modeltest.MemFS {
	if _, ok := files[ProjectFile]; !ok {
		files[ProjectFile] = minimalProject
	}
	return modeltest.NewMemFS(files)
}

func loadProblems(t *testing.T, fsys *modeltest.MemFS) []contract.Problem {
	t.Helper()
	p, err := Load(fsys)
	require.Error(t, err)
	assert.Nil(t, p)
	var ce *contract.Error
	require.ErrorAs(t, err, &ce)
	return ce.Problems
}

func TestLoad_RefusesADirectoryThatIsNotAProject(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"no domainforge.yaml": {},
		"tool config only":    {ProjectFile: "offline: true\n"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(modeltest.NewMemFS(files))
			require.Error(t, err)
			assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
			assert.Equal(t, CodeProjectNotFound, contract.ProblemsOf(err)[0].Code)
			assert.Equal(t, "domainforge init <name>", contract.ProblemsOf(err)[0].Hint)
		})
	}
}

// Every unreadable file is reported with file:line, together, and nothing
// panics.
func TestLoad_ReportsParseErrorsWithLocations(t *testing.T) {
	cases := []struct {
		name     string
		files    map[string]string
		location string
		contains string
	}{
		{"syntax error", map[string]string{GlossaryFile: "terms:\n  - name: A\n   bad: [\n"}, GlossaryFile + ":", "glossary.yaml"},
		{"unknown key", map[string]string{"contexts/a/context.yaml": "name: A\nsummary: typo\n"}, "contexts/a/context.yaml:2", `unknown key "summary"`},
		{"unknown field key", map[string]string{
			"contexts/a/context.yaml":       "name: A\n",
			"contexts/a/objects/order.yaml": "name: Order\nkind: aggregate\nfields:\n  - name: id\n    mandatory: true\n",
		}, "contexts/a/objects/order.yaml:5", `unknown key "mandatory"`},
		{"wrong shape", map[string]string{RequirementsFile: "requirements:\n  id: REQ-001\n"}, RequirementsFile + ":2", "must be a list"},
		{"bad bool", map[string]string{
			"contexts/a/context.yaml":   "name: A\n",
			"contexts/a/objects/o.yaml": "name: O\nkind: entity\nfields:\n  - name: id\n    identity: maybe\n",
		}, "contexts/a/objects/o.yaml:5", "true or false"},
		{"duplicate key", map[string]string{"contexts/a/context.yaml": "name: A\nname: B\n"}, "contexts/a/context.yaml:2", `sets "name" twice`},
		{"unknown project key", map[string]string{ProjectFile: minimalProject + "  owner: me\n"}, ProjectFile + ":4", `unknown key "owner"`},
		{"objects without context.yaml", map[string]string{"contexts/a/objects/o.yaml": "name: O\n"}, "contexts/a", "no context.yaml"},
		{"top level not a mapping", map[string]string{GlossaryFile: "- a\n"}, GlossaryFile + ":1", "must be a mapping"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			probs := loadProblems(t, withProject(c.files))
			require.NotEmpty(t, probs)
			assert.Equal(t, CodeParseError, probs[0].Code)
			assert.Equal(t, contract.SeverityError, probs[0].Severity)
			assert.Contains(t, probs[0].Location, c.location)
			assert.Contains(t, probs[0].Message, c.contains)
		})
	}
}

func TestLoad_ReportsEveryBrokenFile(t *testing.T) {
	probs := loadProblems(t, withProject(map[string]string{
		GlossaryFile:     "terms: [\n",
		RequirementsFile: "requirements:\n  - id: REQ-001\n    owner: me\n",
	}))
	require.Len(t, probs, 2)
	assert.Contains(t, probs[0].Location, GlossaryFile)
	assert.Equal(t, RequirementsFile+":3", probs[1].Location)
}

func TestLoad_RefusesReservedContextNames(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"by name":      {"contexts/terms/context.yaml": "name: Glossary\n"},
		"by directory": {"contexts/requirements/context.yaml": "name: Reqs\n"},
	} {
		t.Run(name, func(t *testing.T) {
			probs := loadProblems(t, withProject(files))
			require.Len(t, probs, 1)
			assert.Equal(t, CodeReservedName, probs[0].Code)
		})
	}
}

func TestLoad_SkipsLeftoverDirectoriesAndOtherFiles(t *testing.T) {
	p, err := Load(withProject(map[string]string{
		"contexts/a/context.yaml":     "name: A\n",
		"contexts/a/objects/README":   "not yaml",
		"contexts/a/notes.md":         "hand notes",
		"contexts/old/objects/.keep":  "",
		"contexts/stray.yaml":         "x: 1\n",
		"contexts/a/objects/sub/x.md": "",
	}))
	require.NoError(t, err)
	require.Len(t, p.Contexts, 1)
	assert.Empty(t, p.Contexts[0].Objects)
}

// Strings that YAML would read as numbers or booleans survive a round trip
// as strings.
func TestSave_QuotesStringsThatLookLikeOtherTypes(t *testing.T) {
	fsys := withProject(map[string]string{
		ProjectFile:                 "project:\n  name: Shop\n  namespace: com.example.shop\n  schemaorg_version: 30.1\n",
		"contexts/a/context.yaml":   "name: A\n",
		"contexts/a/objects/o.yaml": "name: O\nkind: value_object\nfields:\n  - name: answer\n    type: string\n    enum: [yes, no, 'true', '1.0', 2]\n",
	})
	p, err := Load(fsys)
	require.NoError(t, err)
	assert.Equal(t, "30.1", p.SchemaorgVersion)
	assert.Equal(t, []string{"yes", "no", "true", "1.0", "2"}, p.Contexts[0].Objects[0].Fields[0].Enum)
	p.Contexts[0].Objects[0].Fields[0].Enum[4] = "~"
	_, err = Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Contains(t, string(fsys.Files["contexts/a/objects/o.yaml"]), `enum: ["yes", "no", "true", "1.0", "~"]`)
	// An unchanged value keeps the form it was written in.
	assert.Contains(t, string(fsys.Files[ProjectFile]), "schemaorg_version: 30.1\n")

	again, err := Load(fsys)
	require.NoError(t, err)
	assert.Equal(t, "30.1", again.SchemaorgVersion)
	assert.Equal(t, []string{"yes", "no", "true", "1.0", "~"}, again.Contexts[0].Objects[0].Fields[0].Enum)
}

// Text with newlines, edge spaces, colons and hashes survives Load and Save
// twice, and the second Save writes nothing.
func TestSave_RoundTripsAwkwardStrings(t *testing.T) {
	fsys := withProject(map[string]string{})
	p, err := Load(fsys)
	require.NoError(t, err)
	p.Requirements = []*Requirement{{
		ID: "REQ-001", Title: "  padded  ", Status: "draft",
		Body:       "Line one: with a colon.\nLine two # not a comment.\n\n  Indented.",
		Acceptance: []string{"- starts like a list", "key: value", "#hash", "'quoted'", ""},
	}}
	p.Glossary = []*Term{{Name: "Line Item", Definition: "a: b # c"}}
	_, err = Save(p, fsys, testIDs())
	require.NoError(t, err)

	again, err := Load(fsys)
	require.NoError(t, err)
	assert.Equal(t, p.Requirements[0].Body, again.Requirements[0].Body)
	assert.Equal(t, p.Requirements[0].Title, again.Requirements[0].Title)
	assert.Equal(t, p.Requirements[0].Acceptance, again.Requirements[0].Acceptance)
	assert.Equal(t, "a: b # c", again.Glossary[0].Definition)
	assert.Equal(t, "df://com.example.shop/glossary/Line%20Item#"+p.Glossary[0].ID, again.Glossary[0].URI)
	ch, err := Save(again, fsys, testIDs())
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "%+v", ch)
}

func loadEnum(t *testing.T, enum string) (*Project, error) {
	t.Helper()
	return Load(withProject(map[string]string{
		ProjectFile:                 minimalProject,
		"contexts/a/context.yaml":   "name: A\n",
		"contexts/a/objects/o.yaml": "name: O\nkind: value_object\nfields:\n  - name: state\n    type: string\n    enum: " + enum + "\n",
	}))
}

// An enum item is a string; a number keeps its text; a null, a bool or a
// collection is model.bad_value naming the file, line, field and item.
func TestLoad_EnumItems(t *testing.T) {
	p, err := loadEnum(t, "[yes, 1, 2.50, 0x1F, '']")
	require.NoError(t, err, "an empty value loads, so it can be repaired")
	assert.Equal(t, []string{"yes", "1", "2.50", "0x1F", ""}, p.Contexts[0].Objects[0].Fields[0].Enum)

	for _, tc := range []struct{ name, enum, msg string }{
		{"null", "[number, null, other]", `item 2 of the enum of "state" is null; quote it`},
		{"tilde", "[a, ~]", `item 2 of the enum of "state" is null`},
		{"true", "[a, b, true]", `item 3 of the enum of "state" is a bool (true); quote it to mean the text ("true")`},
		{"false", "[False]", `item 1 of the enum of "state" is a bool`},
		{"tagged", "[!!bool x]", `item 1 of the enum of "state" is tagged !!bool ("x"); remove the !!bool tag`},
		{"list", "[[x]]", `the enum of "state" entries must be a string`},
		{"mapping", "[{k: v}]", `the enum of "state" entries must be a string`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadEnum(t, tc.enum)
			require.Error(t, err)
			probs := contract.ProblemsOf(err)
			require.NotEmpty(t, probs)
			assert.Contains(t, probs[0].Message, tc.msg)
			assert.Contains(t, probs[0].Message, "contexts/a/objects/o.yaml")
			assert.Equal(t, "contexts/a/objects/o.yaml:6", probs[0].Location)
			assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err), "a problem in a document is exit 1")
			if tc.name != "list" && tc.name != "mapping" {
				assert.Equal(t, CodeBadValue, probs[0].Code)
			}
		})
	}
}

// The other string lists refuse a null item too.
func TestLoad_NullInStringLists(t *testing.T) {
	_, err := Load(withProject(map[string]string{
		ProjectFile:                 minimalProject,
		"contexts/a/context.yaml":   "name: A\n",
		"contexts/a/objects/o.yaml": "name: O\nkind: value_object\nrequirements: [REQ-001, null]\n",
	}))
	require.Error(t, err)
	assert.Equal(t, CodeBadValue, contract.ProblemsOf(err)[0].Code)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "item 2 of requirements is null")
}

// A project that holds an empty or repeated enum value loads, validate
// reports it as structural, and a hand-written 07 equals 7.
func TestValidate_EnumEmptyAndDuplicates(t *testing.T) {
	p, err := Load(withProject(map[string]string{
		ProjectFile:                 minimalProject,
		"contexts/a/context.yaml":   "name: A\n",
		"contexts/a/objects/o.yaml": "name: O\nkind: value_object\nfields:\n  - {name: n, type: integer, enum: [7, 07, '']}\n",
	}))
	require.NoError(t, err)
	probs := Validate(t.Context(), p, Options{})
	require.True(t, BlocksWrite(probs), "%+v", probs)
	var msgs []string
	for _, pr := range probs {
		if pr.Code == CodeInvalid {
			msgs = append(msgs, pr.Message)
		}
	}
	assert.Len(t, msgs, 2, "%v", msgs)
}

// A hostile field name and a huge tagged item are echoed escaped and capped,
// and a non-string name is reported once.
func TestLoad_EnumMessagesEchoSafely(t *testing.T) {
	for _, name := range textsafetest.Seeds() {
		q := strconv.Quote(name)
		_, err := Load(withProject(map[string]string{
			ProjectFile:                 minimalProject,
			"contexts/a/context.yaml":   "name: A\n",
			"contexts/a/objects/o.yaml": "name: O\nkind: value_object\nfields:\n  - name: " + q + "\n    type: string\n    enum: [null, !!bool " + q + "]\n",
		}))
		require.Error(t, err)
		probs := contract.ProblemsOf(err)
		require.Len(t, probs, 2)
		for _, pr := range probs {
			assert.LessOrEqual(t, len(pr.Message), 500, "%q", pr.Message)
			for _, r := range pr.Message {
				assert.True(t, strconv.IsPrint(r), "%q holds %U", pr.Message, r)
			}
		}
	}
	_, err := Load(withProject(map[string]string{
		ProjectFile:                 minimalProject,
		"contexts/a/context.yaml":   "name: A\n",
		"contexts/a/objects/o.yaml": "name: O\nkind: value_object\nfields:\n  - name: [x]\n    type: string\n    enum: [a]\n",
	}))
	require.Error(t, err)
	assert.Len(t, contract.ProblemsOf(err), 1, "the field name is read once")
}
