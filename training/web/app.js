import { $, esc, morph, toast } from "./ui.js";
import { addDays, cap, dayName, hours, levelName, LEVELS, list, minutesOf, plural, renewal, sentence, todo, WAY, words, worst } from "./model.js";

const S = { me: null, agency: "", page: "", arg: "", data: null, error: "", busy: false, open: "", typed: {}, stop: 0, log: null, found: null };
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

const day = (d, how) => (d ? dayName(d, today(), how) : "");
const clock = (t) => new Date(t).toLocaleTimeString("en-US", { timeZone: here().zone, hour: "numeric", minute: "2-digit" });
const when = (t) => `${new Date(t).toLocaleDateString("en-US", { timeZone: here().zone, month: "short", day: "numeric", year: "numeric" })}, ${clock(t)}`;
const error = () => (S.error ? `<div class="alert" role="alert"><p>${esc(S.error)}</p></div>` : "");
const wait = `<p class="wait">Reading…</p>`;
const input = (name, label, extra = "", value) => `<label>${label}<input name="${name}"${value === undefined ? "" : ` value="${esc(value)}"`} ${extra}></label>`;
const option = (v, text, now) => `<option value="${esc(v)}"${v === now ? " selected" : ""}>${esc(text)}</option>`;
const tick = (name, label, on, more = "") => `<label class="tick"><input type="checkbox" name="${name}"${on ? " checked" : ""} ${more}> ${label}</label>`;
const doing = (text) => `<button class="main"${S.busy ? " disabled" : ""}>${text}</button>`;
const toggle = (name, text, kind = "plain") => `<button type="button" class="${kind}" data-do="open" data-v="${esc(name)}" aria-expanded="${S.open === name}">${text}</button>`;
const cancel = `<button type="button" class="link" data-do="close">Cancel</button>`;
const kindOf = (k) => S.data.kinds.find((x) => x.kind_id === k) || { name: "Something else", kind_id: k };
const areaName = (a) => (a === "additional" ? "Only toward the whole" : S.data.areas.find((x) => x.area === a)?.name || a);
const files = (l) => l.map((f) => `<a href="/api${at(`/files/${id(f.file_id)}`)}" download>${esc(f.name)}</a>`).join(", ");
const why = (doIt, of) => `<form class="sheet" data-do="${doIt}" data-id="${esc(of)}" data-k="f-${doIt}-${esc(of)}"><label class="field">What was wrong with it?<input name="why" required maxlength="300"></label><div class="buttons">${doing("Take it back")}${cancel}</div></form>`;

// ---------- frame ----------

function frame(main) {
  const item = (p, t, n) => `<a href="${link(p)}"${p === S.page || (p === "everyone" && S.page === "person") ? ' aria-current="page"' : ""}>${t}${n ? `<b>${n}</b>` : ""}</a>`, a = here();
  return `<div class="top"><header><a class="brand" href="${link("today")}">Training</a>
    <div class="who">${S.me.agencies.length > 1 ? `<label>Agency<select data-do="agency">${S.me.agencies.map((x) => option(x.agency_id, x.name || x.agency_id, S.agency)).join("")}</select></label>` : esc(a.name || S.agency)}</div>
    <nav aria-label="Pages">${item("today", "Today", S.stop)}${item("everyone", "Everyone")}${item("classes", "Classes")}${item("gaps", "Shifts to look at")}${may() ? item("needs", "What is needed") + item("list", "Paste a list") + item("log", "Record of use") : ""}</nav></header>
    <main id="main" tabindex="-1">${main}</main></div>`;
}

// ---------- today ----------

