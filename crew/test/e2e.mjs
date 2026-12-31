// Every screen, in a real browser at phone size, against the real crew server
// and the real dispatch part on made-up data.
//
//   node e2e.mjs            uses Chromium
//   BROWSER=webkit node e2e.mjs
import { spawn } from "node:child_process";
import { mkdirSync } from "node:fs";
import { createServer } from "node:http";
import { createRequire } from "node:module";
const pw = createRequire(import.meta.url)(process.env.PLAYWRIGHT || "playwright");

const kind = process.env.BROWSER || "chromium", OUT = new URL("./out/", import.meta.url).pathname;
mkdirSync(OUT, { recursive: true });
// A stand-in for the protocols part, with the answers that its README shows.
const page = (n, title, text, more = {}) => ({ doc_id: `DOC-${n}`, kind: "protocol", section: `3.${n}`, title, levels: [], last_day: "", version: { version_id: `VER-${n}`, number: 2, text, questions: [], from_date: "2027-02-20", change: "It is shorter.", must_read: true, signed_name: "Dr. Robin Fakewell", file: "" }, next: null, read_at: null, read_by: "", ...more });
const BOOK = { day: "2027-03-01", documents: [page(1, "Chest pain", "## Steps\n1. Rest.\n2. EMT: Oxygen only when the level is low.\n3. Paramedic: An ECG within 10 minutes.\n> Low blood pressure? Call medical control.\n| What | How many |\n| Oxygen | 2 |", { read_by: "2027-03-14" }), page(2, "Stroke", "- Face, arms, speech.\n- <b>Call</b> ahead."), page(10, "Allergic reaction", "Take away the cause.")] };
BOOK.documents[0].version.questions = [{ ask: "Oxygen for everybody?", options: ["Yes", "Only when the level is low"], right: 1 }];
BOOK.documents[1].version.file = "stroke scale.pdf";
const READS = [];
const part = createServer(async (q, r) => {
  const u = new URL(q.url, "http://x");
  if (q.method === "POST") { let b = ""; for await (const c of q) b += c; READS.push(JSON.parse(b)); BOOK.documents[0].read_at = "2027-03-01T10:00:00-06:00"; r.end('{"ok":true}'); } else if (u.pathname === "/api/v1/file") r.end("%PDF-1.4 made up");
  else if (u.searchParams.get("agency_id") !== "AGY-CEDAR") { r.statusCode = 404; r.end('{"code":"no_agency","error":"There is no such agency here."}'); } else r.end(JSON.stringify(BOOK));
});
await new Promise((ok) => part.listen(0, "127.0.0.1", ok));
process.env.PROTOCOLS_URL = `http://127.0.0.1:${part.address().port}`;
// The same for the safety and the incidents part.
const TOLD = [];
let roadAway = false;
const road = createServer(async (q, r) => {
  const u = new URL(q.url, "http://x");
  if (roadAway) { r.statusCode = 503; return r.end(); }
  if (q.method === "POST") { let b = ""; for await (const c of q) b += c; TOLD.push({ to: u.pathname.split("/")[1], ...JSON.parse(b) }); return r.end('{"case_id":"X-1"}'); }
  r.end('{"clinic":"Cedar Sample Hospital, 1 Example Road","officer":"Morgan Fakewell","officer_phone":"555-0142"}');
});
await new Promise((ok) => road.listen(0, "127.0.0.1", ok));
process.env.SAFETY_URL = `http://127.0.0.1:${road.address().port}/safety`; process.env.INCIDENTS_URL = `http://127.0.0.1:${road.address().port}/incidents`;
const host = spawn(process.env.SIM || new URL("../sim/sim", import.meta.url).pathname, ["-real", "-start", "2027-03-01T09:00:00-06:00", "-web", new URL("../web", import.meta.url).pathname], { stdio: ["ignore", "pipe", "inherit"] });
process.on("exit", () => host.kill());
const URL_ = await new Promise((ok, no) => { host.stdout.on("data", (b) => { const m = /READY (\S+)/.exec(b); if (m) ok(m[1]); }); host.on("exit", () => no(new Error("the host stopped"))); });
const post = async (path, body) => { const r = await fetch(URL_ + path, { method: "POST", body: JSON.stringify(body) }), v = await r.json(); if (!r.ok) throw new Error(JSON.stringify(v)); return v; };
const sql = (q) => post("/sim/query", { SQL: q });

