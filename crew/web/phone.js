// The crew phone's memory and rules, with no screen in it, so the same code
// runs on the phone and in the 30-day test.
//
// Everything a person does becomes an entry that is saved on the phone first.
// Entries are numbered, sent in order, and kept until the server says it has
// them. Sending one twice is harmless.

export const STEPS = ["enroute", "on_scene", "transporting", "arrived", "completed"];
const ORDER = ["booked", "assigned", ...STEPS];
export const STEP_NAMES = { enroute: "Driving", on_scene: "Arrived", transporting: "Patient loaded", arrived: "At drop-off", completed: "Clear" };
export const UNDO_MS = 6000;

export function uuid() {
  if (globalThis.crypto?.randomUUID) return crypto.randomUUID();
  const b = crypto.getRandomValues(new Uint8Array(16));
  b[6] = (b[6] & 15) | 64; b[8] = (b[8] & 63) | 128;
  const h = [...b].map((x) => x.toString(16).padStart(2, "0")).join("");
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
}

export const miles = (t) => `${Math.floor(t / 10)}.${t % 10}`;

// odometerProblem says why a reading looks wrong, or "". The server uses the same limits.
export function odometerProblem(now, last, loaded, arriving) {
  if (!(now >= 0 && now <= 9999999)) return "it is not a possible reading";
  if (arriving && loaded != null && now < loaded) return `it is lower than when the patient was loaded, ${miles(loaded)}`;
  if (arriving && loaded != null && now - loaded > 3000) return `the trip would be ${miles(now - loaded)} miles`;
  if (last != null && now < last) return `the vehicle's last reading was ${miles(last)}`;
  if (last != null && now - last > 5000) return `it is ${miles(now - last)} miles more than the last reading, ${miles(last)}`;
  return "";
}

async function pinHash(pin, salt) {
  const k = await crypto.subtle.importKey("raw", new TextEncoder().encode(pin), "PBKDF2", false, ["deriveBits"]);
  return new Uint8Array(await crypto.subtle.deriveBits({ name: "PBKDF2", hash: "SHA-256", salt, iterations: 200000 }, k, 256)).join();
}

export class Phone {
  // store: load() and commit(changes), where one commit is all or nothing.
  // send(method, path, body, token, signal): the network. now and mono: the clocks.
  constructor({ store, send, now = () => Date.now(), mono = () => performance.now(), id = uuid, changed = () => {} }) {
    Object.assign(this, { store, send, now, mono, id, changed });
    this.boot = id();
    this.queue = []; this.photos = []; this.trail = []; this.stuck = [];
    this.day = null; this.book = null; this.person = null; this.token = null; this.offset = null; this.synced = null; this.n = 0;
    this.online = null; this.busy = false; this.lastFix = null; this.slowSince = null; this.moving = false; this.passengerUntil = 0;
  }

  async open() {
    const s = await this.store.load();
    this.phone_id = s.meta.phone_id || this.id();
    if (!s.meta.phone_id) await this.store.commit([{ t: "meta", k: "phone_id", v: this.phone_id }]);
    this.queue = s.queue.sort((a, b) => a.n - b.n);
    this.photos = s.photos;
    this.trail = s.trail.flat();
    this.n = Math.max(s.meta.n || 0, ...this.queue.map((q) => q.n));
    for (const k of ["day", "person", "token", "offset", "stuck", "day_at", "pin", "book"]) if (s.meta[k] !== undefined) this[k] = s.meta[k];
    this.stuck ||= [];
    // Patient details do not stay on a phone that has been away from the server for most of a day.
    if (this.day && this.realNow() - this.day_at > 16 * 3600e3) this.day.trips = this.day.trips.map((t) => ({ ...t, hidden: true, patient_name: "", reason: "", needs: "", pickup: { name: "" }, dropoff: { name: "" } }));
  }

  // ---------- what time it really is ----------

  // Phones are often minutes wrong. After any contact with the server the phone
  // knows how wrong, and between contacts it counts on from there.
  realNow() {
    const wall = this.now() + (this.offset || 0);
    if (!this.synced) return wall;
    const counted = this.synced.server + (this.mono() - this.synced.mono);
    // The counter stops while some phones sleep, so it can only fall behind. If
    // the wall clock is the one behind, somebody turned it back.
    return Math.max(wall, counted);
  }

