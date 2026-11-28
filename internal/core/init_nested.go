package core

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// CodeInitInsideProject is init below another project (a warning).
const CodeInitInsideProject = "init.inside_project"

// initInside checks init's directory against an outer project, found by
// the project search from the directory's parent (docs/project-format.md,
// Finding the project, Nesting): inside its contexts/, gen/ or an output
// it refuses (project.nested); elsewhere inside it, a warning. Natively
// only, and only where the search is wired (Deps.FindProject).
func initInside(d Deps) ([]contract.Problem, error) {
	if d.FindProject == nil || d.OpenFiles == nil || d.ProjectDir == "" {
		return nil, nil
	}
	dir := realOf(d.RealPath, d.ProjectDir)
	open := func(p string) (Files, error) { return d.OpenFiles(p, false) }
	// The search starts at the nearest existing parent: init may make the
	// directory and its parents.
	start := filepath.Dir(dir)
	for i := 0; i < MaxSearchLevels; i++ {
		if f, err := open(start); err == nil {
			closeFiles(f)
			break
		}
		if filepath.Dir(start) == start {
			return nil, nil
		}
		start = filepath.Dir(start)
	}
	s := d.FindProject(start)
	if s.Dir == "" {
		return nil, nil
	}
	outer := realOf(d.RealPath, s.Dir)
	r, err := filepath.Rel(outer, dir)
	if err != nil || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return nil, nil
	}
	rel := filepath.ToSlash(r)
	up, _ := filepath.Rel(dir, outer)
	up = filepath.ToSlash(up)
	if what := insideModel(open, outer, rel); what != "" {
		return nil, contract.Fail(contract.ExitUsage, CodeProjectNested,
			fmt.Sprintf("%s is inside the project at %s, in its %s: that project would read or write it", d.ProjectDir, up, what),
			"domainforge init <name> --project <a directory outside "+up+">")
	}
	return []contract.Problem{{
		Code: CodeInitInsideProject, Severity: contract.SeverityWarning,
		Message: fmt.Sprintf("the new project is inside the project at %s; commands run in here use the new one, as the nearest", up),
	}}, nil
}

// insideModel names the part of the outer project rel (a slash path from
// it) is in: contexts/, gen/, an output its domainforge.yaml sets, or a
// directory holding a file its manifest lists; "" when none.
func insideModel(open func(string) (Files, error), outer, rel string) string {
	under := func(dir string) bool {
		dir = strings.TrimSuffix(path.Clean(dir), "/")
		return dir != "." && dir != "" && (rel == dir || strings.HasPrefix(rel, dir+"/"))
	}
	for _, d := range []string{"contexts", "gen"} {
		if under(d) {
			return d + "/"
		}
	}
	files, err := open(outer)
	if err != nil {
		return ""
	}
	defer closeFiles(files)
	if data, _, err := config.ReadProjectFS(files); err == nil {
		for _, o := range model.GenOutputs(data) {
			if path.Ext(o) != "" {
				o = path.Dir(o)
			}
			if under(o) {
				return "output " + o
			}
		}
	}
	if m := gen.ReadManifest(files); m != nil {
		for _, e := range m.Files {
			if dir := path.Dir(e.Path); under(dir) {
				return "generated files in " + dir
			}
		}
	}
	return ""
}
