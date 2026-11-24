// pele-check.mjs PELE_JS DIR renders each DIR/*.mmd with Pele (the
// module at PELE_JS) and prints one JSON line per file: {file, ok, error}.
// task docs:diagrams runs it from TestPele_Diagrams (internal/gen,
// build tag pele); it reads only DIR and imports only PELE_JS.
import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const [peleJS, dir] = process.argv.slice(2);
const pele = await import(pathToFileURL(peleJS).href);
for (const f of fs.readdirSync(dir).filter((n) => n.endsWith(".mmd")).sort()) {
  const text = fs.readFileSync(path.join(dir, f), "utf8");
  let error = null;
  try {
    const { svg } = pele.render(text);
    if (typeof svg !== "string" || !svg.includes("<svg")) error = "no SVG";
  } catch (e) {
    error = `${e.code || "error"}: ${e.message}${e.line ? ` at ${e.line}:${e.column}` : ""}`;
  }
  console.log(JSON.stringify({ file: f, ok: error === null, error }));
}
