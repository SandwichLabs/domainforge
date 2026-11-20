package cli

import (
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/spf13/cobra"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// readFileFlag reads the file a file:"name" input field names (see
// tools/opgen) into *dst: path "-" reads stdin, and an empty path leaves
// *dst alone so the operation reports what is missing. Core never touches
// the OS filesystem or stdin; the CLI reads the file and hands core its
// content, the same string an MCP client sends.
//
// Where there is no OS filesystem (the browser), Options.ReadFile opens the
// path instead: the playground's bridge serves the content the page sent.
func readFileFlag(cmd *cobra.Command, a *app, flag, path string, dst *string) error {
	var data []byte
	var err error
	switch path {
	case "":
		return nil
	case "-":
		data, err = readCapped(cmd.InOrStdin())
	default:
		var f io.ReadCloser
		if a.opts.ReadFile != nil {
			f, err = a.opts.ReadFile(path)
		} else {
			f, err = os.Open(path)
		}
		if err == nil {
			data, err = readCapped(f)
			_ = f.Close()
		}
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return contract.Fail(contract.ExitNotFound, "file.not_found",
			"--"+flag+": "+path+" does not exist", "")
	case err != nil:
		return &contract.Error{Exit: contract.ExitUnavailable, Err: err, Problems: []contract.Problem{{
			Code: core.CodeFileUnreadable, Severity: contract.SeverityError,
			Message: "--" + flag + ": cannot read " + path + ": " + err.Error(), Location: path,
		}}}
	}
	*dst = string(data)
	return nil
}

// readCapped reads at most one byte more than core.MaxDocumentBytes, so an
// oversized file is refused by core (apply.too_large) without being read
// whole.
func readCapped(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, core.MaxDocumentBytes+1))
}
