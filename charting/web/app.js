import * as db from "./db.js";
import { $, clock, dayAndClock, drawing, esc, morph, sheet, toast } from "./ui.js";
import { checkEvent, field, fold, label, lists, loadRules, newTripID, readDispatchID, readTripID, section, sections, stamp, uuid } from "./core.js";
import { api, count, startSync, status, syncSoon, tellTabs } from "./sync.js";

const S = {
  me: null, device: "", view: "charts", tab: "trip", trip: null, recs: [], chart: null,
  drafts: new Map(), errors: new Map(), open: new Set(), correcting: false, charts: [], others: null, hello: null,
};
const app = $("#app");
const secure = globalThis.isSecureContext && "serviceWorker" in navigator;

// ---------- start ----------

async function start() {
  await Promise.all([db.openStore(), loadRules()]);
  navigator.storage?.persist?.();
  S.device = await db.getMeta("device_id");
  if (!S.device) await db.setMeta("device_id", S.device = `tablet-${uuid().slice(0, 13)}`);
  document.documentElement.dataset.theme = (await db.getMeta("theme")) || "";
  if (secure) register();
  api("GET", "/api/v1/hello", undefined, undefined, 8000).then((h) => { S.hello = h; draw(); }, () => {});
  wanted();
  addEventListener("hashchange", () => { wanted(); if (S.want && S.me) next(openWanted); });
  const again = sessionStorage.getItem("unlocked");
  if (again) S.me = await db.person(again);
  if (S.me) await enter(); else await showSignIn();
  startSync(onSync, () => S.me?.user_id, turnAway);
}

// The crew app opens the right chart with an address like /#trip=TRP-26NWPCMFSBJT.
// Only the trip ID is ever in the address, never anything about a patient.
function wanted() {
  const m = /^#trip=([A-Za-z0-9_-]{3,50})$/.exec(location.hash);
  if (!m) return;
  S.want = readTripID(m[1]);
  if (!S.want) toast("That link does not name a trip.");
  history.replaceState(null, "", "/");
}

async function openWanted() {
  const id = S.want;
  S.want = null;
  await flush();
  const here = (await db.trips()).find((t) => t.agency_id === S.agency.agency_id && t.trip_id === id);
  if (here) return openChart(id, "trip");
  try {
    await api("GET", `/api/v1/agencies/${encodeURIComponent(S.agency.agency_id)}/trips/${id}`, undefined, S.me.token, 6000);
    return follow(id); // someone already started it
  } catch { /* not there yet, or no connection: start it here, and the two join when they meet */ }
  if (S.view !== "charts") await goCharts();
  draw();
  await newChart(id);
}

async function register() {
  const had = navigator.serviceWorker.controller;
  const reg = await navigator.serviceWorker.register("/sw.js");
  const offer = (w) => toast("A new version of this app is ready.", "Use it now", async () => { await saveTyping(); w.postMessage("use-new-version"); });
  if (reg.waiting && had) offer(reg.waiting);
  reg.addEventListener("updatefound", () => {
    const w = reg.installing;
    w.addEventListener("statechange", () => { if (w.state === "installed" && navigator.serviceWorker.controller) offer(w); });
  });
  navigator.serviceWorker.addEventListener("controllerchange", () => { if (had) location.reload(); });
  await navigator.serviceWorker.ready;
  S.offlineReady = true;
  draw();
}

async function onSync(keys) {
  if (S.trip && (keys === null || keys.includes(db.tripKey(S.trip.agency_id, S.trip.trip_id)))) await reload();
  else if (S.trip) { const l = await db.chartRecords(S.trip.agency_id, S.trip.trip_id); S.recs = l; }
  if (S.view === "charts" && S.me) await listCharts();
  draw();
}

// ---------- signing in ----------

async function showSignIn() {
  S.me = null;
  S.view = "signin";
  S.known = (await db.people()).filter((p) => !p.out).sort((a, b) => (b.used_at || "").localeCompare(a.used_at || ""));
  S.pick = S.known[0]?.user_id || "";
  draw();
}

async function stretch(pin, salt) {
  const key = await crypto.subtle.importKey("raw", new TextEncoder().encode(pin), "PBKDF2", false, ["deriveBits"]);
  const bits = await crypto.subtle.deriveBits({ name: "PBKDF2", hash: "SHA-256", salt, iterations: 210000 }, key, 256);
  return [...new Uint8Array(bits)].map((b) => b.toString(16).padStart(2, "0")).join("");
}

async function signIn(user, pin) {
  user = user.trim().toUpperCase();
  try {
    const r = await api("POST", "/api/v1/sign-in", { user_id: user, pin, device_id: S.device }, undefined, 8000);
    if (r.user.role !== "crew") throw Object.assign(new Error("This app is for crews. Billing reads charts through the server."), { status: 403 });
    const p = { ...r.user, token: r.token, agencies: r.agencies, areas: r.areas, tries: 0, used_at: new Date().toISOString() };
    if (crypto.subtle) { p.salt = crypto.getRandomValues(new Uint8Array(16)); p.check = await stretch(pin, p.salt); }
    await db.savePerson(p);
    S.me = p;
  } catch (e) {
    if (e.status) {
      if (e.code === "not_allowed") await turnAway(user);
      throw e;
    }
    // No connection: someone who has signed in on this tablet before can still get in.
    const p = await db.person(user);
    if (p?.out) throw new Error("You cannot chart now. Ask your manager.");
    if (!p?.check) throw new Error("There is no connection, and this person has not signed in on this tablet before.");
    if (p.tries >= 5 && Date.now() - p.tried_at < 60000) throw new Error("Too many tries. Wait one minute.");
    if ((await stretch(pin, p.salt)) !== p.check) {
      await db.savePerson({ ...p, tries: (p.tries >= 5 ? 0 : p.tries) + 1, tried_at: Date.now() });
      throw new Error("That crew ID and PIN do not match.");
    }
    S.me = { ...p, tries: 0, used_at: new Date().toISOString() };
    await db.savePerson(S.me);
  }
  await enter();
  syncSoon(0);
}

async function enter() {
  sessionStorage.setItem("unlocked", S.me.user_id);
  S.agency = S.me.agencies[0];
  if (S.want) return openWanted();
  const last = await db.getMeta("open_trip");
  if (last && last.agency_id === S.agency.agency_id) await openChart(last.trip_id, last.tab);
  else await goCharts();
}

// turnAway is for someone the server no longer lets in: their PIN stops working
// on this tablet, with or without a connection, and their screen closes.
async function turnAway(id) {
  const p = await db.person(id);
  if (p && !p.out) await db.savePerson({ ...p, out: true, salt: null, check: null });
  if (S.me?.user_id !== id) return;
  await lock();
  toast(`${p.name} cannot chart now. Everything already charted is kept.`);
}

async function lock() {
  await flush();
  sessionStorage.removeItem("unlocked");
  S.trip = null;
  if ($("#dialog").open) $("#dialog").close();
  await showSignIn();
}

let idle;
function busy() {
  clearTimeout(idle);
  idle = setTimeout(() => { if (S.me) next(lock); }, 15 * 60 * 1000);
}
for (const e of ["pointerdown", "keydown"]) addEventListener(e, busy, { passive: true });

// ---------- charts on this tablet ----------

async function goCharts() {
  S.view = "charts";
  S.trip = S.chart = null;
  await db.setMeta("open_trip", null);
  await listCharts();
  draw();
  findOthers();
}

async function listCharts() {
  const out = [];
  for (const t of await db.trips()) {
    if (t.agency_id !== S.agency.agency_id) continue;
    const recs = await db.chartRecords(t.agency_id, t.trip_id);
    if (!recs.length) { out.push({ ...t, empty: true }); continue; }
    const c = fold(recs);
    out.push({ ...t, status: c.status, v: c.values, waiting: recs.filter((r) => r.waiting === "waiting").length, refused: recs.filter((r) => r.waiting === "refused").length,
      late: c.late_entries.some((l) => l.decision === "waiting"), conflicts: c.conflicts.length });
  }
  out.sort((a, b) => (a.status === "finished") - (b.status === "finished") || b.trip_id.localeCompare(a.trip_id));
  S.charts = out;
}

