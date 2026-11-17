// Runs the browser wasm build under Node the way a browser would: with Go's
// browser wasm_exec.js and NO filesystem. (wasm_exec_node.js gives Go a real
// fs, which hides bugs such as reading config files in the browser.)
//
//   node scripts/wasm-smoke.mjs "$(go env GOROOT)/lib/wasm/wasm_exec.js" dist/domainforge.wasm
//
// Exits non-zero unless each command below returns the expected exit code
// and problem code. The browser has no database or installer, so schema and
// db commands must report exit 4 rather than an internal error (70).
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
];
let failed = false;
for (const c of checks) {
  const res = globalThis.domainforge.run(c.args);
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
process.exit(failed ? 1 : 0);
