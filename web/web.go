// Package web holds the browser playground's page: plain JavaScript modules
// and CSS, no build step. domainforge serve embeds these files; the wasm
// bundle and Go's wasm_exec.js are build output (task web:build puts them in
// dist/web) and are never committed.
package web

import "embed"

// FS is the page's files.
//
//go:embed index.html style.css app.js bridge.js worker.js opfs.js dom.js forms.js undo.js session.js palette.js domain.js schema.js generate.js picker.js expr.js lifecycle.js
var FS embed.FS
