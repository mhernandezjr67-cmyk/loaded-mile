import { $, esc, morph, toast } from "./ui.js";
import { addDays, cap, clockAt, COLUMN, dayAt, dayName, heat, kindName, KINDS, left, list, missing, plural, standing, tenths, TYPES, unwall, wall } from "./model.js";

const S = { me: null, agency: "", page: "", arg: "", data: null, error: "", busy: false, open: "", kind: "", days: [], log: null, sent: null, report: "" };
window.S = S; // for the screen tests

// ---------- talking to the program ----------

async function api(method, path, body) {
  let res;
  const file = body instanceof Blob;
  try {
    res = await fetch("/api" + path, { method, headers: body === undefined ? {} : { "Content-Type": file ? "application/octet-stream" : "application/json" }, body: body === undefined ? undefined : file ? body : JSON.stringify(body) });
  } catch {
    throw Object.assign(new Error("This program does not answer. Nothing was saved. Check that it is running, and try again."), { code: "away" });
  }
  let out = {};
  try { out = await res.json(); } catch { if (res.ok) throw Object.assign(new Error("The answer was cut off. Load the page again to see whether it was saved."), { code: "away" }); }
  if (!res.ok) throw Object.assign(new Error(out.error || `The program answered with error ${res.status}.`), out, { status: res.status });
  return out;
}
const id = encodeURIComponent;
const at = (path) => `/agencies/${id(S.agency)}${path}`;
const get = (path) => api("GET", at(path));
const post = (path, body) => api("POST", at(path), body);
const put = (path, body) => api("PUT", at(path), body);
const link = (...parts) => `#/${[S.agency, ...parts].map(id).join("/")}`;
const here = () => S.me?.agencies.find((a) => a.agency_id === S.agency);
const may = () => here().may_manage;
const today = () => here().today;

// ---------- words ----------

const zone = () => here().zone;
const day = (d, how) => (d ? dayName(d, today(), how) : "");
const when = (t) => `${dayAt(t, zone(), { weekday: "short", month: "short", day: "numeric" })}, ${clockAt(t, zone())}`;
const full = (t) => `${dayAt(t, zone(), { month: "short", day: "numeric", year: "numeric" })}, ${clockAt(t, zone())}`;
const error = () => (S.error ? `<div class="alert" role="alert"><p>${esc(S.error)}</p></div>` : "");
const wait = `<p class="wait">Reading…</p>`;
const input = (name, label, extra = "", value) => `<label>${label}<input name="${name}"${value === undefined ? "" : ` value="${esc(value)}"`} ${extra}></label>`;
const area = (name, label, rows, value = "", extra = "") => `<label class="field wide">${label}<textarea name="${name}" rows="${rows}" ${extra}>${esc(value)}</textarea></label>`;
const option = (v, text, now) => `<option value="${esc(v)}"${v === now ? " selected" : ""}>${esc(text)}</option>`;
const choose = (name, label, l, now, none = "Choose") => `<label>${label}<select name="${name}">${option("", none, now)}${l.map(([k, n]) => option(k, n, now)).join("")}</select></label>`;
const tick = (name, label, on) => `<label class="tick"><input type="checkbox" name="${name}"${on ? " checked" : ""}> ${label}</label>`;
const YES = [["yes", "Yes"], ["no", "No"]];
const radios = (name, label, l, now, down) => `<fieldset><legend>${label}</legend><div class="ticks${down ? " down" : ""}">${l.map(([k, n]) => `<label class="tick"><input type="radio" name="${name}" value="${esc(k)}"${k === now ? " checked" : ""} data-do="${name}"> ${esc(n)}</label>`).join("")}</div></fieldset>`;
const doing = (text) => `<button class="main"${S.busy ? " disabled" : ""}>${text}</button>`;
const toggle = (name, text, kind = "plain") => `<button type="button" class="${kind}" data-do="open" data-v="${esc(name)}" aria-expanded="${S.open === name}">${text}</button>`;
const cancel = `<button type="button" class="link" data-do="close">Cancel</button>`;
const CARE = [["none", "None"], ["first_aid", "First aid only"], ["medical", "More than first aid"]];

// ---------- frame ----------

function frame(main) {
  const item = (p, t) => `<a href="${link(p)}"${p === S.page || (p === "cases" && S.page === "case") ? ' aria-current="page"' : ""}>${t}</a>`, a = here();
  return `<header><div class="head"><a class="brand" href="${link(may() ? "today" : "report")}">Safety</a><nav aria-label="Pages">${may() ? item("today", "Today") : ""}${item("report", "Report")}${may() ? item("cases", "Cases") + item("log", "Log of the year") + item("causes", "Causes") + item("setup", "Setup") + item("record", "Record of use") : ""}</nav>
    <div class="who">${S.me.agencies.length > 1 ? `<select data-do="agency" aria-label="Agency">${S.me.agencies.map((x) => option(x.agency_id, x.name || x.agency_id, S.agency)).join("")}</select>` : esc(a.name || S.agency)}</div></div></header>
    <main id="main" tabindex="-1">${main}</main>`;
}

// ---------- the clock ----------

const stepWay = (of, s) => `<form class="sheet form" data-do="step" data-id="${esc(of)}" data-step="${esc(s.step)}" data-k="f-${esc(of + s.step)}">${radios("way", "What happened?", [["done", "It is done"], ["not", "It was not needed"]], "done")}<div class="fields">${input("at", "When", 'type="datetime-local" required', wall(new Date().toISOString(), zone()))}${input("note", "Note, or why it was not needed", 'maxlength="500"')}</div><div class="buttons">${doing("Keep it")}${cancel}</div></form>`;

function hang(of, s, who, now, h = "h3") {
  const key = `step:${of}:${s.step}`;
  if (s.done_at) return `<li class="done" data-k="${esc(key)}"><div class="time"><span class="good">${s.needed ? "Done" : "Not needed"}</span></div><div><${h}>${esc(s.title)}</${h}><p>${esc(full(s.done_at))}, kept by ${esc(s.by)}.${s.note ? ` ${esc(s.note)}` : ""}</p></div><div class="buttons"><button class="link" data-do="undo" data-id="${esc(of)}" data-v="${esc(s.step)}" aria-label="Take back: ${esc(s.title)}">Take back</button></div></li>`;
  const t = left(s.due_at, now);
  return `<li class="h-${heat(s.due_at, now)}" data-k="${esc(key)}"><div class="time"><b>${t.n}</b> ${t.word} ${t.late ? "late" : "left"}</div><div><${h}>${esc(s.title)}</${h}>${who}<p>By ${s.to_the_hour ? esc(when(s.due_at)) : `the end of ${esc(dayAt(s.due_at, zone(), { weekday: "long", month: "long", day: "numeric" }))}`}. ${esc(s.why)}</p></div><div class="buttons">${S.open === key ? "" : `<button class="plain" data-do="open" data-v="${esc(key)}" aria-label="Mark: ${esc(s.title)}">Done</button>`}</div>${S.open === key ? stepWay(of, s) : ""}</li>`;
}

