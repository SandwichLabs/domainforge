package core

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
)

// ConfigFiles is the configuration seam: the user config file and the
// resolved settings. The CLI implements it over the OS; it is nil in the
// browser, which reads no config files, and the config operations then
// fail with config.unavailable.
type ConfigFiles interface {
	// Paths reports the user config file and the project file.
	Paths() config.Paths
	// Settings resolves every key with its source. Files that do not read
	// are reported as warnings, not errors.
	Settings() ([]config.Setting, []contract.Problem)
	// ReadUser returns the user config file's bytes; nil when it does not
	// exist.
	ReadUser() ([]byte, error)
	// WriteUser replaces the user config file, creating it and its
	// directory if missing.
	WriteUser(data []byte) error
}

// ConfigSetting is one key's resolved value.
type ConfigSetting struct {
	Key      string `json:"key" jsonschema:"the config key, e.g. embed.url"`
	Value    string `json:"value" jsonschema:"its resolved value; booleans as true or false; embed.url shows only its scheme and host"`
	Type     string `json:"type" jsonschema:"string or bool"`
	Source   string `json:"source" jsonschema:"where the value came from: flag, env, project, user or default"`
	Env      string `json:"env" jsonschema:"the environment variable that sets it"`
	UserOnly bool   `json:"user_only" jsonschema:"true when a project's domainforge.yaml may not set it"`
}

// ConfigGetIn is the input to config get.
type ConfigGetIn struct {
	Key string `json:"key" arg:"key" jsonschema:"the config key, e.g. embed.url"`
}

// ConfigListIn is the input to config list.
type ConfigListIn struct{}

// ConfigListOut is every key's resolved value.
type ConfigListOut struct {
	Settings []ConfigSetting `json:"settings" jsonschema:"every config key, in the documented order"`
}

// ConfigSetIn is the input to config set.
type ConfigSetIn struct {
	Key    string `json:"key" arg:"key" jsonschema:"the config key, e.g. embed.url"`
	Value  string `json:"value" arg:"value" jsonschema:"the value; true or false for a boolean key"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"check the value and report the change without writing"`
}

// ConfigSetOut reports a change to the user config file.
type ConfigSetOut struct {
	Key      string `json:"key" jsonschema:"the key set"`
	Value    string `json:"value" jsonschema:"its new value in the user config file (embed.url redacted)"`
	Previous string `json:"previous" jsonschema:"its previous value in the user config file; empty when it was not set there"`
	Path     string `json:"path" jsonschema:"the user config file"`
	Action   string `json:"action" jsonschema:"created (the file was new), updated, or unchanged"`
	DryRun   bool   `json:"dry_run" jsonschema:"true when nothing was written"`
}

// ConfigPathIn is the input to config path.
type ConfigPathIn struct{}

// ConfigPathOut says which config files are read.
type ConfigPathOut struct {
	User          string `json:"user" jsonschema:"the user config file config set writes"`
	UserFrom      string `json:"user_from" jsonschema:"how it was chosen: flag (--config), env (DOMAINFORGE_CONFIG) or default"`
	UserExists    bool   `json:"user_exists" jsonschema:"whether it exists"`
	Project       string `json:"project" jsonschema:"the project's domainforge.yaml; empty without a project directory"`
	ProjectExists bool   `json:"project_exists" jsonschema:"whether it exists"`
}

// ConfigGet shows one key's resolved value and its source.
func ConfigGet() Op[ConfigGetIn, ConfigSetting] {
	return Op[ConfigGetIn, ConfigSetting]{
		Meta: Meta{Name: "config.get", Path: []string{"config", "get"}, ReadOnly: true,
			Summary: "Show a config key's resolved value and where it came from"},
		Run: func(_ context.Context, d Deps, in ConfigGetIn) (Result[ConfigSetting], error) {
			cf, err := needConfig(d)
			if err != nil {
				return Result[ConfigSetting]{}, err
			}
			key := strings.TrimSpace(in.Key)
			if _, err := config.CheckValue(key, ""); isProblem(err, "config.unknown_key") {
				return Result[ConfigSetting]{}, err
			}
			settings, probs := cf.Settings()
			for _, s := range settings {
				if s.Key == key {
					return Result[ConfigSetting]{Data: settingOut(s), Problems: probs,
						Next: []string{"domainforge config set " + key + " VALUE"}}, nil
				}
			}
			return Result[ConfigSetting]{}, fmt.Errorf("config key %s has no setting", key)
		},
	}
}

// ConfigList shows every key's resolved value and its source.
func ConfigList() Op[ConfigListIn, ConfigListOut] {
	return Op[ConfigListIn, ConfigListOut]{
		Meta: Meta{Name: "config.list", Path: []string{"config", "list"}, ReadOnly: true,
			Summary: "List every config key with its resolved value and source"},
		Run: func(_ context.Context, d Deps, _ ConfigListIn) (Result[ConfigListOut], error) {
			cf, err := needConfig(d)
			if err != nil {
				return Result[ConfigListOut]{}, err
			}
			settings, probs := cf.Settings()
			out := ConfigListOut{Settings: make([]ConfigSetting, 0, len(settings))}
			for _, s := range settings {
				out.Settings = append(out.Settings, settingOut(s))
			}
			return Result[ConfigListOut]{Data: out, Problems: probs, Next: []string{"domainforge config path"}}, nil
		},
	}
}