  learnTime(serverTime, sentAt) {
    const m = this.mono(), trip = m - sentAt;
    if (trip > 8000) return; // too slow an answer to set a clock by
    const server = Date.parse(serverTime) + trip / 2, offset = server - this.now();
    const jumped = this.offset !== null && Math.abs(offset - this.offset) > 5000;
    this.offset = offset;
    this.synced = { server, mono: m };
    const changes = [{ t: "meta", k: "offset", v: offset }];
    for (const q of this.queue) {
      // Nothing was known about this phone's clock when the entry was made: now it is.
      if (q.offset === null) q.action.at = new Date(q.wall + offset).toISOString();
      // The clock was changed since the entry was made, in this same run: count back from now instead.
      else if (jumped && q.boot === this.boot && m >= q.mono) q.action.at = new Date(server - (m - q.mono)).toISOString();
      else continue;
      q.offset = offset;
      changes.push({ t: "queue", k: q.n, v: q });
    }
    return this.store.commit(changes);
  }

  // ---------- entries ----------

  async record(kind, body, { hold = 0, photos = [], when = null } = {}) {
    const ago = when === null ? 0 : Math.max(0, this.realNow() - when); // touched a moment ago, saved now
    const n = this.n + 1, wall = this.now() - ago, at = new Date(this.realNow() - ago).toISOString();
    const q = { n, boot: this.boot, mono: this.mono() - ago, wall, offset: this.offset, who: this.person.staff_id, hold: hold ? this.mono() + hold : 0,
      action: { action_id: this.id(), n, kind, at, phone_at: new Date(wall).toISOString(), body } };
    await this.store.commit([{ t: "queue", k: n, v: q }, { t: "meta", k: "n", v: n }, ...photos.map((p) => ({ t: "photos", k: p.photo_id, v: p }))]);
    this.n = n;
    this.queue.push(q);
    this.photos.push(...photos);
    this.changed();
    return q.action.action_id;
  }

  // A press can be taken back for a few seconds. It is saved at once all the
  // same; after a dead battery it simply goes out.
  canUndo() { const q = this.queue.at(-1); return q && q.boot === this.boot && q.hold > this.mono() ? q : null; }
  async undo() {
    const q = this.canUndo();
    if (!q) return false;
    this.queue.pop();
    await this.store.commit([{ t: "queue", k: q.n }]);
    this.changed();
    return true;
  }

  // ---------- the picture on the screen ----------

  waiting(kind) { return this.queue.filter((q) => q.action.kind === kind).map((q) => ({ ...q.action.body, at: q.action.at, id: q.action.action_id })); }

  view() {
    const d = this.day;
    if (!d) return { trips: [], shift: null, current: null };
    const shift = d.shift ? { ...d.shift } : null;
    if (shift) {
      const i = this.waiting("clock_in").find((x) => x.shift_id === shift.shift_id), o = this.waiting("clock_out").find((x) => x.shift_id === shift.shift_id);
      shift.in_at ||= i?.at || null;
      shift.out_at ||= o?.at || null;
      shift.on = !!shift.in_at && !shift.out_at;
      if (this.waiting("check").some((x) => x.shift_id === shift.shift_id)) shift.checked_by ||= "you";
    }
    const local = this.waiting("step"), gotIt = new Set(this.waiting("got_it").map((x) => x.trip_id));
    const trips = d.trips.map((t) => {
      const steps = Object.fromEntries((t.steps || []).filter((s) => s.state !== "refused").map((s) => [s.step, s]));
      for (const s of local) if (s.trip_id === t.trip_id && s.shift_id === shift?.shift_id && !steps[s.step]) steps[s.step] = { ...s, state: "waiting" };
      const far = Math.max(ORDER.indexOf(t.status), ...Object.keys(steps).map((s) => ORDER.indexOf(s)));
      if (far === 6) t = { ...t, hidden: true, patient_name: "", reason: "", needs: "", weight_lb: null };
      return { ...t, done: steps, place: far, status: ORDER[far], next: far >= 1 && far < 6 ? ORDER[far + 1] : null, must_answer: t.must_answer && !gotIt.has(t.trip_id) && far < 2 };
    });
    const current = trips.find((t) => t.place > 1 && t.place < 6) || trips.find((t) => t.emergency && t.place === 1) || trips.find((t) => t.place === 1 && !t.will_call) || null;
    return { trips, shift, current };
  }