function todayPage() {
  const d = S.data;
  if (!d?.due) return error() || wait;
  const now = Date.now(), n = d.due.length, late = d.due.filter((x) => Date.parse(x.due_at) < now).length, idle = d.open.filter((c) => c.steps.every((s) => s.done_at));
  const head = late ? `${plural(late, "thing")} should have been done by now` : n ? `${left(d.due[0].due_at, now).n} ${left(d.due[0].due_at, now).word} until the next deadline` : "Nothing is due";
  return `<div class="title"><h1>${head}</h1><div class="buttons"><a class="main" href="${link("report")}">Report something</a></div></div>${error()}${d.trouble ? `<div class="alert"><p>${esc(cap(d.trouble))}. New people may be missing here. It is tried again by itself.</p></div>` : ""}
    ${!d.settings.officer || !d.settings.clinic ? `<p>Say in the <a href="${link("setup")}">setup</a> who the designated officer is and where to go after an exposure. Everyone who reports one sees it at once.</p>` : ""}
    ${n ? `<ol class="clock">${d.due.map((x) => hang(x.case_id || String(x.year), x, x.case_id ? `<div><a href="${link("case", x.case_id)}">${esc(x.name)}, ${esc(kindName(d.open.find((c) => c.case_id === x.case_id)?.facts.kind).toLowerCase())}</a></div>` : `<div><a href="${link("log", x.year)}">Log of ${x.year}</a></div>`, now, "h2")).join("")}</ol>` : `<p>${d.open.length ? "Every step of the open cases is done." : "No case is open."}</p>`}
    ${idle.length ? `<section><h2>Open, with nothing due</h2><ul class="rows">${idle.map((c) => `<li><a href="${link("case", c.case_id)}">${esc(c.name)}, ${day(c.happened_on)}</a><small>${esc(standing(c))}</small></li>`).join("")}</ul></section>` : ""}
    ${d.last_lost_day_case ? `<p class="mute">The last case with days lost or limited was on ${day(d.last_lost_day_case)}.</p>` : ""}`;
}

// ---------- reporting ----------

function reportPage() {
  const d = S.data;
  if (!d?.people) return error() || wait;
  if (S.sent) return sentPage(d);
  const k = S.kind, me = d.people.find((p) => p.staff_id.toLowerCase() === S.me.user_id.toLowerCase())?.staff_id || "", now = wall(new Date().toISOString(), zone());
  return `<h1>Report an injury, an exposure or a close call</h1><p>A few words are enough. Nobody may be punished for reporting. ${d.clinic ? `For blood, a needle or a danger to life, get care first: ${esc(d.clinic)}.` : "For blood, a needle or a danger to life, get care first."}</p>${error()}
    ${d.people.length ? `<form data-do="report" data-k="f-report"><div class="fields">${choose("staff_id", "Who", d.people.map((p) => [p.staff_id, p.name]), me)}${input("at", "When it happened", 'type="datetime-local" required', now)}${input("where", "Where", 'maxlength="200"')}</div>
      ${radios("kind", "What was it?", KINDS.map(([a, b]) => [a, b]), k, true)}
      ${k === "sharps" ? radios("blood", "Had it touched another person\u2019s blood, or might it have?", YES, "yes") : ""}
      ${area("happened", "What happened?", 4, "", 'required maxlength="2000"')}
      ${k && k !== "near" ? `<div class="fields">${input("harm", "What was hurt, and how", 'maxlength="500"')}${choose("care", "Care so far", CARE, "")}</div>` : ""}
      <div class="buttons">${doing("Send the report")}</div></form>` : `<p>There is nobody here yet. Crews come from dispatch by themselves.</p>`}`;
}
function sentPage(d) {
  const l = S.sent.now;
  return `<h1>${l.length ? "The report is in. Now do this" : "The report is in"}</h1>${l.length ? `<ol class="clock">${l.map((x) => { const t = left(x.due_at, Date.now()); return `<li class="h-${heat(x.due_at, Date.now())}"><div class="time"><b>${t.n}</b> ${t.word} ${t.late ? "late" : "left"}</div><div><h2>${esc(x.title)}</h2><p>${esc(x.why)}</p></div></li>`; }).join("")}</ol>` : "<p>The managers see it now.</p>"}
    ${d.clinic && l.length ? `<p><strong>Where to go:</strong> ${esc(d.clinic)}</p>` : ""}${d.officer && l.length ? `<p><strong>Call the designated officer:</strong> ${esc(d.officer)}${d.officer_phone ? `, <a href="tel:${esc(d.officer_phone.replace(/[^+\d]/g, ""))}">${esc(d.officer_phone)}</a>` : ""}</p>` : ""}
    <div class="buttons">${may() ? `<a class="main" href="${link("case", S.sent.case_id)}">Open the case</a>` : ""}<button class="plain" data-do="another">Report something else</button></div>`;
}

// ---------- cases ----------

const years = (now, to) => `<div class="buttons noprint"><a class="plain" href="${link(to, now - 1)}">${now - 1}</a>${now < +today().slice(0, 4) ? `<a class="plain" href="${link(to, now + 1)}">${now + 1}</a>` : ""}</div>`;
function casesPage() {
  const d = S.data;
  if (!d?.cases) return error() || wait;
  return `<div class="title"><h1>${plural(d.cases.length, "case")} in ${d.year}</h1>${years(d.year, "cases")}</div>${error()}${d.cases.length ? `<table class="stack"><thead><tr><th>Who</th><th>Day</th><th>What</th><th>On the log</th><th>Open steps</th></tr></thead><tbody>${d.cases.map((c) => { const n = c.steps.filter((s) => !s.done_at).length; return `<tr data-k="${esc(c.case_id)}"><th scope="row"><a href="${link("case", c.case_id)}">${esc(c.name)}</a></th><td>${day(c.happened_on)}</td><td class="long">${esc(kindName(c.facts.kind))}<small>${esc(c.form.harm || c.form.happened)}</small></td><td>${c.number && c.decision.record === "yes" ? `No. ${c.number}. ` : ""}<span class="${c.decision.record === "ask" ? "late" : ""}">${esc(standing(c))}</span></td><td class="n">${c.closed ? `<span class="mute">Closed</span>` : n || "None"}</td></tr>`; }).join("")}</tbody></table>` : `<p>Nothing was reported.</p>`}`;
}

