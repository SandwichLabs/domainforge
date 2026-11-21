//go:build js && wasm

// The browser build: the same Cobra tree, driven from the playground's Web
// Worker (web/worker.js) through internal/bridge, which holds everything
// but this wiring (docs/contract.md has the protocol, docs/playground.md
// the rules).
package main

import "github.com/SandwichLabs/domainforge/internal/bridge"

func main() {
	bridge.Expose(&bridge.Bridge{Backend: bridge.OPFS})
	select {} // keep the Go runtime alive for later calls
}