function todayPage() {
  const d = S.data;
  if (!d?.people || !d.shifts) return error() || wait;
  const people = d.people, stopped = people.filter((p) => !p.may_work), parts = d.other_parts, first = people.length && !d.people.some((p) => p.states.length);
  if (!people.length) return `<h1>There is nobody here yet</h1><p>${parts.dispatch ? "Crews come from dispatch by themselves. The next look is within a minute." : "Add the first person. With dispatch running, crews come from there."}</p>${error()}${may() ? newPerson() : ""}`;
  const names = stopped.map((p) => p.name);
  const head = !stopped.length ? "Everyone may work today" : names.length > 3 ? `${plural(names.length, "person", "people")} may not work` : `${list(names)} may not work`;
  const kind = Object.fromEntries(d.kinds.map((k) => [k.kind_id, k]));
  const soon = people.filter((p) => p.states.some(todo)).sort((a, b) => worst(a.states) - worst(b.states) || Math.min(...a.states.filter(todo).map((s) => s.days_left)) - Math.min(...b.states.filter(todo).map((s) => s.days_left)));
  const renew = people.filter((p) => p.renewal?.now).sort((a, b) => a.renewal.to_date.localeCompare(b.renewal.to_date));
  const planned = d.classes.filter((c) => c.status === "planned").reverse(), by = Map.groupBy(d.shifts, (s) => s.staff_id);
  return `<h1>${first ? "No papers are here yet" : esc(head)}</h1>${error()}${parts.trouble ? `<div class="alert"><p>${esc(cap(parts.trouble))}. Shifts may be old. It is tried again by itself.</p></div>` : ""}
    ${first ? `<p>${may() ? `<a href="${link("list")}">Paste the list you have</a>, or open a person and type in what they show you. Nobody is stopped for a kind of card before the first one of it is here.` : "A manager has to put them in."}</p>` : ""}
    ${stopped.length ? `<ul class="rows">${stopped.map((p) => `<li data-k="${esc(p.staff_id)}"><div class="row"><div><a href="${link("person", p.staff_id)}"><strong>${esc(p.name)}</strong></a>${p.states.filter((s) => s.stops).map((s) => `<small>${esc(sentence(s, kind[s.kind_id], d.today))}</small>`).join("") || `<small>A manager knows why.</small>`}</div></div></li>`).join("")}</ul>` : ""}
    ${d.shifts.length ? `<section><h2>${plural(d.shifts.length, "shift")} to give to somebody else</h2><p>Planned in the next three weeks for people who may not work on that day. Change them in dispatch, or renew the card in time.</p><table class="stack"><thead><tr><th>Who</th><th>Shifts</th><th>What is in the way</th></tr></thead><tbody>${[...by].map(([k, l]) => `<tr data-k="${esc(k)}"><th scope="row"><a href="${link("person", k)}">${esc(l[0].name)}</a></th><td class="long">${l.map((s) => `${day(s.service_date, { weekday: "short", year: undefined })}, ${esc(s.vehicle)}`).join("<br>")}</td><td class="long">${esc(list([...new Set(l.flatMap((s) => s.why))]))}</td></tr>`).join("")}</tbody></table></section>` : ""}
    ${renew.length ? `<section><h2>Time to renew with the state</h2><p>The state advises to begin three to four months before the last day.</p><table class="stack"><thead><tr><th>Who</th><th>Last day</th><th>Still to do</th></tr></thead><tbody>${renew.map((p) => { const r = p.renewal, left = renewal(r); return `<tr><th scope="row"><a href="${link("person", p.staff_id)}">${esc(p.name)}</a></th><td${r.late ? ' class="late"' : ""}>${day(r.to_date)}</td><td class="long">${r.late === "over" ? "It ended more than a year ago. They have to start again from the beginning." : left.length ? esc(left.map((x, i) => (i ? x[0].toLowerCase() + x.slice(1) : x)).join(", ")) : `<span class="good">Ready to send in</span>`}</td></tr>`; }).join("")}</tbody></table></section>` : ""}
    ${soon.length ? `<section><h2>Missing, or ending soon</h2><table class="stack"><tbody>${soon.map((p) => `<tr><th scope="row"><a href="${link("person", p.staff_id)}">${esc(p.name)}</a></th><td class="long">${p.states.filter(todo).sort((a, b) => worst([a]) - worst([b]) || a.days_left - b.days_left).map((s) => `<div${["ended", "missing", "low"].includes(s.state) ? "" : ' class="mute"'}>${esc(sentence(s, kind[s.kind_id], d.today))}</div>`).join("")}</td></tr>`).join("")}</tbody></table></section>` : ""}
    ${planned.length ? `<section><h2>Next classes</h2><ul class="rows">${planned.map((c) => `<li class="row"><span><a href="${link("classes", c.class_id)}">${esc(c.title)}</a><small>${day(c.on_date, { weekday: "short" })}${c.starts ? `, ${esc(starts(c.starts))}` : ""}${c.place ? `, ${esc(c.place)}` : ""}</small></span><span>${c.on_date < d.today ? `<span class="late">Say who came</span>` : plural(c.invited.length, "person", "people")}</span></li>`).join("")}</ul></section>` : ""}
    ${d.not_started.length && !first ? `<section><h2>Nothing is on file yet for</h2><p>${esc(list(d.not_started.map((k) => kind[k].name)))}. ${may() ? `These count from the first one that is put in. <a href="${link("needs")}">Switch off what you do not use</a>.` : ""}</p></section>` : ""}`;
}
const starts = (t) => (/^\d\d:\d\d$/.test(t) ? new Date(`2000-01-01T${t}`).toLocaleTimeString("en-US", { hour: "numeric", minute: "2-digit" }) : t);

// ---------- everyone ----------

function everyonePage() {
  const d = S.data;
  if (!d?.people || !d.shifts) return error() || wait;
  const used = d.kinds.filter((k) => d.people.some((p) => p.states.some((s) => s.kind_id === k.kind_id)));
  return `<div class="title"><div><h1>${plural(d.people.length, "person", "people")} on the ambulances</h1><p>The last day of everything they have to hold.</p></div>${may() ? `<div class="buttons">${toggle("person", "Add a person")}</div>` : ""}</div>${error()}${S.open === "person" ? newPerson() : ""}
    <div class="chart" tabindex="0" role="region" aria-label="What everyone holds"><table><thead><tr><th>Name</th>${used.map((k) => `<th>${esc(k.name)}</th>`).join("")}</tr></thead><tbody>${d.people.map((p) => `<tr data-k="${esc(p.staff_id)}"><th scope="row"><a href="${link("person", p.staff_id)}">${esc(p.name)}</a><small${p.may_work ? "" : ' class="late"'}>${p.may_work ? esc(levelName(p.level)) : "May not work"}</small></th>${used.map((k) => { const s = p.states.find((x) => x.kind_id === k.kind_id); return s ? `<td class="s-${s.state}">${esc(words(s, d.today))}${s.state === "unchecked" ? "<small>Not looked up</small>" : ""}</td>` : `<td></td>`; }).join("")}</tr>`).join("")}</tbody></table></div>
    <div class="buttons"><button class="link" data-do="print">Print this chart</button></div>`;
}

const levels = (now) => LEVELS.map(([k, n]) => option(k, n, now)).join("");
const newPerson = () => `<form class="sheet" data-do="person" data-id="" data-k="f-person-new"><div class="fields">${input("name", "Name", "required maxlength=\"100\"")}<label>Level<select name="level">${levels("emt")}</select></label>${input("hired_on", "First day here", 'type="date"', today())}${input("staff_id", "Staff ID", 'maxlength="60" placeholder="Leave empty for a new one"')}</div><div class="buttons">${doing("Add")}${cancel}</div></form>`;

// ---------- one person ----------

