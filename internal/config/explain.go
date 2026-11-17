package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/viper"
	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Where a resolved value came from, in precedence order.
const (
	SourceFlag    = "flag"
	SourceEnv     = "env"
	SourceProject = "project"
	SourceUser    = "user"
	SourceDefault = "default"
)

// Setting is one key's resolved value and where it came from.
type Setting struct {
	Key    string
	Value  string // booleans as true or false
	Type   string // string or bool
	Source string // SourceFlag … SourceDefault
	Env    string // the environment variable that sets it
	// UserOnly keys cannot come from a project file.
	UserOnly bool
}

// KeyType is a key's value type: "bool" or "string".
func KeyType(key string) string {
	switch key {
	case "no_input", "offline", "db.auto_pull", "tui.mouse":
		return "bool"
	}
	return "string"
}

// EnvVar is the environment variable for key: DOMAINFORGE_EMBED_URL for
// embed.url.
func EnvVar(key string) string {
	return EnvPrefix + "_" + strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
}

// CheckValue validates raw as a value for key with the rules Load applies,
// and returns it typed as a file should store it (bool or string). An
// unknown key is config.unknown_key; a bad value config.invalid (exit 2).
func CheckValue(key, raw string) (any, error) {
	if !slices.Contains(Keys, key) {
		return nil, contract.Fail(contract.ExitUsage, "config.unknown_key",
			fmt.Sprintf("there is no config key %q; keys: %s", key, strings.Join(Keys, ", ")),
			"domainforge config list")
	}
	if KeyType(key) == "bool" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, contract.Fail(contract.ExitUsage, "config.invalid",
				fmt.Sprintf("%s must be true or false, got %q", key, raw), "domainforge config set "+key+" true")
		}
		return b, nil
	}
	if vs := allowed(key); vs != nil && !slices.Contains(vs, raw) {
		return nil, contract.Fail(contract.ExitUsage, "config.invalid",
			fmt.Sprintf("%s must be one of %s, got %q", key, strings.Join(vs, ", "), raw), "domainforge config set "+key+" "+vs[0])
	}
	return raw, nil
}

// Paths says which config files a command reads.
type Paths struct {
	User string
	// UserFrom is how the user file was chosen: flag (--config), env
	// (DOMAINFORGE_CONFIG) or default.
	UserFrom      string
	UserExists    bool
	Project       string // empty without a project directory
	ProjectExists bool
}

// UserFilePath is the user config file: explicit (--config), else
// $DOMAINFORGE_CONFIG, else ConfigDir()/config.yaml.
func UserFilePath(explicit string) (path, from string) {
	switch {
	case explicit != "":
		return explicit, SourceFlag
	case os.Getenv(ConfigEnv) != "":
		return os.Getenv(ConfigEnv), SourceEnv
	}
	return filepath.Join(ConfigDir(), "config.yaml"), SourceDefault
}

