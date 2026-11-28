package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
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

// URLKeys hold URLs that may carry credentials; print them through
// RedactKey.
var URLKeys = []string{"db.url", "embed.url"}

var (
	envVarName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	keyShape   = regexp.MustCompile(`^[a-z_]+(\.[a-z_]+)*$`)
)

// CheckValue validates raw as a value for key and returns it typed as a
// file should store it (bool or string). It applies Load's rules and a few
// more Load leaves to the commands that use the value: embed.url must be an
// http(s) URL with a host, embed.api_key_env a variable name. An unknown
// key is config.unknown_key; a bad value config.invalid (exit 2). Messages
// never repeat a URL value.
func CheckValue(key, raw string) (any, error) {
	if !slices.Contains(Keys, key) {
		what := "that is not a config key"
		if keyShape.MatchString(key) && len(key) <= 64 {
			what = fmt.Sprintf("there is no config key %q", key)
		}
		return nil, contract.Fail(contract.ExitUsage, CodeUnknownKey,
			what+"; keys: "+strings.Join(Keys, ", "), "domainforge config list")
	}
	bad := func(msg, example string) error {
		return contract.Fail(contract.ExitUsage, CodeInvalid, msg, "domainforge config set "+key+" "+example)
	}
	if KeyType(key) == "bool" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, bad(fmt.Sprintf("%s must be true or false, got %q", key, raw), "true")
		}
		return b, nil
	}
	if vs := allowed(key); vs != nil && !slices.Contains(vs, raw) {
		return nil, bad(fmt.Sprintf("%s must be one of %s, got %q", key, strings.Join(vs, ", "), raw), vs[0])
	}
	switch key {
	case "embed.url":
		if raw == "" {
			break
		}
		if u, err := url.Parse(raw); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, bad("embed.url must be an http or https URL with a host, like http://127.0.0.1:8080/v1", "http://127.0.0.1:8080/v1")
		}
	case "db.url":
		if IsGitHub(raw) {
			if _, _, err := ParseGitHub(raw); err != nil {
				return nil, err
			}
		}
	case "import_roots":
		if why := importRootsFault(raw); why != "" {
			return nil, bad(why, "/home/me/projects")
		}
	case "embed.api_key_env":
		if raw != "" && !envVarName.MatchString(raw) {
			return nil, bad(fmt.Sprintf("embed.api_key_env must name an environment variable (letters, digits and _, not starting with a digit), got %q", raw),
				EnvPrefix+"_EMBED_API_KEY")
		}
	}
	return raw, nil
}

// RedactURL drops the parts of a URL that can hold credentials: user
// info, query and fragment. A plain path is returned as it is.
func RedactURL(raw string) string {
	if strings.TrimSpace(raw) == "" || !strings.Contains(raw, "://") {
		return raw
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "(invalid URL)"
	}
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	return u.String()
}

// RedactKey is how key's value may be printed: embed.url as scheme and
// host only (its path can hold a Cloudflare account ID), db.url without
// user info or query, anything else as it is.
func RedactKey(key, v string) string {
	switch {
	case strings.TrimSpace(v) == "":
		return v
	case key == "embed.url":
		u, err := url.Parse(strings.TrimSpace(v))
		if err != nil || u.Host == "" {
			return "(invalid URL)"
		}
		return u.Scheme + "://" + u.Host
	case key == "db.url":
		return RedactURL(v)
	}
	return v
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
		_, p.ProjectExists, _ = src.readProject()
	}
	return p
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Explain resolves every key in Keys the way Load does and says where each
// value came from. flags holds the keys set on the command line, with their
// values. Values are layered and decoded exactly as Load layers and decodes
// them; a file that does not read is left out, and it, a project file that
// sets a user-only key, and every value CheckValue refuses are reported in
// problems (as warnings) rather than failing, so a broken configuration
// can be inspected and repaired.
func Explain(src Sources, flags map[string]string) ([]Setting, []contract.Problem) {
	var probs []contract.Problem
	merged := viper.New()
	setDefaults(merged, src)
	if err := bindEnv(merged); err != nil {
		probs = append(probs, warning("", err.Error()))
	}
	for k, v := range flags {
		merged.Set(k, v)
	}
	var user, project *viper.Viper
	var projectData []byte
	var paths Paths
	if !src.NoFiles {
		paths = FindPaths(src)
		if user = readLayer(paths.User, &probs); user != nil {
			merged.SetConfigFile(paths.User)
			if err := merged.ReadInConfig(); err != nil {
				probs = append(probs, warning(paths.User, err.Error()))
			}
		}
		if paths.Project != "" {
			project, projectData = readProjectLayer(src, paths.Project, &probs)
		}
		if project != nil {
			mergeProject(merged, project, projectData, paths.Project, &probs)
		}
	}

	out := make([]Setting, 0, len(Keys))
	for _, k := range Keys {
		s := Setting{Key: k, Type: KeyType(k), Env: EnvVar(k), UserOnly: slices.Contains(UserOnlyKeys, k)}
		s.Value = decoded(merged, k)
		_, flagged := flags[k]
		switch {
		case flagged:
			s.Source = SourceFlag
		case os.Getenv(s.Env) != "":
			s.Source = SourceEnv
		case project != nil && !s.UserOnly && project.IsSet(k):
			s.Source = SourceProject
		case user != nil && user.IsSet(k) && decoded(user, k) == s.Value:
			// A project file's null for the key wipes the user's value
			// back to the default, as in Load.
			s.Source = SourceUser
		default:
			s.Source = SourceDefault
		}
		if _, err := CheckValue(k, rawValue(merged, k)); err != nil && s.Source != SourceDefault {
			loc := map[string]string{SourceFlag: "--" + strings.ReplaceAll(k, "_", "-"), SourceEnv: s.Env,
				SourceProject: paths.Project, SourceUser: paths.User}[s.Source]
			p := contract.ProblemsOf(err)[0]
			p.Severity, p.Location = contract.SeverityWarning, loc
			probs = append(probs, p)
		}
		out = append(out, s)
	}
	return out, probs
}

