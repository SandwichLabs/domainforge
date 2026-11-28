// Package config resolves DomainForge settings. Precedence, first match wins:
//
//	command flag > DOMAINFORGE_* env > project domainforge.yaml >
//	user config.yaml > built-in default
//
// Every key in Keys reads from DOMAINFORGE_<KEY>, dots as underscores
// (embed.url is DOMAINFORGE_EMBED_URL). The user config file is --config,
// else DOMAINFORGE_CONFIG, else ConfigDir()/config.yaml.
//
// Viper gives flag > env > config file > default natively; the two config
// files are layered by reading the user file and then merging the project
// file over it. Each command tree gets its own *viper.Viper (never the
// package-level global) so tests and the MCP server stay isolated.
//
// This package knows nothing about Cobra. Secrets are never config keys.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/viper"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

const (
	// AppName names directories and the env prefix.
	AppName = "domainforge"
	// EnvPrefix is prepended to every environment variable.
	EnvPrefix = "DOMAINFORGE"
	// ProjectFile is the project file at a project's root.
	ProjectFile = "domainforge.yaml"
)

// Problem codes of configuration errors.
const (
	CodeInvalid    = "config.invalid"     // a value, file or layer that does not read (exit 2, or a warning)
	CodeUnknownKey = "config.unknown_key" // a key that is not a setting (exit 2)
)

// Output formats.
const (
	OutputText = "text"
	OutputJSON = "json"
	OutputYAML = "yaml"
)

// Config is the resolved configuration.
type Config struct {
	Output  string `mapstructure:"output"`
	NoInput bool   `mapstructure:"no_input"`
	Offline bool   `mapstructure:"offline"`
	DB      DB     `mapstructure:"db"`
	Embed   Embed  `mapstructure:"embed"`
	TUI     TUI    `mapstructure:"tui"`
	// ImportRoots are the directories a project's imports may be read
	// from (docs/project-format.md, Federation): absolute paths joined by
	// the OS's list separator. User-only: a cloned project must not choose
	// what is read on this machine.
	ImportRoots string `mapstructure:"import_roots"`
}

// MaxImportRoots caps import_roots' entries.
const MaxImportRoots = 64

// ImportRootList splits import_roots into its directories, cleaned.
func (c Config) ImportRootList() []string {
	var out []string
	for _, r := range filepath.SplitList(c.ImportRoots) {
		if r = strings.TrimSpace(r); r != "" {
			out = append(out, filepath.Clean(r))
		}
	}
	return out
}

// importRootsFault says what is wrong with import_roots, or "": at most
// 64 absolute directories, each at most 1024 bytes, none the home
// directory or a volume's root (they would allow reading everything).
func importRootsFault(v string) string {
	roots := filepath.SplitList(v)
	if len(roots) > MaxImportRoots {
		return fmt.Sprintf("import_roots has %d directories; the limit is %d", len(roots), MaxImportRoots)
	}
	home, _ := os.UserHomeDir()
	for _, r := range roots {
		r = strings.TrimSpace(r)
		switch {
		case r == "":
		case len(r) > 1024:
			return fmt.Sprintf("an import_roots directory is %d bytes long; the limit is 1024", len(r))
		case !filepath.IsAbs(r):
			return fmt.Sprintf("import_roots must list absolute directories; %q is not", r)
		case filepath.Clean(r) == filepath.VolumeName(r)+string(filepath.Separator):
			return fmt.Sprintf("import_roots may not be a volume's root (%s): name the directories that hold the projects", r)
		case home != "" && filepath.Clean(r) == filepath.Clean(home):
			return fmt.Sprintf("import_roots may not be the home directory (%s): name the directories that hold the projects", r)
		}
	}
	return ""
}

// DB configures the schema.org database cache.
type DB struct {
	URL      string `mapstructure:"url"`
	Dir      string `mapstructure:"dir"`
	AutoPull bool   `mapstructure:"auto_pull"`
}

// Embed configures query embedding through an OpenAI-compatible server.
type Embed struct {
	Provider  string `mapstructure:"provider"`
	URL       string `mapstructure:"url"`
	Model     string `mapstructure:"model"`
	APIKeyEnv string `mapstructure:"api_key_env"`
	Dir       string `mapstructure:"dir"`
}

// TUI holds TUI preferences.
type TUI struct {
	Theme string `mapstructure:"theme"`
	Mouse bool   `mapstructure:"mouse"`
	// Glyphs picks unicode glyphs or their ASCII fallbacks; auto uses ASCII
	// when the locale is not UTF-8 or TERM is linux or dumb.
	Glyphs string `mapstructure:"glyphs"`
}

