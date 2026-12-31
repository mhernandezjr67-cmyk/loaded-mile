import { $, esc, morph, toast } from "./ui.js";
import { addDays, cap, clockAt, dayAt, dayName, due, first, HARM, has, lacks, list, order, plural, SHORT, start, unwall, wall } from "./model.js";

const S = { me: null, agency: "", page: "", arg: "", data: null, lists: null, error: "", busy: false, open: "", kind: "", harm: "", staff: [], acts: [], find: "", log: null, sent: null, report: "" };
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
const inside = () => here().may_review;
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
const radios = (name, label, l, now, down) => `<fieldset><legend>${label}</legend><div class="ticks${down ? " down" : ""}">${l.map(([k, n]) => `<label class="tick"><input type="radio" name="${name}" value="${esc(k)}"${k === now ? " checked" : ""} data-do="${name}"> ${esc(n)}</label>`).join("")}</div></fieldset>`;
const doing = (text) => `<button class="main"${S.busy ? " disabled" : ""}>${text}</button>`;
const toggle = (name, text, kind = "plain") => `<button type="button" class="${kind}" data-do="open" data-v="${esc(name)}" aria-expanded="${S.open === name}">${text}</button>`;
const cancel = `<button type="button" class="link" data-do="close">Cancel</button>`;
const named = (l, k) => l?.find((x) => x.key === k)?.name || k;
const person = (k) => named(S.lists?.staff, k), vehicle = (k) => named(S.lists?.vehicles, k);
const pairs = (l) => l.map((x) => [x.key, x.name]);
const quote = (c, more = "") => `<blockquote${more}>${esc(c.form.happened)}</blockquote>`;
const NAMES = (c) => [...c.form.staff_ids.map(person), vehicle(c.form.vehicle_id)].join(" ");

// ---------- frame ----------

function frame(main) {
  const item = (p, t) => `<a href="${link(p)}"${p === S.page ? ' aria-current="page"' : ""}>${t}</a>`, a = here();
  return `<header><a class="brand" href="${link(inside() ? "open" : "report")}">Incidents</a><nav aria-label="Pages">${inside() ? item("open", "Open") : ""}${item("report", "Report")}${inside() ? item("all", "All of a year") + item("trends", "Trends") : ""}${may() ? item("setup", "Setup") + item("record", "Record of use") : ""}</nav>
    <div class="who">${S.me.agencies.length > 1 ? `<select data-do="agency" aria-label="Agency">${S.me.agencies.map((x) => option(x.agency_id, x.name || x.agency_id, S.agency)).join("")}</select>` : esc(a.name || S.agency)}</div></header>
    <main id="main" tabindex="-1"${S.page === "open" ? ` class="two${S.arg ? " picked" : ""}"` : ""}>${main}</main>`;
}

// ---------- the open ones, and one of them ----------

const says = (s, now) => { const d = due(s.due_at, s.to_the_hour, now, zone(), today()); return `<span class="${d.late ? "late" : d.near ? "near" : ""}">${esc(cap(d.text))}</span>`; };

function openPage() {
  const d = S.data;
  if (!d) return `<div class="pane">${error() || wait}</div>`;
  const now = Date.now(), shown = d.case?.case_id, year = d.due.filter((x) => x.year);
  if (d.odd) return `<div class="pane"><a class="back always" href="${link("all", d.case.happened_on.slice(0, 4))}">All of ${d.case.happened_on.slice(0, 4)}</a>${casePane(d, now)}</div>`;
  if (!d.open.length) return `<div class="pane"><h1>Nothing is open</h1>${error()}${trouble(d)}<p>What people report appears here at once.</p><div class="buttons"><a class="main" href="${link("report")}">Report something</a><a class="plain" href="${link("all")}">Look at closed ones</a></div>${yearly(year, now)}</div>`;
  return `<aside aria-label="Open incidents"><${S.arg ? "h2" : "h1"} class="count">${plural(d.open.length, "open incident")}</${S.arg ? "h2" : "h1"}><ul class="inbox">${d.open.map((c) => { const s = first(c); return `<li data-k="${esc(c.case_id)}"><a href="${link("open", c.case_id)}"${c.case_id === shown ? ' aria-current="true"' : ""}><span class="line"><b>${esc(SHORT[c.facts.kind])}</b><span>No. ${c.number}</span></span><span class="words">${esc(c.form.happened)}</span><small>${s ? `${says(s, now)}: ${esc(s.title)}` : "Every step is done"}</small></a></li>`; }).join("")}</ul>${yearly(year, now)}</aside>
    <div class="pane">${S.arg ? `<a class="back" href="${link("open")}">All open incidents</a>` : ""}${trouble(d)}${casePane(d, now)}</div>`;
}
const trouble = (d) => (d.trouble ? `<div class="alert"><p>${esc(cap(d.trouble))}. New people and vehicles may be missing here. It is tried again by itself.</p></div>` : "");
const yearly = (l, now) => (l.length ? `<section class="year"><h2>For the whole of ${l[0].year}</h2><ul class="steps">${l.map((s) => step(String(s.year), s, now)).join("")}</ul></section>` : "");