let passed = 0, failed = 0;
const ok = (yes, what) => { if (yes) passed++; else { failed++; console.log(`FAILED: ${what}`); } };
const until = async (what, f, ms = 15000) => { const end = Date.now() + ms; let last; while (Date.now() < end) { try { if (last = await f()) { ok(true, what); return last; } } catch (e) { last = e; } await new Promise((r) => setTimeout(r, 120)); } ok(false, `${what} ${last instanceof Error ? last.message : ""}`); return null; };

const b = await pw[kind].launch({ executablePath: kind === "chromium" ? process.env.CHROME : undefined });
const errors = [];
async function phone(dark = false, size = { width: 390, height: 844 }) {
  const c = await b.newContext({ viewport: size, deviceScaleFactor: 2, hasTouch: true, isMobile: true, colorScheme: dark ? "dark" : "light", geolocation: { latitude: 31.45, longitude: -98.2 }, permissions: ["geolocation"] });
  const p = await c.newPage();
  p.on("pageerror", (e) => errors.push(e.message));
  // WebKit complains about the style sheet Playwright itself adds for a screenshot.
  p.on("console", (m) => { if (m.type() === "error" && !/Failed to load resource|net::ERR|Refused to apply a stylesheet because its hash/.test(m.text())) errors.push(m.text()); });
  await p.goto(URL_);
  return { c, p };
}
let shots = 0;
async function shot(p, name) {
  await p.waitForTimeout(250);
  await p.screenshot({ path: `${OUT}${String(++shots).padStart(2, "0")}-${name}.png` });
  const bad = await p.evaluate(() => {
    const out = [];
    if (document.documentElement.scrollWidth > innerWidth + 1) out.push("the page is wider than the phone");
    for (const e of document.querySelectorAll("button, a, input:not([type=file],[type=radio],[type=checkbox]), textarea, .pick label")) {
      const r = e.getBoundingClientRect();
      if (!r.width || !r.height || getComputedStyle(e).visibility === "hidden") continue;
      if (r.height < 43.5 && !e.matches(".chip")) out.push(`"${e.textContent.trim().slice(0, 30)}" is only ${Math.round(r.height)} high`);
      if (!e.textContent.trim() && !e.getAttribute("aria-label") && !e.closest("label")) out.push(`a control with no name: ${e.outerHTML.slice(0, 80)}`);
      if ((e.scrollWidth > e.clientWidth + 1) && e.matches("button")) out.push(`"${e.textContent.trim().slice(0, 30)}" is cut off`);
    }
    return out;
  });
  ok(!bad.length, `${name}: ${bad.join("; ")}`);
}
const signIn = async (p, id, pin = "246810") => { await p.fill("[name=staff]", id); await p.fill("[name=pin]", pin); await p.click("form button.main"); };
const hold = async (p, sel, ms = 2300) => { const r = await p.locator(sel).boundingBox(); await p.mouse.move(r.x + r.width / 2, r.y + r.height / 2); await p.mouse.down(); await p.waitForTimeout(ms); await p.mouse.up(); };
const type = async (p, t) => { for (const k of t) await p.click(`.keys [data-key="${k}"]`); };
const big = (p, text) => p.locator(".act .go strong", { hasText: text });

// A crew of two whose shift is on now, on a basic life support unit.
const [u] = await sql(`SELECT h.shift_id, h.vehicle_id, v.name AS vehicle, (SELECT json_agg(c.staff_id ORDER BY c.staff_id) FROM shift_crew c WHERE c.shift_id=h.shift_id AND active) AS crew FROM shifts h JOIN vehicles v USING (vehicle_id)
  WHERE h.agency_id='AGY-CEDAR' AND h.status='ready' AND v.level='BLS' AND h.start_at <= '2027-03-01T09:00:00-06:00' AND h.end_at > '2027-03-01T14:00:00-06:00' ORDER BY h.end_at DESC, h.shift_id LIMIT 1`);
const [A, B] = u.crew;
const step = async (trip, s) => (await sql(`SELECT state, at, odometer_tenths, staff_id FROM crew.steps WHERE trip_id='${trip}' AND step='${s}'`))[0];

