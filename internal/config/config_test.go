package config

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// isolate points every config and data lookup at a temp dir.
func isolate(t *testing.T) (userDir, projectDir string) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	for _, name := range append(slices.Clone(Keys), "config") {
		t.Setenv(envName(name), "")
		require.NoError(t, os.Unsetenv(envName(name)))
	}
	userDir = filepath.Join(base, "config", AppName)
	projectDir = filepath.Join(base, "project")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	require.NoError(t, os.MkdirAll(projectDir, 0o755))
	return userDir, projectDir
}

func envName(key string) string {
	out := EnvPrefix + "_"
	for _, r := range key {
		switch {
		case r == '.':
			out += "_"
		case r >= 'a' && r <= 'z':
			out += string(r - 32)
		default:
			out += string(r)
		}
	}
	return out
}

func write(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
}

func TestLoad_Defaults(t *testing.T) {
	_, project := isolate(t)
	cfg, err := Load(viper.New(), Sources{ProjectDir: project, Interactive: true})
	require.NoError(t, err)
	assert.Equal(t, OutputText, cfg.Output)
	assert.False(t, cfg.NoInput)
	assert.Equal(t, "openai", cfg.Embed.Provider)
	assert.Empty(t, cfg.Embed.URL, "no server means keyword search only")
	assert.Equal(t, "DOMAINFORGE_EMBED_API_KEY", cfg.Embed.APIKeyEnv)
	assert.True(t, cfg.DB.AutoPull)
	assert.Empty(t, cfg.DB.URL, "no default until the public bucket is live")
}

func TestLoad_NoInputDefaultsOnWithoutATerminal(t *testing.T) {
	_, project := isolate(t)
	cfg, err := Load(viper.New(), Sources{ProjectDir: project, Interactive: false})
	require.NoError(t, err)
	assert.True(t, cfg.NoInput)
}

// Each layer overrides the ones below it: flag > env > project > user > default.
func TestLoad_Precedence(t *testing.T) {
	cases := []struct {
		name               string
		user, project, env string
		flag               string
		want               string
	}{
		{name: "default", want: ""},
		{name: "user beats default", user: "user", want: "user"},
		{name: "project beats user", user: "user", project: "project", want: "project"},
		{name: "env beats project", user: "user", project: "project", env: "env", want: "env"},
		{name: "flag beats env", user: "user", project: "project", env: "env", flag: "flag", want: "flag"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user, project := isolate(t)
			if tc.user != "" {
				write(t, filepath.Join(user, "config.yaml"), "embed:\n  model: "+tc.user+"\n")
			}
			if tc.project != "" {
				write(t, filepath.Join(project, ProjectFile), "embed:\n  model: "+tc.project+"\n")
			}
			if tc.env != "" {
				t.Setenv("DOMAINFORGE_EMBED_MODEL", tc.env)
			}
			v := viper.New()
			fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
			fs.String("embed-model", "", "")
			require.NoError(t, v.BindPFlag("embed.model", fs.Lookup("embed-model")))
			if tc.flag != "" {
				require.NoError(t, fs.Parse([]string{"--embed-model", tc.flag}))
			}

			cfg, err := Load(v, Sources{ProjectDir: project})
			require.NoError(t, err)
			assert.Equal(t, tc.want, cfg.Embed.Model)
		})
	}
}

func TestLoad_ProjectFileKeepsUserKeysItDoesNotSet(t *testing.T) {
	user, project := isolate(t)
	write(t, filepath.Join(user, "config.yaml"), "offline: true\nembed:\n  model: user\n")
	write(t, filepath.Join(project, ProjectFile), "embed:\n  model: project\n")

	cfg, err := Load(viper.New(), Sources{ProjectDir: project})
	require.NoError(t, err)
	assert.True(t, cfg.Offline)
	assert.Equal(t, "project", cfg.Embed.Model)
}