const stepWay = (of, s) => `<form class="sheet" data-do="step" data-id="${esc(of)}" data-step="${esc(s.step)}" data-k="f-${esc(of + s.step)}">${radios("way", "What happened?", [["done", "It is done"], ["not", "It was not needed"]], "done")}<div class="fields">${input("at", "When", 'type="datetime-local" required', wall(new Date().toISOString(), zone()))}${input("note", "Note, or why it was not needed", 'maxlength="500"')}</div><div class="buttons">${doing("Keep it")}${cancel}</div></form>`;
function step(of, s, now, shut) {
  const key = `step:${of}:${s.step}`;
  const call = s.step === "hotline" ? esc(s.title).replace(/1-800-\S+/, (n) => `<a href="tel:${n.replace(/\D/g, "")}">${n}</a>`) : esc(s.title);
  if (s.done_at) return `<li class="done" data-k="${esc(key)}"><div><h3>${call}</h3><p>${s.needed ? "Done" : "Not needed"}, ${esc(when(s.done_at))}, kept by ${esc(s.by)}.${s.note ? ` ${esc(s.note)}` : ""}</p></div>${shut ? "" : `<button class="link" data-do="undo" data-id="${esc(of)}" data-v="${esc(s.step)}" aria-label="Take back: ${esc(s.title)}">Take back</button>`}</li>`;
  const by = s.to_the_hour ? when(s.due_at) : dayAt(s.due_at, zone(), { weekday: "long", month: "long", day: "numeric" });
  return `<li data-k="${esc(key)}"><div><h3>${call}</h3><p>${/^by /.test(due(s.due_at, s.to_the_hour, now, zone(), today()).text) ? `By ${esc(by)}` : `${says(s, now)}. ${esc(cap(by))}`}${s.rule ? ", by law" : ""}.${s.who ? ` ${esc(s.who)}.` : ""}</p><details><summary>Why</summary><p>${esc(s.why)}</p></details></div>${S.open === key ? "" : `<button class="plain" data-do="open" data-v="${esc(key)}" aria-label="Done: ${esc(s.title)}">Done</button>`}${S.open === key ? stepWay(of, s) : ""}</li>`;
}

const file = (f) => `<li><a href="/api${at(`/files/${id(f.file_id)}`)}" download>${esc(f.name)}</a></li>`;
const row = (name, v) => (v ? `<div><dt>${name}</dt><dd>${v}</dd></div>` : "");

function casePane(d, now) {
  const c = d.case;
  if (!c) return error() || (S.arg ? wait : `<p>${d.open.length ? "You were part of what is open, so others look into it." : ""}</p>`);
  const f = c.facts, m = c.form, r = c.review, work = !c.closed, lack = lacks(c), thanks = f.kind === "praise";
  const from = [named(S.lists.roles, m.from.role), m.from.name, m.from.contact].filter(Boolean).map(esc).join(", ").replace(/^[A-Z]/, (x) => (m.from.role ? x.toLowerCase() : x));
  const left = c.steps.filter((s) => !s.done_at).length;
  return `<div class="noprint">${error()}<div class="title"><h1>${esc(SHORT[f.kind])}, ${esc(dayAt(f.at, zone(), { month: "long", day: "numeric" }))}</h1><div class="buttons">${work ? `<button class="${lack.length ? "plain" : "main"}" data-do="shut" data-v="close">Close</button>` : `<button class="plain" data-do="shut" data-v="reopen">Open it again</button>`}<button class="plain" data-do="print" data-v="p-case">Print</button></div></div>
    ${quote(c)}
    <p class="mute">No. ${c.number}. ${from ? `From ${from}. ` : ""}Reported ${esc(when(c.at))} by ${esc(person(c.by))}.${c.closed ? " <strong>Closed.</strong>" : ""}</p>
    ${thanks ? `<p>${m.staff_ids.length ? `Tell ${esc(list(m.staff_ids.map(person)))}.` : "Say who was there, so that they hear of it."}</p>` : ""}
    ${c.steps.length ? `<section><h2>${left ? `${plural(left, "thing")} to do` : "Everything is done"}</h2><ul class="steps">${c.steps.map((s) => step(c.case_id, s, now, c.closed)).join("")}</ul></section>` : ""}</div>
    <section class="p-case"><div class="paper"><h1>Incident ${c.number}: ${esc(SHORT[f.kind])}</h1>${d.settings.committee ? "<p>Made for the agency\u2019s quality committee. Confidential.</p>" : ""}${quote(c)}</div><h2>The facts</h2><dl>${row("Happened", esc(full(f.at)))}${row("The agency heard of it", esc(full(f.known_at)))}${row("Where", esc(m.where))}${thanks ? "" : row("Harm", esc(cap(HARM[f.harm])))}${row("Who was there", esc(m.staff_ids.map(person).join(", ")))}${row("Vehicle", esc(m.vehicle_id && vehicle(m.vehicle_id)))}${row("Patient", esc(m.patient_name))}${row("Trip", esc(m.trip_id))}${f.device ? row("Device", esc([m.device.name, m.device.maker, m.device.model, m.device.serial].filter(Boolean).join(", ")) || "Not named yet") : ""}${row("From", cap(from))}${row("The state asks for the findings by", day(f.state_by))}</dl>${work ? `<div class="buttons">${toggle("facts", "Change the facts")}</div>` : ""}${S.open === "facts" ? factsForm(c) : ""}</section>
    ${thanks ? "" : `<section class="p-case"><h2>What was found</h2>${r.findings ? `<p class="long">${esc(r.findings)}</p>` : `<p class="noprint">Nothing is written yet. Hear everybody who was there, one at a time, and look at the recordings before they are written over.</p>`}
      <dl>${row("Did it happen as reported?", esc(r.outcome && named(S.lists.outcomes, r.outcome)))}${row("What led to it", esc(r.causes.map((x) => named(S.lists.causes, x)).join(". ")))}${r.actions.length ? row("What changes now", r.actions.map((a) => `${esc(a.what)} <small>${esc([a.who, `by ${day(a.by_date)}`].filter(Boolean).join(", "))}</small>`).join("")) : ""}</dl>${work ? `<div class="buttons">${toggle("review", r.findings ? "Change this" : "Write it down", r.findings ? "plain" : "main")}</div>` : ""}${S.open === "review" ? reviewForm(c, d.settings) : ""}</section>`}
    ${f.wants_answer ? `<section class="p-letter"><h2 class="noprint">The answer to ${esc(m.from.name || "them")}</h2><div class="paper"><p class="long">${esc(d.settings.address)}</p><p>${esc(dayAt(new Date().toISOString(), zone(), { month: "long", day: "numeric", year: "numeric" }))}</p></div>${r.answer && S.open !== "letter" ? `<div class="letter long">${esc(r.answer)}</div>` : ""}<div class="buttons">${work ? toggle("letter", r.answer ? "Change the letter" : "Write the letter") : ""}${r.answer ? `<button class="plain" data-do="print" data-v="p-letter">Print the letter</button>` : ""}</div>${S.open === "letter" ? `<form class="sheet" data-do="letter" data-k="f-letter">${area("answer", "The letter", 14, r.answer || start(c, d.settings), 'maxlength="10000"')}<p class="mute">Say what was found and what changes, and nothing about another person\u2019s health.${d.settings.committee ? " What the quality committee wrote may lose its protection when it is copied here. Ask your lawyer first." : ""}</p><div class="buttons">${doing("Keep the letter")}${cancel}</div></form>` : ""}</section>` : ""}
    ${f.wants_statement ? `<section class="p-state"><h2>The state\u2019s statement on where to complain</h2>${d.settings.statement ? `<p class="long">${esc(d.settings.statement)}</p><div class="buttons"><button class="plain" data-do="print" data-v="p-state">Print the statement</button></div>` : `<p>The setup has none yet. ${may() ? `Paste it into the <a href="${link("setup")}">setup</a>.` : "Ask a manager to paste it there."}</p>`}</section>` : ""}
    <section class="noprint"><h2>Papers and photos</h2>${d.files.length ? `<ul class="rows">${d.files.map(file).join("")}</ul>` : ""}<div class="buttons">${toggle("scan", "Add one")}</div>${S.open === "scan" ? `<form class="sheet" data-do="scan" data-k="f-scan"><label class="field">A photo or a PDF, up to 10 MB<input type="file" name="scan" accept="application/pdf,image/png,image/jpeg,image/webp" required></label><div class="buttons">${doing("Keep it")}${cancel}</div></form>` : ""}</section>
    ${d.before.length ? `<section class="noprint"><details><summary>Changed ${plural(d.before.length, "time")}</summary><ul class="rows">${d.before.map((b, i) => `<li>${esc(when(b.changed_at))}, ${esc(b.changed_by)}<small>${esc(changes(b, i ? d.before[i - 1] : c))}</small></li>`).join("")}</ul></details></section>` : ""}`;
}