async function findOthers() {
  if (!S.me?.token) return;
  try {
    const r = await api("GET", `/api/v1/agencies/${encodeURIComponent(S.agency.agency_id)}/trips?status=open`, undefined, S.me.token, 8000);
    S.others = r.trips;
  } catch { S.others = null; }
  if (S.view === "charts") draw();
}

async function newChart(booked) {
  const a = S.agency, last = await db.getMeta("last_unit");
  const got = await sheet(`<form class="sheet" novalidate><h2>New chart</h2>
    <fieldset><legend>Unit</legend><div class="chips">${a.units.map((u) => `<label class="chip"><input type="radio" name="unit" value="${esc(u.unit_id)}" ${u.unit_id === last ? "checked" : ""}><span>${esc(u.call_sign)}</span></label>`).join("")}</div></fieldset>
    <fieldset><legend>Crew on this trip</legend><div class="chips">${a.crew.map((c) => `<label class="chip"><input type="checkbox" name="crew" value="${esc(c.user_id)}" ${c.user_id === S.me.user_id ? "checked" : ""}><span>${esc(c.first_name)} ${esc(c.last_name)}</span></label>`).join("")}</div></fieldset>
    <label class="f">Dispatch number, if you have it<input name="run" autocomplete="off" maxlength="50"></label>
    ${booked ? `<p>Trip ID from dispatch: <span class="mono">${esc(booked)}</span></p>` : `<label class="f">Trip ID from dispatch, if the ride was booked<input name="trip" class="mono" autocomplete="off" autocapitalize="characters" maxlength="20"></label>`}<p class="err" role="alert"></p>
    <div class="row end"><button type="button" class="plain" data-cancel>Cancel</button><button class="main">Start chart</button></div></form>`, (d, done) => {
    $("form", d).onsubmit = (e) => { e.preventDefault(); const f = new FormData(e.target), typed = (f.get("trip") || "").trim(), trip = booked || readDispatchID(typed); if (typed && !trip) { $(".err", d).textContent = "A trip ID from dispatch is TRP- and 12 letters and digits. Check each one."; return; } done({ trip, unit: f.get("unit"), crew: f.getAll("crew"), run: f.get("run").trim() }); };
  });
  if (!got) return;
  const today = stamp(new Date()).slice(0, 10), id = got.trip || newTripID(today);
  if ((await db.trips()).some((t) => t.key === db.tripKey(a.agency_id, id))) return openChart(id, "trip");
  const c = [["trip/service_date", today]];
  if (got.unit) { c.push(["trip/unit", got.unit]); await db.setMeta("last_unit", got.unit); }
  if (got.run) c.push(["trip/run_number", got.run]);
  for (const u of got.crew) {
    const item = newItem();
    c.push([`crew/${item}/user_id`, u], [`crew/${item}/level`, a.crew.find((x) => x.user_id === u).level]);
  }
  S.trip = { agency_id: a.agency_id, trip_id: id };
  S.recs = []; S.chart = fold([]); S.drafts.clear();
  await record({ kind: "edit", changes: c.map(([path, value]) => ({ path, value })) });
  await openChart(id, "trip");
}

async function joinChart() {
  const id = await sheet(`<form class="sheet" novalidate><h2>Open a chart from another tablet</h2>
    <p>Type the trip ID shown at the top of the chart on the other tablet. This works with no internet. Both tablets' entries come together when they connect.</p>
    <label class="f">Trip ID<input name="id" class="mono" autocomplete="off" autocapitalize="characters"></label><p class="err" role="alert"></p>
    <div class="row end"><button type="button" class="plain" data-cancel>Cancel</button><button class="main">Open chart</button></div></form>`, (d, done) => {
    $("form", d).onsubmit = (e) => {
      e.preventDefault();
      const t = readTripID(new FormData(e.target).get("id"));
      if (t) done(t); else $(".err", d).textContent = "That trip ID does not match. Check each letter and number.";
    };
  });
  if (id) await follow(id);
}

async function follow(id) {
  await db.follow(S.agency.agency_id, id);
  await openChart(id, "trip");
  syncSoon(0);
}

// ---------- one chart ----------

async function openChart(trip_id, tab) {
  S.trip = { agency_id: S.agency.agency_id, trip_id };
  await db.setMeta("open_trip", { ...S.trip, tab: tab || "trip" });
  await reload();
  S.view = "chart"; S.tab = tab || "trip"; S.correcting = false;
  S.errors.clear(); S.open.clear();
  await recoverTyping();
  draw();
}

async function reload() {
  if (!S.trip) return;
  S.recs = await db.chartRecords(S.trip.agency_id, S.trip.trip_id);
  S.chart = fold(S.recs);
}

const key = () => db.tripKey(S.trip.agency_id, S.trip.trip_id);
const newItem = () => uuid().slice(0, 13);
const finished = () => S.chart.status === "finished";
const editable = () => !finished() || S.correcting;
const staged = (p) => S.correcting && S.drafts.get(p)?.fix;
const val = (p) => (staged(p) ? S.drafts.get(p).value : S.chart.values[p] ?? null);

function itemsOf(sec) {
  const have = [...(S.chart.items[sec] || [])];
  if (S.correcting) for (const p of S.drafts.keys()) { const [a, id] = p.split("/"); if (a === sec && !have.includes(id) && !S.chart.removed.includes(`${sec}/${id}`)) have.push(id); }
  return have;
}

// A removal names every entry it saw on the item, so an entry it did not see still shows up.
function seen(path) {
  const v = S.chart.versions, out = new Set(v[path] || []);
  if (path.endsWith("/removed")) for (const [p, ids] of Object.entries(v)) if (p.startsWith(path.slice(0, -7))) ids.forEach((i) => out.add(i));
  return [...out];
}

// record makes an entry, checks it by the shared rules, and saves it on the tablet.
async function record(part, who = S.me) {
  const ev = { event_id: uuid(), ...S.trip, device_id: S.device, user_id: who.user_id, made_at: stamp(new Date()), ...part };
  checkEvent(ev);
  await db.addEntry(ev, who.name, (ev.changes || []).map((c) => c.path));
  for (const c of ev.changes || []) { S.drafts.delete(c.path); S.errors.delete(c.path); }
  await reload();
  await count();
  tellTabs();
  syncSoon();
}

// set changes fields. On a finished chart it holds them until a reason is given.
async function set(pairs, replaces) {
  const changes = pairs.filter(([p, v]) => JSON.stringify(v) !== JSON.stringify(val(p)) || (S.chart.versions[p] || []).length > 1);
  if (!changes.length) { for (const [p] of pairs) await forget(p); return; }
  if (finished()) {
    for (const [path, value] of changes) {
      const d = { key: key(), path, value, fix: true, user_id: S.me.user_id };
      S.drafts.set(path, d);
      await db.saveDraft(d);
    }
    return;
  }
  await record({ kind: "edit", changes: changes.map(([path, value]) => ({ path, value, replaces: replaces?.[path] || seen(path) })) });
}

async function forget(path) {
  if (S.drafts.delete(path)) await db.dropDraft(key(), path);
  S.errors.delete(path);
}

// ---------- typing ----------

