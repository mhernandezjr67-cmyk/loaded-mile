import { $, esc, morph, toast } from "./ui.js";
import { addDays, cap, dayName, due, first, gap, has, list, may, next, now, open, plural, road, where } from "./model.js";

const S = { me: null, agency: "", page: "", arg: "", data: null, error: "", busy: false, open: "", way: "", own: [], find: "", log: null };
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
const today = () => here().today;

// ---------- words ----------

const zone = () => here().zone;
const day = (d, how) => (d ? dayName(d, today(), how) : "");
const full = (t) => new Date(t).toLocaleString("en-US", { timeZone: zone(), month: "short", day: "numeric", year: "numeric", hour: "numeric", minute: "2-digit" });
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
const job = (p) => named(S.data.jobs, p.facts.job);
const date = (name, label, value = "", extra = "") => input(name, label, `type="date" ${extra}`, value);
const says = (d) => { const x = due(d, today()); return `<span class="${x.late ? "late" : x.near ? "near" : ""}">${esc(cap(x.text))}</span>`; };

// ---------- frame ----------

function frame(main) {
  const item = (p, t) => `<a href="${link(p)}"${p === S.page || (p === "people" && S.page === "person") ? ' aria-current="page"' : ""}>${t}</a>`, a = here();
  return `<header><a class="brand" href="${link("now")}">Hiring</a><nav aria-label="Pages">${item("now", "This week")}${item("people", "People")}${item("openings", "Openings")}${item("numbers", "Numbers")}${item("setup", "Setup")}${item("record", "Record of use")}</nav>
    <div class="who">${S.me.agencies.length > 1 ? `<select data-do="agency" aria-label="Agency">${S.me.agencies.map((x) => option(x.agency_id, x.name || x.agency_id, S.agency)).join("")}</select>` : esc(a.name || S.agency)}</div></header>
    <main id="main" tabindex="-1">${main}</main>`;
}

const trouble = (d) => (d.trouble ? `<div class="alert"><p>${esc(cap(d.trouble))}. What is said here about shifts may be old. It is tried again by itself.</p></div>` : "");
const wrong = (p) => (p.wrong.length ? `<div class="alert">${p.wrong.map((w) => `<p>${esc(w)}</p>`).join("")}</div>` : "");

// ---------- steps ----------

const stepWay = (of, s) => `<form class="sheet" data-do="step" data-id="${esc(of)}" data-step="${esc(s.step)}" data-k="f-${esc(of + s.step)}">${radios("way", "What happened?", [["done", "It is done"], ["not", "It was not needed"]], "done")}<div class="fields">${date("on", "On", today(), "required")}${input("note", "Note, or why it was not needed", 'maxlength="500"')}</div><div class="buttons">${doing("Keep it")}${cancel}</div></form>`;
function step(p, s, h = "h3") {
  const key = `step:${p.person_id}:${s.step}`, shut = !!p.erased_at;
  if (s.done_on) return `<li class="done" data-k="${esc(key)}"><div><${h}>${esc(s.title)}</${h}><p>${s.needed ? "Done" : "Not needed"}, ${day(s.done_on)}, kept by ${esc(s.by)}.${s.note ? ` ${esc(s.note)}` : ""}</p></div>${shut ? "" : `<button class="link" data-do="undo" data-id="${esc(p.person_id)}" data-v="${esc(s.step)}" aria-label="Take back: ${esc(s.title)}">Take back</button>`}</li>`;
  return `<li data-k="${esc(key)}"><div><${h}>${esc(s.title)}</${h}><p>${says(s.due_on)}${s.rule ? ", by law" : ""}.${s.stops ? " Before they go out." : ""}</p><details><summary>Why</summary><p>${esc(s.why)}</p></details></div>${S.open === key ? stepWay(p.person_id, s) : `<button class="plain" data-do="open" data-v="${esc(key)}" aria-label="Done: ${esc(s.title)}, ${esc(p.name)}">Done</button>`}</li>`;
}

// ---------- this week ----------

