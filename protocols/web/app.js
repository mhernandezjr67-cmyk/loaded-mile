import { $, esc, morph, toast } from "./ui.js";
import { above, addDays, cap, compare, dayName, find, KINDS, levelName, LEVELS, list, medical, parse, plural, toRead, waiting } from "./model.js";

const S = { me: null, agency: "", page: "", arg: "", more: "", data: null, error: "", busy: false, open: "", find: "", day: "", as: "", people: null, qs: [], draft: "", log: null, found: null, wrong: false, todo: 0 };
window.S = S; // for the screen tests

// ---------- talking to the program ----------

async function api(method, path, body) {
  let res;
  const file = body instanceof Blob, headers = body === undefined ? {} : { "Content-Type": file ? "application/octet-stream" : "application/json" };
  if (S.as) headers["X-User-Id"] = S.as; // only without the shared sign-in, to try it as somebody
  try {
    res = await fetch("/api" + path, { method, headers, body: body === undefined ? undefined : file ? body : JSON.stringify(body) });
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

const day = (d, how) => (d ? dayName(d, today(), how) : "");
const full = (t) => new Date(t).toLocaleString("en-US", { timeZone: here().zone, month: "short", day: "numeric", year: "numeric", hour: "numeric", minute: "2-digit" });
const error = () => (S.error ? `<div class="alert" role="alert"><p>${esc(S.error)}</p></div>` : "");
const wait = `<p class="wait">Reading…</p>`;
const input = (name, label, extra = "", value) => `<label>${label}<input name="${name}"${value === undefined ? "" : ` value="${esc(value)}"`} ${extra}></label>`;
const option = (v, text, now) => `<option value="${esc(v)}"${v === now ? " selected" : ""}>${esc(text)}</option>`;
const tick = (name, label, on, more = "") => `<label class="tick"><input type="checkbox" name="${name}"${on ? " checked" : ""} ${more}> ${label}</label>`;
const doing = (text) => `<button class="main"${S.busy ? " disabled" : ""}>${text}</button>`;
const toggle = (name, text, kind = "plain") => `<button type="button" class="${kind}" data-do="open" data-v="${esc(name)}" aria-expanded="${S.open === name}">${text}</button>`;
const cancel = `<button type="button" class="link" data-do="close">Cancel</button>`;
const writes = () => here().may_write;
const forWhom = (l) => (l.length ? `For ${list(l.map((x) => ({ driver: "drivers", paramedic: "paramedics", office: "the office", aemt: "advanced EMTs", eca: "ECAs", emt: "EMTs" })[x]))}` : "For everybody");
const strong = (words) => esc(words).replace(/\*\*(.+?)\*\*/g, "<strong>$1</strong>");
const mine = () => S.data?.level || "";

// text draws a page of the book. A step for a higher level than the reader's is paler.
function text(words, level = "") {
  const lv = (i) => (i.level ? `<span class="lv">${i.level === "paramedic" ? "Paramedic" : i.level.toUpperCase()}</span>` : ""), up = (i) => (above(i.level, level) ? ' class="up"' : "");
  return `<div class="text">${parse(words).map((b) => ({
    head: () => `<h${b.deep}>${strong(b.words)}</h${b.deep}>`,
    warn: () => `<div class="warn">${b.items.map((i) => `<p>${strong(i.words)}</p>`).join("")}</div>`,
    list: () => `<ul>${b.items.map((i) => `<li${up(i)}>${lv(i)}${strong(i.words)}</li>`).join("")}</ul>`,
    steps: () => `<ol>${b.items.map((i) => `<li${up(i)}>${lv(i)}${strong(i.words)}</li>`).join("")}</ol>`,
    table: () => `<div class="roll" tabindex="0" role="region" aria-label="Table"><table><thead><tr>${b.items[0].map((c) => `<th>${strong(c)}</th>`).join("")}</tr></thead><tbody>${b.items.slice(1).map((r) => `<tr>${r.map((c) => `<td>${strong(c)}</td>`).join("")}</tr>`).join("")}</tbody></table></div>`,
    text: () => b.items.map((i) => `<p${up(i)}>${lv(i)}${strong(i.words)}</p>`).join(""),
  })[b.kind]()).join("")}</div>`;
}
function diff(a, b) {
  const rows = compare(a, b), near = rows.map((r, i) => rows.slice(Math.max(0, i - 2), i + 3).some((x) => x[0] !== "same"));
  let out = "", hid = 0;
  const hidden = () => { const h = hid ? `<div class="skipped">${plural(hid, "line")} the same</div>` : ""; hid = 0; return h; };
  rows.forEach(([k, line], i) => { if (!near[i]) { hid++; return; } out += hidden() + `<div class="${k}">${k === "same" ? "" : `<span class="skip">${k === "new" ? "New: " : "Gone: "}</span>`}${esc(line)}</div>`; });
  return `<div class="diff">${rows.some((r) => r[0] !== "same") ? out + hidden() : "<div>Not one word is different.</div>"}</div>`;
}
const pdf = (v) => (v.file ? `<p><a href="/api${at(`/files/${id(v.version_id)}`)}" download>${esc(v.file)}</a></p>` : "");
const signature = (v) => `Version ${v.number}, counts from ${day(v.from_date, { year: "numeric" })}. Signed by ${esc(v.signed_name)}${v.signed_title ? `, ${esc(v.signed_title.toLowerCase())}` : ""}, on ${esc(full(v.signed_at))}.`;

// ---------- frame ----------

function frame(main) {
  const item = (p, t, n) => `<a href="${link(p)}"${p === S.page || (p === "desk" && S.page === "edit") ? ' aria-current="page"' : ""}><span>${t}</span>${n ? `<b>${n}</b>` : ""}</a>`, a = here();
  return `<header><div class="head"><a class="brand" href="${link("book")}">Protocols</a><nav aria-label="Pages">${item("book", "The book")}${writes() ? item("desk", "To do", S.todo) + item("readers", "Who has read it") + item("subjects", "The state\u2019s list") : ""}${may() ? item("setup", "Setup") + item("record", "Record of use") : ""}</nav>
    <div class="who">${!S.me.gated && S.people?.length ? `<select data-do="as" aria-label="Try it as">${option("", "This computer", S.as)}${S.people.map((p) => option(p.staff_id, `As ${p.name}`, S.as)).join("")}</select>` : ""}${S.me.agencies.length > 1 ? `<select data-do="agency" aria-label="Agency">${S.me.agencies.map((x) => option(x.agency_id, x.name || x.agency_id, S.agency)).join("")}</select>` : `<span>${esc(a.name || S.agency)}</span>`}</div></div></header>
    <main id="main" tabindex="-1">${main}</main>`;
}

// ---------- the book ----------

function bookPage() {
  const d = S.data;
  if (!d?.documents) return error() || wait;
  const past = d.day !== today(), hits = find(d.documents, S.find), left = past ? [] : waiting(d.documents);
  if (!d.documents.length) return `<h1>${past ? `Nothing counted on ${day(d.day)}` : "The book is empty"}</h1>${error()}${past ? `<p><button class="link" data-do="now">Back to today</button></p>` : writes() ? `<p><a href="${link("desk")}">Paste the book you have, or write the first page</a>.</p>` : "<p>The medical director has signed nothing yet.</p>"}`;
  const entry = (x) => { const v = x.version || x.next, soon = !x.version ? `From ${day(x.next.from_date)}` : ""; return `<li data-k="${esc(x.doc_id)}"><a href="${link("book", x.doc_id)}"${x.doc_id === S.arg ? ' aria-current="page"' : ""}><span class="num">${esc(x.section)}</span><b>${esc(x.title)}</b>${left.includes(x) ? `<em>Read by ${day(x.read_by)}</em>` : soon ? `<em>${soon}</em>` : v.number > 1 && v.from_date > addDays(d.day, -30) ? `<em>Changed ${day(v.from_date)}</em>` : ""}</a></li>`; };
  const doc = d.documents.find((x) => x.doc_id === S.arg);
  return `<div class="open${S.arg ? " has-page" : ""}"><div class="index"><label class="field">Find<input type="search" name="find" data-do="find" value="${esc(S.find)}" autocomplete="off"></label>${past ? `<p class="new-box">As it was on ${day(d.day)}. <button class="link" data-do="now">Back to today</button></p>` : ""}
      <nav aria-label="Pages of the book"><ol>${hits.map(entry).join("")}</ol></nav>${hits.length ? "" : "<p>No page has all of these words.</p>"}
      <form data-do="day" data-k="f-day"><div class="fields">${input("on", "The book as it was on", 'type="date" required', d.day)}</div><div class="buttons"><button class="plain">Show</button><a class="link" href="${link("print")}">Print all of it</a></div></form></div>
    <div class="page">${S.arg ? (doc ? docHTML(doc, d) : `<h1>This page is not in the book${past ? ` on ${day(d.day)}` : ""}</h1><p><a href="${link("history", S.arg)}">What became of it</a></p>`) : front(d, left)}</div></div>`;
}
function front(d, left) {
  const v = d.documents.map((x) => x.version).filter(Boolean), last = d.documents.filter((x) => x.version && x.version.number > 1).sort((a, b) => b.version.from_date.localeCompare(a.version.from_date)).slice(0, 5);
  return `<h1>${left.length ? `${plural(left.length, "page")} for you to read` : `${plural(v.length, "page")} that count${d.day === today() ? " today" : ` on ${day(d.day)}`}`}</h1>${error()}
    ${left.length ? `<ul class="rows">${left.map((x) => `<li class="row"><div><a href="${link("book", x.doc_id)}">${esc(x.title)}</a>${toRead(x).change ? `<small>New: ${esc(toRead(x).change)}</small>` : ""}</div><span class="${x.read_by < today() ? "late" : ""}">${x.read_by < today() ? "Since" : "By"} ${day(x.read_by)}</span></li>`).join("")}</ul>` : d.staff_id ? `<p class="good">You have read all that is asked of you.</p>` : `<p>Choose a page, or find one by any word in it.</p>`}
    ${last.length ? `<section><h2>Changed last</h2><ul class="rows">${last.map((x) => `<li class="row"><div><a href="${link("book", x.doc_id)}">${esc(x.title)}</a><small>${esc(x.version.change)}</small></div><span>${day(x.version.from_date)}</span></li>`).join("")}</ul></section>` : ""}`;
}
function docHTML(x, d) {
  const v = x.version || x.next, next = x.version && x.next, read = toRead(x), ask = x.read_by && !x.read_at && d.day === today(), fresh = (w) => (w.number > 1 && w.change ? `<div class="new-box"><p><strong>New since version ${w.number - 1}:</strong> ${esc(w.change)}</p></div>` : "");
  return `<a class="back" href="${link("book")}">All pages</a><h1>${esc(x.title)}</h1><p class="meta">${x.section ? `Page ${esc(x.section)}. ` : ""}${esc(forWhom(x.levels))}. ${signature(v)}${x.last_day ? ` <span class="late">It ends on ${day(x.last_day)}: ${esc(x.why_ended)}</span>` : ""}</p>${error()}
    ${next ? `<div class="new-box"><p><strong>This changes on ${day(x.next.from_date)}.</strong> ${esc(x.next.change)}</p><p><button class="link" data-do="open" data-v="next" aria-expanded="${S.open === "next"}">See what will be different</button></p></div>${S.open === "next" ? diff(x.version.text, x.next.text) : ""}` : !x.version ? `<div class="new-box"><p>It does not count yet. It begins on ${day(x.next.from_date)}.</p></div>` : ask ? fresh(v) : ""}
    ${text(v.text, d.level)}${pdf(v)}
    ${ask ? readForm(x, read) : x.read_at ? `<p class="good noprint">You read ${read === v ? "this" : "the next version"} on ${esc(full(x.read_at))}.</p>` : ""}
    <div class="buttons"><button class="plain" data-do="print">Print this page</button><a class="link" href="${link("history", x.doc_id)}">Every version</a>${writes() ? `<a class="link" href="${link("edit", x.doc_id)}">Change it</a>` : ""}</div>`;
}
const readForm = (x, v) => `<form class="sheet" data-do="read" data-id="${esc(v.version_id)}" data-k="f-read-${esc(v.version_id)}"><h2>Have you read it?</h2>${v !== x.version ? `<p>This is about the version that begins on ${day(v.from_date)}.</p>` : ""}${v.questions.map((q, i) => `<fieldset><legend>${esc(q.ask)}</legend><div class="down">${q.options.map((o, k) => `<label class="tick"><input type="radio" name="q${i}" value="${k}" required> ${esc(o)}</label>`).join("")}</div></fieldset>`).join("")}<p class="mute">Your name and the time are kept with this version.</p><div class="buttons">${doing("I have read and understood it")}</div></form>`;

// ---------- one document over time ----------

function historyPage() {
  const d = S.data?.document;
  if (!d) return error() || wait;
  const signed = (d.versions || []).filter((v) => v.signed_at), v = signed.find((x) => x.version_id === S.more) || signed[0], i = signed.indexOf(v), before = signed[i + 1];
  return `<a href="${link("book", d.doc_id)}">Back to the page</a><h1>${esc(d.title)}: every version</h1>${error()}${d.last_day ? `<p>It counted until ${day(d.last_day)}. ${esc(d.why_ended)}</p>` : ""}${signed.length ? `<div class="open"><ul class="rows">${signed.map((x) => `<li><a href="${link("history", d.doc_id, x.version_id)}"${x === v ? ' aria-current="true"' : ""}>${x === v ? `<mark>Version ${x.number}</mark>` : `Version ${x.number}`}</a>${S.data.in_force === x.version_id ? " counts today" : ""}<small>From ${day(x.from_date, { year: "numeric" })}. ${esc(x.change)}</small></li>`).join("")}</ul>
    <div class="page"><p class="meta">${signature(v)}${v.reviewed_on ? ` Looked at again on ${day(v.reviewed_on)}.` : ""}</p>${before ? `<h2>What changed since version ${before.number}</h2>${diff(before.text, v.text)}` : ""}<h2>All of it</h2>${text(v.text)}${pdf(v)}<p class="meta wrap">Fingerprint of what was signed: ${esc(v.print)}</p></div></div>` : "<p>Nothing is signed yet.</p>"}`;
}

// ---------- to do ----------

function deskPage() {
  const d = S.data;
  if (!d?.drafts) return error() || wait;
  const r = d.readers.documents, late = r.filter((x) => x.late), n = d.drafts.length, canSign = (x) => (x.medical ? d.director : true);
  return `<div class="title"><h1>${n ? `${plural(n, "draft")} ${n === 1 ? "waits" : "wait"} for a signature` : "Nothing waits for a signature"}</h1><div class="buttons"><a class="main" href="${link("edit", "new")}">Write a page</a>${toggle("paste", "Paste a whole book")}</div></div>${error()}${d.trouble ? `<div class="alert"><p>${esc(cap(d.trouble))}. New people may be missing. It is tried again by itself.</p></div>` : ""}${S.open === "paste" ? paste() : ""}
    ${!d.settings.directors.length ? `<div class="alert"><p>Nobody can sign a treatment protocol yet. ${may() ? `<a href="${link("setup")}">Name the medical director</a>.` : "A manager has to name the medical director."}</p></div>` : ""}
    ${n ? `<ul class="rows">${d.drafts.map((x) => `<li class="row" data-k="${esc(x.doc_id)}"><div><a href="${link("edit", x.doc_id)}">${esc(`${x.section} ${x.title}`.trim())}</a><small>${esc((x.version.change || (x.version.number === 1 ? "New" : "Nobody said yet what is new")).replace(/\.$/, ""))}. By ${esc(x.version.by)}, ${esc(full(x.version.at))}</small></div><span>${canSign(x) ? "You can sign it" : "For the medical director"}</span></li>`).join("")}</ul>` : ""}
    ${late.length ? `<section><h2>Not read in time</h2><ul class="rows">${late.map((x) => `<li class="row"><div>${esc(x.title)}, version ${x.number}</div><a href="${link("readers")}"><span class="late">${plural(x.late, "person", "people")}</span></a></li>`).join("")}</ul></section>` : ""}
    ${d.reviews.length ? `<section><h2>Time to look at these again</h2><p>${d.settings.review_months ? `Every ${plural(d.settings.review_months, "month")}, as the setup says.` : ""}</p><ul class="rows">${d.reviews.map((x) => `<li class="row" data-k="r${esc(x.doc_id)}"><div><a href="${link("book", x.doc_id)}">${esc(`${x.section} ${x.title}`.trim())}</a><small>${x.version.review_by < today() ? "Since" : "By"} ${day(x.version.review_by)}</small></div>${canSign(x) ? `<span><button class="link" data-do="reviewed" data-id="${esc(x.version.version_id)}" aria-label="Still right: ${esc(x.title)}">It is still right</button></span>` : "<span>For the medical director</span>"}</li>`).join("")}</ul></section>` : ""}`;
}
const paste = () => `<form class="sheet" data-do="look" data-k="f-paste"><p>Every line that begins with # and a space starts a page. A number after it becomes the page number: <strong># 3.1 Chest pain</strong>. Below it, ## starts a heading, 1. a step, - a point, > a warning. <strong>EMT:</strong> or <strong>Paramedic:</strong> in front of a line says from which level on it holds.</p><label class="field">These are<select name="kind">${KINDS.map(([k, t]) => option(k, k === "protocol" ? "Treatment protocols" : k === "policy" ? "Policies" : t)).join("")}</select></label><label class="field">The book<textarea name="text" rows="10" required></textarea></label><div class="buttons">${doing("Look at it")}${cancel}</div>
    ${S.found ? `<h2>${plural(S.found.fresh, "new page")}</h2><p>${esc(S.found.rows.map((x) => `${x.section} ${x.title}`.trim() + (x.known ? " (is here already, and stays)" : x.letters ? "" : " (empty)")).join(", "))}</p>${S.found.fresh ? `<button type="button" class="main" data-do="take">Make ${plural(S.found.fresh, "draft")}</button>` : ""}` : ""}</form>`;

// ---------- writing ----------

function editPage() {
  const d = S.data, fresh = S.arg === "new", doc = d?.document;
  if (!d || (!fresh && !doc)) return error() || wait;
  const c = doc || { doc_id: "", kind: "protocol", section: "", title: "", subject: "", levels: [], versions: [] }, v = (c.versions || []).find((x) => !x.signed_at), last = (c.versions || []).find((x) => x.signed_at), words = S.draft || (v || last)?.text || "";
  const cover = `<form class="sheet" data-do="cover" data-id="${esc(c.doc_id)}" data-k="f-cover"><div class="fields"><label>Kind<select name="kind">${KINDS.map(([k, t]) => option(k, t, c.kind)).join("")}</select></label>${input("section", "Page number", 'maxlength="20" placeholder="3.1"', c.section)}${input("title", "Title", 'required maxlength="200"', c.title)}<label>What the state wants written down<select name="subject">${option("", "None of these", c.subject)}${(d.subjects || []).map((x) => option(x.key, x.name, c.subject)).join("")}</select></label></div><fieldset><legend>Who has to know it? Nobody ticked means everybody</legend><div class="ticks">${LEVELS.map(([k, t]) => tick("levels", esc(t), c.levels.includes(k), `value="${k}"`)).join("")}</div></fieldset><div class="buttons">${doing(fresh ? "Go on to the text" : "Save the cover")}${fresh ? "" : cancel}</div></form>`;
  if (fresh) return `<h1>A new page</h1>${error()}${cover}`;
  return `<a href="${link("desk")}">To do</a><div class="title"><div><h1>${esc(c.title)}</h1><p class="meta">${v ? `Draft of version ${v.number}, last saved by ${esc(v.by)}, ${esc(full(v.at))}` : last ? `Version ${last.number} is signed. What you save here becomes the draft of version ${last.number + 1}.` : "Nothing is written yet."}</p></div><div class="buttons">${toggle("cover", "Change the cover")}${last ? toggle("end", "Take it out of the book") : ""}</div></div>${error()}${S.open === "cover" ? cover : ""}
    ${S.open === "end" ? `<form class="sheet" data-do="end" data-k="f-end"><div class="fields">${input("last_day", "Last day it counts", 'type="date" required', today())}${input("why", "Why", 'required maxlength="500"')}</div><p class="mute">It stays in every version, and in the book of the days it counted.</p><div class="buttons">${doing("Take it out")}${cancel}</div></form>` : ""}
    <form data-do="draft" data-k="f-draft" data-saves="${v?.saves || 0}"><div class="writer"><label class="field">Text<textarea name="text" data-do="text" spellcheck="true">${esc((v || last)?.text || "")}</textarea></label><div><strong>As it will look</strong>${text(words)}</div></div>
      <p class="mute">## starts a heading, 1. a step, - a point, > a warning, | a table |. ECA:, EMT:, AEMT: or Paramedic: in front of a line says from which level on it holds.</p>
      <div class="fields">${input("from_date", "Counts from", 'type="date" required', v?.from_date || today())}<label class="wide">What is new, in a few words<input name="change" maxlength="1000" value="${esc(v?.change || "")}"></label></div>${tick("must_read", "Everybody it is for has to confirm that they read it", v ? v.must_read : true)}
      <fieldset><legend>Questions after reading</legend>${S.qs.map((q, i) => `<div class="sheet" data-k="q${q.k}"><label class="field">Question ${i + 1}<input name="ask-${i}" required maxlength="300" value="${esc(q.ask)}"></label><label class="field">Answers, one on a line. Put a * in front of the right one<textarea name="opts-${i}" rows="3" required>${esc(q.options.map((o, k) => (k === q.right ? "* " : "") + o).join("\n"))}</textarea></label><button type="button" class="link" data-do="lessq" data-v="${i}" aria-label="Take question ${i + 1} away">Take it away</button></div>`).join("")}<button type="button" class="link" data-do="moreq">Add a question</button></fieldset>
      <div class="buttons">${doing("Save the draft")}${v ? `<button type="button" class="link" data-do="drop">Throw the draft away</button>` : ""}</div></form>
    ${v ? `<section><h2>A PDF with it</h2>${v.file ? `${pdf(v)}<button class="link" data-do="nofile">Take it away</button>` : `<form data-do="file" data-k="f-file"><label class="field">Up to 20 MB<input type="file" name="file" accept="application/pdf" required></label><div class="buttons"><button class="plain">Add it</button></div></form>`}</section>
    ${last ? `<section><h2>What is different from version ${last.number}</h2>${diff(last.text, v.text)}</section>` : ""}
    ${medical(c.kind) && !here().director ? `<section><h2>To sign</h2><p>Only a medical director signs this. ${d.directors?.length ? `It waits for ${esc(list(d.directors.map((x) => x.name)))} under To do.` : ""}</p></section>` : `<form class="sheet" data-do="sign" data-saves="${v.saves}" data-k="f-sign-${v.saves}"><h2>Sign version ${v.number}</h2><p>It counts from ${day(v.from_date, { year: "numeric" })}. After that nobody can change it, only write the next version.</p>${here().director ? "" : `<div class="fields">${input("name", "Your name", 'required maxlength="100"')}${input("title", "Your title", 'maxlength="100"')}</div>`}${tick("sure", "I have read it as it stands above, and approve it", false, "required")}<div class="buttons">${doing("Sign it")}</div></form>`}` : ""}`;
}

// ---------- who has read it ----------

function readersPage() {
  const d = S.data;
  if (!d?.cells) return error() || wait;
  const at = Object.fromEntries(d.cells.map((c) => [`${c.version_id}|${c.staff_id}`, c])), late = d.cells.filter((c) => c.late), open = new Set(d.cells.filter((c) => !c.read_at).map((c) => c.version_id)), docs = d.documents.filter((x) => open.has(x.version_id)), folk = d.people.filter((p) => docs.some((x) => { const c = at[`${x.version_id}|${p.staff_id}`]; return c && !c.read_at; }));
  const done = d.documents.filter((x) => !open.has(x.version_id));
  return `<h1>${late.length ? `${plural(new Set(late.map((c) => c.staff_id)).size, "person is", "people are")} late with their reading` : docs.length ? "Nobody is late with their reading" : "Everybody has read everything"}</h1>${error()}
    ${docs.length ? `<div class="grid" tabindex="0" role="region" aria-label="Who still has to read what"><table><thead><tr><th>Still to read</th>${docs.map((x) => `<th><a href="${link("book", x.doc_id)}">${esc(x.title)}</a><small>Version ${x.number}, ${x.read} of ${x.asked}</small></th>`).join("")}</tr></thead><tbody>${folk.map((p) => `<tr><th scope="row">${esc(p.name)}<small>${esc(levelName(p.level))}</small></th>${docs.map((x) => { const c = at[`${x.version_id}|${p.staff_id}`], key = `${x.version_id}|${p.staff_id}`; return !c ? "<td></td>" : c.read_at ? `<td class="mute">${esc(day(c.read_at.slice(0, 10)))}</td>` : `<td class="${c.late ? "no" : ""}"><span class="${c.late ? "over" : ""}">${c.late ? "Since" : "By"} ${day(c.read_by)}</span>${may() ? `<br><button class="link" data-do="paper" data-id="${esc(key)}" aria-label="${esc(p.name)} signed ${esc(x.title)} on paper">Signed on paper</button>` : ""}</td>`; }).join("")}</tr>`).join("")}</tbody></table></div>` : ""}
    ${done.length ? `<section><h2>Read by everybody</h2><p>${esc(done.map((x) => x.title).join(", "))}</p></section>` : ""}`;
}

// ---------- what the state wants ----------

function subjectsPage() {
  const d = S.data;
  if (!d?.subjects) return error() || wait;
  const miss = d.subjects.filter((s) => !d.covered[s.key]);
  return `<h1>${miss.length ? `${miss.length} of ${d.subjects.length} subjects are missing` : "Every subject is in the book"}</h1>${error()}<p>What the Texas rules for a license ask an ambulance service to have in writing (25 TAC 157.11). It counts when a signed page of today names the subject on its cover. Whether the page says enough is for people to judge.</p>
    <table class="stack"><thead><tr><th>Subject</th><th>Page</th><th class="opt">Rule</th></tr></thead><tbody>${d.subjects.map((s) => `<tr><th scope="row">${esc(s.name)}</th><td class="long">${d.covered[s.key] ? d.covered[s.key].map((x) => `<a href="${link("book", x.doc_id)}">${esc(x.title)}</a>`).join(", ") : `<span class="late">Missing</span>`}</td><td class="opt mute">${esc(s.rule)}</td></tr>`).join("")}</tbody></table>`;
}

// ---------- on paper ----------

function printPage() {
  const d = S.data;
  if (!d?.documents) return error() || wait;
  const l = d.documents.filter((x) => x.version), names = [...new Set(l.map((x) => `${x.version.signed_name}${x.version.signed_title ? `, ${x.version.signed_title}` : ""}`))];
  return `<div class="noprint"><a href="${link("book")}">Back to the book</a></div><h1>${esc(here().name)}: protocols and policies</h1><p>As they count on ${day(d.day, { year: "numeric" })}. ${plural(l.length, "page")}, signed by ${esc(list(names))}. Printed ${esc(full(new Date().toISOString()))}.</p><div class="buttons"><button class="main" data-do="print">Print all of it</button></div>
    <p class="noprint">Every vehicle carries the current protocols, on paper or on a screen, signed by the medical director (25 TAC 157.11(k)(8)(A) and (n)(17)).</p>
    <ol class="rows">${l.map((x) => `<li class="row"><span>${esc(`${x.section} ${x.title}`.trim())}</span><span>Version ${x.version.number}</span></li>`).join("")}</ol>
    ${l.map((x) => `<article class="sheet-page"><h2>${esc(`${x.section} ${x.title}`.trim())}</h2><p class="meta">${esc(forWhom(x.levels))}. ${signature(x.version)}</p>${text(x.version.text)}${x.version.file ? `<p>With it belongs the file ${esc(x.version.file)}, which has to be printed by itself.</p>` : ""}</article>`).join("")}`;
}

// ---------- setup ----------

function setupPage() {
  const d = S.data;
  if (!d?.setup) return error() || wait;
  const s = d.setup.settings, rows = [...s.directors, { user_id: "", name: "", title: "" }];
  return `<h1>Setup</h1>${error()}<form data-do="setup" data-k="f-setup-${d.setup.version}"><h2>Medical directors</h2><p>Only they sign treatment protocols and the list of equipment. The user ID is the one of the shared sign-in. Empty a name to take somebody off.</p>${rows.map((x, i) => `<div class="fields">${input(`name-${i}`, "Name", 'maxlength="100"', x.name)}${input(`title-${i}`, "Title", 'maxlength="100"', x.title)}${input(`user-${i}`, "User ID", 'maxlength="60"', x.user_id)}</div>`).join("")}
    <h2>Times</h2><div class="fields">${input("days", "Days to read something new", 'inputmode="numeric" required', s.sign_days)}${input("months", "Months until somebody looks at a page again, 0 for never", 'inputmode="numeric" required', s.review_months)}</div><div class="buttons">${doing("Save")}</div></form>
    <section><div class="title"><div><h2>${plural(d.people.filter((p) => p.active).length, "person", "people")}</h2><p>${d.setup.dispatch ? "They come from dispatch by themselves. Whoever is gone there is asked to read nothing more." : "Everybody who has to read something."}</p></div><div class="buttons">${toggle("person:", "Add a person")}</div></div>${S.open === "person:" ? personForm({ staff_id: "", name: "", level: "emt", came: today(), active: true }) : ""}
    <table class="stack"><thead><tr><th>Name</th><th>Level</th><th class="opt">Here since</th><td></td></tr></thead><tbody>${d.people.map((p) => `<tr data-k="${esc(p.staff_id)}"><th scope="row">${esc(p.name)}</th><td>${esc(levelName(p.level))}${p.active ? "" : " (gone)"}</td><td class="opt">${day(p.came)}</td><td class="n"><button class="link" data-do="open" data-v="person:${esc(p.staff_id)}" aria-label="Change ${esc(p.name)}">Change</button></td></tr>${S.open === `person:${p.staff_id}` ? `<tr data-k="e${esc(p.staff_id)}"><td colspan="4" class="long">${personForm(p)}</td></tr>` : ""}`).join("")}</tbody></table></section>`;
}
const personForm = (p) => `<form class="sheet" data-do="person" data-id="${esc(p.staff_id)}" data-k="f-p-${esc(p.staff_id)}"><div class="fields">${p.in_dispatch ? "" : input("name", "Name", 'required maxlength="100"', p.name)}<label>Level<select name="level">${LEVELS.map(([k, t]) => option(k, t, p.level)).join("")}</select></label>${input("came", "Here since", 'type="date" required', p.came)}${p.staff_id ? "" : input("staff_id", "Staff ID", 'maxlength="60" placeholder="Leave empty for a new one"')}</div>${p.staff_id ? tick("active", "Works here", p.active) : ""}<div class="buttons">${doing(p.staff_id ? "Save" : "Add")}${cancel}</div></form>`;

// ---------- the record ----------

const DID = { settings: "Changed the setup", person: "Added or changed a person", document: "Began a document", document_changed: "Changed a cover", draft: "Saved a draft", draft_dropped: "Threw a draft away", file: "Changed the PDF of a draft", signed: "Signed a version", ended: "Took a page out of the book", reviewed: "Looked at a page again", read_on_paper: "Wrote down a signature on paper" };
function recordPage() {
  const l = S.log;
  if (!l) return error() || wait;
  return `<h1>Record of use</h1><p>Who changed what. It cannot be changed or deleted.</p>${error()}<table class="stack"><thead><tr><th>What</th><th>Time</th><th>Who</th></tr></thead><tbody>${l.map((e) => { const c = /^DOC-\w+/.exec(e.detail)?.[0]; return `<tr data-k="${e.seq}"><th scope="row" class="long">${esc(DID[e.what] || e.what)}${e.person ? `: ${esc(e.person)}` : ""}${e.detail ? `<small>${c ? `<a href="${link("history", c)}">${esc(e.detail)}</a>` : esc(e.detail)}</small>` : ""}</th><td>${esc(full(e.at))}</td><td>${esc(e.who)}</td></tr>`; }).join("")}</tbody></table>${l.length && l.length % 200 === 0 ? `<button class="plain" data-do="morelog">Show older</button>` : ""}`;
}

// ---------- drawing and loading ----------

const PAGES = { book: bookPage, history: historyPage, print: printPage, desk: deskPage, edit: editPage, readers: readersPage, subjects: subjectsPage, setup: setupPage, record: recordPage };
const TITLE = { book: "The book", history: "Every version", print: "Print", desk: "To do", edit: "Write", readers: "Who has read it", subjects: "The state\u2019s list", setup: "Setup", record: "Record of use" };

function draw() {
  const app = $("#app");
  if (!S.me) return morph(app, error() || `<p class="wait">Opening…</p>`);
  if (!here()) return morph(app, `<main id="main"><h1>Protocols</h1>${error()}${S.me.gated ? `<p>Your sign-in does not include this for any agency. Ask your manager.</p>` : `<p>Give the agency that this is for. With dispatch running, agencies come from there.</p><form class="sheet" data-do="agencynew" data-k="f-agency"><div class="fields">${input("agency_id", "Agency ID", 'required maxlength="60"')}${input("name", "Name", 'required maxlength="100"')}${input("timezone", "Time zone", 'required maxlength="60"', "America/Chicago")}</div><div class="buttons">${doing("Start")}</div></form>`}</main>`);
  morph(app, frame(PAGES[S.page]?.() || ""));
  const tab = $("header nav [aria-current]"), nav = tab?.parentElement;
  if (nav && S.shown !== S.page) { nav.scrollLeft = tab.offsetLeft - nav.offsetLeft - (nav.clientWidth - tab.offsetWidth) / 2; S.shown = S.page; }
}

const work = async () => { const d = await get("/work"); S.todo = d.drafts.length; return d; };
const book = async (day) => { const d = await get(`/book${day ? `?day=${id(day)}` : ""}`); d.level = S.people?.find((p) => p.staff_id === d.staff_id)?.level || ""; return d; };
let nth = 0;
const LOAD = {
  book: () => book(S.day), print: () => book(S.day),
  history: () => get(`/documents/${id(S.arg)}`),
  desk: work, subjects: work,
  edit: async () => { const [w, d] = await Promise.all([work(), S.arg === "new" ? {} : get(`/documents/${id(S.arg)}`)]); const v = d.document?.versions?.find((x) => !x.signed_at); S.qs = (v?.questions || []).map((q) => ({ ...q, k: ++nth })); S.draft = ""; return { ...d, subjects: w.subjects, directors: w.settings.directors }; },
  readers: () => get("/readers"),
  setup: async () => { const [s, p] = await Promise.all([get("/settings"), get("/people")]); S.people = p.people; return { setup: s, people: p.people }; },
  record: async () => { S.log = (await get("/events")).events; return {}; },
};

let turn = 0;
async function load() {
  const mine = ++turn;
  try { const d = await LOAD[S.page](); if (mine === turn) S.data = d; } catch (e) { if (mine === turn) S.error = e.message; }
  if (mine === turn) draw();
}

function route() {
  const [a, page, arg, more] = location.hash.replace(/^#\/?/, "").split("/").map((v) => { try { return decodeURIComponent(v); } catch { return ""; } });
  if (!S.me) return draw();
  const known = S.me.agencies.find((v) => v.agency_id === a) || S.me.agencies[0];
  if (!known) return draw();
  const other = S.agency !== known.agency_id;
  S.agency = known.agency_id;
  if (a !== known.agency_id || !PAGES[page] || (!known.may_write && ["desk", "edit", "readers", "subjects"].includes(page)) || (!known.may_manage && ["setup", "record"].includes(page))) { location.replace(link("book")); return; }
  const first = !S.page, sameBook = S.page === "book" && page === "book" && !other, moved = S.page !== page || S.arg !== (arg || "") || S.more !== (more || "") || other;
  Object.assign(S, { page, arg: arg || "", more: more || "", error: "" });
  const enter = S.begun !== S.agency;
  if (enter) Object.assign(S, { begun: S.agency, todo: 0, people: null, day: "" });
  if (moved) Object.assign(S, { data: sameBook || (page === "history" && S.data?.document?.doc_id === S.arg) ? S.data : null, open: "", found: null, draft: "" });
  draw();
  if (moved && !first) { scrollTo(0, 0); $("#main")?.focus({ preventScroll: true }); }
  document.title = `${TITLE[page]}, protocols`;
  begin(enter).then(load);
}
// begin reads what every page of an agency needs.
async function begin(enter) {
  if (!enter) return;
  if (here().may_manage) try { S.people = (await get("/people")).people; } catch { /* the page itself says so */ }
  if (writes() && !["desk", "edit", "subjects"].includes(S.page)) work().then(draw, () => {});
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
const ticked = (f, n) => [...f.querySelectorAll(`input[name="${n}"]:checked`)].map((x) => x.value);
const whole = (t) => { if (!/^\d+$/.test(t)) throw new Error("Type a whole number."); return Number(t); };
const readQs = (f) => S.qs.map((q, i) => { const l = f.elements[`opts-${i}`].value.split("\n").map((x) => x.trim()).filter(Boolean); return { ...q, ask: val(f, `ask-${i}`), options: l.map((x) => x.replace(/^\*\s*/, "")), right: l.findIndex((x) => x.startsWith("*")) }; });

const clicks = {
  open: (b) => { S.open = S.open === b.dataset.v ? "" : b.dataset.v; S.error = ""; S.found = null; draw(); const f = $("form.sheet"); if (f && S.open && S.open !== "next") { f.scrollIntoView({ block: "nearest" }); f.querySelector("input, select, textarea")?.focus({ preventScroll: true }); } },
  close: () => { S.open = ""; S.error = ""; S.found = null; draw(); },
  print: () => print(),
  now: () => { S.day = ""; load(); },
  reviewed: (b) => act(async () => { await post(`/versions/${id(b.dataset.id)}/reviewed`, { note: "" }); await done(); }, "Kept, with today's date and your name"),
  paper: (b) => { const [v, p] = b.dataset.id.split("|"); act(async () => { await post(`/versions/${id(v)}/read`, { staff_id: p }); await done(); }, "Written down"); },
  take: () => { let n = 0; act(async () => { const f = $('form[data-do="look"]'); n = (await post("/import", { kind: val(f, "kind"), text: f.elements.text.value, apply: true })).fresh; S.found = null; f.reset(); await done(); }, () => `${plural(n, "draft")} to look at and sign`); },
  moreq: (b) => { S.qs = [...readQs(b.closest("form")), { ask: "", options: [], right: -1, k: ++nth }]; draw(); },
  lessq: (b) => { S.qs = readQs(b.closest("form")).filter((_, i) => i !== +b.dataset.v); draw(); },
  drop: () => { if (confirm("Throw this draft away? Nobody can bring it back.")) act(async () => { await post(`/documents/${id(S.arg)}/draft/drop`, {}); await done(); }, "The draft is gone"); },
  nofile: () => act(async () => { await post(`/documents/${id(S.arg)}/draft/file/remove`, {}); await done(); }, "The PDF is gone"),
  morelog: () => act(async () => { S.log = [...S.log, ...(await get(`/events?before=${S.log.at(-1).seq}`)).events]; }),
};

const forms = {
  agencynew: (f) => act(async () => { await api("POST", "/agencies", { agency_id: val(f, "agency_id"), name: val(f, "name"), timezone: val(f, "timezone") }); await boot(); }),
  day: (f) => { S.day = val(f, "on") === today() ? "" : val(f, "on"); load(); },
  read: (f) => act(async () => { const n = f.querySelectorAll("fieldset").length; await post(`/versions/${id(f.dataset.id)}/read`, { answers: Array.from({ length: n }, (_, i) => Number(f.elements[`q${i}`].value)) }); await done(); }, "Kept, with your name and the time"),
  cover: (f) => act(async () => { const b = { kind: val(f, "kind"), section: val(f, "section"), title: val(f, "title"), subject: val(f, "subject"), levels: ticked(f, "levels") }, r = f.dataset.id ? await put(`/documents/${id(f.dataset.id)}`, b) : await post("/documents", b); if (f.dataset.id) await done(); else location.hash = link("edit", r.doc_id); }, "Saved"),
  draft: (f) => act(async () => {
    const qs = readQs(f);
    if (qs.some((q) => q.right < 0)) throw new Error("Put a * in front of the right answer of every question.");
    await post(`/documents/${id(S.arg)}/draft`, { saves: +f.dataset.saves, text: f.elements.text.value, from_date: val(f, "from_date"), change: val(f, "change"), must_read: f.elements.must_read.checked, questions: qs.map(({ ask, options, right }) => ({ ask, options, right })) });
    await done();
  }, "The draft is saved"),
  file: (f) => act(async () => { const x = f.elements.file.files[0]; if (x.size > 20 * 2 ** 20) throw new Error("This file is larger than 20 MB."); await post(`/documents/${id(S.arg)}/draft/file?name=${id(x.name)}`, x); await done(); }, "The PDF is with the draft"),
  sign: (f) => act(async () => {
    const w = $('form[data-do="draft"]'), v = S.data.document.versions.find((x) => !x.signed_at);
    if (w.elements.text.value.replace(/^\n+|\n+$/g, "") !== v.text || val(w, "from_date") !== v.from_date || val(w, "change") !== v.change) throw new Error("You changed something above. Save the draft first, then sign what you saved.");
    await post(`/documents/${id(S.arg)}/draft/sign`, { saves: +f.dataset.saves, name: val(f, "name"), title: val(f, "title") });
    S.todo = Math.max(0, S.todo - 1); location.hash = link("book", S.arg);
  }, "Signed"),
  end: (f) => act(async () => { await post(`/documents/${id(S.arg)}/end`, { last_day: val(f, "last_day"), why: val(f, "why") }); await done(); }, "Its last day is set"),
  look: (f) => act(async () => { S.found = await post("/import", { kind: val(f, "kind"), text: f.elements.text.value, apply: false }); }),
  setup: (f) => act(async () => { const l = []; for (let i = 0; f.elements[`name-${i}`]; i++) if (val(f, `name-${i}`)) l.push({ name: val(f, `name-${i}`), title: val(f, `title-${i}`), user_id: val(f, `user-${i}`) }); await put("/settings", { version: S.data.setup.version, settings: { directors: l, sign_days: whole(val(f, "days")), review_months: whole(val(f, "months")) } }); S.me = await api("GET", "/agencies"); await done(); }, "The setup is saved"),
  person: (f) => act(async () => { const b = { name: val(f, "name"), level: val(f, "level"), came: val(f, "came"), active: f.dataset.id ? f.elements.active.checked : true }; if (f.dataset.id) await put(`/people/${id(f.dataset.id)}`, b); else await post("/people", { ...b, staff_id: val(f, "staff_id") }); await done(); }, "Saved"),
};

document.addEventListener("click", (e) => { const b = e.target.closest("button[data-do]"); if (b && clicks[b.dataset.do]) { e.preventDefault(); clicks[b.dataset.do](b); } });
document.addEventListener("submit", (e) => { const f = e.target; e.preventDefault(); if (forms[f.dataset.do]) forms[f.dataset.do](f); });
document.addEventListener("input", (e) => {
  const k = e.target.dataset.do;
  if (k === "find") { S.find = e.target.value; draw(); }
  if (k === "text") { S.draft = e.target.value; draw(); }
});
document.addEventListener("change", (e) => {
  const t = e.target, k = t.dataset.do;
  if (k === "agency") location.hash = `#/${id(t.value)}/book`;
  if (k === "as") { S.as = t.value; S.data = null; S.open = ""; boot(); }
});
addEventListener("hashchange", route);
boot();