function personPage() {
  const d = S.data;
  if (!d?.person) return error() || wait;
  const p = d.person, r = d.row, e = d.education, m = may();
  const need = r.states.slice().sort((a, b) => worst([a]) - worst([b]) || a.days_left - b.days_left);
  return `<a class="back" href="${link("everyone")}">Everyone</a><div class="title"><div><h1>${esc(p.name)}</h1><p>${esc(levelName(p.level))}${p.hired_on ? `, here since ${day(p.hired_on)}` : ""}. ${p.active ? (r.may_work ? `<span class="good">May work today.</span>` : `<span class="late">May not work today.</span>`) : "Does not work here any more."}</p></div>
      ${m ? `<div class="buttons">${toggle("paper", "Add a paper", "main")}${toggle("credit", "Add class hours")}${toggle("edit", "Change the person")}</div>` : ""}</div>${error()}
    ${S.open === "paper" ? paperForm(d) : ""}${S.open === "credit" ? creditForm() : ""}${S.open === "edit" ? editForm(p) : ""}
    <section><h2>What they have to hold</h2><table class="stack"><thead><tr><th>Paper</th><th>Last day</th><th class="opt">Looked up</th><td></td></tr></thead><tbody>${need.map((s) => { const k = kindOf(s.kind_id), x = d.papers.find((y) => y.paper_id === s.paper_id), bad = ["ended", "missing", "low"].includes(s.state); return `<tr data-k="${esc(s.kind_id)}"><th scope="row">${esc(k.name)}${s.stops ? `<small class="late">Keeps them from working</small>` : ""}</th><td class="${bad ? "late" : todo(s) ? "soon" : ""}">${esc(words(s, d.today))}${s.state === "soon" ? `<small>${plural(s.days_left, "day")} left</small>` : ""}</td><td class="opt">${k.check ? (x?.checked_on ? `${day(x.checked_on)}<small>${esc(x.checked_by)}</small>` : x ? "Not yet" : "") : ""}</td><td class="n">${m && k.check && x && !x.checked_on ? `<button class="link" data-do="checked" data-id="${esc(x.paper_id)}">I looked it up</button>` : m && todo(s) && s.state !== "unchecked" ? `<button class="link" data-do="open" data-v="paper" data-kind="${esc(s.kind_id)}" aria-label="Add a new ${esc(k.name)}">Add a new one</button>` : ""}</td></tr>`; }).join("")}</tbody></table>${need.length ? "" : `<p>Nothing is asked of a ${esc(levelName(p.level).toLowerCase())} yet.</p>`}${kindCheck(need)}</section>
    ${r.renewal ? renewalHTML(p, r.renewal, e, r.dispute) : ""}
    ${e ? educationHTML(e) : ""}
    <section><h2>Everything on file</h2>${d.papers.length + d.credits.length ? `<table class="stack"><thead><tr><th>What</th><th>From</th><th>To</th><th class="opt">Number and scan</th><td></td></tr></thead><tbody>${d.papers.map((x) => onFile(x, "paper", kindOf(x.kind_id).name + (x.declined ? ", declined" : x.level ? `, ${levelName(x.level)}` : ""), day(x.from_date), x.to_date ? day(x.to_date) : "", x.number, m)).join("")}</tbody></table>
      ${d.credits.length ? `<details${S.open.startsWith("undocredit") || S.open.startsWith("file:CRD") ? " open" : ""}><summary>${plural(d.credits.filter((c) => !c.undone).length, "entry", "entries")} of class hours</summary><table class="stack"><thead><tr><th>What</th><th>Day</th><th>Hours</th><th class="opt">Approval and scan</th><td></td></tr></thead><tbody>${d.credits.map((x) => onFile(x, "credit", `${x.title}<small>${esc(areaName(x.area))}</small>`, day(x.on_date), hours(x.minutes), x.approval, m, true)).join("")}</tbody></table></details>` : ""}` : `<p>Nothing yet.</p>`}</section>`;
}
const kindCheck = (need) => (need.some((s) => s.state === "unchecked" && kindOf(s.kind_id).role === "state") ? `<p class="mute">Look a certificate up on the state's own page before the first shift (25 TAC 157.33). This program cannot do that.</p>` : "");

function onFile(x, kind, name, from, to, number, m, html) {
  const key = x.paper_id || x.credit_id;
  return `<tr data-k="${esc(key)}"${x.undone ? ' class="undone"' : ""}><th scope="row">${html ? name.replace(x.title, esc(x.title)) : esc(name)}</th><td>${from}</td><td>${to}</td><td class="long opt">${esc(number)}${x.files.length ? ` ${files(x.files)}` : ""}</td><td class="n">${x.undone ? `<span class="mute">Taken back</span>` : m ? `<button class="link" data-do="open" data-v="file:${esc(key)}" aria-label="Add a scan to ${esc(x.title || name)}">Add a scan</button><button class="link" data-do="open" data-v="undo${kind}:${esc(key)}" aria-label="Typed wrong: ${esc(x.title || name)}">Typed wrong</button>` : ""}</td></tr>
    ${S.open === `file:${key}` ? `<tr data-k="s-${esc(key)}"><td colspan="5" class="long">${scanForm(key)}</td></tr>` : S.open === `undo${kind}:${key}` ? `<tr data-k="u-${esc(key)}"><td colspan="5" class="long">${why("undo" + kind, key)}</td></tr>` : ""}`;
}
const scanForm = (of) => `<form class="sheet" data-do="scan" data-id="${esc(of)}" data-k="f-scan-${esc(of)}"><label class="field">A photo or a PDF, up to 10 MB<input type="file" name="scan" accept="application/pdf,image/png,image/jpeg,image/webp" required></label><div class="buttons">${doing("Keep it")}${cancel}</div></form>`;

function paperForm(d) {
  const k = d.kinds.find((x) => x.kind_id === S.typed.kind) || d.kinds.find((x) => x.active);
  return `<form class="sheet" data-do="paper" data-k="f-paper"><div class="fields"><label>Paper<select name="kind_id" data-do="kind">${d.kinds.filter((x) => x.active).map((x) => option(x.kind_id, x.name, k.kind_id)).join("")}</select></label>
    ${k.role === "state" ? `<label>For the level<select name="level">${LEVELS.slice(1).map(([a, n]) => option(a, n, d.person.level === "driver" ? "emt" : d.person.level)).join("")}</select></label>` : ""}${input("from_date", k.decline ? "Day" : k.role === "law" ? "Passed on" : "Issued on", 'type="date"')}${k.decline || k.role === "law" ? "" : input("to_date", "Last day on it", 'type="date"')}${k.decline ? "" : input("number", "Number", 'maxlength="60"')}
    ${k.check ? tick("checked", "I looked it up with those who gave it", false) : ""}${k.decline ? tick("declined", "They said no, and signed that", false) : ""}</div><p class="mute">${k.months && !k.decline ? `Without a last day it counts for ${plural(k.months, "month")}. ` : ""}${esc(k.why)}</p><div class="buttons">${doing("Put it on file")}${cancel}</div></form>`;
}
const creditForm = () => `<form class="sheet" data-do="credit" data-k="f-credit"><div class="fields">${input("title", "What it was about", 'required maxlength="200"')}${input("on_date", "Day", 'type="date" required', today())}${input("time", "How long", 'inputmode="decimal" required placeholder="2 or 1:30"')}<label>Counts for<select name="area">${S.data.areas.map((a) => option(a.area, a.name)).join("")}${option("additional", "Only toward the whole")}</select></label>${input("approval", "The state's approval number", 'maxlength="60"')}</div><p class="mute">Type hours on the clock. 50 minutes make one contact hour. Teaching students counts only toward the whole (25 TAC 157.38).</p><div class="buttons">${doing("Add the hours")}${cancel}</div></form>`;
const editForm = (p) => `<form class="sheet" data-do="person" data-id="${esc(p.staff_id)}" data-k="f-edit-${esc(p.staff_id)}"><div class="fields">${p.in_dispatch ? "" : input("name", "Name", 'required maxlength="100"', p.name)}<label>Level<select name="level">${levels(p.level)}</select></label>${input("hired_on", "First day here", 'type="date"', p.hired_on)}${input("birth_date", "Birth date", 'type="date"', p.birth_date)}${input("email", "Email", 'type="email" maxlength="200"', p.email)}
  <label>Renews with the state by<select name="way">${Object.entries(WAY).map(([k, n]) => option(k, n, p.way)).join("")}</select></label>${input("way_done", "Course or exam passed on", 'type="date"', p.way_done)}<label class="wide">Note<input name="note" maxlength="1000" value="${esc(p.note)}"></label></div>${tick("active", "Works here", p.active)}<p class="mute">The birth date is only for the check against the exclusion list in the compliance part.</p><div class="buttons">${doing("Save")}${cancel}</div></form>`;

