import { Phone, STEP_NAMES, miles, uuid } from "./phone.js";
import { open } from "./db.js";
import { esc, $, morph, toast, sheet } from "./ui.js";
import { above, find, levelOf, parse } from "./book.js";
import { siren, quiet, ping, canSound, wake, buzz } from "./sound.js";

const COVER_AFTER = 120000, PIN_AFTER = 30 * 60000;
let P, tab = "trip", look = null, leaf = null, words = "", kept = new Set(), keptFor = "", wrong = "", covered = false, needPin = false, touched = performance.now(), hiddenAt = 0, silent = new Set(), seenMessages = null, watch = null, gps = "", check = null, report = null, showSOS = true, storageProblem = "", newer = null, turn;

const zone = () => P.day?.agency.timezone;
const fmt = (iso, o) => { try { return new Intl.DateTimeFormat("en-US", { timeZone: zone(), ...o }).format(new Date(iso)); } catch { return ""; } };
const time = (iso) => (iso ? fmt(iso, { hour: "2-digit", minute: "2-digit", hourCycle: "h23" }) : "");
const day = (iso) => fmt(iso, { weekday: "short", month: "short", day: "numeric" });
const icon = {
  trip: '<path d="M12 21s7-7.5 7-12a7 7 0 1 0-14 0c0 4.5 7 12 7 12z"/><circle cx="12" cy="9" r="2.5"/>', trips: '<path d="M8 6h12M8 12h12M8 18h12M4 6h.01M4 12h.01M4 18h.01"/>',
  book: '<path d="M5 4h6a2 2 0 0 1 2 2v14a2 2 0 0 0-2-2H5zM19 4h-4a2 2 0 0 0-2 2v14a2 2 0 0 1 2-2h4z"/>',
  messages: '<path d="M4 5h16v11H9l-5 4z"/>', more: '<path d="M5 12h.01M12 12h.01M19 12h.01"/>', go: '<path d="M3 11l18-8-8 18-2-8z"/>', chart: '<path d="M6 3h9l4 4v14H6zM9 12h7M9 16h7"/>',
};
const LEVELS = { WC: "Wheelchair van", BLS: "Basic life support", ALS: "Advanced life support", CCT: "Critical care" }, level = (x) => LEVELS[x] || x;
const svg = (n) => `<svg class="i" viewBox="0 0 24 24" aria-hidden="true">${icon[n]}</svg>`;

// ---------- screens ----------

function syncChip() {
  const n = P.queue.length + P.photos.length;
  if (P.needSignIn) return ["bad", "Sign in to send"];
  if (P.trouble) return ["bad", "Cannot send"];
  if (P.online === false) return ["warn", n ? `No signal, ${n} saved` : "No signal"];
  if (P.day && !P.day.dispatch_ok) return ["warn", "Dispatch is away"];
  if (n) return ["", `Sending ${n}`];
  return P.online ? ["good", "Up to date"] : ["", "Connecting"];
}

function top(v) {
  const [c, t] = syncChip();
  return `<header><div class="who"><strong>${esc(v.shift?.vehicle_name || P.person.name)}</strong><button class="chip ${c}" data-do="status">${esc(t)}</button></div>
    <button class="sos" data-hold="emergency" aria-label="Emergency. Hold for 2 seconds."><span>Emergency</span><small>hold</small></button></header>`;
}

function bottom(v) {
  const unread = (P.day?.messages || []).filter((m) => m.from_name && !m.read_at && m.message_id > (P.readTo || 0)).length;
  const b = (k, name, n = 0) => `<button data-do="tab" data-tab="${k}" ${tab === k ? 'aria-current="page"' : ""}>${svg(k)}<span>${name}</span>${n ? `<b class="n">${n}</b>` : ""}</button>`;
  return `<nav>${b("trip", "Now")}${b("trips", "Trips", v.trips.filter((t) => t.place === 1).length)}${P.book?.pages.length ? b("book", "Protocols", P.pages().filter((p) => p.due).length) : ""}${b("messages", "Messages", unread)}${b("more", "More")}</nav>`;
}

const stop = (label, s, main, t) => `<div class="stop ${main ? "next" : ""}"><small>${label}</small><strong>${esc(s.name || "Not shown yet")}</strong>
  ${main && s.lat != null ? `<a class="plain" target="_blank" rel="noreferrer" href="https://www.google.com/maps/dir/?api=1&destination=${s.lat},${s.lon}">${svg("go")}Directions</a>` : ""}
  ${main && s.name && s.lat == null ? '<p class="small mute">No map position. Ask dispatch for the address.</p>' : ""}</div>`;

function details(t) {
  if (t.hidden) return `<p class="mute">${t.status === "completed" ? "Patient details are gone from this phone now the trip is clear." : "Patient details show from one hour before the shift, or when you clock in."}</p>`;
  if (covered) return `<button class="cover" data-do="uncover"><strong>Patient details are hidden</strong><span>${needPin ? "Enter your PIN to show them" : "Touch to show them"}</span></button>`;
  const row = (k, x) => (x ? `<div><dt>${k}</dt><dd>${esc(x)}</dd></div>` : "");
  return `<dl class="facts">${row("Patient", t.patient_name || "Not known yet")}${row("Needs", t.needs)}${row("Reason", t.reason)}${row("Weight", t.weight_lb ? `${t.weight_lb} lb` : "")}${row("Level", level(t.level))}</dl>`;
}

function tripCard(t, now) {
  const to = t.place >= 4;
  const when = t.arrive_at && (t.place === 2 || t.place === 4) ? `<p class="eta ${t.late_minutes > 5 ? "late" : ""}">There about <strong>${time(t.arrive_at)}</strong>${t.late_minutes > 5 ? `, ${t.late_minutes} min late` : ""}</p>` : "";
  const chart = t.place >= 2 && P.day.chart_url ? `<a class="plain wide" target="chart" rel="noreferrer" href="${esc(P.day.chart_url)}/#trip=${encodeURIComponent(t.trip_id)}">${svg("chart")}Open the chart</a>` : "";
  const steps = `<ol class="steps">${Object.entries(STEP_NAMES).map(([k, name], i) => { const d = t.done[k]; return `<li class="${t.place >= i + 2 ? "done" : ""} ${d?.state === "waiting" ? "wait" : ""}"><span>${name}</span><time>${d ? time(d.at) : t.place >= i + 2 ? "done" : ""}</time>${d?.odometer_tenths != null ? `<small>${miles(d.odometer_tenths)}</small>` : ""}</li>`; }).join("")}</ol>`;
  return `<article class="trip" data-k="${t.trip_id}">
    <div class="line"><h1>${t.emergency ? '<span class="tag red">Emergency</span>' : `Pickup ${time(t.pickup_at)}`}</h1>${t.appointment_at ? `<span>Due there ${time(t.appointment_at)}</span>` : ""}</div>
    ${t.will_call && t.place < 2 ? '<p class="note">Waiting for the patient to call ready.</p>' : ""}${when}
    ${stop("From", t.pickup, now && !to && t.place < 3, t)}${stop("To", t.dropoff, now && (to || t.place === 3), t)}
    ${details(t)}${chart}${now || t.place > 1 ? steps : ""}</article>`;
}