const WORDS = { kind: "kind", at: "when it happened", known_at: "when the agency heard of it", harm: "harm", device: "device", injured: "somebody hurt in the crash", damaged: "damage or a patient aboard", replaced_at: "vehicle replaced", victim: "who may be abused", suspected_at: "first suspected", wants_answer: "wants an answer", wants_statement: "wants the state\u2019s statement", state_by: "the state\u2019s day", happened: "the words of the report", where: "where", trip_id: "trip", patient_name: "patient", vehicle_id: "vehicle", staff_ids: "who was there", from: "who it came from", findings: "findings", outcome: "whether it happened so", causes: "what led to it", actions: "what changes", answer: "the letter" };
function changes(a, b) {
  const out = [];
  for (const part of ["facts", "form", "review"]) for (const k of Object.keys(b[part])) {
    const x = a[part][k], y = b[part][k];
    if (JSON.stringify(x) === JSON.stringify(y)) continue;
    const say = (v) => (v === null || v === "" ? "nothing" : typeof v === "boolean" ? (v ? "yes" : "no") : k === "staff_ids" ? v.map(person).join(", ") || "nobody" : /T\d\d:/.test(v) ? full(v) : v.length > 160 ? v.slice(0, 160) + "…" : v);
    out.push(typeof y === "object" && y && k !== "staff_ids" ? WORDS[k] : `${WORDS[k] || k}: from ${say(x)} to ${say(y)}`);
  }
  return out.length ? out.map((x) => `${cap(x.replace(/[.\s]+$/, ""))}.`).join(" ") : "Saved without a change.";
}

// ---------- forms ----------

const staffField = () => `<fieldset class="chosen"><legend>Who was there</legend>${S.staff.map((k) => `<span data-k="s-${esc(k)}">${esc(person(k))} <button type="button" class="link" data-do="lessstaff" data-v="${esc(k)}" aria-label="Take ${esc(person(k))} away">Remove</button></span>`).join("")}<label>${S.staff.length ? "Add another" : "Add a person"}<select name="addstaff" data-do="addstaff" data-k="add${S.staff.length}">${option("", "Choose", "")}${S.lists.staff.filter((x) => !S.staff.includes(x.key)).map((x) => option(x.key, x.name)).join("")}</select></label></fieldset>`;
const deviceFields = (v) => `<div class="fields">${input("d-name", "What it is, such as a monitor", 'maxlength="100"', v.name)}${input("d-maker", "Maker", 'maxlength="100"', v.maker)}${input("d-model", "Model", 'maxlength="100"', v.model)}${input("d-serial", "Serial or lot number", 'maxlength="100"', v.serial)}</div>`;

