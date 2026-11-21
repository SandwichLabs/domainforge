// The project picker (the project button's dialog): the list of this
// browser's projects with Open and Remove, Create, and New from example
// (init's templates). Every switch (open, create, example, remove) runs as
// a switch span: while it is in flight every write and workspace key is
// busy and the command bar refuses, so nothing typed meanwhile lands on the
// project it opens (the worker refuses a request for the old one too).
// ctx: bridge, page, store, session, notice, run (the command bar's),
// showStatus, refreshCounts (app.js).
import { quote } from "./session.js";
import { $ } from "./dom.js";

export function createProjects(ctx) {
  const { bridge, page, store, session, notice } = ctx;

  async function loadProjects() {
    const res = await bridge.send("list");
    if (res.ok) {
      page.projects = res.projects;
      ctx.showStatus(res);
    }
    const list = $("project-list");
    list.replaceChildren();
    if (!res.ok && (res.fatal || page.error)) {
      // The engine is gone: say so, not "no projects".
      const li = document.createElement("li");
      li.className = "empty failed";
      li.textContent = "The engine failed (" + (res.error || page.error) + "): reload the page to see your projects.";
      list.append(li);
      return;
    }
    if (page.projects.length === 0) {
      const li = document.createElement("li");
      li.className = "empty";
      li.textContent = "No projects yet: create one below.";
      list.append(li);
    }
    for (const name of page.projects) {
      const li = document.createElement("li");
      li.className = name === page.project ? "current" : "";
      li.dataset.project = name;
      const label = document.createElement("span");
      label.className = "grow";
      label.textContent = name + (name === page.project ? (page.writable ? "  (open)" : "  (open, read-only)") : "");
      const openBtn = document.createElement("button");
      openBtn.type = "button";
      openBtn.className = "btn plain small";
      openBtn.textContent = "Open";
      openBtn.dataset.action = "open";
      openBtn.onclick = () => openProject(name);
      const rm = document.createElement("button");
      rm.type = "button";
      rm.className = "btn plain small";
      rm.textContent = "Remove";
      rm.dataset.action = "remove";
      rm.onclick = () => removeProject(name);
      li.append(label, openBtn, rm);
      list.append(li);
    }
  }

  // switchSpan runs a project switch (open, create, example, import,
  // remove): while it is in flight every write and workspace key is busy and
  // the command bar refuses, so nothing typed meanwhile lands on the project
  // it opens (the worker refuses a request for the old one too).
  async function switchSpan(fn) {
    page.switching++;
    session.chromeAll();
    try {
      return await fn();
    } finally {
      page.switching--;
      session.renderAll();
    }
  }

  function openProject(name) {
    return switchSpan(() => openProjectNow(name));
  }

  async function openProjectNow(name) {
    const res = await bridge.send("open", { project: name });
    if (!res.ok) {
      notice(res.error);
      return;
    }
    ctx.showStatus(res);
    await loadProjects();
    await ctx.refreshCounts();
  }

  async function removeProject(name) {
    if (!confirm("Remove " + name + " and every file in it from this browser? This cannot be undone.")) return;
    await switchSpan(() => removeProjectNow(name));
  }

  async function removeProjectNow(name) {
    const res = await bridge.send("remove", { project: name });
    if (!res.ok) {
      notice(res.error);
      return;
    }
    ctx.showStatus(res);
    if (store.get("project", "") === name) store.set("project", "");
    await loadProjects();
    await ctx.refreshCounts();
  }

  // switching: Import and New from example open another project; a write
  // or reload in flight would land on the old one, so they wait for idle.
  function switching() {
    if (page.switching > 0) return "Busy: another project is opening; try again when it has";
    if (!session.busy()) return "";
    return "Busy: a write is in flight; try again when it lands";
  }

  async function createProject(name, template = "") {
    const why = switching();
    if (why) {
      notice(why);
      return why;
    }
    return switchSpan(() => createProjectNow(name, template));
  }

  async function createProjectNow(name, template) {
    const res = await bridge.send("create", { project: name });
    if (!res.ok) {
      notice(res.error);
      return res.error;
    }
    ctx.showStatus(res);
    $("projects").close();
    await ctx.run("init " + quote(name) + (template ? " --template " + quote(template) : ""));
    await loadProjects(); // after init: the picker lists finished projects only
    return "";
  }

  // The examples: init's templates, each with a name to give it.
  const EXAMPLE_NAMES = new Map([["commerce", "checkout"], ["booking", "booking"], ["crud", "catalog"], ["event-sourced", "accounts"]]);
  function renderExamples() {
    const ul = $("example-list");
    ul.replaceChildren();
    for (const t of page.templates) {
      const li = document.createElement("li");
      li.dataset.template = t.name;
      const label = document.createElement("label");
      label.className = "grow";
      label.htmlFor = "example-" + t.name;
      const strong = document.createElement("strong");
      strong.textContent = t.title || t.name;
      const sum = document.createElement("span");
      sum.className = "dim";
      sum.textContent = " · " + (t.summary || "");
      label.append(strong, sum);
      const input = document.createElement("input");
      input.type = "text";
      input.id = "example-" + t.name;
      input.className = "example-name";
      input.spellcheck = false;
      input.autocomplete = "off";
      input.value = EXAMPLE_NAMES.get(t.name) || t.name;
      input.setAttribute("aria-label", "Project name for " + (t.title || t.name));
      input.setAttribute("aria-describedby", "example-error");
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "btn small";
      btn.textContent = "Create";
      btn.dataset.action = "example";
      btn.setAttribute("aria-label", "Create " + (t.title || t.name) + " as the name given");
      btn.onclick = async () => {
        const name = input.value.trim();
        $("example-error").textContent = "";
        if (page.projects.includes(name)) {
          $("example-error").textContent = "Project " + name + " exists already: choose another name.";
          input.focus();
          return;
        }
        const err = await createProject(name, t.name);
        if (err) $("example-error").textContent = err;
      };
      li.append(label, input, btn);
      ul.append(li);
    }
  }

  $("project-button").addEventListener("click", async () => {
    await loadProjects();
    $("projects").showModal();
  });
  $("projects-close").addEventListener("click", () => $("projects").close());
  $("create-form").addEventListener("submit", (ev) => {
    ev.preventDefault();
    createProject($("project-name").value.trim());
    $("project-name").value = "";
  });

  return { loadProjects, openProject, switching, createProject, renderExamples };
}