const file = (f) => `<li><a href="/api${at(`/files/${id(f.file_id)}`)}" download>${esc(f.name)}</a></li>`;
function casePage() {
  const d = S.data;
  if (!d?.case) return error() || wait;
  const c = d.case, f = c.facts, m = c.form, dec = c.decision, now = Date.now(), lack = missing(c), work = !c.closed;
  const on = { yes: `On the log as number ${c.number}`, no: "Not on the log", ask: "Not decided yet" }[dec.record];
  return `<a class="back" href="${link("cases", c.happened_on.slice(0, 4))}">Cases of ${c.happened_on.slice(0, 4)}</a>
    <div class="title"><div><h1>${esc(c.name)}: ${esc(kindName(f.kind).toLowerCase())}</h1><p>${esc(full(f.at))}${m.where ? `, ${esc(m.where)}` : ""}.${c.closed ? ` <strong>Closed.</strong>` : ""}</p></div><div class="buttons">${work ? `<button class="plain" data-do="shut" data-v="close">Close the case</button>` : `<button class="plain" data-do="shut" data-v="reopen">Open it again</button>`}<button class="plain" data-do="print">Print the report</button></div></div>${error()}
    <p class="says">${esc(m.happened)}</p>
    ${f.kind === "near" ? "" : `<section class="noprint"><h2>${on}${dec.record === "yes" ? `: ${esc(COLUMN[dec.column].toLowerCase())}` : ""}</h2><p>${esc(dec.why)}${dec.record === "no" && c.number ? ` Its line, number ${c.number}, is crossed out.` : ""}${dec.record === "yes" && dec.private ? " The log says privacy case, and no name (1904.29(b)(6))." : ""}</p>${work ? `<div class="buttons">${toggle("facts", "Change what decides this", dec.record === "ask" ? "main" : "plain")}</div>` : ""}${S.open === "facts" ? factsForm(c) : ""}</section>
    ${c.steps.length ? `<section class="noprint"><h2>What has to be done</h2><ol class="clock">${c.steps.map((s) => hang(c.case_id, s, "", now)).join("")}</ol></section>` : ""}
    <section class="noprint"><h2>${dec.days_away || dec.days_limited ? `${plural(dec.days_away, "day")} away, ${plural(dec.days_limited, "day")} of limited work` : "Days away and limited work"}</h2><p>${dec.capped ? "The count stops at 180 (1904.7(b)(3)(vii)). " : ""}${f.absences.length ? "" : "None so far. "}Every calendar day counts, from the day after it happened. A stretch without a last day goes on by itself.</p>${f.absences.length ? `<ul class="rows">${f.absences.map((a) => `<li>${a.kind === "away" ? "Could not work" : "Limited work"} from ${day(a.from_date)} ${a.to_date ? `through ${day(a.to_date)}` : `<span class="late">and still going on</span>`}</li>`).join("")}</ul>` : ""}${work ? `<div class="buttons">${toggle("days", "Change the days")}</div>` : ""}${S.open === "days" ? daysForm() : ""}</section>`}
    <section><div class="noprint"><h2>The report</h2>${f.kind === "near" ? "" : `<p>${lack.length ? `Still missing: ${esc(list(lack))}.` : `<span class="good">Everything that form 301 asks for is here.</span>`}</p>`}${work ? `<div class="buttons">${toggle("form", "Fill it in", lack.length && f.kind !== "near" ? "main" : "plain")}</div>` : ""}${S.open === "form" ? reportForm(d) : ""}</div>${S.open === "form" ? "" : report301(d)}</section>
    <section class="noprint"><h2>Papers</h2>${d.files.length ? `<ul class="rows">${d.files.map(file).join("")}</ul>` : ""}<div class="buttons">${toggle("scan", "Add a scan")}</div>${S.open === "scan" ? `<form class="sheet" data-do="scan" data-k="f-scan"><label class="field">A photo or a PDF, up to 10 MB<input type="file" name="scan" accept="application/pdf,image/png,image/jpeg,image/webp" required></label><p class="mute">A doctor\u2019s full findings after an exposure stay with the doctor. Keep only the written opinion here (29 CFR 1910.1030(f)(5)).</p><div class="buttons">${doing("Keep it")}${cancel}</div></form>` : ""}</section>
    ${d.before.length ? `<section class="noprint"><details><summary>Changed ${plural(d.before.length, "time")}</summary><ul class="rows">${d.before.map((b, i) => { const next = i ? d.before[i - 1] : c; return `<li>${esc(full(b.changed_at))}, ${esc(b.changed_by)}<small>${esc(changes(b, next))}</small></li>`; }).join("")}</ul></details></section>` : ""}`;
}

const WORDS = { kind: "kind", at: "when it happened", known_at: "when somebody heard of it", work: "caused by work", new_case: "new case", care: "care", died_at: "death", hospital_at: "hospital", lost_at: "loss of a part of the body", road_crash: "road crash", fainted: "fainted", serious: "serious finding", blood: "blood on it", private: "privacy", type: "type", seen_on: "doctor finished", absences: "days", where: "where", doing: "what they were doing", happened: "what happened", harm: "what was hurt", object: "what hurt them", cause: "cause", body: "part of the body", trip_id: "trip", began_work: "began work", job: "job", home_address: "home address", birth_date: "birth date", hired_on: "first day here", sex: "sex", doctor: "doctor", clinic: "clinic", emergency_room: "emergency room", notes: "notes", sharp: "details of the sharp" };
function changes(a, b) {
  const out = [];
  for (const part of ["facts", "form"]) for (const k of Object.keys(b[part])) {
    const x = a[part][k], y = b[part][k];
    if (JSON.stringify(x) === JSON.stringify(y)) continue;
    const say = (v) => (v === null || v === "" ? "nothing" : typeof v === "boolean" ? (v ? "yes" : "no") : Array.isArray(v) ? v.map((q) => `${q.kind} ${q.from_date} to ${q.to_date || "now"}`).join("; ") || "nothing" : typeof v === "object" ? "changed" : /T\d\d:/.test(v) ? full(v) : v);
    out.push(typeof y === "object" && y && !Array.isArray(y) ? WORDS[k] : `${WORDS[k] || k}: from ${say(x)} to ${say(y)}`);
  }
  return out.length ? cap(out.join(". ")) + "." : "Saved without a change.";
}

