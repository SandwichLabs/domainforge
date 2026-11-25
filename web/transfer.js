// Export .zip and Import (the header's buttons and their dialogs): the
// project as a zip handed to the browser, and a zip or an apply document
// imported as a new project. Import switches projects, so it is refused
// while the session is busy and is itself busy while in flight (the dialog
// stays open, Esc and Cancel off, until the reply). docs/playground.md
// (Zip export and import) has the rules. ctx: bridge, page, session,
// notice, say, log, entry (the Log's), switching, loadProjects,
// refreshCounts, showStatus (app.js and projects.js).
import { plural } from "./session.js";
import { oneLine, $ } from "./dom.js";

export function createTransfer(ctx) {
  const { bridge, page, session, notice, say, log, entry } = ctx;

  // download hands bytes to the browser as a file, through a Blob URL.
  function download(name, bytes) {
    const url = URL.createObjectURL(new Blob([bytes], { type: "application/zip" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = name;
    a.hidden = true;
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 60000);
    return url;
  }

  // target is the project the dialog exports (the open one, or the
  // Projects workspace's selection: x), captured when it opens.
  let target = "";
  function openExport(name) {
    if (!name) {
      notice("Open a project to export it.");
      return;
    }
    target = name;
    $("export-error").textContent = "";
    $("export-title").textContent = "Export " + (page.nameOf ? page.nameOf(name) : name) + ".zip";
    $("export-dlg").showModal();
    $("export-go").focus();
  }
  $("export-button").addEventListener("click", () => openExport(page.project));
  $("export-cancel").addEventListener("click", () => $("export-dlg").close());
  $("export-form").addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const go = $("export-go");
    if (go.disabled) return;
    go.disabled = true;
    try {
      const specs = $("export-specs").checked;
      // Another project than the open one is zipped without its lock (a
      // read, as a read-only tab reads).
      const res = await bridge.send("export", target && target !== page.project ? { specsOnly: specs, project: target } : { specsOnly: specs });
      if (!res.ok) {
        $("export-error").textContent = res.error || "the export failed";
        return;
      }
      const name = res.name + (specs ? "-specs" : "") + ".zip";
      const bytes = res.data;
      const url = download(name, bytes);
      page.lastExport = { name, files: res.files, size: bytes.byteLength, url };
      $("export-dlg").close();
      const text = "Exported " + name + ": " + plural(res.files.length, "file") + ", " + bytes.byteLength + " bytes";
      log({ shown: "(export " + name + ")", exit: 0, summary: text });
      say(text);
      session.toast(text);
    } finally {
      go.disabled = false;
    }
  });

  // nameFrom is a project name from a file name: lower case, the allowed
  // characters, at most 64.
  function nameFrom(file) {
    const base = String(file || "").replace(/\.(zip|ya?ml|json)$/i, "").replace(/-specs$/, "");
    const n = base.toLowerCase().replace(/[^a-z0-9._-]+/g, "-").replace(/^[^a-z0-9]+/, "").slice(0, 64);
    return n || "imported";
  }

  $("import-button").addEventListener("click", () => {
    const why = ctx.switching();
    if (why) {
      notice(why);
      return;
    }
    $("import-error").textContent = "";
    $("import-file").value = "";
    $("import-name").value = "";
    $("import-dlg").showModal();
    $("import-file").focus();
  });
  $("import-cancel").addEventListener("click", () => { if (!importing) $("import-dlg").close(); });
  // While the import runs the dialog stays (Esc does nothing): its reply
  // says what happened, and the page switches only then.
  let importing = false;
  $("import-dlg").addEventListener("cancel", (ev) => { if (importing) ev.preventDefault(); });
  $("import-file").addEventListener("change", () => {
    const f = $("import-file").files[0];
    if (f && !$("import-name").value) $("import-name").value = nameFrom(f.name);
  });
  $("import-form").addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const go = $("import-go");
    if (go.disabled) return;
    const err = (t) => { $("import-error").textContent = t; };
    err("");
    const f = $("import-file").files[0];
    const name = $("import-name").value.trim();
    if (!f) return err("Choose a .zip or an apply document first.");
    if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(name)) return err("A project name is lower case letters, digits and . _ -, up to 64 characters.");
    if (page.projects.includes(name)) return err("Project " + name + " exists already: choose another name.");
    const why = ctx.switching();
    if (why) return err(why);
    go.disabled = true;
    $("import-cancel").disabled = true;
    importing = true;
    page.busy++;
    page.switching++;
    session.chromeAll();
    try {
      const head = new Uint8Array(await f.slice(0, 4).arrayBuffer());
      const zip = head[0] === 0x50 && head[1] === 0x4b; // PK
      let res;
      if (zip) {
        // The archive's own cap is checked in Go before it is parsed; a file
        // far over it is not even read here.
        if (f.size > page.limits.archive) return err(f.name + " is over " + Math.floor(page.limits.archive / (1 << 20)) + " MiB, the most an import reads.");
        res = await bridge.send("import", { project: name, kind: "zip", data: await f.arrayBuffer() });
      } else {
        if (f.size > page.limits.bytes) return err(f.name + " is over " + Math.floor(page.limits.bytes / (1 << 20)) + " MiB, the most an apply document holds.");
        res = await bridge.send("import", { project: name, kind: "document", data: await f.text(), filename: f.name });
      }
      page.lastImport = res;
      for (const r of res.runs || []) {
        const e = { line: r.line, shown: r.line, argv: r.argv, exit: r.exit, stdout: r.stdout, stderr: r.stderr, wrote: true, noAgain: true };
        page.entries.push(e);
        entry(e);
      }
      if (!res.ok) {
        err(oneLine((res.code ? res.code + ": " : "") + (res.error || "the import failed"), 1000) + " Nothing was imported.");
        return null;
      }
      ctx.showStatus(res);
      $("import-dlg").close();
      const skipped = res.skipped || [];
      const text = zip
        ? "Imported " + plural(res.files, "file") + " into " + name + (skipped.length ? "; skipped " + skipped.length + ": " + skipped.slice(0, 5).map((x) => x.path + " (" + x.why + ")").join(", ") + (skipped.length > 5 ? ", …" : "") : "")
        : "Imported " + f.name + " into " + name + " (init, then apply -f)";
      await ctx.loadProjects();
      await ctx.refreshCounts();
      // It opens and validates: its problems are shown (the counts, and
      // here), never a reason to undo the import.
      const ps = (session.S.snap && session.S.snap.problems) || [];
      const nErr = ps.filter((p) => p.severity === "error").length;
      const nWarn = ps.filter((p) => p.severity === "warning").length;
      const full = text + " · validate: " + plural(nErr, "error") + ", " + plural(nWarn, "warning") + (nErr + nWarn ? " (⚠ ✖ in the header list them)" : "");
      // Names from the archive are shown escaped, as rows show model text.
      log({ shown: oneLine("(import " + f.name + " → " + name + ")"), exit: 0, summary: oneLine(full, 2000) });
      say(full);
      session.toast(full);
      return null;
    } finally {
      go.disabled = false;
      $("import-cancel").disabled = false;
      importing = false;
      page.switching--;
      page.busy--;
      session.renderAll();
    }
  });

  return { openExport };
}
