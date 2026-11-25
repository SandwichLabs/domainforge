// The caps and name lists the page checks before it sends: Go's
// (internal/bridge's Limits), which the worker passes on in the engine's
// ready status (app.js calls setLimits). Read them at use time
// (limits.payload), never into a module constant: until the engine is
// ready they are the defaults below, which limits_test.go pins to Go's
// (TestLimits_DefaultsAreGos), so the page never runs on a stale copy.
//
// The defaults are one JSON object between the markers, for that test.
// prettier-ignore
const DEFAULTS = /* limits */ {
  "files": 16,
  "bytes": 16777216,
  "archive": 285212672,
  "expr": 4096,
  "argBytes": 65536,
  "payload": 65536,
  "simEvents": 1000,
  "sources": 64,
  "effects": 64,
  "suggestTargets": 200,
  "imports": 64,
  "severities": ["error", "warning", "info"],
  "expectations": ["pass", "fail"]
} /* end limits */;

// limits is the one object every module reads (page.limits is it too).
export const limits = structuredClone(DEFAULTS);

// setLimits takes the engine's: a key it sends replaces the default; one
// it does not keep the default.
export function setLimits(from) {
  if (!from || typeof from !== "object") return;
  for (const k of Object.keys(DEFAULTS)) if (from[k] !== undefined) limits[k] = from[k];
}