// ---------- signing in ----------
const a = await phone();
await a.p.waitForSelector("[name=staff]");
await shot(a.p, "sign-in");
await signIn(a.p, A, "000000");
await until("a wrong PIN is refused in words", () => a.p.locator(".err", { hasText: "do not match" }).isVisible());
await signIn(a.p, "DSP-CEDAR-1");
await until("a dispatcher is sent to the desk", () => a.p.locator(".err", { hasText: "crew desk" }).isVisible());
await signIn(a.p, A.toLowerCase());
await until("the shift shows", () => big(a.p, "Clock in").isVisible());
await shot(a.p, "before-clock-in");
ok((await sql(`SELECT count(*)::int AS n FROM crew.positions`))[0].n === 0, "no position is kept before clocking in");
await big(a.p, "Clock in").click();
await until("clocked in", () => big(a.p, "Check the vehicle").isVisible());
await until("the server has the clock-in", async () => (await sql(`SELECT 1 AS x FROM crew.clock WHERE staff_id='${A}'`)).length === 1);
await until("the position is shared while clocked in", async () => (await sql(`SELECT count(*)::int AS n FROM crew.positions WHERE staff_id='${A}'`))[0].n > 0, 30000);
await shot(a.p, "clocked-in");

// ---------- vehicle check ----------
await big(a.p, "Check the vehicle").click();
await shot(a.p, "vehicle-check");
await a.p.click('[data-do="check_odometer"]');
await type(a.p, "45120.4");
await shot(a.p, "odometer");
await a.p.click("[data-save]");
const marks = await a.p.locator('.check [data-state="ok"]').count();
ok(marks === 15, `15 things to check, found ${marks}`);
for (let i = 0; i < marks; i++) if (i !== 7) await a.p.locator('.check [data-state="ok"]').nth(i).click();
ok(await a.p.locator('[data-do="send_check"]').isDisabled(), "the check cannot be finished with one thing left");
await a.p.locator('.check [data-state="problem"]').nth(7).click();
await a.p.locator("[data-note]").fill("Scrape on the left rear door");
await a.p.locator("#page [data-photo]").setInputFiles({ name: "door.png", mimeType: "image/png", buffer: await a.p.screenshot() });
await until("the photo shows", () => a.p.locator(".photos img").isVisible());
await a.p.waitForTimeout(1200);
ok(await a.p.locator("[data-note]").inputValue() === "Scrape on the left rear door", "typing survives a redraw");
await shot(a.p, "vehicle-check-problem");
await a.p.click('[data-do="send_check"]');
await until("the check and its photo reach the server", async () => (await sql(`SELECT 1 AS x FROM crew.checks WHERE shift_id='${u.shift_id}'`)).length === 1 && (await sql(`SELECT octet_length(jpeg) AS n FROM crew.photos`))[0]?.n > 1000);

// ---------- the partner's phone, in the dark ----------
const c = await phone(true);
await signIn(c.p, B);
await until("the partner sees the shift", () => big(c.p, "Clock in").isVisible());
await big(c.p, "Clock in").click();
await until("the partner sees the check is done", () => big(c.p, "Driving").isVisible());
await shot(c.p, "partner-dark");

// ---------- the desk ----------
const dc = await b.newContext({ viewport: { width: 1360, height: 900 } }), desk = await dc.newPage();
desk.on("pageerror", (e) => errors.push(`desk: ${e.message}`));
await desk.goto(URL_ + "/desk");
await signIn(desk, A);
await until("a crew member cannot open the desk", () => desk.locator(".err", { hasText: "for dispatchers" }).isVisible());
await signIn(desk, "DSP-CEDAR-1");
await until("the desk shows the scrape and its photo", () => desk.locator(".items li", { hasText: "Scrape on the left rear door" }).locator("img").isVisible());
await desk.locator(".items li", { hasText: "Scrape" }).locator("text=Leave it in service").click();

