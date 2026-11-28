package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/viper"
)

// MaxProjectFile is the most of a project's domainforge.yaml config reads
// (and the project search looks at): a larger one is config.invalid.
const MaxProjectFile = 1 << 20

// ProjectRead reads a project's domainforge.yaml for the config layer
// (Sources.ReadProject): its bytes and whether it is there. A missing
// file is (nil, false, nil); a file that is not regular, is over
// MaxProjectFile or does not read is an error, which Load reports as
// config.invalid naming the file.
type ProjectRead func() (data []byte, exists bool, err error)

// readProject reads src's project file: through ReadProject when set,
// else through the OS with the same checks.
func (src Sources) readProject() ([]byte, bool, error) {
	if src.ReadProject != nil {
		return src.ReadProject()
	}
	if src.ProjectDir == "" {
		return nil, false, nil
	}
	return ReadProjectOS(filepath.Join(src.ProjectDir, ProjectFile))
}

// ReadProjectOS reads path as a project file: a regular file (a link
// followed, as library callers always have) of at most MaxProjectFile.
func ReadProjectOS(path string) ([]byte, bool, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if !fi.Mode().IsRegular() {
		return nil, true, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = f.Close() }()
	return ReadCapped(f, path)
}

// ReadProjectFS reads ProjectFile from fsys the way the model loads it:
// a regular file (fs.Stat, so a link inside fsys is read through and one
// leaving it fails) of at most MaxProjectFile.
func ReadProjectFS(fsys fs.FS) ([]byte, bool, error) {
	fi, err := fs.Stat(fsys, ProjectFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if !fi.Mode().IsRegular() {
		return nil, true, fmt.Errorf("%s is not a regular file", ProjectFile)
	}
	f, err := fsys.Open(ProjectFile)
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = f.Close() }()
	return ReadCapped(f, ProjectFile)
}

// ReadCapped reads r whole, failing past MaxProjectFile.
func ReadCapped(r io.Reader, name string) ([]byte, bool, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxProjectFile+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) > MaxProjectFile {
		return nil, true, fmt.Errorf("%s is over %d bytes", name, MaxProjectFile)
	}
	return data, true, nil
}

// yamlViper reads data (YAML) into a new viper.
func yamlViper(data []byte) (*viper.Viper, error) {
	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(bytes.NewReader(data)); err != nil {
		return nil, err
	}
	return v, nil
}

// ProjectFault is the first key a project file's bytes set that would
// make Load refuse it: a user-only key, or a value CheckValue refuses
// ("" when none). err when the bytes do not read as YAML config. The
// project search stops at a parent with one (docs/project-format.md,
// Finding the project): it would fail every command below it.
func ProjectFault(data []byte) (string, error) {
	probe, err := yamlViper(data)
	if err != nil {
		return "", err
	}
	if k := userOnlyKeyOf(probe); k != "" {
		return k, nil
	}
	for _, k := range Keys {
		if !probe.IsSet(k) || probe.Get(k) == nil {
			continue
		}
		if _, err := CheckValue(k, rawValue(probe, k)); err != nil {
			return k, nil
		}
	}
	return "", nil
}
