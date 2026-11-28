package config

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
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

// A bad github:// value is refused without repeating it: user info in it
// could be a credential.
func TestParseGitHub(t *testing.T) {
	o, r, err := ParseGitHub("github://SandwichLabs/domainforge")
	require.NoError(t, err)
	assert.Equal(t, [2]string{"SandwichLabs", "domainforge"}, [2]string{o, r})
	_, _, err = ParseGitHub("github://user:s3cr3t@SandwichLabs/domainforge")
	require.Error(t, err)
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	for _, p := range contract.ProblemsOf(err) {
		assert.NotContains(t, p.Message+p.Hint, "s3cr3t")
	}
	assert.True(t, IsGitHub("GitHub://x"))
	assert.False(t, IsGitHub("https://github.com/x/y"))
	assert.False(t, IsGitHub("git"))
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
		{"embed.url", "ftp://host/x", nil, "config.invalid"},
		{"embed.url", "http:///v1", nil, "config.invalid"},
		{"embed.api_key_env", "MY_KEY_2", "MY_KEY_2", ""},
		{"db.url", "github://SandwichLabs/domainforge", "github://SandwichLabs/domainforge", ""},
		{"db.url", "github://a-b_c.d/r.e-p_o", "github://a-b_c.d/r.e-p_o", ""},
		{"db.url", "https://example.com/data", "https://example.com/data", ""},
		{"db.url", "github://SandwichLabs", nil, "config.invalid"},
		{"db.url", "github://SandwichLabs/domainforge/", nil, "config.invalid"},
		{"db.url", "github://SandwichLabs/domainforge/x", nil, "config.invalid"},
		{"db.url", "github://SandwichLabs/domainforge?x=1", nil, "config.invalid"},
		{"db.url", "github://SandwichLabs/domainforge#x", nil, "config.invalid"},
		{"db.url", "github://user:secret@SandwichLabs/domainforge", nil, "config.invalid"},
		{"db.url", "github://./domainforge", nil, "config.invalid"},
		{"db.url", "github://SandwichLabs/..", nil, "config.invalid"},
		{"db.url", "github://Sand box/domainforge", nil, "config.invalid"},
		{"db.url", "GITHUB://SandwichLabs/domainforge", nil, "config.invalid"},
		{"db.url", "github:SandwichLabs/domainforge", nil, "config.invalid"},
		{"db.url", "github:///domainforge", nil, "config.invalid"},
		{"db.url", "github://" + strings.Repeat("a", 101) + "/r", nil, "config.invalid"},
		{"embed.api_key_env", "2KEY", nil, "config.invalid"},
		{"embed.api_key_env", "A-B", nil, "config.invalid"},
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
		{"a comment-only file keeps its comment", "# just a comment\n", "offline", true, "# just a comment\n\noffline: true\n"},
		{"a string that looks like a bool is quoted", "", "embed.model", "true", "embed:\n  model: \"true\"\n"},
		{"a null section becomes a mapping", "db:\n", "db.auto_pull", false, "db:\n  auto_pull: false\n"},
		{"keys match case-insensitively", "TUI:\n  Theme: dark\n", "tui.theme", "mono", "TUI:\n  Theme: mono\n"},
		{"a flat dotted key is set where it is", "embed.url: http://a/v1\n", "embed.url", "http://b/v1", "embed.url: http://b/v1\n"},
		{"CRLF and a byte-order mark are kept", "\xef\xbb\xbfoffline: true\r\n", "offline", false, "\xef\xbb\xbfoffline: false\r\n"},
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
	for _, bad := range []string{"- a list\n", "tui: dark\n", "a: [\n", "a: 1\n---\nb: 2\n", "tui:\n  theme: a\n  Theme: b\n"} {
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

func TestRedactKey(t *testing.T) {
	assert.Equal(t, "https://api.cloudflare.com", RedactKey("embed.url", "https://u:p@api.cloudflare.com/client/v4/accounts/abc/ai/v1?x=1"))
	assert.Equal(t, "https://mirror.example/data", RedactKey("db.url", "https://u:p@mirror.example/data?token=t#f"))
	assert.Equal(t, "file:///srv/data", RedactKey("db.url", "file:///srv/data"))
	assert.Empty(t, RedactKey("db.url", ""))
	assert.Equal(t, "dark", RedactKey("tui.theme", "dark"))
	assert.Equal(t, "/plain/path.db", RedactURL("/plain/path.db"))
}

// Explain's values are Load's, whichever layers set them: bools from the
// environment as ParseBool reads them, numbers as strings, a project
// file's null wiping the user's value back to the default.
func TestExplain_AgreesWithLoad(t *testing.T) {
	cases := []struct {
		name, user, project string
		env                 map[string]string
	}{
		{"defaults", "", "", nil},
		{"bool env forms", "", "", map[string]string{"DOMAINFORGE_OFFLINE": "1", "DOMAINFORGE_TUI_MOUSE": "F", "DOMAINFORGE_DB_AUTO_PULL": "TRUE"}},
		{"user values", "offline: true\ndb:\n  url: file:///u\n  auto_pull: false\nembed:\n  model: 7\n", "", nil},
		{"project null over user", "db:\n  url: file:///u\n  auto_pull: false\ntui:\n  theme: dark\n",
			"project:\n  name: X\ndb:\n  url:\n  auto_pull:\ntui:\n", nil},
		{"project over user, env over both", "tui:\n  theme: dark\n  mouse: false\n",
			"tui:\n  theme: light\n  mouse: true\n", map[string]string{"DOMAINFORGE_TUI_THEME": "mono"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user, project := isolate(t)
			if tc.user != "" {
				write(t, filepath.Join(user, "config.yaml"), tc.user)
			}
			if tc.project != "" {
				write(t, filepath.Join(project, ProjectFile), tc.project)
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			src := Sources{ProjectDir: project, Interactive: true}
			cfg, err := Load(viper.New(), src)
			require.NoError(t, err)
			ss, probs := Explain(src, nil)
			assert.Empty(t, probs)
			for _, s := range ss {
				assert.Equal(t, fmt.Sprint(valueOf(cfg, s.Key)), s.Value, s.Key)
			}
		})
	}
	t.Run("sources", func(t *testing.T) {
		user, project := isolate(t)
		write(t, filepath.Join(user, "config.yaml"), "db:\n  url: file:///u\n  dir: /u\n")
		write(t, filepath.Join(project, ProjectFile), "db:\n  dir:\n")
		ss, _ := Explain(Sources{ProjectDir: project}, nil)
		assert.Equal(t, SourceDefault, settingOf(t, ss, "db.dir").Source, "the project's null wiped the user's value")
		assert.Equal(t, SourceUser, settingOf(t, ss, "db.url").Source)
	})
}

// A value Load would refuse is a warning on that key, located where it
// was set.
func TestExplain_FlagsInvalidValues(t *testing.T) {
	user, project := isolate(t)
	write(t, filepath.Join(user, "config.yaml"), "tui:\n  theme: bogus\n")
	t.Setenv("DOMAINFORGE_TUI_MOUSE", "maybe")
	_, probs := Explain(Sources{ProjectDir: project}, nil)
	require.Len(t, probs, 2, "%+v", probs)
	locs := []string{probs[0].Location, probs[1].Location}
	assert.ElementsMatch(t, []string{filepath.Join(user, "config.yaml"), "DOMAINFORGE_TUI_MOUSE"}, locs)
}