function bigButton(v) {
  const u = P.canUndo(), s = v.shift, c = v.current;
  if (u?.action.kind === "step") return `<div class="act"><button class="undo" data-do="undo"><strong>${STEP_NAMES[u.action.body.step]}, ${time(u.action.at)}</strong><span>Touch to take it back</span><i data-k="${u.n}"></i></button></div>`;
  if (!s) return "";
  if (!s.in_at && Date.parse(s.start_at) - P.realNow() > 2 * 3600e3) return "";
  if (!s.in_at) return `<div class="act"><button class="go" data-do="clock_in"><strong>Clock in</strong><span>${esc(s.vehicle_name)}</span></button></div>`;
  if (!s.on) return "";
  if (!s.checked_by && !(c?.place > 1) && !c?.emergency) return `<div class="act"><button class="go" data-do="check"><strong>Check the vehicle</strong><span>${esc(s.vehicle_name)}, about 3 minutes</span></button></div>`;
  if (!c?.next) return "";
  if (c.next === "arrived" && !P.mayType()) return `<div class="act two"><div class="go wait"><strong>At drop-off</strong><span>Opens when you stop</span></div><button class="plain" data-do="not_driving">I am not driving</button></div>`;
  const where = { enroute: `to ${c.pickup.name}`, on_scene: `at ${c.pickup.name}`, transporting: P.mayType() ? "then the odometer" : "without the odometer, you are moving", arrived: "then the odometer", completed: "ready for the next trip" }[c.next];
  return `<div class="act"><button class="go ${c.emergency ? "hot" : ""}" data-do="step" data-trip="${c.trip_id}" data-step="${c.next}"><strong>${STEP_NAMES[c.next]}</strong><span>${esc(where)}</span></button></div>`;
}

function nowTab(v) {
  const s = v.shift, notes = (P.day?.notices || []).map((n) => `<p class="note">${esc(n.message)}</p>`).join("");
  if (!P.day) return `<section class="empty"><h1>Hello, ${esc(P.person.name.split(" ")[0])}</h1><p>Your shift shows here once the phone has a signal.</p></section>`;
  if (!s) return `${notes}<section class="empty"><h1>No shift coming up</h1><p>${P.day.open_shifts.length ? "There are open shifts you can ask for under More." : "When dispatch gives you a shift, it shows here."}</p></section>`;
  const facts = `<section class="shift"><h1>${s.on ? "On shift" : `${day(s.start_at)}`}</h1><p class="hours">${time(s.start_at)} to ${time(s.end_at)}</p>
    <p>${s.partners.length ? `With ${s.partners.map((m) => `${esc(m.name)}, ${esc(m.cert)}`).join("; ")}` : "Nobody else is on this shift yet"}</p>
    ${s.on ? `<p class="mute">Clocked in ${time(s.in_at)}${s.checked_by ? `. Vehicle checked by ${esc(s.checked_by === P.person.name ? "you" : s.checked_by)}` : ""}</p>` : ""}
    ${s.vehicle_out ? '<p class="note">This vehicle is out of service. Dispatch is arranging what comes next.</p>' : ""}${s.dropped ? '<p class="note">Dispatch took this unit off the road.</p>' : ""}</section>`;
  const rules = !s.in_at ? '<p class="mute small">You can clock in from two hours before the start. While you are clocked in, this phone shares where the vehicle is with dispatch. It stops when you clock out.</p>' : "";
  if (v.current && (s.on || v.current.place > 1)) return notes + gpsNote(s) + tripCard(v.current, true);
  return `${notes}${gpsNote(s)}${facts}${rules}${s.on ? `<p class="empty">No trip right now. The phone tells you when one comes.</p>` : v.trips.length ? `<p>${v.trips.length === 1 ? "1 trip" : `${v.trips.length} trips`} planned so far.</p>` : ""}`;
}
const gpsNote = (s) => (s.on && gps ? `<p class="note">${gps}</p>` : "");

function tripsTab(v) {
  if (look) { const t = v.trips.find((x) => x.trip_id === look); if (t) return `<button class="link" data-do="back">All trips</button>${tripCard(t, t.trip_id === v.current?.trip_id)}`; }
  if (!v.trips.length) return '<section class="empty"><h1>No trips yet</h1><p>Trips dispatch gives your unit show here.</p></section>';
  const word = (t) => (t.place === 6 ? "Clear" : t.place > 1 ? STEP_NAMES[t.status] : t.will_call ? "Waiting for the call" : "");
  return `<h1>Trips</h1><ul class="rows">${v.trips.map((t) => `<li><button data-do="look" data-trip="${t.trip_id}" class="${t.place === 6 ? "old" : ""}"><time>${time(t.pickup_at)}</time><span><strong>${t.hidden ? (t.place === 6 ? "Trip done" : "Details come later") : esc(t.pickup.name)}</strong>${t.hidden ? "" : `<small>to ${esc(t.dropoff.name)}</small>`}</span><em class="${t.emergency && t.place < 6 ? "red" : ""}">${t.emergency && t.place < 2 ? "Emergency" : word(t)}</em></button></li>`).join("")}</ul>`;
}

// ---------- protocols ----------

