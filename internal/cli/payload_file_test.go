//go:build !js

package cli

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// payloadReader is a fresh payloadReads over stdin, its working directory
// dir (the OS opener).
func payloadReader(t *testing.T, dir, stdin string) *payloadReads {
	t.Helper()
	t.Chdir(dir)
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(stdin))
	return newPayloadReads(cmd, newApp(Options{}, io.Discard, io.Discard))
}

// @PATH, @- and - in a payload flag (docs/contract.md, Payloads from a
// file): what each reads, and each way it is refused, before core runs.
func TestPayloadFile_Values(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) { require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644)) }
	write("order.json", `{"total": 1}`)
	write("blank.json", " \n\t")
	write("big.json", strings.Repeat(" ", model.MaxPayloadText)+"{}")
	write("-", `{"dash": 1}`)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o755))
	require.NoError(t, os.Symlink("order.json", filepath.Join(dir, "link.json")))
	cases := []struct {
		name, in, stdin, want, code string
		exit                        int
	}{
		{"inline JSON is the payload", `{"a": 1}`, "", `{"a": 1}`, "", 0},
		{"inline YAML is the payload", "a: 1", "", "a: 1", "", 0},
		{"space before @ is no reference", " @order.json", "", " @order.json", "", 0},
		{"a file", "@order.json", "", `{"total": 1}`, "", 0},
		{"through a link: a read the person named", "@link.json", "", `{"total": 1}`, "", 0},
		{"a file named -", "@./-", "", `{"dash": 1}`, "", 0},
		{"stdin", "-", `{"s": 1}`, `{"s": 1}`, "", 0},
		{"stdin, @-", "@-", `{"s": 2}`, `{"s": 2}`, "", 0},
		{"@ alone", "@", "", "", model.CodeBadValue, contract.ExitUsage},
		{"missing", "@nope.json", "", "", "file.not_found", contract.ExitNotFound},
		{"a directory", "@sub", "", "", core.CodeFileUnreadable, contract.ExitUnavailable},
		{"a blank file is not an omitted payload", "@blank.json", "", "", model.CodeBadValue, contract.ExitUsage},
		{"blank stdin", "-", "  \n", "", model.CodeBadValue, contract.ExitUsage},
		{"over the text cap, whatever it holds", "@big.json", "", "", model.CodeTooLarge, contract.ExitUsage},
		{"stdin over the text cap", "-", strings.Repeat("a", model.MaxPayloadText+5), "", model.CodeTooLarge, contract.ExitUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := payloadReader(t, dir, tc.stdin)
			v := tc.in
			err := r.value("payload", &v)
			if tc.code == "" {
				require.NoError(t, err)
				assert.Equal(t, tc.want, v)
				return
			}
			require.Error(t, err)
			assert.Equal(t, tc.exit, contract.ExitCode(err))
			assert.Equal(t, tc.code, contract.ProblemsOf(err)[0].Code)
			assert.Contains(t, contract.ProblemsOf(err)[0].Message, "--payload", "names the flag")
			assert.Equal(t, tc.in, v, "left alone")
		})
	}
}

// Keyed values (STEP=PAYLOAD) read the part after the first =; stdin is
// read once per command, across flags; the reads stop at 16 MiB in all.
func TestPayloadFile_KeyedStdinOnceAndTotal(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pay.yaml"), []byte("amount: 5\n"), 0o644))
	r := payloadReader(t, dir, `{"s": 1}`)
	vs := []string{"Pay=@pay.yaml", "Ship", "Cancel={}", "Refund=-"}
	require.NoError(t, r.list("event", vs, true))
	assert.Equal(t, []string{"Pay=amount: 5\n", "Ship", "Cancel={}", `Refund={"s": 1}`}, vs)
	again := "-"
	err := r.value("interrupt-payload", &again)
	require.Error(t, err)
	assert.Equal(t, model.CodeBadValue, contract.ProblemsOf(err)[0].Code)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "once")

	// 16 MiB in all: 64 files at the text cap pass, the next is refused.
	full := strings.Repeat("a", model.MaxPayloadText)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "full.txt"), []byte(full), 0o644))
	r = payloadReader(t, dir, "")
	vals := make([]string, core.MaxDocumentBytes/model.MaxPayloadText+1)
	for i := range vals {
		vals[i] = "@full.txt"
	}
	err = r.list("case", vals, false)
	require.Error(t, err)
	assert.Equal(t, model.CodeTooLarge, contract.ProblemsOf(err)[0].Code)
	assert.Equal(t, "@full.txt", vals[len(vals)-1], "the one past the total is not taken")
	assert.Equal(t, full, vals[len(vals)-2])
	assert.Equal(t, core.MaxDocumentBytes, r.total, "the total never counts past the cap")

	// The total is compared after each read: a short read that fits is
	// taken at the cap's edge, one that would pass it is refused.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "one.txt"), []byte("a"), 0o644))
	r = payloadReader(t, dir, "")
	r.total = core.MaxDocumentBytes - 1
	v := "@one.txt"
	require.NoError(t, r.value("case", &v))
	assert.Equal(t, "a", v)
	v = "@one.txt"
	err = r.value("case", &v)
	require.Error(t, err)
	assert.Equal(t, model.CodeTooLarge, contract.ProblemsOf(err)[0].Code)
	r = payloadReader(t, dir, "")
	r.total = core.MaxDocumentBytes - 1
	v = "@full.txt"
	err = r.value("case", &v)
	require.Error(t, err, "a read past the total is refused, not taken because the total was under the cap before it")
	assert.Equal(t, model.CodeTooLarge, contract.ProblemsOf(err)[0].Code)
}

// The browser's opener (Options.ReadFile, the playground's run files)
// serves @NAME; a name it lacks is file.not_found.
func TestPayloadFile_BrowserOpener(t *testing.T) {
	files := map[string]string{"order.json": `{"total": 1}`}
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(""))
	r := newPayloadReads(cmd, newApp(Options{ReadFile: func(p string) (io.ReadCloser, error) {
		s, ok := files[p]
		if !ok {
			return nil, fs.ErrNotExist
		}
		return io.NopCloser(strings.NewReader(s)), nil
	}}, io.Discard, io.Discard))
	v := "@order.json"
	require.NoError(t, r.value("payload", &v))
	assert.Equal(t, `{"total": 1}`, v)
	v = "@other.json"
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(r.value("payload", &v)))
}

// End to end: object check --payload @FILE --check is the same envelope
// as the payload inline, and the gate fails with its findings.
func TestPayloadFile_ObjectCheckFromAFile(t *testing.T) {
	dir := copyExample(t)
	state := `{"total": {"amount": 1, "currency": "EUR"}, "lines": [{"quantity": 0, "price": {"amount": 1, "currency": "EUR"}}]}`
	fixture := filepath.Join(t.TempDir(), "order.json")
	require.NoError(t, os.WriteFile(fixture, []byte(state), 0o644))
	p := newProject(t, dir)
	inline := p.run("object", "check", "Ordering.Order", "--payload", state, "--check", "--json")
	fromFile := p.run("object", "check", "Ordering.Order", "--payload", "@"+fixture, "--check", "--json")
	assert.Equal(t, contract.ExitInvalid, inline.code)
	assert.Equal(t, inline.code, fromFile.code)
	assert.JSONEq(t, inline.stdout, fromFile.stdout)
}
