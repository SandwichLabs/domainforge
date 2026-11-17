// Package config resolves DomainForge settings. Precedence, first match wins:
//
//	command flag > DOMAINFORGE_* env > project domainforge.yaml >
//	user config.yaml > built-in default
//
// Viper gives flag > env > config file > default natively; the two config
// files are layered by reading the user file and then merging the project
// file over it. Each command tree gets its own *viper.Viper (never the
// package-level global) so tests and the MCP server stay isolated.
//
// This package knows nothing about Cobra. Secrets are never config keys.
package config

import (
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
	// DefaultDBURL is where `db pull` finds <url>/v1/manifest.json.
	DefaultDBURL = "https://domainforge.sandwichlabs.dev/data"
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
}

// DB configures the schema.org database cache.
type DB struct {
	URL      string `mapstructure:"url"`
	Dir      string `mapstructure:"dir"`
	AutoPull bool   `mapstructure:"auto_pull"`
}

// Embed configures query embedding.
type Embed struct {
	Provider   string `mapstructure:"provider"`
	Model      string `mapstructure:"model"`
	Dir        string `mapstructure:"dir"`
	AutoPull   bool   `mapstructure:"auto_pull"`
	LibVersion string `mapstructure:"lib_version"`
	Device     string `mapstructure:"device"`
	URL        string `mapstructure:"url"`
}

// TUI holds TUI preferences.
type TUI struct {
	Theme string `mapstructure:"theme"`
	Mouse bool   `mapstructure:"mouse"`
}

// Keys lists every config key. Each is bound to DOMAINFORGE_<KEY> with dots
// as underscores; Unmarshal ignores env vars for keys Viper does not know,
// so every key must be listed here.
var Keys = []string{
	"output", "no_input", "offline",
	"db.url", "db.dir", "db.auto_pull",
	"embed.provider", "embed.model", "embed.dir", "embed.auto_pull",
	"embed.lib_version", "embed.device", "embed.url",
	"tui.theme", "tui.mouse",
}

// Sources says where to look for config files and what the environment is.
type Sources struct {
	// UserFile overrides the user config path (--config). When set, the file
	// must exist.
	UserFile string
	// ProjectDir is the project root; its domainforge.yaml is optional.
	ProjectDir string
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

	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	for _, k := range Keys {
		if err := v.BindEnv(k); err != nil {
			return Config{}, fmt.Errorf("bind env %s: %w", k, err)
		}
	}

	if !src.NoFiles {
		if err := readUserFile(v, src.UserFile); err != nil {
			return Config{}, err
		}
		if src.ProjectDir != "" {
			if err := mergeProjectFile(v, filepath.Join(src.ProjectDir, ProjectFile)); err != nil {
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

func setDefaults(v *viper.Viper, src Sources) {
	v.SetDefault("output", OutputText)
	v.SetDefault("no_input", !src.Interactive)
	v.SetDefault("offline", false)
	// The bucket behind this serves <db.url>/v1/manifest.json and the
	// databases it lists (deploy/data).
	v.SetDefault("db.url", DefaultDBURL)
	v.SetDefault("db.dir", filepath.Join(DataDir(), "db"))
	v.SetDefault("db.auto_pull", true)
	v.SetDefault("embed.provider", "kronk")
	v.SetDefault("embed.model", "") // empty: use the model named in the database manifest
	v.SetDefault("embed.dir", filepath.Join(DataDir(), "models"))
	v.SetDefault("embed.auto_pull", true)
	v.SetDefault("embed.lib_version", "") // empty: the version pinned by this release
	// cpu, not auto: auto lets llama.cpp pick a GPU bundle, which can be a
	// 1.2 GB download (ROCm) to embed one short query.
	v.SetDefault("embed.device", "cpu")
	v.SetDefault("embed.url", "")
	v.SetDefault("tui.theme", "auto")
	v.SetDefault("tui.mouse", true)
}

func readUserFile(v *viper.Viper, explicit string) error {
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

func mergeProjectFile(v *viper.Viper, path string) error {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	v.SetConfigFile(path)
	if err := v.MergeInConfig(); err != nil {
		return invalid(fmt.Sprintf("read project file %s: %v", path, err))
	}
	return nil
}

func (c Config) validate() error {
	checks := []struct {
		key, val string
		allowed  []string
	}{
		{"output", c.Output, []string{OutputText, OutputJSON, OutputYAML}},
		{"embed.provider", c.Embed.Provider, []string{"kronk", "ollama", "none"}},
		{"embed.device", c.Embed.Device, []string{"auto", "cpu", "gpu"}},
		{"tui.theme", c.TUI.Theme, []string{"auto", "dark", "light", "high-contrast", "mono"}},
	}
	for _, ck := range checks {
		if !slices.Contains(ck.allowed, ck.val) {
			return invalid(fmt.Sprintf("%s must be one of %s, got %q",
				ck.key, strings.Join(ck.allowed, ", "), ck.val))
		}
	}
	return nil
}

func invalid(msg string) error {
	return contract.Fail(contract.ExitUsage, "config.invalid", msg, "domainforge config path")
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