function factsForm(c) {
  const f = c.facts, m = c.form, k = S.kind || f.kind, t = (n, l, v, more = "") => input(n, l, `type="datetime-local" ${more}`, wall(v, zone()));
  return `<form class="sheet" data-do="facts" data-k="f-facts"><div class="fields"><label>Kind<select name="kind" data-do="kind">${Object.entries(SHORT).map(([a, b]) => option(a, b, k)).join("")}</select></label>${t("at", "When it happened", f.at, "required")}${t("known_at", "When the agency heard of it", f.known_at, "required")}</div>
    ${k === "praise" ? "" : radios("harm", "What harm came of it?", pairs(S.lists.harm), f.harm, true)}
    ${k === "vehicle" ? `<fieldset><legend>The crash</legend><div class="ticks down">${tick("injured", "It hurt or killed somebody", f.injured)}${tick("damaged", "The vehicle was damaged or could not drive on, or a patient was aboard", f.damaged)}</div></fieldset><div class="fields">${t("replaced_at", "Another vehicle took its place on", f.replaced_at)}</div>` : ""}
    ${k === "abuse" ? radios("victim", "Who is it about?", [["child", "A child"], ["adult", "Somebody of 65 or more, or with a disability"]], f.victim || "child") + `<div class="fields">${t("suspected_at", "When they first suspected it", f.suspected_at)}</div>` : ""}
    ${k === "praise" ? "" : k === "device" ? `<fieldset><legend>The device</legend>${deviceFields(m.device)}</fieldset>` : tick("device", "A medical device may have had a part in it, even by a wrong use", f.device) + (f.device ? deviceFields(m.device) : "")}
    ${area("happened", "In the words of the report", 4, m.happened, 'maxlength="5000"')}
    <div class="fields">${input("where", "Where", 'maxlength="200"', m.where)}${choose("vehicle_id", "Vehicle", pairs(S.lists.vehicles), m.vehicle_id, "None")}${input("patient_name", "Patient", 'maxlength="100"', m.patient_name)}${input("trip_id", "Trip ID", 'maxlength="60"', m.trip_id)}</div>${staffField()}
    <div class="fields">${choose("role", "It came from", pairs(S.lists.roles), m.from.role, "Not said")}${input("from_name", "Their name", 'maxlength="100"', m.from.name)}${input("contact", "How to reach them", 'maxlength="300"', m.from.contact)}</div>
    ${k === "praise" ? "" : `<div class="down">${tick("wants_answer", "They expect an answer", f.wants_answer)}${tick("wants_statement", "They asked where else they can complain", f.wants_statement)}</div><div class="fields">${input("state_by", "The state asks for the findings by", 'type="date"', f.state_by)}</div>`}
    <div class="buttons">${doing("Save")}${cancel}</div></form>`;
}

function reviewForm(c, set) {
  const r = c.review;
  return `<form class="sheet" data-do="review" data-k="f-review">${area("findings", "What happened, and how you know it", 9, r.findings, 'maxlength="20000"')}<p class="mute">Write what people saw and did, not what kind of people they are.${set.committee ? " This is written for the agency\u2019s quality committee." : ""}</p>
    ${radios("outcome", "Did it happen as it was reported?", pairs(S.lists.outcomes), r.outcome)}
    <fieldset><legend>What led to it? Mark all that did</legend><div class="ticks grid">${S.lists.causes.map((x) => tick(`c-${x.key}`, esc(x.name), r.causes.includes(x.key))).join("")}</div></fieldset>
    <fieldset><legend>What changes, so that it does not happen again?</legend>${S.acts.map((a, i) => `<div class="fields act" data-k="act${a.k}">${input(`what-${i}`, "What", 'required maxlength="300"', a.what)}${input(`who-${i}`, "Who does it", 'maxlength="100"', a.who)}${input(`by-${i}`, "By", 'type="date" required', a.by_date)}<button type="button" class="link" data-do="lessacts" data-v="${i}" aria-label="Take change ${i + 1} away">Remove</button></div>`).join("")}<button type="button" class="plain" data-do="moreacts">Add a change</button></fieldset>
    <div class="buttons">${doing("Save")}${cancel}</div></form>`;
}

// ---------- reporting ----------

function reportPage() {
  if (!S.lists) return error() || wait;
  if (S.sent) return sentPage();
  const k = S.kind, l = S.lists;
  return `<h1>Tell us what happened</h1><p>A few words are enough. Say what you saw, also when it was your own mistake. If somebody who works here was hurt or stuck by a needle, report that in Safety.</p>${error()}
    <form data-do="report" data-k="f-report">${radios("kind", "What is it about?", pairs(l.kinds), k, true)}
    ${k === "abuse" ? `<div class="alert"><p><strong>You call the state yourself: <a href="tel:${l.hotline.replace(/\D/g, "")}">${esc(l.hotline)}</a>.</strong> About a child within 24 hours, about somebody of 65 or more or with a disability at once. Nobody can do it for you, and this report does not replace the call. If they are in danger now, call 911 first.</p></div>${radios("victim", "Who is it about?", [["child", "A child"], ["adult", "Somebody of 65 or more, or with a disability"]], "child")}` : ""}
    ${k ? `${area("happened", k === "praise" ? "What did they say?" : "What happened?", 5, "", 'required maxlength="5000"')}
      <div class="fields">${input("at", "When", 'type="datetime-local" required', wall(new Date().toISOString(), zone()))}${input("where", "Where", 'maxlength="200"')}${choose("vehicle_id", "Vehicle", pairs(l.vehicles), "", "None")}${k === "praise" ? "" : input("trip_id", "Trip ID, if you know it", 'maxlength="60"')}</div>
      ${staffField()}
      ${k === "device" ? `<fieldset><legend>The device. Take it out of use, and do not clean it</legend>${deviceFields({ name: "", maker: "", model: "", serial: "" })}</fieldset>` : ""}
      ${k === "vehicle" ? `<fieldset><legend>The crash</legend><div class="ticks down">${tick("injured", "It hurt or killed somebody")}${tick("damaged", "The vehicle was damaged or could not drive on, or a patient was aboard")}</div></fieldset>` : ""}
      ${["praise", "abuse"].includes(k) ? "" : radios("harm", "What harm came of it?", pairs(l.harm), "", true)}
      ${["complaint", "praise"].includes(k) ? `<div class="fields">${choose("role", "Who said it?", pairs(l.roles).filter(([x]) => x !== "staff"), "", "Choose")}${input("from_name", "Their name", 'maxlength="100"')}${input("contact", "How to reach them", 'maxlength="300"')}</div>${k === "complaint" ? `<div class="down">${tick("wants_answer", "They expect an answer", true)}${tick("wants_statement", "They asked where else they can complain")}</div>` : ""}` : ""}
      ${k === "praise" ? "" : tick("unnamed", "Leave my name out. The managers then see \u201cSomebody who works here\u201d. The shared sign-in may still note that you were on this page")}
      <div class="buttons">${doing("Send the report")}</div>` : ""}</form>`;
}
function sentPage() {
  const l = S.sent.now, n = Date.now();
  return `<h1>${l.length ? "It is in. Now do this" : "It is in"}</h1>${l.length ? `<ul class="steps">${l.map((x) => `<li><div><h3>${esc(x.title)}</h3><p>${says({ ...x, to_the_hour: true }, n)}. ${esc(x.why)}</p></div></li>`).join("")}</ul>` : "<p>The people who look into it see it now.</p>"}
    <div class="buttons">${inside() ? `<a class="main" href="${link("open", S.sent.case_id)}">Open it</a>` : ""}<button class="plain" data-do="another">Report something else</button></div>`;
}

