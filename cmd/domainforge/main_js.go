//go:build js && wasm

// The browser build: the same Cobra tree, driven from JavaScript.
//
//	const {exit, stdout, stderr} = globalThis.domainforge.run(["version", "--json"])
//
// Phase 0 only needs this to build and run `version --json` so CI can record
// the bundle size. run is synchronous; when the playground's hosted search
// lands (an HTTP seam, which must yield to the JS event loop), run becomes a
// Promise-returning function.
package main

import (
	"bytes"
	"context"
	"syscall/js"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/cli"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
)

func main() {
	api := js.Global().Get("Object").New()
	api.Set("run", js.FuncOf(run))
	js.Global().Set("domainforge", api)
	select {} // keep the Go runtime alive for later calls
}

func run(_ js.Value, argv []js.Value) any {
	var args []string
	if len(argv) > 0 {
		for i := range argv[0].Length() {
			args = append(args, argv[0].Index(i).String())
		}
	}
	var stdout, stderr bytes.Buffer
	code := cli.Run(context.Background(), args, &stdout, &stderr, cli.Options{
		Build: buildinfo.Get(),
		Schema: func(cli.Env) core.SchemaDB {
			return schemadb.Unavailable{
				Message: "hosted schema search is not connected yet",
				Hint:    "use the domainforge CLI for schema search",
			}
		},
		NoConfigFiles: true,
	})
	return map[string]any{"exit": code, "stdout": stdout.String(), "stderr": stderr.String()}
}
