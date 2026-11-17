package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
)

// configStore is the native core.ConfigFiles: the files config.Load reads,
// resolved again key by key so each value's source can be told.
type configStore struct {
	src     config.Sources
	flags   map[string]string // keys set on the command line, with their values
	loadErr error             // why config.Load failed, for the config commands
}

func (s *configStore) Paths() config.Paths { return config.FindPaths(s.src) }

func (s *configStore) Settings() ([]config.Setting, []contract.Problem) {
	settings, probs := config.Explain(s.src, s.flags)
	// Shown, not fatal: the config commands are how it gets fixed. Explain
	// usually says the same thing more precisely; add what it does not.
	for _, p := range contract.ProblemsOf(s.loadErr) {
		if s.loadErr == nil {
			break
		}
		p.Severity = contract.SeverityWarning
		same := func(q contract.Problem) bool {
			return q.Message == p.Message || (q.Code == p.Code && q.Location != "" && strings.Contains(p.Message, q.Location))
		}
		if !slices.ContainsFunc(probs, same) {
			probs = append(probs, p)
		}
	}
	return settings, probs
}

// reload loads the configuration again, as the next command will, so
// problems reported after a write are current.
func (s *configStore) reload() {
	_, s.loadErr = config.Load(withFlags(s.flags), s.src)
}

func (s *configStore) ReadUser() ([]byte, error) {
	path, _ := config.UserFilePath(s.src.UserFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, contract.Fail(contract.ExitUnavailable, "config.unreadable",
			fmt.Sprintf("cannot read %s: %v", path, err), "domainforge config path")
	}
	return data, nil
}

// WriteUser writes beside the file and renames over it, so a crash leaves
// the old file or the new one; a symbolic link is written through instead.
// A new file is private (0600): it may come to hold an embedding server's
// URL.
func (s *configStore) WriteUser(data []byte) error {
	path, from := config.UserFilePath(s.src.UserFile)
	if from == config.SourceDefault {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
	} else if _, err := os.Stat(filepath.Dir(path)); err != nil {
		// A path given with --config or DOMAINFORGE_CONFIG may be a typo:
		// create the file, never a directory tree for it.
		return fmt.Errorf("the directory of %s does not exist", path)
	}
	defer s.reload()
	mode := os.FileMode(0o600)
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			// Write through a linked file (dotfile managers), keeping the link.
			return os.WriteFile(path, data, 0o600)
		}
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// changedFlags returns the config keys set by global flags on this
// command line.
func (a *app) changedFlags(cmd *cobra.Command) map[string]string {
	out := map[string]string{}
	for key, name := range map[string]string{"output": "output", "no_input": "no-input", "offline": "offline"} {
		if f := cmd.Flags().Lookup(name); f != nil && f.Changed {
			out[key] = f.Value.String()
		}
	}
	if a.jsonFlag {
		out["output"] = config.OutputJSON
	}
	return out
}

// isConfigCommand reports whether cmd is one of the config commands, which
// run even when the configuration does not load.
func isConfigCommand(cmd *cobra.Command) bool {
	return cmd.Parent() != nil && cmd.Parent().Name() == "config" && cmd.Annotations["operation"] != ""
}