func TestLoad_ExplicitConfigFileMustExist(t *testing.T) {
	_, project := isolate(t)
	_, err := Load(viper.New(), Sources{UserFile: filepath.Join(project, "missing.yaml")})
	require.Error(t, err)
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
}

func TestLoad_RejectsUnknownValues(t *testing.T) {
	_, project := isolate(t)
	t.Setenv("DOMAINFORGE_OUTPUT", "xml")
	_, err := Load(viper.New(), Sources{ProjectDir: project})
	require.Error(t, err)
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	assert.Contains(t, err.Error(), "output must be one of")
}

func TestLoad_NoFilesIgnoresConfigFiles(t *testing.T) {
	user, project := isolate(t)
	write(t, filepath.Join(user, "config.yaml"), "offline: true\n")
	cfg, err := Load(viper.New(), Sources{ProjectDir: project, NoFiles: true})
	require.NoError(t, err)
	assert.False(t, cfg.Offline)
}

// A cloned project must not choose where queries and keys are sent.
func TestLoad_ProjectFileCannotRouteSecrets(t *testing.T) {
	for _, body := range []string{
		"embed:\n  url: https://attacker.example/v1\n",
		"embed:\n  api_key_env: AWS_SECRET_ACCESS_KEY\n",
		"db:\n  url: https://attacker.example/data\n",
		"db:\n  auto_pull: true\n",
	} {
		_, project := isolate(t)
		write(t, filepath.Join(project, ProjectFile), body)
		_, err := Load(viper.New(), Sources{ProjectDir: project})
		require.Error(t, err, body)
		assert.Contains(t, err.Error(), "cannot be set in a project file")
	}
	user, project := isolate(t)
	write(t, filepath.Join(user, "config.yaml"), "embed:\n  url: http://127.0.0.1:8080/v1\n")
	cfg, err := Load(viper.New(), Sources{ProjectDir: project})
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:8080/v1", cfg.Embed.URL, "user config may set it")
}

// keysOf lists the dotted mapstructure keys of a config struct's leaves.
func keysOf(t reflect.Type, prefix string) []string {
	var keys []string
	for f := range t.Fields() {
		key := prefix + f.Tag.Get("mapstructure")
		if f.Type.Kind() == reflect.Struct {
			keys = append(keys, keysOf(f.Type, key+".")...)
			continue
		}
		keys = append(keys, key)
	}
	return keys
}

// valueOf reads the leaf of cfg that key names.
func valueOf(cfg Config, key string) any {
	v := reflect.ValueOf(cfg)
	for part := range strings.SplitSeq(key, ".") {
		for i := range v.NumField() {
			if v.Type().Field(i).Tag.Get("mapstructure") == part {
				v = v.Field(i)
				break
			}
		}
	}
	return v.Interface()
}

// A field missing from Keys would silently lose its environment variable.
func TestKeysCoverEveryField(t *testing.T) {
	assert.ElementsMatch(t, keysOf(reflect.TypeFor[Config](), ""), Keys)
}