function nowPage() {
  const d = S.data;
  if (!d?.people) return error() || wait;
  const l = now(d.people, today()), n = l.reduce((a, x) => a + x.steps.length, 0), late = l.reduce((a, x) => a + x.steps.filter((s) => s.due_on < today()).length, 0);
  return `<div class="title"><h1>${n ? `${plural(n, "thing")} to do this week${late ? `, ${late} of them late` : ""}` : "Nothing is due this week"}</h1><div class="buttons"><a class="main" href="${link("person", "new")}">Somebody new</a></div></div>${error()}${trouble(d)}
    ${l.map(({ p, steps }) => `<section class="one" data-k="${esc(p.person_id)}"><div class="head"><h2><a href="${link("person", p.person_id)}">${esc(p.name)}</a></h2><p>${esc(job(p))}. ${esc(where(p, today()))}.</p></div><div>${wrong(p)}${steps.length ? `<ul class="steps">${steps.map((s) => step(p, s)).join("")}</ul>` : ""}</div></section>`).join("")}
    ${l.length ? "" : `<p>${d.people.length ? "Everybody has what they need for now." : "Begin with an application, or with somebody who works here already."}</p>`}`;
}

// ---------- people ----------

const STAGES = [["applied", "Applied"], ["talking", "Talking"], ["offered", "Offer made"], ["starting", "Beginning soon"], ["new", "New here"]];
const stage = (p) => (p.stage === "here" && !p.facts.left_on && open(p).some((s) => s.part !== "leaving") ? "new" : p.stage);
function card(p) {
  const s = first(p);
  return `<li data-k="${esc(p.person_id)}"><a href="${link("person", p.person_id)}">${esc(p.name)}</a><span>${esc(job(p))}</span><small>${esc(where(p, today()))}</small>${p.wrong.length ? `<small class="late">Something is wrong</small>` : s && s.due_on <= addDays(today(), 7) ? `<small>${says(s.due_on)}: ${esc(s.title)}</small>` : ""}</li>`;
}
function peoplePage() {
  const d = S.data;
  if (!d?.people) return error() || wait;
  const by = (k) => d.people.filter((p) => stage(p) === k), here = by("here"), gone = d.people.filter((p) => ["left", "ended"].includes(p.stage) && !p.erased_at), old = gone.filter((p) => may(p, today()));
  const hits = S.find ? d.people.filter((p) => !p.erased_at && has(p, S.find)) : null;
  const rows = (l) => `<ul class="rows">${l.map((p) => `<li data-k="${esc(p.person_id)}"><a href="${link("person", p.person_id)}">${esc(p.name)}</a><span>${esc(job(p))}</span><span class="mute">${esc(where(p, today()))}</span></li>`).join("")}</ul>`;
  return `<div class="title"><h1>${plural(STAGES.reduce((n, [k]) => n + by(k).length, 0), "person", "people")} on the way</h1><div class="buttons"><a class="main" href="${link("person", "new")}">Somebody new</a></div></div>${error()}${trouble(d)}
    <label class="field find">Find somebody by name, staff ID or phone<input type="search" name="find" data-do="find" value=""></label>
    ${hits ? `<section><h2>${plural(hits.length, "person", "people")} found</h2>${rows(hits)}</section>` : `<div class="board">${STAGES.map(([k, n]) => `<section data-k="${k}"><h2>${n} <span>${by(k).length}</span></h2><ul>${by(k).map(card).join("")}</ul></section>`).join("")}</div>
    <section><h2>${plural(here.length, "person", "people")} who found their feet</h2>${here.length ? rows(here) : "<p>Nobody yet.</p>"}</section>
    ${old.length ? `<section><h2>Papers that may go</h2><p>${plural(old.length, "person", "people")} ${old.length === 1 ? "has" : "have"} been gone long enough. What is not kept cannot be lost.</p>${rows(old)}</section>` : ""}
    ${gone.length ? `<section><details><summary>${plural(gone.length, "person", "people")} who left, or never began</summary>${rows(gone)}</details></section>` : ""}`}`;
}

// ---------- one person ----------

const MOVES = {
  talked: ["We talked", (f) => date("talked_on", "On", today(), "required")],
  offer: ["We made an offer", (f, m) => date("offered_on", "On", today(), "required") + input("offer", "Pay, hours and place", 'maxlength="1000"', m.offer)],
  start: ["They begin", (f, m) => date("start_on", "First day of work for pay", f.start_on, "required") + input("trainer", "Who trains them", 'maxlength="100"', m.trainer) + tick("short", "Hired for less than three business days", f.short)],
  no: ["It is a no", (f) => date("ended_on", "Decided on", today(), "required") + input("reason", "Why, in words about the job", 'maxlength="1000"')],
  declined: ["They said no", (f) => date("ended_on", "On", today(), "required") + input("reason", "Why", 'maxlength="1000"')],
  left: ["They leave", (f, m) => date("left_on", "Last day of work", f.left_on, "required") + date("next_payday", "The next regular payday after it", f.next_payday) + input("reason", "Why", 'maxlength="1000"', m.reason) + tick("withholding", "Child support is taken from their pay", f.withholding) + tick("health_plan", "They are in the health plan", f.health_plan)],
};

