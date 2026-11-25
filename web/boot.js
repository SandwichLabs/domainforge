// Before first paint (a blocking classic script in <head>: the CSP allows
// no inline script): the layout and the theme from the viewer's stored
// choices, so a Simplified or dark page never flashes Advanced or light.
// dfLayout.mode is the one rule shell.js applies after (docs/playground.md,
// Simplified layout).
(() => {
  const WIDE = 1024; // from here the toggle is offered
  const DESK = 1200; // from here Advanced is the default
  const SPLIT = 744; // from here Simplified lists sit beside the detail (else a drill-down)
  const read = (key) => {
    try {
      const v = localStorage.getItem("domainforge." + key);
      return v === null ? null : JSON.parse(v);
    } catch {
      return null;
    }
  };
  // mode is the layout for a width and a choice: Simplified only below
  // WIDE; else the choice, else the width's default.
  const mode = (width, choice) => {
    if (width < WIDE) return "simple";
    if (choice === "simple" || choice === "advanced") return choice;
    return width < DESK ? "simple" : "advanced";
  };
  // width is what the two breakpoints say of the viewport: 0, WIDE or DESK.
  const width = () => (matchMedia("(min-width: " + WIDE + "px)").matches ? (matchMedia("(min-width: " + DESK + "px)").matches ? DESK : WIDE) : 0);
  // pane is Simplified's lists and detail: drill (a phone: one screen at a
  // time) below SPLIT, split (a list beside the detail) from it.
  const pane = () => (matchMedia("(min-width: " + SPLIT + "px)").matches ? "split" : "drill");
  window.dfLayout = { WIDE, DESK, SPLIT, mode, width, read, pane };
  const root = document.documentElement;
  const w = width();
  root.dataset.layout = mode(w, read("layout"));
  root.dataset.nav = w >= WIDE ? "rail" : "bar";
  root.dataset.pane = pane();
  const t = read("theme");
  if (t === "light" || t === "dark") root.dataset.theme = t;
})();

// The files token (docs/playground.md, The token): domainforge serve
// --project prints the page's URL with #t=<token> (a fragment is never
// sent in a request or a Referer). It moves to sessionStorage (this tab
// only; a reload keeps it) and leaves the address bar before anything
// else runs; app.js posts it to the worker. sessionStorage may throw (a
// private window, blocked storage): then this load keeps it in memory.
(() => {
  const KEY = "domainforge.files.token";
  let token = "";
  const m = /(?:^#|&)t=([A-Za-z0-9_-]{16,128})(?:&|$)/.exec(location.hash);
  if (m) {
    token = m[1];
    try { sessionStorage.setItem(KEY, token); } catch { /* this load only */ }
    try {
      const rest = location.hash.slice(1).split("&").filter((p) => !p.startsWith("t=")).join("&");
      history.replaceState(history.state, "", location.pathname + location.search + (rest ? "#" + rest : ""));
    } catch { /* the address bar keeps it */ }
  } else {
    try { token = sessionStorage.getItem(KEY) || ""; } catch { token = ""; }
  }
  window.dfFiles = Object.freeze({ token, base: location.origin + "/api/files" });
})();