// parse turns what is in a box into a value, or explains what is wrong.
function parse(path, text) {
  const f = field(path), t = text.trim();
  if (!t) return null;
  if (f.type === "number") {
    if (!/^\d*\.?\d+$|^\d+\.$/.test(t.replaceAll(",", ""))) throw new Error("Enter a number.");
    return Number(t.replaceAll(",", ""));
  }
  if (f.type === "time") return stamp(new Date(t));
  if (f.format === "state") return t.toUpperCase();
  if (f.format === "phone") { const d = t.replace(/\D/g, "").replace(/^1(?=\d{10}$)/, ""); return d.length === 10 ? `${d.slice(0, 3)}-${d.slice(3, 6)}-${d.slice(6)}` : t; }
  return f.type === "long" ? text.trimEnd() : t;
}

const pending = new Map();
document.addEventListener("input", (e) => {
  const el = e.target, path = el.dataset?.path;
  if (!path || el.nodeName === "SELECT") return;
  // Keep the unfinished typing too, a moment after each key.
  const d = { key: key(), path, text: el.value, fix: finished(), value: val(path), replaces: S.drafts.get(path)?.replaces || seen(path), user_id: S.me.user_id };
  if (!d.fix) S.drafts.set(path, d);
  clearTimeout(pending.get(path)?.timer);
  pending.set(path, { d, timer: setTimeout(() => { pending.get(path).timer = null; if (!d.fix) db.saveDraft(d); }, 200) });
  saved("typing");
});

async function finishTyping(path) {
  const p = pending.get(path);
  if (!p) return;
  clearTimeout(p.timer);
  pending.delete(path);
  try {
    const value = parse(path, p.d.text);
    const pairs = [[path, value], ...fillIn(path, value)];
    await set(pairs, { [path]: p.d.replaces });
  } catch (e) {
    S.errors.set(path, e.message.replace(`${field(path).label}: `, ""));
    if (!p.d.fix) await db.saveDraft(p.d);
  }
  draw();
}

let queue = Promise.resolve();
const next = (fn) => (queue = queue.then(fn).catch((e) => { console.error(e); toast(e.message); draw(); }));
const flush = async () => { for (const p of [...pending.keys()]) await finishTyping(p); };
const saveTyping = () => next(flush);
document.addEventListener("focusout", (e) => { const p = e.target.dataset?.path; if (p && pending.has(p)) next(() => finishTyping(p)); });
document.addEventListener("visibilitychange", () => { if (document.hidden) saveTyping(); });
addEventListener("pagehide", () => saveTyping());

// After a dead battery, finish what was being typed when the tablet went off.
async function recoverTyping() {
  S.drafts.clear();
  pending.clear();
  const names = [];
  for (const d of await db.drafts(key())) {
    if (d.path.startsWith("answer:")) { S.drafts.set(d.path, d); continue; }
    if (d.fix) { S.drafts.set(d.path, d); S.correcting = finished(); continue; }
    const who = await db.person(d.user_id) || S.me;
    try {
      const value = parse(d.path, d.text);
      if (JSON.stringify(value) === JSON.stringify(S.chart.values[d.path] ?? null)) { await db.dropDraft(key(), d.path); continue; }
      await record({ kind: "edit", changes: [{ path: d.path, value, replaces: d.replaces }] }, who);
      names.push(field(d.path).label);
    } catch (e) {
      S.drafts.set(d.path, d);
      S.errors.set(d.path, e.message);
    }
  }
  if (names.length) toast(`Recovered what was being typed: ${names.join(", ")}`);
}

// Known ZIP codes fill in blank city, state and county boxes. Picking a crew
// member fills in the certification on file. The crew sees and can change both.
function fillIn(path, value) {
  const m = /^(.*_)zip$/.exec(path);
  if (m && value) {
    const a = S.me.areas.find((x) => x.zip === value.slice(0, 5));
    if (a) return [["city", a.city], ["state", a.state], ["county", a.county]].filter(([k]) => !val(m[1] + k)).map(([k, v]) => [m[1] + k, v]);
  }
  if (/^crew\/.*\/user_id$/.test(path) && value) {
    const c = S.agency.crew.find((x) => x.user_id === value);
    if (c) return [[path.replace("user_id", "level"), c.level]];
  }
  return [];
}

// ---------- drawing the screens ----------

const nameOf = (id) => { const c = S.agency.crew.find((x) => x.user_id === id); return c ? `${c.first_name} ${c.last_name}` : id; };
const unitOf = (id) => S.agency.units.find((u) => u.unit_id === id)?.call_sign || id;

function show(path, v) {
  const f = field(path);
  if (v === null || v === undefined) return "";
  switch (f.type) {
    case "code": return label(f.list, v);
    case "codes": return v.map((c) => label(f.list, c)).join(", ");
    case "crew": return nameOf(v);
    case "unit": return unitOf(v);
    case "time": return dayAndClock(v);
    case "number": return `${v}${f.unit ? " " + f.unit : ""}`;
    case "strokes": return "Signature drawn";
  }
  return String(v);
}

function saved(state) {
  const el = $("#saved");
  if (el) { el.textContent = state === "typing" ? "Saving" : "Saved on this tablet"; }
}

let drawing_ = 0;
function draw() {
  if (drawing_) return;
  drawing_ = setTimeout(() => {
    drawing_ = 0;
    morph(app, S.view === "signin" || !S.me ? signInScreen() : frame());
  }, 0);
}

function signInScreen() {
  const p = S.known?.find((x) => x.user_id === S.pick);
  return `<main class="signin" data-k="signin"><div class="brand">${mark}<span>Loaded Mile charting</span></div>
  <h1>${p ? "Welcome back" : "Sign in"}</h1>
  ${S.known?.length ? `<div class="chips">${S.known.map((k) => `<button type="button" class="chip ${k.user_id === S.pick ? "on" : ""}" data-do="pick" data-id="${esc(k.user_id)}">${esc(k.name)}</button>`).join("")}<button type="button" class="chip ${S.pick ? "" : "on"}" data-do="pick" data-id="">Someone else</button></div>` : ""}
  <form id="signin" novalidate>
    ${S.pick ? "" : `<label class="f">Crew ID<input name="user" autocomplete="username" autocapitalize="characters" spellcheck="false"></label>`}
    <label class="f">PIN<input name="pin" type="password" inputmode="numeric" autocomplete="current-password" maxlength="12"></label>
    <p class="err" role="alert">${esc(S.signError || "")}</p>
    <button class="main" ${S.signing ? "disabled" : ""}>${S.signing ? "Signing in" : "Sign in"}</button>
  </form>
  ${S.hello?.sample ? `<p class="mute">Made-up data only. Sample crew IDs: BAY-101, BAY-102, CFA-201, NLM-301. PIN for all of them: 246810.</p>` : ""}
  ${secure ? "" : `<p class="warn">This page is not on a secure (HTTPS) address, so it will not open without internet.</p>`}
  </main>`;
}

const mark = `<svg viewBox="0 0 64 64" aria-hidden="true"><rect width="64" height="64" rx="12" class="m1"/><rect x="17" y="13" width="30" height="40" rx="4" class="m2"/><rect x="25" y="9" width="14" height="8" rx="3" class="m3"/><path d="M23 27h18M23 35h18M23 43h11" class="m4"/></svg>`;

function chip() {
  const n = status.waiting, s = (x) => (x === 1 ? "1 entry" : `${x} entries`);
  if (status.refused) return `<button class="sync bad" data-do="trouble">${s(status.refused)} not accepted</button>`;
  if (status.needSignIn.length && n) return `<button class="sync warn" data-do="trouble">${s(n)} saved here. Sign in to send</button>`;
  if (status.state === "online" && !n) return `<span class="sync good">Saved and sent</span>`;
  if (status.state === "sending") return `<span class="sync">Sending ${s(n)}</span>`;
  if (status.state === "offline") return `<span class="sync">No connection. ${n ? `${s(n)} saved here` : "Everything is saved here"}</span>`;
  if (status.state === "trouble") return `<span class="sync warn">Server problem. ${n ? `${s(n)} saved here` : "Trying again"}</span>`;
  return `<span class="sync">${n ? `${s(n)} saved here` : "Checking"}</span>`;
}