// ---------- a year ----------

function allPage() {
  const d = S.data;
  if (!d?.cases) return error() || wait;
  const l = S.find ? d.cases.filter((c) => has(c, S.find, NAMES)) : d.cases, y = d.year;
  return `<div class="title"><h1>${plural(d.cases.length, "report")} in ${y}</h1><div class="buttons"><a class="plain" href="${link("all", y - 1)}">${y - 1}</a>${y < +today().slice(0, 4) ? `<a class="plain" href="${link("all", y + 1)}">${y + 1}</a>` : ""}</div></div>${error()}
    ${d.cases.length ? `<label class="field find">Find a word, a name or a number<input type="search" name="find" data-do="find" value=""></label>${l.length ? `<ul class="book">${l.map((c) => `<li data-k="${esc(c.case_id)}"><div class="mute">${day(c.happened_on)}<br>No. ${c.number}</div><div><a href="${link("open", c.case_id)}">${esc(SHORT[c.facts.kind])}${["serious", "death"].includes(c.facts.harm) ? `, ${HARM[c.facts.harm]}` : ""}</a><p>${esc(c.form.happened)}</p>${c.review.outcome ? `<small>${esc(named(S.lists.outcomes, c.review.outcome))}.${c.review.actions.length ? ` ${plural(c.review.actions.length, "change")}.` : ""}</small>` : ""}</div><div>${c.closed ? `<span class="mute">Closed</span>` : `<strong>Open</strong>`}</div></li>`).join("")}</ul>` : `<p>None of them has all of these words.</p>`}` : "<p>Nothing was reported.</p>"}`;
}

// ---------- trends ----------

function trendsPage() {
  const d = S.data;
  if (!d?.months) return error() || wait;
  const thanks = d.months.reduce((n, m) => n + m.praise, 0), bad = d.cases - thanks, most = Math.max(1, ...d.months.map((m) => m.count));
  const bars = (l) => { const top = Math.max(1, ...l.map((x) => x.count)); return `<ul class="bars">${l.map((x) => `<li><span>${esc(x.name)}</span><span class="bar" aria-hidden="true"><i data-wide="${Math.round((x.count / top) * 100)}"></i></span><b>${x.count}</b>${x.harmed ? `<small>${x.harmed} with serious harm or a death</small>` : ""}</li>`).join("")}</ul>`; };
  const name = (m) => new Date(m.month + "-15T12:00:00Z").toLocaleDateString("en-US", { timeZone: "UTC", month: "short" });
  const kinds = d.kinds.filter((k) => k.key !== "praise").map((k) => ({ ...k, name: SHORT[k.key] })), cause = d.causes[0];
  return `<h1>${cause ? `Most often named: ${esc(cause.name[0].toLowerCase() + cause.name.slice(1))}` : "What went wrong, and how often"}</h1><p>${plural(bad, "incident")} and ${thanks ? plural(thanks, "thank-you") : "no thank-yous"} from ${day(d.from)} through ${day(d.to)}.${d.answered ? ` ${plural(d.answered, "complaint")} answered, ${d.answered_in_time} within the goal of the setup. Half were answered within ${plural(d.middle_days, "day")}.` : ""}</p>${error()}
    <form data-do="span" data-k="f-span"><div class="fields">${input("from", "From", 'type="date" required', d.from)}${input("to", "To", 'type="date" required', d.to)}<div>${doing("Show")}</div></div></form>
    ${d.cases ? `<section><h2>Incidents by month</h2><div class="roll" tabindex="0" role="region" aria-label="Incidents by month"><ol class="months">${d.months.map((m, i) => `<li><div><span class="n">${m.count}</span><i data-tall="${Math.round((m.count / most) * 100)}"></i></div><span>${name(m)}${i === 0 || m.month.endsWith("-01") ? `<br>${m.month.slice(0, 4)}` : ""}</span></li>`).join("")}</ol></div></section>
    <section><h2>What it was about</h2>${bars(kinds)}</section>${d.causes.length ? `<section><h2>What led to it</h2><p class="mute">One incident can have several.</p>${bars(d.causes)}</section>` : ""}${d.vehicles.length ? `<section><h2>Which vehicle</h2><p class="mute">A vehicle that runs more calls has more of them.</p>${bars(d.vehicles)}</section>` : ""}` : "<p>Nothing was reported in this time.</p>"}`;
}

