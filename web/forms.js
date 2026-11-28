// Forms and confirms for the workspaces: native modal <dialog>s (the rest
// of the page is inert while one is open), every control labelled, Tab
// kept inside, Escape cancels, and a failed submit keeps the form open with
// the envelope's problems inline. One dialog element per open: a result
// may only touch the form it started from (form.open says it still is).
import { h, clean } from "./dom.js";

let seq = 0;

// trap keeps Tab and shift+Tab inside the dialog.
function trap(dlg) {
  dlg.addEventListener("keydown", (ev) => {
    if (ev.key !== "Tab") return;
    const els = [...dlg.querySelectorAll("button, input, select, textarea, [tabindex]:not([tabindex='-1'])")]
      .filter((e) => !e.disabled && !e.hidden && e.offsetParent !== null);
    if (els.length === 0) return;
    const first = els[0];
    const last = els[els.length - 1];
    if (ev.shiftKey && document.activeElement === first) {
      last.focus();
      ev.preventDefault();
    } else if (!ev.shiftKey && document.activeElement === last) {
      first.focus();
      ev.preventDefault();
    }
  });
}

function shell(title, cls = "") {
  const id = "dlg-" + ++seq;
  const dlg = h("dialog", { class: "form " + cls, "aria-labelledby": id + "-t" });
  const head = h("div", { class: "panel-head" }, h("span", { class: "grow", id: id + "-t" }, title));
  dlg.append(head);
  document.body.append(dlg);
  trap(dlg);
  // Closing returns focus to what had it; when a render replaced that
  // element meanwhile (a toolbar button), to its successor by id. close()
  // does it at once: the close event comes later, and a key typed before
  // it would land in the closed dialog's field.
  const before = document.activeElement;
  // Only while the focus is lost (on the body, or still in the closed
  // dialog): a caller that already moved it (onDone) keeps it.
  const refocus = () => {
    const a = document.activeElement;
    if (a && a !== document.body && !dlg.contains(a)) return;
    if (before && !before.isConnected && before.id) document.getElementById(before.id)?.focus({ preventScroll: true });
  };
  const close = () => {
    if (dlg.open) dlg.close();
    refocus();
  };
  dlg.addEventListener("close", () => {
    dlg.remove();
    refocus();
  });
  return { dlg, id, close };
}

// openForm opens a form. fields: [{name, label, type: text | textarea |
// select | checkbox | custom (widget: picker.js, expr.js), value, options: [[value, label]] | [value], hint,
// suggest: [values] (a datalist), required}]. onSubmit(values, handle)
// resolves true to close, or {problems} / {error} to show them and stay
// open. handle.initial is what the controls held when the form opened,
// after their own normalisation (a text input drops newlines, a textarea
// turns CRLF into LF, a select without the value shows its first option):
// "changed" means different from that, never from the model's raw text.
// onDone runs after a submit closed the form (the caller moves the focus).
export function openForm({ title, fields, submitLabel = "Save", note = "", onSubmit, cls = "", onDone = null }) {
  const { dlg, id, close } = shell(title, cls);
  const form = h("form", { class: "fields", novalidate: true });
  const err = h("div", { class: "error-text", role: "alert", id: id + "-err" });
  const inputs = {};
  const widgets = [];
  if (note) form.append(h("p", { class: "muted note" }, clean(note)));
  fields.forEach((f, i) => {
    const fid = id + "-f" + i;
    let input;
    if (f.type === "textarea") {
      input = h("textarea", { id: fid, rows: 4, spellcheck: "false" });
      input.value = f.value ?? "";
    } else if (f.type === "select") {
      input = h("select", { id: fid });
      for (const o of f.options) {
        const [v, l] = Array.isArray(o) ? o : [o, o];
        const opt = h("option", { value: v }, l);
        if (v === (f.value ?? "")) opt.selected = true;
        input.append(opt);
      }
    } else if (f.type === "custom") {
      // A widget of its own (picker.js, expr.js): f.widget is {input (the
      // labelled control), el (what goes in the row), value(), describedBy?,
      // dispose?()}.
      input = f.widget.input;
      input.id = fid;
      widgets.push(f.widget);
    } else if (f.type === "checkbox") {
      input = h("input", { id: fid, type: "checkbox" });
      input.checked = !!f.value;
    } else {
      input = h("input", { id: fid, type: "text", spellcheck: "false", autocomplete: "off" });
      input.value = f.value ?? "";
      if (f.suggest && f.suggest.length) {
        const list = h("datalist", { id: fid + "-l" }, f.suggest.map((s) => h("option", { value: s })));
        input.setAttribute("list", fid + "-l");
        form.append(list);
      }
    }
    input.name = f.name;
    input.setAttribute("aria-describedby", (f.hint ? fid + "-h " : "") + (f.widget && f.widget.describedBy ? f.widget.describedBy + " " : "") + id + "-err");
    if (f.required) input.setAttribute("aria-required", "true");
    inputs[f.name] = input;
    const label = h("label", { for: fid }, f.label);
    const row = h("div", { class: "field" + (f.type === "checkbox" ? " check" : "") });
    if (f.type === "checkbox") row.append(input, label);
    else if (f.type === "custom") row.append(label, f.widget.el);
    else row.append(label, input);
    if (f.hint) row.append(h("div", { class: "muted hint", id: fid + "-h" }, f.hint));
    form.append(row);
  });
  const cancel = h("button", { type: "button", class: "btn" }, "Cancel");
  const submit = h("button", { type: "submit", class: "btn primary" }, submitLabel);
  form.append(err, h("div", { class: "actions" }, cancel, submit));
  dlg.append(form);

  const handle = {
    el: dlg,
    get open() { return dlg.isConnected && dlg.open; },
    close,
    values() {
      const v = {};
      for (const f of fields) {
        const el = inputs[f.name];
        v[f.name] = f.type === "custom" ? f.widget.value() : el.type === "checkbox" ? el.checked : el.value;
      }
      return v;
    },
    error(text) { err.textContent = text; },
    inputs,
    initial: null,
  };
  handle.initial = handle.values();
  // A widget lets go of what it holds (timers, a check in flight) when the
  // dialog closes, however it closes.
  dlg.addEventListener("close", () => { for (const w of widgets) if (w.dispose) w.dispose(); });
  cancel.onclick = () => handle.close();
  form.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    if (submit.disabled) return;
    err.textContent = "";
    submit.disabled = true;
    dlg.setAttribute("aria-busy", "true");
    try {
      const r = await onSubmit(handle.values(), handle);
      if (!handle.open) return; // closed meanwhile: nothing here to update
      if (r === true) {
        handle.close();
        if (onDone) onDone(); // where the focus goes after a write (the element's row)
      }
      else if (r && r.problems) err.textContent = problemText(r.problems);
      else if (r && r.error) err.textContent = r.error;
    } finally {
      submit.disabled = false;
      dlg.removeAttribute("aria-busy");
    }
  });
  dlg.showModal();
  const first = fields.findIndex((f) => f.focus) >= 0 ? fields.find((f) => f.focus).name : fields[0]?.name;
  if (first && inputs[first]) inputs[first].focus();
  return handle;
}

