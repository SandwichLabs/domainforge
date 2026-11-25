// The Domain workspace's forms (domain.js has the workspace): one per
// action, each one core op through the session's write gate, its target
// captured by identity when the form opens and resolved again at submit
// (gone or ambiguous is refused inline, nothing sent); deletes dry-run
// first and confirm what goes with the element. D is Domain's host
// (domain.js): its state and helpers, called late (via).
import { oneLine } from "./dom.js";
import { confirm, problemText } from "./forms.js";
import { frag, cmd, plural, pick, done } from "./session.js";
import { via, refused } from "./workspace.js";
import { removalLines as sharedRemovalLines } from "./lifecycle.js";

const KINDS = ["aggregate", "entity", "value_object", "event", "service"];
// Lookups keyed by model data are Maps: a kind or status named
// "__proto__" or "constructor" is just an unknown one.
export const KIND_LABEL = new Map([["aggregate", "Aggregate root"], ["entity", "Entity"], ["value_object", "Value object"], ["event", "Domain event"], ["service", "Domain service"]]);
const STATUSES = ["draft", "accepted", "done", "dropped"];
export const kindLabel = (kind) => KIND_LABEL.get(kind) || "Unknown kind";
// A shard's name (model.ShardName): lower-case letters, digits and
// hyphens, starting with a letter or digit, at most 64 bytes.
const SHARD = /^[a-z0-9][a-z0-9-]{0,63}$/;
// Windows' device names are no shard (model.IsShardName, as
// bundle.ProjectName): con.yaml cannot exist there.
const DEVICE = /^(con|prn|aux|nul|com[1-9]|lpt[1-9])$/i;
// isShardName is model.IsShardName (internal/model/testdata/names.json
// pins the two together).
export const isShardName = (x) => !DEVICE.test(x) && SHARD.test(x);
const SHARD_DIR = new Map([["glossary", "glossary/"], ["requirements", "requirements/"]]);

// shardsOf is the kind's shard names when domainforge.yaml declares its
// layout dir (the export lists them, empty ones too), else null: the file
// layout has no shards and its forms no shard field.
function shardsOf(doc, kind) {
  const sh = doc && doc.shards;
  const xs = sh && typeof sh === "object" && !Array.isArray(sh) ? sh[kind] : null;
  return Array.isArray(xs) ? xs.filter((x) => typeof x === "string") : null;
}

// shardField is the shard row of a term or requirement form (null in the
// file layout): the shard's name, existing ones suggested, a new one made.
function shardField(doc, kind, value, adding) {
  const xs = shardsOf(doc, kind);
  if (!xs) return null;
  const known = xs.length ? " (" + xs.slice(0, 8).join(", ") + (xs.length > 8 ? ", …" : "") + ")" : "";
  return { name: "shard", label: "Shard", value, suggest: xs,
    hint: "a file of " + SHARD_DIR.get(kind) + known + "; a new name makes one" + (adding ? "; empty: the first by name" : "") };
}

// shardError checks a shard field before anything is sent.
function shardError(v, adding) {
  if (v === undefined) return "";
  const x = v.trim();
  if (!x) return adding ? "" : "it stays in a shard: name one";
  if (isShardName(x)) return "";
  if (DEVICE.test(x)) return "a shard may not be named " + oneLine(x, 80) + ": it is a Windows device name (con, prn, aux, nul, com1–9, lpt1–9)";
  return "a shard's name is lower-case letters, digits and hyphens, starting with a letter or digit, at most 64 (" + oneLine(x, 80) + ")";
}