function personPage() {
  const d = S.data;
  if (S.arg === "new") return d?.jobs ? newPage(d) : error() || wait;
  const p = d?.person;
  if (!p) return error() || wait;
  const f = p.facts, m = p.form, go = p.erased_at ? [] : next(p), opening = d.openings.find((o) => o.opening_id === p.opening_id);
  const row = (name, v) => (v ? `<div><dt>${name}</dt><dd>${esc(v)}</dd></div>` : ""), early = ["applied", "talking"].includes(p.stage);
  if (p.erased_at) return `<a class="back" href="${link("people")}">People</a><h1>This page was erased</h1><p>On ${day(p.erased_at.slice(0, 10))}. What stays are the job and the days, for the numbers.</p>`;
  const parts = d.parts.map(({ key, name }) => [name, p.steps.filter((s) => s.part === key)]).filter(([, l]) => l.length);
  return `<a class="back noprint" href="${link("people")}">People</a>${error()}<h1>${esc(p.name)}</h1><p>${esc(job(p))}${opening ? `, for \u201c${esc(opening.title)}\u201d` : ""}. ${esc(where(p, today()))}.</p>
    <ol class="road" aria-label="The way so far">${road(p, today(), d.alone).map((s) => `<li class="${s.past ? "past" : ""}"><strong>${esc(s.name)}</strong><span>${s.day ? day(s.day) : "Not yet"}</span></li>`).join("")}</ol>${wrong(p)}
    ${go.length ? `<div class="buttons noprint" role="group" aria-label="What happened next">${go.map((k, i) => toggle(`go-${k}`, k === "start" && f.start_on ? "Change the first day" : k === "left" && f.left_on ? "Change the last day" : MOVES[k][0], i ? "plain" : "main")).join("")}</div>${go.map((k) => (S.open === `go-${k}` ? `<form class="sheet noprint" data-do="move" data-way="${k}" data-k="f-${k}">${k === "left" ? radios("left_how", "How?", [["quit", "They leave by themselves"], ["let_go", "They are let go"]], f.left_how) : ""}<div class="fields">${MOVES[k][1](f, m)}</div>${k === "offer" || k === "start" ? `<p class="mute">Questions about health and a medical check may only come after an offer (42 U.S.C. 12112(d)).</p>` : ""}${k === "no" ? `<p class="mute">Was it because of a background report? Then they get it first, with their rights and some days to answer. Write that down under \u201cChange what is known\u201d.</p>` : ""}<div class="buttons">${doing("Keep it")}${cancel}</div></form>` : "")).join("")}` : ""}
    ${parts.map(([name, l]) => { const todo = l.filter((s) => !s.done_on), did = l.filter((s) => s.done_on); return `<section><h2>${esc(name)}${todo.length ? "" : ": all done"}</h2>${todo.length ? `<ul class="steps">${todo.map((s) => step(p, s)).join("")}</ul>` : ""}${did.length ? `<details class="did"><summary>${plural(did.length, "thing")} done</summary><ul class="steps">${did.map((s) => step(p, s)).join("")}</ul></details>` : ""}</section>`; }).join("")}
    ${f.worked_before ? `<p class="mute">They worked here before this program did, so nothing is asked about how they began. Is their form I-9 in the older papers?</p>` : ""}${early ? `<p class="mute">What has to be looked up and signed appears here after an offer.</p>` : ""}
    <section><h2>What is known</h2><dl>${row("Phone", m.phone)}${row("Email", m.email)}${row("Heard of us from", m.source)}${row("Offer", m.offer)}${row("Trainer", m.trainer)}${row("Staff ID in dispatch", m.staff_id)}${row("First notice about a background report", day(f.bad_on))}${row(f.left_on ? "Why they left" : "Why it ended", m.reason)}${p.keep_until ? row("Keep the papers until", `${dayName(p.keep_until)}. ${p.keep_why}`) : ""}</dl><div class="buttons noprint">${toggle("known", "Change what is known")}</div>${S.open === "known" ? knownForm(d, p) : ""}</section>
    <section><h2>Notes</h2><p class="mute noprint">Write about the work, and nothing about age, family, faith, health or where somebody comes from. They may ask to see it, and so may a court.</p>${d.notes.length ? `<ul class="notes">${d.notes.map((n) => `<li><p class="long">${esc(n.words)}</p><small>${esc(n.by)}, ${esc(full(n.at))}</small></li>`).join("")}</ul>` : ""}<div class="buttons noprint">${toggle("note", "Write a note")}</div>${S.open === "note" ? `<form class="sheet" data-do="note" data-k="f-note">${area("words", "Note", 4, "", 'required maxlength="5000"')}<div class="buttons">${doing("Keep the note")}${cancel}</div></form>` : ""}</section>
    <section class="noprint"><h2>Papers</h2>${d.files.length ? `<ul class="rows">${d.files.map((x) => `<li><a href="/api${at(`/files/${id(x.file_id)}`)}" download>${esc(x.name)}</a></li>`).join("")}</ul>` : ""}<div class="buttons">${toggle("scan", "Add a scan")}</div>${S.open === "scan" ? `<form class="sheet" data-do="scan" data-k="f-scan"><label class="field">A photo or a PDF, up to 10 MB<input type="file" name="scan" accept="application/pdf,image/png,image/jpeg,image/webp" required></label><p class="mute">Keep forms I-9 and everything about health apart from the other papers. Here is not the place for a medical result (29 CFR 1630.14(b)(1)).</p><div class="buttons">${doing("Keep it")}${cancel}</div></form>` : ""}</section>
    ${d.before.length ? `<section class="noprint"><details><summary>Changed ${plural(d.before.length, "time")}</summary><ul class="notes">${d.before.map((b, i) => `<li>${esc(full(b.changed_at))}, ${esc(b.changed_by)}<small>${esc(changes(b, i ? d.before[i - 1] : p))}</small></li>`).join("")}</ul></details></section>` : ""}
    ${may(p, today()) ? `<section class="noprint"><h2>These papers may go</h2><p>${esc(p.keep_why)} Is there a lawsuit, a claim or an inspection about them? Then keep them.</p><div class="buttons">${toggle("erase", "Erase this page")}</div>${S.open === "erase" ? `<form class="sheet" data-do="erase" data-k="f-erase"><p>The name, the notes, the scans and everything typed about ${esc(p.name)} are gone for good. Backups still have them until they are written over.</p><div class="buttons">${doing("Erase it for good")}${cancel}</div></form>` : ""}</section>` : ""}`;
}

