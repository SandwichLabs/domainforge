// Runs the browser wasm build under Node the way a browser would: with Go's
// browser wasm_exec.js and NO filesystem. (wasm_exec_node.js gives Go a real
// fs, which hides bugs such as reading config files in the browser.)
//
//   node scripts/wasm-smoke.mjs "$(go env GOROOT)/lib/wasm/wasm_exec.js" dist/domainforge.wasm
//
// Exits non-zero unless each command below returns the expected exit code
// and problem code. Without the playground's schema API (opts.api) and an
// installer, schema and db commands must report exit 4 rather than an
// internal error (70); without an open project, project commands do too.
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

const checks = [
  { args: ["version", "--json"], exit: 0 },
  { args: ["schema", "search", "order", "--json"], exit: 4, code: "db.unavailable" },
  { args: ["db", "status", "--json"], exit: 4, code: "assets.unavailable" },
  { args: ["bogus", "--json"], exit: 2, code: "usage" },
  { args: ["validate", "--json"], exit: 3, code: "project.not_found" },
  // The bridge copies at most MaxDocumentBytes+1 of a file flag's content, so
  // core refuses it as on the command line.
  { args: ["apply", "-f", "big.yaml", "--json"], opts: { files: { "big.yaml": "#".repeat(16 * 1024 * 1024 + 10) } }, exit: 2, code: "apply.too_large" },
  { args: ["apply", "-f", "missing.yaml", "--json"], exit: 3, code: "file.not_found" },
];
let failed = false;
for (const c of checks) {
  const res = await globalThis.domainforge.run(c.args, c.opts ?? {}); // a Promise: Run is a goroutine
  let env;
  try {
    env = JSON.parse(res.stdout);
  } catch {
    console.error(c.args.join(" "), "stdout is not JSON:", res.stdout, res.stderr);
    failed = true;
    continue;
  }
  const code = env.problems[0]?.code;
  const ok = res.exit === c.exit && env.ok === (c.exit === 0) && (c.code === undefined || code === c.code);
  console.log(ok ? "ok  " : "FAIL", c.args.join(" "), JSON.stringify({ exit: res.exit, code, data: env.data }));
  failed ||= !ok;
}
// The command bar's tokenizer is Go's (cliform.Split).
const split = globalThis.domainforge.split("domainforge schema search 'customer order' --json");
const splitOK = JSON.stringify(split.argv) === JSON.stringify(["schema", "search", "customer order", "--json"]);
console.log(splitOK ? "ok  " : "FAIL", "split", JSON.stringify(split));
failed ||= !splitOK || !globalThis.domainforge.split("a 'b").error;
// Two runs sent at once resolve in order, one at a time.
const [a, b] = await Promise.all([globalThis.domainforge.run(["version"]), globalThis.domainforge.run(["bogus"])]);
const orderOK = a.exit === 0 && b.exit === 2;
console.log(orderOK ? "ok  " : "FAIL", "two runs at once");
failed ||= !orderOK;
process.exit(failed ? 1 : 0);
