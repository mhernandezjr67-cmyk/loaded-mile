// Everything the tablet knows is kept here first and sent to the server later.
// "strict" asks the browser to wait until the data is on the disk, so a dead
// battery cannot take back something the screen said was saved.
let db;

export function openStore() {
  return new Promise((ok, no) => {
    const r = indexedDB.open("loaded-mile-charting", 1);
    r.onupgradeneeded = () => {
      const d = r.result;
      d.createObjectStore("meta");
      d.createObjectStore("people", { keyPath: "user_id" });
      d.createObjectStore("trips", { keyPath: "key" });
      d.createObjectStore("records", { keyPath: ["agency_id", "event_id"] }).createIndex("trip", ["agency_id", "trip_id", "seq"]);
      const o = d.createObjectStore("outbox", { keyPath: "n", autoIncrement: true });
      o.createIndex("trip", "key");
      o.createIndex("event", "event.event_id", { unique: true });
      d.createObjectStore("drafts", { keyPath: ["key", "path"] });
    };
    r.onsuccess = () => {
      db = r.result;
      db.onversionchange = () => db.close();
      ok();
    };
    r.onerror = () => no(r.error);
    r.onblocked = () => no(new Error("Close the other copies of this app and open it again."));
  });
}

const want = (r) => new Promise((ok, no) => { r.onsuccess = () => ok(r.result); r.onerror = () => no(r.error); });

// change runs fn in one all-or-nothing step and returns after it is on disk.
export function change(stores, fn) {
  return new Promise((ok, no) => {
    const t = db.transaction(stores, "readwrite", { durability: "strict" });
    let out;
    t.oncomplete = () => ok(out);
    t.onabort = () => no(t.error || new Error("The tablet could not save. Its storage may be full."));
    Promise.resolve(fn(Object.fromEntries(stores.map((s) => [s, t.objectStore(s)])), want)).then((v) => { out = v; }, (e) => { try { t.abort(); } catch { /* already over */ } no(e); });
  });
}

const read = (store, fn) => want(fn(db.transaction(store).objectStore(store)));

export const getMeta = (k) => read("meta", (s) => s.get(k));
export const setMeta = (k, v) => change(["meta"], (s) => { s.meta.put(v, k); });
export const people = () => read("people", (s) => s.getAll());
export const person = (id) => read("people", (s) => s.get(id));
export const savePerson = (p) => change(["people"], (s) => { s.people.put(p); });
export const trips = () => read("trips", (s) => s.getAll());
export const outbox = () => read("outbox", (s) => s.getAll());
export const drafts = (key) => read("drafts", (s) => s.getAll(IDBKeyRange.bound([key], [key, []])));
export const saveDraft = (d) => change(["drafts"], (s) => { s.drafts.put(d); });
export const dropDraft = (key, path) => change(["drafts"], (s) => { s.drafts.delete([key, path]); });
export const tripKey = (agency, trip) => `${agency}|${trip}`;

export const follow = (agency_id, trip_id) => change(["trips"], async (s, want) => {
  const key = tripKey(agency_id, trip_id);
  if (!(await want(s.trips.get(key)))) s.trips.put({ key, agency_id, trip_id, after: 0, added_at: new Date().toISOString() });
});

// addEntry saves one entry and clears the typing it came from in the same step.
export const addEntry = (event, user_name, clear = []) => change(["outbox", "drafts", "trips"], async (s, want) => {
  const key = tripKey(event.agency_id, event.trip_id);
  s.outbox.add({ key, event, user_name, state: "waiting" });
  for (const path of clear) s.drafts.delete([key, path]);
  if (!(await want(s.trips.get(key)))) s.trips.put({ key, agency_id: event.agency_id, trip_id: event.trip_id, after: 0, added_at: new Date().toISOString() });
});

// chartRecords returns the server's entries in order, then the ones still waiting here.
export async function chartRecords(agency_id, trip_id) {
  const t = db.transaction(["records", "outbox"]);
  const [kept, waiting] = await Promise.all([
    want(t.objectStore("records").index("trip").getAll(IDBKeyRange.bound([agency_id, trip_id, 0], [agency_id, trip_id, Infinity]))),
    want(t.objectStore("outbox").index("trip").getAll(tripKey(agency_id, trip_id))),
  ]);
  const have = new Set(kept.map((r) => r.event_id));
  return [...kept, ...waiting.filter((w) => !have.has(w.event.event_id)).map((w) => ({ ...w.event, user_name: w.user_name, waiting: w.state, why: w.reason }))];
}

// receive takes in the server's answer. An entry leaves the waiting list only
// when the server's own stored copy of it has come back.
export const receive = (res) => change(["records", "outbox", "trips"], async (s, want) => {
  const last = new Map();
  for (const r of res.records) {
    s.records.put(r);
    const key = tripKey(r.agency_id, r.trip_id);
    last.set(key, Math.max(last.get(key) || 0, r.seq));
    const mine = await want(s.outbox.index("event").get(r.event_id));
    if (mine) s.outbox.delete(mine.n);
  }
  for (const x of res.results) {
    // Someone who was removed gets no records back, so the word "stored" has to do.
    if (res.ended && x.status !== "refused") { const mine = await want(s.outbox.index("event").get(x.event_id)); if (mine) s.outbox.delete(mine.n); }
    if (x.status !== "refused") continue;
    const mine = await want(s.outbox.index("event").get(x.event_id));
    if (mine) s.outbox.put({ ...mine, state: "refused", reason: x.reason });
  }
  for (const [key, seq] of last) {
    const t = await want(s.trips.get(key));
    if (t && t.after < seq) s.trips.put({ ...t, after: seq });
  }
  return [...last.keys()];
});