// ---------- setup ----------

function setupPage() {
  const d = S.data;
  if (!d?.setup) return error() || wait;
  const s = d.setup.settings;
  return `<h1>Setup</h1>${error()}<form data-do="setup" data-k="f-setup-${d.setup.version}"><h2>Your own goals</h2><p>No rule names these times, so the agency sets them. Times that a law gives cannot be changed.</p><div class="fields">${input("thank", "Business days to say a complaint has arrived", 'inputmode="numeric" required', s.thank_days)}${input("review", "Days to find out what happened", 'inputmode="numeric" required', s.review_days)}${input("answer", "Days to answer a complaint", 'inputmode="numeric" required', s.answer_days)}</div>
    <h2>Who else may look into incidents</h2><p>Managers may already. Name others here by the user ID of their sign-in, such as the medical director. Nobody can open one that they were part of.</p>${S.acts.map((a, i) => `<div class="fields" data-k="rev${a.k}">${input(`user-${i}`, "User ID", 'required maxlength="60"', a.user_id)}${input(`name-${i}`, "Name", 'maxlength="100"', a.name)}<button type="button" class="link" data-do="lessacts" data-v="${i}" aria-label="Take person ${i + 1} away">Remove</button></div>`).join("")}<button type="button" class="plain" data-do="morerev">Add a person</button>
    <h2>Letters</h2><div class="fields">${input("signs", "Who signs, with the title", 'maxlength="200"', s.signs)}${input("address", "Address on top", 'maxlength="300"', s.address)}</div>
    ${area("statement", "The state\u2019s statement on where to complain. Ask the state\u2019s EMS office for the words", 5, s.statement, 'maxlength="5000"')}
    <div class="down">${tick("committee", "Findings are written for the agency\u2019s quality committee. Prints then say so. Ask your lawyer what that protects", s.committee)}</div><div class="buttons">${doing("Save")}</div></form>
    <section><h2>${plural(S.lists.staff.length, "person", "people")} and ${plural(S.lists.vehicles.length, "vehicle")}</h2><p>${d.setup.dispatch ? "Crews and vehicles come from dispatch by themselves. Add others here, such as the office." : "Add everybody who works here."}</p><p>${esc(S.lists.staff.map((p) => p.name).join(", "))}</p><div class="buttons">${toggle("person", "Add a person")}</div>${S.open === "person" ? `<form class="sheet" data-do="person" data-k="f-person"><div class="fields">${input("name", "Name", 'required maxlength="100"')}${input("job", "Job", 'maxlength="100"')}${input("staff_id", "Staff ID", 'maxlength="60" placeholder="Leave empty for a new one"')}</div><div class="buttons">${doing("Add")}${cancel}</div></form>` : ""}</section>`;
}

// ---------- the record ----------

const DID = { settings: "Changed the setup", reported: "Reported an incident", case: "Changed an incident", closed: "Closed an incident", reopened: "Opened an incident again", step: "Marked a step", step_undone: "Took a mark back", file: "Added a paper", person: "Added or changed a person" };
function recordPage() {
  const l = S.log;
  if (!l) return error() || wait;
  return `<h1>Record of use</h1><p>Who changed what. It cannot be changed or deleted.</p>${error()}<table class="stack"><thead><tr><th>What</th><th>Time</th><th>Who</th></tr></thead><tbody>${l.map((e) => { const c = /^INC-\w+/.exec(e.detail)?.[0]; return `<tr data-k="${e.seq}"><th scope="row" class="long">${c ? `<a href="${link("open", c)}">${esc(DID[e.what] || e.what)}</a>` : esc(DID[e.what] || e.what)}${e.person ? `: ${esc(e.person)}` : ""}${e.detail ? `<small>${esc(e.detail)}</small>` : ""}</th><td>${esc(full(e.at))}</td><td>${esc(e.who)}</td></tr>`; }).join("")}</tbody></table>${l.length && l.length % 200 === 0 ? `<button class="plain" data-do="morelog">Show older</button>` : ""}`;
}

// ---------- drawing and loading ----------

const PAGES = { open: openPage, report: reportPage, all: allPage, trends: trendsPage, setup: setupPage, record: recordPage };
const TITLE = { open: "Open", report: "Report", all: "All of a year", trends: "Trends", setup: "Setup", record: "Record of use" };
const NEED = { open: inside, all: inside, trends: inside, setup: may, record: may, report: () => true };

function draw() {
  const app = $("#app");
  if (!S.me) return morph(app, error() || `<p class="wait">Opening…</p>`);
  if (!here()) return morph(app, `<main id="main"><h1>Incidents</h1>${error()}${S.me.gated ? `<p>Your sign-in does not include this for any agency. Ask your manager.</p>` : `<p>Give the agency that this is for. With dispatch running, agencies come from there.</p><form class="sheet" data-do="agencynew" data-k="f-agency"><div class="fields">${input("agency_id", "Agency ID", 'required maxlength="60"')}${input("name", "Name", 'required maxlength="100"')}${input("timezone", "Time zone", 'required maxlength="60"', "America/Chicago")}</div><div class="buttons">${doing("Start")}</div></form>`}</main>`);
  morph(app, frame(PAGES[S.page]?.() || ""));
  // The page's own rules allow no style written in the text, so lengths are set here.
  for (const e of document.querySelectorAll("[data-wide]")) e.style.width = `${e.dataset.wide}%`;
  for (const e of document.querySelectorAll("[data-tall]")) e.style.height = `${(e.dataset.tall / 100) * 130}px`;
  const tab = $("header nav [aria-current]"), nav = tab?.parentElement;
  if (nav && S.shown !== S.page) { nav.scrollLeft = tab.offsetLeft - nav.offsetLeft - (nav.clientWidth - tab.offsetWidth) / 2; S.shown = S.page; }
}