  lastOdometer() {
    const local = this.queue.map((q) => q.action).filter((a) => (a.kind === "step" || a.kind === "check") && a.body.odometer_tenths != null).at(-1);
    return local ? local.body.odometer_tenths : this.view().shift?.odometer_tenths ?? null;
  }

  // doubt says why an odometer reading looks wrong, or "".
  doubt(trip_id, reading) {
    const t = this.view().trips.find((x) => x.trip_id === trip_id);
    return odometerProblem(reading, this.lastOdometer(), t?.done.transporting?.odometer_tenths ?? null, t?.next === "arrived");
  }

  // step records the next step of a trip. A reading that looks wrong comes back
  // as {problem}. Saying it again with the note "checked" sends it, and a
  // dispatcher sees both the reading and the doubt.
  async step(trip_id, { odometer = null, note = "", at = null } = {}) {
    const v = this.view(), t = v.trips.find((x) => x.trip_id === trip_id);
    if (!t?.next || !v.shift) return { gone: true };
    if (v.current && v.current.place > 1 && v.current.trip_id !== trip_id) return { busy: true };
    if (odometer !== null) {
      const why = this.doubt(trip_id, odometer);
      if (why && (note !== "checked" || odometer < 0 || odometer > 9999999)) return { problem: why };
    }
    await this.record("step", { trip_id, shift_id: v.shift.shift_id, step: t.next, odometer_tenths: odometer, odometer_note: note }, { hold: UNDO_MS, when: at });
    return { step: t.next };
  }

  emergency() {
    const q = this.waiting("emergency").at(-1), over = new Set(this.waiting("emergency_over").map((x) => x.emergency_id)), e = this.day?.emergency;
    if (q && !over.has(q.id)) return { id: q.id, state: this.realNow() - Date.parse(q.at) > 60000 ? "unanswered" : "sending" };
    if (e && !over.has(e.emergency_id)) return { id: e.emergency_id, by: e.acked_by, at: e.acked_at, state: e.acked_at ? "answered" : e.unanswered || this.realNow() - Date.parse(e.at) > 60000 ? "unanswered" : "sent" };
    return null;
  }

  // ---------- the book of protocols ----------

  // pages gives the book as it counts today, by the agency's own calendar. The phone may have
  // had no signal for days, so a version that was still to come may count by now.
  pages() {
    if (!this.book) return [];
    const today = new Intl.DateTimeFormat("en-CA", { timeZone: this.day?.agency?.timezone, year: "numeric", month: "2-digit", day: "2-digit" }).format(this.realNow());
    return this.book.pages.flatMap((p) => {
      let shown = p.version, next = p.next;
      const asked = next?.must_read ? next : shown;
      if (next && next.from_date <= today) { shown = next; next = null; }
      if ((p.last_day && p.last_day < today) || !(shown || next)) return [];
      const ask = next?.must_read ? next : shown || next;
      return [{ ...p, version: shown, next, shown: shown || next, ask, due: ask === asked && !p.read_at ? p.read_by : "" }];
    });
  }

  async readPage(doc_id, version_id, answers) {
    await this.record("read_page", { version_id, answers });
    this.book = { ...this.book, pages: this.book.pages.map((p) => (p.doc_id === doc_id ? { ...p, read_at: new Date(this.realNow()).toISOString() } : p)) };
    await this.store.commit([{ t: "meta", k: "book", v: this.book }]);
    this.changed();
  }