function factsForm(c) {
  const f = c.facts, t = (n, l, v) => input(n, l, 'type="datetime-local"', wall(v, zone())), blood = f.kind === "sharps";
  return `<form class="sheet" data-do="facts" data-k="f-facts"><div class="fields">${choose("kind", "Kind", KINDS.map(([k, , n]) => [k, n]), f.kind)}${t("at", "When it happened", f.at)}${t("known_at", "When somebody in charge heard of it", f.known_at)}</div>
    ${radios("work", "Did work cause it, or make it worse?", [...YES, ["", "Not known yet"]], f.work)}${radios("new_case", "Is it a new case, and not the same trouble as before?", [...YES, ["", "Not known yet"]], f.new_case)}
    ${blood ? radios("blood", "Had the sharp touched another person\u2019s blood, or might it have?", YES, f.blood ? "yes" : "no") : ""}
    ${radios("care", "What care did it take?", [...CARE, ["", "Not known yet"]], f.care)}
    <details><summary>What counts as first aid</summary><p>Medicine without a prescription, at its usual strength. A tetanus shot. Cleaning a wound, and bandages or butterfly strips. Hot or cold packs. Elastic bandages and other soft supports. A splint only for the way to care. Drilling a nail or draining a blister. An eye patch, and rinsing or a swab for the eye. Tweezers for a splinter. Finger guards. Massage. Drinking fluids in the heat. All else is more, such as stitches, a prescription, a hard brace or physical therapy (1904.7(b)(5)). An x-ray or a check that finds nothing is no treatment.</p></details>
    <fieldset><legend>Any of these?</legend><div class="ticks down">${tick("fainted", "They lost consciousness", f.fainted)}${tick("serious", "A doctor found a broken bone, a punctured eardrum, cancer or another lasting disease", f.serious)}${tick("private", "It is a matter of privacy: an intimate body part, a sexual assault, a mental illness, HIV, hepatitis or tuberculosis, or an illness and they asked for it", f.private)}${tick("road_crash", "It was a crash on a public road, outside a construction zone", f.road_crash)}</div></fieldset>
    <div class="fields">${t("hospital_at", "Admitted to a hospital for care", f.hospital_at)}${t("lost_at", "Lost a part of the body, or an eye", f.lost_at)}${t("died_at", "Died", f.died_at)}${["sharps", "splash", "airborne"].includes(f.kind) ? input("seen_on", "The doctor finished the check on", 'type="date"', f.seen_on) : ""}${f.kind === "injury" || f.kind === "near" ? "" : choose("type", "Column on the log", TYPES, f.type, "By itself")}</div><div class="buttons">${doing("Save")}${cancel}</div></form>`;
}
const daysForm = () => `<form class="sheet" data-do="days" data-k="f-days">${S.days.map((a, i) => `<div class="fields" data-k="day${a.k}">${`<label>What<select name="kind-${i}" data-do="dayskind">${option("away", "Could not work", a.kind)}${option("limited", "Limited work", a.kind)}</select></label>`}${input(`from-${i}`, "First day", 'type="date" required', a.from_date)}${input(`to-${i}`, "Last day, empty while it goes on", 'type="date"', a.to_date)}<button type="button" class="link" data-do="lessdays" data-v="${i}" aria-label="Take stretch ${i + 1} away">Take it away</button></div>`).join("") || "<p>No days.</p>"}<div class="buttons">${doing("Save the days")}<button type="button" class="plain" data-do="moredays">Add a stretch</button>${cancel}</div></form>`;