// ---------- a trip ----------
await until("a trip shows with patient, stops and directions", async () => (await a.p.locator(".trip .stop.next a", { hasText: "Directions" }).isVisible()) && (await a.p.locator(".facts dd").first().isVisible()), 5000);
const trip = await a.p.locator(".trip").getAttribute("data-k");
await shot(a.p, "trip");
const href = await a.p.locator(".trip .stop.next a").getAttribute("href");
ok(/destination=-?\d+\.\d+,-?\d+\.\d+$/.test(href), `directions hold only a position: ${href}`);
await big(a.p, "Driving").click();
await until("the press can be taken back", () => a.p.locator(".undo", { hasText: "Driving" }).isVisible());
await shot(a.p, "undo");
await a.p.click(".undo");
await until("taken back", () => big(a.p, "Driving").isVisible());
ok(!(await step(trip, "enroute")), "a press taken back never reaches the server");
await big(a.p, "Driving").click();
await until("dispatch has Driving", async () => (await step(trip, "enroute"))?.state === "sent");
ok((await sql(`SELECT status FROM trips WHERE trip_id='${trip}'`))[0].status === "enroute", "dispatch shows the unit driving");
ok((await a.p.locator("a", { hasText: "Open the chart" }).getAttribute("href")) === `https://charting.example/#trip=${trip}`, "the right chart is one touch away once the trip starts");
await until("an arrival time shows", () => a.p.locator(".eta").isVisible());
await until("the partner's phone follows", () => big(c.p, "Arrived").isVisible());

// ---------- no signal ----------
await a.c.setOffline(true);
await big(a.p, "Arrived").click();
await until("the phone says there is no signal", () => a.p.locator(".chip", { hasText: "No signal" }).isVisible());
await until("the next button comes without a signal", () => big(a.p, "Patient loaded").isVisible());
await shot(a.p, "no-signal");
await big(a.p, "Patient loaded").click();
await type(a.p, "44120.4");
await a.p.click("[data-save]");
await until("a reading that went backwards is questioned", () => a.p.locator(".odo .err", { hasText: "last reading was 45120.4" }).isVisible());
await shot(a.p, "odometer-doubt");
for (let i = 0; i < 7; i++) await a.p.click('.keys [data-key="del"]');
await type(a.p, "45133.9");
await a.p.click("[data-save]");
await until("loaded, still no signal", () => a.p.locator(".undo", { hasText: "Patient loaded" }).isVisible());
if (kind === "chromium") { // the browser is closed and opened again with no signal, like a dead battery
  await until("the app is kept on the phone", () => a.p.evaluate(async () => !!(await navigator.serviceWorker.ready).active));
  await a.p.reload();
  await until("the app opens with no signal", () => a.p.locator(".trip").isVisible());
  ok(await a.p.locator(".cover").isVisible() && !(await a.p.locator(".facts").isVisible()), "patient details are hidden after a restart");
  await shot(a.p, "after-restart");
  await a.p.click(".cover");
  await a.p.fill("dialog [name=pin]", "111111"); await a.p.click("dialog .main");
  await until("a wrong PIN stays out with no signal", () => a.p.locator("dialog .err", { hasText: "does not match" }).isVisible());
  await a.p.fill("dialog [name=pin]", "246810"); await a.p.click("dialog .main");
  await until("the PIN works with no signal", () => a.p.locator(".facts").isVisible());
}
// The partner, who has a signal, presses the same step.
await big(c.p, "Arrived").click();
await until("the server has the partner's press", async () => !!(await step(trip, "on_scene")));
await a.c.setOffline(false);
await until("everything goes out in order, once", async () => (await step(trip, "transporting"))?.state === "sent", 30000);
const log = await sql(`SELECT kind FROM events WHERE subject_id='${trip}' AND kind IN ('enroute','on_scene','transporting','arrived','completed') ORDER BY event_id`);
ok(log.map((x) => x.kind).join() === "enroute,on_scene,transporting", `dispatch logged each step once: ${log.map((x) => x.kind)}`);
ok((await step(trip, "transporting")).odometer_tenths === 451339, "the odometer reading arrived");