function frame() {
  const c = S.view === "chart";
  return `<header data-k="top"><button class="brand" data-do="charts" aria-label="All charts">${mark}<span>${c ? "Charts" : "Loaded Mile charting"}</span></button>
    ${c ? `<div class="who"><strong>${esc(title(S.chart.values))}</strong><span class="mono">${esc(S.trip.trip_id)}</span></div>` : `<div class="who"><strong>${esc(S.agency.name)}</strong></div>`}
    <div class="right"><span data-k="chip">${chip()}</span><button class="plain" data-do="menu">${esc(S.me.name)}</button></div></header>
  ${Math.abs(status.clockMinutes) >= 2 ? `<p class="bar warn" data-k="clock">This tablet's clock is ${Math.abs(status.clockMinutes)} minutes ${status.clockMinutes > 0 ? "ahead of" : "behind"} the server. Fix the clock in the tablet's settings before using the Now buttons.</p>` : ""}
  ${c ? chartScreen() : chartsScreen()}`;
}

function title(v) {
  const n = [v["patient/first_name"], v["patient/last_name"]].filter(Boolean).join(" ");
  return [n || (v["trip/run_number"] ? `Run ${v["trip/run_number"]}` : "New chart"), v["trip/unit"] && unitOf(v["trip/unit"])].filter(Boolean).join(", ");
}

function chartsScreen() {
  const row = (t) => `<li data-k="${esc(t.trip_id)}"><button class="tripcard" data-do="open" data-id="${esc(t.trip_id)}">
    <strong>${esc(t.empty ? "Waiting for the other tablet" : title(t.v))}</strong><span class="mono">${esc(t.trip_id)}</span>
    <span>${t.empty ? "" : esc([t.v["trip/service_date"], t.v["trip/run_number"] && `run ${t.v["trip/run_number"]}`].filter(Boolean).join(", "))}</span>
    <span class="tags">${t.status === "finished" ? `<em class="tag good">Finished</em>` : `<em class="tag">Open</em>`}${t.waiting ? `<em class="tag">${t.waiting} to send</em>` : ""}${t.late ? `<em class="tag warn">Late entry to review</em>` : ""}${t.conflicts ? `<em class="tag warn">Two versions</em>` : ""}${t.refused ? `<em class="tag bad">Not accepted</em>` : ""}</span></button></li>`;
  const mine = new Set(S.charts.map((t) => t.trip_id));
  const others = (S.others || []).filter((t) => !mine.has(t.trip_id));
  const twins = (S.others || []).filter((t) => t.same_run_as.length && mine.has(t.trip_id));
  return `<main class="charts" data-k="charts"><div class="row"><h1>Charts</h1><div class="row end"><button class="plain" data-do="join">Open by trip ID</button><button class="main" data-do="new">New chart</button></div></div>
    ${twins.length ? `<p class="bar warn">Run ${esc(twins[0].run_number)} has more than one chart: ${esc([twins[0].trip_id, ...twins[0].same_run_as].join(" and "))}. Is each one for a different patient?</p>` : ""}
    <h2>On this tablet</h2>${S.charts.length ? `<ul class="list">${S.charts.map(row).join("")}</ul>` : `<p class="mute">No charts yet. Start one, or open one from another tablet.</p>`}
    <h2>Open at ${esc(S.agency.name)}</h2>${S.others === null ? `<p class="mute">Shown when there is a connection.</p>` : others.length ? `<ul class="list">${others.map((t) => `<li data-k="o${esc(t.trip_id)}"><button class="tripcard" data-do="follow" data-id="${esc(t.trip_id)}"><strong>${esc([t.patient_initials || "No name yet", t.unit_id && unitOf(t.unit_id)].filter(Boolean).join(", "))}</strong><span class="mono">${esc(t.trip_id)}</span><span>${esc([t.service_date, t.run_number && `run ${t.run_number}`].filter(Boolean).join(", "))}</span></button></li>`).join("")}</ul>` : `<p class="mute">No other open charts.</p>`}
    ${secure ? (S.offlineReady ? "" : `<p class="mute">Getting ready to work without internet. Stay connected for a moment.</p>`) : `<p class="warn">This page is not on a secure (HTTPS) address, so it will not open without internet.</p>`}</main>`;
}

const arrest = () => ["3001003", "3001005"].includes(val("situation/cardiac_arrest"));

function chartScreen() {
  const c = S.chart, n = c.questions.length + c.needed_to_close.length, late = c.late_entries.filter((l) => l.decision === "waiting").length;
  const tab = (k, name, badge = "", cls = "") => `<button data-k="t${k}" class="${S.tab === k ? "on" : ""} ${cls}" data-do="tab" data-id="${k}" ${S.tab === k ? 'aria-current="page"' : ""}>${esc(name)}${badge ? `<b>${badge}</b>` : ""}</button>`;
  const split = new Set(c.conflicts.map((x) => x.path.split("/")[0]));
  const nav = sections.filter((s) => s.key !== "arrest" || arrest()).map((s) => tab(s.key, s.label, split.has(s.key) ? "2 versions" : s.repeats && itemsOf(s.key).length ? itemsOf(s.key).length : "", split.has(s.key) ? "warn" : "")).join("");
  const fixes = [...S.drafts.values()].filter((d) => d.fix).length;
  const body = S.tab === "finish" ? finishScreen() : S.tab === "history" ? historyScreen() : sectionScreen(section(S.tab));
  return `<div class="chart" data-k="chart"><nav aria-label="Chart sections">${nav}<hr>${tab("finish", finished() ? "Finished chart" : "Check and finish", finished() ? late || "" : n || "", late ? "warn" : "")}${tab("history", "History")}</nav>
    <main data-k="main-${S.tab}">
    ${finished() ? `<div class="bar lock" data-k="lock"><span>${S.correcting ? "You are correcting a finished chart. Nothing changes until you give a reason." : `Finished and locked by ${esc(c.closing.user_name)}, ${esc(dayAndClock(c.closing.made_at))}.`}</span>${S.correcting ? `<button class="plain" data-do="dropFixes">Discard</button><button class="main" data-do="saveFixes" ${fixes ? "" : "disabled"}>Save ${fixes === 1 ? "1 correction" : `${fixes} corrections`}</button>` : `<button class="plain" data-do="correct">Correct something</button>`}</div>` : ""}
    ${late && S.tab !== "finish" ? `<div class="bar warn" data-k="late"><span>${late === 1 ? "1 entry" : `${late} entries`} came in that ${late === 1 ? "is" : "are"} not part of the finished chart.</span><button class="plain" data-do="tab" data-id="finish">Review</button></div>` : ""}
    ${body}</main></div>`;
}

function sectionScreen(s) {
  if (!s.repeats) {
    return `<h1>${esc(s.label)}</h1>${fieldsOf(s, s.key)}${s.key === "mileage" ? miles() : ""}${s.key === "narrative" ? `<p id="saved" class="mute">Saved on this tablet</p>` : ""}`;
  }
  const ids = itemsOf(s.key);
  const add = !editable() ? "" : s.key === "signatures" ? `<div class="row wrap"><span class="mute">Add one from</span>${[["4512015", "Patient"], ["4512017", "Someone for the patient"], ["4512005", "Destination staff"], ["4512003", "Crew member"]].map(([c, t]) => `<button class="main" data-do="addSign" data-id="${c}">${t}</button>`).join("")}</div>`
    : `<button class="main" data-do="add" data-id="${s.key}">Add ${esc(s.item)}</button>`;
  return `<div class="row"><h1>${esc(s.label)}</h1>${add}</div>
    ${ids.length ? `<ul class="items">${ids.map((id) => card(s, id)).join("")}</ul>` : `<p class="mute">None recorded.</p>`}
    ${S.chart.removed.filter((r) => r.startsWith(s.key + "/")).map((r) => `<p class="mute small" data-k="r${esc(r)}">Removed: ${esc(summary(s, r.split("/")[1]) || s.item)}. Reason: ${esc(S.chart.values[`${r}/removed`])}${editable() ? ` <button class="link" data-do="putBack" data-id="${esc(r)}">Put back</button>` : ""}</p>`).join("")}`;
}