function renewalHTML(p, r, e, dispute) {
  const line = (yes, text) => `<li class="${yes ? "yes" : ""}">${text}${yes ? `<span class="mute">, done</span>` : ""}</li>`;
  const law = "The test on the state's EMS rules", way = { education: "Continuing education", registry: "A National Registry card that has not ended", course: "The recertification course", exam: "The exam" }[r.way];
  return `<section><h2>${r.late ? "The state's certificate has ended" : `Renew with the state by ${day(r.to_date)}`}</h2>${dispute ? `<div class="alert"><p>Dispatch plans with ${day(dispute)} as the last day. Change it there, or it will plan them when they may not work.</p></div>` : ""}
    <p>${{ "": r.now ? "It is time to begin." : `Begin around ${day(r.begin_on)}.`, late: "Up to 90 days after the last day the state takes a renewal for a higher fee, with a check of skills. Until it is done they may not work.", very_late: "Until a year after the last day the state takes a renewal for a still higher fee, with a check of skills. Until it is done they may not work.", over: "It ended more than a year ago. The state does not renew it any more. They have to start again from the beginning." }[r.late]}</p>
    <ul class="check">${line(r.way_done, way + (r.way === "education" && e && !e.done ? `<span class="mute">, ${hours(e.left_minutes)} hours to go</span>` : ""))}${line(r.law_done, law)}</ul>${r.ready ? `<p class="good">Ready to send in on the state's page. When the new certificate comes, add it here.</p>` : ""}</section>`;
}

function educationHTML(e) {
  return `<section><h2>${hours(e.have_minutes)} of ${hours(e.need_minutes)} hours of continuing education</h2><p>From ${day(e.from_date)} to ${day(e.to_date)}. ${e.done ? `<span class="good">Every area is full.</span>` : e.behind ? `<span class="soon">Behind an even pace.</span>` : ""}</p>
    <ul class="areas">${e.areas.map((a) => `<li><span>${esc(a.name)}</span><span class="bar" aria-hidden="true"><i data-wide="${Math.min(100, Math.round((a.have_minutes / a.need_minutes) * 100))}"></i></span><span class="n">${hours(Math.min(a.have_minutes, a.need_minutes))} of ${hours(a.need_minutes)}</span></li>`).join("")}
    <li><span>Any area</span><span class="bar" aria-hidden="true"><i data-wide="${Math.min(100, Math.round((e.extra_minutes / (e.need_minutes - e.areas.reduce((n, a) => n + a.need_minutes, 0))) * 100))}"></i></span><span class="n">${hours(Math.min(e.extra_minutes, e.need_minutes - e.areas.reduce((n, a) => n + a.need_minutes, 0)))} of ${hours(e.need_minutes - e.areas.reduce((n, a) => n + a.need_minutes, 0))}</span></li></ul>
    ${e.repeats.length ? `<p class="mute">${plural(e.repeats.length, "entry of class hours does", "entries of class hours do")} not count, because the same class was taken twice before in these years (25 TAC 157.38(f)).</p>` : ""}</section>`;
}

// ---------- classes ----------

function classesPage() {
  const d = S.data;
  if (!d?.classes || !d.people) return error() || wait;
  if (S.arg) return classPage(d);
  const planned = d.classes.filter((c) => c.status === "planned").reverse(), past = d.classes.filter((c) => c.status !== "planned");
  const line = (c) => `<li class="row" data-k="${esc(c.class_id)}"><span><a href="${link("classes", c.class_id)}">${esc(c.title)}</a><small>${day(c.on_date, { weekday: "short" })}${c.teacher ? `, ${esc(c.teacher)}` : ""}</small></span><span>${c.status === "held" ? `${plural(c.came.length, "person", "people")} came` : c.status === "cancelled" ? "Called off" : c.on_date <= today() ? `<span class="late">Say who came</span>` : `${c.invited.length} invited`}</span></li>`;
  return `<div class="title"><h1>Classes</h1>${may() ? `<div class="buttons"><a class="main" href="${link("classes", "new")}">Plan a class</a></div>` : ""}</div>${error()}${planned.length ? `<ul class="rows">${planned.map(line).join("")}</ul>` : `<p>No class is planned.</p>`}${past.length ? `<section><h2>Past classes</h2><ul class="rows">${past.map(line).join("")}</ul></section>` : ""}`;
}

