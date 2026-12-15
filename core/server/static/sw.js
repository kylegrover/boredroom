// Caches the page's static files so it opens quickly. Pages and answers
// always go to the server: a learning session needs the ledger.
// Static URLs carry a content hash (?v=), so a cached file is never stale;
// the version here only needs to change when this worker's logic does.
const CACHE = "static-v2";
self.addEventListener("install", (e) => {
  e.waitUntil(caches.open(CACHE).then((c) => c.addAll(["/static/app.css", "/static/app.js", "/static/htmx.min.js"])));
  self.skipWaiting();
});
self.addEventListener("activate", (e) => {
  e.waitUntil(caches.keys().then((ks) => Promise.all(ks.filter((k) => k !== CACHE).map((k) => caches.delete(k)))));
  self.clients.claim();
});
self.addEventListener("fetch", (e) => {
  const url = new URL(e.request.url);
  if (e.request.method !== "GET" || url.origin !== location.origin) return;
  if (url.pathname.startsWith("/static/") || url.pathname.startsWith("/packs/")) {
    e.respondWith(caches.open(CACHE).then(async (c) => {
      const hit = await c.match(e.request);
      if (hit) return hit;
      const res = await fetch(e.request);
      if (res.ok) {
        // Drop older copies of the same file so the cache doesn't grow per deploy.
        for (const old of await c.keys()) if (new URL(old.url).pathname === url.pathname) await c.delete(old);
        c.put(e.request, res.clone());
      }
      return res;
    }));
  }
});