function summary(s, id) {
  const g = (k) => { const v = val(`${s.key}/${id}/${k}`); return v === null ? "" : show(`${s.key}/${id}/${k}`, v); };
  const raw = (k) => val(`${s.key}/${id}/${k}`);
  const j = (...x) => x.filter(Boolean).join(", ");
  switch (s.key) {
    case "crew": return j(g("user_id"), g("level"));
    case "vitals": return j(raw("sbp") !== null || raw("dbp") !== null ? `BP ${raw("sbp") ?? "–"}/${raw("dbp") ?? "–"}` : "", raw("hr") !== null && `HR ${raw("hr")}`, raw("rr") !== null && `RR ${raw("rr")}`, raw("spo2") !== null && `SpO2 ${raw("spo2")}%`, raw("pain") !== null && `pain ${raw("pain")}`);
    case "exams": return j(g("mental"), g("notes").slice(0, 80));
    case "treatments": return j(g("procedure"), g("by"));
    case "medications": return j([g("medication"), raw("dose") !== null && `${raw("dose")} ${g("dose_unit")}`].filter(Boolean).join(" "), g("route"), g("by"));
    case "signatures": return j(g("signer"), [g("first_name"), g("last_name")].filter(Boolean).join(" "), g("status"));
  }
  return "";
}

function card(s, id) {
  const base = `${s.key}/${id}`, on = S.open.has(base), t = val(`${base}/time`), ink = s.key === "signatures" && val(`${base}/strokes`);
  return `<li data-k="${esc(base)}" class="card ${on ? "on" : ""}"><button class="head" data-do="toggle" data-id="${esc(base)}" aria-expanded="${on}">${s.fields.some((f) => f.key === "time") ? `<span class="mono">${esc(clock(t) || "--:--")}</span>` : ""}<strong>${esc(summary(s, id) || `New ${s.item}`)}</strong><i aria-hidden="true"></i></button>
    ${conflictOn(`${base}/removed`)}
    ${on ? `<div class="body">${fieldsOf(s, base)}${editable() ? `<button class="link" data-do="remove" data-id="${esc(base)}">Remove this ${esc(s.item)}</button>` : ""}</div>` : ink ? drawing(ink) : ""}</li>`;
}

// Boxes that cannot apply stay out of the way: no "relationship" for the patient's own signature.
function fits(sec, base, k) {
  if (sec === "signatures") {
    const who = val(`${base}/signer`), crew = ["4512001", "4512003"].includes(who);
    if (k === "relationship") return who === "4512017";
    if (k === "user_id") return crew || !who;
    if (k === "others_able") return crew && (val(`${base}/reasons`) || []).includes("4513005");
  }
  if (sec === "transport" && k.startsWith("pcs_")) {
    const type = val("transport/pcs_signer_type");
    return val("transport/pcs") === "9922005" && (!/knows|could/.test(k) || (type !== null && type !== "2605005"));
  }
  if (sec === "situation" && k === "injury_cause") return val("situation/possible_injury") !== "9922001";
  return true;
}

function fieldsOf(s, base) {
  const list = s.fields.filter((f) => f.key !== "removed" && (val(`${base}/${f.key}`) !== null || fits(s.key, base, f.key))), one = (f) => input(`${base}/${f.key}`);
  const main = list.filter((f) => !f.more), more = list.filter((f) => f.more);
  const groups = { patient: ["address"], transport: ["pickup_type", "destination_type", "destination_reason", "pcs"] }[s.key] || [];
  const filled = more.filter((f) => val(`${base}/${f.key}`) !== null).length;
  return `<div class="grid ${s.key}">${main.map((f) => (groups.includes(f.key) ? "<hr>" : "") + one(f)).join("")}</div>
    ${more.length ? `<details data-k="more-${esc(base)}"><summary>More details${filled ? ` (${filled} filled in)` : ""}</summary><div class="grid">${more.map(one).join("")}</div></details>` : ""}`;
}

const localInput = (v) => (v ? v.slice(0, 16) : "");
const choices = (f) => lists[f.list].filter((r) => !r[1].includes("(DEPRECATED)"));

function input(path) {
  const f = field(path), v = val(path), d = S.drafts.get(path), id = `i-${path.replaceAll("/", "-")}`, err = S.errors.get(path);
  const typed = d && d.text !== undefined && (err || pending.has(path)) ? d.text : null;
  const lab = `<label for="${esc(id)}">${esc(f.label)}${f.unit ? ` <small>${esc(f.unit)}</small>` : ""}</label>`;
  const wide = f.type === "long" || f.type === "strokes" || f.max_length >= 200 || f.type === "codes";
  const wrap = (body, extra = "") => `<div class="f ${wide ? "wide" : ""} ${staged(path) ? "staged" : ""} ${extra}" data-k="${esc(path)}">${lab}${body}${err ? `<p class="err" role="alert">${esc(err)}</p>` : ""}${conflictOn(path)}</div>`;
  if (!editable()) return `<div class="f read ${wide ? "wide" : ""}" data-k="${esc(path)}"><span>${esc(f.label)}</span>${f.type === "strokes" && v ? drawing(v) : `<p>${v === null ? `<span class="mute">Blank</span>` : esc(show(path, v))}</p>`}${conflictOn(path)}</div>`;
  const at = `id="${esc(id)}" data-path="${esc(path)}" ${err ? 'aria-invalid="true"' : ""}`;
  switch (f.type) {
    case "long": return wrap(`<textarea ${at} rows="${path === "narrative/text" ? 16 : 3}" maxlength="${f.max_length}">${esc(typed ?? v ?? "")}</textarea>`);
    case "date": return wrap(`<input ${at} type="date" value="${esc(typed ?? v ?? "")}">`);
    case "time": return wrap(`<div class="now"><button type="button" data-do="now" data-id="${esc(path)}" aria-label="${esc(f.label)}: use the time now">Now</button><input ${at} type="datetime-local" value="${esc(typed ?? localInput(v))}"></div>`);
    case "number": return wrap(`<input ${at} inputmode="decimal" autocomplete="off" value="${esc(typed ?? v ?? "")}">`);
    case "crew": case "unit": {
      const opts = f.type === "unit" ? S.agency.units.map((u) => [u.unit_id, u.call_sign]) : crewChoices(path);
      if (v && !opts.some((o) => o[0] === v)) opts.push([v, show(path, v)]);
      return wrap(`<select ${at}><option value=""></option>${opts.map(([c, t]) => `<option value="${esc(c)}" ${c === v ? "selected" : ""}>${esc(t)}</option>`).join("")}</select>`);
    }
    case "code": {
      const rows = choices(f);
      if (rows.length <= 4 && rows.every((r) => r[1].length <= 22)) return wrap(`<div class="seg" role="group" aria-label="${esc(f.label)}">${rows.map((r) => `<button type="button" data-do="seg" data-path="${esc(path)}" data-id="${esc(r[0])}" aria-pressed="${r[0] === v}">${esc(r[1])}</button>`).join("")}</div>`);
      if (rows.length <= 12) return wrap(`<select ${at}><option value=""></option>${rows.map((r) => `<option value="${esc(r[0])}" ${r[0] === v ? "selected" : ""}>${esc(r[1])}</option>`).join("")}</select>`);
      return wrap(`<button type="button" class="pick" id="${esc(id)}" data-do="choose" data-path="${esc(path)}">${v ? esc(show(path, v)) : `<span class="mute">Choose</span>`}</button>`);
    }
    case "codes": return wrap(`<button type="button" class="pick" id="${esc(id)}" data-do="choose" data-path="${esc(path)}">${v ? esc(show(path, v)) : `<span class="mute">Choose</span>`}</button>`);
    case "strokes": return wrap(`<button type="button" class="pad" id="${esc(id)}" data-do="sign" data-id="${esc(path)}">${v ? drawing(v) : "Tap to sign"}</button>`);
  }
  const mode = { zip: "numeric", county: "numeric", phone: "tel" }[f.format] || "text";
  return wrap(`<input ${at} inputmode="${mode}" autocomplete="off" maxlength="${f.max_length}" ${f.format === "state" ? 'autocapitalize="characters"' : ""} value="${esc(typed ?? v ?? "")}">`);
}

