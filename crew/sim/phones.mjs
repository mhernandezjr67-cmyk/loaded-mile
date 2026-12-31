// The 30-day test. Every crew member has a phone running the real phone code
// (../web/phone.js) against the real crew server and the real dispatch part.
// Phones lose signal, lose answers, run out of battery, show the wrong time,
// and two of them ride on every trip. At the end an independent check compares
// what crews really pressed with what the server and dispatch hold.
//
//   node phones.mjs [days] [seed] [report.json]
import { spawn } from "node:child_process";
import { writeFileSync } from "node:fs";
import { Phone, STEPS, UNDO_MS } from "../web/phone.js";

const DAYS = +(process.argv[2] || 30), SEED = +(process.argv[3] || 1), OUT = process.argv[4];
const STEP = 60, T0 = Date.parse("2027-03-01T00:00:00-06:00");
let seed = SEED * 2654435761 >>> 0;
const rnd = () => { seed = (seed + 0x6d2b79f5) | 0; let t = Math.imul(seed ^ (seed >>> 15), 1 | seed); t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t; return ((t ^ (t >>> 14)) >>> 0) / 4294967296; };
const chance = (p) => rnd() < p, pick = (l) => l[Math.floor(rnd() * l.length)], between = (a, b) => a + rnd() * (b - a);
let ids = 0;
const uuid = () => { const h = (++ids).toString(16).padStart(12, "0"); return `${(SEED + 0x10000000).toString(16)}-0000-4000-8000-${h}`; };

const host = spawn(process.env.SIM || "./sim", ["-seed", SEED], { stdio: ["ignore", "pipe", "inherit"] });
process.on("exit", () => host.kill());
const URL_ = await new Promise((ok, no) => { host.stdout.on("data", (b) => { const m = /READY (\S+)/.exec(b); if (m) ok(m[1]); }); host.on("exit", no); });
const post = async (path, body, token) => {
  const r = await fetch(URL_ + path, { method: "POST", body: JSON.stringify(body), headers: token ? { Authorization: `Bearer ${token}` } : {} });
  const v = await r.json();
  if (!r.ok) throw Object.assign(new Error(v.error?.message || v.error || r.status), { status: r.status, code: v.error?.code });
  return v;
};
const sql = (q) => post("/sim/query", { SQL: q });

let now = T0;
const counts = {}, count = (k, n = 1) => (counts[k] = (counts[k] || 0) + n);
const wrong = [], bad = (m) => { if (wrong.length < 60) wrong.push(`${new Date(now).toISOString()} ${m}`); count("RULES_BROKEN"); };
const ledger = []; // what each person really did, and when

// A phone's storage: survives a dead battery, and one commit is all or nothing.
class Disk {
  constructor() { this.d = { meta: {}, queue: new Map(), photos: new Map(), trail: new Map() }; }
  async load() { return structuredClone({ meta: this.d.meta, queue: [...this.d.queue.values()], photos: [...this.d.photos.values()], trail: [...this.d.trail.values()] }); }
  async commit(changes) {
    for (const { t, k, v } of structuredClone(changes)) {
      if (t === "meta") { if (v === undefined) delete this.d.meta[k]; else this.d.meta[k] = v; } else if (v === undefined) this.d[t].delete(k); else this.d[t].set(k, v);
    }
  }
}