  // fetchBook gets the book when the server says there is another one. That never holds up
  // anything else, and is tried again a minute later.
  async fetchBook(signal) {
    const m = this.mono();
    if (!this.day?.book || this.day.book === this.book?.tag || (this.bookTried && m - this.bookTried < 60000)) return;
    this.bookTried = m;
    try {
      const b = await this.send("GET", "/api/v1/book", undefined, this.token, signal);
      const waiting = new Set(this.waiting("read_page").map((x) => x.version_id));
      for (const p of b.pages) if (!p.read_at && [p.version, p.next].some((v) => waiting.has(v?.version_id))) p.read_at = new Date(this.realNow()).toISOString();
      this.book = b;
      await this.store.commit([{ t: "meta", k: "book", v: b }]);
      this.bookTried = 0;
    } catch { /* the old one stays */ }
  }

  // ---------- where the vehicle is ----------

  // fix takes a position from the phone. Only time on the clock is kept.
  async fix({ lat, lon, speed_mph = null }) {
    const at = this.realNow(), last = this.lastFix;
    if (speed_mph === null && last && at - last.at > 1500 && at - last.at < 60000) speed_mph = distance(last, { lat, lon }) / ((at - last.at) / 3600e3);
    this.lastFix = { at, lat, lon };
    this.motion(speed_mph ?? 0);
    if (!this.view().shift?.on) return;
    const prev = this.trail.at(-1);
    if (prev && at - Date.parse(prev.at) < 15000) return;
    this.trail.push({ at: new Date(at).toISOString(), lat, lon, speed_mph });
    if (this.trail.length > 1500) this.trail = this.trail.filter((_, i, a) => i % 2 || i === a.length - 1); // hours without signal: keep every other one
    if (this.trail.length % 4 === 0) await this.store.commit([{ t: "trail", k: 0, v: this.trail }]);
  }

  motion(mph) {
    const m = this.mono();
    if (mph >= 5) { this.moving = true; this.slowSince = null; } else if (mph < 2) { this.slowSince ??= m; if (m - this.slowSince >= 6000 || !this.moving) this.moving = false; }
    this.fixAt = m;
  }

  // Typing is off while the vehicle moves, unless someone says they are not driving.
  mayType() {
    if (this.moving && this.mono() - (this.fixAt ?? 0) > 45000) this.moving = false; // no news of moving any more
    return !this.moving || this.mono() < this.passengerUntil;
  }
  notDriving() { this.passengerUntil = this.mono() + 10 * 60000; this.changed(); }

  // ---------- talking to the server ----------

  async signIn(staff_id, pin) {
    const sent = this.mono(), r = await this.send("POST", "/api/v1/sign-in", { staff_id, pin, phone_id: this.phone_id });
    if (r.user.role !== "crew") throw new Error("This app is for crews. Dispatchers use the crew desk.");
    if (this.queue.length && this.person && this.person.staff_id !== r.user.staff_id) throw new Error(`Entries by ${this.person.name} are still on this phone. ${this.person.name} must sign in once with a signal to send them.`);
    const same = this.person?.staff_id === r.user.staff_id;
    this.person = r.user; this.token = r.token;
    if (!same) { this.day = null; this.book = null; this.trail = []; }
    const salt = crypto.getRandomValues(new Uint8Array(16));
    this.pin = { salt, hash: await pinHash(pin, salt) };
    await this.store.commit([{ t: "meta", k: "person", v: this.person }, { t: "meta", k: "token", v: this.token }, { t: "meta", k: "pin", v: this.pin }, ...(same ? [] : [{ t: "meta", k: "day" }, { t: "meta", k: "book" }, { t: "trail", k: 0 }])]);
    await this.learnTime(r.server_time, sent);
  }

  // checkPIN opens the app with no signal. Five wrong tries mean a minute's wait.
  async checkPIN(pin) {
    this.tries = (this.tries || []).filter((t) => this.mono() - t < 60000);
    if (this.tries.length >= 5) throw new Error("Too many tries. Wait one minute.");
    if (this.pin && (await pinHash(pin, this.pin.salt)) === this.pin.hash) { this.tries = []; return true; }
    this.tries.push(this.mono());
    return false;
  }