// Offers the people on this trip first, then the rest of the agency.
function crewChoices(path) {
  if (path.startsWith("crew/")) return S.agency.crew.map((c) => [c.user_id, nameOf(c.user_id)]);
  const on = itemsOf("crew").map((id) => val(`crew/${id}/user_id`)).filter(Boolean);
  return [...new Set([...on, ...S.agency.crew.map((c) => c.user_id)])].map((u) => [u, nameOf(u)]);
}

function miles() {
  const m = S.chart.loaded_miles;
  return `<p class="total">${m === null ? "Loaded miles appear here once both readings are in." : `<strong class="mono">${m}</strong> loaded miles, from the ${S.chart.loaded_miles_from === "odometer" ? "odometer readings at pickup and destination" : "trip meter"}`}</p>`;
}

function conflictOn(path) {
  const c = S.chart.conflicts.find((x) => x.path === path);
  if (!c) return "";
  const can = editable();
  if (c.kind === "removed_and_changed") {
    const base = path.slice(0, -8);
    return `<div class="versions" data-k="v${esc(path)}"><p><strong>One tablet removed this and another changed it. Which is right?</strong></p>${c.versions.map((h) => { return `<p class="small">${esc(h.user_name)}, ${esc(clock(h.made_at))}: ${esc(h.value === null ? "cleared a field" : show2(h, base))}</p>`; }).join("")}${can ? `<div class="row"><button class="plain" data-do="putBack" data-id="${esc(base)}">Keep it</button><button class="plain" data-do="remove" data-id="${esc(base)}">Remove it</button></div>` : ""}</div>`;
  }
  const f = field(path);
  return `<div class="versions" data-k="v${esc(path)}"><p><strong>Entered differently on two tablets. Which is right?</strong></p>${c.versions.map((h) => `<div class="version"><p>${f.type === "strokes" && h.value ? drawing(h.value) : h.value === null ? "<em>Blank</em>" : esc(show(path, h.value))}</p><p class="small mute">${esc(h.user_name)}, ${esc(dayAndClock(h.made_at))}</p>${can ? `<button class="plain" data-do="keep" data-path="${esc(path)}" data-id="${esc(h.event_id)}">Use this one</button>` : ""}</div>`).join("")}${can && f.type === "long" ? `<button class="plain" data-do="keepBoth" data-path="${esc(path)}">Keep both, one after the other</button>` : ""}</div>`;
}

function show2(head, base) {
  const r = S.recs.find((x) => x.event_id === head.event_id), c = r?.changes?.find((x) => x.path.startsWith(base) && JSON.stringify(x.value) === JSON.stringify(head.value));
  if (!c) return String(head.value);
  return c.path.endsWith("/removed") ? `removed it (${c.value})` : `${field(c.path).label} ${show(c.path, c.value)}`;
}

// ---------- check and finish ----------

function finishScreen() {
  const c = S.chart;
  if (finished()) {
    const late = c.late_entries.filter((l) => l.decision !== "same_as_chart");
    const word = { waiting: "Waiting for a decision", accepted: "Added to the chart", left_out: "Left out of the chart, and kept in the history" };
    return `<h1>Finished chart</h1>
      ${c.missing_events.length ? `<p class="bar warn">${c.missing_events.length} entries that belong to this chart have not reached this tablet yet.</p>` : ""}
      ${late.length ? `<h2>Entries that are not part of the finished chart</h2><ul class="items">${late.map((l) => `<li class="card pad" data-k="${esc(l.event_id)}"><p><strong>${esc(l.user_name)}</strong>, entered ${esc(dayAndClock(l.made_at))}</p><dl>${l.changes.map((x) => `<div><dt>${esc(x.label)}</dt><dd>${esc(x.to === null ? "Blank" : show(x.path, x.to))}${x.from !== null ? ` <span class="mute">(the chart says ${esc(show(x.path, x.from))})</span>` : ""}</dd></div>`).join("")}</dl>${l.decision === "waiting" ? `<div class="row"><button class="plain" data-do="settle" data-id="${esc(l.event_id)}" data-yes="1">Add to the chart</button><button class="plain" data-do="settle" data-id="${esc(l.event_id)}">Leave out</button></div>` : `<p class="mute">${word[l.decision]}</p>`}</li>`).join("")}</ul>` : ""}
      <h2>Corrections</h2>${c.amendments.length ? `<ul class="items">${c.amendments.slice().reverse().map((a) => `<li class="card pad" data-k="${esc(a.event_id)}"><p><strong>${esc(a.user_name)}</strong>, ${esc(dayAndClock(a.made_at))}</p><p>Reason: ${esc(a.reason)}</p>${a.changes.map((x) => `<p>${esc(x.label)}: <s>${esc(x.from === null ? "Blank" : show(x.path, x.from))}</s> ${esc(x.to === null ? "Blank" : show(x.path, x.to))}</p>`).join("")}</li>`).join("")}</ul>` : `<p class="mute">None.</p>`}
      <h2>What was left open at closing</h2>${c.closing.answers.length ? `<dl class="answers">${c.closing.answers.map((a) => `<div><dt>${esc(a.question)}</dt><dd>${esc(a.answer)}</dd></div>`).join("")}</dl>` : `<p class="mute">Nothing.</p>`}`;
  }
  const todo = c.questions.filter((q) => !answerTo(q.question_id)).length;
  const q = (x, must) => { const a = answerTo(x.question_id), p = `answer:${x.question_id}`; return `<li class="card pad q ${must ? "needed" : ""}" data-k="${esc(x.question_id)}"><p>${esc(x.question)}</p><div class="row"><button class="plain" data-do="goto" data-id="${esc(x.paths[0])}">Go to it</button>${must ? "" : `<label class="f grow">Or leave it, and say why<input data-answer="${esc(p)}" autocomplete="off" maxlength="1000" value="${esc(a)}"></label>`}</div></li>`; };
  return `<h1>Check and finish</h1>
    ${c.needed_to_close.length ? `<h2>Needed before the chart can be finished</h2><ul class="items">${c.needed_to_close.map((x) => q(x, true)).join("")}</ul>` : ""}
    ${c.questions.length ? `<h2>Blank, or not matching</h2><p class="mute">Fill in what you know. If something is not known or did not happen, say so in your own words.</p><ul class="items">${c.questions.map((x) => q(x)).join("")}</ul>` : `<p>Nothing is blank or mismatched.</p>`}
    <div class="closing"><button class="main big" data-do="finish" ${c.needed_to_close.length || todo ? "disabled" : ""}>Finish and lock the chart</button>
    <p class="mute">${c.needed_to_close.length ? "" : todo ? `${todo === 1 ? "1 question is" : `${todo} questions are`} still open.` : "After this, every change is kept as a correction with your name, the time and a reason."}</p></div>`;
}

const answerTo = (id) => S.drafts.get(`answer:${id}`)?.text?.trim() || "";
document.addEventListener("input", (e) => {
  const path = e.target.dataset?.answer;
  if (!path) return;
  const d = { key: key(), path, text: e.target.value, user_id: S.me.user_id };
  S.drafts.set(path, d);
  db.saveDraft(d);
  draw();
});