// Keys lists every config key. Each is bound to DOMAINFORGE_<KEY> with dots
// as underscores; Unmarshal ignores env vars for keys Viper does not know,
// so every key must be listed here.
var Keys = []string{
	"output", "no_input", "offline",
	"db.url", "db.dir", "db.auto_pull",
	"embed.provider", "embed.url", "embed.model", "embed.api_key_env", "embed.dir",
	"tui.theme", "tui.mouse", "tui.glyphs",
	"import_roots",
}

// Sources says where to look for config files and what the environment is.
type Sources struct {
	// UserFile overrides the user config path (--config). Empty falls back
	// to $DOMAINFORGE_CONFIG, then ConfigDir()/config.yaml. A path given
	// either way must exist.
	UserFile string
	// ProjectDir is the project root; its domainforge.yaml is optional.
	ProjectDir string
	// ReadProject reads ProjectDir's domainforge.yaml (the CLI: through
	// the project's files, as the model loads it). Nil reads it through
	// the OS with the same checks (ReadProjectOS).
	ReadProject ProjectRead
	// Interactive is true when stdin is a terminal; it sets the no_input
	// default.
	Interactive bool
	// NoFiles skips both config files: the browser build has no disk, and a
	// read there fails with "not implemented on js" rather than ErrNotExist.
	NoFiles bool
}

