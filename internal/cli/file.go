package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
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
			f, err = openRegular(flag, path)
		}
		if err == nil {
			data, err = readCapped(f)
			_ = f.Close()
		}
	}
	var ce *contract.Error
	switch {
	case errors.As(err, &ce):
		return err
	case errors.Is(err, fs.ErrNotExist):
		return contract.Fail(contract.ExitNotFound, core.CodeFileNotFound,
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

// payloadReads reads the @FILE, @- and - values of one command's payload
// flags (a payload:"value" or payload:"keyed" input field; see
// tools/opgen and docs/contract.md, Payloads from a file): stdin at most
// once, at most core.MaxDocumentBytes in all, each value at most one byte
// past the payload text cap, so core refuses an oversized one as it
// refuses that text inline. Core never reads a file: it gets the text.
type payloadReads struct {
	cmd   *cobra.Command
	a     *app
	stdin bool
	total int
}

func newPayloadReads(cmd *cobra.Command, a *app) *payloadReads {
	return &payloadReads{cmd: cmd, a: a}
}

// ptr reads *dst when the flag was given.
func (r *payloadReads) ptr(flag string, dst *string) error {
	if dst == nil {
		return nil
	}
	return r.value(flag, dst)
}

// list reads each value of a repeated flag: the whole value, or with
// keyed the part after the first = (a value with no = is left for core
// to refuse).
func (r *payloadReads) list(flag string, dst []string, keyed bool) error {
	for i := range dst {
		if !keyed {
			if err := r.value(flag, &dst[i]); err != nil {
				return err
			}
			continue
		}
		k, v, ok := strings.Cut(dst[i], "=")
		if !ok {
			continue
		}
		if err := r.value(flag, &v); err != nil {
			return err
		}
		dst[i] = k + "=" + v
	}
	return nil
}

// value replaces *dst with what it refers to: the file of @PATH, or stdin
// for - and @-. Any other value is the payload itself and is left alone.
func (r *payloadReads) value(flag string, dst *string) error {
	v := *dst
	if v != "-" && !strings.HasPrefix(v, "@") {
		return nil
	}
	if v == "@" {
		return contract.Fail(contract.ExitUsage, model.CodeBadValue, "--"+flag+": @ needs a file: @PATH, or - for stdin", "")
	}
	var data []byte
	var err error
	what := "stdin"
	if v == "-" || v == "@-" {
		if r.stdin {
			return contract.Fail(contract.ExitUsage, model.CodeBadValue, "--"+flag+": stdin can be read once per command", "")
		}
		r.stdin = true
		data, err = io.ReadAll(io.LimitReader(r.cmd.InOrStdin(), model.MaxPayloadText+1))
	} else {
		path := v[1:]
		what = path
		data, err = r.readFile(flag, path)
	}
	if err != nil {
		return err
	}
	if len(data) > model.MaxPayloadText {
		// Read one byte past the cap: refused here, as core refuses such
		// text inline, whatever the text is (all blank included).
		return contract.Fail(contract.ExitUsage, model.CodeTooLarge,
			fmt.Sprintf("--%s %s is too large: more than %d bytes of text", flag, v, model.MaxPayloadText), "")
	}
	// The total counts what was read, so it never passes the cap: a read
	// that would take it past is refused (and is the most read past it, at
	// most one value's cap).
	if r.total+len(data) > core.MaxDocumentBytes {
		return contract.Fail(contract.ExitUsage, model.CodeTooLarge,
			fmt.Sprintf("--%s: the payloads read from files and stdin pass %d bytes in all", flag, core.MaxDocumentBytes), "")
	}
	r.total += len(data)
	if strings.TrimSpace(string(data)) == "" {
		msg := "--" + flag + " " + v + ": the file is empty"
		if what == "stdin" {
			msg = "--" + flag + " " + v + ": stdin is empty"
		}
		return contract.Fail(contract.ExitUsage, model.CodeBadValue, msg, "")
	}
	*dst = string(data)
	return nil
}

// readFile reads a payload file through the opener a file flag uses: the
// OS (a regular file only, after links: openRegular), or Options.ReadFile
// where there is no OS filesystem.
func (r *payloadReads) readFile(flag, path string) ([]byte, error) {
	var f io.ReadCloser
	var err error
	if r.a.opts.ReadFile != nil {
		f, err = r.a.opts.ReadFile(path)
	} else {
		f, err = openRegular(flag, path)
	}
	var data []byte
	if err == nil {
		data, err = io.ReadAll(io.LimitReader(f, model.MaxPayloadText+1))
		_ = f.Close()
	}
	var ce *contract.Error
	switch {
	case errors.As(err, &ce):
		return nil, err
	case errors.Is(err, fs.ErrNotExist):
		return nil, contract.Fail(contract.ExitNotFound, core.CodeFileNotFound, "--"+flag+": "+path+" does not exist", "")
	case err != nil:
		return nil, unreadable(flag, path, "cannot read "+path+": "+err.Error())
	}
	return data, nil
}

// openRegular opens path (after links) for reading when it is a regular
// file, and refuses anything else (a directory, a FIFO, a device, a
// socket) as file.unreadable. The open is non-blocking (oNonblock), so a
// FIFO with no writer, even one swapped in for the path a moment before,
// never blocks open(2); the check is of the handle opened, never of the
// path again, so what is checked is what is read. A regular file ignores
// the flag: its reads block as ever.
func openRegular(flag, path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|oNonblock, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = unreadable(flag, path, path+" is not a regular file; pipe it to - instead")
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func unreadable(flag, path, msg string) error {
	return &contract.Error{Exit: contract.ExitUnavailable, Err: errors.New(msg), Problems: []contract.Problem{{
		Code: core.CodeFileUnreadable, Severity: contract.SeverityError, Message: "--" + flag + ": " + msg, Location: path,
	}}}
}
