// The page's side of the worker protocol (docs/contract.md, "Playground
// worker protocol"): every request carries an id and gets one reply with
// that id; the worker answers in order, one at a time. Messages without an
// id are status pushes (the engine loaded, the lock changed hands).
export class Bridge {
  constructor(url) {
    this.worker = new Worker(url);
    this.next = 0;
    this.pending = new Map();
    this.onstatus = () => {};
    this.worker.onmessage = (e) => {
      const msg = e.data;
      if (msg.id === undefined) {
        if (msg.fatal) this.fail(msg.error);
        this.onstatus(msg);
        return;
      }
      const resolve = this.pending.get(msg.id);
      this.pending.delete(msg.id);
      if (resolve) resolve(msg);
    };
    this.worker.onerror = (e) => {
      const error = e.message || "the worker failed";
      this.fail(error);
      this.onstatus({ type: "status", error, fatal: true });
    };
    this.dead = "";
    // preempt, when set, is a long read in flight that any later run
    // stops (gen check: a read, so the latest read wins): {id, stop(argv)}.
    this.preempt = null;
  }

  // fail answers every request in flight, and every later one, with the
  // error: the engine is gone, and nothing will reply.
  fail(error) {
    this.dead = error || "the engine stopped";
    for (const [id, resolve] of this.pending) resolve({ id, ok: false, fatal: true, error: this.dead });
    this.pending.clear();
  }

  // send posts {id, type, ...payload} and resolves with the reply.
  send(type, payload = {}) {
    return this.start(type, payload).done;
  }

  // start is send that also gives the request's id (cancel names it).
  start(type, payload = {}) {
    const id = ++this.next;
    if (type === "run" && this.preempt) {
      const p = this.preempt;
      this.preempt = null;
      p.stop(payload.argv || []);
    }
    // Every run and export names the project the page believes is open;
    // the worker refuses a mismatch (project.switched): a request sent
    // before a switch the page had not seen land never acts on another.
    if ((type === "run" || type === "export") && this.expect && !Object.hasOwn(payload, "expect")) payload = { ...payload, expect: this.expect() };
    if (this.dead) return { id, done: Promise.resolve({ id, ok: false, fatal: true, error: this.dead }) };
    const done = new Promise((resolve) => {
      this.pending.set(id, resolve);
      this.worker.postMessage({ id, type, ...payload });
    });
    return { id, done };
  }
}