const WORDS = { worked_before: "worked here before this program", applied_on: "applied", talked_on: "talked", offered_on: "offer", start_on: "first day", short: "short job", bad_on: "first notice", end: "end", ended_on: "ended", left_on: "last day", left_how: "how they left", next_payday: "next payday", withholding: "child support", health_plan: "health plan", staff_id: "staff ID", source: "heard of us from" };
function changes(a, b) {
  const out = a.name === b.name ? [] : [`Name: from ${a.name} to ${b.name}.`], say = (v) => (v === "" ? "nothing" : typeof v === "boolean" ? (v ? "yes" : "no") : /^\d{4}-\d\d-\d\d$/.test(v) ? day(v) : named([{ key: "quit", name: "by themselves" }, { key: "let_go", name: "let go" }, { key: "not_hired", name: "not hired" }, { key: "declined", name: "they said no" }, ...S.data.jobs], v));
  for (const part of ["facts", "form"]) for (const k of Object.keys(b[part])) if (a[part][k] !== b[part][k]) out.push(`${cap(WORDS[k] || k)}: from ${say(a[part][k])} to ${say(b[part][k])}.`);
  return out.join(" ") || "Saved without a change.";
}

const contact = (m) => input("phone", "Phone", 'type="tel" maxlength="60"', m.phone) + input("email", "Email", 'type="email" maxlength="200"', m.email) + input("source", "How they heard of us", 'maxlength="200"', m.source);
const openings = (d, now) => { const l = d.openings.filter((o) => !o.closed_on || o.opening_id === now); return l.length ? choose("opening_id", "For which opening", l.map((o) => [o.opening_id, o.title]), now, "None") : ""; };
function knownForm(d, p) {
  const f = p.facts, m = p.form;
  return `<form class="sheet" data-do="known" data-k="f-known"><div class="fields">${input("name", "Name", 'required maxlength="100"', p.name)}<label>Job<select name="job">${d.jobs.map((x) => option(x.key, x.name, f.job)).join("")}</select></label>${openings(d, p.opening_id)}${contact(m)}${input("trainer", "Trainer", 'maxlength="100"', m.trainer)}${input("staff_id", "Staff ID in dispatch", 'maxlength="60"', m.staff_id)}${input("offer", "Offer: pay, hours, place", 'maxlength="1000"', m.offer)}</div>
    <h3>Days</h3><div class="fields">${date("applied_on", "Applied", f.applied_on, "required")}${date("talked_on", "Talked", f.talked_on)}${date("offered_on", "Offer", f.offered_on)}${date("start_on", "First day", f.start_on)}${f.start_on ? "" : date("ended_on", "Ended", f.ended_on)}</div>
    <h3>If a background report speaks against them</h3><p class="mute">Before you decide, send them the report and the page \u201cA Summary of Your Rights\u201d (15 U.S.C. 1681b(b)(3)). Write down the day.</p><div class="fields">${date("bad_on", "That first notice went out on", f.bad_on)}</div><div class="buttons">${doing("Save")}${cancel}</div></form>`;
}
function newPage(d) {
  return `<h1>Somebody new</h1>${error()}<form data-do="add" data-k="f-new"><div class="fields">${input("name", "Name", 'required maxlength="100"')}${choose("job", "Job", d.jobs.map((x) => [x.key, x.name]), "")}${openings(d, "")}${date("applied_on", "Applied on", today(), "required")}${contact({})}</div>
    <details><summary>They worked here before this program did</summary><p class="mute">Then nothing is asked about how they began. Their last day is looked after like everybody\u2019s.</p><div class="fields">${date("start_on", "First day of work here")}${input("staff_id", "Staff ID in dispatch", 'maxlength="60"')}</div></details><div class="buttons">${doing("Add them")}</div></form><p class="mute">Do not type a Social Security number or a birth date here. Nothing on these pages needs them.</p>`;
}