const strong = (w) => esc(w).replace(/\*\*(.+?)\*\*/g, "<strong>$1</strong>");
const dayOf = (d) => new Date(`${d}T12:00:00Z`).toLocaleDateString("en-US", { timeZone: "UTC", month: "short", day: "numeric" });
// A step for a higher level than the reader's is paler.
function pageText(text) {
  const me = levelOf(P.person.cert), up = (i) => (above(i.level, me) ? ' class="up"' : ""), say = (i) => `${i.level ? `<b class="lv">${i.level === "paramedic" ? "Paramedic" : i.level.toUpperCase()}</b> ` : ""}${strong(i.words)}`;
  return `<div class="read">${parse(text).map((b) => ({
    head: () => `<h${b.deep}>${strong(b.words)}</h${b.deep}>`, warn: () => `<div class="careful">${b.items.map((i) => `<p>${strong(i.words)}</p>`).join("")}</div>`,
    list: () => `<ul>${b.items.map((i) => `<li${up(i)}>${say(i)}</li>`).join("")}</ul>`, steps: () => `<ol>${b.items.map((i) => `<li${up(i)}>${say(i)}</li>`).join("")}</ol>`,
    table: () => `<div class="roll"><table>${b.items.map((r, n) => `<tr>${r.map((c) => (n ? `<td>${strong(c)}</td>` : `<th>${strong(c)}</th>`)).join("")}</tr>`).join("")}</table></div>`, text: () => b.items.map((i) => `<p${up(i)}>${say(i)}</p>`).join(""),
  })[b.kind]()).join("")}</div>`;
}
function bookTab() {
  const all = P.pages(), p = all.find((x) => x.doc_id === leaf);
  if (p) return pageView(p);
  const due = all.filter((x) => x.due).sort((a, b) => a.due.localeCompare(b.due)), hits = find(all, words);
  const line = (x, note = "") => `<li data-k="${note ? "due" : "p"}${esc(x.doc_id)}"><button data-do="page" data-id="${esc(x.doc_id)}"><span class="num">${esc(x.section)}</span><span><strong>${esc(x.title)}</strong>${note ? `<small>${note}</small>` : ""}</span></button></li>`;
  return `<h1>Protocols</h1>${P.mayType() ? `<input type="search" data-find aria-label="Find a page by any word in it" placeholder="Find by any word" value="${esc(words)}">` : '<p class="note">Typing is off while you are moving. <button class="link" data-do="not_driving">I am not driving</button></p>'}
    ${due.length && !words ? `<h2>For you to read</h2><ul class="rows pages">${due.map((x) => line(x, `By ${dayOf(x.due)}${x.ask.change ? `. New: ${esc(x.ask.change)}` : ""}`)).join("")}</ul><h2>All pages</h2>` : ""}
    <ul class="rows pages">${hits.map((x) => line(x)).join("")}</ul>${hits.length ? "" : '<p class="empty">No page has all of these words.</p>'}`;
}
function pageView(p) {
  const v = p.shown, a = p.ask;
  const file = v.file ? `<button class="plain wide" data-do="file" data-id="${esc(v.version_id)}" data-name="${esc(v.file)}">${esc(v.file)}${kept.has(v.version_id) ? "" : ", needs a signal"}</button>` : "";
  return `<button class="link" data-do="book_back">All pages</button><h1>${esc(p.title)}</h1><p class="mute small">${p.section ? `Page ${esc(p.section)}. ` : ""}Version ${v.number}, signed by ${esc(v.signed_name)}.</p>
    ${!p.version ? `<p class="note">It does not count yet. It begins on ${dayOf(v.from_date)}.</p>` : p.next ? `<p class="note"><strong>This changes on ${dayOf(p.next.from_date)}.</strong> ${esc(p.next.change)}</p>` : p.due && v.change ? `<p class="note"><strong>New:</strong> ${esc(v.change)}</p>` : ""}
    ${pageText(v.text)}${file}
    ${p.due ? `${a !== v ? `<h2>From ${dayOf(a.from_date)} on</h2>${pageText(a.text)}` : ""}<form class="form page-read" data-form="read_page" data-k="r${esc(a.version_id)}" data-id="${esc(p.doc_id)}" data-version="${esc(a.version_id)}">${a.questions.map((q, i) => `<fieldset><legend>${esc(q.ask)}</legend><div class="pick down">${q.options.map((o, k) => `<label><input type="radio" name="q${i}" value="${k}" required><span>${esc(o)}</span></label>`).join("")}</div></fieldset>`).join("")}<p class="err" role="alert">${esc(wrong)}</p><button class="main big wide">I have read and understood it</button></form>` : p.read_at && p.read_by ? '<p class="mute">You have read this.</p>' : ""}`;
}
// The PDFs are kept on the phone too, apart from everything else because they are large.
async function keepFiles() {
  if (!globalThis.caches || !P.book || !P.token) return;
  try {
    const c = await caches.open("crew-book"), want = new Set(P.book.pages.flatMap((p) => [p.version, p.next]).filter((v) => v?.file).map((v) => v.version_id)), have = new Set();
    for (const r of await c.keys()) { const id = decodeURIComponent(new URL(r.url).pathname.split("/").pop()); if (want.has(id)) have.add(id); else await c.delete(r); }
    kept = have;
    for (const id of want) if (!have.has(id)) {
      const r = await fetch(`/api/v1/book/files/${encodeURIComponent(id)}`, { headers: { Authorization: `Bearer ${P.token}` } });
      if (r.ok) { await c.put(`/crew-book/${encodeURIComponent(id)}`, r); kept.add(id); }
    }
  } catch { /* no signal, or no room: the next try is with the next book or the next start */ }
}

function messagesTab() {
  if (covered && needPin) return `<button class="cover" data-do="uncover"><strong>Messages are hidden</strong><span>Enter your PIN to show them</span></button>`;
  const list = [...P.day?.messages || [], ...P.waiting("message").map((m) => ({ message_id: `w${m.id}`, from_name: "", at: m.at, text: m.text, waiting: true }))];
  return `<h1>Dispatch</h1><ul class="talk">${list.map((m) => `<li data-k="m${m.message_id}" class="${m.from_name ? "in" : "out"}"><p>${esc(m.text)}</p><small>${m.from_name ? `${esc(m.from_name)}, ` : ""}${time(m.at)}${m.waiting ? ", waiting for signal" : ""}</small></li>`).join("") || '<li class="empty">No messages in the last two weeks.</li>'}</ul>`;
}
function writeBar() {
  if (covered && needPin) return "";
  if (!P.mayType()) return `<div class="act two"><p class="note">Typing is off while you are moving.</p><button class="plain" data-do="not_driving">I am not driving</button></div>`;
  return `<form class="write" data-form="message"><div class="quick">${["Running late", "Need help lifting", "Please call me"].map((q) => `<button type="button" class="plain" data-do="quick">${q}</button>`).join("")}</div><textarea name="text" rows="1" maxlength="1000" aria-label="Message to dispatch" placeholder="Message to dispatch"></textarea><button class="main">Send</button></form>`;
}

function moreTab(v) {
  const s = v.shift, d = P.day, sick = new Set(P.waiting("sick").map((x) => x.shift_id)), asked = new Set(P.waiting("shift_request").map((x) => x.shift_id));
  const shift = (o, act) => `<li><span><strong>${day(o.start_at)}, ${time(o.start_at)} to ${time(o.end_at)}</strong><small>${esc(o.vehicle_name)}, ${esc(level(o.level).toLowerCase())}${o.with.filter((m) => m.staff_id !== P.person.staff_id).length ? `, with ${o.with.filter((m) => m.staff_id !== P.person.staff_id).map((m) => esc(m.name)).join(" and ")}` : ""}</small></span>${act}</li>`;
  return `<h1>${esc(P.person.name)}</h1>
    <div class="grid">${s?.on ? `<button class="plain" data-do="breakdown">Report a breakdown</button><button class="plain" data-do="check">${s.checked_by ? "Check the vehicle again" : "Check the vehicle"}</button><button class="plain" data-do="clock_out">Clock out</button>` : ""}</div>
    ${d?.report_to?.length ? `<button class="plain wide" data-do="report">Report an injury, a complaint or something that went wrong</button>` : ""}
    ${d?.next_shifts.length ? `<h2>Your next shifts</h2><ul class="list">${d.next_shifts.map((o) => shift(o, sick.has(o.shift_id) ? "<em>Told dispatch</em>" : `<button class="plain" data-do="sick" data-shift="${o.shift_id}">I cannot work</button>`)).join("")}</ul>` : ""}
    ${s?.on ? `<button class="link" data-do="sick" data-shift="${s.shift_id}">I am sick and cannot finish this shift</button>` : ""}
    <h2>Open shifts</h2>${d?.open_shifts.length ? `<ul class="list">${d.open_shifts.map((o) => shift(o, o.asked || asked.has(o.shift_id) ? `<em>${{ waiting: "Asked", approved: "Yours", declined: "Declined" }[o.asked || "waiting"]}</em>` : `<button class="plain" data-do="ask" data-shift="${o.shift_id}">Ask for it</button>`)).join("")}</ul>` : '<p class="mute">None that fit around your own shifts.</p>'}
    ${P.stuck.length ? `<h2>Not accepted</h2><p class="mute small">Dispatch can see these too.</p><ul class="list">${P.stuck.slice(-8).reverse().map((x) => `<li><span><strong>${time(x.at)}, ${esc(x.body.step ? STEP_NAMES[x.body.step] : x.kind.replaceAll("_", " "))}</strong><small>${esc(x.why)}</small></span></li>`).join("")}</ul>` : ""}
    <h2>This phone</h2><p class="mute small">Texts and push messages are in test mode. Nothing is sent to a real phone, so keep this app open during your shift.</p>
    <div class="grid"><button class="plain" data-do="sound">Test the alarm sound</button><button class="plain" data-do="sign_out">Sign out</button></div>`;
}