function historyScreen() {
  const what = { edit: "Entered", close: "Finished the chart", amend: "Corrected" };
  return `<h1>History</h1><p class="mute">Every entry is kept, including ones that were replaced.</p><ol class="history">${S.recs.slice().reverse().map((r) => `<li data-k="${esc(r.event_id)}"><p><strong>${esc(r.user_name)}</strong> ${what[r.kind]} <span class="mono">${esc(dayAndClock(r.made_at))}</span>${r.waiting === "waiting" ? ` <em class="tag">Not sent yet</em>` : r.waiting === "refused" ? ` <em class="tag bad">Not accepted: ${esc(r.why)}</em>` : ""}</p>${r.reason ? `<p>Reason: ${esc(r.reason)}</p>` : ""}${(r.changes || []).map((c) => `<p class="small">${esc(sectionName(c.path))}: ${esc(c.value === null ? "cleared" : show(c.path, c.value))}</p>`).join("")}</li>`).join("")}</ol>`;
}
const sectionName = (p) => { const f = field(p), s = f.section; return `${s.repeats ? s.item[0].toUpperCase() + s.item.slice(1) : s.label}, ${f.label.toLowerCase()}`; };

// ---------- dialogs ----------

async function choose(path) {
  const f = field(path), many = f.type === "codes", rows = choices(f), on = new Set(many ? val(path) || [] : [val(path)]);
  const got = await sheet(`<div class="sheet picker"><h2>${esc(f.label)}</h2><input type="search" aria-label="Search" placeholder="Search" autocomplete="off"><div class="options" role="listbox" ${many ? 'aria-multiselectable="true"' : ""}></div><div class="row end"><button type="button" class="plain" data-cancel>Cancel</button><button type="button" class="plain" data-clear>Clear</button>${many ? `<button type="button" class="main" data-ok>Done</button>` : ""}</div></div>`, (d, done) => {
    const list = $(".options", d), box = $("input", d);
    const fill = () => {
      const words = box.value.toLowerCase().split(/\s+/).filter(Boolean);
      let group = "";
      list.innerHTML = rows.filter((r) => words.every((w) => `${r[1]} ${r[2] || ""}`.toLowerCase().includes(w))).map((r) => {
        const g = r[2] && r[2] !== group ? `<h3>${esc(group = r[2])}</h3>` : "";
        return `${g}<button type="button" role="option" aria-selected="${on.has(r[0])}" data-code="${esc(r[0])}">${esc(r[1])}</button>`;
      }).join("") || `<p class="mute">No match.</p>`;
    };
    box.oninput = fill;
    list.onclick = (e) => {
      const b = e.target.closest("[data-code]");
      if (!b) return;
      if (!many) return done([b.dataset.code]);
      if (!on.delete(b.dataset.code)) on.add(b.dataset.code);
      b.setAttribute("aria-selected", on.has(b.dataset.code));
    };
    $("[data-clear]", d).onclick = () => done([]);
    if (many) $("[data-ok]", d).onclick = () => done(rows.map((r) => r[0]).filter((c) => on.has(c)));
    fill();
  });
  if (got) await set([[path, got.length ? (many ? got : got[0]) : null]]);
}

const reasonFor = (title, text, button) => sheet(`<form class="sheet" novalidate><h2>${esc(title)}</h2><p>${esc(text)}</p><label class="f">Reason<textarea name="why" rows="3" maxlength="500"></textarea></label><p class="err" role="alert"></p><div class="row end"><button type="button" class="plain" data-cancel>Cancel</button><button class="main">${esc(button)}</button></div></form>`, (d, done) => {
  $("form", d).onsubmit = (e) => { e.preventDefault(); const w = new FormData(e.target).get("why").trim(); if (w) done(w); else $(".err", d).textContent = "Type a reason."; };
});

async function sign(path) {
  const base = path.slice(0, -8), who = show(`${base}/signer`, val(`${base}/signer`));
  const got = await sheet(`<div class="sheet"><h2>${esc(who || "Signature")}</h2><canvas class="signpad" width="1500" height="500" aria-label="Sign here"></canvas><div class="row end"><button type="button" class="plain" data-cancel>Cancel</button><button type="button" class="plain" data-again>Start over</button><button type="button" class="main" data-ok disabled>Done</button></div></div>`, (d, done) => {
    const c = $("canvas", d), g = c.getContext("2d"), ink = [];
    let line = null;
    g.lineWidth = 7; g.lineCap = g.lineJoin = "round"; g.strokeStyle = getComputedStyle(c).color;
    const at = (e) => { const r = c.getBoundingClientRect(), n = (v) => Math.max(0, Math.min(1000, Math.round(v * 1000))); return [n((e.clientX - r.left) / r.width), n((e.clientY - r.top) / r.height)]; };
    c.onpointerdown = (e) => { c.setPointerCapture(e.pointerId); line = [at(e)]; ink.push(line); g.beginPath(); g.moveTo(line[0][0] * 1.5, line[0][1] / 2); };
    c.onpointermove = (e) => { if (!line) return; const p = at(e), q = line.at(-1); if (Math.abs(p[0] - q[0]) + Math.abs(p[1] - q[1]) < 3) return; line.push(p); g.lineTo(p[0] * 1.5, p[1] / 2); g.stroke(); };
    c.onpointerup = c.onpointercancel = () => { line = null; $("[data-ok]", d).disabled = !ink.some((l) => l.length > 2); };
    $("[data-again]", d).onclick = () => { ink.length = 0; g.clearRect(0, 0, c.width, c.height); $("[data-ok]", d).disabled = true; };
    $("[data-ok]", d).onclick = () => done(ink.filter((l) => l.length > 1).map((l) => l.map((p) => p.join(",")).join(" ")).join(";"));
  });
  if (!got) return;
  const patient = val(`${base}/signer`) === "4512015";
  await set([[path, got], [`${base}/time`, stamp(new Date())], [`${base}/status`, patient ? "4515031" : "4515033"]]);
}

async function addSignature(signer) {
  const base = `signatures/${newItem()}`, c = [[`${base}/signer`, signer]];
  const name = (l, f) => { if (l) c.push([`${base}/last_name`, l]); if (f) c.push([`${base}/first_name`, f]); };
  if (signer === "4512015") name(val("patient/last_name"), val("patient/first_name"));
  if (signer === "4512003") { const m = S.agency.crew.find((x) => x.user_id === S.me.user_id); c.push([`${base}/user_id`, S.me.user_id]); name(m.last_name, m.first_name); }
  await set(c);
  S.open.clear(); S.open.add(base);
}

async function menu() {
  const got = await sheet(`<div class="sheet"><h2>${esc(S.me.name)}</h2><p>${esc(S.agency.name)}, ${esc(S.me.user_id)}</p><div class="stack"><button class="plain" data-v="lock">Lock, or switch person</button><button class="plain" data-v="dark">${dark() ? "Use the light screen" : "Use the dark screen"}</button><button class="plain" data-v="send">Send and check now</button></div><p class="mute small">${status.at ? `Last reached the server at ${status.at.toTimeString().slice(0, 5)}.` : "Has not reached the server since opening."} App ${S.offlineReady ? "works" : "is not ready to work"} without internet.</p></div>`, (d, done) => { d.querySelectorAll("[data-v]").forEach((b) => (b.onclick = () => done(b.dataset.v))); });
  if (got === "lock") await lock();
  if (got === "send") syncSoon(0);
  if (got === "dark") { const t = dark() ? "light" : "dark"; document.documentElement.dataset.theme = t; await db.setMeta("theme", t); }
}
const dark = () => { const t = document.documentElement.dataset.theme; return t ? t === "dark" : matchMedia("(prefers-color-scheme: dark)").matches; };