export function formsOf(D) {
  const { S } = D;
  const { doc, inFields, target, resolve, gone, label, toast, render, restore, selKind, shared, openForm, edit, write, focusSelection, newField, editField } = via(D, ["doc", "inFields", "target", "resolve", "gone", "label", "toast", "render", "restore", "selKind", "shared", "openForm", "edit", "write", "focusSelection", "newField", "editField"]);

  // ---- forms: one per action, each one core op -------------------------

  function selectAfter(p, name) {
    return () => {
      S.sel[p] = { name };
      S.last = p;
      S.focus = p;
      restore();
      render();
    };
  }

  function newItem() {
    if (inFields()) return newField();
    const p = S.focus === "main" ? S.last : S.focus;
    if (p === "contexts") {
      return openForm({ title: "New context", submitLabel: "Add", fields: [{ name: "name", label: "Name", required: true, hint: "an identifier: Ordering" }, { name: "desc", label: "Description", type: "textarea" }],
        onSubmit: (v) => edit(cmd(["context", "add"], [v.name], v.desc ? [["--description", v.desc]] : []), selectAfter("contexts", v.name)) });
    }
    if (p === "objects") {
      const t = target("context");
      if (!t) return toast("Add a context first: press 1, then n");
      const rc = resolve(t);
      if (!rc) return gone(t);
      const c = rc.c;
      const aggs = (c.objects || []).filter((o) => o.kind === "aggregate").map((o) => o.name);
      return openForm({ title: "New object in " + oneLine(c.name), submitLabel: "Add",
        fields: [{ name: "name", label: "Name", required: true }, { name: "kind", label: "Kind", type: "select", value: "aggregate", options: KINDS.map((x) => [x, kindLabel(x)]) },
          { name: "agg", label: "Aggregate (entities)", suggest: aggs }, { name: "desc", label: "Description", type: "textarea" }],
        onSubmit: (v) => {
          const r = resolve(t);
          if (!r) return gone(t);
          const flags = [["--kind", v.kind]];
          if (v.agg) flags.push(["--aggregate", v.agg]);
          if (v.desc) flags.push(["--description", v.desc]);
          return edit(cmd(["object", "add"], [r.ref + "." + v.name], flags), () => { selectAfter("objects", v.name)(); });
        } });
    }
    if (p === "terms") return newTerm();
    if (p === "reqs") {
      return openForm({ title: "New requirement", submitLabel: "Add",
        fields: [{ name: "title", label: "Title", required: true }, { name: "external_id", label: "External ID", hint: "optional: the ID a tracker, statute or standard gives it (JIRA-1234, MCC-13-72-065-A)" },
          { name: "status", label: "Status", type: "select", value: "draft", options: STATUSES }, shardField(doc(), "requirements", "", true),
          { name: "body", label: "Body", type: "textarea", hint: "When …, the system shall …" }].filter(Boolean),
        onSubmit: (v) => {
          const bad = shardError(v.shard, true);
          if (bad) return { error: bad };
          const flags = [["--title", v.title], ["--status", v.status]];
          if (v.external_id.trim()) flags.push(["--external-id", v.external_id.trim()]);
          if (v.shard !== undefined && v.shard.trim()) flags.push(["--shard", v.shard.trim()]);
          if (v.body) flags.push(["--body", v.body]);
          return edit(cmd(["req", "add"], [], flags), (data) => selectAfter("reqs", String(data.element || "").replace(/^requirement /, ""))());
        } });
    }
    return null;
  }

  // newTerm is the new-term form; name prefills it (the missing-term
  // quick fix).
  function newTerm(name = "") {
    return openForm({ title: "New term", submitLabel: "Add", fields: [{ name: "name", label: "Term", required: true, value: name }, shardField(doc(), "glossary", "", true), { name: "def", label: "Definition", type: "textarea" }].filter(Boolean),
      onSubmit: (v) => {
        const bad = shardError(v.shard, true);
        if (bad) return { error: bad };
        const flags = v.def ? [["--definition", v.def]] : [];
        if (v.shard !== undefined && v.shard.trim()) flags.push(["--shard", v.shard.trim()]);
        return edit(cmd(["term", "add"], [v.name], flags), selectAfter("terms", v.name));
      } });
  }

  function editItem() {
    if (inFields()) return editField();
    const t = target();
    if (!t) return toast("Select something to edit");
    const r = resolve(t);
    if (!r) return gone(t);
    if (t.kind === "context") {
      const was = r.c.description || "";
      return openForm({ title: "Edit context " + oneLine(r.ref), fields: [{ name: "desc", label: "Description", type: "textarea", value: was }],
        onSubmit: (v, { initial }) => {
          const n = resolve(t);
          if (!n) return gone(t);
          if (v.desc.trim() === initial.desc.trim()) return nothing();
          return edit(cmd(["context", "edit"], [n.ref], [["--description", v.desc]]));
        } });
    }
    if (t.kind === "object") {
      const o = r.o;
      const was = { kind: o.kind || "", agg: o.aggregate || "", desc: o.description || "", schema: o.schema || "" };
      const aggs = (r.c.objects || []).filter((x) => x.kind === "aggregate").map((x) => x.name);
      return openForm({ title: "Edit " + oneLine(r.ref),
        fields: [{ name: "kind", label: "Kind", type: "select", value: was.kind, options: KINDS.map((x) => [x, kindLabel(x)]) },
          { name: "agg", label: "Aggregate (entities)", value: was.agg, suggest: aggs },
          { name: "schema", label: "schema.org type", value: was.schema, hint: "schema:Order; empty clears" },
          { name: "desc", label: "Description", type: "textarea", value: was.desc }],
        onSubmit: (v, { initial: was }) => {
          const n = resolve(t);
          if (!n) return gone(t);
          const flags = [];
          if (v.kind !== was.kind) flags.push(["--kind", v.kind]);
          if (v.agg.trim() !== was.agg.trim()) flags.push(["--aggregate", v.agg]);
          if (v.schema.trim() !== was.schema.trim()) flags.push(["--schema", v.schema]);
          if (v.desc.trim() !== was.desc.trim()) flags.push(["--description", v.desc]);
          if (!flags.length) return nothing();
          return edit(cmd(["object", "edit"], [n.ref], flags));
        } });
    }
    if (t.kind === "term") {
      const x = r.t;
      const was = { def: x.definition || "", syn: (x.synonyms || []).join(", "), forb: (x.forbidden || []).join(", ") };
      return openForm({ title: "Edit term " + oneLine(r.ref),
        fields: [{ name: "def", label: "Definition", type: "textarea", value: was.def }, { name: "syn", label: "Synonyms", value: was.syn, hint: "comma-separated" }, { name: "forb", label: "Forbidden", value: was.forb, hint: "comma-separated: words not to use for it" },
          shardField(doc(), "glossary", x.shard || "", false)].filter(Boolean),
        onSubmit: (v, { initial: was }) => {
          const n = resolve(t);
          if (!n) return gone(t);
          const flags = [];
          if (v.shard !== undefined && v.shard.trim() !== was.shard.trim()) {
            const bad = shardError(v.shard, false);
            if (bad) return { error: bad };
            flags.push(["--shard", v.shard.trim()]);
          }
          if (v.def.trim() !== was.def.trim()) flags.push(["--definition", v.def]);
          if (v.syn !== was.syn) for (const s of splitList(v.syn)) flags.push(["--synonym", s]);
          if (v.forb !== was.forb) for (const s of splitList(v.forb)) flags.push(["--forbidden", s]);
          if (!flags.length) return nothing();
          return edit(cmd(["term", "edit"], [n.ref], flags));
        } });
    }
    if (t.kind === "req") {
      const q = r.q;
      const was = { title: q.title || "", status: q.status || "draft", body: q.body || "" };
      return openForm({ title: "Edit " + oneLine(q.id),
        fields: [{ name: "title", label: "Title", value: was.title }, { name: "external_id", label: "External ID", value: q.external_id || "", hint: "the ID another system gives it; empty: none" },
          { name: "status", label: "Status", type: "select", value: was.status, options: STATUSES }, shardField(doc(), "requirements", q.shard || "", false),
          { name: "body", label: "Body", type: "textarea", value: was.body }].filter(Boolean),
        onSubmit: (v, { initial: was }) => {
          const n = resolve(t);
          if (!n) return gone(t);
          const flags = [];
          if (v.external_id.trim() !== was.external_id.trim()) flags.push(["--external-id", v.external_id.trim()]);
          if (v.shard !== undefined && v.shard.trim() !== was.shard.trim()) {
            const bad = shardError(v.shard, false);
            if (bad) return { error: bad };
            flags.push(["--shard", v.shard.trim()]);
          }
          if (v.title.trim() !== was.title.trim()) flags.push(["--title", v.title]);
          if (v.status !== was.status) flags.push(["--status", v.status]);
          if (v.body.trim() !== was.body.trim()) flags.push(["--body", v.body]);
          if (!flags.length) return nothing();
          return edit(cmd(["req", "edit"], [n.ref], flags));
        } });
    }
    return null;
  }

  function nothing() {
    toast("Nothing changed");
    return true;
  }

  // splitList splits a comma list; an empty one clears (one empty value).
  function splitList(s) {
    const out = s.split(",").map((x) => x.trim()).filter(Boolean);
    return out.length ? out : [""];
  }

  function renameItem() {
    const t = target();
    if (!t) return toast("Select something to rename");
    if (t.kind === "req") return toast("Requirement IDs are fixed; press e to change the title");
    const verb = { context: ["context", "rename"], object: ["object", "rename"], term: ["term", "rename"], field: ["object", "field", "rename"] }[t.kind];
    return openForm({ title: "Rename " + oneLine(label(t)), submitLabel: "Rename", note: "References follow: the rename rewrites them.",
      fields: [{ name: "name", label: "New name", value: t.name, required: true }],
      onSubmit: (v, { initial }) => {
        const n = resolve(t);
        if (!n) return gone(t);
        if (v.name === initial.name) return nothing();
        return edit(cmd(verb, [n.ref, v.name]), () => {
          if (t.kind === "field") S.field = { id: t.id, name: v.name };
          else S.sel[{ context: "contexts", object: "objects", term: "terms" }[t.kind]].name = v.name;
          restore();
        });
      } });
  }

  async function deleteItem() {
    const t = target();
    if (!t) return toast("Select something to delete");
    if (refused(D, toast)) return null;
    const verb = { context: ["context", "rm"], object: ["object", "rm"], term: ["term", "rm"], req: ["req", "rm"], field: ["object", "field", "rm"] }[t.kind];
    const r = resolve(t);
    if (!r) return gone(t);
    const dry = await write(cmd(verb, [r.ref], [["--dry-run"]]), { dryRun: true });
    if (dry.refused) return null;
    if (!dry.ok) return toast("Can't delete " + oneLine(label(t)) + ": " + oneLine(problemText(dry.problems)));
    const { lines, list, after } = removalLines(dry.data, dry.problems);
    const yes = await confirm({ title: "Delete " + oneLine(label(t)) + "?", lines, list, after });
    if (!yes) return toast("Kept " + oneLine(label(t)));
    const n = resolve(t);
    if (!n) return gone(t);
    const res = await write(cmd(verb, [n.ref], [["--yes"]]));
    if (res.ok) {
      toast(done("Deleted " + oneLine(label(t)), res.problems));
      focusSelection(); // the row that took its place
    }
    else if (!res.refused) toast("Can't delete " + oneLine(label(t)) + ": " + oneLine(problemText(res.problems)));
    return null;
  }

  // removalLines is lifecycle.js's (shared with Flows).
  const removalLines = (data, problems) => sharedRemovalLines(data, problems);

  // Object verbs ---------------------------------------------------------

  function moveObject() {
    const t = target("object");
    if (S.last !== "objects" || !t) return toast("Select an object to move it");
    const others = doc().contexts.filter((c) => c.name !== t.ctxName).map((c) => c.name);
    if (!others.length) return toast("There is no other context to move it to");
    return openForm({ title: "Move " + oneLine(label(t)), submitLabel: "Move", note: "References follow: the move rewrites them.",
      fields: [{ name: "to", label: "To context", type: "select", value: others[0], options: others }],
      onSubmit: (v) => {
        const n = resolve(t);
        if (!n) return gone(t);
        return edit(cmd(["object", "mv"], [n.ref, v.to]), () => { S.sel.contexts = { name: v.to }; S.sel.objects = { id: t.id, name: t.name }; restore(); });
      } });
  }

  function linkReq() {
    const k = selKind();
    if (k === "object") {
      const t = target("object");
      const r = resolve(t);
      if (!r) return gone(t);
      const reqs = doc().requirements.filter((q) => !(r.o.requirements || []).includes(q.id));
      if (!reqs.length) return toast("No requirement left to link; add one in 4 with n");
      return openForm({ title: "Link " + oneLine(r.ref) + " to a requirement", submitLabel: "Link",
        fields: [{ name: "id", label: "Requirement", type: "select", value: reqs[0].id, options: reqs.map((q) => [q.id, q.id + " " + oneLine(q.title || "", 60)]) }],
        onSubmit: (v) => {
          const n = resolve(t);
          if (!n) return gone(t);
          return edit(cmd(["req", "link"], [v.id, n.ref]));
        } });
    }
    if (k === "req") {
      const t = target("req");
      const objs = [];
      for (const c of doc().contexts) for (const o of c.objects || []) if (!(o.requirements || []).includes(t.id)) objs.push(c.name + "." + o.name);
      if (!objs.length) return toast("Every object already links " + t.id);
      return openForm({ title: "Link " + oneLine(t.id) + " to an object", submitLabel: "Link",
        fields: [{ name: "obj", label: "Object", type: "select", value: objs[0], options: objs }],
        onSubmit: (v) => (resolve(t) ? edit(cmd(["req", "link"], [t.id, v.obj])) : gone(t)) });
    }
    return toast("Select an object or a requirement to link them");
  }

  // findSchema opens the Schema workspace for the selected object (s): its
  // for: target is the object, captured by identity there.
  function findSchema() {
    const t = target("object");
    if (selKind() !== "object" || !t) return toast("Select an object to find its schema.org type");
    const r = resolve(t);
    if (!r) return gone(t);
    D.ctx.openSchema({ c: r.c, o: r.o });
    return null;
  }

  // newObjectFrom is Schema's c: the new-object form, prefilled from a
  // schema.org type (its name and the mapping), in a context chosen by
  // identity. One object add with --schema.
  function newObjectFrom({ ctxName, name, schema }) {
    const cs = doc().contexts;
    if (!cs.length) return toast("Add a context first: press 1, then n");
    const caps = cs.map((c) => ({ id: frag(c.meta), name: c.name, shared: shared(frag(c.meta)) }));
    let def = cs.findIndex((c) => c.name === ctxName);
    if (def < 0) def = Math.max(cs.findIndex((c) => c.name === S.sel.contexts.name), 0);
    return openForm({ title: "New object from " + oneLine(schema), submitLabel: "Add", note: "Creates the object mapped to " + schema + ".",
      fields: [{ name: "ctx", label: "Context", type: "select", value: String(def), options: cs.map((c, i) => [String(i), oneLine(c.name)]) },
        { name: "name", label: "Name", required: true, value: name, focus: true },
        { name: "kind", label: "Kind", type: "select", value: "aggregate", options: KINDS.map((x) => [x, kindLabel(x)]) },
        { name: "schema", label: "schema.org type", value: schema, hint: "empty: no mapping" },
        { name: "desc", label: "Description", type: "textarea" }],
      onSubmit: (v) => {
        const cap = caps[Number(v.ctx)];
        const i = cap ? pick(doc().contexts, cap, (x) => frag(x.meta), (x) => x.name) : -1;
        if (i < 0) return { error: "context " + oneLine(cap ? cap.name : "") + " is gone (removed or changed since the form opened): nothing was changed" };
        const c = doc().contexts[i];
        const flags = [["--kind", v.kind]];
        if (v.schema.trim()) flags.push(["--schema", v.schema.trim()]);
        if (v.desc) flags.push(["--description", v.desc]);
        return edit(cmd(["object", "add"], [c.name + "." + v.name], flags), () => {
          S.sel.contexts = { id: frag(c.meta), name: c.name };
          selectAfter("objects", v.name)();
        });
      } });
  }

  return { selectAfter, newItem, newTerm, editItem, nothing, renameItem, deleteItem, removalLines, moveObject, linkReq, findSchema, newObjectFrom };
}
