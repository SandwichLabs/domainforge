//go:build !js

package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

func settingsOf(t *testing.T, r result) map[string]core.ConfigSetting {
	t.Helper()
	var out core.ConfigListOut
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &out))
	m := map[string]core.ConfigSetting{}
	for _, s := range out.Settings {
		m[s.Key] = s
	}
	return m
}

func TestConfig_GetAndList(t *testing.T) {
	isolate(t)
	user := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "domainforge", "config.yaml")
	writeFile(t, user, "embed:\n  url: https://api.cloudflare.com/client/v4/accounts/SECRET-ACCOUNT/ai/v1\ntui:\n  theme: dark\n")
	t.Setenv("DOMAINFORGE_OFFLINE", "true")

	r := runWithEnv(t, "config", "list", "--json", "--no-input")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	assert.NotContains(t, r.stdout, "SECRET-ACCOUNT")
	s := settingsOf(t, r)
	assert.Equal(t, core.ConfigSetting{Key: "embed.url", Value: "https://api.cloudflare.com", Type: "string", Source: "user",
		Env: "DOMAINFORGE_EMBED_URL", UserOnly: true}, s["embed.url"])
	assert.Equal(t, [2]string{"dark", "user"}, [2]string{s["tui.theme"].Value, s["tui.theme"].Source})
	assert.Equal(t, [2]string{"true", "env"}, [2]string{s["offline"].Value, s["offline"].Source})
	assert.Equal(t, [2]string{"true", "flag"}, [2]string{s["no_input"].Value, s["no_input"].Source})
	assert.Equal(t, [2]string{"json", "flag"}, [2]string{s["output"].Value, s["output"].Source})
	assert.Equal(t, [2]string{"true", "default"}, [2]string{s["tui.mouse"].Value, s["tui.mouse"].Source})

	r = runWithEnv(t, "config", "get", "embed.url")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	assert.Equal(t, "https://api.cloudflare.com  (user)\n", r.stdout)

	r = runWithEnv(t, "config", "get", "embed.key", "--json")
	assert.Equal(t, contract.ExitUsage, r.code)
	assert.Equal(t, []string{"config.unknown_key"}, problemCodes(envelope(t, r).Problems))
}

// runWithEnv runs a command without isolating again, so the test's
// config file and environment stay in place.
func runWithEnv(t *testing.T, args ...string) result {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(t.Context(), args, &out, &errb, Options{Build: testBuild})
	return result{code, out.String(), errb.String()}
}

func TestConfig_Set(t *testing.T) {
	isolate(t)
	user := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "domainforge", "config.yaml")

	r := runWithEnv(t, "config", "set", "embed.url", "https://api.cloudflare.com/client/v4/accounts/SECRET/ai/v1", "--dry-run", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.NotContains(t, r.stdout, "SECRET")
	assert.NoFileExists(t, user)
	r = runWithEnv(t, "config", "set", "embed.url", "https://api.cloudflare.com/client/v4/accounts/SECRET/ai/v1", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.NotContains(t, r.stdout, "SECRET")
	var out core.ConfigSetOut
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &out))
	assert.Equal(t, core.ConfigSetOut{Key: "embed.url", Value: "https://api.cloudflare.com", Path: user, Action: core.ActionCreated}, out)
	info, err := os.Stat(user)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "a new config file is private")

	// Comments and other keys survive; the file's mode is kept.
	writeFile(t, user, "# mine\noutput: json # machines\nembed:\n  # the server\n  url: http://127.0.0.1:8080/v1\n")
	require.NoError(t, os.Chmod(user, 0o640))
	r = runWithEnv(t, "config", "set", "tui.mouse", "false")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	got, err := os.ReadFile(user)
	require.NoError(t, err)
	assert.Equal(t, "# mine\noutput: json # machines\nembed:\n  # the server\n  url: http://127.0.0.1:8080/v1\ntui:\n  mouse: false\n", string(got))
	info, err = os.Stat(user)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())

	// Setting the current value writes nothing; a dry run writes nothing.
	r = runWithEnv(t, "config", "set", "tui.mouse", "false", "--json")
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &out))
	assert.Equal(t, core.ActionUnchanged, out.Action)
	r = runWithEnv(t, "config", "set", "tui.theme", "mono", "--dry-run", "--json")
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &out))
	assert.Equal(t, core.ActionUpdated, out.Action)
	after, err := os.ReadFile(user)
	require.NoError(t, err)
	assert.Equal(t, string(got), string(after))

	// Bad keys and values are usage errors and write nothing.
	for _, args := range [][]string{{"embed.key", "x"}, {"tui.mouse", "maybe"}, {"output", "xml"}} {
		r = runWithEnv(t, append([]string{"config", "set"}, append(args, "--json")...)...)
		assert.Equal(t, contract.ExitUsage, r.code, args)
	}
	after, err = os.ReadFile(user)
	require.NoError(t, err)
	assert.Equal(t, string(got), string(after))

	// A value the environment overrides is written, with a warning.
	t.Setenv("DOMAINFORGE_TUI_THEME", "light")
	r = runWithEnv(t, "config", "set", "tui.theme", "dark", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Equal(t, []string{"config.overridden"}, problemCodes(envelope(t, r).Problems))
}

// A broken configuration stops every command but the config commands,
// whose hint points at them, and config set repairs it.
func TestConfig_RepairsABrokenConfig(t *testing.T) {
	isolate(t)
	user := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "domainforge", "config.yaml")
	writeFile(t, user, "tui:\n  theme: bogus # oops\n")

	r := runWithEnv(t, "version")
	require.Equal(t, contract.ExitUsage, r.code)
	assert.Contains(t, r.stderr, "error: tui.theme must be one of auto, dark, light, high-contrast, mono, got \"bogus\"\n  fix: domainforge config path\n")

	r = runWithEnv(t, "config", "list", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Equal(t, "bogus", settingsOf(t, r)["tui.theme"].Value)
	ps := envelope(t, r).Problems
	require.Len(t, ps, 1)
	assert.Equal(t, contract.SeverityWarning, ps[0].Severity)

	r = runWithEnv(t, "config", "set", "tui.theme", "auto")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	r = runWithEnv(t, "version")
	assert.Equal(t, contract.ExitOK, r.code, r.stderr)

	// A --config file that does not exist yet: path reports it, set creates it.
	other := filepath.Join(t.TempDir(), "sub", "c.yaml")
	r = runWithEnv(t, "config", "path", "--config", other, "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	var p core.ConfigPathOut
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &p))
	assert.Equal(t, core.ConfigPathOut{User: other, UserFrom: "flag", Project: p.Project}, p)
	r = runWithEnv(t, "config", "set", "offline", "true", "--config", other)
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	assert.FileExists(t, other)
	r = runWithEnv(t, "version", "--config", other)
	assert.Equal(t, contract.ExitOK, r.code, r.stderr)
}