// ConfigSet writes one key to the user config file.
func ConfigSet() Op[ConfigSetIn, ConfigSetOut] {
	return Op[ConfigSetIn, ConfigSetOut]{
		Meta: Meta{Name: "config.set", Path: []string{"config", "set"},
			Summary: "Set a key in the user config file"},
		Run: runConfigSet,
	}
}

func runConfigSet(_ context.Context, d Deps, in ConfigSetIn) (Result[ConfigSetOut], error) {
	cf, err := needConfig(d)
	if err != nil {
		return Result[ConfigSetOut]{}, err
	}
	key := strings.TrimSpace(in.Key)
	value, err := config.CheckValue(key, strings.TrimSpace(in.Value))
	if err != nil {
		return Result[ConfigSetOut]{}, err
	}
	paths := cf.Paths()
	if !config.YAMLFile(paths.User) {
		return Result[ConfigSetOut]{}, contract.Fail(contract.ExitUsage, "config.unsupported_file",
			fmt.Sprintf("config set edits YAML files (.yaml or .yml) only, and %s is not one; edit it by hand, or convert it to YAML and point --config at it", paths.User),
			"domainforge config path")
	}
	old, err := cf.ReadUser()
	if err != nil {
		return Result[ConfigSetOut]{}, err
	}
	data, err := config.SetYAML(old, key, value)
	if err != nil {
		return Result[ConfigSetOut]{}, err
	}
	prev, wasSet := config.LookupYAML(old, key)
	out := ConfigSetOut{
		Key: key, Value: redactValue(key, fmt.Sprint(value)), Previous: redactValue(key, prev),
		Path: paths.User, DryRun: in.DryRun,
	}
	switch newVal, _ := config.LookupYAML(data, key); {
	case old == nil:
		out.Action = ActionCreated
	case wasSet && newVal == prev:
		// The file is left alone, even if re-encoding would tidy it.
		out.Action = ActionUnchanged
	default:
		out.Action = ActionUpdated
	}
	if out.Action != ActionUnchanged && !in.DryRun {
		if err := cf.WriteUser(data); err != nil {
			return Result[ConfigSetOut]{}, contract.Fail(contract.ExitUnavailable, "config.write_failed",
				fmt.Sprintf("cannot write %s: %v", paths.User, err), "domainforge config path")
		}
	}
	settings, probs := cf.Settings()
	for _, s := range settings {
		// A flag lasts one command, so only the environment and the project
		// file outlast this write.
		if s.Key == key && (s.Source == config.SourceEnv || s.Source == config.SourceProject) {
			by := map[string]string{config.SourceEnv: s.Env, config.SourceProject: "the project's " + config.ProjectFile}[s.Source]
			probs = append(probs, contract.Problem{
				Code: "config.overridden", Severity: contract.SeverityWarning,
				Message: fmt.Sprintf("%s is also set by %s, which takes precedence over the user config file", key, by),
				Hint:    "domainforge config get " + key,
			})
		}
	}
	next := []string{"domainforge config get " + key}
	if in.DryRun {
		v := in.Value
		if slices.Contains(config.URLKeys, key) && strings.TrimSpace(v) != "" {
			v = "URL" // never echo a URL: it can hold credentials
		}
		next = []string{"domainforge config set " + key + " " + quote(v)}
	}
	return Result[ConfigSetOut]{Data: out, Problems: probs, Next: next}, nil
}

// ConfigPath shows which config files are read and whether they exist.
func ConfigPath() Op[ConfigPathIn, ConfigPathOut] {
	return Op[ConfigPathIn, ConfigPathOut]{
		Meta: Meta{Name: "config.path", Path: []string{"config", "path"}, ReadOnly: true,
			Summary: "Show the user config file and the project file, and whether each exists"},
		Run: func(_ context.Context, d Deps, _ ConfigPathIn) (Result[ConfigPathOut], error) {
			cf, err := needConfig(d)
			if err != nil {
				return Result[ConfigPathOut]{}, err
			}
			p := cf.Paths()
			_, probs := cf.Settings()
			return Result[ConfigPathOut]{Data: ConfigPathOut{
				User: p.User, UserFrom: p.UserFrom, UserExists: p.UserExists,
				Project: p.Project, ProjectExists: p.ProjectExists,
			}, Problems: probs, Next: []string{"domainforge config list"}}, nil
		},
	}
}

func needConfig(d Deps) (ConfigFiles, error) {
	if d.Config == nil {
		return nil, contract.Fail(contract.ExitUnavailable, "config.unavailable",
			"there are no config files on this platform", "use the domainforge CLI")
	}
	return d.Config, nil
}

func settingOut(s config.Setting) ConfigSetting {
	return ConfigSetting{
		Key: s.Key, Value: redactValue(s.Key, s.Value), Type: s.Type,
		Source: s.Source, Env: s.Env, UserOnly: s.UserOnly,
	}
}

// redactValue is how a key's value may be printed (config.RedactKey).
func redactValue(key, v string) string { return config.RedactKey(key, v) }
