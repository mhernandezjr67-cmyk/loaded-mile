// The phone's storage. One commit is written completely or not at all, and it
// is on disk before commit returns, so a dead battery cannot lose a press.
export async function open() {
  const want = (r) => new Promise((ok, no) => { r.onsuccess = () => ok(r.result); r.onerror = () => no(r.error); });
  const r = indexedDB.open("loaded-mile-crew", 1);
  r.onupgradeneeded = () => ["meta", "queue", "photos", "trail"].forEach((s) => r.result.createObjectStore(s));
  const db = await want(r);
  db.onversionchange = () => db.close();
  return {
    async load() {
      const t = db.transaction(["meta", "queue", "photos", "trail"]), get = (s, how) => want(t.objectStore(s)[how]());
      const [keys, values, queue, photos, trail] = await Promise.all([get("meta", "getAllKeys"), get("meta", "getAll"), get("queue", "getAll"), get("photos", "getAll"), get("trail", "getAll")]);
      return { meta: Object.fromEntries(keys.map((k, i) => [k, values[i]])), queue, photos, trail };
    },
    commit(changes) {
      return new Promise((ok, no) => {
        if (!changes.length) return ok();
        const t = db.transaction([...new Set(changes.map((c) => c.t))], "readwrite", { durability: "strict" });
        t.oncomplete = () => ok();
        t.onabort = () => no(t.error || new Error("The phone could not save. Its storage may be full."));
        for (const { t: s, k, v } of changes) if (v === undefined) t.objectStore(s).delete(k); else t.objectStore(s).put(v, k);
      });
    },
  };
}
