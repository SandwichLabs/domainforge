package cli

import (
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/spf13/cobra"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// readFileFlag reads the file a file:"name" input field names (see
// tools/opgen) into *dst: path "-" reads stdin, and an empty path leaves
// *dst alone so the operation reports what is missing. Core never touches
// the OS filesystem or stdin; the CLI reads the file and hands core its
// content, the same string an MCP client sends.
func readFileFlag(cmd *cobra.Command, flag, path string, dst *string) error {
	var data []byte
	var err error
	switch path {
	case "":
		return nil
	case "-":
		data, err = io.ReadAll(cmd.InOrStdin())
	default:
		data, err = os.ReadFile(path)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return contract.Fail(contract.ExitNotFound, "file.not_found",
			"--"+flag+": "+path+" does not exist", "")
	case err != nil:
		return &contract.Error{Exit: contract.ExitUnavailable, Err: err, Problems: []contract.Problem{{
			Code: "file.unreadable", Severity: contract.SeverityError,
			Message: "--" + flag + ": cannot read " + path + ": " + err.Error(), Location: path,
		}}}
	}
	*dst = string(data)
	return nil
}