class Handset {
  constructor(staff) {
    this.staff = staff;
    this.disk = new Disk();
    this.err = chance(0.3) ? between(-90, 90) * 60000 : between(-20, 20) * 1000; // how wrong its clock is
    this.drift = between(-3e-6, 3e-6);
    this.signal = true; this.until = 0; this.deadUntil = 0; this.nextSync = 0;
    this.lost = 0; this.flaky = chance(0.3) ? 0.15 : 0.02;
    this.tampered = null;
  }
  wall() { return now + this.err + (now - T0) * this.drift; }
  async boot() {
    this.up = now;
    this.p = new Phone({ store: this.disk, now: () => this.wall(), mono: () => now - this.up, id: uuid, send: (...a) => this.send(...a) });
    await this.p.open();
    count("phone_starts");
  }
  async send(method, path, body, token) {
    if (!this.signal || chance(this.flaky)) { count("requests_lost_on_the_way"); throw new Error("no signal"); }
    const r = await fetch(URL_ + path, { method, body: body === undefined ? undefined : body instanceof Uint8Array ? body : JSON.stringify(body), headers: token ? { Authorization: `Bearer ${token}` } : {} });
    const v = await r.json();
    if (chance(this.flaky)) { count("answers_lost_on_the_way"); throw new Error("no signal"); }
    if (!r.ok) throw Object.assign(new Error(v.error.message), { status: r.status, code: v.error.code });
    count("requests");
    return v;
  }
  async life(onShift) {
    if (now >= this.until) { this.signal = this.signal ? chance(0.6) : true; this.until = now + (this.signal ? between(10, 240) : pick([3, 8, 20, 45, 150]) * between(0.5, 1.5)) * 60000; if (!this.signal) count("signal_losses"); }
    if (this.deadUntil) { if (now < this.deadUntil) return false; this.deadUntil = 0; await this.boot(); }
    if (onShift && chance(0.0006)) { // the battery dies this instant
      count("dead_batteries"); if (this.p.queue.length) count("dead_batteries_with_unsent_entries");
      this.deadUntil = now + pick([2, 10, 45, 120]) * 60000;
      if (this.tampered && this.p.queue.length) for (const q of this.p.queue) this.unsure?.add(q.action.action_id);
      return false;
    }
    if (chance(0.00004)) { this.err += between(-180, 180) * 60000; count("clocks_changed_by_hand"); this.tampered = now; (this.unsure ||= new Set()); }
    if (this.p.needSignIn || !this.p.token) { try { await this.p.signIn(this.staff, "246810"); this.p.needSignIn = false; } catch (e) { if (e.status) throw e; return true; } }
    return true;
  }
  async sync() {
    const p = this.p;
    if (now < this.nextSync && !p.queue.length && !p.emergency()) return;
    const before = p.stuck.length, ok = await p.sync();
    if (ok) { this.nextSync = now + (p.view().shift?.on ? between(1, 6) : between(20, 60)) * 60000; if (!p.queue.length) this.tampered = null; }
    else if (p.trouble) bad(`${this.staff}: the server answered: ${p.trouble}`);
    for (const s of p.stuck.slice(before)) count(`refused_${s.kind}`);
  }
}

const setup = await sql(`SELECT s.staff_id, s.agency_id, s.role FROM staff s WHERE active`);
const phones = new Map();
for (const s of setup.filter((x) => x.role === "crew")) phones.set(s.staff_id, new Handset(s.staff_id));
for (const h of phones.values()) await h.boot();
const desks = {};
for (const a of ["CEDAR", "MESA"]) desks[`AGY-${a}`] = await post("/api/v1/sign-in", { staff_id: `DSP-${a}-1`, pin: "246810" });

const units = new Map(); // shift -> what the vehicle and crew are really doing
const odo = new Map();
const meter = (u) => (odo.has(u.vehicle_id) || odo.set(u.vehicle_id, Math.floor(between(200000, 900000))), odo.get(u.vehicle_id));
const away = { until: 0 };
let shifts = [];

function press(h, kind, extra = {}) {
  const q = h.p.queue.at(-1);
  ledger.push({ id: q.action.action_id, staff: h.staff, kind, at: now, ...extra });
  // A clock changed by hand and then a dead battery before the next signal cannot be put right by anyone.
  if (h.tampered) (h.unsure ||= new Set()).add(q.action.action_id);
  count(`pressed_${kind}`);
}