// ---------- moving ----------
await until("ready for the drop-off", () => big(a.p, "At drop-off").isVisible());
for (let i = 0; i < 4; i++) { await a.c.setGeolocation({ latitude: 31.45 + i * 0.002, longitude: -98.2 }); await a.p.waitForTimeout(1700); }
await until("typing waits until the vehicle stops", () => a.p.locator(".go.wait", { hasText: "Opens when you stop" }).isVisible());
await shot(a.p, "moving");
await a.p.click('[data-tab="messages"]');
await until("no message box while moving", async () => !(await a.p.locator("textarea").isVisible()) && (await a.p.locator("text=Typing is off").isVisible()));
await a.p.click('[data-tab="trip"]');
await a.p.click('[data-do="not_driving"]');
await big(a.p, "At drop-off").click();
await type(a.p, "45141.2"); await a.p.click("[data-save]");
await until("dispatch has the drop-off", async () => (await step(trip, "arrived"))?.state === "sent", 20000);
await big(a.p, "Clear").click();
await until("dispatch has the trip complete", async () => (await sql(`SELECT status FROM trips WHERE trip_id='${trip}'`))[0].status === "completed", 20000);
const [miles] = await sql(`SELECT odometer_start_tenths AS a, odometer_end_tenths AS b FROM trips WHERE trip_id='${trip}'`);
ok(miles.a === 451339 && miles.b === 451412, `dispatch has both readings: ${JSON.stringify(miles)}`);
await a.p.click('[data-tab="trips"]');
await until("a finished trip no longer names the patient", async () => (await a.p.locator(".rows .old").count()) > 0);
await shot(a.p, "trips");
await until("and the phone no longer holds the name", async () => !(await a.p.evaluate(async (id) => { const d = await new Promise((r) => { const q = indexedDB.open("loaded-mile-crew"); q.onsuccess = () => r(q.result); }); return new Promise((r) => { const q = d.transaction("meta").objectStore("meta").get("day"); q.onsuccess = () => r(q.result.trips.find((t) => t.trip_id === id)?.patient_name); }); }, trip)));

// ---------- messages ----------
await a.p.click('[data-tab="messages"]');
await a.p.fill("textarea", "Elevator is out at the hospital");
await a.p.waitForTimeout(1500);
await a.p.click(".write .main");
await until("the desk sees the message", () => desk.locator("button", { hasText: "1 new" }).isVisible());
await desk.locator("button", { hasText: "1 new" }).click();
await desk.locator(".thread textarea").fill("Thanks, use the east entrance");
await desk.locator(".thread .main").click();
await until("the crew sees the answer", () => a.p.locator(".talk .in", { hasText: "east entrance" }).isVisible());
await shot(a.p, "messages");

// ---------- an emergency trip ----------
const em = await post("/sim/book", { agency_id: "AGY-CEDAR", booking: { priority: "emergency", level: "BLS", patient_id: "PAT-CEDAR-033", caller_name: "Sample Caller", caller_phone: "555-0100", origin_id: "PLC-CEDAR-RES3", destination_id: "PLC-CEDAR-HOSP1", reason: "Fall with hip pain" } });
const etrip = em.trips[0].trip_id;
await post("/sim/assign", { agency_id: "AGY-CEDAR", trip_id: etrip, shift_id: u.shift_id });
await until("the emergency trip fills the screen", () => a.p.locator(".full .got").isVisible());
await until("on both phones", () => c.p.locator(".full .got").isVisible());
await shot(a.p, "emergency-trip");
await a.p.click(".full .got");
await until("one answer stops both", async () => !(await c.p.locator(".full").isVisible()));
await until("the server knows who answered", async () => (await sql(`SELECT acked_by FROM crew.calls WHERE trip_id='${etrip}'`))[0]?.acked_by === A);
await shot(a.p, "emergency-trip-next");

// ---------- a crew member's own emergency ----------
await hold(a.p, ".sos", 700);
ok(!(await a.p.locator(".full").isVisible()), "a short touch on Emergency does nothing");
await hold(a.p, ".sos");
await until("the phone says dispatch has it", () => a.p.locator(".full h1", { hasText: "Dispatch has your emergency" }).isVisible());
await shot(a.p, "own-emergency");
await until("the partner is told", () => c.p.locator(".full h1", { hasText: "called an emergency" }).isVisible());
await shot(c.p, "partner-emergency");
await until("the desk rings", () => desk.locator(".alarm h1", { hasText: "emergency" }).isVisible());
await desk.screenshot({ path: `${OUT}desk-emergency.png` });
await post("/sim/step", { seconds: 70 });
await until("after a minute the phone says nobody answered", () => a.p.locator(".full h1", { hasText: "Nobody has answered yet" }).isVisible());
await until("the desk says so too", () => desk.locator("text=Nobody has answered for over a minute").isVisible());
ok((await sql(`SELECT count(*)::int AS n FROM crew.outbox WHERE text LIKE 'CREW EMERGENCY%'`))[0].n >= 6, "every dispatcher is told again");
await shot(a.p, "own-emergency-unanswered");
await desk.click('[data-do="answer"]');
await until("the phone says who answered", () => a.p.locator(".full.good h1", { hasText: "has answered" }).isVisible());
await shot(a.p, "own-emergency-answered");
await hold(a.p, '[data-hold="over"]');
await until("the crew ends it", async () => !(await a.p.locator(".full").isVisible()) && !(await a.p.locator(".bar").isVisible()));
await a.c.setOffline(true);
await hold(a.p, ".sos");
await until("with no signal it says to call 911 at once", () => a.p.locator(".full p", { hasText: "No signal. Call 911" }).isVisible());
await shot(a.p, "own-emergency-no-signal");
await a.c.setOffline(false);
await until("it still gets through", () => a.p.locator(".full h1", { hasText: "Dispatch has your emergency" }).isVisible());
await until("the desk rings again", () => desk.locator('[data-do="answer"]').isVisible());
await desk.click('[data-do="answer"]');
await until("answered", () => a.p.locator(".full.good").isVisible());
await hold(a.p, '[data-hold="over"]');
await until("over", async () => !(await a.p.locator(".full").isVisible()));

