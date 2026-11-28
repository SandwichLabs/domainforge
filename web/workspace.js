// The frame Domain, Schema and Generate share (docs/playground.md, The
// workspace frame): the toast, the toolbar rebuilt from the actions with
// its focus hand-off, the busy indicator, the tab button pool, the key
// rule (auto-repeat, the write gate, a workspace's own "wait for the
// results"), the busy rule's ignore and click guard, help, the palette
// and the idle hook. Each workspace keeps only what differs, through the
// hooks below.
//
// An action is one record for the toolbar and the palette:
//   {id, key, title(), cli(), write, toolbar, enabled(), run}
// cli is the CLI form for what it acts on now ("" when it has none);
// toolbar is true, false or a function (shown on the toolbar now); enabled
// returns why it is off ("" when on); write marks the actions the write
// gate refuses (blocked()). Every action is in the palette.
import { h, put, fill, oneLine, $ } from "./dom.js";
import { panel } from "./forms.js";
import { IGNORED, cliOf, cmd } from "./session.js";
import { line as undoLine } from "./undo.js";
import { openPalette as palette, BAR_KEY } from "./palette.js";
import { simple } from "./layout.js";

// via makes late-bound calls into a host whose functions are assigned
// after the parts that call them are made (Domain's modules share one
// host): const { render } = via(D) calls D.render() when it runs. Each
// name taken is recorded, so the list is written once (the destructuring)
// and viaCheck, once the host is assembled, fails at start on a name the
// host has no function for (a rename), never at the first tap.
const VIA = new WeakMap(); // host -> the names its parts call late
export function via(host) {
  let names = VIA.get(host);
  if (!names) VIA.set(host, (names = new Set()));
  return new Proxy({}, {
    get(_, n) {
      if (typeof n !== "string") return undefined;
      names.add(n);
      return (...a) => host[n](...a);
    },
  });
}

// viaCheck throws when a name a part took through via(host) is not one of
// host's functions (view names the host in the message).
export function viaCheck(view, host) {
  const missing = [...(VIA.get(host) || [])].filter((n) => typeof host[n] !== "function");
  if (missing.length) throw new Error(view + ": the host has no function " + missing.join(", "));
  return host;
}

// refused is the write gate where a write starts (docs/playground.md, The
// shared session: one write path): when the session would not take a
// write now (G.blocked(): read-only, busy, the project loads; G is the
// session, or Domain's host D) it says why through say, the workspace's
// toast, and is true, and the caller returns with nothing sent. It sits
// where the write's own checks put it (after a target that is gone, say).
export function refused(G, say) {
  const why = G.blocked();
  if (why) say(why);
  return !!why;
}

// gated is an opener behind the write gate: fn() when the session would
// take a write, else say(why) (refused). Arguments are not passed on.
export const gated = (G, say, fn) => () => {
  const why = G.blocked();
  return why ? say(why) : fn();
};

// act fills an action's defaults: no CLI form, not on the toolbar, always
// enabled, not a write.
export function act(a) {
  return { cli: () => "", toolbar: false, enabled: null, write: false, ...a };
}

const onToolbar = (a) => (typeof a.toolbar === "function" ? !!a.toolbar() : !!a.toolbar);

// undoActions are undo and redo on the session's one stack: the toolbar's
// buttons in every workspace.
export function undoActions(P) {
  const stack = P.stack;
  return [
    act({ id: "undo", key: "u", write: true, toolbar: true, title: () => "Undo", cli: () => (stack.undo.length ? undoLine(stack.undo.at(-1), "undo") : "nothing to undo"), enabled: () => (stack.undo.length ? "" : "Nothing to undo"), run: () => P.undoRedo(false) }),
    act({ id: "redo", key: "U", write: true, toolbar: true, title: () => "Redo", cli: () => (stack.redo.length ? undoLine(stack.redo.at(-1), "redo") : "nothing to redo"), enabled: () => (stack.redo.length ? "" : "Nothing to redo"), run: () => P.undoRedo(true) }),
  ];
}

