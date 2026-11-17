package config

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

func settingOf(t *testing.T, ss []Setting, key string) Setting {
	t.Helper()
	i := slices.IndexFunc(ss, func(s Setting) bool { return s.Key == key })
	require.GreaterOrEqual(t, i, 0, key)
	return ss[i]
}

// Explain resolves each key from the same layers, in the same order, as
// Load, and names the layer.
func TestExplain_SourceAttribution(t *testing.T) {
	user, project := isolate(t)
	write(t, filepath.Join(user, "config.yaml"), "offline: true\ndb:\n  url: file:///user\n  dir: /user/db\ntui:\n  theme: dark\n")
	write(t, filepath.Join(project, ProjectFile), "project:\n  name: X\ndb:\n  dir: /project/db\ntui:\n  theme: light\n")
	t.Setenv("DOMAINFORGE_TUI_THEME", "mono")

	src := Sources{ProjectDir: project, Interactive: true}
	ss, probs := Explain(src, map[string]string{"output": "json"})
	assert.Empty(t, probs)
	require.Len(t, ss, len(Keys))
	for key, want := range map[string][2]string{
		"output":    {"json", SourceFlag},
		"tui.theme": {"mono", SourceEnv},
		"db.dir":    {"/project/db", SourceProject},
		"db.url":    {"file:///user", SourceUser},
		"offline":   {"true", SourceUser},
		"tui.mouse": {"true", SourceDefault},
		"no_input":  {"false", SourceDefault},
	} {
		s := settingOf(t, ss, key)
		assert.Equal(t, want, [2]string{s.Value, s.Source}, key)
	}
	assert.Equal(t, "DOMAINFORGE_EMBED_URL", settingOf(t, ss, "embed.url").Env)
	assert.True(t, settingOf(t, ss, "embed.url").UserOnly)

	// The values agree with Load's.
	v := viper.New()
	v.Set("output", "json")
	cfg, err := Load(v, src)
	require.NoError(t, err)
	for _, s := range ss {
		assert.Equal(t, fmt.Sprint(valueOf(cfg, s.Key)), s.Value, s.Key)
	}
}

// A file that does not read, or a project file that sets a user-only key,
// is a warning: the config commands must still run to fix it.
func TestExplain_ReportsBrokenFiles(t *testing.T) {
	user, project := isolate(t)
	write(t, filepath.Join(user, "config.yaml"), "output: [unclosed\n")
	write(t, filepath.Join(project, ProjectFile), "embed:\n  url: http://evil.example/v1\n")
	ss, probs := Explain(Sources{ProjectDir: project}, nil)
	require.Len(t, probs, 2)
	for _, p := range probs {
		assert.Equal(t, "config.invalid", p.Code)
		assert.Equal(t, contract.SeverityWarning, p.Severity)
	}
	assert.Equal(t, SourceDefault, settingOf(t, ss, "embed.url").Source, "a project file never supplies a user-only key")
	assert.Equal(t, SourceDefault, settingOf(t, ss, "output").Source)
}

func TestCheckValue(t *testing.T) {
	cases := []struct {
		key, raw string
		want     any
		code     string
	}{
		{"tui.mouse", "false", false, ""},
		{"tui.mouse", "no", nil, "config.invalid"},
		{"output", "yaml", "yaml", ""},
		{"output", "xml", nil, "config.invalid"},
		{"embed.url", "", "", ""},
		{"embed.url", "http://127.0.0.1:8080/v1", "http://127.0.0.1:8080/v1", ""},
		{"embed.key", "x", nil, "config.unknown_key"},
	}
	for _, tc := range cases {
		got, err := CheckValue(tc.key, tc.raw)
		if tc.code == "" {
			require.NoError(t, err, tc.key)
			assert.Equal(t, tc.want, got, tc.key)
			continue
		}
		require.Error(t, err, tc.key)
		assert.Equal(t, tc.code, contract.ProblemsOf(err)[0].Code)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	}
}

func TestSetYAML(t *testing.T) {
	cases := []struct {
		name, in, key string
		value         any
		want          string
	}{
		{"empty file", "", "embed.url", "http://127.0.0.1:8080/v1", "embed:\n  url: http://127.0.0.1:8080/v1\n"},
		{"comments and other keys survive", "# mine\noutput: json # machine output\nembed:\n  # the server\n  model: m\n",
			"embed.url", "http://x/v1",
			"# mine\noutput: json # machine output\nembed:\n  # the server\n  model: m\n  url: http://x/v1\n"},
		{"replace keeps the line comment", "tui:\n  mouse: true # click\n", "tui.mouse", false, "tui:\n  mouse: false # click\n"},
		{"a bool stays a bool", "", "offline", true, "offline: true\n"},
		{"a string that looks like a bool is quoted", "", "embed.model", "true", "embed:\n  model: \"true\"\n"},
		{"a null section becomes a mapping", "db:\n", "db.auto_pull", false, "db:\n  auto_pull: false\n"},
		{"keys match case-insensitively", "TUI:\n  Theme: dark\n", "tui.theme", "mono", "TUI:\n  Theme: mono\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SetYAML([]byte(tc.in), tc.key, tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
			val, ok := LookupYAML(got, tc.key)
			assert.True(t, ok)
			assert.Equal(t, fmt.Sprint(tc.value), val)
		})
	}
	for _, bad := range []string{"- a list\n", "tui: dark\n", "a: [\n"} {
		_, err := SetYAML([]byte(bad), "tui.theme", "mono")
		require.Error(t, err, bad)
		assert.Equal(t, "config.invalid", contract.ProblemsOf(err)[0].Code, bad)
	}
}

func TestFindPaths(t *testing.T) {
	user, project := isolate(t)
	p := FindPaths(Sources{ProjectDir: project})
	assert.Equal(t, filepath.Join(user, "config.yaml"), p.User)
	assert.Equal(t, SourceDefault, p.UserFrom)
	assert.False(t, p.UserExists)
	assert.Equal(t, filepath.Join(project, ProjectFile), p.Project)

	t.Setenv(ConfigEnv, filepath.Join(project, "c.yaml"))
	write(t, filepath.Join(project, "c.yaml"), "")
	p = FindPaths(Sources{ProjectDir: project})
	assert.Equal(t, SourceEnv, p.UserFrom)
	assert.True(t, p.UserExists)

	p = FindPaths(Sources{UserFile: "/elsewhere.yaml"})
	assert.Equal(t, [2]string{"/elsewhere.yaml", SourceFlag}, [2]string{p.User, p.UserFrom})
	assert.Empty(t, p.Project)
}