// mergeProject layers the project file over merged as Load does. A file
// that sets a user-only key makes Load fail; here it is reported and the
// rest of the file is merged without those keys.
func mergeProject(merged, project *viper.Viper, data []byte, path string, probs *[]contract.Problem) {
	var banned []string
	for _, k := range UserOnlyKeys {
		if project.IsSet(k) {
			banned = append(banned, k)
			*probs = append(*probs, contract.Problem{
				Code: CodeInvalid, Severity: contract.SeverityWarning, Location: path,
				Message: k + " cannot be set in a project file, so DomainForge refuses to run here; remove it",
				Hint:    "domainforge config set " + k + " VALUE",
			})
		}
	}
	if len(banned) == 0 {
		merged.SetConfigType("yaml")
		if err := merged.MergeConfig(bytes.NewReader(data)); err != nil {
			*probs = append(*probs, warning(path, err.Error()))
		}
		return
	}
	settings := project.AllSettings()
	for _, k := range banned {
		parts := strings.Split(k, ".")
		m := settings
		for _, part := range parts[:len(parts)-1] {
			next, ok := m[part].(map[string]any)
			if !ok {
				m = nil
				break
			}
			m = next
		}
		if m != nil {
			delete(m, parts[len(parts)-1])
		}
	}
	if err := merged.MergeConfigMap(settings); err != nil {
		*probs = append(*probs, warning(path, err.Error()))
	}
}

// decoded is key's value as Load's Unmarshal decodes it (weakly typed:
// "1" is true for a bool, a number is a string), printed.
func decoded(v *viper.Viper, key string) string {
	if KeyType(key) == "bool" {
		var b bool
		if err := v.UnmarshalKey(key, &b); err != nil {
			return rawValue(v, key)
		}
		return strconv.FormatBool(b)
	}
	var s string
	if err := v.UnmarshalKey(key, &s); err != nil {
		return rawValue(v, key)
	}
	return s
}

func rawValue(v *viper.Viper, key string) string { return format(v.Get(key)) }

func warning(loc, msg string) contract.Problem {
	return contract.Problem{Code: CodeInvalid, Severity: contract.SeverityWarning, Location: loc, Message: msg}
}

// readLayer reads one config file on its own; a missing file is no layer.
func readLayer(path string, probs *[]contract.Problem) *viper.Viper {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	v := viper.New()
	v.SetConfigFile(path)
	if err := v.ReadInConfig(); err != nil {
		*probs = append(*probs, warning(path, fmt.Sprintf("cannot read %s, so its settings are left out: %v", path, err)))
		return nil
	}
	return v
}

// readProjectLayer reads the project file through src.ReadProject; a
// missing file is no layer, one that does not read a warning.
func readProjectLayer(src Sources, path string, probs *[]contract.Problem) (*viper.Viper, []byte) {
	data, exists, err := src.readProject()
	if !exists {
		return nil, nil
	}
	var v *viper.Viper
	if err == nil {
		v, err = yamlViper(data)
	}
	if err != nil {
		*probs = append(*probs, warning(path, fmt.Sprintf("cannot read %s, so its settings are left out: %v", path, err)))
		return nil, nil
	}
	return v, data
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

// YAMLFile reports whether path names a file SetYAML can edit: Viper
// reads a config file by its extension, so a .json or .toml user file is
// not YAML even when YAML would parse it.
func YAMLFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".yaml" || ext == ".yml"
}

var bom = []byte("\xef\xbb\xbf")