// ---------- openings ----------

function openingsPage() {
  const d = S.data;
  if (!d?.people) return error() || wait;
  const form = (o) => `<form class="sheet" data-do="opening" data-id="${esc(o.opening_id || "")}" data-k="f-op-${esc(o.opening_id || "new")}"><div class="fields">${input("title", "Title", 'required maxlength="100"', o.title)}<label>Job<select name="job">${d.jobs.map((x) => option(x.key, x.name, o.job || "emt")).join("")}</select></label>${input("wanted", "How many people", 'inputmode="numeric" required', o.wanted || 1)}${date("since", "Open since", o.since || today(), "required")}${o.opening_id ? date("closed_on", "Closed on", o.closed_on || "") : ""}</div>${area("words", "What the work is, and what it takes", 4, o.words, 'maxlength="2000"')}<div class="buttons">${doing("Save")}${cancel}</div></form>`;
  const one = (o) => { const l = d.people.filter((p) => p.opening_id === o.opening_id), n = l.filter((p) => ["here", "starting"].includes(p.stage)).length, way = l.filter((p) => ["applied", "talking", "offered"].includes(p.stage)).length; return `<li data-k="${esc(o.opening_id)}"><div><h2>${esc(o.title)}</h2><p class="mute">${esc(named(d.jobs, o.job))}. ${o.closed_on ? `Closed on ${day(o.closed_on)}.` : `Open since ${day(o.since)}, ${plural(gap(o.since, today()), "day")}.`}</p>${o.words ? `<p class="long">${esc(o.words)}</p>` : ""}<p>${l.length ? list(l.map((p) => `<a href="${link("person", p.person_id)}">${esc(p.name)}</a>`)) : "Nobody has applied."}</p></div><div class="count"><b>${n} of ${o.wanted}</b><span>found</span>${way ? `<span>${way} on the way</span>` : ""}<button class="plain" data-do="open" data-v="op-${esc(o.opening_id)}" aria-label="Change: ${esc(o.title)}">Change</button></div>${S.open === `op-${o.opening_id}` ? form(o) : ""}</li>`; };
  const now = d.openings.filter((o) => !o.closed_on), past = d.openings.filter((o) => o.closed_on);
  return `<div class="title"><h1>${now.length ? plural(now.length, "opening") : "Nobody is looked for"}</h1><div class="buttons">${toggle("op-new", "New opening", "main")}</div></div>${error()}${S.open === "op-new" ? form({}) : ""}<ul class="openings">${now.map(one).join("")}</ul>${past.length ? `<details><summary>${plural(past.length, "closed one")}</summary><ul class="openings">${past.map(one).join("")}</ul></details>` : ""}`;
}

// ---------- numbers ----------