async function lists() { S.lists ||= await get("/lists"); }
const LOAD = {
  open: async () => {
    const [d] = await Promise.all([get("/today"), lists()]);
    d.open = order(d.open);
    // The one on the screen stays there while it is open, also when another becomes more urgent.
    const pick = S.arg || (d.open.find((c) => c.case_id === S.data?.case?.case_id) || d.open.find((c) => !mine(c)))?.case_id;
    let one = {};
    if (pick) { try { one = await get(`/cases/${id(pick)}`); } catch (e) { S.error = e.message; } }
    return { ...d, ...one, odd: !!S.arg && !!one.case && !d.open.some((c) => c.case_id === pick) };
  },
  report: async () => { await lists(); return {}; },
  all: async () => { const [d] = await Promise.all([get(`/cases?year=${id(S.arg || today().slice(0, 4))}`), lists()]); return d; },
  trends: () => { const [a, z] = S.arg ? S.arg.split("_") : [addDays(today().slice(0, 8) + "01", -334).slice(0, 8) + "01", today()]; return get(`/trends?from=${id(a)}&to=${id(z || "")}`); },
  setup: async () => { S.lists = null; const [s] = await Promise.all([get("/settings"), lists()]); if (S.data?.setup?.version !== s.version) S.acts = (s.settings.reviewers || []).map((a) => ({ ...a, k: ++nth })); return { setup: s }; },
  record: async () => { S.log = (await get("/events")).events; return {}; },
};
const mine = (c) => c.form.staff_ids.some((k) => k.toLowerCase() === S.me.user_id.toLowerCase());
let nth = 0, turn = 0;
async function load() {
  const my = ++turn;
  try { const d = await LOAD[S.page](); if (my === turn) S.data = d; } catch (e) { if (my === turn) S.error = e.message; }
  if (my === turn) draw();
}