// Load resolves configuration into cfg. Flags must already be bound to v.
func Load(v *viper.Viper, src Sources) (Config, error) {
	setDefaults(v, src)

	if err := bindEnv(v); err != nil {
		return Config{}, err
	}

	if !src.NoFiles {
		if err := readUserFile(v, src.UserFile); err != nil {
			return Config{}, err
		}
		if src.ProjectDir != "" {
			if err := mergeProjectFile(v, src); err != nil {
				return Config{}, err
			}
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return Config{}, invalid(fmt.Sprintf("decode config: %v", err))
	}
	return cfg, cfg.validate()
}

// bindEnv binds every key to DOMAINFORGE_<KEY>.
func bindEnv(v *viper.Viper) error {
	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	for _, k := range Keys {
		if err := v.BindEnv(k); err != nil {
			return fmt.Errorf("bind env %s: %w", k, err)
		}
	}
	return nil
}

func setDefaults(v *viper.Viper, src Sources) {
	v.SetDefault("output", OutputText)
	v.SetDefault("no_input", !src.Interactive)
	v.SetDefault("offline", false)
	// Empty until the distribution pass: the public bucket
	// (https://domainforge.sandwichlabs.dev/data, deploy/data) is not live,
	// and internal users point db.url at an internal mirror.
	v.SetDefault("db.url", "")
	v.SetDefault("db.dir", filepath.Join(DataDir(), "db"))
	v.SetDefault("db.auto_pull", true)
	v.SetDefault("embed.provider", "openai")
	// The OpenAI-compatible API root, e.g. http://127.0.0.1:8080/v1 for
	// llama-server. Empty means keyword search only.
	v.SetDefault("embed.url", "")
	// The model name sent to the server; empty sends the database's model ID.
	v.SetDefault("embed.model", "")
	// The environment variable holding the server's API key, if it needs one.
	// The key itself is never a config value.
	v.SetDefault("embed.api_key_env", EnvPrefix+"_EMBED_API_KEY")
	// Where embed pull saves the GGUF for a local server.
	v.SetDefault("embed.dir", filepath.Join(DataDir(), "models"))
	v.SetDefault("tui.theme", "auto")
	v.SetDefault("tui.mouse", true)
	v.SetDefault("tui.glyphs", "auto")
	v.SetDefault("import_roots", "")
}

// ConfigEnv names the user config file when --config is not given.
const ConfigEnv = EnvPrefix + "_CONFIG"

func readUserFile(v *viper.Viper, explicit string) error {
	if explicit == "" {
		explicit = os.Getenv(ConfigEnv)
	}
	path := explicit
	if path == "" {
		path = filepath.Join(ConfigDir(), "config.yaml")
	}
	v.SetConfigFile(path)
	err := v.ReadInConfig()
	if err == nil {
		return nil
	}
	if explicit == "" && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return invalid(fmt.Sprintf("read config %s: %v", path, err))
}

func mergeProjectFile(v *viper.Viper, src Sources) error {
	path := filepath.Join(src.ProjectDir, ProjectFile)
	data, exists, err := src.readProject()
	if !exists {
		return nil
	}
	if err != nil {
		return invalid(fmt.Sprintf("read project file %s: %v", path, err))
	}
	// A project file comes with whatever repo was cloned, so it may not
	// choose where queries go or which environment variable is sent as a
	// key: that would let a repo send any secret to any host.
	probe, err := yamlViper(data)
	if err != nil {
		return invalid(fmt.Sprintf("read project file %s: %v", path, err))
	}
	if k := userOnlyKeyOf(probe); k != "" {
		return invalid(fmt.Sprintf("%s cannot be set in a project file (%s); set it in your user config or as %s",
			k, path, EnvVar(k)))
	}
	v.SetConfigType("yaml")
	if err := v.MergeConfig(bytes.NewReader(data)); err != nil {
		return invalid(fmt.Sprintf("read project file %s: %v", path, err))
	}
	return nil
}

// userOnlyKeyOf is the first of UserOnlyKeys a project file read into
// probe sets ("" none), by viper's own lookup: keys match ignoring case.
func userOnlyKeyOf(probe *viper.Viper) string {
	for _, k := range UserOnlyKeys {
		if probe.IsSet(k) {
			return k
		}
	}
	return ""
}

// UserOnlyKeyIn is the first of UserOnlyKeys a project file's bytes (its
// domainforge.yaml, YAML) set, by the check Load makes of the project
// file: serve's files API refuses a served project's imports with it
// (docs/playground.md, Disk projects), so the wire and native agree on
// every spelling. err when the bytes do not read as YAML config (Load's
// config.invalid).
func UserOnlyKeyIn(data []byte) (string, error) {
	probe := viper.New()
	probe.SetConfigType("yaml")
	if err := probe.ReadConfig(bytes.NewReader(data)); err != nil {
		return "", err
	}
	return userOnlyKeyOf(probe), nil
}

// UserOnlyKeys may come from flags, the environment or the user config,
// never from a project's domainforge.yaml: a cloned repository must not
// choose where queries and keys go (embed.*), nor where the schema
// database is downloaded from or whether a command downloads at all
// (db.url, db.auto_pull), nor what may be read as an import (import_roots).
var UserOnlyKeys = []string{"embed.url", "embed.api_key_env", "db.url", "db.auto_pull", "import_roots"}

func (c Config) validate() error {
	for _, kv := range [][2]string{
		{"output", c.Output}, {"embed.provider", c.Embed.Provider}, {"tui.theme", c.TUI.Theme},
		{"tui.glyphs", c.TUI.Glyphs},
	} {
		if err := checkAllowed(kv[0], kv[1]); err != nil {
			return err
		}
	}
	if why := importRootsFault(c.ImportRoots); why != "" {
		return invalid(why)
	}
	return nil
}

// allowed lists the values a key may take; keys not listed take any value
// of their type.
func allowed(key string) []string {
	switch key {
	case "output":
		return []string{OutputText, OutputJSON, OutputYAML}
	case "embed.provider":
		return []string{"openai", "none"}
	case "tui.theme":
		return []string{"auto", "dark", "light", "high-contrast", "mono"}
	case "tui.glyphs":
		return []string{"auto", "unicode", "ascii"}
	}
	return nil
}

func checkAllowed(key, val string) error {
	if vs := allowed(key); vs != nil && !slices.Contains(vs, val) {
		return invalid(fmt.Sprintf("%s must be one of %s, got %q", key, strings.Join(vs, ", "), val))
	}
	return nil
}

func invalid(msg string) error {
	return contract.Fail(contract.ExitUsage, CodeInvalid, msg,
		"domainforge config path")
}

// ConfigDir is $XDG_CONFIG_HOME/domainforge, else ~/.config/domainforge, on
// both Linux and macOS (the CLI convention, as gh and git use).
func ConfigDir() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, AppName)
	}
	return filepath.Join(homeDir(), ".config", AppName)
}

// DataDir is where databases and models are cached: $XDG_DATA_HOME or
// ~/.local/share on Linux, ~/Library/Application Support on macOS.
func DataDir() string {
	if x := os.Getenv("XDG_DATA_HOME"); x != "" {
		return filepath.Join(x, AppName)
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(homeDir(), "Library", "Application Support", AppName)
	}
	return filepath.Join(homeDir(), ".local", "share", AppName)
}

func homeDir() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return "."
}

// OutputFromEnv returns DOMAINFORGE_OUTPUT, for rendering errors that happen
// before configuration loads.
func OutputFromEnv() string { return os.Getenv(EnvPrefix + "_OUTPUT") }
