// Keeps the crews' page on the phone, so that it opens without a signal.
const NAME = "deployments-log-1";
self.addEventListener("install", (e) => {
  e.waitUntil(caches.open(NAME).then((c) => c.add(new Request("log", { cache: "reload" }))));
  self.skipWaiting();
});
self.addEventListener("activate", (e) => {
  e.waitUntil((async () => {
    for (const k of await caches.keys()) if (k.startsWith("deployments-log-") && k !== NAME) await caches.delete(k);
    await self.clients.claim();
  })());
});
self.addEventListener("fetch", (e) => {
  const u = new URL(e.request.url);
  if (e.request.method !== "GET" || !u.pathname.endsWith("/log") || e.request.mode !== "navigate") return;
  e.respondWith((async () => {
    const c = await caches.open(NAME);
    try {
      const r = await fetch(e.request);
      // Only the page itself is kept, never a sign-in page that came in its place.
      if (r.ok && !r.redirected) await c.put("log", r.clone());
      return r;
    } catch {
      return (await c.match("log")) || Response.error();
    }
  })());
});