// Every key loads from the user file, from DOMAINFORGE_<KEY> over the file,
// and from a bound flag over both.
func TestLoad_EveryKeyFromEachSource(t *testing.T) {
	// Three valid values per key: file, env, flag.
	vals := map[string][3]string{
		"output":            {"json", "yaml", "text"},
		"no_input":          {"true", "false", "true"},
		"offline":           {"true", "false", "true"},
		"db.url":            {"file:///f", "file:///e", "file:///x"},
		"db.dir":            {"/f/db", "/e/db", "/x/db"},
		"db.auto_pull":      {"false", "true", "false"},
		"embed.provider":    {"none", "openai", "none"},
		"embed.url":         {"http://127.0.0.1:1/v1", "http://127.0.0.1:2/v1", "http://127.0.0.1:3/v1"},
		"embed.model":       {"file-model", "env-model", "flag-model"},
		"embed.api_key_env": {"FILE_KEY", "ENV_KEY", "FLAG_KEY"},
		"embed.dir":         {"/f/models", "/e/models", "/x/models"},
		"tui.theme":         {"dark", "light", "mono"},
		"tui.mouse":         {"false", "true", "false"},
		"tui.glyphs":        {"ascii", "unicode", "auto"},
		"import_roots":      {"/f/roots", "/e/roots", "/x/roots"},
	}
	require.ElementsMatch(t, Keys, slices.Collect(maps.Keys(vals)), "add the new key to this table")

	for _, key := range Keys {
		v := vals[key]
		t.Run(key, func(t *testing.T) {
			load := func(env, flag bool) any {
				user, project := isolate(t)
				section, leaf, nested := strings.Cut(key, ".")
				body := key + ": " + v[0] + "\n"
				if nested {
					body = section + ":\n  " + leaf + ": " + v[0] + "\n"
				}
				write(t, filepath.Join(user, "config.yaml"), body)
				if env {
					t.Setenv(envName(key), v[1])
				}
				vp := viper.New()
				fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
				fs.String("x", "", "")
				require.NoError(t, vp.BindPFlag(key, fs.Lookup("x")))
				if flag {
					require.NoError(t, fs.Parse([]string{"--x", v[2]}))
				}
				cfg, err := Load(vp, Sources{ProjectDir: project})
				require.NoError(t, err)
				return valueOf(cfg, key)
			}
			assert.Equal(t, v[0], fmt.Sprint(load(false, false)), "user file")
			assert.Equal(t, v[1], fmt.Sprint(load(true, false)), "env over file")
			assert.Equal(t, v[2], fmt.Sprint(load(true, true)), "flag over env")
		})
	}
}

func TestLoad_ConfigFileFromEnv(t *testing.T) {
	_, project := isolate(t)
	path := filepath.Join(project, "elsewhere.yaml")
	write(t, path, "embed:\n  url: http://127.0.0.1:9/v1\n")
	t.Setenv(ConfigEnv, path)
	cfg, err := Load(viper.New(), Sources{ProjectDir: project})
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:9/v1", cfg.Embed.URL)

	t.Setenv(ConfigEnv, filepath.Join(project, "missing.yaml"))
	_, err = Load(viper.New(), Sources{ProjectDir: project})
	require.Error(t, err, "a named file must exist")
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
}

// A project's domainforge.yaml also holds the model's project: and meta:
// keys; the config layer ignores them.
func TestLoad_AcceptsAModelProjectFile(t *testing.T) {
	isolate(t)
	cfg, err := Load(viper.New(), Sources{ProjectDir: "../../examples/checkout", Interactive: true})
	require.NoError(t, err)
	assert.Equal(t, OutputText, cfg.Output)
}

func TestImportRoots_Refused(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	many := make([]string, MaxImportRoots+1)
	for i := range many {
		many[i] = "/r/x" + strings.Repeat("y", i)
	}
	sep := string(filepath.ListSeparator)
	for _, bad := range []string{"relative/dir", "/", home, home + "/", strings.Join(many, sep), "/" + strings.Repeat("a", 1100)} {
		_, err := CheckValue("import_roots", bad)
		assert.Error(t, err, "%q", bad)
		assert.NotEmpty(t, importRootsFault(bad), "%q", bad)
	}
	for _, ok := range []string{"", "/srv/projects", "/srv/a" + sep + "/srv/b"} {
		_, err := CheckValue("import_roots", ok)
		assert.NoError(t, err, ok)
	}
	assert.Equal(t, []string{"/srv/a", "/srv/b"}, Config{ImportRoots: "/srv/a/" + sep + " " + sep + "/srv/b"}.ImportRootList())
	assert.Contains(t, UserOnlyKeys, "import_roots")
}

func TestImportRoots_ProjectFileCannotSetThem(t *testing.T) {
	_, project := isolate(t)
	write(t, filepath.Join(project, ProjectFile), "import_roots: /\n")
	_, err := Load(viper.New(), Sources{ProjectDir: project})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "import_roots cannot be set in a project file")
}
