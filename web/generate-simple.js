// Generate in the Simplified layout (docs/playground.md, Simplified
// layout: Generate; board MobileGenerate): the same workspace, dry run and
// write drawn for a phone. The targets are toggles (each one gen enable or
// gen disable through the session's gate, as space in [1]); the outputs
// are [2]'s rows (+ new, ~ changed, = same), a tap shows that file's diff;
// the footer has Export .zip (the header's) and Write N files, which is w
// (gen all with the dry run's stamp as its guard). Nothing here runs in
// Advanced.
import { h, $, fill, oneLine } from "./dom.js";
import { plural } from "./session.js";
import { simple, needs } from "./layout.js";
import { gated, refused } from "./workspace.js";


// genSimpleOf: host gives the workspace's state and verbs: G, P, page,
// files(), current(), errors(), writes(f), targetRows(), infoFresh(),
// toggleTarget(name, on), write(), toast(text).
export function genSimpleOf(host) {
  needs("generate-simple", host, ["G", "P", "page", "files", "current", "errors", "writes", "targetRows", "toggleTarget", "write", "toast"]);
  const { G, P, page } = host;

  // toWrite is what Write writes: the files that change (+ ~ −), the
  // manifest aside (as w's toast counts them).
  const toWrite = () => host.files().filter((f) => host.writes(f) && f.path !== "gen/.manifest");

  // label is the Write button's: N files, or why it is off.
  function writeState() {
    if (!page.project) return { off: "Open a project first", text: "Write" };
    if (!page.writable) return { off: "Read-only: this project is open in another tab", text: "Write" };
    if (!host.current()) return { off: "The run is updating: try again when it lands", text: "Write…" };
    const n = host.errors();
    if (n) return { off: "Write is off: " + plural(n, "error") + " (the problems button lists them)", text: "Write is off" };
    if (G.run && G.run.error) return { off: "Nothing to write: the dry run failed (Lint says why)", text: "Write" };
    const k = toWrite().length;
    if (!k) return { off: "Nothing to write: every file is up to date", text: "Up to date" };
    return { off: "", text: "Write " + plural(k, "file") };
  }

  function render() {
    if (!simple()) return;
    const fs = host.files();
    const t = G.run && G.run.data ? G.run.data.totals : null;
    const change = fs.filter(host.writes).length;
    const same = fs.length - change;
    $("g-sum").textContent = !page.project ? "Open a project to generate."
      : !page.writable ? "Read-only: no dry run in this tab"
      : !host.current() ? "Dry run…" + (fs.length ? " (the rows below are the last run's)" : "")
      : t ? "Dry run · " + plural(change, "file") + " change · " + same + " unchanged" : "Dry run";
    // The targets: one toggle each, by name.
    const ts = host.targetRows();
    fill($("g-tgts"), ...ts.map((x) => {
      const b = h("button", { type: "button", class: "btn tgt", id: "gt-tog-" + x.name.replace(/[^A-Za-z0-9_-]/g, "_"), "data-name": x.name, "aria-pressed": String(!!x.enabled), "data-write": "" },
        h("span", { class: "tgt-box", "aria-hidden": "true" }, x.enabled ? "☑" : "☐"), oneLine(x.name, 40));
      b.setAttribute("aria-label", oneLine(x.name, 60) + (x.enabled ? ", on: tap to disable (gen disable)" : ", off: tap to enable (gen enable)"));
      b.onclick = () => {
        if (refused(P, host.toast)) return null;
        // By name, as shown: the toggle sends what its state says now.
        const now = host.targetRows().find((y) => y.name === x.name);
        if (!now) return host.toast(oneLine(x.name) + " is no longer a target");
        if (!!now.enabled !== !!x.enabled) return host.toast("The targets changed since they were shown: look again");
        return host.toggleTarget(x.name, !!x.enabled);
      };
      return b;
    }));
    if (!ts.length) fill($("g-tgts"), h("span", { class: "muted small" }, G.info ? "No targets" : "Loading the targets…"));
    const ws = writeState();
    const wb = $("g-write");
    wb.textContent = ws.text;
    wb.title = ws.off || "domainforge gen " + ((G.run && G.run.only) || "all");
    wb.setAttribute("aria-disabled", ws.off ? "true" : "false");
    wb.dataset.count = String(ws.off ? 0 : toWrite().length);
  }

  $("g-write").addEventListener("click", () => {
    const ws = writeState();
    if (ws.off) return host.toast(ws.off);
    return gated(P, host.toast, host.write)();
  });
  $("g-export").addEventListener("click", () => $("export-button").click());

  return { render, toWrite };
}
