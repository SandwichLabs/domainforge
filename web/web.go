// Package web holds the browser playground's page: plain JavaScript modules
// and CSS, no build step. domainforge serve embeds these files; the wasm
// bundle and Go's wasm_exec.js are build output (task web:build puts them in
// dist/web) and are never committed.
package web

import "embed"

// FS is the page's files.
//
//go:embed index.html style.css app.js bridge.js worker.js worker-lock.js opfs.js dom.js layout.js limits.js forms.js undo.js session.js palette.js workspace.js sources.js schema-batch.js domain.js domain-fields.js domain-lifecycle.js domain-forms.js problems.js schema.js schema-map.js generate.js generate-view.js picker.js expr.js lifecycle.js projects.js projects-ws.js transfer.js shell.js boot.js cmdassist.js domain-simple.js projects-simple.js flows.js flows-edit.js flows-view.js flows-sim.js flows-run.js rules.js rules-view.js rules-edit.js rules-trace.js rules-index.js rules-reads.js schema-simple.js generate-simple.js flows-simple.js rules-simple.js log-simple.js imports.js disk.js
var FS embed.FS