function classPage(d) {
  const c = S.arg === "new" ? { class_id: "", title: "", on_date: "", starts: "", lasts: 0, place: "", teacher: "", approval: "", kinds: [], areas: {}, invited: [], came: [], note: "", version: 0, status: "planned", files: [] } : d.classes.find((x) => x.class_id === S.arg);
  if (!c) return `<h1>There is no such class</h1><p><a href="${link("classes")}">All classes</a></p>`;
  const name = Object.fromEntries(d.people.map((p) => [p.staff_id, p.name])), fresh = !c.class_id, edit = fresh || S.open === "class";
  const total = Object.values(c.areas).reduce((a, b) => a + b, 0), after = c.on_date && c.on_date <= today(), who = d.people.filter((p) => p.active !== false);
  if (edit) return `<a class="back" href="${link("classes")}">All classes</a><h1>${fresh ? "Plan a class" : esc(c.title)}</h1>${error()}<form data-do="class" data-id="${esc(c.class_id)}" data-k="f-class-${esc(c.class_id || "new")}"><div class="fields">${input("title", "Title", 'required maxlength="200"', c.title)}${input("on_date", "Day", 'type="date" required', c.on_date)}${input("starts", "Begins at", 'type="time"', c.starts)}${input("lasts", "Lasts, in hours", 'inputmode="decimal" placeholder="2 or 1:30"', c.lasts ? (c.lasts % 60 ? `${Math.floor(c.lasts / 60)}:${String(c.lasts % 60).padStart(2, "0")}` : c.lasts / 60) : "")}${input("place", "Where", 'maxlength="200"', c.place)}${input("teacher", "Teacher", 'maxlength="100"', c.teacher)}${input("approval", "The state's approval number", 'maxlength="60"', c.approval)}</div>
      <fieldset><legend>Who comes gets a new</legend><div class="ticks">${d.kinds.filter((k) => k.active && k.role !== "state" && !k.decline).map((k) => tick("kinds", esc(k.name), c.kinds.includes(k.kind_id), `value="${esc(k.kind_id)}"`)).join("")}</div></fieldset>
      <fieldset><legend>Continuing education, hours on the clock</legend><div class="fields">${[...d.areas, { area: "additional", name: "Only toward the whole" }].map((a) => input(`area-${a.area}`, esc(a.name), 'inputmode="decimal"', c.areas[a.area] ? (c.areas[a.area] % 60 ? `${Math.floor(c.areas[a.area] / 60)}:${String(c.areas[a.area] % 60).padStart(2, "0")}` : c.areas[a.area] / 60) : "")).join("")}</div></fieldset>
      <fieldset><legend>Invited</legend><div class="buttons"><button type="button" class="link" data-do="invite" data-v="all">Everyone</button><button type="button" class="link" data-do="invite" data-v="none">Nobody</button><button type="button" class="link" data-do="invite" data-v="need">Those who need what it gives</button></div><div class="ticks">${who.map((p) => tick("invited", esc(p.name), c.invited.includes(p.staff_id), `value="${esc(p.staff_id)}"`)).join("")}</div></fieldset><div class="buttons">${doing(fresh ? "Plan it" : "Save")}${fresh ? `<a href="${link("classes")}">Cancel</a>` : cancel}</div></form>`;
  const everyone = [...new Set([...c.invited, ...c.came])], ask = c.status === "planned" && after || S.open === "came";
  return `<a class="back" href="${link("classes")}">All classes</a><div class="title"><div><h1>${esc(c.title)}</h1><p>${day(c.on_date, { weekday: "long" })}${c.starts ? `, ${esc(starts(c.starts))}` : ""}${c.place ? `, ${esc(c.place)}` : ""}${c.teacher ? `. Teacher: ${esc(c.teacher)}` : ""}.${c.approval ? ` Approval number ${esc(c.approval)}.` : ""}${c.status === "cancelled" ? ` <strong>Called off.</strong>` : ""}</p></div>
      <div class="buttons">${c.status === "planned" && may() ? toggle("class", "Change") : ""}${c.status !== "cancelled" ? `<button class="plain" data-do="print">Print the sign-in sheet</button>` : ""}${c.status === "planned" && may() ? `<button class="link" data-do="calloff" data-id="${esc(c.class_id)}">Call it off</button>` : ""}</div></div>${error()}
    <p class="noprint">${c.kinds.length ? `Who comes gets a new ${esc(list(c.kinds.map((k) => kindOf(k).name)))}. ` : ""}${total ? `It counts ${hours(total)} contact hours: ${esc(Object.entries(c.areas).map(([a, m]) => `${areaName(a)} ${hours(m)}`).join(", "))}.` : ""}</p>
    ${ask && may() ? `<form class="noprint" data-do="hold" data-id="${esc(c.class_id)}" data-k="f-hold">${[["Who came?", who.filter((p) => everyone.includes(p.staff_id))], [everyone.length ? "And who came without being invited?" : "Who came?", who.filter((p) => !everyone.includes(p.staff_id))]].filter(([, l]) => l.length).map(([t, l]) => `<fieldset><legend>${t}</legend><div class="ticks">${l.map((p) => tick("came", esc(p.name), c.status === "held" && c.came.includes(p.staff_id), `value="${esc(p.staff_id)}"`)).join("")}</div></fieldset>`).join("")}<p class="mute">Those who came get their cards and hours at once.</p><div class="buttons">${doing("Keep it")}${c.status === "held" ? cancel : ""}</div></form>` : ""}
    ${c.status === "held" && !ask ? `<section class="noprint"><h2>${plural(c.came.length, "person", "people")} came</h2><p>${esc(c.came.map((x) => name[x] || x).join(", "))}</p>${may() ? `<div class="buttons">${toggle("came", "Somebody was forgotten")}${toggle("file:" + c.class_id, "Add a scan of the sheet")}</div>${S.open === "file:" + c.class_id ? scanForm(c.class_id) : ""}` : ""}${c.files.length ? `<p>${files(c.files)}</p>` : ""}</section>` : c.status === "planned" && !after ? `<section class="noprint"><h2>${plural(c.invited.length, "person", "people")} invited</h2><p>${esc(c.invited.map((x) => name[x] || x).join(", "))}</p></section>` : ""}
    <div class="paper"><p>${esc(here().name)}. ${total ? `${hours(total)} contact hours: ${esc(Object.entries(c.areas).map(([a, m]) => `${areaName(a)} ${hours(m)}`).join(", "))}.` : ""}</p><table><thead><tr><th>Name</th><th>Signature</th><th>Certificate number</th></tr></thead><tbody>${[...c.invited.map((x) => name[x] || x), "", "", "", ""].map((n) => `<tr><td>${esc(n)}</td><td></td><td></td></tr>`).join("")}</tbody></table><p>Teacher's signature:</p></div>`;
}