// FindPaths reports the config files src names and whether they exist.
func FindPaths(src Sources) Paths {
	var p Paths
	p.User, p.UserFrom = UserFilePath(src.UserFile)
	p.UserExists = exists(p.User)
	if src.ProjectDir != "" {
		p.Project = filepath.Join(src.ProjectDir, ProjectFile)
		p.ProjectExists = exists(p.Project)
	}
	return p
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Explain resolves every key in Keys the way Load does and says where each
// value came from. flags holds the keys set on the command line, with their
// values. A config file that does not read is skipped and reported in
// problems (as warnings) rather than failing, so a broken configuration
// can be inspected and repaired.
func Explain(src Sources, flags map[string]string) ([]Setting, []contract.Problem) {
	defaults := viper.New()
	setDefaults(defaults, src)
	var probs []contract.Problem
	var user, project *viper.Viper
	if !src.NoFiles {
		paths := FindPaths(src)
		user = readLayer(paths.User, &probs)
		if paths.Project != "" {
			project = readLayer(paths.Project, &probs)
		}
	}
	out := make([]Setting, 0, len(Keys))
	for _, k := range Keys {
		s := Setting{Key: k, Type: KeyType(k), Env: EnvVar(k), UserOnly: slices.Contains(UserOnlyKeys, k)}
		switch v, ok := flags[k]; {
		case ok:
			s.Value, s.Source = v, SourceFlag
		case os.Getenv(s.Env) != "":
			s.Value, s.Source = os.Getenv(s.Env), SourceEnv
		case project != nil && project.IsSet(k) && !s.UserOnly:
			s.Value, s.Source = format(project.Get(k)), SourceProject
		case user != nil && user.IsSet(k):
			s.Value, s.Source = format(user.Get(k)), SourceUser
		default:
			s.Value, s.Source = format(defaults.Get(k)), SourceDefault
		}
		out = append(out, s)
	}
	if project != nil {
		for _, k := range UserOnlyKeys {
			if project.IsSet(k) {
				probs = append(probs, contract.Problem{
					Code: "config.invalid", Severity: contract.SeverityWarning, Location: project.ConfigFileUsed(),
					Message: k + " cannot be set in a project file, so DomainForge refuses to run here; remove it",
					Hint:    "domainforge config set " + k + " VALUE",
				})
			}
		}
	}
	return out, probs
}

// readLayer reads one config file on its own; a missing file is no layer.
func readLayer(path string, probs *[]contract.Problem) *viper.Viper {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	v := viper.New()
	v.SetConfigFile(path)
	if err := v.ReadInConfig(); err != nil {
		*probs = append(*probs, contract.Problem{
			Code: "config.invalid", Severity: contract.SeverityWarning, Location: path,
			Message: fmt.Sprintf("cannot read %s, so its settings are left out: %v", path, err),
		})
		return nil
	}
	return v
}

func format(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	default:
		return fmt.Sprint(t)
	}
}

// SetYAML returns data, a YAML config file, with key set to value (a
// string or bool, as CheckValue returns it). Mappings on the key's path
// are created as needed; other keys, comments and order are kept, though
// the file is re-encoded with two-space indentation. Empty data starts a
// new file.
func SetYAML(data []byte, key string, value any) ([]byte, error) {
	var doc yaml.Node
	if len(bytes.TrimSpace(data)) > 0 {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil, invalid(fmt.Sprintf("the config file does not parse as YAML: %v", err))
		}
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		head := doc.HeadComment
		doc = yaml.Node{Kind: yaml.DocumentNode, HeadComment: head, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	m := doc.Content[0]
	if m.Kind != yaml.MappingNode {
		return nil, invalid("the config file is not a mapping of keys to values")
	}
	parts := strings.Split(key, ".")
	for i, part := range parts {
		last := i == len(parts)-1
		var val *yaml.Node
		for j := 0; j+1 < len(m.Content); j += 2 {
			if strings.EqualFold(m.Content[j].Value, part) {
				val = m.Content[j+1]
				break
			}
		}
		if last {
			scalar := scalarFor(value)
			if val == nil {
				m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: part}, scalar)
			} else {
				val.Kind, val.Tag, val.Value, val.Style, val.Content = scalar.Kind, scalar.Tag, scalar.Value, 0, nil
			}
			break
		}
		if val == nil {
			val = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: part}, val)
		}
		if val.Kind == yaml.ScalarNode && val.Tag == "!!null" {
			val.Kind, val.Tag, val.Value = yaml.MappingNode, "!!map", ""
		}
		if val.Kind != yaml.MappingNode {
			return nil, invalid(fmt.Sprintf("%s is not a mapping in the config file, so %s cannot be set in it",
				strings.Join(parts[:i+1], "."), key))
		}
		m = val
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, fmt.Errorf("encode config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encode config: %w", err)
	}
	return buf.Bytes(), nil
}

// LookupYAML returns key's value in data, a YAML config file, and whether
// it is set there.
func LookupYAML(data []byte, key string) (string, bool) {
	var root map[string]any
	if yaml.Unmarshal(data, &root) != nil {
		return "", false
	}
	var cur any = root
	for _, part := range strings.Split(key, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return "", false
		}
		found := false
		for k, v := range m {
			if strings.EqualFold(k, part) {
				cur, found = v, true
				break
			}
		}
		if !found {
			return "", false
		}
	}
	if _, ok := cur.(map[string]any); ok {
		return "", false
	}
	return format(cur), true
}

func scalarFor(value any) *yaml.Node {
	if b, ok := value.(bool); ok {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(b)}
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: fmt.Sprint(value)}
}
