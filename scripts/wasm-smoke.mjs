// Runs the browser wasm build under Node the way a browser would: with Go's
// browser wasm_exec.js and NO filesystem. (wasm_exec_node.js gives Go a real
// fs, which hides bugs such as reading config files in the browser.)
//
//   node scripts/wasm-smoke.mjs "$(go env GOROOT)/lib/wasm/wasm_exec.js" dist/domainforge.wasm
//
// Exits non-zero unless `domainforge version --json` returns ok:true.
import { readFile } from "node:fs/promises";
import { createRequire } from "node:module";

const [execJS, wasmPath] = process.argv.slice(2);
if (!execJS || !wasmPath) {
  console.error("usage: wasm-smoke.mjs <wasm_exec.js> <domainforge.wasm>");
  process.exit(2);
}

delete globalThis.fs; // force wasm_exec.js to install its browser stub
createRequire(import.meta.url)(execJS);

const go = new globalThis.Go();
const { instance } = await WebAssembly.instantiate(await readFile(wasmPath), go.importObject);
go.run(instance); // returns when main blocks; domainforge.run is then defined

const res = globalThis.domainforge.run(["version", "--json"]);
let env;
try {
  env = JSON.parse(res.stdout);
} catch {
  console.error("stdout is not JSON:", res.stdout, res.stderr);
  process.exit(1);
}
console.log(JSON.stringify({ exit: res.exit, envelope: env }));
process.exit(res.exit === 0 && env.ok === true ? 0 : 1);