function checkPage(v) {
  const items = P.day.check_items, left = items.filter((i) => !check.state[i.key]).length;
  if (!P.mayType()) return `<section class="empty"><h1>Vehicle check</h1><p>Stop the vehicle first.</p><button class="plain" data-do="not_driving">I am not driving</button></section>`;
  return `<button class="link" data-do="leave_check">Back</button><h1>Vehicle check</h1><p class="mute">${esc(v.shift?.vehicle_name || "")}</p>
    <button class="plain wide" data-do="check_odometer">Odometer: ${check.odometer == null ? "enter the reading" : miles(check.odometer)}</button>
    <ul class="check">${items.map((i) => { const s = check.state[i.key]; const b = (k, n) => `<button data-do="mark" data-key="${i.key}" data-state="${k}" aria-pressed="${s === k}">${n}</button>`;
      return `<li data-k="${i.key}"><strong>${esc(i.label)}</strong><div class="pick">${b("ok", "Good")}${b("problem", "Problem")}${b("not_fitted", "Not fitted")}</div>${s === "problem" ? `<input data-note="${i.key}" maxlength="300" placeholder="What is wrong" aria-label="What is wrong with ${esc(i.label)}" value="${esc(check.note[i.key] || "")}">${i.must ? '<p class="warn small">Do not drive until dispatch answers.</p>' : ""}` : ""}</li>`; }).join("")}</ul>
    ${photoRow(check.photos)}
    <button class="main wide big" data-do="send_check" ${left || check.odometer == null ? "disabled" : ""}>${left ? `${left} left to look at` : check.odometer == null ? "Odometer missing" : "Finish the check"}</button>`;
}
// ---------- reports ----------

const KINDS = {
  safety: [["sharps", "A needle or something sharp"], ["splash", "Blood or fluid in the eyes, mouth or broken skin"], ["airborne", "Near a patient who may have TB, measles or the like"], ["injury", "Hurt"], ["illness", "Sick from the work"], ["near", "Nobody was hurt, but it was close"]],
  incidents: [["patient", "Something went wrong with a patient"], ["device", "A device failed, or may have harmed somebody"], ["vehicle", "A crash or damage"], ["abuse", "A child, an older or a disabled person may be abused or neglected"], ["complaint", "Somebody complained"], ["property", "Something was lost or broken"], ["other", "Something else went wrong"], ["praise", "Somebody said thank you"]],
};
const HOTLINE = '<a class="plain wide" href="tel:18002525400">Call 1-800-252-5400</a>';
const callState = (child) => `<div class="careful"><p><strong>You call the state yourself${child ? ", within 24 hours" : ", now"}.</strong> Nobody can do it for you, and this report does not replace the call. In danger, call 911 first.</p>${HOTLINE}</div>`;
// What to do comes from the phone itself, because there may be no signal.
function firstThing(r) {
  const c = P.day?.care || {}, k = r.kind;
  if (["sharps", "splash", "airborne"].includes(k)) return `<div class="careful"><p><strong>${k === "airborne" ? "Ask a doctor today." : "Wash or rinse it, and see a doctor now. If you need medicine, it works best when it starts soon."}</strong></p>${c.clinic ? `<p>Go to ${esc(c.clinic)}.</p>` : "<p>Ask dispatch where to go.</p>"}${c.officer ? `<p>${esc(c.officer)} is the person to call about it.</p>` : ""}${c.officer_phone ? `<a class="plain wide" href="tel:${esc(c.officer_phone.replace(/[^+\d]/g, ""))}">Call ${esc(c.officer_phone)}</a>` : ""}</div>`;
  if (k === "injury" || k === "illness") return `<div class="careful"><p><strong>Get care first.</strong> In danger, call 911.</p></div>`;
  if (k === "abuse") return callState(r.victim !== "adult");
  if (k === "device") return '<div class="careful"><p><strong>Take the device out of use and keep it as it is.</strong> Do not clean it.</p></div>';
  return "";
}
const localTime = (ms) => { const d = new Date(ms); return new Date(ms - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16); };
function reportPage(v) {
  const r = report, to = P.day.report_to;
  if (r.done) return `<h1>Kept</h1>${firstThing(r)}<p class="after">${P.online === false ? "It goes out by itself as soon as there is a signal." : `The people who look into it get it now${r.unnamed ? ", without your name" : ""}.`}</p><button class="main big wide" data-do="leave_report">Back</button>`;
  if (!P.mayType()) return `<button class="link" data-do="leave_report">Back</button><section class="empty"><h1>Report</h1><p>Stop the vehicle first.</p><button class="plain" data-do="not_driving">I am not driving</button></section>`;
  if (!r.kind) return `<button class="link" data-do="leave_report">Back</button><h1>What happened?</h1>${[["safety", "To you or your partner"], ["incidents", "To a patient, a vehicle or somebody else"]].filter(([p]) => to.includes(p)).map(([p, t]) => `<h2>${t}</h2><ul class="rows kinds">${KINDS[p].map(([k, n]) => `<li><button data-do="report_kind" data-part="${p}" data-kind="${k}"><span><strong>${n}</strong></span></button></li>`).join("")}</ul>`).join("")}`;
  const mates = v.shift?.partners || [];
  const yes = (name, legend, now) => `<fieldset><legend>${legend}</legend><div class="pick"><label><input type="radio" name="${name}" value="yes"${now ? " checked" : ""} required><span>Yes</span></label><label><input type="radio" name="${name}" value="no"${now ? "" : " checked"}><span>No</span></label></div></fieldset>`;
  return `<button class="link" data-do="report_back">Something else</button><h1>${KINDS[r.part].find(([k]) => k === r.kind)[1]}</h1>${firstThing(r)}
    <form class="form" data-form="report" data-k="report-${r.kind}">
    ${r.part === "safety" && mates.length ? `<fieldset><legend>Who?</legend><div class="pick">${[[P.person.staff_id, "Me"], ...mates.map((m) => [m.staff_id, m.name])].map(([id, n], i) => `<label><input type="radio" name="who" value="${esc(id)}"${i ? "" : " checked"}><span>${esc(n)}</span></label>`).join("")}</div></fieldset>` : ""}
    ${r.kind === "abuse" ? `<fieldset><legend>Who is it about?</legend><div class="pick down"><label><input type="radio" name="victim" value="child" data-victim checked><span>A child</span></label><label><input type="radio" name="victim" value="adult" data-victim><span>Somebody of 65 or more, or with a disability</span></label></div></fieldset>` : ""}
    <label>${r.kind === "praise" ? "What did they say?" : "In a few words"}<textarea name="happened" rows="4" maxlength="2000" required></textarea></label>
    <label>Where<input name="where" maxlength="200" value="${esc(r.where)}"></label>
    <label>When<input name="when" type="datetime-local" value="${esc(r.when)}" max="${localTime(P.realNow() + 60000)}" required></label>
    ${r.kind === "sharps" ? yes("blood", "Had it touched another person\u2019s blood, or might it have?", true) : ""}
    ${r.kind === "vehicle" ? yes("injured", "Was anybody hurt?", false) + yes("damaged", "Is the vehicle damaged, or was a patient aboard?", true) : ""}
    ${r.part === "incidents" && !["praise", "complaint"].includes(r.kind) ? '<label class="tick"><input type="checkbox" name="unnamed"> Leave my name out</label><p class="mute small">The managers then see \u201cSomebody who works here\u201d, and no vehicle, trip or partner. Do not write a name into the text either. The crew server still notes that you sent a report, and when, but not what it said.</p>' : ""}
    <button class="main big wide">Send the report</button></form>`;
}
const photoRow = (list) => `<div class="photos">${list.map((p) => `<img src="${p.url}" alt="Photo ${list.indexOf(p) + 1}">`).join("")}<label class="plain">Add a photo<input type="file" accept="image/*" capture="environment" data-photo></label></div>`;