// ---------- shifts, breakdown, clocking out ----------
await c.p.locator('[data-do="silence"]').click({ timeout: 1500 }).catch(() => {});
await c.p.click('[data-tab="more"]');
await shot(c.p, "more-dark");
if (await c.p.locator('[data-do="ask"]').count()) { await c.p.locator('[data-do="ask"]').first().click(); await until("the desk sees the shift request", () => desk.locator(".items li", { hasText: "asks for the open place" }).isVisible()); } else console.log("no open shift to ask for in this data");
if (await c.p.locator('.list [data-do="sick"]').count()) { await c.p.locator('.list [data-do="sick"]').first().click(); await shot(c.p, "sick"); await c.p.click("dialog [data-yes]"); await until("the desk sees the sick call", () => desk.locator(".items li", { hasText: "cannot work the" }).isVisible()); await desk.locator(".items li", { hasText: "cannot work the" }).locator("text=Take them off").click(); await until("they are off that shift in dispatch", () => c.p.locator('[data-tab="messages"] .n').isVisible()); }
await a.p.click('[data-tab="more"]');
await a.p.evaluate(() => { const p = document.querySelector("#page"); p.scrollTop = 0; });
await shot(a.p, "more");
await a.p.click('[data-do="breakdown"]');
await a.p.locator("dialog label", { hasText: "Flat tire" }).click();
await a.p.locator("dialog fieldset", { hasText: "driven" }).locator("label", { hasText: "No" }).click();
await shot(a.p, "breakdown");
await a.p.click("dialog .main");
await until("the desk sees the breakdown", () => desk.locator(".items li.urgent", { hasText: "Flat tire" }).isVisible());
await desk.screenshot({ path: `${OUT}desk.png`, fullPage: true });
await desk.locator(".items li", { hasText: "Flat tire" }).locator(".main").click();
await until("dispatch has the vehicle out of service", async () => (await sql(`SELECT status FROM vehicles WHERE vehicle_id='${u.vehicle_id}'`))[0].status === "out_of_service");
await a.p.click('[data-tab="trip"]');
await shot(a.p, "vehicle-out");
await a.p.click('[data-tab="more"]');
await a.p.click('[data-do="clock_out"]');
await a.p.click("dialog [data-yes]", { timeout: 3000 }).catch(async () => console.log("clock out:", await a.p.locator("#toasts").textContent()));
await until("clocked out", async () => (await sql(`SELECT out_at FROM crew.clock WHERE staff_id='${A}'`))[0].out_at !== null);
const before = (await sql(`SELECT count(*)::int AS n FROM crew.positions WHERE staff_id='${A}'`))[0].n;
await a.c.setGeolocation({ latitude: 31.6, longitude: -98.3 });
await a.p.waitForTimeout(3000);
ok((await sql(`SELECT count(*)::int AS n FROM crew.positions WHERE staff_id='${A}'`))[0].n === before, "no position after clocking out");
await a.p.click('[data-tab="trip"]');
await shot(a.p, "after-shift");
await a.p.click('[data-tab="more"]');
await a.p.click('[data-do="sign_out"]');
await until("signed out", () => a.p.locator("[name=staff]").isVisible());
ok(await a.p.evaluate(async () => { const d = await new Promise((r) => { const q = indexedDB.open("loaded-mile-crew"); q.onsuccess = () => r(q.result); }); return new Promise((r) => { const q = d.transaction("meta").objectStore("meta").getAllKeys(); q.onsuccess = () => r(q.result.sort().join()); }); }) === "n,offset,phone_id", "signing out leaves nothing about anyone on the phone");