// ---------- shifts to look at ----------

function gapsPage() {
  const d = S.data;
  if (!d?.from || !d.shifts) return error() || wait;
  const by = Map.groupBy(d.shifts, (s) => s.staff_id);
  return `<h1>${d.shifts.length ? `${plural(d.shifts.length, "shift")} with somebody who should not have worked` : "Nobody worked who should not have"}</h1><p>${day(d.from)} to ${day(d.to)}, by what is on file today. A trip on such a shift may not be billable: Medicare wants two people on board who meet the state's rules (42 CFR 410.41(b)). Show the list to your billing office before those trips are billed.</p>${error()}
    <form class="buttons" data-do="span" data-k="f-span"><label class="tick">From<input type="date" name="from" value="${esc(d.from)}" required></label><label class="tick">to<input type="date" name="to" value="${esc(d.to)}" required></label><button class="plain">Show</button></form>
    ${[...by].map(([k, l]) => `<section><h2><a href="${link("person", k)}">${esc(l[0].name)}</a></h2><table class="stack"><thead><tr><th>Shift</th><th>Vehicle</th><th>What was in the way</th></tr></thead><tbody>${l.map((s) => `<tr><th scope="row">${day(s.service_date, { weekday: "short" })}, ${clock(s.start_at)} to ${clock(s.end_at)}</th><td>${esc(s.vehicle)}</td><td class="long">${esc(list(s.why))}</td></tr>`).join("")}</tbody></table></section>`).join("")}`;
}

// ---------- what is needed ----------

function needsPage() {
  const d = S.data;
  if (!d?.kinds) return error() || wait;
  const form = (k) => `<form class="sheet" data-do="need" data-id="${esc(k.kind_id)}" data-k="f-need-${esc(k.kind_id || "new")}"><div class="fields">${input("name", "Name", 'required maxlength="80"', k.name)}${input("months", "Counts for, in months", 'inputmode="numeric" placeholder="0 is for good"', k.months)}${input("warn", "Point it out before, in days", 'inputmode="numeric"', k.warn)}${input("grace", "Time for a new person, in days", 'inputmode="numeric"', k.grace)}</div>
      <fieldset><legend>Who needs it</legend><div class="ticks">${LEVELS.map(([l, n]) => tick("levels", n, k.levels.includes(l), `value="${l}"`)).join("")}</div></fieldset>
      ${tick("stops", "Without it they may not work", k.stops, k.role === "state" ? "disabled" : "")}${tick("check", "Somebody has to look it up", k.check)}${tick("private", "It is about health: only managers see it", k.private)}${tick("decline", "A person may say no in writing", k.decline)}${tick("active", "We use it", k.active, k.role === "state" ? "disabled" : "")}<label class="field">Why<textarea name="why" rows="2" maxlength="500">${esc(k.why)}</textarea></label><div class="buttons">${doing("Save")}${cancel}</div></form>`;
  return `<div class="title"><div><h1>What is needed</h1><p>A starting list. Which of these you ask for, and which keep somebody from working, is for you and your medical director to say. A lawyer should look at it once.</p></div><div class="buttons">${toggle("new", "Add a kind", "main")}</div></div>${error()}${S.open === "new" ? form({ kind_id: "", name: "", months: 12, warn: 30, grace: 0, levels: ["emt", "aemt", "paramedic"], active: true, why: "" }) : ""}
    <ul class="rows">${d.kinds.map((k) => `<li data-k="${esc(k.kind_id)}"><div class="row"><div><strong${k.active ? "" : ' class="mute"'}>${esc(k.name)}</strong>${k.active ? "" : ` <span class="mute">Not used</span>`}${k.stops && k.active ? ` <span class="late">Stops work</span>` : ""}<small>${k.levels.length ? esc(list(k.levels.map((l) => levelName(l)))) : "Nobody has to"}. ${k.months ? `${plural(k.months, "month")}` : "For good, or until the day on it"}.${k.private ? " Only managers see it." : ""}</small><small>${esc(k.why)}</small></div><button class="link" data-do="open" data-v="need:${esc(k.kind_id)}" aria-expanded="${S.open === "need:" + k.kind_id}" aria-label="Change ${esc(k.name)}">Change</button></div>${S.open === "need:" + k.kind_id ? form(k) : ""}</li>`).join("")}</ul>`;
}

// ---------- a list ----------