function overlays(v) {
  const e = P.emergency(), partner = P.day?.partner_emergency, call = v.trips.find((t) => t.must_answer);
  if (e && showSOS) {
    const say = { sending: ["Sending your emergency", P.online === false ? "No signal. Call 911 or use the radio now. The phone keeps trying." : "Hold on."], sent: ["Dispatch has your emergency", "Waiting for a person to answer."], unanswered: ["Nobody has answered yet", "Call 911 or use the radio now. Dispatch keeps being told."], answered: [`${e.by} has answered`, `At ${time(e.at)}. Help is being arranged.`] }[e.state];
    return `<div class="full ${e.state === "answered" ? "good" : "red"}" role="alertdialog" aria-label="Emergency"><h1>${esc(say[0])}</h1><p>${esc(say[1])}</p><a class="call" href="tel:911">Call 911</a><button data-do="hide_sos">Back to the trip</button><button data-hold="over">I am safe. Hold to end this.</button></div>`;
  }
  if (partner && !silent.has(partner.emergency_id)) return `<div class="full red" role="alertdialog" aria-label="Emergency"><h1>${esc(partner.name)} called an emergency</h1><p>At ${time(partner.at)}. ${partner.acked_at ? `${esc(partner.acked_by)} at dispatch has answered.` : "Dispatch has not answered yet."}</p><a class="call" href="tel:911">Call 911</a><button data-do="silence" data-id="${partner.emergency_id}">I know, stop the sound</button></div>`;
  if (call) return `<div class="full red" role="alertdialog" aria-label="New emergency trip"><h1>Emergency trip</h1><p>${covered && needPin ? "Touch Got it, then enter your PIN for the details." : `${esc(call.pickup.name)}<br>${esc(call.reason)}`}</p><button class="got" data-do="got_it" data-trip="${call.trip_id}">Got it</button></div>`;
  return "";
}

function render() {
  if (!P.person) {
    morph($("#app"), `<main class="signin"><svg viewBox="0 0 64 64" class="logo"><rect width="64" height="64" rx="12" class="m1"/><path d="M32 10c-8.3 0-15 6.7-15 15 0 11 15 28 15 28s15-17 15-28c0-8.3-6.7-15-15-15z" class="m2"/><path d="M25 25.5l5.3 5.3L40 21" class="m3"/></svg>
      <h1>Loaded Mile crew</h1><form data-form="signin"><label>Staff ID<input name="staff" autocomplete="username" autocapitalize="characters" spellcheck="false" required></label><label>PIN<input name="pin" type="password" inputmode="numeric" autocomplete="current-password" required></label><p class="err" role="alert"></p><button class="main big wide">Sign in</button></form>
      ${window.sample ? '<p class="mute small">Made-up people only. Try CRW-CEDAR-01 with PIN 246810.</p>' : ""}</main>`);
    return;
  }
  const v = P.view(), over = overlays(v), e = P.emergency();
  const page = report && P.day ? reportPage(v) : check ? checkPage(v) : { trip: nowTab, trips: tripsTab, book: bookTab, messages: messagesTab, more: moreTab }[tab](v);
  morph($("#app"), `${top(v)}${storageProblem ? `<p class="bar red">${esc(storageProblem)}</p>` : ""}${e && !showSOS ? `<button class="bar ${e.state === "answered" ? "good" : "red"}" data-do="show_sos">${e.state === "answered" ? "Emergency answered" : "Emergency not answered yet"}. Touch to open.</button>` : ""}
    <main id="page" data-k="${report ? `report${report.kind || ""}${report.done || ""}` : check ? "check" : tab}${look || ""}${tab === "book" && leaf ? leaf : ""}">${page}</main>${check || report ? "" : tab === "messages" ? writeBar() : tab === "book" ? "" : bigButton(v)}${check || report ? "" : bottom(v)}${over ? `<div data-k="over">${over}</div>` : ""}`);
  const loud = P.day?.partner_emergency && !silent.has(P.day.partner_emergency.emergency_id) || v.trips.some((t) => t.must_answer);
  if (loud) siren(); else quiet();
  locate(v);
  const newest = Math.max(0, ...(P.day?.messages || []).filter((m) => m.from_name).map((m) => m.message_id));
  if (seenMessages !== null && newest > seenMessages) ping();
  if (P.day) seenMessages = newest;
  if (tab === "messages" && !check && !(covered && needPin) && !document.hidden && newest > (P.readTo || 0)) { P.readTo = newest; if (P.day.messages.some((m) => m.from_name && !m.read_at)) add("read", { up_to: newest }); }
  document.title = v.trips.some((t) => t.must_answer) ? "Open the crew app" : "Loaded Mile crew";
}

// ---------- doing things ----------

async function add(kind, body, more) {
  try { storageProblem = ""; const id = await P.record(kind, body, more); soon(); return id; } catch (e) { storageProblem = `Not saved: ${e.message}`; render(); throw e; }
}

function soon(ms = 0) { clearTimeout(turn); turn = setTimeout(loop, ms); }
let looping = false;
async function loop() {
  if (looping) return;
  looping = true;
  try { await P.sync(); } finally { looping = false; soon(P.wait()); }
}