// ---------- the book of protocols ----------
const m = await phone(false);
await signIn(m.p, B);
await until("the book is on the phone", () => m.p.locator('nav [data-tab="book"]').isVisible());
await until("with what is still to read", async () => (await m.p.locator('nav [data-tab="book"] .n').innerText()) === "1");
await m.p.click('[data-tab="book"]');
await shot(m.p, "protocols");
await until("the PDF is kept on the phone", () => m.p.evaluate(async () => (await (await caches.open("crew-book")).keys()).length === 1));
await m.c.setOffline(true); // from here on without a signal
await m.p.fill("[data-find]", "ahead");
await until("a page is found by a word in it", async () => await m.p.locator("#page .pages li").count() === 1);
await m.p.click("#page .pages button");
ok(await m.p.locator(".read b:not(.lv)").count() === 0 && /<b>Call<\/b> ahead/.test(await m.p.locator(".read").innerText()), "words are only words");
const [pdf] = await Promise.all([m.p.waitForEvent("download"), m.p.click('[data-do="file"]')]);
ok(pdf.suggestedFilename() === "stroke scale.pdf", "its PDF opens without a signal");
await m.p.click('[data-do="book_back"]');
ok(await m.p.inputValue('[data-find]') === 'ahead', 'the search is still there'); await m.p.fill('[data-find]', '');
await m.p.click('#page .pages button:has-text("Chest pain")');
await shot(m.p, "protocol");
ok(await m.p.locator(".read .up").count() === ((await sql(`SELECT cert FROM shift_crew WHERE staff_id='${B}' LIMIT 1`).catch(() => [{}]))[0]?.cert === "PARAMEDIC" ? 0 : 1), "a step for paramedics is paler for an EMT");
await m.p.click('.page-read label:has-text("Yes")'); await m.p.click(".page-read button.main");
await until("a wrong answer sends them back to the page", () => m.p.locator(".page-read .err", { hasText: "not right" }).isVisible());
await m.p.click('.page-read label:has-text("Only when")'); await m.p.click(".page-read button.main");
await until("then it is read", () => m.p.getByText("You have read this.").isVisible());
await m.p.waitForTimeout(1500);
ok(READS.length === 0, "nothing went out without a signal");
await m.p.reload().catch(() => {}); await m.p.waitForTimeout(500);
await m.c.setOffline(false);
await until("with a signal the protocols part hears of it", () => READS.length === 1, 30000);
ok(READS[0]?.staff_id === B && READS[0].version_id === "VER-1" && READS[0].answers[0] === 1, "who, which version, which answers");
BOOK.documents[1].next = { ...BOOK.documents[1].version, version_id: "VER-9", number: 3, text: "- Face, arms, speech, eyes.", change: "Look at the eyes too.", from_date: "2027-03-20", file: "" }; BOOK.documents[1].read_by = "2027-03-25";
await m.p.goto(URL_); await until("a new version arrives by itself", async () => (await m.p.locator('nav [data-tab="book"] .n').innerText({ timeout: 500 })) === "1", 90000);
await m.p.click('[data-tab="book"]'); await m.p.click('#page .pages button:has-text("Stroke")');
await shot(m.p, "protocol-changes");
ok(/This changes on Mar 20/.test(await m.p.locator("#page").innerText()) && /speech, eyes/.test(await m.p.locator("#page").innerText()), "what changes, and when");
await m.p.click('[data-tab="more"]'); await m.p.click('[data-do="sign_out"]'); await m.p.click("dialog [data-yes]", { timeout: 3000 }).catch(() => {}); await until("signed out", () => m.p.locator("[name=staff]").isVisible());
ok(!(await m.p.evaluate(() => caches.has("crew-book"))), "the PDFs leave with the person");
await m.c.close();

