package model

import (
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// LoadReads reports whether Load looks at the entry at p (slash-separated,
// relative to the project's root) when it is a directory (dir) or a file:
// domainforge.yaml, glossary.yaml or glossary/<shard>.yaml,
// requirements.yaml or requirements/<shard>.yaml, and each directory of
// contexts/ with its context.yaml and the .yaml files directly in its
// objects/ and flows/. Nothing else of a project's directory is read. A
// symbolic link or another irregular entry is what Load would look at
// when it is either (callers ask both): Load refuses it there.
//
// fold, for a disk that folds case, matches the fixed names (contexts,
// context.yaml, objects …) ignoring case, as the disk would open them;
// the names Load picks from a listing (a shard's, a .yaml suffix) are
// matched as listed, as Load matches them.
//
// The files API's import walk (filesapi) lists only these, so a disk
// project's import in the playground reads what native loading reads;
// TestLoadReads_IsWhatLoadOpens holds the two together.
func LoadReads(p string, dir, fold bool) bool {
	is := func(a, b string) bool { return a == b || (fold && strings.EqualFold(a, b)) }
	segs := strings.Split(p, "/")
	switch len(segs) {
	case 1:
		if dir {
			return is(p, GlossaryDir) || is(p, RequirementsDir) || is(p, ContextsDir)
		}
		return is(p, ProjectFile) || is(p, GlossaryFile) || is(p, RequirementsFile)
	case 2:
		switch {
		case is(segs[0], GlossaryDir), is(segs[0], RequirementsDir):
			base, ok := strings.CutSuffix(segs[1], ".yaml")
			return !dir && ok && IsShardName(base)
		case is(segs[0], ContextsDir):
			return dir
		}
	case 3:
		if !is(segs[0], ContextsDir) {
			return false
		}
		if dir {
			return is(segs[2], "objects") || is(segs[2], "flows")
		}
		return is(segs[2], "context.yaml")
	case 4:
		return !dir && is(segs[0], ContextsDir) && (is(segs[2], "objects") || is(segs[2], "flows")) &&
			strings.HasSuffix(segs[3], ".yaml")
	}
	return false
}

// ProjectFileImports are the imports: entries of a domainforge.yaml's
// bytes, decoded as Load decodes them (each entry's path exactly as Load
// gives it to the import opener). A file that does not load as a project
// file (no project: section, YAML that does not parse, an unknown key in
// a model section) is an error: it declares no import.
func ProjectFileImports(data []byte) ([]*Import, error) {
	l := &loader{fsys: MapFS(map[string][]byte{ProjectFile: data}), hashes: map[string]string{}}
	p, err := l.project()
	if err != nil {
		return nil, err
	}
	if len(l.probs) > 0 {
		return nil, contract.Problems(contract.ExitInvalid, capProblems(l.probs))
	}
	return p.Imports, nil
}