// navActions are the palette's commands every workspace has: the problems
// list (!, from every workspace), help, the other workspaces and the bar.
// domain, projects, flows, rules: list "Domain workspace", "Projects
// workspace", "Flows workspace", "Rules workspace" (not in their own
// palettes).
export function navActions(ctx, { help, domain = true, projects = true, flows = true, rules = true }) {
  return [
    act({ id: "problems", key: "!", title: () => "Problems", cli: () => cliOf(cmd(["validate"], [])), run: () => ctx.openProblems() }),
    act({ id: "help", key: "?", title: () => "Help: keys", run: help }),
    projects ? act({ id: "projects", key: "g p", title: () => "Projects workspace", run: () => ctx.switchTo("projects") }) : null,
    domain ? act({ id: "domain", key: "g d", title: () => "Domain workspace", run: () => ctx.switchTo("domain") }) : null,
    flows ? act({ id: "flows", key: "g f", title: () => "Flows workspace", run: () => ctx.switchTo("flows") }) : null,
    rules ? act({ id: "rules", key: "g r", title: () => "Rules workspace", run: () => ctx.switchTo("rules") }) : null,
    act({ id: "command", key: "g l", title: () => "Log workspace (command output)", run: () => ctx.switchTo("command") }),
    act({ id: "bar", key: BAR_KEY, title: () => "Focus the command bar", run: () => ctx.focusBar() }),
  ].filter(Boolean);
}

// createFrame is one workspace's frame. P: the session. o:
//   el: the workspace's element; state: its state ({toast}); say;
//   ids: {toast, busy, toolbar, button (toolbar button id prefix), tab
//     (tab button id prefix), body (the tab panel the tabs control)};
//   visible(): chrome draws only then (Domain draws while hidden too);
//   actions(): the action records; action(key, target): what a key does
//     ({write, run}, null: not the workspace's key);
//   handled(el): a click the workspace acts on (the busy rule's guard);
//   help: {title, rows()}; entries(why): the palette's entries after the
//     commands;
//   focusButton(b), focusFallback(): where the focus goes when the toolbar
//     is rebuilt under it (the successor button, or the workspace's own
//     place when it is disabled now);
//   afterRun(): after a toolbar button ran (Domain: the focus to the
//     element's row when it fell to the page);
//   decorate(why): the rest of the chrome (panels' "on", data-write);
//   before(ev): a key's preparation (Schema: the focused box's row);
//   wait(ev, a): why the key must wait for results ("" when it need not),
//     checked before the write gate with waitFirst, else after it.
// simpleToast: in the Simplified layout a workspace's toast may sit in a
// pane not on screen (a phone's list screen, Schema's type sheet): the
// text also shows in #s-toast, under the header, for a few seconds.
// The box remembers whose text it shows: one workspace's empty toast (its
// busy count clearing) never clears another's message.
let sToastTimer = 0;
function simpleToast(text, el, owner) {
  const box = document.getElementById("s-toast");
  if (!box) return;
  const show = !!text && simple() && !(el && el.offsetParent);
  if (!show && box.dataset.owner !== owner) return;
  clearTimeout(sToastTimer);
  box.textContent = show ? text : "";
  box.dataset.owner = show ? owner : "";
  box.hidden = !show;
  if (show) sToastTimer = setTimeout(() => { box.hidden = true; }, 6000);
}