// odometer asks for a reading with big keys. It gives {tenths}, {note}, or nothing.
function odometer(title, { skip = "I cannot read it", last = null, check = null } = {}) {
  return sheet(`<div class="odo"><h2>${esc(title)}</h2><p class="small mute">${last === null ? "Miles, as the vehicle shows them" : `Last reading ${miles(last)}`}</p><output class="mono" aria-live="polite">&nbsp;</output><p class="err" role="alert"></p>
    <div class="keys">${["1", "2", "3", "4", "5", "6", "7", "8", "9", ".", "0", "del"].map((k) => `<button data-key="${k}" ${k === "del" ? 'aria-label="Delete"' : ""}>${k === "del" ? "&#9003;" : k}</button>`).join("")}</div>
    <button class="main big wide" data-save disabled>Save</button><div class="grid">${skip ? `<button class="plain" data-skip>${skip}</button>` : ""}<button class="plain" data-cancel>Back</button></div></div>`, (d, done) => {
    let t = "", sure = false;
    const show = () => { $("output", d).textContent = t || "\u00a0"; $("[data-save]", d).disabled = !/\d/.test(t); $(".err", d).textContent = ""; $("[data-save]", d).textContent = "Save"; sure = false; };
    const key = (k) => { if (k === "del") t = t.slice(0, -1); else if (k === "." ? !t.includes(".") && t : /\.\d$/.test(t) === false && t.replace(".", "").length < 7 && (t.includes(".") || t.length < 6)) t += k; show(); };
    d.addEventListener("click", (e) => { const k = e.target.closest("[data-key]"); if (k) key(k.dataset.key); });
    d.onkeydown = (e) => { if (/^[0-9.]$/.test(e.key)) key(e.key); else if (e.key === "Backspace") key("del"); };
    if (skip) $("[data-skip]", d).onclick = () => done({ note: "unreadable" });
    $("[data-save]", d).onclick = () => {
      const [a, b = "0"] = t.split("."), tenths = +a * 10 + +(b || 0), why = check?.(tenths);
      if (why && !sure) { sure = true; $(".err", d).textContent = `Please look again: ${why}.`; $("[data-save]", d).textContent = "It really says this"; return; }
      done({ tenths, note: why ? "checked" : "" });
    };
  });
}

async function doStep(trip, step) {
  const t = P.view().trips.find((x) => x.trip_id === trip);
  if (t?.next !== step) return; // the screen was a moment old
  let r = {};
  if (step === "transporting" || step === "arrived") {
    if (P.mayType()) {
      // The time that counts is when the button was touched, not when the reading was typed.
      const at = P.realNow();
      r = await odometer(STEP_NAMES[step], { last: P.lastOdometer(), check: (n) => P.doubt(trip, n) });
      if (!r) return;
      r.at = at;
    } else if (step === "arrived") return; else r = { note: "moving" };
  }
  const out = await P.step(trip, { odometer: r.tenths ?? null, note: r.note || "", at: r.at }).catch((e) => { storageProblem = `Not saved: ${e.message}`; render(); return {}; });
  if (out.busy) toast("Clear the trip you are on first.");
  if (out.problem) toast(`Please look again: ${out.problem}.`);
  if (out.step) { buzz(60); storageProblem = ""; tab = "trip"; soon(P.wait()); }
}

async function shrink(file) {
  const img = await createImageBitmap(file), k = Math.min(1, 1600 / Math.max(img.width, img.height)), c = document.createElement("canvas");
  c.width = Math.round(img.width * k); c.height = Math.round(img.height * k);
  c.getContext("2d").drawImage(img, 0, 0, c.width, c.height);
  const b = await new Promise((ok) => c.toBlob(ok, "image/jpeg", 0.8));
  return { photo_id: uuid(), jpeg: new Uint8Array(await b.arrayBuffer()), url: c.toDataURL("image/jpeg", 0.5) };
}
const plainPhotos = (l) => l.map(({ photo_id, jpeg }) => ({ photo_id, jpeg }));

async function breakdown() {
  const v = P.view(), photos = [];
  if (!P.mayType()) return toast("Stop first, or touch I am not driving.", "I am not driving", () => { P.notDriving(); breakdown(); });
  const aboard = v.current?.place === 4 || v.current?.place === 5;
  const b = await sheet(`<form class="form"><h2>What is wrong with ${esc(v.shift.vehicle_name)}?</h2><div class="pick wrap">${["Flat tire", "Engine warning light", "Will not start", "Overheating", "Stretcher lock", "Crash", "Something else"].map((x) => `<label><input type="radio" name="what" value="${x}" required><span>${x}</span></label>`).join("")}</div>
    <input name="more" maxlength="250" placeholder="Anything to add" aria-label="Anything to add">
    <fieldset><legend>Can it be driven safely?</legend><div class="pick"><label><input type="radio" name="drive" value="yes" required><span>Yes</span></label><label><input type="radio" name="drive" value="no"><span>No</span></label></div></fieldset>
    <fieldset><legend>Is a patient aboard?</legend><div class="pick"><label><input type="radio" name="aboard" value="yes" ${aboard ? "checked" : ""} required><span>Yes</span></label><label><input type="radio" name="aboard" value="no" ${aboard ? "" : "checked"}><span>No</span></label></div></fieldset>
    <div data-photos>${photoRow(photos)}</div><button class="main big wide">Tell dispatch</button><button type="button" class="plain wide" data-cancel>Back</button></form>`, (d, done) => {
    d.addEventListener("change", async (e) => { if (!e.target.matches("[data-photo]") || !e.target.files[0]) return; photos.push(await shrink(e.target.files[0])); $("[data-photos]", d).innerHTML = photoRow(photos); });
    $("form", d).onsubmit = (e) => { e.preventDefault(); done(Object.fromEntries(new FormData(e.target))); };
  });
  if (!b) return;
  const fix = P.lastFix;
  await add("breakdown", { shift_id: v.shift.shift_id, trip_id: v.current?.place > 1 ? v.current.trip_id : "", what: [b.what, b.more].filter(Boolean).join(". "), can_drive: b.drive === "yes", patient_aboard: b.aboard === "yes", odometer_tenths: null, lat: fix?.lat ?? null, lon: fix?.lon ?? null, photo_ids: photos.map((p) => p.photo_id) }, { photos: plainPhotos(photos) });
  toast(P.online === false ? "Saved. No signal: use the radio too." : "Dispatch has been told.");
}

const ask = (title, words, yes) => sheet(`<div class="form"><h2>${esc(title)}</h2><p>${esc(words)}</p><button class="main big wide" data-yes>${esc(yes)}</button><button class="plain wide" data-cancel>Back</button></div>`, (d, done) => { $("[data-yes]", d).onclick = () => done(true); });

async function uncover() {
  if (needPin) {
    const ok = await sheet(`<form class="form"><h2>Your PIN, ${esc(P.person.name.split(" ")[0])}</h2><input name="pin" type="password" inputmode="numeric" autocomplete="current-password" aria-label="PIN" required autofocus><p class="err" role="alert"></p><button class="main big wide">Open</button><button type="button" class="plain wide" data-cancel>Back</button></form>`, (d, done) => {
      $("form", d).onsubmit = async (e) => {
        e.preventDefault();
        try { if (await P.checkPIN(e.target.pin.value)) done(true); else { $(".err", d).textContent = "That PIN does not match."; e.target.pin.value = ""; } } catch (x) { $(".err", d).textContent = x.message; }
      };
    });
    if (!ok) return;
    needPin = false;
  }
  covered = false;
  touched = performance.now();
  render();
}

