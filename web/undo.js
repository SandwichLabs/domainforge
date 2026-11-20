// Undo and redo for the Domain workspace, as the TUI does it
// (internal/tui/undo.go): every successful non-dry-run edit reports each
// file it changed, before and after (core.FileChange's in-process old and
// new bytes, base64 in the run's inproc). Undo puts the "before" bytes
// back with project restore, which refuses (model.conflict, nothing
// written) unless every file still holds the "after" bytes; redo puts the
// "after" bytes back the same way.

const MAX_UNDO = 100;

// b64bytes decodes base64 to bytes (null: absent).
export function b64bytes(b64) {
  if (typeof b64 !== "string") return null; // absent
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

export async function sha256(buf) {
  if (buf === null) return "";
  const d = new Uint8Array(await crypto.subtle.digest("SHA-256", buf));
  return [...d].map((x) => x.toString(16).padStart(2, "0")).join("");
}

// ignoreBOM keeps a byte order mark in the text, so restoring the text
// puts back the exact bytes (the default decoder strips it).
const strict = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true });

// side is one version of a file: its text (null: absent) and hash.
async function side(b64) {
  const b = b64bytes(b64);
  if (b === null) return { text: null, sha: "" };
  return { text: strict.decode(b), sha: await sha256(b) };
}

// entryOf records a write's files (core.FileChange as inproc JSON); null
// when it changed none. It throws when a file is not UTF-8: restore takes
// the content as text, so such a write cannot be undone.
export async function entryOf(label, files) {
  const e = { label, files: [] };
  for (const f of files || []) {
    switch (f.op) {
      case "create":
        e.files.push({ path: f.path, before: { text: null, sha: "" }, after: await side(f.new) });
        break;
      case "delete":
        e.files.push({ path: f.path, before: await side(f.old), after: { text: null, sha: "" } });
        break;
      case "move":
        e.files.push({ path: f.from, before: await side(f.old), after: { text: null, sha: "" } });
        e.files.push({ path: f.path, before: { text: null, sha: "" }, after: await side(f.new) });
        break;
      default:
        e.files.push({ path: f.path, before: await side(f.old), after: await side(f.new) });
    }
  }
  return e.files.length ? e : null;
}

// restoreDoc is the project restore document that undoes (or redoes) e.
export function restoreDoc(e, redo) {
  return JSON.stringify({
    files: e.files.map((f) => {
      const now = redo ? f.before : f.after;
      const want = redo ? f.after : f.before;
      return { path: f.path, sha256: now.sha, content: want.text };
    }),
  });
}

// line is how undo and redo are shown: the restore's document is not a
// command line.
export function line(e, verb) {
  const n = e.files.length;
  return "(" + verb + ": restore " + n + " file" + (n === 1 ? "" : "s") + ": " + e.files.map((f) => f.path).join(", ") + ")";
}

// Stack is the session's undo and redo, with what each stacked file holds
// now as far as this tab knows (known: path -> sha256, "" for absent).
export class Stack {
  constructor() {
    this.undo = [];
    this.redo = [];
    this.known = new Map();
  }

  clear() {
    this.undo = [];
    this.redo = [];
    this.known.clear();
  }

  push(e) {
    this.undo.push(e);
    if (this.undo.length > MAX_UNDO) this.undo.splice(0, this.undo.length - MAX_UNDO);
    this.redo = [];
    for (const f of e.files) this.known.set(f.path, f.after.sha);
  }

  // moved records an undo (or redo) that succeeded.
  moved(redo) {
    const from = redo ? this.redo : this.undo;
    const to = redo ? this.undo : this.redo;
    const e = from.pop();
    if (!e) return;
    to.push(e);
    for (const f of e.files) this.known.set(f.path, (redo ? f.after : f.before).sha);
  }

  // stale reports a stacked file whose bytes (hashes: path -> sha256,
  // absent paths missing) are not what this tab last left there.
  stale(hashes) {
    for (const [path, sha] of this.known) {
      if ((hashes.get(path) ?? "") !== sha) return path;
    }
    return "";
  }

  get empty() {
    return this.undo.length === 0 && this.redo.length === 0;
  }
}