async function drive(u, crew) {
  const s = (units.has(u.shift_id) || units.set(u.shift_id, { trip: null, phase: 0, due: 0 }), units.get(u.shift_id));
  const live = crew.filter((h) => !h.deadUntil && h.p.view().shift?.shift_id === u.shift_id && h.p.view().shift.on);
  if (!live.length) return;
  if (!s.trip) {
    const lead = pick(live), c = lead.p.view().current;
    if (!c || c.place !== 1 || c.hidden) {
      if (c && c.place > 1 && c.place < 6 && !c.hidden) { s.trip = c.trip_id; s.phase = c.place - 1; s.due = now + 5 * 60000; } // this crew finishes what its phones say was started
      return;
    }
    if (c.must_answer && chance(0.6)) { await lead.p.record("got_it", { trip_id: c.trip_id, shift_id: u.shift_id }); press(lead, "got_it"); }
    if (!c.emergency && now < Date.parse(c.pickup_at) - 25 * 60000) return;
    s.trip = c.trip_id; s.phase = 0; s.due = now;
  }
  if (now < s.due) return;
  // Somebody presses; now and then the partner does too.
  const who = [pick(live)];
  if (live.length > 1 && chance(0.15)) { who.push(live.find((h) => h !== who[0])); count("both_partners_pressed"); }
  let done = false, seen = false, slipped = null;
  for (const h of who) {
    for (let tries = 0; tries < 5; tries++) {
      const t = h.p.view().trips.find((x) => x.trip_id === s.trip);
      if (!t || t.hidden && t.status !== "completed") break;
      seen = true;
      if (t.place - 1 > s.phase) { done = true; break; } // this phone already shows the step as done
      const step = STEPS[t.place - 1];
      let reading = null, note = "";
      if (step === "transporting" || step === "arrived") {
        meter(u);
        if (step === "arrived" && s.drove !== s.trip) { odo.set(u.vehicle_id, odo.get(u.vehicle_id) + Math.floor(between(12, 260))); s.drove = s.trip; }
        reading = odo.get(u.vehicle_id);
        if (chance(0.03)) { reading = null; note = "unreadable"; }
      }
      if (reading !== null && chance(0.04)) { // a slip of the finger
        const slip = pick([Math.floor(reading / 10), reading * 10 + 3, reading - 4000, reading + 90000]);
        if (h.p.lastOdometer() === null) count("odometer_slips_with_nothing_to_compare"); // rare: no reading of this vehicle was ever seen
        else if (!(slipped = await h.p.step(s.trip, { odometer: slip })).step) count(slipped.problem ? "odometer_slips_caught_on_the_phone" : "odometer_slips_on_a_step_not_open");
        else { bad(`the phone took the odometer slip ${slip} for ${reading}`); }
      }
      let r = await h.p.step(s.trip, { odometer: reading, note });
      if (r.problem) { count("odometer_confirmed_as_really_so"); r = await h.p.step(s.trip, { odometer: reading, note: "checked" }); }
      if (!r.step) break;
      press(h, "step", { trip: s.trip, shift: u.shift_id, step: r.step, reading: note ? null : reading });
      if (chance(0.03) && await h.p.undo()) { ledger.pop(); count("pressed_step", -1); count("taken_back_in_time"); continue; }
      if (r.step === STEPS[s.phase]) { done = true; break; }
    }
  }
  if (done) { s.phase++; s.due = now + between(6, 28) * 60000; if (s.phase === 5) { count("trips_finished_by_crews"); s.trip = null; s.due = now + 2 * 60000; } }
  else if (!seen) { s.trip = null; count("trip_gone_from_the_phone"); } // cancelled, or given to another unit
}

