package config

import (
	"os"
	"path/filepath"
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
	for _, k := range Keys {
		t.Setenv(envName(k), "")
		require.NoError(t, os.Unsetenv(envName(k)))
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
