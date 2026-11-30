//go:build !js

// Package mcp exposes core operations as MCP tools over the official Go SDK.
// Tool registrations are generated into zz_tools_gen.go from core.Operations;
// the SDK infers each tool's input and output schema from the operation's
// typed In and contract.Envelope[Out].
//
// Hard rule: once serving, stdout is the MCP wire and nothing else writes to
// it. Logs go to stderr through Deps.Log.
//
// Native only: the SDK adds ~14 MB to a wasm build and the browser has no
// stdio.
//
// This package has no tests of its own: it is tested through internal/cli,
// which runs each case through the CLI and this server over an in-memory
// transport (parity_test.go: the envelopes must be identical) and caps the
// tool list (behaviour_test.go, TestMCP_ToolCount).
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// NewServer builds an MCP server with every generated tool registered.
func NewServer(d core.Deps) *mcp.Server {
	s := mcp.NewServer(
		&mcp.Implementation{Name: "domainforge", Version: d.Build.Version},
		&mcp.ServerOptions{Logger: d.Log, Instructions: core.MCPInstructions()},
	)
	addGeneratedTools(s, d)
	return s
}

// Serve runs the server on r and w until the client disconnects or ctx ends.
func Serve(ctx context.Context, d core.Deps, r io.ReadCloser, w io.WriteCloser) error {
	err := NewServer(d).Run(ctx, &mcp.IOTransport{Reader: r, Writer: w})
	if errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// failed is the result of a failed operation: the envelope as the structured
// content and its JSON as the text fallback, with IsError set. The SDK fills
// these from Out only for a result that is not an error (go-sdk v1.9 on), so
// a failure sets them itself.
func failed(env any) *mcp.CallToolResult {
	b, err := json.Marshal(env)
	if err != nil {
		// An envelope is plain data: a marshal error is a bug, reported as
		// the SDK reports any handler error.
		var res mcp.CallToolResult
		res.SetError(fmt.Errorf("mcp: marshal a failure envelope: %w", err))
		return &res
	}
	return &mcp.CallToolResult{IsError: true, StructuredContent: json.RawMessage(b),
		Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

// addTool registers op as a tool. Its structured output is the same
// contract.Envelope the CLI prints with --json; a failed operation still
// returns its envelope, with IsError set.
func addTool[In, Out any](s *mcp.Server, d core.Deps, op core.Op[In, Out]) {
	ann := &mcp.ToolAnnotations{ReadOnlyHint: op.ReadOnly}
	if op.Destructive {
		// Only removals say so. Other writes (apply, rename, fmt) change
		// what is there, so they are not promised to be additive either:
		// the hint is left unset, which clients read as "may destroy".
		destructive := true
		ann.DestructiveHint = &destructive
	}
	inType := reflect.TypeFor[In]()
	// The input schema and the descriptions, rendered for MCP by the one
	// renderer opgen uses for the catalog (opgen has checked them).
	inSchema, err := core.InputSchema(inType)
	if err != nil {
		panic("mcp: input schema of " + op.Tool + ": " + err.Error())
	}
	// The inputs the tool no longer takes are in its schema only to be
	// refused with an envelope naming their replacement (docs/contract.md,
	// Gone inputs).
	core.AddGoneInputs(inSchema, op.Tool)
	tool := &mcp.Tool{Name: op.Tool, Description: core.MustRenderText(op.Summary, inType, core.FrontMCP),
		InputSchema: inSchema, Annotations: ann}
	handler := func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, contract.Envelope[Out], error) {
		if req != nil && req.Params != nil {
			if err := core.GoneInputError(op.Tool, req.Params.Arguments); err != nil {
				env := contract.Failure[Out](err)
				return failed(env), env, nil
			}
		}
		env, err := op.Envelope(ctx, d, in)
		if err != nil {
			return failed(env), env, nil
		}
		return nil, env, nil
	}
	if core.NoOutputSchema(op.Tool) {
		// An untyped output: the SDK neither advertises nor checks a
		// schema, and the structured content is still the envelope.
		mcp.AddTool(s, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
			return handler(ctx, req, in)
		})
		return
	}
	out, err := jsonschema.For[contract.Envelope[Out]](&jsonschema.ForOptions{})
	if err != nil {
		panic("mcp: output schema of " + op.Tool + ": " + err.Error())
	}
	tool.OutputSchema = core.CutEnvelopeSchema(out)
	mcp.AddTool(s, tool, handler)
}