// ---------- reports from the road ----------
const g = await phone(false);
await signIn(g.p, B);
await until("the phone knows who takes reports", async () => { await g.p.click('[data-tab="more"]'); return g.p.locator('[data-do="report"]').isVisible(); });
await until("and where to go after a needle stick", () => g.p.evaluate(async () => { const d = await new Promise((r) => { const q = indexedDB.open("loaded-mile-crew"); q.onsuccess = () => r(q.result); }); return new Promise((r) => { const q = d.transaction("meta").objectStore("meta").get("day"); q.onsuccess = () => r(!!(q.result?.v ?? q.result)?.care?.clinic); }); }), 30000);
await g.c.setOffline(true);
await g.p.click('[data-do="report"]');
await shot(g.p, "report");
await g.p.click('[data-kind="sharps"]');
ok(/Cedar Sample Hospital/.test(await g.p.locator(".careful").innerText()) && await g.p.locator('a[href="tel:5550142"]').count() === 1, "where to go comes first, with no signal");
await g.p.fill("[name=happened]", "The needle slipped <b>twice</b>"); await g.p.fill("[name=where]", "Back of the unit"); await g.p.click("h1");
await g.p.waitForTimeout(2300);
ok(await g.p.inputValue("[name=where]") === "Back of the unit" && await g.p.inputValue("[name=happened]") === "The needle slipped <b>twice</b>", "what was typed stays while the page draws itself again");
await shot(g.p, "report-needle");
await g.p.click("[data-form=report] button.main");
await until("it is kept", async () => (await g.p.locator("h1").innerText()) === "Kept" && /as soon as there is a signal/.test(await g.p.locator("#page").innerText()));
await shot(g.p, "report-kept");
await g.p.click('[data-do="leave_report"]');
await g.p.click('[data-do="report"]'); await g.p.click('[data-kind="abuse"]');
ok(/within 24 hours/.test(await g.p.locator(".careful").innerText()) && await g.p.locator('a[href="tel:18002525400"]').count() === 1, "about a child, they call within a day");
await g.p.click('label:has-text("65 or more")');
await until("about an older person, now", async () => /yourself, now/.test(await g.p.locator(".careful").innerText()));
await shot(g.p, "report-abuse");
await g.p.click('[data-do="report_back"]'); await g.p.click('[data-kind="vehicle"]');
await g.p.fill("[name=happened]", "Bent the step"); await g.p.click('label:has-text("Leave my name out")');
await g.p.click('fieldset:has-text("Was anybody hurt") label:has-text("No")');
await g.p.click("[data-form=report] button.main");
await until("the second is kept", async () => (await g.p.locator("h1").innerText()) === "Kept");
await g.p.click('[data-do="leave_report"]');
roadAway = true;
await g.p.reload().catch(() => {}); await g.p.waitForTimeout(500);
await g.c.setOffline(false);
await until("the server has both", async () => (await sql(`SELECT count(*)::int AS n FROM crew.reports WHERE state='taken'`))[0].n === 2, 30000);
ok(TOLD.length === 0, "while the other parts are away nothing arrives there");
roadAway = false;
await until("then each goes where it belongs", () => TOLD.length === 2, 60000);
const [t1, t2] = [TOLD.find((x) => x.to === "safety"), TOLD.find((x) => x.to === "incidents")];
ok(t1?.staff_id === B && t1.facts.kind === "sharps" && t1.facts.blood === true && t1.form.where === "Back of the unit" && Date.parse(t1.facts.at) <= Date.parse(t1.facts.known_at), "who, what, where and when");
ok(t2?.unnamed === true && t2.facts.damaged === true && t2.facts.injured === false && !t2.form.vehicle_id && !t2.form.staff_ids && !t2.form.from, "without a name nothing else tells who it was");
await until("and the words are gone from the crew server", async () => (await sql(`SELECT count(*)::int AS n FROM crew.reports WHERE state='sent' AND body='{}'`))[0].n === 2);
await g.c.close();

// ---------- a small old phone ----------
const s = await phone(false, { width: 320, height: 568 });
await signIn(s.p, B);
await until("a second phone for the same person works", () => s.p.locator("nav").isVisible());
await shot(s.p, "small-phone");
await s.p.click('[data-tab="more"]');
await shot(s.p, "small-phone-more");

ok(!errors.length, `errors in the pages: ${errors.join(" | ")}`);
console.log(`${kind}: ${passed} passed, ${failed} failed`);
await b.close();
process.exit(failed ? 1 : 0);
