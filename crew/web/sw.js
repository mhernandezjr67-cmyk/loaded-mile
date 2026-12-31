// Keeps one complete copy of the app on the phone so it opens with no
// internet. The server fills in the version and file list for each build.
const VERSION = "crew-__VERSION__";
const FILES = __FILES__;

self.addEventListener("install", (e) => {
  e.waitUntil((async () => {
    const c = await caches.open(VERSION);
    await Promise.all(FILES.map(async (f) => {
      const r = await fetch(new Request(f, { cache: "reload" }));
      if (!r.ok) throw new Error(`${f}: ${r.status}`);
      await c.put(f, r);
    }));
  })());
});

self.addEventListener("activate", (e) => {
  e.waitUntil((async () => {
    // The PDFs that go with the protocols stay when the app gets a new version.
    for (const k of await caches.keys()) if (k !== VERSION && k !== "crew-book") await caches.delete(k);
    await self.clients.claim();
  })());
});

self.addEventListener("message", (e) => {
  if (e.data === "use-new-version") self.skipWaiting();
});

self.addEventListener("fetch", (e) => {
  const u = new URL(e.request.url);
  if (e.request.method !== "GET" || u.origin !== location.origin || u.pathname.startsWith("/api/")) return;
  e.respondWith((async () => {
    const c = await caches.open(VERSION);
    const hit = await c.match(u.pathname === "/" ? "/index.html" : u.pathname);
    return hit || fetch(e.request);
  })());
});
