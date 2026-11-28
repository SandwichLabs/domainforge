// The layout the page is in (docs/playground.md, Simplified layout), read
// off <html>'s attributes that boot.js sets before first paint and shell.js
// keeps current. A leaf: it imports nothing, so every module may import it.
//
// The host contract of a Simplified view (docs/playground.md, Simplified
// layout: The host contract). A view (domain-simple.js, schema-simple.js,
// generate-simple.js, flows-simple.js, rules-simple.js, projects-simple.js,
// log-simple.js) is made once by its workspace (xSimpleOf(host);
// projectsSimple(o) and createLogCards(ctx) for Projects and the Log) and
// draws only while simple(); what it keeps current in either layout is
// attributes the CSS keys on (Rules' data-show, Schema's data-detail) and
// Domain's S.stab.
//   - host is the one object the workspace hands it: the view reaches its
//     workspace through nothing else (it never imports the workspace's
//     module, domain.js, schema.js and so on; pure drawing helpers, such
//     as domain-fields.js's cardOf, it imports). needs() checks at creation
//     that every name the view uses is there, so a rename fails the page's
//     start, not a tap.
//   - host names what the view uses, from: the session (P), page, the
//     workspace's state (D's S, W, SC, G), toast(text) (the frame's),
//     render() (the workspace's: the view draws inside it), its verbs and
//     its reads.
//   - An Advanced verb runs through the host's function for it (verb(id)
//     in Flows and Rules, the named verb in Domain, Schema and Generate),
//     which applies that verb's own gate; never through the key map, whose
//     meaning follows the tab and the focus.
//   - A write the view makes itself (Domain's field sheet, Schema's Map N,
//     Generate's target toggle) is gated with workspace.js's gated or
//     refused (P.blocked()), goes through the session's write (Domain's
//     edit); one aimed at an element without a stable identity passes
//     the session write's shown (the stamp it was drawn from), which
//     reloads on a page.changed_since_shown refusal.
//   - A host whose functions are assigned after the view is made (Domain's
//     D) is passed through workspace.js's via(D): calls bind late, and
//     viaCheck checks every name taken once D is assembled.

// simple: the Simplified layout is on.
export const simple = () => document.documentElement.dataset.layout === "simple";

// drill: Simplified on a phone (data-pane drill, below 744 px): one screen
// at a time, the list or the detail.
export const drill = () => simple() && document.documentElement.dataset.pane !== "split";

// hostOf is an Advanced part module's host (flows-edit.js's editsOf and
// the like): a name the part takes that the host lacks throws, naming the
// part, so the destructuring at its start fails at start (a rename),
// never as undefined at the first tap. An optional member is asked with
// in.
export function hostOf(view, host) {
  return new Proxy(host, {
    get(t, n, r) {
      if (typeof n === "string" && !(n in t)) throw new Error(view + ": the host has no " + n);
      return Reflect.get(t, n, r);
    },
  });
}

// needs returns host after checking it has every name the view uses (a
// value, a getter or a function): a missing one throws, naming the view.
export function needs(view, host, names) {
  const missing = names.filter((n) => !host || !(n in host));
  if (missing.length) throw new Error(view + ": the host has no " + missing.join(", "));
  return host;
}