const jpeg = new Uint8Array(400).fill(7); jpeg.set([0xff, 0xd8, 0xff]);
const did = new Set();
async function people(u, crew) {
  for (const h of crew) {
    if (h.deadUntil) continue;
    const p = h.p, v = p.view(), key = `${h.staff}|${u.shift_id}`;
    if (v.shift?.shift_id !== u.shift_id) continue;
    if (!v.shift.in_at && !did.has(`in${key}`) && now >= Date.parse(u.start_at) - 10 * 60000 && chance(0.2)) {
      did.add(`in${key}`);
      await p.record("clock_in", { shift_id: u.shift_id }); press(h, "clock_in", { shift: u.shift_id });
    }
    if (v.shift.on && !v.shift.checked_by && !did.has(`check${u.shift_id}`) && chance(0.3)) {
      did.add(`check${u.shift_id}`);
      const broken = chance(0.06), photos = chance(0.3) ? [{ photo_id: uuid(), jpeg }] : [];
      await p.record("check", { shift_id: u.shift_id, vehicle_id: u.vehicle_id, odometer_tenths: meter(u), items: p.day.check_items.map((c, i) => ({ key: c.key, state: broken && i === 7 ? "problem" : "ok", note: broken && i === 7 ? "Dent in the door" : "" })), photo_ids: photos.map((x) => x.photo_id) }, { photos });
      press(h, "check"); count("photos_taken", photos.length);
      photos.forEach((x) => photoLedger.push(x.photo_id));
    }
    if (v.shift.on) {
      const s = units.get(u.shift_id);
      await p.fix({ lat: 31.45 + rnd() * 0.2, lon: -98.2 + rnd() * 0.2, speed_mph: s?.phase % 2 ? 35 : 0 });
      if (chance(0.0008)) { await p.record("message", { text: `Sample message ${ids}` }); press(h, "message"); }
      if (chance(0.00005)) { await p.record("breakdown", { shift_id: u.shift_id, trip_id: s?.trip || "", what: "Flat tire", can_drive: false, patient_aboard: s?.phase === 3, odometer_tenths: null, lat: null, lon: null, photo_ids: [] }); press(h, "breakdown"); }
      if (chance(0.00015) && !p.emergency()) { await p.record("emergency", { shift_id: u.shift_id, trip_id: s?.trip || "", lat: 31.4, lon: -98.2 }); press(h, "emergency"); }
      if (now >= Date.parse(u.end_at) && !s?.trip && !v.trips.some((t) => t.place > 1 && t.place < 6) && !did.has(`out${key}`) && chance(0.15)) { did.add(`out${key}`); await p.record("clock_out", { shift_id: u.shift_id }); press(h, "clock_out", { shift: u.shift_id }); }
      const e = p.emergency();
      if (e?.state === "answered" && chance(0.2)) { await p.record("emergency_over", { emergency_id: e.id }); press(h, "emergency_over"); }
    }
  }
}
const photoLedger = [];

async function offShift() {
  for (const h of phones.values()) {
    if (h.deadUntil || !h.p.day || !chance(0.00006)) continue;
    const next = h.p.day.next_shifts[0], open = h.p.day.open_shifts[0];
    if (next && chance(0.5)) { await h.p.record("sick", { shift_id: next.shift_id }); press(h, "sick"); } else if (open) { await h.p.record("shift_request", { shift_id: open.shift_id }); press(h, "shift_request"); }
  }
}

const spent = {}; const timed = async (k, f) => { const t = performance.now(); const v = await f(); spent[k] = Math.round((spent[k] || 0) + performance.now() - t); return v; };
const alarm = new Map();
async function desk() {
  for (const [agency, d] of Object.entries(desks)) {
    const get = async () => { const r = await fetch(`${URL_}/api/v1/desk`, { headers: { Authorization: `Bearer ${d.token}` } }); return { ok: r.ok, status: r.status, v: await r.json() }; };
    const r = await get(), v = r.v;
    if (!r.ok) { bad(`the desk got ${r.status} ${JSON.stringify(v)}`); continue; }
    for (const e of v.emergencies.filter((x) => !x.acked_at)) {
      if (!alarm.has(e.emergency_id)) alarm.set(e.emergency_id, now + pick([0, 0, 1, 4]) * 60000);
      if (now - Date.parse(e.received_at) > 90000 && !e.unanswered) bad(`the desk does not say that ${e.emergency_id} is unanswered`);
      if (now >= alarm.get(e.emergency_id)) { await post(`/api/v1/desk/emergencies/${e.emergency_id}/answer`, {}, d.token); count("alarms_answered"); }
    }
    for (const i of v.items.filter((x) => !x.closed_at)) {
      if (now - Date.parse(i.opened_at) < 4 * 60000 && !i.urgent) continue;
      const yes = i.kind === "check" ? false : chance(0.9);
      try { await post(`/api/v1/desk/items/${i.item_id}`, { yes, note: "" }, d.token); count(`decided_${i.kind}_${yes ? "yes" : "no"}`); }
      catch (e) { count(`desk_told_no_${e.code}`); if (e.code !== "dispatch_away") await post(`/api/v1/desk/items/${i.item_id}`, { yes: false, note: "" }, d.token); }
    }
  }
}