  // signOut is refused while anything is unsent, so nothing is left behind.
  async signOut() {
    if (this.queue.length || this.photos.length) return false;
    try { await this.send("POST", "/api/v1/sign-out", {}, this.token); } catch { /* the session ends by itself */ }
    Object.assign(this, { person: null, token: null, day: null, book: null, pin: null, stuck: [], trail: [] });
    await this.store.commit([...["person", "token", "day", "day_at", "pin", "stuck", "book"].map((k) => ({ t: "meta", k })), { t: "trail", k: 0 }]);
    return true;
  }

  sync(urgent = false) {
    if (urgent) this.stop?.abort();
    else if (this.running) return this.running;
    const run = this.#sync().finally(() => { if (this.running === run) this.running = null; });
    return (this.running = run);
  }

  async #sync() {
    if (!this.token) return false;
    const stop = (this.stop = new AbortController());
    try {
      // After time apart, learn the right time first, so what happened meanwhile gets the right times.
      if (this.queue.length && (!this.synced || this.mono() - this.synced.mono > 120000)) {
        const sent = this.mono();
        await this.learnTime((await this.send("GET", "/api/v1/hello", undefined, null, stop.signal)).server_time, sent);
      }
      for (let more = true; more;) {
        const m = this.mono(), ready = [];
        for (const q of this.queue) { if (q.boot === this.boot && q.hold > m) break; ready.push(q); }
        const loud = this.queue.filter((q) => q.action.kind === "emergency");
        const batch = [...loud, ...ready.filter((q) => !loud.includes(q))].slice(0, 150), trail = this.trail.slice(0, 1000);
        const sent = this.mono();
        const r = await this.send("POST", "/api/v1/sync", { phone_id: this.phone_id, actions: batch.map((q) => q.action), shift_id: this.view().shift?.shift_id || "", positions: trail }, this.token, stop.signal);
        const done = new Map(r.results.map((x) => [x.action_id, x])), changes = [];
        this.queue = this.queue.filter((q) => {
          const x = done.get(q.action.action_id);
          if (!x) return true;
          if (x.state === "refused") { this.stuck.push({ at: q.action.at, kind: q.action.kind, body: q.action.body, why: x.detail }); this.stuck = this.stuck.slice(-50); changes.push({ t: "meta", k: "stuck", v: this.stuck }); }
          changes.push({ t: "queue", k: q.n });
          return false;
        });
        const gone = new Set(trail);
        this.trail = this.trail.filter((x) => !gone.has(x));
        this.day = r.day;
        this.day_at = Date.parse(r.server_time);
        changes.push({ t: "meta", k: "day", v: r.day }, { t: "meta", k: "day_at", v: this.day_at }, { t: "trail", k: 0, v: this.trail });
        await this.store.commit(changes);
        await this.learnTime(r.server_time, sent);
        more = batch.length === 150 || trail.length === 1000;
      }
      for (const p of [...this.photos]) {
        await this.send("PUT", `/api/v1/photos/${p.photo_id}`, p.jpeg, this.token, stop.signal);
        this.photos = this.photos.filter((x) => x !== p);
        await this.store.commit([{ t: "photos", k: p.photo_id }]);
      }
      await this.fetchBook(stop.signal);
      this.online = true;
      this.needSignIn = false;
      return true;
    } catch (e) {
      if (stop.signal.aborted && this.stop !== stop) return false; // something more urgent took over
      this.online = e.status ? true : false;
      if (e.status === 401) this.needSignIn = true;
      this.trouble = e.status && e.status !== 401 ? e.message : "";
      return false;
    } finally {
      this.changed();
    }
  }

  // wait says how long until the next try: fast in an emergency, steady on the clock.
  wait() {
    if (this.emergency()) return 2000;
    if (this.view().trips.some((t) => t.must_answer)) return 3000;
    const held = this.queue.find((q) => q.boot === this.boot && q.hold > this.mono());
    if (held) return Math.max(200, held.hold - this.mono() + 50);
    return this.view().shift?.on ? 5000 : 20000;
  }
}

function distance(a, b) {
  const r = Math.PI / 180, x = Math.sin((b.lat - a.lat) * r / 2), y = Math.sin((b.lon - a.lon) * r / 2);
  return 2 * 3958.8 * Math.asin(Math.sqrt(x * x + Math.cos(a.lat * r) * Math.cos(b.lat * r) * y * y));
}
