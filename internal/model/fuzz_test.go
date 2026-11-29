package model

import (
	"os"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// FuzzLoadSave: whatever loads, saves; what is saved loads again, and a
// second save changes nothing. Each file gets its own input. The seeds run
// with the normal tests; go test -fuzz FuzzLoadSave explores further.
func FuzzLoadSave(f *testing.F) {
	read := func(name string) string {
		data, err := os.ReadFile(exampleDir + "/" + name)
		if err != nil {
			f.Fatal(err)
		}
		return string(data)
	}
	f.Add(read(ProjectFile), read(GlossaryFile), read(RequirementsFile),
		read("contexts/ordering/context.yaml"), read("contexts/ordering/objects/order.yaml"))
	f.Add(minimalProject, "terms: []\n", "requirements:\n  - {id: REQ-001, title: \"\\tx\\ny\", status: draft}\n",
		"name: A\n", "name: O\nkind: event\nfields:\n  - {name: a, type: string, enum: [yes, \"\\r\"]}\n")
	f.Add(minimalProject, "", "", "name: A\n", "name: O\nkind: event\nfields:\n  - {name: a, type: integer, enum: [1, 07, 2.50, null, ~, true, [x], {k: v}, \"\"]}\n")
	f.Add("project: {name: x, namespace: a.b}\n", "", "", "name: A\ndescription: \"\\u2028\"\n", "name: A1\nkind: entity\naggregate: A1\n")
	f.Fuzz(func(t *testing.T, project, glossary, reqs, ctx, obj string) {
		fsys := modeltest.NewMemFS(map[string]string{
			ProjectFile: project, GlossaryFile: glossary, RequirementsFile: reqs,
			"contexts/a/context.yaml": ctx, "contexts/a/objects/o.yaml": obj,
		})
		p, err := Load(fsys)
		if err != nil {
			return
		}
		if _, err := Save(p, fsys, testIDs()); err != nil {
			// Refusals (invalid names, conflicts) are fine; a render
			// mismatch or an untyped error is a bug.
			if code := problemCode(t, err); code == CodeRenderMismatch {
				t.Fatalf("render mismatch: %v", err)
			}
			return
		}
		again, err := Load(fsys)
		if err != nil {
			t.Fatalf("saved project does not load: %v", err)
		}
		ch, err := Save(again, fsys, testIDs())
		if err != nil {
			t.Fatalf("second save: %v", err)
		}
		if !ch.Empty() {
			t.Fatalf("second save changed files: %v", ops(ch))
		}
	})
}