const end = T0 + DAYS * 86400e3, stop = end + 10 * 3600e3;
let host_errors = [];
const began = Date.now();
for (let n = 0; now < stop; n++) {
  now += STEP * 1000;
  if (now > away.until && chance(0.00012)) { away.until = now + between(3, 45) * 60000; count("dispatch_switched_off"); }
  const r = await timed("programs", () => post("/sim/step", { seconds: STEP, away: now < away.until, book: now < end }));
  if (Date.parse(r.now) !== now) bad("the clocks of the test do not agree");
  for (const e of (r.errors || []).slice(host_errors.length)) console.log(`${r.now}: the programs reported: ${e}`);
  host_errors = r.errors || []; Object.assign(counts, r.counts);
  if (n % 5 === 0) shifts = await sql(`SELECT h.shift_id, h.agency_id, h.vehicle_id, h.start_at, h.end_at, (SELECT json_agg(staff_id ORDER BY staff_id) FROM shift_crew c WHERE c.shift_id=h.shift_id AND active) AS crew FROM shifts h WHERE status='ready' AND start_at < to_timestamp(${now / 1000}) + interval '15 minutes' AND end_at > to_timestamp(${now / 1000}) - interval '6 hours' ORDER BY shift_id`);
  const on = new Set(shifts.flatMap((s) => s.crew || []));
  for (const h of phones.values()) await h.life(on.has(h.staff));
  for (const u of shifts) {
    const crew = (u.crew || []).map((s) => phones.get(s));
    await people(u, crew);
    await drive(u, crew);
  }
  await offShift();
  await timed("phones", () => Promise.all([...phones.values()].filter((h) => !h.deadUntil).map((h) => h.sync())));
  await timed("desk", desk);
  if (n % 1440 === 1439) console.log(`day ${(n + 1) / 1440}: ${counts.trips_finished_by_crews || 0} trips, ${counts.RULES_BROKEN || 0} rules broken, ${host_errors.length} errors, ${Math.round((Date.now() - began) / 1000)} s`, JSON.stringify(spent), wrong.slice(0, 6).join("\n"));
}
// Everyone gets a signal and a charged battery, and everything must come home.
for (let i = 0; i < 6; i++) {
  now += STEP * 1000;
  await post("/sim/step", { seconds: STEP });
  for (const h of phones.values()) { if (h.deadUntil) { h.deadUntil = 0; await h.boot(); } h.signal = true; h.until = Infinity; h.flaky = 0; h.nextSync = 0; await h.sync(); }
}