const SHARP = [["device", "Kind and brand of the device"], ["meant_for", "What it was used for"]];
function reportForm(d) {
  const c = d.case, m = c.form, s = m.sharp, near = c.facts.kind === "near";
  return `<form class="sheet" data-do="form" data-k="f-form">${near ? "" : `<h3>The person</h3><div class="fields">${choose("staff_id", "Who", d.people.map((p) => [p.staff_id, p.name]), c.staff_id)}${input("job", "Job", 'maxlength="100"', m.job)}${input("home_address", "Home address", 'maxlength="200"', m.home_address)}${input("birth_date", "Birth date", 'type="date"', m.birth_date)}${input("hired_on", "First day of work here", 'type="date"', m.hired_on)}${choose("sex", "Sex", [["male", "Male"], ["female", "Female"]], m.sex)}${input("began_work", "Began work that day at", 'type="time"', m.began_work)}</div>`}
    <h3>What happened</h3><div class="fields">${input("where", "Where", 'maxlength="200"', m.where)}${choose("cause", "Cause", d.causes.map((x) => [x.key, x.name]), m.cause)}${near ? "" : choose("body", "Part of the body", d.bodies.map((x) => [x.key, x.name]), m.body)}${input("object", "What hurt them, such as a needle or wet steps", 'maxlength="200"', m.object)}${input("trip_id", "Trip, if there was one", 'maxlength="60"', m.trip_id)}</div>
    ${area("doing", "What were they doing just before?", 2, m.doing, 'maxlength="1000"')}${area("happened", "What happened?", 3, m.happened, 'required maxlength="2000"')}${near ? "" : area("harm", "What was hurt, and how?", 2, m.harm, 'maxlength="500"')}
    ${near ? "" : `<h3>Care</h3><div class="fields">${input("doctor", "Who treated them", 'maxlength="100"', m.doctor)}${input("clinic", "Where, with the address", 'maxlength="200"', m.clinic)}</div>${tick("emergency_room", "They went to an emergency room", m.emergency_room)}`}
    ${c.facts.kind === "sharps" ? `<h3>The sharp</h3><div class="fields">${SHARP.map(([k, l]) => input(`s-${k}`, l, 'maxlength="200"', s[k])).join("")}${choose("s-when", "It happened", [["before", "Before its use"], ["during", "During its use"], ["after", "After its use"]], s.when)}${choose("s-guard", "Built-in protection", [["none", "It has none"], ["not_used", "It has one, not used"], ["used", "It has one, used"]], s.guard)}${[["gloves", "They wore gloves"], ["container", "A sharps box was within reach"], ["vaccinated", "Vaccinated against hepatitis B"], ["trained", "Trained in the 12 months before"]].map(([k, l]) => choose(`s-${k}`, l, YES, s[k])).join("")}</div>` : ""}
    ${area("notes", "Notes for the managers. They are not on any form", 3, m.notes, 'maxlength="4000"')}<div class="buttons">${doing("Save the report")}${cancel}</div></form>`;
}
function report301(d) {
  const c = d.case, f = c.facts, m = c.form, line = (l) => l.map(([t, v, w]) => `<div${w ? ` class="${w}"` : ""}><dt>${t}</dt><dd>${esc(v)}</dd></div>`).join(""), yes = (v) => ({ yes: "Yes", no: "No" })[v] || "";
  if (f.kind === "near") return `<dl class="report">${line([["Where", m.where, "half"], ["Cause", d.causes.find((x) => x.key === m.cause)?.name, "half"], ["What they were doing", m.doing, "whole"], ["What happened", m.happened, "whole"]])}</dl>`;
  return `<dl class="report">${line([["Case number on the log", c.number && c.decision.record === "yes" ? c.number : "None"], ["Name", c.name], ["Job", m.job], ["Home address", m.home_address, "whole"], ["Birth date", day(m.birth_date)], ["First day of work here", day(m.hired_on)], ["Sex", cap(m.sex)], ["Where they were treated", m.clinic, "whole"], ["Who treated them", m.doctor], ["Treated in an emergency room", m.emergency_room ? "Yes" : "No"], ["Stayed in a hospital overnight", f.hospital_at ? `Yes, admitted ${full(f.hospital_at)}` : "No"], ["Day and time it happened", full(f.at), "half"], ["Began work that day at", m.began_work ? new Date(`2000-01-01T${m.began_work}`).toLocaleTimeString("en-US", { hour: "numeric", minute: "2-digit" }) : "", "half"], ["What they were doing just before", m.doing, "whole"], ["What happened", m.happened, "whole"], ["What was hurt, and how", m.harm, "whole"], ["What hurt them", m.object, f.died_at ? "half" : "whole"], ...(f.died_at ? [["Died on", full(f.died_at), "half"]] : [])])}</dl>
    ${f.kind === "sharps" ? `<h3>The sharp</h3><dl class="report">${line([...SHARP.map(([k, l]) => [l, m.sharp[k], "half"]), ["It happened", { before: "Before its use", during: "During its use", after: "After its use" }[m.sharp.when]], ["Built-in protection", { none: "It has none", not_used: "It has one, not used", used: "It has one, used" }[m.sharp.guard]], ["They wore gloves", yes(m.sharp.gloves)], ["A sharps box was within reach", yes(m.sharp.container)], ["Vaccinated against hepatitis B", yes(m.sharp.vaccinated)], ["Trained in the 12 months before", yes(m.sharp.trained)]])}</dl>` : ""}
    <p class="paper">${esc(here().name)}, ${esc(d.settings.address)}. Written by ${esc(c.by)} on ${esc(full(c.at))}. Printed ${esc(full(new Date().toISOString()))}. It asks what OSHA form 301 asks. It holds facts about somebody\u2019s health: keep it private.</p>`;
}

// ---------- the year ----------

function logPage() {
  const l = S.data?.log, set = S.data?.settings;
  if (!l) return error() || wait;
  const t = l.totals, x = (y) => (y ? "X" : ""), live = l.rows.filter((r) => !r.struck).length;
  return `<div class="title noprint"><h1>${plural(live, "recorded case")} in ${l.year}</h1>${years(l.year, "log")}</div>${error()}
    <div class="noprint">${l.asked ? "" : `<div class="alert"><p>${set.public ? "The federal rules do not ask a city, a county or a district in Texas for this log. It is kept here because it shows what hurts people. Reports of sharps are asked for." : "With ten people or fewer all last year nobody is asked for this log, but deaths and the worst injuries are still reported to OSHA."}</p></div>`}${l.undecided ? `<p class="late">${plural(l.undecided, "case is", "cases are")} not decided yet. <a href="${link("cases", l.year)}">Look at them</a>.</p>` : ""}
    <div class="buttons"><button class="plain" data-do="print" data-v="p-log">Print the log</button><button class="plain" data-do="print" data-v="p-sum">Print the summary to hang up</button><a class="plain" href="/api${at(`/log/${l.year}?as=csv`)}" download>Download as a table</a></div></div>
    <section class="p-log landscape"><h2>Log of ${l.year}<span class="paper"> of work-related injuries and illnesses. ${esc(here().name)}, ${esc(set.address)}</span></h2>${l.rows.length ? `<div class="roll" tabindex="0" role="region" aria-label="The log"><table class="ruled"><thead><tr><th>No.</th><th>Name</th><th>Job</th><th>Day</th><th>Where</th><th>What was hurt, and what did it</th><th>Death</th><th>Days away</th><th>Limited work</th><th>Other</th><th>Days away</th><th>Days limited</th><th>Kind</th></tr></thead><tbody>${l.rows.map((r) => `<tr data-k="${esc(r.case_id)}"${r.struck ? ' class="struck"' : ""}><th scope="row"><a href="${link("case", r.case_id)}">${r.number}</a></th><td>${esc(r.name)}</td><td>${esc(r.job)}</td><td class="n">${day(r.happened_on, { year: undefined })}</td><td>${esc(r.where)}</td><td>${esc(r.harm)}</td>${["death", "away", "limited", "other"].map((k) => `<td class="x">${x(!r.struck && r.decision.column === k)}</td>`).join("")}<td class="n">${r.struck ? "" : r.decision.days_away || ""}</td><td class="n">${r.struck ? "" : r.decision.days_limited || ""}</td><td>${r.struck ? "" : esc(TYPES.find((y) => y[0] === r.decision.type)[1])}</td></tr>`).join("")}</tbody><tfoot><tr><th colspan="6" scope="row">Together</th>${["death", "away", "limited", "other"].map((k) => `<td class="x">${t[k]}</td>`).join("")}<td class="n">${t.days_away}</td><td class="n">${t.days_limited}</td><td></td></tr></tfoot></table></div>` : `<p>Nothing is on it.</p>`}<p class="noprint mute">A crossed-out line turned out not to belong here. Its number is not given out again.</p></section>
    <section class="p-sum"><h2>Summary of ${l.year}<span class="paper"> of work-related injuries and illnesses</span></h2><p class="paper">${esc(here().name)}, ${esc(set.address)}</p>
      <dl class="boxes">${[["Deaths", t.death], ["Cases with days away", t.away], ["Cases with limited work", t.limited], ["Other recorded cases", t.other], ["Days away from work", t.days_away], ["Days of limited work", t.days_limited]].map(([a, n]) => `<div><dt>${a}</dt><dd>${n}</dd></div>`).join("")}</dl>
      <dl class="boxes">${[["Injuries", t.injury], ["Skin disorders", t.skin], ["Breathing conditions", t.breathing], ["Poisonings", t.poisoning], ["Hearing loss", t.hearing], ["All other illnesses", t.all_other]].map(([a, n]) => `<div><dt>${a}</dt><dd>${n}</dd></div>`).join("")}</dl>
      <p>${l.people ? `${plural(l.people, "person", "people")} on average, who worked ${l.hours.toLocaleString("en-US")} hours.` : `<span class="noprint">Type how many people worked here on average, and how many hours all of them worked together.</span>`}<span class="noprint">${l.hours ? ` That is ${tenths(l.rate_all_tenths)} recorded cases for every 100 people who work full time, and ${tenths(l.rate_lost_tenths)} with days away or limited work.` : ""}</span></p>
      <div class="noprint buttons">${toggle("year", l.people ? "Change these numbers" : "Type the numbers", l.people ? "plain" : "main")}</div>${S.open === "year" ? `<form class="sheet" data-do="year" data-k="f-year"><div class="fields">${input("people", "People, on average over the year", 'inputmode="numeric" required', l.people || "")}${input("hours", "Hours worked by all of them", 'inputmode="numeric" required', l.hours || "")}${input("executive", "Who signs: an owner, an officer or the highest official", 'maxlength="100"', l.executive)}${input("title", "Title", 'maxlength="100"', l.title)}${input("phone", "Phone", 'maxlength="40"', l.phone)}</div><p class="mute">The hours page of each approved pay period adds up hours worked, without vacation and sick time.</p><div class="buttons">${doing("Save")}${cancel}</div></form>` : ""}
      <div class="paper"><p>I certify that I have examined this document and that to the best of my knowledge the entries are true, accurate, and complete.</p><p>${esc(l.executive)}, ${esc(l.title)}, ${esc(l.phone)}</p><p>Signature and day:</p><p>Hang this where notices go, from February 1 through April 30, ${l.year + 1}. The people who work here, those who used to, and those who speak for them may look at the log (29 CFR 1904.35).</p></div></section>
    ${l.steps.length ? `<section class="noprint"><h2>When the year is over</h2><ol class="clock">${l.steps.map((s) => hang(String(l.year), s, "", Date.now())).join("")}</ol></section>` : ""}`;
}

