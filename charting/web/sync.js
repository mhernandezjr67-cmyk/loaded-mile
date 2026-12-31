// Sends waiting entries and fetches new ones whenever there is a connection.
import * as db from "./db.js";

// The same app open in a second tab shares this tablet's storage, so tell it when something changes.
const tabs = "BroadcastChannel" in globalThis ? new BroadcastChannel("loaded-mile") : null;
export const tellTabs = () => tabs?.postMessage("changed");

export const status = { state: "idle", waiting: 0, refused: 0, needSignIn: [], clockMinutes: 0, at: null };
let tell = () => {}, active = () => null, out = async () => {}, running = false, again = false, timer, wait = 15000;

export function startSync(onChange, activeUser, onOut) {
  tell = onChange;
  active = activeUser;
  out = onOut;
  addEventListener("online", () => syncSoon(0));
  document.addEventListener("visibilitychange", () => { if (!document.hidden) syncSoon(0); });
  if (tabs) tabs.onmessage = () => onChange(null);
  syncSoon(0);
}

let due = Infinity;
export function syncSoon(ms = 800) {
  if (Date.now() + ms >= due) return; // steady typing must not keep putting the next send off
  clearTimeout(timer);
  due = Date.now() + ms;
  timer = setTimeout(() => { due = Infinity; run(); }, ms);
}

export async function api(method, path, body, token, ms = 25000) {
  const res = await fetch(path, {
    method, headers: { "Content-Type": "application/json", ...(token ? { Authorization: `Bearer ${token}` } : {}) },
    body: body === undefined ? undefined : JSON.stringify(body), signal: AbortSignal.timeout(ms), cache: "no-store",
  });
  const data = await res.json();
  if (!res.ok) throw Object.assign(new Error(data.error?.message || `Error ${res.status}`), { status: res.status, code: data.error?.code });
  return data;
}

export async function count() {
  const all = await db.outbox();
  status.waiting = all.filter((x) => x.state === "waiting").length;
  status.refused = all.filter((x) => x.state === "refused").length;
  return all;
}

async function run() {
  if (running) { again = true; return; }
  running = true;
  // One copy of the app sends at a time, even when it is open twice.
  try {
    if (navigator.locks) await navigator.locks.request("loaded-mile-sync", pass);
    else await pass();
    wait = 15000;
  } catch (e) {
    status.state = "offline";
    if (e.status) { status.state = "trouble"; status.message = e.message; }
    wait = Math.min(wait * 1.5, 60000);
  }
  running = false;
  await count();
  tell([]);
  if (again) { again = false; syncSoon(0); } else syncSoon(wait);
}

async function pass() {
  const waiting = (await count()).filter((x) => x.state === "waiting");
  const [everyone, trips] = [await db.people(), await db.trips()];
  if (waiting.length) { status.state = "sending"; tell([]); }
  // Each person's entries go out under that person's own sign-in.
  const need = new Set(), changed = new Set();
  const senders = new Set(waiting.map((w) => w.event.user_id));
  if (active()) senders.add(active());
  let reached = false;
  for (const id of senders) {
    const p = everyone.find((x) => x.user_id === id);
    if (!p?.token) { need.add(id); continue; }
    let mine = waiting.filter((w) => w.event.user_id === id).map((w) => w.event);
    const agencies = new Set(p.agencies.map((a) => a.agency_id));
    for (let more = true, round = 0; (more || mine.length) && round < 1000; round++) {
      const events = [];
      for (let size = 0; mine.length && events.length < 200 && size < 4e6; size += JSON.stringify(events.at(-1)).length) events.push(mine.shift());
      const now = new Map((await db.trips()).map((t) => [t.key, t.after]));
      const pull = trips.filter((t) => agencies.has(t.agency_id)).map((t) => ({ agency_id: t.agency_id, trip_id: t.trip_id, after: now.get(t.key) ?? 0 }));
      let res;
      try {
        res = await api("POST", "/api/v1/sync", { device_time: new Date().toISOString(), events, pull: pull.slice(-500) }, p.token);
      } catch (e) {
        if (e.status !== 401) throw e;
        await db.savePerson({ ...p, token: null });
        if (e.code === "not_allowed") await out(id);
        need.add(id);
        break;
      }
      reached = true;
      status.clockMinutes = Math.round((Date.now() - Date.parse(res.server_time)) / 60000);
      for (const k of await db.receive(res)) changed.add(k);
      if (res.records.length) tellTabs();
      if (res.ended) await out(id); // the sign-in is kept, because it can still send what they charted before
      more = res.more;
    }
  }
  status.needSignIn = [...need].map((id) => { const p = everyone.find((x) => x.user_id === id); return p ? p.name : id; });
  if (!reached) await api("GET", "/api/v1/hello", undefined, undefined, 10000);
  status.state = "online";
  status.at = new Date();
  await count();
  tell([...changed]);
}