function numbersPage() {
  const d = S.data;
  if (!d?.jobs || !d.from) return error() || wait;
  const sum = (k) => d.jobs.reduce((n, j) => n + j[k], 0), most = Math.max(1, ...d.jobs.map((j) => j.applied));
  const bar = (n, k) => `<span class="bar ${k}" aria-hidden="true"><i data-wide="${Math.round((n / most) * 100)}"></i></span>`;
  return `<h1>${d.middle_days_to_begin === null ? "How hiring goes" : `It takes ${plural(d.middle_days_to_begin, "day")} from an application to the first day`}</h1><p>${d.middle_days_to_begin === null ? "" : "Half of the people who began were faster. "}${d.a_year_ago ? `Of ${d.a_year_ago} who began a year ago or earlier, ${d.stayed_a_year} stayed a year.` : ""} ${d.middle_days_stayed === null ? "" : `Half of those who left were here for ${plural(d.middle_days_stayed, "day")} or less.`}</p>${error()}
    <form data-do="span" data-k="f-span"><div class="fields">${date("from", "From", d.from, "required")}${date("to", "To", d.to, "required")}<div>${doing("Show")}</div></div></form>
    ${d.jobs.length ? `<section><h2>${plural(sum("applied"), "application")}, ${plural(sum("offered"), "offer")}, ${plural(sum("began"), "first day")}</h2><table class="funnel"><thead><tr><th>Job</th><th>Applied</th><th>Got an offer</th><th>Began in this time</th><th>Said no</th><th>Left in this time</th></tr></thead><tbody>${d.jobs.map((j) => `<tr><th scope="row">${esc(j.name)}</th>${[["applied", "a"], ["offered", "b"], ["began", "c"]].map(([k, c]) => `<td data-name="${{ applied: "Applied", offered: "Got an offer", began: "Began" }[k]}"><b>${j[k]}</b>${bar(j[k], c)}</td>`).join("")}<td data-name="Said no">${j.declined}</td><td data-name="Left">${j.left}</td></tr>`).join("")}</tbody></table></section>` : "<p>Nobody applied, began or left in this time.</p>"}`;
}

// ---------- setup ----------

function setupPage() {
  const d = S.data;
  if (!d?.setup) return error() || wait;
  const s = d.setup.settings;
  return `<h1>Setup</h1>${error()}<form data-do="setup" data-k="f-setup-${d.setup.version}"><h2>Your own goals</h2><p>No law names these days, so the agency sets them. Days that a law gives cannot be changed.</p><div class="fields">${input("answer", "Days to answer an application", 'inputmode="numeric" required', s.answer_days)}${input("alone", "Days until somebody works alone", 'inputmode="numeric" required', s.alone_days)}${input("talk", "Days until the first talk", 'inputmode="numeric" required', s.talk_days)}</div>
    <h2>The agency</h2><div class="down">${tick("background", "A company looks into people\u2019s past before they begin", s.background)}${tick("driving", "Driving records are looked up", s.driving)}${tick("twenty", "20 people or more work here, so people who leave may stay in the health plan", s.twenty)}${tick("public", "It belongs to a city, a county or a district. The Texas payday law leaves it out then, and papers are kept for two years", s.public)}</div>
    <h2>Steps of your own</h2><p>Uniform, badge, a day riding along: whatever everybody should get.</p>${S.own.map((o, i) => `<div class="fields own" data-k="own${o.k}">${input(`title-${i}`, "What", 'required maxlength="200"', o.title)}<label>When<select name="part-${i}">${[["before", "Days after the application"], ["first", "Days after the first day"], ["leaving", "Days after the last day"]].map(([k, n]) => option(k, n, o.part)).join("")}</select></label>${input(`days-${i}`, "Days", 'inputmode="numeric" required', o.days)}${tick(`stops-${i}`, "Before they go out", o.stops)}${tick(`field-${i}`, "Only crews", o.field)}<button type="button" class="link" data-do="lessown" data-v="${i}" aria-label="Take step ${i + 1} away">Remove</button></div>`).join("")}<button type="button" class="plain" data-do="moreown">Add a step</button>
    <div class="buttons">${doing("Save")}</div></form><p class="mute">${d.setup.dispatch ? "Dispatch is asked every minute who works there and who is on which shift. Nothing is changed in it." : "With dispatch running, shifts before the first day or after the last one are found."}</p>`;
}

// ---------- the record ----------

const DID = { settings: "Changed the setup", person: "Added", changed: "Changed", step: "Marked a step", step_undone: "Took a mark back", note: "Wrote a note", file: "Added a scan", opening: "Changed an opening", erased: "Erased a page" };
function recordPage() {
  const l = S.log;
  if (!l) return error() || wait;
  return `<h1>Record of use</h1><p>Who changed what. It cannot be changed or deleted.</p>${error()}<table class="stack"><thead><tr><th>What</th><th>Time</th><th>Who</th></tr></thead><tbody>${l.map((e) => `<tr data-k="${e.seq}"><th scope="row" class="long">${esc(DID[e.what] || e.what)}${e.person ? `: <a href="${link("person", e.person_id)}">${esc(e.person)}</a>` : ""}${e.detail && e.what !== "opening" ? `<small>${esc(e.detail)}</small>` : ""}</th><td>${esc(full(e.at))}</td><td>${esc(e.who)}</td></tr>`).join("")}</tbody></table>${l.length && l.length % 200 === 0 ? `<button class="plain" data-do="morelog">Show older</button>` : ""}`;
}