function listPage() {
  const f = S.found, d = S.data;
  if (!d?.kinds) return error() || wait;
  const bad = f?.rows.filter((r) => r.problem) || [], same = f?.rows.filter((r) => r.same).length || 0;
  const missing = d.people.filter((p) => !p.states.some((s) => kindOf(s.kind_id).role === "state" && s.paper_id));
  return `<h1>Paste a list</h1><p>Copy five columns from your spreadsheet: name or staff ID, paper, number, issued on, last day. The paper has to be named as under <a href="${link("needs")}">What is needed</a>. A last day alone is enough.</p>${error()}
    ${d.other_parts.dispatch && missing.length ? `<div class="sheet"><p>Dispatch knows the last day of the state's certificate for its crews. ${plural(missing.length, "person has", "people have")} none here.</p><div class="buttons"><button class="plain" data-do="fromdispatch"${S.busy ? " disabled" : ""}>Take those from dispatch</button></div></div>` : ""}
    <form data-do="look" data-k="f-look"><label class="field">The list<textarea name="text" rows="9" required placeholder="Emery Testwood&#9;CPR for health care&#9;&#9;3/15/2026&#9;3/14/2028"></textarea></label><div class="buttons">${doing("See what would happen")}</div></form>
    ${f ? `<section><h2>${plural(f.good, "paper is", "papers are")} good${same ? `, ${same} here already` : ""}${bad.length ? `, ${bad.length} left out` : ""}</h2>${bad.length ? `<table class="stack"><thead><tr><th>Row</th><th>Who</th><th>Why it is left out</th></tr></thead><tbody>${bad.map((r) => `<tr><th scope="row">${r.row}</th><td>${esc(r.name)}</td><td class="long">${esc(r.problem)}</td></tr>`).join("")}</tbody></table>` : ""}${f.good ? `<div class="buttons"><button class="main" data-do="takelist"${S.busy ? " disabled" : ""}>Put ${plural(f.good, "paper")} on file</button></div>` : ""}</section>` : ""}`;
}

// ---------- the record ----------

const DID = { person: "Changed a person", paper: "Put a paper on file", paper_undone: "Took a paper back", credit: "Added class hours", credit_undone: "Took class hours back", checked: "Looked a paper up", kind: "Changed what is needed", file: "Added a scan", import: "Put a list on file", from_dispatch: "Took from dispatch", class: "Planned or changed a class", held: "Said who came to a class", cancelled: "Called a class off" };
function logPage() {
  const l = S.log;
  if (!l) return error() || wait;
  return `<h1>Record of use</h1><p>Who changed what. It cannot be changed or deleted.</p>${error()}<table class="stack"><thead><tr><th>What</th><th>Time</th><th>Who</th></tr></thead><tbody>${l.map((e) => `<tr data-k="${e.seq}"><th scope="row" class="long">${esc(DID[e.what] || e.what)}${e.person ? `: ${esc(e.person)}` : ""}${e.detail && !["held", "cancelled"].includes(e.what) ? `<small>${esc(e.detail)}</small>` : ""}</th><td>${esc(when(e.at))}</td><td>${esc(e.who)}</td></tr>`).join("")}</tbody></table>${l.length && l.length % 200 === 0 ? `<button class="plain" data-do="morelog">Show older</button>` : ""}`;
}

// ---------- drawing and loading ----------

const PAGES = { today: todayPage, everyone: everyonePage, person: personPage, classes: classesPage, gaps: gapsPage, needs: needsPage, list: listPage, log: logPage };
const TITLE = { today: "Today", everyone: "Everyone", person: "A person", classes: "Classes", gaps: "Shifts to look at", needs: "What is needed", list: "Paste a list", log: "Record of use" };

function draw() {
  const app = $("#app");
  if (!S.me) return morph(app, error() || `<p class="wait">Opening…</p>`);
  if (!here()) return morph(app, `<main id="main"><h1>Training</h1>${error()}${S.me.gated ? `<p>Your sign-in does not include this for any agency. Ask your manager.</p>` : `<p>Give the agency that this is for. With dispatch running, agencies come from there.</p><form class="sheet" data-do="agencynew" data-k="f-agency"><div class="fields">${input("agency_id", "Agency ID", 'required maxlength="60"')}${input("name", "Name", 'required maxlength="100"')}${input("timezone", "Time zone", 'required maxlength="60"', "America/Chicago")}</div><div class="buttons">${doing("Start")}</div></form>`}</main>`);
  morph(app, frame(PAGES[S.page]?.() || ""));
  // The page's own rules allow no style written in the text, so lengths are set here.
  for (const e of document.querySelectorAll("[data-wide]")) e.style.width = `${e.dataset.wide}%`;
  const tab = $("nav [aria-current]"), nav = tab?.parentElement;
  if (nav && S.shown !== S.page) { nav.scrollLeft = tab.offsetLeft - nav.offsetLeft - (nav.clientWidth - tab.offsetWidth) / 2; S.shown = S.page; }
}

const all = async () => { const d = await get("/today"); S.stop = d.people.filter((p) => !p.may_work).length; return d; };
const LOAD = {
  today: all, everyone: all, list: all, needs: all,
  person: () => get(`/people/${id(S.arg)}`),
  classes: async () => { const [d, c] = await Promise.all([all(), get("/classes")]); return { ...d, classes: c.classes }; },
  gaps: () => { const [a, z] = S.arg ? S.arg.split("_") : [addDays(today(), -70), addDays(today(), -1)]; return get(`/gaps?from=${id(a)}&to=${id(z)}`); },
  log: async () => { S.log = (await get("/events")).events; return {}; },
};

let turn = 0;
async function load() {
  const mine = ++turn;
  try { const d = await LOAD[S.page](); if (mine === turn) S.data = d; } catch (e) { if (mine === turn) S.error = e.message; }
  if (mine === turn) draw();
}
async function count() { try { await all(); draw(); } catch { /* the page itself says so */ } }

function route() {
  const [a, page, arg] = location.hash.replace(/^#\/?/, "").split("/").map((v) => { try { return decodeURIComponent(v); } catch { return ""; } });
  if (!S.me) return draw();
  const known = S.me.agencies.find((v) => v.agency_id === a) || S.me.agencies[0];
  if (!known) return draw();
  const other = S.agency !== known.agency_id;
  S.agency = known.agency_id;
  if (a !== known.agency_id || !PAGES[page] || (!known.may_manage && ["needs", "list", "log"].includes(page))) { location.replace(link("today")); return; }
  const first = !S.page, moved = S.page !== page || S.arg !== (arg || "") || other;
  Object.assign(S, { page, arg: arg || "", error: "" });
  if (moved) Object.assign(S, { data: null, open: "", typed: {}, found: null });
  draw();
  if (moved && !first) { scrollTo(0, 0); $("#main")?.focus({ preventScroll: true }); }
  document.title = `${TITLE[page]}, training`;
  load();
  if (other && ["person", "gaps", "log"].includes(page)) count();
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
const done = async () => { S.open = ""; S.typed = {}; await load(); if (["person", "gaps"].includes(S.page)) count(); };
const val = (f, n) => f.elements[n]?.value.trim() ?? "";
const ticked = (f, n) => [...f.querySelectorAll(`input[name="${n}"]:checked`)].map((x) => x.value);
const whole = (t) => { if (!/^\d*$/.test(t)) throw new Error("Type a whole number."); return Number(t || 0); };

const clicks = {
  open: (b) => { S.open = S.open === b.dataset.v && !b.dataset.kind ? "" : b.dataset.v; S.error = ""; S.typed = b.dataset.kind ? { kind: b.dataset.kind } : {}; draw(); const f = $("form.sheet"); if (f) { f.scrollIntoView({ block: "nearest" }); f.querySelector("input, select, textarea")?.focus({ preventScroll: true }); } },
  close: () => { S.open = ""; S.error = ""; draw(); },
  print: () => print(),
  checked: (b) => act(async () => { await post(`/papers/${id(b.dataset.id)}/checked`, {}); await done(); }, "Kept, with today's date and your name"),
  calloff: (b) => act(async () => { await post(`/classes/${id(b.dataset.id)}/cancel`, {}); await done(); }, "The class is called off"),
  invite: (b) => { const f = b.closest("form"), gives = ticked(f, "kinds"); for (const x of f.querySelectorAll('input[name="invited"]')) { const p = S.data.people.find((y) => y.staff_id === x.value); x.checked = b.dataset.v === "all" || (b.dataset.v === "need" && p.states.some((s) => gives.includes(s.kind_id) && todo(s) && s.state !== "unchecked")); } },
  fromdispatch: () => { let n = 0; act(async () => { n = (await post("/from-dispatch", {})).papers; await done(); }, () => `${plural(n, "certificate")} on file. Each still has to be looked up`); },
  takelist: () => { let n = 0; act(async () => { n = (await post("/import", { text: S.typed.text, apply: true })).good; S.found = null; $('form[data-do="look"]').reset(); await done(); }, () => `${plural(n, "paper")} on file`); },
  morelog: () => act(async () => { S.log = [...S.log, ...(await get(`/events?before=${S.log.at(-1).seq}`)).events]; }),
};

const forms = {
  agencynew: (f) => act(async () => { await api("POST", "/agencies", { agency_id: val(f, "agency_id"), name: val(f, "name"), timezone: val(f, "timezone") }); await boot(); }),
  person: (f) => act(async () => {
    const p = S.data.person, body = { name: val(f, "name") || p?.name || "", level: val(f, "level"), hired_on: val(f, "hired_on"), birth_date: val(f, "birth_date"), email: val(f, "email"), note: val(f, "note"), way: val(f, "way") || "education", way_done: val(f, "way_done"), active: f.dataset.id ? f.elements.active.checked : true };
    const r = f.dataset.id ? await put(`/people/${id(f.dataset.id)}`, body) : await post("/people", { ...body, staff_id: val(f, "staff_id") });
    await done(); if (!f.dataset.id) location.hash = link("person", r.staff_id);
  }, "Saved"),
  paper: (f) => act(async () => { await post(`/people/${id(S.arg)}/papers`, { kind_id: val(f, "kind_id"), level: val(f, "level"), number: val(f, "number"), from_date: val(f, "from_date"), to_date: val(f, "to_date"), checked_on: f.elements.checked?.checked ? today() : "", declined: !!f.elements.declined?.checked, note: "" }); f.reset(); await done(); }, "On file"),
  credit: (f) => act(async () => { const m = minutesOf(val(f, "time")); if (!m) throw new Error("Type how long it was, such as 2 or 1:30."); await post(`/people/${id(S.arg)}/credits`, { title: val(f, "title"), on_date: val(f, "on_date"), area: val(f, "area"), minutes: m, approval: val(f, "approval") }); f.reset(); await done(); }, "The hours are added"),
  undopaper: (f) => act(async () => { await post(`/papers/${id(f.dataset.id)}/undo`, { why: val(f, "why") }); await done(); }, "Taken back"),
  undocredit: (f) => act(async () => { await post(`/credits/${id(f.dataset.id)}/undo`, { why: val(f, "why") }); await done(); }, "Taken back"),
  scan: (f) => act(async () => { const x = f.elements.scan.files[0]; if (x.size > 10 * 2 ** 20) throw new Error("This file is larger than 10 MB."); await post(`/files/${id(f.dataset.id)}?name=${id(x.name)}`, x); await done(); }, "The scan is kept"),
  class: (f) => act(async () => {
    const areas = {};
    for (const x of f.querySelectorAll('input[name^="area-"]')) if (x.value.trim()) { const m = minutesOf(x.value); if (m === null) throw new Error("Type hours such as 2 or 1:30."); areas[x.name.slice(5)] = m; }
    const lasts = val(f, "lasts") ? minutesOf(val(f, "lasts")) : 0;
    if (lasts === null) throw new Error("Type hours such as 2 or 1:30.");
    const c = S.data.classes.find((x) => x.class_id === f.dataset.id), body = { title: val(f, "title"), on_date: val(f, "on_date"), starts: val(f, "starts"), lasts, place: val(f, "place"), teacher: val(f, "teacher"), approval: val(f, "approval"), kinds: ticked(f, "kinds"), areas, invited: ticked(f, "invited"), note: c?.note || "", version: c?.version || 0 };
    const r = f.dataset.id ? await put(`/classes/${id(f.dataset.id)}`, body) : await post("/classes", body);
    await done(); if (!f.dataset.id) location.hash = link("classes", r.class_id);
  }, "The class is planned"),
  hold: (f) => act(async () => { await post(`/classes/${id(f.dataset.id)}/hold`, { came: ticked(f, "came") }); await done(); }, "Kept. Their cards and hours are on file"),
  need: (f) => act(async () => { const b = { name: val(f, "name"), months: whole(val(f, "months")), warn: whole(val(f, "warn")), grace: whole(val(f, "grace")), levels: ticked(f, "levels"), stops: f.elements.stops.checked, check: f.elements.check.checked, private: f.elements.private.checked, decline: f.elements.decline.checked, active: f.elements.active.checked, why: val(f, "why") }; if (f.dataset.id) await put(`/kinds/${id(f.dataset.id)}`, b); else await post("/kinds", b); await done(); }, "Saved"),
  look: (f) => act(async () => { S.typed.text = f.elements.text.value; S.found = await post("/import", { text: S.typed.text, apply: false }); }),
  span: (f) => { location.hash = link("gaps", `${val(f, "from")}_${val(f, "to")}`); },
};

document.addEventListener("click", (e) => { const b = e.target.closest("button[data-do]"); if (b && clicks[b.dataset.do]) { e.preventDefault(); clicks[b.dataset.do](b); } });
document.addEventListener("submit", (e) => { const f = e.target; e.preventDefault(); if (forms[f.dataset.do]) forms[f.dataset.do](f); });
document.addEventListener("change", (e) => {
  const t = e.target, k = t.dataset.do;
  if (k === "agency") location.hash = `#/${id(t.value)}/today`;
  if (k === "kind") { S.typed.kind = t.value; draw(); }
});
addEventListener("hashchange", route);
setInterval(() => { if (S.page === "today" && !document.hidden && !S.busy && !S.open) load(); }, 60e3);
boot();