// ---------- causes ----------

function causesPage() {
  const d = S.data;
  if (!d?.causes || !d.from) return error() || wait;
  const bars = (l) => { const most = Math.max(1, ...l.map((x) => x.days)); return `<ul class="bars">${l.map((x) => `<li><span>${esc(x.name)}</span><span class="bar" aria-hidden="true">${x.days ? `<i data-wide="${Math.max(1, Math.round((x.days / most) * 100))}"></i>` : ""}</span><small>${esc([x.cases ? `${plural(x.cases, "case")}, ${x.on_the_log} on the log` : "", x.days ? `${plural(x.days, "day")} lost or limited` : "", x.near ? plural(x.near, "close call") : ""].filter(Boolean).join(". "))}</small></li>`).join("")}</ul>`; };
  const top = d.causes.find((x) => x.key && x.days);
  return `<h1>${top ? `${esc(top.name)} cost the most days` : "What hurts people here"}</h1>${error()}<form data-do="span" data-k="f-span"><div class="fields">${input("from", "From", 'type="date" required', d.from)}${input("to", "To", 'type="date" required', d.to)}<div>${doing("Show")}</div></div></form>
    ${d.cases ? `<section><h2>By cause</h2>${bars(d.causes)}</section><section><h2>By part of the body</h2>${bars(d.bodies)}</section>` : `<p>Nothing was reported in this time.</p>`}`;
}

// ---------- setup ----------

function setupPage() {
  const d = S.data;
  if (!d?.setup) return error() || wait;
  const s = d.setup.settings;
  return `<h1>Setup</h1>${error()}<form data-do="setup" data-k="f-setup-${d.setup.version}"><h2>After an exposure</h2><p>Everyone who reports a needle or a splash sees this at once.</p><div class="fields">${input("clinic", "Where to go, at any hour", 'maxlength="200"', s.clinic)}${input("officer", "Designated officer", 'maxlength="100"', s.officer)}${input("officer_phone", "Their phone", 'type="tel" maxlength="40"', s.officer_phone)}</div>
    <h2>The agency</h2><div class="down">${tick("public", "It belongs to a city, a county or a district. The federal log and reports to OSHA are not asked for then, and sharps are reported to the local health authority", s.public)}${tick("small", "Ten people or fewer worked for the whole company all last year", s.small)}${tick("insured", "It has workers\u2019 compensation insurance", s.insured)}</div>
    <div class="fields">${input("insurer", "Insurer, and how to reach their claims desk", 'maxlength="200"', s.insurer)}${input("address", "Address of this place, for the log", 'maxlength="200"', s.address)}</div><div class="buttons">${doing("Save")}</div></form>
    <section><h2>${plural(d.people.length, "person", "people")}</h2><p>${d.setup.dispatch ? "Crews come from dispatch by themselves. Add others here, such as the office." : "Add everybody who works here."}</p><p>${esc(d.people.map((p) => p.name).join(", "))}</p><div class="buttons">${toggle("person", "Add a person")}</div>${S.open === "person" ? `<form class="sheet" data-do="person" data-k="f-person"><div class="fields">${input("name", "Name", 'required maxlength="100"')}${input("job", "Job", 'maxlength="100"')}${input("staff_id", "Staff ID", 'maxlength="60" placeholder="Leave empty for a new one"')}</div><div class="buttons">${doing("Add")}${cancel}</div></form>` : ""}</section>`;
}

// ---------- the record ----------