const acts = {
  tab: (b) => { tab = b.dataset.tab; look = null; leaf = null; words = ""; wrong = ""; render(); $("#page").scrollTop = tab === "messages" ? 1e9 : 0; },
  page: (b) => { leaf = b.dataset.id; wrong = ""; render(); $("#page").scrollTop = 0; }, book_back: () => { leaf = null; wrong = ""; render(); },
  file: async (b) => {
    const r = await globalThis.caches?.open("crew-book").then((c) => c.match(`/crew-book/${encodeURIComponent(b.dataset.id)}`)).catch(() => null) || await fetch(`/api/v1/book/files/${encodeURIComponent(b.dataset.id)}`, { headers: { Authorization: `Bearer ${P.token}` } }).catch(() => null);
    if (!r?.ok) return toast("This file is not on the phone yet, and there is no signal.");
    const a = document.createElement("a");
    a.href = URL.createObjectURL(await r.blob()); a.download = b.dataset.name; a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 60000);
  },
  look: (b) => { look = b.dataset.trip; render(); }, back: () => { look = null; render(); },
  step: (b) => doStep(b.dataset.trip, b.dataset.step),
  undo: async () => { await P.undo(); render(); soon(); },
  clock_in: () => add("clock_in", { shift_id: P.view().shift.shift_id }),
  clock_out: async () => {
    const v = P.view(), early = Date.parse(v.shift.end_at) - P.realNow();
    if (v.trips.some((t) => t.place > 1 && t.place < 6)) return toast("Clear your trip first.");
    if (!(await ask("Clock out?", early > 5 * 60000 ? `Your shift ends at ${time(v.shift.end_at)}. Clocking out stops sharing where the vehicle is.` : "Clocking out stops sharing where the vehicle is.", "Clock out"))) return;
    await add("clock_out", { shift_id: v.shift.shift_id });
  },
  not_driving: () => { P.notDriving(); render(); },
  check: () => { check = { state: {}, note: {}, photos: [], odometer: null }; render(); $("#page").scrollTop = 0; },
  leave_check: async () => { if (!Object.keys(check.state).length || await ask("Leave the check?", "What you marked so far is not kept.", "Leave")) { check = null; render(); } },
  check_odometer: async () => { const r = await odometer("Odometer", { skip: null, last: P.view().shift?.odometer_tenths ?? null, check: (n) => P.doubt("", n) }); if (r) { check.odometer = r.tenths; render(); } },
  mark: (b) => { check.state[b.dataset.key] = b.dataset.state; render(); },
  send_check: async () => {
    const s = P.view().shift, c = check;
    await add("check", { shift_id: s.shift_id, vehicle_id: s.vehicle_id, odometer_tenths: c.odometer, items: P.day.check_items.map((i) => ({ key: i.key, state: c.state[i.key], note: c.state[i.key] === "problem" ? c.note[i.key] || "" : "" })), photo_ids: c.photos.map((p) => p.photo_id) }, { photos: plainPhotos(c.photos) });
    check = null; tab = "trip"; render();
  },
  breakdown,
  report: () => { report = {}; render(); },
  report_kind: (b) => { const c = P.view().current, at = localTime(P.realNow()); report = { part: b.dataset.part, kind: b.dataset.kind, at, when: at, where: c?.place > 1 && !c.hidden ? (c.place === 5 ? c.dropoff.name : c.place === 3 ? c.pickup.name : "In the ambulance") : "" }; render(); $("#page").scrollTop = 0; },
  report_back: () => { report = {}; render(); },
  leave_report: async () => { if (report?.done || !$("[data-form=report] textarea")?.value.trim() || await ask("Leave the report?", "What you wrote is not kept.", "Leave")) { report = null; render(); } },
  sick: async (b) => { if (await ask("Tell dispatch you cannot work?", "They will look for someone to take your place. You do not need to say why.", "Tell dispatch")) { await add("sick", { shift_id: b.dataset.shift, trip_id: "" }); toast(P.online === false ? "Saved. No signal: please call dispatch too." : "Dispatch has been told."); } },
  ask: async (b) => { await add("shift_request", { shift_id: b.dataset.shift, trip_id: "" }); toast("Asked. Dispatch decides."); },
  quick: async (b) => { await add("message", { text: b.textContent }); $("#page").scrollTop = 1e9; },
  got_it: async (b) => { await add("got_it", { trip_id: b.dataset.trip, shift_id: P.view().shift.shift_id }); tab = "trip"; look = null; render(); if (covered) uncover(); },
  silence: (b) => { silent.add(b.dataset.id); render(); },
  hide_sos: () => { showSOS = false; render(); }, show_sos: () => { showSOS = true; render(); },
  sound: () => { wake(); siren(); setTimeout(() => { quiet(); toast(canSound() ? "That is the alarm. If you did not hear it, turn the volume up and the silent switch off." : "This phone did not allow the sound. Touch the button again."); }, 2300); },
  uncover,
  status: () => { const n = P.queue.length; toast(P.needSignIn ? "Sign in again so your entries can be sent. They are all still here." : P.trouble || (n ? `${n} saved on this phone. They go out in order as soon as there is a signal.` : "Everything on this phone has reached the server.")); if (P.needSignIn) again(); else soon(); },
  sign_out: async () => {
    if (P.view().shift?.on && !(await ask("Sign out while clocked in?", "You stay clocked in, but this phone stops telling you about trips.", "Sign out"))) return;
    if (!(await P.signOut())) return toast("Some entries have not been sent yet. Sign out when you have a signal.");
    globalThis.caches?.delete("crew-book").catch(() => {}); kept = new Set(); keptFor = "";
    tab = "trip"; leaf = null; check = null; report = null; quiet(); render();
  },
};

// again signs the same person in after their session ended. Nothing on the phone is lost.
const again = () => sheet(`<form class="form"><h2>Sign in again, ${esc(P.person.name.split(" ")[0])}</h2><p>Your entries are safe on this phone.</p><input name="pin" type="password" inputmode="numeric" autocomplete="current-password" aria-label="PIN" required><p class="err" role="alert"></p><button class="main big wide">Sign in</button><button type="button" class="plain wide" data-cancel>Back</button></form>`, (d, done) => {
  $("form", d).onsubmit = async (e) => { e.preventDefault(); try { await P.signIn(P.person.staff_id, e.target.pin.value); P.needSignIn = false; covered = needPin = false; done(true); soon(); } catch (x) { $(".err", d).textContent = x.status ? x.message : "No signal. Try again in a moment."; } };
});

const holds = {
  emergency: async () => {
    const v = P.view(), fix = P.lastFix && P.realNow() - P.lastFix.at < 10 * 60000 ? P.lastFix : null;
    showSOS = true;
    if (P.emergency()) return render();
    buzz([80, 60, 80]);
    await add("emergency", { shift_id: v.shift?.shift_id || "", trip_id: v.current?.trip_id || "", lat: fix?.lat ?? null, lon: fix?.lon ?? null });
    P.sync(true).finally(() => soon(P.wait()));
    if (!fix) navigator.geolocation?.getCurrentPosition(() => {}, () => {});
  },
  over: async () => { const e = P.emergency(); if (e) await add("emergency_over", { emergency_id: e.id }); },
};

// ---------- events ----------

