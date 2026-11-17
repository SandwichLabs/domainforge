// domainforge-data serves the schema database bucket under /data/.
//
//   /data/v1/manifest.json           short-lived, read from R2 every time at the edge
//   /data/v1/schemaorg-*-<sha>.db.zst  named by hash, so cached forever
//
// tools/dbbuild names every download after its own SHA-256, which is what
// makes the immutable caching safe: a rebuild publishes a new name.

const PREFIX = "/data/";
const IMMUTABLE = "public, max-age=31536000, immutable";
const MANIFEST = "public, max-age=60";
// Only names dbbuild gives by hash are immutable; any other .zst is not.
const HASHED = /-[0-9a-f]{12}\.db\.zst$/;

export default {
  async fetch(request, env, ctx) {
    if (request.method !== "GET" && request.method !== "HEAD") {
      return new Response("method not allowed", { status: 405, headers: { allow: "GET, HEAD" } });
    }
    const url = new URL(request.url);
    if (!url.pathname.startsWith(PREFIX)) {
      return new Response("not found", { status: 404 });
    }
    let key;
    try {
      key = decodeURIComponent(url.pathname.slice(PREFIX.length));
    } catch {
      return new Response("not found", { status: 404, headers: { "cache-control": "no-store" } });
    }
    if (key === "" || key.includes("..")) {
      return new Response("not found", { status: 404 });
    }

    // Only content-addressed files go in the edge cache; the manifest must
    // show a new release within a minute without a purge.
    const immutable = HASHED.test(key);
    const cache = caches.default;
    // Keyed on the path alone, so a query string cannot bypass the cache.
    const cacheKey = new Request(url.origin + url.pathname, { method: "GET" });
    if (immutable) {
      const hit = await cache.match(cacheKey);
      if (hit) {
        return request.method === "HEAD" ? new Response(null, hit) : hit;
      }
    }

    const object = request.method === "HEAD" ? await env.BUCKET.head(key) : await env.BUCKET.get(key);
    if (object === null) {
      return new Response("not found", { status: 404, headers: { "cache-control": "no-store" } });
    }
    const headers = new Headers();
    object.writeHttpMetadata(headers);
    headers.set("etag", object.httpEtag);
    headers.set("content-length", String(object.size));
    headers.set("cache-control", immutable ? IMMUTABLE : MANIFEST);
    if (!headers.has("content-type")) {
      headers.set("content-type", key.endsWith(".json") ? "application/json" : "application/zstd");
    }

    if (request.method === "HEAD") {
      return new Response(null, { headers });
    }
    const response = new Response(object.body, { headers });
    if (immutable) {
      ctx.waitUntil(cache.put(cacheKey, response.clone()));
    }
    return response;
  },
};