const DID = { settings: "Changed the setup", reported: "Reported a case", case: "Changed a case", closed: "Closed a case", reopened: "Opened a case again", step: "Marked a step", step_undone: "Took a mark back", year: "Typed the numbers of a year", file: "Added a scan", person: "Added or changed a person" };
function recordPage() {
  const l = S.log;
  if (!l) return error() || wait;
  return `<h1>Record of use</h1><p>Who changed what. It cannot be changed or deleted.</p>${error()}<table class="stack"><thead><tr><th>What</th><th>Time</th><th>Who</th></tr></thead><tbody>${l.map((e) => { const c = /^CAS-\w+/.exec(e.detail)?.[0]; return `<tr data-k="${e.seq}"><th scope="row" class="long">${esc(DID[e.what] || e.what)}${e.person ? `: ${esc(e.person)}` : ""}${e.detail ? `<small>${c ? `<a href="${link("case", c)}">${esc(e.detail)}</a>` : esc(e.detail)}</small>` : ""}</th><td>${esc(full(e.at))}</td><td>${esc(e.who)}</td></tr>`; }).join("")}</tbody></table>${l.length && l.length % 200 === 0 ? `<button class="plain" data-do="morelog">Show older</button>` : ""}`;
}

// ---------- drawing and loading ----------

const PAGES = { today: todayPage, report: reportPage, cases: casesPage, case: casePage, log: logPage, causes: causesPage, setup: setupPage, record: recordPage };
const TITLE = { today: "Today", report: "Report", cases: "Cases", case: "A case", log: "Log of the year", causes: "Causes", setup: "Setup", record: "Record of use" };

function draw() {
  const app = $("#app");
  if (!S.me) return morph(app, error() || `<p class="wait">Opening…</p>`);
  if (!here()) return morph(app, `<main id="main"><h1>Safety</h1>${error()}${S.me.gated ? `<p>Your sign-in does not include this for any agency. Ask your manager.</p>` : `<p>Give the agency that this is for. With dispatch running, agencies come from there.</p><form class="sheet" data-do="agencynew" data-k="f-agency"><div class="fields">${input("agency_id", "Agency ID", 'required maxlength="60"')}${input("name", "Name", 'required maxlength="100"')}${input("timezone", "Time zone", 'required maxlength="60"', "America/Chicago")}</div><div class="buttons">${doing("Start")}</div></form>`}</main>`);
  morph(app, frame(PAGES[S.page]?.() || ""));
  // The page's own rules allow no style written in the text, so lengths are set here.
  for (const e of document.querySelectorAll("[data-wide]")) e.style.width = `${e.dataset.wide}%`;
  const tab = $("nav [aria-current]"), nav = tab?.parentElement;
  if (nav && S.shown !== S.page) { nav.scrollLeft = tab.offsetLeft - nav.offsetLeft - (nav.clientWidth - tab.offsetWidth) / 2; S.shown = S.page; }
}

const LOAD = {
  today: () => get("/today"),
  report: () => get("/people"),
  cases: () => get(`/cases?year=${id(S.arg || today().slice(0, 4))}`),
  case: async () => { const [c, p] = await Promise.all([get(`/cases/${id(S.arg)}`), get("/people")]); return { ...p, ...c }; },
  log: async () => { const [l, s] = await Promise.all([get(`/log/${id(S.arg || today().slice(0, 4))}`), get("/settings")]); return { log: l, settings: s.settings }; },
  causes: () => { const [a, z] = S.arg ? S.arg.split("_") : [addDays(today(), -364), today()]; return get(`/causes?from=${id(a)}&to=${id(z || "")}`); },
  setup: async () => { const [s, p] = await Promise.all([get("/settings"), get("/people")]); return { setup: s, people: p.people }; },
  record: async () => { S.log = (await get("/events")).events; return {}; },
};

let turn = 0;
async function load() {
  const mine = ++turn;
  try { const d = await LOAD[S.page](); if (mine === turn) S.data = d; } catch (e) { if (mine === turn) S.error = e.message; }
  if (mine === turn) draw();
}