export function createFrame(P, o) {
  const st = o.state;

  // toast escapes what it shows as rows do (oneLine): its text interpolates
  // model and database strings.
  function toast(text) {
    text = oneLine(text, 600);
    st.toast = text;
    const el = $(o.ids.toast);
    if (el) el.textContent = text;
    simpleToast(text, el, o.ids.toast);
    o.say(text);
    return null;
  }

  // chrome updates what depends on busy and lock: the toolbar, the busy
  // indicator and the toast. The buttons are rebuilt: focus on one goes to
  // its successor, or (it is disabled now: a write started) where the
  // workspace says.
  function chrome() {
    if (o.visible && !o.visible()) return;
    const why = P.blocked();
    const bar = $(o.ids.toolbar);
    if (!bar) return;
    const a0 = document.activeElement;
    const had = a0 && bar.contains(a0) ? a0.id : "";
    fill(bar);
    for (const a of o.actions().filter(onToolbar)) {
      const b = h("button", { type: "button", id: o.ids.button + a.id, class: "btn small", "data-action": a.id, title: a.cli() || a.title() }, a.title(), " ", h("span", { class: "key" }, a.key));
      const off = (a.write && why) || (a.enabled && a.enabled());
      if (off) {
        b.disabled = true;
        b.title = typeof off === "string" ? off : why;
      }
      b.onclick = () => {
        a.run();
        if (o.afterRun) o.afterRun();
      };
      put(bar, b);
    }
    if (had && document.activeElement !== $(had)) {
      const b = $(had);
      if (b && !b.disabled) o.focusButton(b);
      else o.focusFallback();
    }
    if (o.decorate) o.decorate(why);
    $(o.ids.busy).hidden = !(P.S.writing || P.S.hold > 0 || P.S.chain > 0);
    $(o.ids.toast).textContent = st.toast;
  }

  // The view tabs are a pool of buttons reused by index: a dialog opened
  // from a tab gives the focus back to it.
  const tabBtns = [];
  function tabButton(i) {
    if (!tabBtns[i]) tabBtns[i] = h("button", { type: "button", role: "tab", id: o.ids.tab + i, "aria-controls": o.ids.body });
    return tabBtns[i];
  }

  // key handles a key in the workspace; true when it acted. A held key
  // repeats: a write (or undo) runs once per press, never per auto-repeat.
  function key(ev) {
    const a = o.action(ev.key, ev.target);
    if (!a) return false;
    if (o.before) o.before(ev);
    if (a.write && ev.repeat) return true;
    const wait = o.wait ? o.wait(ev, a) : "";
    if (wait && o.waitFirst) {
      toast(wait);
      return true;
    }
    if (a.write && refused(P, toast)) return true;
    if (wait) {
      toast(wait);
      return true;
    }
    a.run();
    return true;
  }

  // The busy rule (docs/playground.md, Domain, Busy and targets): while the
  // session is busy every key and click the workspace would handle,
  // navigation included, is ignored, not queued. ignore is asked by app.js
  // for every key outside fields and dialogs (the session's ignoreKey): the
  // workspace's keys, a g prefix and its argument; the guard does the same
  // for its clicks.
  const ignore = (ev, gArg) => P.ignoreKey(ev, gArg, (e) => !!o.action(e.key, e.target));
  P.guard(o.el, o.handled);

  function openHelp() {
    panel("Keys: " + o.help.title, (dlg) => {
      put(dlg, h("dl", { class: "help" }, o.help.rows().map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)])));
    }, "help-dialog");
  }

  // openPalette is the shared palette (palette.js) over the workspace's
  // commands, then its entries (elements, results, outputs, quick fixes).
  function openPalette() {
    const why = P.blocked();
    const out = [];
    for (const a of o.actions()) {
      const off = (a.write && why) || (a.enabled && a.enabled());
      out.push({ group: "Commands", text: a.title(), key: a.key, cli: a.cli(), off, run: a.run });
    }
    if (o.entries) out.push(...o.entries(why));
    palette({ entries: out, why, toast, busy: () => P.busy() && (P.ignoreOne(), true) });
  }

  // idle: the session is idle again; the ignored count's toast clears.
  function idle() {
    if (st.toast.startsWith(IGNORED)) toast("");
  }

  // verb runs the action record id (a Simplified card's or button's verb:
  // never the key map, whose meaning follows the tab and the focus) under
  // its own gate: a write the session would not take now is refused,
  // saying why (refused), and the record's run keeps its own wait (a run
  // or a simulation in flight). An id no action has is refused, saying
  // so: nothing runs.
  function verb(id) {
    const a = o.actions().find((x) => x.id === id);
    if (!a) return toast("No such action here: " + id);
    if (a.write && refused(P, toast)) return null;
    return a.run();
  }

  return { toast, chrome, tabButton, key, ignore, openHelp, openPalette, idle, verb };
}