async function trouble() {
  const bad = (await db.outbox()).filter((x) => x.state === "refused");
  await sheet(`<div class="sheet"><h2>Entries that have not gone through</h2>${status.needSignIn.length ? `<p>These people need to sign in on this tablet, with a connection, so their entries can be sent: ${esc(status.needSignIn.join(", "))}.</p>` : ""}${bad.map((x) => `<p><strong>${esc(x.event.trip_id)}</strong>, ${esc(x.user_name)}, ${esc(dayAndClock(x.event.made_at))}: ${esc(x.reason)}</p>`).join("")}<p>Nothing is lost. They are kept on this tablet${bad.length ? " and a copy is on the server for support to look at" : ""}.</p><div class="row end"><button class="main" data-cancel>Close</button></div></div>`);
}

// ---------- what the buttons do ----------

const DO = {
  pick: (d) => { S.pick = d.id; S.signError = ""; },
  charts: goCharts,
  menu, trouble,
  new: () => newChart(),
  join: joinChart,
  open: (d) => openChart(d.id),
  follow: (d) => follow(d.id),
  tab: async (d) => { S.tab = d.id; S.open.clear(); await db.setMeta("open_trip", { ...S.trip, tab: d.id }); scrollTo(0, 0); requestAnimationFrame(() => { const m = $(".chart > main"); if (m) m.scrollTop = 0; }); },
  toggle: (d) => { if (!S.open.delete(d.id)) { S.open.clear(); S.open.add(d.id); } },
  now: async (d) => { pending.delete(d.id); await set([[d.id, stamp(new Date())]]); },
  seg: async (d) => set([[d.path, val(d.path) === d.id ? null : d.id]]),
  choose: (d) => choose(d.path),
  sign: (d) => sign(d.id),
  add: async (d) => {
    const s = section(d.id), base = `${d.id}/${newItem()}`, c = [];
    if (s.fields.some((f) => f.key === "time")) c.push([`${base}/time`, stamp(new Date())]);
    if (s.fields.some((f) => f.key === "before_arrival")) c.push([`${base}/before_arrival`, "9923001"]);
    if (s.fields.some((f) => f.key === "by")) c.push([`${base}/by`, S.me.user_id]);
    if (d.id === "crew") {
      const left = S.agency.crew.filter((m) => !itemsOf("crew").some((i) => val(`crew/${i}/user_id`) === m.user_id));
      const who = await sheet(`<div class="sheet"><h2>Add a crew member</h2><div class="stack">${left.map((m) => `<button class="plain" data-v="${esc(m.user_id)}">${esc(m.first_name)} ${esc(m.last_name)}</button>`).join("") || "<p>Everyone is already listed.</p>"}</div></div>`, (el, done) => el.querySelectorAll("[data-v]").forEach((b) => (b.onclick = () => done(b.dataset.v))));
      if (!who) return;
      c.push([`${base}/user_id`, who], ...fillIn(`${base}/user_id`, who));
    }
    await set(c);
    S.open.clear(); S.open.add(base);
  },
  addSign: (d) => addSignature(d.id),
  remove: async (d) => {
    const s = section(d.id.split("/")[0]);
    if (S.correcting && !S.chart.items[s.key]?.includes(d.id.split("/")[1])) { for (const p of [...S.drafts.keys()]) if (p.startsWith(d.id + "/")) await forget(p); return; }
    const why = await reasonFor(`Remove this ${s.item}?`, "It stays in the history.", "Remove");
    if (why) await set([[`${d.id}/removed`, why]]);
  },
  putBack: async (d) => {
    if (finished()) return set([[`${d.id}/removed`, null]]);
    await record({ kind: "edit", changes: [{ path: `${d.id}/removed`, value: null, replaces: seen(`${d.id}/removed`) }] });
  },
  keep: async (d) => { const h = S.chart.conflicts.find((c) => c.path === d.path).versions.find((v) => v.event_id === d.id); await set([[d.path, h.value]]); },
  keepBoth: async (d) => { const c = S.chart.conflicts.find((x) => x.path === d.path); await set([[d.path, [...new Set(c.versions.map((h) => h.value).filter(Boolean))].join("\n\n")]]); },
  goto: async (d) => { const p = d.id.split("/"); await DO.tab({ id: p[0] }); if (p.length === 3) S.open.add(`${p[0]}/${p[1]}`); draw(); setTimeout(() => { const el = document.getElementById(`i-${d.id.replaceAll("/", "-")}`) || $(`[data-path="${CSS.escape(d.id)}"]`); if (!el) return; el.closest("details")?.setAttribute("open", ""); el.scrollIntoView({ block: "center" }); el.focus(); }, 60); },
  finish: async () => {
    await reload();
    const c = S.chart, answers = c.questions.map((q) => ({ question_id: q.question_id, question: q.question, answer: answerTo(q.question_id) }));
    if (c.needed_to_close.length || answers.some((a) => !a.answer) || c.status === "finished") return;
    const ok = await sheet(`<div class="sheet"><h2>Finish and lock this chart?</h2><p>${esc(title(c.values))}</p><p>You can still correct it later. Each correction shows your name, the time and a reason next to the original.</p><div class="row end"><button class="plain" data-cancel>Not yet</button><button class="main" data-ok>Finish and lock</button></div></div>`, (d, done) => { $("[data-ok]", d).onclick = () => done(true); });
    if (!ok) return;
    await record({ kind: "close", includes: S.recs.filter((r) => r.kind === "edit").map((r) => r.event_id), answers });
    for (const p of [...S.drafts.keys()]) if (p.startsWith("answer:")) await forget(p);
  },
  correct: () => { S.correcting = true; if (S.tab === "finish" || S.tab === "history") S.tab = "trip"; },
  dropFixes: async () => { for (const [p, d] of [...S.drafts]) if (d.fix) await forget(p); S.correcting = false; },
  saveFixes: async () => {
    const fixes = [...S.drafts.values()].filter((d) => d.fix);
    if (!fixes.length) return;
    const why = await reasonFor("Save corrections", fixes.map((d) => sectionName(d.path)).join(". ") + ".", "Save corrections");
    if (!why) return;
    await record({ kind: "amend", reason: why, changes: fixes.map((d) => ({ path: d.path, value: d.value, replaces: seen(d.path) })) });
    S.correcting = false;
  },
  settle: async (d) => {
    const l = S.chart.late_entries.find((x) => x.event_id === d.id);
    const why = await reasonFor(d.yes ? "Add this entry to the chart" : "Leave this entry out", d.yes ? "The chart will show the earlier value too." : "The entry stays in the history.", d.yes ? "Add it" : "Leave it out");
    if (why) await record({ kind: "amend", reason: why, settles: [l.event_id], changes: d.yes ? l.changes.map((c) => ({ path: c.path, value: c.to, replaces: seen(c.path) })) : [] });
  },
};

document.addEventListener("click", (e) => {
  const b = e.target.closest("[data-do]");
  if (!b || b.disabled) return;
  const d = { ...b.dataset };
  next(async () => {
    await flush();
    await DO[d.do](d);
    draw();
  });
});

document.addEventListener("change", (e) => {
  const p = e.target.dataset?.path;
  if (!p || e.target.nodeName !== "SELECT") return;
  const v = e.target.value || null;
  next(async () => { await set([[p, v], ...fillIn(p, v)]); draw(); });
});

document.addEventListener("submit", (e) => {
  if (e.target.id !== "signin") return;
  e.preventDefault();
  const f = new FormData(e.target);
  S.signing = true; S.signError = "";
  draw();
  next(async () => {
    try { await signIn(S.pick || f.get("user") || "", f.get("pin")); e.target.reset(); } catch (x) { S.signError = x.message; }
    S.signing = false;
    draw();
  });
});

start().catch((e) => { console.error(e); app.innerHTML = `<main class="signin"><h1>The app could not open</h1><p>${esc(e.message)}</p><p>Nothing saved on this tablet has been removed.</p></main>`; });
globalThis.charting = { state: S, status }; // for the tests
