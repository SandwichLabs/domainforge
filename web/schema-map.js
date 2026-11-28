// The Schema workspace's writes (schema.js has the workspace): map and unmap, a Properties row's toggle, accepting
// the mapping suggestions, and creating an object from a type. Every write through the session's gate.
import { oneLine } from "./dom.js";
import { confirm, problemText } from "./forms.js";
import { frag, cmd, plural, pick, done } from "./session.js";
import { refused } from "./workspace.js";
import { hostOf } from "./layout.js";

const ACCEPT_FLOOR = 0.6; // a: suggest's own floor for proposing a mapping

export function mapsOf(host) {
  host = hostOf("schema-map", host); // a missing name throws, naming the part
  const { ctx, P, page, SC, SUGG_UPDATING, TYPE_TABS, isTypeKind, short, curTab, focusPanel, forObj, hit, propRows, render, suggestions, term, toast, wanted, wantKey } = host;
  // mapWrite runs one mapping op through the session's gate. schema map and
  // unmap never ask first (they take no --yes: core cannot answer
  // confirm.required for them), so there is no confirm path here.
  const mapWrite = (argv, chained) => P.write(argv, { chained });

  // gone refuses an action whose for: object left the snapshot.
  function goneFor() {
    const what = SC.forT ? SC.forT.ctxName + "." + SC.forT.name : "the object";
    toast(oneLine(what) + (P.missed === "ambiguous" ? " shares its identity with a copy (meta.duplicate_id): nothing was changed" : " is gone (removed or changed since Schema opened for it): nothing was changed"));
    render();
  }

  // runJobs runs an action's writes one after another as one busy span
  // (session chain): each job resolves its target right before its write;
  // a refusal (a command-bar run landed in between) stops the rest.
  async function runJobs(jobs) {
    let ok = 0;
    const failed = [];
    const introduced = []; // problems the writes that went ahead introduced
    let stopped = "";
    await P.chain(async () => {
      for (const j of jobs) {
        const argv = j.argv();
        if (!argv) {
          failed.push(j.what + " (gone)");
          continue;
        }
        const r = await mapWrite(argv, true);
        if (r.refused) {
          stopped = r.refused;
          break;
        }
        if (r.ok) {
          ok++;
          introduced.push(...(r.problems || []));
        }
        else {
          failed.push(j.what + ": " + problemText(r.problems));
          // The fields' maps need the object's: when it fails, the rest
          // would map properties of a type the object is not mapped to.
          if (j.first) {
            stopped = "failed";
            break;
          }
        }
      }
    });
    return { ok, failed, stopped, n: jobs.length, introduced };
  }

  function report(what, out) {
    if (out.stopped === "failed") toast(what + ": " + out.failed[0] + "; stopped, nothing else written");
    else if (out.stopped) toast(what + ": " + out.ok + " of " + out.n + " done, then refused: " + out.stopped);
    else if (out.failed.length) toast(what + ": " + out.ok + " of " + out.n + " done; failed: " + out.failed.join("; "));
    else toast(done(what + ": " + plural(out.ok, "write"), out.introduced));
  }

  // fieldJob maps (term) or unmaps (term "") one field of the for: object,
  // re-resolved by identity when it runs.
  // The capture is taken when the job is built, not when it fires: a write
  // earlier in the chain gives a copy its own fragment, and a fragment that
  // was shared must still be told apart by name.
  function fieldJob(field, fieldId, term) {
    const sel = { id: fieldId, name: field, shared: P.shared(fieldId) };
    return {
      what: field,
      argv: () => {
        const r = forObj();
        if (!r) return null;
        const fs = r.o.fields || [];
        const i = pick(fs, sel, (f) => frag(f.meta), (f) => f.name);
        if (i < 0) return null;
        const ref = r.ref + "." + fs[i].name;
        return term ? cmd(["schema", "map"], [ref, term]) : cmd(["schema", "unmap"], [ref]);
      },
    };
  }

  function objectJob(type) {
    return {
      what: "the object",
      first: true,
      argv: () => {
        const r = forObj();
        return r ? cmd(["schema", "map"], [r.ref, type]) : null;
      },
    };
  }

  // needFor says why a mapping action cannot run ("" when it can), and
  // gives the for: object and the type.
  function mapping() {
    const x = hit();
    if (!x) return { why: "Search for a type first, then m maps the object to it" };
    if (!SC.forT) return { why: "m maps the object Schema was opened for: select one in Domain and press s" };
    if (!isTypeKind(x.kind)) return { why: "Objects map to types: " + x.id + " is a " + (x.kind || "term") + " (type: scopes the search to types)" };
    const r = forObj();
    if (!r) return { gone: true };
    return { why: "", r, type: x.id };
  }

  // mapKey is m: map the for: object to the type when it is not (asking
  // first when it is mapped to another), else apply the checked boxes
  // (map the checked, unmap the unchecked mapped ones).
  async function mapKey() {
    const m = mapping();
    if (m.gone) return goneFor();
    if (m.why) return toast(m.why);
    if (refused(P, toast)) return null;
    if ((m.r.o.schema || "") !== m.type) return mapObject(m);
    // Mapped already: m applies the boxes, which only the Properties tab
    // shows; elsewhere it opens that tab (as the TUI's openMapping).
    if (curTab() !== "Properties") return openProperties(oneLine(m.r.ref) + " is mapped to " + oneLine(m.type) + ": space checks rows, m maps the checked ones");
    return mapSelected(m);
  }

  // openProperties shows the Properties tab (the mapping view), focused.
  function openProperties(text) {
    SC.tab.type = TYPE_TABS.indexOf("Properties");
    SC.focus = "main";
    toast(text);
    render();
    focusPanel("main", true);
    return null;
  }

  async function mapObject(m) {
    const cur = m.r.o.schema || "";
    const what = m.r.ref + " to " + m.type;
    if (cur) {
      const yes = await confirm({ title: "Map " + oneLine(what) + "?", lines: [oneLine(m.r.ref) + " is mapped to " + oneLine(cur) + ".", "Map it to " + oneLine(m.type) + " instead? Its fields keep their properties; validate reports any " + oneLine(m.type) + " lacks."], action: "Map" });
      if (!yes) return toast("Kept " + oneLine(m.r.ref) + " mapped to " + oneLine(cur));
    }
    const argv = objectJob(m.type).argv();
    if (!argv) return goneFor();
    const r = await mapWrite(argv, false);
    if (r.refused || r.declined) return;
    if (r.ok) {
      // Boxes checked on the preview stay checked: m maps them next.
      const kept = [...SC.want.values()].filter(Boolean).length;
      SC.tab.type = TYPE_TABS.indexOf("Properties");
      toast(done("Mapped " + what + ": the Properties tab maps its fields" + (kept ? "; " + plural(kept, "checked row") + " kept: m maps them" : ""), r.problems));
    } else toast("Can't map " + oneLine(what) + ": " + oneLine(problemText(r.problems)));
    render();
  }

  // ready gives the suggestions an action may act on: current for this
  // snapshot, object and type; else a notice and null.
  function freshSuggestions(m) {
    const s = suggestions(m.type);
    if (!s || !s.fresh) {
      toast(SUGG_UPDATING);
      return null;
    }
    if (!s.data) {
      toast("No mapping suggestions: " + oneLine(problemText(s.problems) || s.error));
      return null;
    }
    return s;
  }

  async function mapSelected(m) {
    const s = freshSuggestions(m);
    if (!s) return null;
    const show = term("show", m.type);
    const rows = propRows(m.type, show && show.data, s, m.r);
    const jobs = [];
    for (const row of rows) {
      if (!row.checkable || !row.field) continue;
      const want = wanted(row);
      if (want && !row.mapped) jobs.push(fieldJob(row.field, row.fieldId, row.prop));
      else if (!want && row.mapped) jobs.push(fieldJob(row.field, row.fieldId, ""));
    }
    if (!jobs.length) return toast("Nothing to change: space checks or unchecks the row under the cursor, then m maps the checked rows");
    const out = await runJobs(jobs);
    SC.want.clear();
    report("Map selected on " + m.r.ref, out);
    render();
    return null;
  }

  // acceptAll is a: map every unmapped, non-custom, non-identity field
  // whose best candidate scores ACCEPT_FLOOR or more (the TUI's rule),
  // after mapping the object to the type when it is not.
  async function acceptAll() {
    const m = mapping();
    if (m.gone) return goneFor();
    if (m.why) return toast(m.why.replace(/^m /, "a ").replace("then m maps", "then a maps"));
    if (refused(P, toast)) return null;
    // a acts on the suggestions the Properties tab shows; elsewhere it opens it.
    if (curTab() !== "Properties") return openProperties("The suggestions for " + oneLine(m.r.ref) + ": a accepts every one scoring " + ACCEPT_FLOOR.toFixed(2) + " or more");
    const s = freshSuggestions(m);
    if (!s) return null;
    const fields = new Map((m.r.o.fields || []).map((f) => [f.name, f]));
    const jobs = [];
    for (const fs of s.data.fields || []) {
      const f = fields.get(fs.field);
      if (!f || f.schema || f.custom || f.identity) continue;
      const c = (fs.candidates || [])[0];
      if (c && c.score >= ACCEPT_FLOOR) jobs.push(fieldJob(f.name, frag(f.meta), c.id));
    }
    const cur = m.r.o.schema || "";
    if (cur !== m.type) {
      if (cur) return toast(oneLine(m.r.ref) + " is mapped to " + oneLine(cur) + ": m maps it to " + oneLine(m.type) + " first");
      jobs.unshift(objectJob(m.type));
    }
    if (!jobs.length) return toast("Nothing scores " + ACCEPT_FLOOR.toFixed(2) + " or more to accept; space checks a row, m maps the checked ones");
    const out = await runJobs(jobs);
    SC.want.clear();
    report("Accept all on " + m.r.ref, out);
    render();
    return null;
  }

  // toggleRow is space in the Properties table: check or uncheck the row
  // under the cursor (nothing is written until m).
  function toggleRow() {
    const m = mapping();
    if (m.gone) return goneFor();
    if (m.why) return toast(m.why);
    const s = freshSuggestions(m);
    if (!s) return null;
    const show = term("show", m.type);
    const rows = propRows(m.type, show && show.data, s, m.r);
    const row = rows[Math.min(SC.prow, rows.length - 1)];
    if (!row) return null;
    if (!row.checkable) return toast(row.custom ? row.field + " is custom: deliberately unmapped" : "No field suggested for " + row.label + ": nothing to map");
    SC.want.set(wantKey(row), !wanted(row));
    render();
    return null;
  }

  // create is c: Domain's new-object form, prefilled from the type.
  function create() {
    const x = hit();
    if (!x) return toast("Search for a type first, then c creates an object from it");
    if (!isTypeKind(x.kind)) return toast("c creates an object from a type: " + x.id + " is a " + (x.kind || "term"));
    if (!page.project) return toast("Open a project to create objects");
    const r = forObj();
    ctx.createObject({ ctxName: r ? r.c.name : "", name: x.label || short(x.id), schema: x.id });
    return null;
  }

  return { mapKey, acceptAll, create, toggleRow, goneFor };
}