// ---------- drawing and loading ----------

const PAGES = { now: nowPage, people: peoplePage, person: personPage, openings: openingsPage, numbers: numbersPage, setup: setupPage, record: recordPage };
const TITLE = { now: "This week", people: "People", person: "A person", openings: "Openings", numbers: "Numbers", setup: "Setup", record: "Record of use" };

function draw() {
  const app = $("#app");
  if (!S.me) return morph(app, error() || `<p class="wait">Opening…</p>`);
  if (!here()) return morph(app, `<main id="main"><h1>Hiring</h1>${error()}${S.me.gated ? `<p>These pages are for those who manage people. Ask your manager.</p>` : `<p>Give the agency that this is for. With dispatch running, agencies come from there.</p><form class="sheet" data-do="agencynew" data-k="f-agency"><div class="fields">${input("agency_id", "Agency ID", 'required maxlength="60"')}${input("name", "Name", 'required maxlength="100"')}${input("timezone", "Time zone", 'required maxlength="60"', "America/Chicago")}</div><div class="buttons">${doing("Start")}</div></form>`}</main>`);
  morph(app, frame(PAGES[S.page]?.() || ""));
  // The page's own rules allow no style written in the text, so lengths are set here.
  for (const e of document.querySelectorAll("[data-wide]")) e.style.width = `${e.dataset.wide}%`;
  const tab = $("header nav [aria-current]"), nav = tab?.parentElement;
  if (nav && S.shown !== S.page) { nav.scrollLeft = tab.offsetLeft - nav.offsetLeft - (nav.clientWidth - tab.offsetWidth) / 2; S.shown = S.page; }
}

const LOAD = {
  now: () => get("/people"),
  people: () => get("/people"),
  person: async () => { const all = await get("/people"); if (S.arg === "new") return all; const one = await get(`/people/${id(S.arg)}`), s = await get("/settings"); return { ...one, jobs: all.jobs, parts: all.parts, alone: s.settings.alone_days }; },
  openings: () => get("/people"),
  numbers: () => { const [a, z] = S.arg ? S.arg.split("_") : [addDays(today(), -729), today()]; return get(`/numbers?from=${id(a)}&to=${id(z || "")}`); },
  setup: async () => { const s = await get("/settings"); if (S.data?.setup?.version !== s.version) S.own = (s.settings.own || []).map((o) => ({ ...o, k: ++nth })); return { setup: s }; },
  record: async () => { S.log = (await get("/events")).events; return {}; },
};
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
  if (a !== known.agency_id || !PAGES[page] || (page === "person" && !arg)) { location.replace(link("now")); return; }
  const begun = !S.page, moved = S.page !== page || S.arg !== (arg || "") || other;
  Object.assign(S, { page, arg: arg || "", error: "" });
  if (moved) Object.assign(S, { data: null, open: "", own: [], find: "" });
  draw();
  if (moved && !begun) { scrollTo(0, 0); $("#main")?.focus({ preventScroll: true }); }
  document.title = `${TITLE[page]}, hiring`;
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
const save = async (x) => { const p = S.data.person; await put(`/people/${id(p.person_id)}`, { version: p.version, name: x.name ?? p.name, opening_id: x.opening_id ?? p.opening_id, facts: { ...p.facts, ...x.facts }, form: { ...p.form, ...x.form } }); await done(); };
const readOwn = (f) => S.own.map((o, i) => ({ ...o, title: val(f, `title-${i}`), part: val(f, `part-${i}`), days: val(f, `days-${i}`), stops: on(f, `stops-${i}`), field: on(f, `field-${i}`) }));
const take = (f, keys) => Object.fromEntries(keys.filter((k) => f.elements[k]).map((k) => [k, f.elements[k].type === "checkbox" ? on(f, k) : val(f, k)]));