// ---------- the check, from the ledger and the databases only ----------
const key = (x) => x.id || x.action_id;
const kept = new Map((await sql(`SELECT action_id, staff_id, kind, at, received_at, state, detail, seq, n, phone_id, body FROM crew.actions`)).map((a) => [a.action_id, a]));
const unsure = new Set([...phones.values()].flatMap((h) => [...(h.unsure || [])]));
for (const h of phones.values()) { if (h.p.queue.length) bad(`${h.staff} still has ${h.p.queue.length} unsent entries`); if (h.p.photos.length) bad(`${h.staff} still has photos`); }
if (kept.size !== ledger.length) bad(`${ledger.length} presses and ${kept.size} entries kept`);
let worst = 0;
for (const l of ledger) {
  const a = kept.get(l.id);
  if (!a) { bad(`lost: ${l.staff} ${l.kind}`); continue; }
  if (a.staff_id !== l.staff || a.kind !== l.kind) bad(`changed: ${l.id}`);
  const off = Math.abs(Date.parse(a.at) - l.at) / 1000;
  if (unsure.has(l.id)) { if (off > 90) count("times_wrong_after_a_clock_change"); } else { worst = Math.max(worst, off); if (off > 90) bad(`${l.kind} by ${l.staff} is ${Math.round(off)} seconds off`); }
}
// In order for each phone, apart from emergencies, which jump the line.
const lines = new Map();
for (const a of [...kept.values()].sort((x, y) => x.seq - y.seq)) if (a.kind !== "emergency") { const k = a.phone_id; if (lines.get(k) >= a.n) bad(`out of order: ${a.staff_id} ${a.kind}`); lines.set(k, a.n); }
const steps = await sql(`SELECT trip_id, shift_id, step, idx, at, action_id, odometer_tenths, odometer_note, state, detail FROM crew.steps ORDER BY trip_id, shift_id, idx`);
const pressed = new Map();
for (const l of ledger.filter((x) => x.kind === "step")) { const k = `${l.trip}|${l.shift}|${l.step}`; if (!pressed.has(k)) pressed.set(k, []); pressed.get(k).push(l); }
if (steps.length !== pressed.size) bad(`${pressed.size} different steps pressed, ${steps.length} kept`);
const events = await sql(`SELECT subject_id AS trip_id, kind, actor, at FROM events WHERE kind IN ('enroute','on_scene','transporting','arrived','completed') ORDER BY event_id`).catch((e) => { bad(`dispatch log: ${e.message}`); return []; });
const log = new Map();
for (const e of events) { if (!log.has(e.trip_id)) log.set(e.trip_id, []); log.get(e.trip_id).push(e.kind); }
const flagged = new Set((await sql(`SELECT key FROM crew.items WHERE kind='step'`)).map((i) => i.key));
for (const s of steps) {
  count(`steps_${s.state}`);
  const k = `${s.trip_id}|${s.shift_id}|${s.step}`;
  if (!pressed.has(k)) { bad(`a step nobody pressed: ${k}`); continue; }
  if (s.state === "sent" && !log.get(s.trip_id)?.includes(s.step)) bad(`marked sent, but dispatch never logged it: ${k}`);
  if (s.state !== "sent") { count(`why_${s.detail}`); if (!flagged.has(k)) bad(`${s.state} and no dispatcher was told: ${k} ${s.detail}`); }
  if (s.odometer_tenths !== null && !pressed.get(k).some((l) => l.reading === s.odometer_tenths)) bad(`a reading nobody gave: ${k}`);
}
// Dispatch must have each step once and in order, unless the trip went to a second unit.
const legs = new Map((await sql(`SELECT trip_id, count(DISTINCT shift_id)::int AS n FROM crew.steps GROUP BY 1`)).map((x) => [x.trip_id, x.n]));
for (const [trip, list] of log) {
  let last = -1;
  for (const e of list) { const i = STEPS.indexOf(e); if (i !== last + 1) { if (legs.get(trip) > 1 && i === 0) { count("trips_finished_by_a_second_unit"); } else bad(`dispatch's log for ${trip} is out of order: ${list}`); } last = i; }
}
const got = new Set((await sql(`SELECT photo_id FROM crew.photos`)).map((x) => x.photo_id));
for (const p of photoLedger) if (!got.has(p)) bad(`photo lost: ${p}`);
const spy = await sql(`SELECT count(*)::int AS n FROM crew.positions p WHERE NOT EXISTS (SELECT 1 FROM crew.clock c WHERE c.shift_id=p.shift_id AND c.staff_id=p.staff_id AND p.at>=c.in_at AND (c.out_at IS NULL OR p.at<=c.out_at + interval '1 minute'))`);
if (spy[0].n) bad(`${spy[0].n} positions from outside working time`);
const names = await sql(`SELECT count(*)::int AS n FROM crew.outbox o JOIN patients p ON position(split_part(p.name,' ',2) in o.text) > 0`).catch(() => [{ n: 0 }]);
if (names[0].n) bad("a text names a patient");
const outbox = await sql(`SELECT text, count(*)::int AS n FROM crew.outbox GROUP BY 1`);
const items = await sql(`SELECT kind, count(*)::int AS n FROM crew.items GROUP BY 1 ORDER BY 1`);
const trips = await sql(`SELECT status, count(*)::int AS n FROM trips WHERE pickup_at < to_timestamp(${end / 1000}) GROUP BY 1`);
const report = { days: DAYS, seed: SEED, phones: phones.size, presses: ledger.length, worst_time_error_seconds: Math.round(worst), counts: Object.fromEntries(Object.entries(counts).sort()), items, trips, texts_not_sent: outbox, server_errors: host_errors, rules_broken: wrong };
console.log(JSON.stringify(report, null, 1));
if (OUT) writeFileSync(OUT, JSON.stringify(report, null, 1) + "\n");
process.exit(wrong.length || host_errors.length ? 1 : 0);