function route() {
  const [a, page, arg] = location.hash.replace(/^#\/?/, "").split("/").map((v) => { try { return decodeURIComponent(v); } catch { return ""; } });
  if (!S.me) return draw();
  const known = S.me.agencies.find((v) => v.agency_id === a) || S.me.agencies[0];
  if (!known) return draw();
  const other = S.agency !== known.agency_id;
  S.agency = known.agency_id;
  if (a !== known.agency_id || !PAGES[page] || !NEED[page]()) { location.replace(link(inside() ? "open" : "report")); return; }
  const begun = !S.page, moved = S.page !== page || S.arg !== (arg || "") || other, turned = S.page !== page || other;
  Object.assign(S, { page, arg: arg || "", error: "" });
  if (other) S.lists = null;
  if (moved) Object.assign(S, { data: turned ? null : S.data && { ...S.data, case: null }, open: "", kind: "", staff: [], acts: [], find: "", sent: null, report: "" });
  draw();
  if (moved && !begun) { scrollTo(0, 0); $("#main")?.focus({ preventScroll: true }); }
  document.title = `${TITLE[page]}, incidents`;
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
  try { await f(); if (said) toast(typeof said === "function" ? said() : said); } catch (e) { S.error = e.message; } finally { S.busy = false; }
  draw();
  if (S.error) $("[role=alert]")?.scrollIntoView({ block: "center" });
}
const done = async () => { S.open = ""; await load(); };
const val = (f, n) => f.elements[n]?.value.trim() ?? "";
const on = (f, n) => !!f.elements[n]?.checked;
const whole = (t) => { if (!/^\d+$/.test(t)) throw new Error("Type a whole number."); return Number(t); };
const save = async (x) => { const c = S.data.case; await put(`/cases/${id(c.case_id)}`, { version: c.version, facts: { ...c.facts, ...x.facts }, form: { ...c.form, ...x.form }, review: { ...c.review, ...x.review } }); await done(); };
const readActs = (f) => S.acts.map((a, i) => (S.page === "setup" ? { ...a, user_id: val(f, `user-${i}`), name: val(f, `name-${i}`) } : { ...a, what: val(f, `what-${i}`), who: val(f, `who-${i}`), by_date: val(f, `by-${i}`) }));
const device = (f) => ({ name: val(f, "d-name"), maker: val(f, "d-maker"), model: val(f, "d-model"), serial: val(f, "d-serial") });

const clicks = {
  open: (b) => {
    S.open = S.open === b.dataset.v ? "" : b.dataset.v; S.error = ""; S.kind = "";
    const c = S.data?.case;
    if (S.open === "facts") S.staff = [...c.form.staff_ids];
    if (S.open === "review") S.acts = c.review.actions.map((a) => ({ ...a, k: ++nth }));
    draw(); const f = $("form.sheet"); if (f && S.open) { f.scrollIntoView({ block: "nearest" }); f.querySelector("input, select, textarea")?.focus({ preventScroll: true }); }
  },
  close: () => { S.open = ""; S.error = ""; draw(); },
  another: () => { Object.assign(S, { sent: null, report: "", kind: "", staff: [] }); draw(); },
  print: (b) => { document.body.className = b.dataset.v; print(); document.body.className = ""; },
  undo: (b) => act(async () => { await post(`/steps/${id(b.dataset.id)}/${id(b.dataset.v)}/undo`, {}); await load(); }, "Taken back"),
  shut: (b) => act(async () => { const c = S.data.case.case_id; await post(`/cases/${id(c)}/${b.dataset.v}`, {}); await done(); }, b.dataset.v === "close" ? "It is closed" : "It is open again"),
  lessstaff: (b) => { S.staff = S.staff.filter((k) => k !== b.dataset.v); draw(); },
  moreacts: (b) => { S.acts = [...readActs(b.closest("form")), { what: "", who: "", by_date: addDays(today(), 30), k: ++nth }]; draw(); },
  morerev: (b) => { S.acts = [...readActs(b.closest("form")), { user_id: "", name: "", k: ++nth }]; draw(); },
  lessacts: (b) => { S.acts = readActs(b.closest("form")).filter((_, i) => i !== +b.dataset.v); draw(); },
  morelog: () => act(async () => { S.log = [...S.log, ...(await get(`/events?before=${S.log.at(-1).seq}`)).events]; }),
};

const forms = {
  agencynew: (f) => act(async () => { await api("POST", "/agencies", { agency_id: val(f, "agency_id"), name: val(f, "name"), timezone: val(f, "timezone") }); await boot(); }),
  report: (f) => act(async () => {
    const kind = val(f, "kind");
    if (!kind) throw new Error("Choose what it is about.");
    S.report ||= crypto.randomUUID?.() || String(Date.now()) + Math.random(); // the same one when it is sent again
    S.sent = await post("/reports", { report_id: S.report, unnamed: on(f, "unnamed"),
      facts: { kind, at: unwall(val(f, "at"), zone()), harm: val(f, "harm"), victim: val(f, "victim"), injured: on(f, "injured"), damaged: on(f, "damaged"), wants_answer: on(f, "wants_answer"), wants_statement: on(f, "wants_statement") },
      form: { happened: val(f, "happened"), where: val(f, "where"), vehicle_id: val(f, "vehicle_id"), trip_id: val(f, "trip_id"), staff_ids: S.staff, device: device(f), from: { role: val(f, "role") || (["complaint", "praise"].includes(kind) || on(f, "unnamed") ? "" : "staff"), name: val(f, "from_name"), contact: val(f, "contact") } } });
    S.staff = []; scrollTo(0, 0);
  }, "The report is in"),
  step: (f) => act(async () => { await post(`/steps/${id(f.dataset.id)}/${id(f.dataset.step)}`, { done_at: unwall(val(f, "at"), zone()), needed: val(f, "way") === "done", note: val(f, "note") }); await done(); }, "Kept"),
  facts: (f) => act(async () => {
    const old = S.data.case.facts, x = { kind: val(f, "kind"), wants_answer: on(f, "wants_answer"), wants_statement: on(f, "wants_statement"), state_by: val(f, "state_by"), harm: val(f, "harm"), victim: val(f, "victim"), injured: on(f, "injured"), damaged: on(f, "damaged"), device: on(f, "device") };
    // A time that nobody touched keeps its seconds.
    for (const k of ["at", "known_at", "replaced_at", "suspected_at"]) if (f.elements[k]) x[k] = old[k] && val(f, k) === wall(old[k], zone()) ? old[k] : val(f, k) ? unwall(val(f, k), zone()) : null;
    const m = { staff_ids: S.staff, from: { role: val(f, "role"), name: val(f, "from_name"), contact: val(f, "contact") } };
    for (const k of ["happened", "where", "vehicle_id", "patient_name", "trip_id"]) m[k] = val(f, k);
    if (f.elements["d-name"]) m.device = device(f);
    await save({ facts: x, form: m });
  }, "The facts are saved"),
  review: (f) => act(async () => {
    await save({ review: { findings: val(f, "findings"), outcome: val(f, "outcome"), causes: S.lists.causes.map((x) => x.key).filter((k) => on(f, `c-${k}`)), actions: readActs(f).map(({ k, ...a }) => a) } });
  }, "Saved"),
  letter: (f) => act(async () => { await save({ review: { answer: val(f, "answer") } }); }, "The letter is kept"),
  scan: (f) => act(async () => { const x = f.elements.scan.files[0]; if (x.size > 10 * 2 ** 20) throw new Error("This file is larger than 10 MB."); await post(`/cases/${id(S.data.case.case_id)}/files?name=${id(x.name)}`, x); await done(); }, "It is kept"),
  setup: (f) => act(async () => { await put("/settings", { version: S.data.setup.version, settings: { thank_days: whole(val(f, "thank")), answer_days: whole(val(f, "answer")), review_days: whole(val(f, "review")), reviewers: readActs(f).map(({ k, ...a }) => a), signs: val(f, "signs"), address: val(f, "address"), statement: val(f, "statement"), committee: on(f, "committee") } }); await done(); }, "The setup is saved"),
  person: (f) => act(async () => { await post("/people", { staff_id: val(f, "staff_id"), name: val(f, "name"), job: val(f, "job") }); f.reset(); await done(); }, "Added"),
  span: (f) => { location.hash = link("trends", `${val(f, "from")}_${val(f, "to")}`); },
};

document.addEventListener("click", (e) => { const b = e.target.closest("button[data-do]"); if (b && clicks[b.dataset.do]) { e.preventDefault(); clicks[b.dataset.do](b); } });
document.addEventListener("submit", (e) => { const f = e.target; e.preventDefault(); if (forms[f.dataset.do]) forms[f.dataset.do](f); });
document.addEventListener("input", (e) => { if (e.target.dataset.do === "find") { S.find = e.target.value.trim(); draw(); } });
document.addEventListener("change", (e) => {
  const t = e.target, k = t.dataset.do;
  if (k === "agency") location.hash = `#/${id(t.value)}`;
  if (k === "kind") { S.kind = t.value; draw(); }
  if (k === "addstaff" && t.value) { S.staff = [...S.staff, t.value]; draw(); $('select[name="addstaff"]')?.focus(); }
});
addEventListener("hashchange", route);
// Deadlines come closer while the page is open.
setInterval(() => { if (S.page === "open" && !document.hidden && !S.busy && !S.open) load(); }, 60e3);
boot();