function route() {
  const [a, page, arg] = location.hash.replace(/^#\/?/, "").split("/").map((v) => { try { return decodeURIComponent(v); } catch { return ""; } });
  if (!S.me) return draw();
  const known = S.me.agencies.find((v) => v.agency_id === a) || S.me.agencies[0];
  if (!known) return draw();
  const other = S.agency !== known.agency_id;
  S.agency = known.agency_id;
  if (a !== known.agency_id || !PAGES[page] || (!known.may_manage && page !== "report")) { location.replace(link(known.may_manage ? "today" : "report")); return; }
  const first = !S.page, moved = S.page !== page || S.arg !== (arg || "") || other;
  Object.assign(S, { page, arg: arg || "", error: "" });
  if (moved) Object.assign(S, { data: null, open: "", kind: "", sent: null, report: "" });
  draw();
  if (moved && !first) { scrollTo(0, 0); $("#main")?.focus({ preventScroll: true }); }
  document.title = `${TITLE[page]}, safety`;
  load();
}

async function boot() {
  try { S.me = await api("GET", "/agencies"); S.error = ""; } catch (e) { S.error = e.message; setTimeout(boot, 3000); }
  S.me ? route() : draw();
}

// ---------- doing ----------

async function act(f, said) {
  if (S.busy) return;
  S.busy = true; S.error = ""; draw();
  try { await f(); if (said) toast(typeof said === "function" ? said() : said); } catch (e) { S.error = e.message; $("#main")?.scrollIntoView({ block: "start" }); } finally { S.busy = false; }
  draw();
}
const done = async () => { S.open = ""; await load(); };
const val = (f, n) => f.elements[n]?.value.trim() ?? "";
const moment = (f, n) => (val(f, n) ? unwall(val(f, n), zone()) : null);
const whole = (t) => { const n = t.replace(/[,\s]/g, ""); if (!/^\d*$/.test(n)) throw new Error("Type a whole number."); return Number(n || 0); };
const save = async (facts, form, staff) => { const c = S.data.case; await put(`/cases/${id(c.case_id)}`, { staff_id: staff || c.staff_id, version: c.version, facts: { ...c.facts, ...facts }, form: { ...c.form, ...form } }); await done(); };
const readDays = (f) => S.days.map((a, i) => ({ ...a, kind: val(f, `kind-${i}`), from_date: val(f, `from-${i}`), to_date: val(f, `to-${i}`) }));
let nth = 0;

const clicks = {
  open: (b) => { S.open = S.open === b.dataset.v ? "" : b.dataset.v; S.error = ""; if (S.open === "days") { S.days = S.data.case.facts.absences.map((a) => ({ ...a, k: ++nth })); if (!S.days.length) S.days.push({ kind: "away", from_date: addDays(S.data.case.happened_on, 1), to_date: "", k: ++nth }); } draw(); const f = $("form.sheet"); if (f && S.open) { f.scrollIntoView({ block: "nearest" }); f.querySelector("input, select, textarea")?.focus({ preventScroll: true }); } },
  close: () => { S.open = ""; S.error = ""; draw(); },
  another: () => { S.sent = null; S.report = ""; S.kind = ""; draw(); },
  print: (b) => { const c = b.dataset.v; if (c) document.body.classList.add(c); print(); if (c) document.body.classList.remove(c); },
  undo: (b) => act(async () => { await post(`/steps/${id(b.dataset.id)}/${id(b.dataset.v)}/undo`, {}); await load(); }, "Taken back"),
  shut: (b) => act(async () => { await post(`/cases/${id(S.arg)}/${b.dataset.v}`, {}); await done(); }, b.dataset.v === "close" ? "The case is closed" : "The case is open again"),
  moredays: (b) => { S.days = [...readDays(b.closest("form")), { kind: "away", from_date: "", to_date: "", k: ++nth }]; draw(); },
  lessdays: (b) => { S.days = readDays(b.closest("form")).filter((_, i) => i !== +b.dataset.v); draw(); },
  morelog: () => act(async () => { S.log = [...S.log, ...(await get(`/events?before=${S.log.at(-1).seq}`)).events]; }),
};

const forms = {
  agencynew: (f) => act(async () => { await api("POST", "/agencies", { agency_id: val(f, "agency_id"), name: val(f, "name"), timezone: val(f, "timezone") }); await boot(); }),
  report: (f) => act(async () => {
    if (!val(f, "staff_id")) throw new Error("Choose who it happened to.");
    if (!val(f, "kind")) throw new Error("Choose what it was.");
    S.report ||= crypto.randomUUID?.() || String(Date.now()) + Math.random(); // the same one when it is sent again
    const kind = val(f, "kind"), near = kind === "near";
    S.sent = await post("/reports", { report_id: S.report, staff_id: val(f, "staff_id"), facts: { kind, at: unwall(val(f, "at"), zone()), care: near ? "none" : val(f, "care"), blood: kind === "sharps" && val(f, "blood") !== "no" }, form: { where: val(f, "where"), happened: val(f, "happened"), harm: val(f, "harm") } });
    scrollTo(0, 0);
  }, "The report is in"),
  step: (f) => act(async () => { await post(`/steps/${id(f.dataset.id)}/${id(f.dataset.step)}`, { done_at: unwall(val(f, "at"), zone()), needed: val(f, "way") === "done", note: val(f, "note") }); await done(); }, "Kept"),
  facts: (f) => act(async () => {
    const e = f.elements, kind = val(f, "kind"), x = { kind, at: moment(f, "at"), known_at: moment(f, "known_at"), work: val(f, "work"), new_case: val(f, "new_case"), care: val(f, "care"), died_at: moment(f, "died_at"), hospital_at: moment(f, "hospital_at"), lost_at: moment(f, "lost_at") };
    for (const k of ["fainted", "serious", "private", "road_crash"]) x[k] = e[k].checked;
    if (e.blood) x.blood = val(f, "blood") === "yes";
    if (e.type) x.type = val(f, "type");
    if (e.seen_on) x.seen_on = val(f, "seen_on");
    // A time that nobody touched keeps its seconds.
    for (const k of ["at", "known_at", "died_at", "hospital_at", "lost_at"]) if (S.data.case.facts[k] && val(f, k) === wall(S.data.case.facts[k], zone())) x[k] = S.data.case.facts[k];
    await save(x, {});
  }, "Saved"),
  days: (f) => act(async () => { await save({ absences: readDays(f).map(({ kind, from_date, to_date }) => ({ kind, from_date, to_date })) }, {}); }, "The days are saved"),
  form: (f) => act(async () => {
    const m = {}, s = { ...S.data.case.form.sharp };
    for (const x of f.elements) if (x.name && x.name !== "staff_id") { if (x.name.startsWith("s-")) s[x.name.slice(2)] = x.value.trim(); else m[x.name] = x.type === "checkbox" ? x.checked : x.value.trim(); }
    await save({}, { ...m, sharp: s }, val(f, "staff_id"));
  }, "The report is saved"),
  scan: (f) => act(async () => { const x = f.elements.scan.files[0]; if (x.size > 10 * 2 ** 20) throw new Error("This file is larger than 10 MB."); await post(`/cases/${id(S.arg)}/files?name=${id(x.name)}`, x); await done(); }, "The scan is kept"),
  year: (f) => act(async () => { await put(`/log/${S.data.log.year}`, { people: whole(val(f, "people")), hours: whole(val(f, "hours")), executive: val(f, "executive"), title: val(f, "title"), phone: val(f, "phone") }); await done(); }, "Saved"),
  setup: (f) => act(async () => { const e = f.elements, s = {}; for (const k of ["clinic", "officer", "officer_phone", "insurer", "address"]) s[k] = val(f, k); for (const k of ["public", "small", "insured"]) s[k] = e[k].checked; await put("/settings", { version: S.data.setup.version, settings: s }); await done(); }, "The setup is saved"),
  person: (f) => act(async () => { await post("/people", { staff_id: val(f, "staff_id"), name: val(f, "name"), job: val(f, "job") }); f.reset(); await done(); }, "Added"),
  span: (f) => { location.hash = link("causes", `${val(f, "from")}_${val(f, "to")}`); },
};

document.addEventListener("click", (e) => { const b = e.target.closest("button[data-do]"); if (b && clicks[b.dataset.do]) { e.preventDefault(); clicks[b.dataset.do](b); } });
document.addEventListener("submit", (e) => { const f = e.target; e.preventDefault(); if (forms[f.dataset.do]) forms[f.dataset.do](f); });
document.addEventListener("change", (e) => {
  const t = e.target, k = t.dataset.do;
  if (k === "agency") location.hash = `#/${id(t.value)}`;
  if (k === "kind" && S.page === "report") { S.kind = t.value; draw(); }
});
addEventListener("hashchange", route);
// The clock runs while the page is open.
setInterval(() => { if (["today", "case"].includes(S.page) && !document.hidden && !S.busy && !S.open) S.page === "today" ? load() : draw(); }, 60e3);
boot();