// SetYAML returns data, a YAML config file, with key set to value (a
// string or bool, as CheckValue returns it). Mappings on the key's path
// are created as needed, and a flat dotted key (embed.url: at the top) is
// set where it is. Other keys, comments and order are kept, as are a
// byte-order mark and CRLF line endings, though the file is re-encoded
// with two-space indentation. Empty data starts a new file. It refuses a
// file with several documents or duplicate keys, and checks that the
// result, read as Load reads it, gives key the new value.
func SetYAML(data []byte, key string, value any) ([]byte, error) {
	hadBOM := bytes.HasPrefix(data, bom)
	data = bytes.TrimPrefix(data, bom)
	crlf := bytes.Contains(data, []byte("\r\n"))

	var doc yaml.Node
	if len(bytes.TrimSpace(data)) > 0 {
		dec := yaml.NewDecoder(bytes.NewReader(data))
		switch err := dec.Decode(&doc); {
		case errors.Is(err, io.EOF):
			// Only comments: an empty document that keeps them.
			doc = yaml.Node{HeadComment: strings.TrimRight(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")}
		case err != nil:
			return nil, invalid(fmt.Sprintf("the config file does not parse as YAML: %v", err))
		}
		var extra yaml.Node
		if err := dec.Decode(&extra); err == nil {
			return nil, invalid("the config file holds more than one YAML document; config set edits single-document files only, so edit it by hand")
		}
		if dup := duplicateKey(&doc); dup != "" {
			return nil, invalid(fmt.Sprintf("the config file sets %s more than once; remove the duplicate by hand", dup))
		}
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		head := doc.HeadComment
		doc = yaml.Node{Kind: yaml.DocumentNode, HeadComment: head, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, invalid("the config file is not a mapping of keys to values")
	}
	if err := setNode(doc.Content[0], strings.Split(key, "."), key, value); err != nil {
		return nil, err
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
	out := buf.Bytes()

	check := viper.New()
	check.SetConfigType("yaml")
	if err := check.ReadConfig(bytes.NewReader(out)); err != nil {
		return nil, invalid(fmt.Sprintf("the edited config file does not read back: %v", err))
	}
	if got := decoded(check, key); got != fmt.Sprint(value) {
		return nil, invalid(fmt.Sprintf("setting %s in this file would not take effect (it reads back differently); edit the file by hand", key))
	}

	if crlf {
		out = bytes.ReplaceAll(out, []byte("\n"), []byte("\r\n"))
	}
	if hadBOM {
		out = append(slices.Clone(bom), out...)
	}
	return out, nil
}

// setNode sets the key path in mapping m, preferring a flat dotted key
// already there (embed.url: under the root) to a nested one.
func setNode(m *yaml.Node, parts []string, key string, value any) error {
	if len(parts) > 1 {
		if val := lookupNode(m, strings.Join(parts, ".")); val != nil {
			return setScalar(val, value)
		}
	}
	val := lookupNode(m, parts[0])
	if len(parts) == 1 {
		if val == nil {
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: parts[0]}, scalarFor(value))
			return nil
		}
		return setScalar(val, value)
	}
	if val == nil {
		val = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: parts[0]}, val)
	}
	if val.Kind == yaml.ScalarNode && val.Tag == "!!null" {
		val.Kind, val.Tag, val.Value = yaml.MappingNode, "!!map", ""
	}
	if val.Kind != yaml.MappingNode {
		return invalid(fmt.Sprintf("%s is not a mapping in the config file, so %s cannot be set in it", parts[0], key))
	}
	return setNode(val, parts[1:], key, value)
}

func lookupNode(m *yaml.Node, name string) *yaml.Node {
	for j := 0; j+1 < len(m.Content); j += 2 {
		if strings.EqualFold(m.Content[j].Value, name) {
			return m.Content[j+1]
		}
	}
	return nil
}

func setScalar(val *yaml.Node, value any) error {
	if val.Kind != yaml.ScalarNode {
		return invalid("the config file holds a mapping or list where a value belongs; edit it by hand")
	}
	s := scalarFor(value)
	val.Tag, val.Value, val.Style = s.Tag, s.Value, 0
	return nil
}

// duplicateKey returns the first key a mapping in n sets twice (ignoring
// case, as Viper does), dotted from the root.
func duplicateKey(n *yaml.Node) string {
	var walk func(n *yaml.Node, prefix string) string
	walk = func(n *yaml.Node, prefix string) string {
		switch n.Kind {
		case yaml.DocumentNode, yaml.SequenceNode:
			for _, c := range n.Content {
				if d := walk(c, prefix); d != "" {
					return d
				}
			}
		case yaml.MappingNode:
			seen := map[string]bool{}
			for j := 0; j+1 < len(n.Content); j += 2 {
				k := strings.ToLower(n.Content[j].Value)
				if seen[k] {
					return prefix + n.Content[j].Value
				}
				seen[k] = true
				if d := walk(n.Content[j+1], prefix+n.Content[j].Value+"."); d != "" {
					return d
				}
			}
		}
		return ""
	}
	return walk(n, "")
}

// LookupYAML returns key's value in data, a YAML config file, and whether
// it is set there, as Load would read it.
func LookupYAML(data []byte, key string) (string, bool) {
	v := viper.New()
	v.SetConfigType("yaml")
	if v.ReadConfig(bytes.NewReader(bytes.TrimPrefix(data, bom))) != nil || !v.IsSet(key) {
		return "", false
	}
	return decoded(v, key), true
}

func scalarFor(value any) *yaml.Node {
	if b, ok := value.(bool); ok {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(b)}
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: fmt.Sprint(value)}
}
