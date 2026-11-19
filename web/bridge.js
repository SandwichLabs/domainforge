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
        this.onstatus(msg);
        return;
      }
      const resolve = this.pending.get(msg.id);
      this.pending.delete(msg.id);
      if (resolve) resolve(msg);
    };
    this.worker.onerror = (e) => this.onstatus({ type: "status", error: e.message || "the worker failed to start" });
  }

  // send posts {id, type, ...payload} and resolves with the reply.
  send(type, payload = {}) {
    const id = ++this.next;
    return new Promise((resolve) => {
      this.pending.set(id, resolve);
      this.worker.postMessage({ id, type, ...payload });
    });
  }
}
