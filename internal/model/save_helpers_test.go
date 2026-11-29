package model

// This file holds Save, for model's tests only: production writes go through core's edit
// (CLAUDE.md), which plans and commits in its own steps. Other packages'
// tests write a project with AssignIDs, Plan and Commit (modeltest cannot
// import model).

// Save gives new elements identities from ids (AssignIDs), plans the write
// (Plan) and applies it (Apply). Afterwards p's URIs, refs and positions
// describe the files as written, and its load baseline is the new files, so
// it can be changed and saved again. On a failed Apply it returns what was
// applied with the error, and p's URIs and positions are left as they were.
func Save(p *Project, fsys FS, ids IDs) (*Changes, error) {
	if err := AssignIDs(p, ids); err != nil {
		return nil, err
	}
	ch, err := Plan(p, fsys)
	if err != nil {
		return nil, err
	}
	return Commit(p, fsys, ch)
}