// payloadRef is the refusal of a payload a form would send whose value
// the command line reads as a reference instead (docs/contract.md,
// Payloads from a file): a leading @ (once the form trims it) is @FILE and
// a bare - is stdin, which a form never gives, so its user would see "x
// does not exist" or "stdin is empty" for what they typed. Refused in the
// form with core's wording (model.bad_payload over MCP); "" when the
// payload is text the command line passes on as it is.
export function payloadRef(text, what = "payload") {
  const t = String(text || "").replace(/^[ \t\r\n\ufeff]+/, "").trimEnd();
  if (t.startsWith("@")) return what + " starts with @: a payload flag reads @FILE; give the payload's JSON or YAML itself";
  if (t === "-") return what + " is -: a payload flag reads - as stdin; give the payload's JSON or YAML itself";
  return "";
}

// problemText is a failed envelope's problems as one inline message: the
// errors, else the first problem.
export function problemText(problems) {
  const errs = (problems || []).filter((p) => p.severity === "error").map((p) => clean(p.message));
  if (errs.length) return errs.join("; ");
  return problems && problems[0] ? clean(problems[0].message) : "it failed";
}

// confirm asks before a destructive action; Cancel is first and focused,
// Escape is Cancel. Resolves true only for the action button.
export function confirm({ title, lines = [], action = "Delete", list = [], after = [] }) {
  return new Promise((resolve) => {
    const { dlg, close } = shell(title, "confirm");
    const body = h("div", { class: "fields" });
    for (const l of lines) body.append(h("p", {}, clean(l)));
    if (list.length) body.append(h("ul", { class: "also" }, list.map((x) => h("li", {}, x))));
    for (const l of after) body.append(h("p", { class: "muted" }, clean(l)));
    const cancel = h("button", { type: "button", class: "btn", "data-action": "cancel" }, "Cancel");
    const ok = h("button", { type: "button", class: "btn danger", "data-action": "confirm" }, action);
    body.append(h("div", { class: "actions" }, cancel, ok));
    dlg.append(body);
    // The action resolves at once, in its click, so the caller's write
    // starts before anything else can run; closing (Escape) is Cancel.
    cancel.onclick = () => close();
    ok.onclick = () => { resolve(true); close(); };
    dlg.addEventListener("close", () => resolve(false));
    dlg.showModal();
    cancel.focus();
  });
}

// panel opens a dialog with arbitrary content (help, problems, palette);
// build(dlg, close) fills it.
export function panel(title, build, cls = "") {
  const { dlg, close } = shell(title, cls);
  const btn = h("button", { type: "button", class: "btn plain small" }, "Close");
  btn.onclick = () => close();
  dlg.querySelector(".panel-head").append(btn);
  build(dlg, close);
  dlg.showModal();
  return dlg;
}

// anyOpen reports whether a modal dialog is open (keys go to it).
export function anyOpen() {
  return !!document.querySelector("dialog[open]");
}
