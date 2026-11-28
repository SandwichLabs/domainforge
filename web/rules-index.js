// The Rules index (docs/playground.md, Rules index): the rule-like
// entries of every object (field constraints, rules, guards) and the
// helpers that name them, pure over a snapshot (rules.js memoizes
// ruleIndex per snapshot; the TUI's rules_index.go).
import { frag, uriFrag } from "./session.js";
import { trKey } from "./lifecycle.js";


// isRuleProblem: a problem [3] lists (the TUI's isRuleProblem).
export const isRuleProblem = (p) => String(p.code || "").startsWith("rule.") || p.code === "model.unknown_payload_key";
export const probKey = (p) => [p.code, p.uri || "", p.message].join("\u0000");
// locElement is the element a problem's location names in parentheses.
export const locElement = (loc) => {
  const m = /\(([^()]*)\)$/.exec(String(loc || ""));
  return m ? m[1] : "";
};
export const num = (v) => String(v);

// constraintParts are a field's constraints, one each.
export function constraintParts(f) {
  const out = [];
  if (f.min !== undefined && f.min !== null) out.push("min " + num(f.min));
  if (f.max !== undefined && f.max !== null) out.push("max " + num(f.max));
  if (f.min_length !== undefined && f.min_length !== null) out.push("min_length " + f.min_length);
  if (f.max_length !== undefined && f.max_length !== null) out.push("max_length " + f.max_length);
  if (f.pattern) out.push("pattern " + JSON.stringify(f.pattern));
  if (f.format) out.push("format " + f.format);
  return out;
}
export const hasConstraints = (f) => constraintParts(f).length > 0;

// entry builders: one per rule-like element (the TUI's ruleEntry).
export function fieldEntry(c, o, f) {
  return { kind: "field", c, o, f, meta: f.meta, ref: c.name + "." + o.name + "." + f.name, id: o.name + "." + f.name, loc: o.name + "." + f.name };
}
export function ruleEntry(c, o, r) {
  return { kind: "rule", c, o, r, meta: r.meta, ref: r.id, id: r.id, loc: r.id };
}
export function guardEntry(c, o, m, tr) {
  return { kind: "guard", c, o, m, tr, meta: tr.meta, ref: c.name + "." + o.name + "#" + m.name + "/" + trKey(tr), id: trKey(tr), loc: o.name + "#" + m.name + "/" + trKey(tr) };
}
// objectRules: an object's entries in rule list's order.
export function objectRules(c, o) {
  const out = [];
  for (const f of o.fields || []) if (hasConstraints(f)) out.push(fieldEntry(c, o, f));
  for (const r of o.rules || []) out.push(ruleEntry(c, o, r));
  for (const m of o.machines || []) for (const tr of m.transitions || []) if (tr.guard) out.push(guardEntry(c, o, m, tr));
  return out;
}
export const enforcement = (e) => (e.kind === "field" ? "native" : e.kind === "guard" ? "extension" : e.r.expression ? "extension" : "docs");
export const severity = (e) => (e.kind === "rule" && e.r.severity ? e.r.severity : "error");
export const kindName = (e) => (e.kind === "field" ? "field" : e.kind === "guard" ? "guard" : "rule");
export function entrySummary(e) {
  if (e.kind === "field") return e.f.name + ": " + constraintParts(e.f).join(", ");
  if (e.kind === "guard") return e.tr.guard || "";
  return e.r.expression || e.r.message || "";
}

// ruleIndex builds the sets, their entries, [3]'s problems and every
// problem by fragment and by location, once per snapshot: contexts are
// the export's, all its validate problems.
export function ruleIndex(contexts, all, gen, snap) {
  const x = { gen, snap, sets: [], problems: [], entryFrag: new Map(), entryLoc: new Map() };
  const push = (m, k, v) => { if (!m.has(k)) m.set(k, []); m.get(k).push(v); };
  // Every entry by fragment and by the element a location names (a guard
  // with or without its context), each a list: a copied file shares its
  // original's fragments, and a name may be shared too.
  const objs = [];
  for (const c of contexts) {
    for (const o of c.objects || []) {
      const rs = objectRules(c, o);
      if (!rs.length) continue;
      for (const e of rs) {
        const f = frag(e.meta);
        if (f) push(x.entryFrag, f, e);
        push(x.entryLoc, e.loc, e);
        if (e.kind === "guard") push(x.entryLoc, c.name + "." + e.loc, e);
      }
      objs.push([c, o, rs]);
    }
  }
  const one = (es) => (es && es.length === 1 ? es[0] : null);
  // ofProblem is the entry a problem is about, as the problems list's
  // behaviourOf: by its URI's fragment when exactly one entry has it,
  // else (a fragment a copy shares) by its location's element when
  // exactly one entry is that and has the fragment; a fragment nothing
  // has is gone, never a namesake. Without a fragment, by the location.
  const ofProblem = (p) => {
    const f = uriFrag(p.uri);
    const el = locElement(p.location);
    if (f) {
      const es = x.entryFrag.get(f) || [];
      if (es.length <= 1) return es[0] || null;
      const l = (x.entryLoc.get(el) || []).filter((e) => es.includes(e));
      return l.length === 1 ? l[0] : null;
    }
    return p.uri ? null : one(x.entryLoc.get(el));
  };
  x.ofProblem = ofProblem;
  const problems = all;
  const errs = [];
  const rest = [];
  const mine = new Map(); // entry -> its problems, errors first
  const warns = new Map();
  for (const p of problems) {
    if (isRuleProblem(p)) (p.severity === "error" ? errs : rest).push(p);
    if (p.severity !== "error" && p.severity !== "warning") continue;
    const e = ofProblem(p);
    if (e) push(p.severity === "error" ? mine : warns, e, p);
  }
  for (const [e, ws] of warns) for (const p of ws) push(mine, e, p);
  x.problems = [...errs, ...rest];
  const probsOf = (e) => mine.get(e) || [];
  x.probsOf = probsOf;
  const add = (c, o, rules) => {
    const bad = rules.some((e) => probsOf(e).some((p) => p.severity === "error"));
    x.sets.push({ c, o, rules, bad, ref: o ? c.name + "." + o.name : c.name, id: frag(o ? o.meta : c.meta) });
  };
  for (const c of contexts) {
    const mineC = objs.filter(([cc]) => cc === c);
    add(c, null, mineC.flatMap(([, , rs]) => rs));
    for (const [, o, rs] of mineC) add(c, o, rs);
  }
  return x;
}