const clicks = {
  open: (b) => { S.open = S.open === b.dataset.v ? "" : b.dataset.v; S.error = ""; draw(); const f = $("form.sheet"); if (f && S.open) { f.scrollIntoView({ block: "nearest" }); f.querySelector("input, select, textarea, button")?.focus({ preventScroll: true }); } },
  close: () => { S.open = ""; S.error = ""; draw(); },
  undo: (b) => act(async () => { await post(`/people/${id(b.dataset.id)}/steps/${id(b.dataset.v)}/undo`, {}); await load(); }, "Taken back"),
  moreown: (b) => { S.own = [...readOwn(b.closest("form")), { title: "", part: "first", days: 0, stops: false, field: false, k: ++nth }]; draw(); },
  lessown: (b) => { S.own = readOwn(b.closest("form")).filter((_, i) => i !== +b.dataset.v); draw(); },
  morelog: () => act(async () => { S.log = [...S.log, ...(await get(`/events?before=${S.log.at(-1).seq}`)).events]; }),
};

const forms = {
  agencynew: (f) => act(async () => { await api("POST", "/agencies", { agency_id: val(f, "agency_id"), name: val(f, "name"), timezone: val(f, "timezone") }); await boot(); }),
  add: (f) => act(async () => {
    if (!val(f, "job")) throw new Error("Choose the job.");
    const start = val(f, "start_on"), facts = { ...take(f, ["job", "applied_on", "start_on"]), worked_before: !!start };
    if (start && start < facts.applied_on) facts.applied_on = start; // for somebody who is here already nobody remembers the day
    const r = await post("/people", { name: val(f, "name"), opening_id: val(f, "opening_id"), facts, form: take(f, ["phone", "email", "source", "staff_id"]) });
    location.hash = link("person", r.person_id);
  }, "Added"),
  move: (f) => act(async () => {
    const k = f.dataset.way, x = { facts: take(f, ["talked_on", "offered_on", "start_on", "short", "ended_on", "left_on", "left_how", "next_payday", "withholding", "health_plan"]), form: take(f, ["offer", "trainer", "reason"]) };
    if (k === "no" || k === "declined") x.facts.end = k === "no" ? "not_hired" : "declined";
    if (k === "no" || k === "declined") x.facts.start_on = "";
    await save(x);
  }, "Kept"),
  known: (f) => act(async () => { await save({ name: val(f, "name"), opening_id: f.elements.opening_id ? val(f, "opening_id") : undefined, facts: take(f, ["job", "applied_on", "talked_on", "offered_on", "start_on", "ended_on", "bad_on"]), form: take(f, ["phone", "email", "source", "trainer", "staff_id", "offer"]) }); }, "Saved"),
  step: (f) => act(async () => { await post(`/people/${id(f.dataset.id)}/steps/${id(f.dataset.step)}`, { done_on: val(f, "on"), needed: val(f, "way") === "done", note: val(f, "note") }); await done(); }, "Kept"),
  note: (f) => act(async () => { await post(`/people/${id(S.arg)}/notes`, { words: val(f, "words") }); await done(); }, "The note is kept"),
  scan: (f) => act(async () => { const x = f.elements.scan.files[0]; if (x.size > 10 * 2 ** 20) throw new Error("This file is larger than 10 MB."); await post(`/people/${id(S.arg)}/files?name=${id(x.name)}`, x); await done(); }, "The scan is kept"),
  erase: () => act(async () => { await post(`/people/${id(S.arg)}/erase`, {}); await done(); }, "Erased"),
  opening: (f) => act(async () => { await post("/openings", { opening_id: f.dataset.id, title: val(f, "title"), job: val(f, "job"), wanted: whole(val(f, "wanted")), since: val(f, "since"), closed_on: val(f, "closed_on") || null, words: val(f, "words") }); await done(); }, "Saved"),
  setup: (f) => act(async () => { await put("/settings", { version: S.data.setup.version, settings: { answer_days: whole(val(f, "answer")), alone_days: whole(val(f, "alone")), talk_days: whole(val(f, "talk")), ...take(f, ["background", "driving", "twenty", "public"]), own: readOwn(f).map(({ k, ...o }) => ({ ...o, days: whole(o.days) })) } }); await done(); }, "The setup is saved"),
  span: (f) => { location.hash = link("numbers", `${val(f, "from")}_${val(f, "to")}`); },
};

document.addEventListener("click", (e) => { const b = e.target.closest("button[data-do]"); if (b && clicks[b.dataset.do]) { e.preventDefault(); clicks[b.dataset.do](b); } });
document.addEventListener("submit", (e) => { const f = e.target; e.preventDefault(); if (forms[f.dataset.do]) forms[f.dataset.do](f); });
document.addEventListener("input", (e) => { if (e.target.dataset.do === "find") { S.find = e.target.value.trim(); draw(); } });
document.addEventListener("change", (e) => { if (e.target.dataset.do === "agency") location.hash = `#/${id(e.target.value)}`; });
addEventListener("hashchange", route);
boot();