document.addEventListener("click", (e) => {
  const b = e.target.closest("[data-do]");
  if (b && !b.disabled) Promise.resolve(acts[b.dataset.do](b)).catch((x) => toast(x.message));
});
let holding;
const letGo = () => { clearTimeout(holding?.timer); holding?.el.classList.remove("holding"); holding = null; };
function hold(el) {
  letGo();
  el.classList.add("holding");
  holding = { el, timer: setTimeout(() => { const k = el.dataset.hold; letGo(); Promise.resolve(holds[k]()).catch((x) => toast(x.message)); }, 2000) };
}
document.addEventListener("pointerdown", (e) => { const b = e.target.closest("[data-hold]"); if (b) { b.setPointerCapture?.(e.pointerId); hold(b); } });
for (const k of ["pointerup", "pointercancel", "blur"]) addEventListener(k, letGo);
document.addEventListener("contextmenu", (e) => { if (e.target.closest("[data-hold]")) e.preventDefault(); });
document.addEventListener("keydown", (e) => { const b = e.target.closest?.("[data-hold]"); if (b && (e.key === "Enter" || e.key === " ")) { e.preventDefault(); if (!e.repeat) hold(b); } });
document.addEventListener("keyup", (e) => { if (e.target.closest?.("[data-hold]")) letGo(); });
document.addEventListener("submit", async (e) => {
  const kind = e.target.dataset.form;
  if (!kind) return;
  e.preventDefault();
  const f = e.target;
  if (kind === "message") {
    const text = f.text.value.trim();
    if (!text) return;
    await add("message", { text });
    f.text.value = "";
    render();
    $("#page").scrollTop = 1e9;
  } else if (kind === "report") {
    const v = P.view(), g = (k) => new FormData(f).get(k) || "", at = new Date(g("when")).getTime(), sent = { ...report, victim: g("victim") || "", unnamed: !!g("unnamed") };
    await add("report", { part: sent.part, kind: sent.kind, happened: g("happened").trim(), where: g("where").trim(), happened_at: new Date(g("when") === sent.at ? P.realNow() : at).toISOString(), staff_id: g("who"), blood: g("blood") === "yes", victim: sent.victim, injured: g("injured") === "yes", damaged: g("damaged") === "yes", unnamed: sent.unnamed, shift_id: v.shift?.shift_id || "", trip_id: v.current?.place > 1 ? v.current.trip_id : "" });
    report = { ...sent, done: true };
    render();
    $("#page").scrollTop = 0;
  } else if (kind === "read_page") {
    const p = P.pages().find((x) => x.doc_id === f.dataset.id), a = p?.ask;
    if (a?.version_id !== f.dataset.version) return render(); // another version came meanwhile
    const answers = a.questions.map((_, i) => Number(new FormData(f).get(`q${i}`)));
    wrong = answers.some((x, i) => x !== a.questions[i].right) ? "One answer is not right. Look at the page again." : "";
    if (wrong) return render();
    try { await P.readPage(p.doc_id, a.version_id, answers); toast("Kept, with your name and the time."); soon(); } catch (x) { storageProblem = `Not saved: ${x.message}`; render(); }
  } else {
    const b = $("button", f);
    b.disabled = true;
    try { await P.signIn(f.staff.value.trim().toUpperCase(), f.pin.value); covered = needPin = false; tab = "trip"; navigator.storage?.persist?.(); render(); soon(); } catch (x) { const el = $(".err", f); if (el) el.textContent = x.status || !(x instanceof TypeError) ? x.message : "No signal. The first sign-in needs one."; } finally { b.disabled = false; }
  }
});
document.addEventListener("input", (e) => { if (report && ["where", "when"].includes(e.target.name)) report[e.target.name] = e.target.value; if (e.target.matches("[data-find]")) { words = e.target.value; render(); } if (e.target.dataset.note && check) check.note[e.target.dataset.note] = e.target.value; });
document.addEventListener("change", (e) => { if (e.target.matches("[data-victim]") && report) { report.victim = e.target.value; render(); } });
document.addEventListener("change", async (e) => { if (e.target.matches("#page [data-photo]") && e.target.files[0] && check) { try { check.photos.push(await shrink(e.target.files[0])); } catch { toast("That photo could not be read."); } render(); } });

addEventListener("pointerdown", () => { touched = performance.now(); }, true);
document.addEventListener("visibilitychange", () => {
  if (document.hidden) { hiddenAt = performance.now(); covered = true; if (P.person) render(); } else {
    if (performance.now() - hiddenAt > PIN_AFTER) needPin = true;
    else if (!needPin) covered = false;
    touched = performance.now();
    if (P.person) render();
    awake();
    soon();
  }
});
addEventListener("online", () => soon());
setInterval(() => { if (!P?.person) return; if (newer) { newer(); newer = null; } if (performance.now() - touched > COVER_AFTER) covered = true; render(); }, 1000);

// ---------- location and screen ----------

let lock;
async function awake() { try { if (P.view().shift?.on && !document.hidden && (!lock || lock.released)) lock = await navigator.wakeLock?.request("screen"); } catch { /* not allowed right now */ } }
function locate(v) {
  const on = !!v.shift?.on;
  if (on && watch === null && navigator.geolocation) {
    watch = navigator.geolocation.watchPosition((g) => { gps = ""; P.fix({ lat: g.coords.latitude, lon: g.coords.longitude, speed_mph: g.coords.speed === null ? null : g.coords.speed * 2.23694 }); }, (x) => { gps = x.code === 1 ? "This phone does not share its location, so arrival times are only guesses. Allow location for this page in the phone's settings." : "No position right now."; }, { enableHighAccuracy: true, maximumAge: 5000, timeout: 60000 });
    awake();
  } else if (!on && watch !== null) { // the shift is over: stop looking at once
    navigator.geolocation.clearWatch(watch);
    watch = null; gps = ""; P.lastFix = null; P.moving = false;
    lock?.release?.(); lock = null;
  }
}

// ---------- start ----------

async function send(method, path, body, token, signal) {
  const slow = AbortSignal.timeout(path.includes("/photos/") ? 60000 : 20000);
  const r = await fetch(path, { method, body: body === undefined ? undefined : body instanceof Uint8Array ? body : JSON.stringify(body), headers: token ? { Authorization: `Bearer ${token}` } : {}, signal: signal ? AbortSignal.any([signal, slow]) : slow });
  const out = await r.json().catch(() => { throw new TypeError("no signal"); });
  if (!r.ok) { if (r.status >= 500) throw new TypeError("no signal"); throw Object.assign(new Error(out.error?.message || "The server said no."), { status: r.status, code: out.error?.code }); }
  return out;
}

(async () => {
  try {
    P = new Phone({ store: await open(), send, changed: () => { if (!P.person) return; render(); if (P.book && keptFor !== P.book.tag) { keptFor = P.book.tag; keepFiles(); } } });
    await P.open();
  } catch (e) { $("#app").innerHTML = `<p class="starting">This phone cannot save anything, so the app cannot be used. ${esc(e.message)}</p>`; return; }
  if (P.person) covered = needPin = true;
  else send("GET", "/api/v1/hello").then((h) => { window.sample = h.sample; if (!P.person) render(); }, () => {});
  render();
  soon();
  if ("serviceWorker" in navigator) navigator.serviceWorker.register("/sw.js").then((r) => {
    const offer = (w) => w.addEventListener("statechange", () => { if (w.state === "installed" && navigator.serviceWorker.controller) newer = () => toast("A new version is ready.", "Use it", () => { navigator.serviceWorker.addEventListener("controllerchange", () => location.reload()); w.postMessage("use-new-version"); }); });
    if (r.installing) offer(r.installing);
    r.addEventListener("updatefound", () => offer(r.installing));
  }).catch(() => {});
})();
