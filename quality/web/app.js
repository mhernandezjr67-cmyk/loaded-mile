import { $, esc, morph, toast } from "./ui.js";
import { clock, dueWords, offset, pct, plural, ready, spark, strip, tickClock, verdict } from "./model.js";

const S = { me: null, agency: "", page: "", arg: "", more: "", base: null, list: null, counts: null, find: { status: "waiting", reason: "", crew: "", q: "" }, review: null, answers: {}, saving: "", months: null, report: null, measure: null, tasks: null, people: null, person: null, log: null, mine: null, call: null, charts: null, set: null, error: "", busy: false, draft: {}, pin: "" };
window.S = S; // for the screen tests

// ---------- talking to the program ----------

async function api(method, path, body) {
  let res;
  try {
    const raw = body instanceof Blob;
    res = await fetch("/api" + path, { method, headers: body !== undefined && !raw ? { "Content-Type": "application/json" } : {}, body: raw || body === undefined ? body : JSON.stringify(body) });
  } catch {
    throw Object.assign(new Error("This program does not answer. Check that it is running."), { code: "away" });
  }
  let out = {};
  try { out = await res.json(); } catch { if (res.ok) throw Object.assign(new Error("The answer was cut off. Try again."), { code: "away" }); }
  if (!res.ok) throw Object.assign(new Error(out.error || `The program answered with error ${res.status}.`), out, { status: res.status });
  return out;
}
const at = (path) => `/agencies/${encodeURIComponent(S.agency)}${path}`;
const person = () => S.me?.agencies.find((a) => a.agency_id === S.agency)?.person;
const director = () => person()?.role === "director";
const link = (...parts) => `#/${[S.agency, ...parts].map(encodeURIComponent).join("/")}`;

// ---------- words ----------

const day = (d) => new Date(d.slice(0, 10) + "T12:00:00").toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric" });
const when = (t) => (t ? new Date(t).toLocaleString("en-US", { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" }) : "");
const month = (m, how = "long") => new Date(m + "-15T12:00:00").toLocaleDateString("en-US", { month: how, year: "numeric" });
const today = () => { const n = new Date(); return `${n.getFullYear()}-${String(n.getMonth() + 1).padStart(2, "0")}-${String(n.getDate()).padStart(2, "0")}`; };
const who = (id) => S.base?.crew[id] || id;
const reason = (code) => ({ missed: "Missed a national measure", random: "Picked by chance", hand: "Picked by a person" })[code] || S.base?.reasons.find((r) => r.code === code)?.title || code;
const STATUS = { waiting: "Waiting", open: "Being reviewed", director: "With the medical director", done: "Finished", "": "Not reviewed" };
const OUTCOME = { good: "Good care", learn: "Something to learn", concern: "A concern", not_needed: "No review needed" };
const ROLE = { director: "Medical director", reviewer: "Reviewer", crew: "Crew member" };
const cap = (s) => s && s[0].toUpperCase() + s.slice(1);

// ---------- frame ----------

function frame(main) {
  const p = person(), c = S.counts || {};
  const item = (page, text, n, need) => `<a href="${link(page)}"${S.page === page ? ' aria-current="page"' : ""}><span>${text}</span>${n ? `<b${need ? ' class="need"' : ""}>${n}</b>` : ""}</a>`;
  const team = p && p.role !== "crew";
  return `<header><a class="brand" href="${link(team ? "reviews" : "mine")}">Quality review</a>
      <div class="who">${S.me.gated && S.me.agencies.length > 1 ? `<label>Agency <select data-do="agency">${S.me.agencies.map((a) => `<option value="${esc(a.agency_id)}"${a.agency_id === S.agency ? " selected" : ""}>${esc(a.name || a.agency_id)}</option>`).join("")}</select></label>` : `<span>${esc(S.me.agencies.find((a) => a.agency_id === S.agency)?.name || S.agency)}</span>`}
      ${p ? `<span>${esc(p.name)}</span>` : ""}${S.me.gated ? "" : `<button class="link" data-do="signout">Sign out</button>`}</div></header>
    <div class="body">${p ? `<nav aria-label="Pages">${team ? item("reviews", "Reviews", (c.waiting || 0) + (director() ? c.director || 0 : 0)) + item("report", "Report") + item("tasks", "Follow-up") + item("charts", "Find a chart") : ""}${p.crew_id ? item("mine", "My calls") : ""}${director() ? item("setup", "Setup") + item("people", "People") + item("log", "Record of use") : ""}</nav>` : ""}
    <main id="main" tabindex="-1">${main}</main></div>
    <footer>Quality records. In Texas they are confidential under Health and Safety Code 773.095. Do not copy them into a chart, a bill or a personnel file.</footer>`;
}

const error = () => (S.error ? `<p class="alert" role="alert">${esc(S.error)}</p>` : "");
const wait = `<p class="wait">Reading…</p>`;

// ---------- signing in ----------

function signInPage() {
  const list = S.me.agencies;
  return `<main id="main" class="door" tabindex="-1"><h1>Quality review</h1><p>For the medical director, reviewers and crews. A billing sign-in does not work here.</p>${error()}
    ${list.length ? `<form data-do="signin">${list.length > 1 ? `<label for="ag">Agency</label><select id="ag" name="agency">${list.map((a) => `<option value="${esc(a.agency_id)}">${esc(a.name || a.agency_id)}</option>`).join("")}</select>` : `<input type="hidden" name="agency" value="${esc(list[0].agency_id)}">`}
    <label for="user">User ID</label><input id="user" name="user" autocomplete="username" autocapitalize="characters" required>
    <label for="pin">PIN</label><input id="pin" name="pin" type="password" autocomplete="current-password" required>
    <button class="main"${S.busy ? " disabled" : ""}>Sign in</button></form>` : `<p>No agency is set up here yet. On the computer that runs this program, add the medical director with <code>quality person</code>.</p>`}</main>`;
}

function startPage() {
  return `<h1>Who is the medical director?</h1><p>Quality work has its own list of people. The medical director comes first and adds everyone else. Give the user ID that they sign in with.</p>${error()}
    <form data-do="start" class="stack"><label for="su">User ID</label><input id="su" name="user" required><label for="sn">Name</label><input id="sn" name="name" required><button class="main">Make them the medical director</button></form>`;
}

// ---------- the queue ----------

function reviewsPage() {
  const f = S.find, c = S.counts || {}, l = S.list;
  const tabs = [["waiting", "Waiting", c.waiting], ["mine", "Mine", c.mine], ["director", "With the medical director", c.director], ["news", "Crew answered", c.news], ["done", "Finished", c.done]];
  const next = (c.waiting || 0) + (director() ? c.director || 0 : 0);
  return `<div class="title"><div><h1>${next ? plural(next, "chart") + " to review" : "Nothing is waiting"}</h1><p>${c.late ? `<span class="need">${plural(c.late, "is", "are")} past the date.</span> ` : ""}${c.mine ? `You have ${plural(c.mine, "review")} open.` : ""}</p></div>${next ? `<button class="main" data-do="next"${S.busy ? " disabled" : ""}>Take the next chart</button>` : ""}</div>${error()}
    <div class="tabs" role="group" aria-label="Show">${tabs.map(([k, t, n]) => `<button data-do="tab" data-v="${k}" aria-pressed="${f.status === k}">${t}${n && k !== "done" ? ` <span>${n}</span>` : ""}</button>`).join("")}</div>
    <div class="sift"><label>Reason <select data-do="sift" data-f="reason"><option value="">Any</option>${[...(S.base?.reasons || []).map((r) => r.code), "missed", "random", "hand"].map((r) => `<option value="${r}"${f.reason === r ? " selected" : ""}>${esc(reason(r))}</option>`).join("")}</select></label>
      <label>Crew <select data-do="sift" data-f="crew"><option value="">Anyone</option>${crewOptions(f.crew)}</select></label>
      <label>Find <input type="search" data-do="find" value="${esc(f.q)}" placeholder="Run number, date or words"></label></div>
    ${!l ? wait : l.reviews.length ? `<ul class="rows">${l.reviews.map(rowHTML).join("")}</ul>${l.more ? `<button class="plain" data-do="more">Show more</button>` : ""}` : `<p class="empty">${f.q || f.reason || f.crew ? "No review fits this search." : { waiting: "No chart is waiting. New ones come in as crews finish their charts.", mine: "You have no review open.", director: "Nothing is with the medical director.", news: "No new answers from crews.", done: "No review is finished yet." }[f.status]}</p>`}`;
}

const crewOptions = (now) => Object.entries(S.base?.crew || {}).sort((a, b) => a[1].localeCompare(b[1])).map(([id, n]) => `<option value="${esc(id)}"${id === now ? " selected" : ""}>${esc(n)}</option>`).join("");

const whyHTML = (list) => `<ul class="why">${list.map((r) => `<li><strong>${esc(reason(r.code))}</strong>${r.detail ? ` ${esc(r.detail)}` : ""}</li>`).join("")}</ul>`;

function rowHTML(r) {
  const end = r.status === "done" ? `<span class="${r.outcome === "good" ? "good" : r.outcome === "not_needed" ? "mute" : "need"}">${OUTCOME[r.outcome]}</span>` : `<span class="${r.late ? "need" : "mute"}">${esc(cap(dueWords(r.due, today())))}</span>`;
  return `<li data-k="${esc(r.trip_id)}"${r.first && r.status !== "done" ? ' class="first"' : ""}><div class="top"><a href="${link("reviews", r.trip_id)}">${esc(r.about)}</a>${end}</div>
    <p class="mute">${esc(day(r.service_date))}, run ${esc(r.run_number)}, ${esc(r.unit)}. ${esc(r.crew.map(who).join(" and "))}${S.find.status === "director" || S.find.status === "waiting" ? "" : `. ${STATUS[r.status]}`}</p>${whyHTML(r.reasons)}${r.news ? `<p class="news">The crew answered.</p>` : ""}${r.changed ? `<p class="news">The chart was changed after it was looked at.</p>` : ""}</li>`;
}

// ---------- one review ----------

function stripHTML(story) {
  const s = strip(story);
  if (!s) return "";
  const off = offset(story.vitals[0]?.at || story.times[0]?.at || story.events[0]?.at);
  const say = s.lanes.map((l) => `${l.name}: ${l.points.map((p) => `${p.text} at ${clock(p.at)}`).join(", ")}`).join(". ");
  return `<figure class="strip"><div class="roll" tabindex="0" role="group" aria-label="The call over time"><svg viewBox="0 0 ${s.wide} ${s.high}" role="img" aria-label="${esc(say || "The times of this call")}">
    ${s.ticks.map((t) => `<line class="grid" x1="${t.x}" x2="${t.x}" y1="50" y2="${s.bottom}"/><text class="tick" x="${t.x}" y="${s.bottom + 17}" text-anchor="middle">${esc(tickClock(t.at, off))}</text>`).join("")}
    ${s.phases.filter((p) => p.text !== "At the patient").map((p) => { const right = p.x > s.wide - 130; return `<line class="phase" x1="${p.x}" x2="${p.x}" y1="6" y2="${s.bottom}"/><text class="phase" x="${p.x + (right ? -5 : 5)}" y="14"${right ? ' text-anchor="end"' : ""}>${esc(p.text)}</text>`; }).join("")}
    ${s.events.map((e) => `<g class="${e.kind}"><title>${esc(clock(e.at))} ${esc(e.text)}</title><path d="M${e.mark} 42 L${e.x} 54 V${s.bottom}"/><circle cx="${e.mark}" cy="33" r="9.5"/><text x="${e.mark}" y="37.5" text-anchor="middle">${e.n}</text></g>`).join("")}
    ${s.lanes.map((l) => `<g class="lane"><line class="base" x1="0" x2="${s.right}" y1="${l.top}" y2="${l.top}"/><text class="name" x="0" y="${l.top + l.high / 2 + 2}">${esc(l.name)}</text><text class="unit" x="0" y="${l.top + l.high / 2 + 17}">${esc(l.unit)}</text>
      ${l.key === "sbp" ? "" : `<polyline points="${l.points.map((p) => `${p.x},${p.y}`).join(" ")}"/>`}
      ${l.points.map((p) => `<g class="point${p.odd ? " odd" : ""}${p.before ? " before" : ""}"><title>${esc(l.name)} ${esc(p.text)} at ${esc(clock(p.at))}${p.before ? ", before this crew" : ""}</title><rect class="hit" x="${p.x - 12}" y="${l.top}" width="24" height="${l.high}"/>${p.low !== null ? `<line class="bar" x1="${p.x}" x2="${p.x}" y1="${p.y}" y2="${p.low}"/>` : `<circle cx="${p.x}" cy="${p.y}" r="4"/>`}${p.show ? `<text x="${p.x + 8}" y="${p.low !== null ? (p.y + p.low) / 2 + 5 : p.y - 5 < l.top + 11 ? p.y + 15 : p.y - 5}">${esc(p.text)}</text>` : ""}</g>`).join("")}</g>`).join("")}
  </svg></div>${s.events.length ? `<figcaption><ol>${s.events.map((e) => `<li><b class="${e.kind}">${e.n}</b><span>${esc(clock(e.at))}</span> ${esc(e.text)}</li>`).join("")}</ol></figcaption>` : ""}</figure>`;
}

const rowValue = (r) => esc(r.time ? clock(r.time) || r.value : r.value);
const rowsHTML = (rows) => (rows.length ? `<dl>${rows.map((r) => `<div><dt>${esc(r.label)}</dt><dd>${rowValue(r)}</dd></div>`).join("")}</dl>` : "");

function chartHTML(view, story) {
  const sec = (n) => view.sections.find((s) => s.name === n);
  const tale = sec("eNarrative")?.rows.map((r) => `<p>${esc(r.value).replace(/\n/g, "<br>")}</p>`).join("");
  return `${stripHTML(story)}<h2>Narrative</h2><div class="tale">${tale || `<p class="mute">There is no narrative.</p>`}</div>
    <h2>The whole chart</h2>${view.sections.filter((s) => s.name !== "eNarrative" && (s.rows.length || s.groups.length)).map((s) => `<details class="sec" data-k="${esc(s.name)}"${S.wide ? " open" : ""}><summary>${esc(s.title)}${s.groups.length > 1 ? ` <span class="mute">${s.groups.length}</span>` : ""}</summary><div>${rowsHTML(s.rows)}${s.groups.map((g) => `<section><h3>${esc(g.title)}${g.time ? ` at ${esc(clock(g.time))}` : ""}</h3>${rowsHTML(g.rows)}</section>`).join("")}${s.blank.length ? `<p class="mute">Marked as not recorded: ${esc(s.blank.join(", "))}.</p>` : ""}</div></details>`).join("")}`;
}

function notesHTML(notes) {
  return notes.length ? `<ul class="notes">${notes.map((n) => `<li class="${n.kind}"><p>${esc(n.body).replace(/\n/g, "<br>")}</p><small>${esc(n.by)}, ${esc(when(n.at))}${{ team: "", crew: ", to the crew", answer: ", from the crew" }[n.kind]}</small></li>`).join("")}</ul>` : "";
}

function taskHTML(t, own) {
  return `<li data-k="${esc(t.task_id)}"><div class="top"><strong>${esc(t.what)}</strong><span class="${t.done_at ? "good" : t.late ? "need" : "mute"}">${t.done_at ? "Done" : esc(cap(dueWords(t.due, today())))}</span></div>
    <p class="mute">${[t.crew_id && !own ? esc(who(t.crew_id)) : "", t.trip_id && S.page !== "reviews" ? (own ? `Run ${esc(t.run_number)}` : `<a href="${link("reviews", t.trip_id)}">Run ${esc(t.run_number)}</a>`) : "", t.done_at ? `${t.done_by ? esc(t.done_by) + ", " : ""}${esc(when(t.done_at))}` : t.made_by ? `From ${esc(t.made_by)}` : ""].filter(Boolean).join(". ")}</p>${t.note ? `<p>${esc(t.note)}</p>` : ""}
    ${!t.done_at && !own ? `<form data-do="taskdone" data-id="${esc(t.task_id)}" class="inline"><input name="note" aria-label="How it went" placeholder="How it went"><button class="plain">Mark as done</button></form>` : ""}</li>`;
}

function taskForm(crew, trip) {
  return `<form data-do="task" class="stack"><label for="tw">What has to be done</label><input id="tw" name="what" required maxlength="500"><label for="tc">Who it is about</label><select id="tc" name="crew"><option value="">Nobody by name</option>${crew ? crew.map((c) => `<option value="${esc(c)}">${esc(who(c))}</option>`).join("") : crewOptions("")}</select><label for="td">By</label><input id="td" name="due" type="date" required value="${esc(new Date(Date.now() + 14 * 864e5).toISOString().slice(0, 10))}"><input type="hidden" name="trip" value="${esc(trip || "")}"><button class="plain">Add the task</button></form>`;
}

function reviewPage() {
  const r = S.review;
  if (!r) return error() || wait;
  const mine = r.mine && r.status === "open", done = r.status === "done", a = S.answers;
  const qs = done || !mine ? (r.answers.length ? r.answers.map((x) => ({ id: x.id, text: x.text })) : r.questions) : r.questions;
  const state = ready(r.questions, a);
  const head = done ? `<p class="big ${r.outcome === "good" ? "good" : r.outcome === "not_needed" ? "" : "need"}">${OUTCOME[r.outcome]}</p><p class="mute">${esc(r.done_by)}, ${esc(when(r.done_at))}</p>` : "";
  const actions = r.own ? `<p class="alert">You were on this call, so somebody else has to review it.</p>`
    : mine ? "" : done ? (director() || r.person_id === person()?.person_id ? `<button class="plain" data-do="open">Open this review again</button>` : "")
    : r.status === "open" ? `<p class="alert">Somebody else is reviewing this chart.</p>${director() ? `<button class="plain" data-do="open">Take it over</button>` : ""}`
    : r.status === "director" && !director() ? `<p class="alert">This one is with the medical director.</p>` : `<button class="main" data-do="open">Review this chart</button>`;
  const q = (x, i) => {
    const v = a[x.id] || {};
    return mine ? `<fieldset data-k="${esc(x.id)}"><legend>${esc(x.text)}</legend><div class="yn">${[["yes", "Yes"], ["no", "No"], ["na", "Does not apply"]].map(([k, t]) => `<label><input type="radio" name="q-${i}" value="${k}" data-do="answer" data-id="${esc(x.id)}"${v.answer === k ? " checked" : ""}><span>${t}</span></label>`).join("")}</div>${v.answer === "no" || v.note ? `<label class="hide" for="n-${i}">What you saw</label><textarea id="n-${i}" rows="2" data-do="note" data-id="${esc(x.id)}" placeholder="What you saw">${esc(v.note || "")}</textarea>` : ""}</fieldset>`
      : `<div class="said"><p>${esc(x.text)}</p><p><strong class="${v.answer === "no" ? "need" : ""}">${{ yes: "Yes", no: "No", na: "Does not apply" }[v.answer] || "Not answered"}</strong>${v.note ? ` ${esc(v.note)}` : ""}</p></div>`;
  };
  const told = r.notes.some((n) => n.kind === "crew") || r.tasks.length;
  return `<p><a href="${link("reviews")}">All reviews</a></p><div class="title"><div><h1>${esc(r.about)}</h1><p>${esc(day(r.service_date))}, run ${esc(r.run_number)}, ${esc(r.unit)}. ${esc(r.crew.map(who).join(" and "))}.</p></div></div>${error()}
    ${r.changes.length ? `<div class="alert"><p><strong>The chart was changed after it was looked at.</strong></p><ul>${r.changes.slice(0, 12).map((c) => `<li>${esc(c)}</li>`).join("")}</ul>${r.changes.length > 12 ? `<p>And ${r.changes.length - 12} more.</p>` : ""}</div>` : ""}
    <div class="two"><article>${chartHTML(r.chart, r.story)}</article>
    <aside aria-label="The review">${head}<h2>Why it is here</h2>${whyHTML(r.reasons)}
      ${r.measures.length ? `<details class="sec"><summary>National measures <span class="mute">${r.measures.filter((m) => m.met).length} of ${r.measures.length} met</span></summary><ul class="ms">${r.measures.map((m) => `<li><b class="${m.met ? "good" : "need"}">${m.met ? "Met" : "Not met"}</b> ${esc(S.base?.measures.find((x) => x.id === m.id)?.title || m.id)}. <span class="mute">${esc(m.why)}</span></li>`).join("")}</ul></details>` : ""}
      ${actions}
      ${mine || r.answers.length ? `<h2>Questions</h2><div class="qs">${qs.map(q).join("")}</div>${mine ? `<p class="mute" role="status">${esc(S.saving)}</p>` : ""}` : ""}
      <h2>Messages</h2>${notesHTML(r.notes)}${r.own ? "" : `<form data-do="note-new" class="stack"><label for="nb" class="hide">Message</label><textarea id="nb" name="body" rows="3" placeholder="Write a message"></textarea><div class="buttons"><button class="plain" name="to" value="crew">Send to the crew</button><button class="plain" name="to" value="team">Keep for the team</button></div><p class="mute">The crew sees that it comes from a reviewer or the medical director, not your name. They do not see the answers above.</p></form>`}
      ${r.tasks.length ? `<h2>Follow-up</h2><ul class="rows">${r.tasks.map((t) => taskHTML(t)).join("")}</ul>` : ""}
      ${r.own ? "" : `<details class="sec"><summary>Add a follow-up task</summary><div>${taskForm(r.crew, r.trip_id)}</div></details>`}
      ${mine ? `<div class="finish"><h2>Finish</h2>${state.ok ? "" : `<p class="mute">${state.open ? `${plural(state.open, "question is", "questions are")} still open.` : `Say what you saw for each No.`}</p>`}
        <div class="buttons"><button class="main" data-do="finish" data-v="good"${state.ok ? "" : " disabled"}>Good care</button><button class="plain" data-do="finish" data-v="learn"${state.ok && told ? "" : " disabled"}>Something to learn</button>${director() ? `<button class="plain" data-do="finish" data-v="concern"${state.ok && told ? "" : " disabled"}>A concern</button>` : ""}</div>
        ${state.ok && !told ? `<p class="mute">For anything but good care, write to the crew or add a task first, so that it reaches somebody.</p>` : ""}
        ${director() ? "" : `<form data-do="sendup" class="stack"><label for="su">For the medical director</label><textarea id="su" name="note" rows="2" placeholder="What they should look at"></textarea><button class="plain">Send to the medical director</button></form>`}
        <details class="sec"><summary>No review needed, or not now</summary><div><form data-do="notneeded" class="stack"><label for="nn">Why this chart needs no review</label><input id="nn" name="note"><button class="plain">Finish without a review</button></form><button class="plain" data-do="putback">Put it back for somebody else</button></div></details></div>` : ""}
    </aside></div>`;
}

// ---------- the report ----------

function sparkHTML(l, months) {
  const s = spark(l.months, l.goal);
  return `<svg class="spark" viewBox="0 0 ${s.wide} ${s.high}" role="img" aria-label="${esc(l.months.map((m, i) => (m.of ? `${month(months[i], "short")} ${m.met} of ${m.of}` : "")).filter(Boolean).join(", "))}">${s.goal !== null ? `<line class="goal" x1="0" x2="${s.wide}" y1="${s.goal}" y2="${s.goal}"/>` : ""}${s.lines.map((p) => `<polyline points="${p}"/>`).join("")}${s.dots.map((d) => `<g><title>${esc(month(months[d.i]))}: ${d.met} of ${d.of}, ${pct(d.met / d.of)}</title><rect class="hit" x="${d.x - 7}" y="0" width="14" height="${s.high}"/><circle cx="${d.x}" cy="${d.y}" r="${d.i === months.length - 1 ? 4.5 : 2}"${d.i === months.length - 1 ? ' class="now"' : ""}/></g>`).join("")}</svg>`;
}

function reportPage() {
  const r = S.report, ms = S.months;
  if (!ms) return error() || wait;
  if (!ms.length) return `<h1>Report</h1><p>There are no charts yet. They come in when crews finish them, or read a file under <a href="${link("charts")}">Find a chart</a>.</p>`;
  if (S.more) return measurePage();
  const v = r?.reviews;
  return `<div class="title"><div><h1>${esc(month(S.arg))}</h1><p>${r ? `${esc(r.agency)}. ${plural(r.charts.at(-1), "finished chart")}.` : ""}</p></div><div class="buttons noprint"><label>Month <select data-do="month">${ms.map((m) => `<option value="${m}"${m === S.arg ? " selected" : ""}>${esc(month(m))}</option>`).join("")}</select></label><button class="plain" data-do="print">Print</button><a class="plain" href="/api${at(`/report?month=${S.arg}&as=csv`)}" download>Save as a table</a></div></div>${error()}
    ${!r ? wait : `<section><h2>Reviews of this month's calls</h2><p class="facts">${plural(v.made, "chart was", "charts were")} picked, and ${v.done.toLocaleString()} ${v.done === 1 ? "is" : "are"} finished. ${v.outcomes.good ? `${v.outcomes.good.toLocaleString()} showed good care. ` : ""}${v.outcomes.learn ? `${v.outcomes.learn.toLocaleString()} had something to learn. ` : ""}${v.outcomes.concern ? `${v.outcomes.concern} raised a concern. ` : ""}${v.letters ? `The crews of ${plural(v.letters, "call")} got a message. ` : ""}${v.days !== null ? `Half were finished within ${plural(Math.max(1, Math.round(v.days)), "day")} of the call. ` : ""}${r.open_tasks ? `${plural(r.open_tasks, "follow-up task is", "follow-up tasks are")} open${r.late_tasks ? `, ${r.late_tasks} past the date` : ""}.` : ""}</p>
      ${v.answered_no.length ? `<table><thead><tr><th>Question answered with No</th><th class="n">Charts</th></tr></thead><tbody>${v.answered_no.map((q) => `<tr><td>${esc(q.text)}</td><td class="n">${q.no} of ${q.of}</td></tr>`).join("")}</tbody></table>` : ""}</section>
    <section><h2>National measures</h2><p class="mute noprint">The range says how far the true share may lie from the number, because a month has few charts. The line is the last 13 months. A dashed line is the goal.</p>
      <table class="report"><thead><tr><th>Measure</th><th class="n">This month</th><th class="n">Range</th><th>13 months</th><th>What it says</th></tr></thead><tbody>${r.measures.map((l) => { const w = verdict(l); return `<tr data-k="${l.id}"><td><a href="${link("report", S.arg, l.id)}">${esc(l.title)}</a><small>${l.id}</small></td><td class="n">${l.of ? `<b>${pct(l.met / l.of)}</b><small>${l.met.toLocaleString()} of ${l.of.toLocaleString()}</small>` : "–"}</td><td class="n">${l.of ? `${Math.round(l.low * 100)}–${pct(l.high)}` : ""}</td><td>${l.months.some((m) => m.of) ? sparkHTML(l, r.months) : ""}</td><td class="${w.tone}">${esc(w.text)}</td></tr>`; }).join("")}</tbody></table></section>
    <section><h2>Why charts were picked</h2><table><thead><tr><th>Reason</th><th class="n">Charts</th></tr></thead><tbody>${Object.entries(r.reasons).sort((a, b) => b[1] - a[1]).map(([k, n]) => `<tr><td>${esc(reason(k))}</td><td class="n">${n}</td></tr>`).join("")}</tbody></table></section>`}`;
}

function measurePage() {
  const l = S.report?.measures.find((x) => x.id === S.more), d = S.measure;
  if (!l) return error() || wait;
  const w = verdict(l);
  return `<p><a href="${link("report", S.arg)}">${esc(month(S.arg))}</a></p><h1>${esc(l.title)}</h1><p class="lead">${esc(l.asks)}</p>${error()}
    <p class="big">${l.of ? `${pct(l.met / l.of)} <span class="mute">${l.met} of ${plural(l.of, l.unit.replace(/s$/, ""))} in ${esc(month(S.arg))}</span>` : "No charts this month"}</p><p class="${w.tone}">${esc(w.text)}.</p>
    <p class="facts">${l.of ? `The true share is likely between ${pct(l.low)} and ${pct(l.high)}. ` : ""}${l.usual.of ? `The twelve months before: ${pct(l.usual.met / l.usual.of)}, ${l.usual.met} of ${l.usual.of}. ` : ""}${l.adult.of && l.child.of ? `Adults ${l.adult.met} of ${l.adult.of}, children ${l.child.met} of ${l.child.of}.` : ""}</p>
    ${bigHTML(l, S.report.months)}
    ${l.missing.length ? `<p class="mute">The measure also looks at ${esc(l.missing.join(", "))}. No chart in these 13 months has ${l.missing.length === 1 ? "it" : "them"} filled in, so it may count too few charts or miss some care.</p>` : ""}
    ${!d ? wait : `<section><h2>Charts that did not meet it</h2>${d.missed.length ? `<div class="roll" tabindex="0" role="group" aria-label="Charts that did not meet it"><table><thead><tr><th>Call</th><th>What was found</th><th>Review</th></tr></thead><tbody>${d.missed.map((m) => `<tr><td>${m.review ? `<a href="${link("reviews", m.trip_id)}">${esc(m.about)}</a>` : esc(m.about)}<small>${esc(day(m.service_date))}, run ${esc(m.run_number)}</small></td><td>${esc(m.why)}</td><td>${m.review ? STATUS[m.review] : `<button class="link" data-do="pick" data-id="${esc(m.trip_id)}" data-why="${esc(l.title)}: ${esc(m.why)}">Review it</button>`}</td></tr>`).join("")}</tbody></table></div>` : `<p>None in ${esc(month(S.arg))}.</p>`}</section>
    ${d.crew ? `<section><h2>By crew member, 12 months</h2><p class="mute">Both people on a call share its result. A mark means that the difference from everyone else is too large to be chance. It does not say why. Only the medical director sees this table, and each crew member sees their own line.</p><div class="roll" tabindex="0" role="group" aria-label="By crew member"><table><thead><tr><th>Name</th><th class="n">Met</th><th class="n">Share</th><th class="n">Range</th><th></th></tr></thead><tbody>${d.crew.map((c) => `<tr><td>${esc(c.name)}</td><td class="n">${c.met} of ${c.of}</td><td class="n">${c.of >= 10 ? pct(c.met / c.of) : ""}</td><td class="n">${c.of >= 10 ? `${Math.round(c.low * 100)}–${pct(c.high)}` : "too few"}</td><td class="${c.signal === "down" ? "need" : "good"}">${{ down: "Lower than the others", up: "Higher than the others" }[c.signal] || ""}</td></tr>`).join("")}</tbody></table></div></section>` : ""}`}`;
}

function bigHTML(l, months) {
  const wide = 760, high = 190, s = spark(l.months, l.goal, wide - 70, high - 40), x = (n) => n + 50;
  return `<figure class="big-trend"><svg viewBox="0 0 ${wide} ${high}" role="img" aria-label="${esc(months.map((m, i) => `${month(m, "short")} ${l.months[i].met} of ${l.months[i].of}`).join(", "))}">
    ${[0, 50, 100].map((v) => { const y = 5 + (1 - v / 100) * (high - 50); return `<line class="grid" x1="50" x2="${wide - 14}" y1="${y}" y2="${y}"/><text class="tick" x="42" y="${y + 5}" text-anchor="end">${v}%</text>`; }).join("")}
    ${s.goal !== null ? `<line class="goal" x1="50" x2="${wide - 14}" y1="${s.goal}" y2="${s.goal}"/><text class="tick" x="${wide - 14}" y="${s.goal + 17}" text-anchor="end">goal ${l.goal}%</text>` : ""}
    ${s.lines.map((p) => `<polyline points="${p.split(" ").map((q) => { const [a, b] = q.split(","); return `${x(+a)},${b}`; }).join(" ")}"/>`).join("")}
    ${s.dots.map((d) => `<g><title>${esc(month(months[d.i]))}: ${d.met} of ${d.of}, ${pct(d.met / d.of)}</title><rect class="hit" x="${x(d.x) - 25}" y="0" width="50" height="${high - 34}"/><circle cx="${x(d.x)}" cy="${d.y}" r="4.5"/></g>`).join("")}
    ${months.map((m, i) => (i % 2 === 0 ? `<text class="tick" x="${x(6 + (i * (wide - 82)) / (months.length - 1))}" y="${high - 18}" text-anchor="middle">${esc(new Date(m + "-15T12:00:00").toLocaleDateString("en-US", { month: "short" }))}</text>` : "")).join("")}
    ${months.map((m, i) => `<text class="tick" x="${x(6 + (i * (wide - 82)) / (months.length - 1))}" y="${high - 2}" text-anchor="middle">${l.months[i].of ? `of ${l.months[i].of}` : ""}</text>`).join("")}
  </svg></figure>`;
}

// ---------- the smaller pages ----------

function tasksPage() {
  if (!S.tasks) return error() || wait;
  const open = S.tasks.filter((t) => !t.done_at), done = S.tasks.filter((t) => t.done_at);
  return `<h1>Follow-up</h1>${error()}${open.length ? `<ul class="rows">${open.map((t) => taskHTML(t)).join("")}</ul>` : `<p>Nothing is open.</p>`}
    <details class="sec"><summary>Add a task that belongs to no chart</summary><div>${taskForm(null, "")}</div></details>
    ${done.length ? `<h2>Done</h2><ul class="rows">${done.slice(0, 100).map((t) => taskHTML(t)).join("")}</ul>` : ""}`;
}

function chartsPage() {
  const l = S.charts;
  return `<h1>Find a chart</h1><p>Every finished chart is here without the patient's name, address or birth date.</p>${error()}
    <div class="sift"><label>Find <input type="search" data-do="findchart" value="${esc(S.draft.chartq || "")}" placeholder="Run number, date or words"></label><label>Crew <select data-do="chartcrew"><option value="">Anyone</option>${crewOptions(S.draft.chartcrew)}</select></label></div>
    ${!l ? wait : l.charts.length ? `<table><thead><tr><th>Call</th><th>Crew</th><th>Review</th></tr></thead><tbody>${l.charts.map((c) => `<tr data-k="${esc(c.trip_id)}"><td>${c.review ? `<a href="${link("reviews", c.trip_id)}">${esc(c.about)}</a>` : esc(c.about)}<small>${esc(day(c.service_date))}, run ${esc(c.run_number)}</small></td><td>${esc(c.crew.map(who).join(", "))}</td><td>${c.review ? STATUS[c.review] : S.draft.pick === c.trip_id ? `<form data-do="pickform" data-id="${esc(c.trip_id)}" class="inline"><input name="why" aria-label="Why it should be reviewed" placeholder="Why it should be reviewed" required><button class="plain">Add to reviews</button></form>` : `<button class="link" data-do="pickask" data-id="${esc(c.trip_id)}">Review it</button>`}</td></tr>`).join("")}</tbody></table>${l.more ? `<button class="plain" data-do="morecharts">Show more</button>` : ""}` : `<p>No chart fits this search.</p>`}
    <section><h2>Charts from other software</h2><p>Any program that can write NEMSIS 3.5 care reports works. The patient's identity is taken out before anything is kept.</p><label class="file plain">Read a NEMSIS file<input type="file" accept=".xml,application/xml,text/xml" data-do="file"></label></section>`;
}

function minePage() {
  if (S.arg) return callPage();
  const m = S.mine;
  if (!m) return error() || wait;
  return `<h1>My calls</h1><p>Messages about calls you were on. They are here to help you and your partner on the next one.</p>${error()}
    ${m.letters.length ? `<ul class="rows">${m.letters.map((l) => `<li data-k="${esc(l.trip_id)}"${l.new ? ' class="first"' : ""}><div class="top"><a href="${link("mine", l.trip_id)}">${esc(l.about)}</a><span class="mute">${esc(day(l.service_date))}</span></div>${l.new ? `<p class="news">New message</p>` : ""}<p>${esc(l.notes.filter((n) => n.kind === "crew").at(-1).body)}</p></li>`).join("")}</ul>` : `<p class="empty">No messages yet.</p>`}
    ${m.tasks.length ? `<h2>Follow-up</h2><ul class="rows">${m.tasks.map((t) => taskHTML(t, true)).join("")}</ul>` : ""}
    ${m.numbers.length ? `<section><h2>Your last 12 months</h2><p class="mute">Only you and the medical director see your numbers. You share each result with your partner on that call.</p><table><thead><tr><th>Measure</th><th class="n">You</th><th class="n">Everyone</th></tr></thead><tbody>${m.numbers.map((n) => `<tr><td>${esc(n.title)}</td><td class="n">${n.of >= 10 ? `<b>${pct(n.met / n.of)}</b>` : ""}<small>${n.met} of ${n.of}</small></td><td class="n">${pct(n.all.met / n.all.of)}</td></tr>`).join("")}</tbody></table></section>` : ""}`;
}

function callPage() {
  const c = S.call;
  if (!c) return error() || wait;
  return `<p><a href="${link("mine")}">My calls</a></p><h1>${esc(c.about)}</h1><p>${esc(day(c.service_date))}, run ${esc(c.run_number)}.</p>${error()}<div class="two"><article>${chartHTML(c.chart, c.story)}</article><aside aria-label="Messages"><h2>Messages</h2>${notesHTML(c.notes)}<form data-do="reply" class="stack"><label for="rb">Your answer</label><textarea id="rb" name="body" rows="4"></textarea><button class="main">Send</button></form></aside></div>`;
}

function setupPage() {
  const s = S.set;
  if (!s) return error() || wait;
  const g = (id) => s.goals[id] || "";
  return `<h1>Setup</h1><p>These decide which charts come to a person from now on. Charts already picked stay.</p>${error()}
    ${S.base.charting.connected ? `<p class="${S.base.charting.error ? "note" : "mute"}">${S.base.charting.error ? `Charting does not answer: ${esc(S.base.charting.error)}` : S.base.charting.read_at ? `Charts were last read ${esc(when(S.base.charting.read_at))}.` : "Charts have not been read yet."}</p>` : `<p class="mute">Charting is not connected. Charts come from files only.</p>`}
    <form data-do="setup"><section><h2>Charts to pick</h2><table class="rules"><thead><tr><th>Reason</th><th>Pick</th><th>Of 100 such charts</th><th>Ahead of others</th></tr></thead><tbody>${S.base.reasons.map((r) => { const v = s.rules[r.code]; return `<tr><td><strong id="r-${r.code}">${esc(r.title)}</strong><small>${esc(r.hint)}</small></td><td><input type="checkbox" name="on-${r.code}" aria-label="Pick: ${esc(r.title)}"${v.on ? " checked" : ""}></td><td><input type="number" name="share-${r.code}" min="1" max="100" value="${v.share}" aria-label="How many of 100: ${esc(r.title)}"></td><td><input type="checkbox" name="first-${r.code}" aria-label="Ahead of others: ${esc(r.title)}"${v.first ? " checked" : ""}></td></tr>`; }).join("")}</tbody></table></section>
    <section><h2>By chance</h2><div class="nums"><label>Of every 100 charts <input type="number" name="random" min="0" max="100" value="${s.random}"></label><label>At least, for each crew member a month <input type="number" name="least" min="0" max="50" value="${s.least}"></label><label>Days to finish a review <input type="number" name="days" min="1" max="365" value="${s.days}"></label><label>Days for those ahead of others <input type="number" name="first_days" min="1" max="365" value="${s.first_days}"></label></div></section>
    <section><h2>National measures</h2><table class="rules"><thead><tr><th>Measure</th><th>Pick a chart that misses it</th><th>Goal in percent</th></tr></thead><tbody>${S.base.measures.map((m) => `<tr><td><strong>${esc(m.title)}</strong><small>${m.id}</small></td><td><input type="checkbox" name="missed-${m.id}" aria-label="Pick a chart that misses: ${esc(m.title)}"${s.missed.includes(m.id) ? " checked" : ""}></td><td><input type="number" name="goal-${m.id}" min="1" max="100" value="${g(m.id)}" aria-label="Goal: ${esc(m.title)}"></td></tr>`).join("")}</tbody></table></section>
    <section><h2>Questions for every review</h2><ol class="edit">${s.questions.map((q, i) => `<li data-k="${esc(q.id)}"><input name="q-${esc(q.id)}" value="${esc(q.text)}" maxlength="300" aria-label="Question ${i + 1}"><button type="button" class="plain" data-do="dropq" data-id="${esc(q.id)}" aria-label="Remove question ${i + 1}">Remove</button></li>`).join("")}</ol><button type="button" class="plain" data-do="addq">Add a question</button></section>
    <div class="buttons"><button class="main">Save the setup</button></div></form>`;
}

function peoplePage() {
  const l = S.people;
  if (!l) return error() || wait;
  const p = S.person;
  return `<h1>People</h1><p>Only the people on this list can open quality work. Billers and managers are not on it unless you add them.</p>${error()}
    <div class="roll" tabindex="0" role="group" aria-label="People"><table><thead><tr><th>Name</th><th>User ID</th><th>Part</th><th>Crew number</th><th></th></tr></thead><tbody>${l.people.map((x) => `<tr data-k="${esc(x.person_id)}"${x.active ? "" : ' class="mute"'}><td>${esc(x.name)}</td><td>${esc(x.user_id)}</td><td>${x.active ? ROLE[x.role] : "No access"}</td><td>${esc(x.crew_id)}</td><td><button class="link" data-do="editperson" data-id="${esc(x.person_id)}" aria-label="Change ${esc(x.name)}">Change</button></td></tr>`).join("")}</tbody></table></div>
    ${p ? `<form data-do="person" class="stack box" data-k="form"><h2>${p.person_id ? `Change ${esc(p.name)}` : "Add a person"}</h2><label for="pn">Name</label><input id="pn" name="name" value="${esc(p.name || "")}" required><label for="pu">User ID</label><input id="pu" name="user_id" value="${esc(p.user_id || "")}" required>
      <label for="pr">Part</label><select id="pr" name="role">${Object.entries(ROLE).map(([k, t]) => `<option value="${k}"${p.role === k ? " selected" : ""}>${t}</option>`).join("")}</select><label for="pc">Crew number on the charts</label><input id="pc" name="crew_id" value="${esc(p.crew_id || "")}" list="crewlist"><datalist id="crewlist">${Object.entries(S.base.crew).map(([id, n]) => `<option value="${esc(id)}">${esc(n)}</option>`).join("")}</datalist><p class="mute">A crew member sees messages about calls with this number. A reviewer with a number cannot review their own calls.</p>
      ${l.gated ? "" : `<label for="pp">${p.person_id ? "New PIN, if it has to change" : "PIN"}</label><input id="pp" name="pin" type="password" autocomplete="new-password" minlength="6"${p.person_id ? "" : " required"}>`}
      ${p.person_id ? `<label class="tick"><input type="checkbox" name="active"${p.active ? " checked" : ""}> May use this program</label>` : ""}<div class="buttons"><button class="main">Save</button><button type="button" class="plain" data-do="noperson">Cancel</button></div></form>` : `<p><button class="main" data-do="newperson">Add a person</button></p>`}`;
}

const DID = { looked: "looked at the chart", opened: "took the review", put_back: "put the review back", saved: "saved answers", finished: "finished the review", sent_up: "sent it to the medical director", wrote_team: "wrote a note for the team", wrote_crew: "wrote to the crew", answered: "answered", picked: "picked the chart for review", task_made: "added a task", task_done: "marked a task as done", signed_in: "signed in", settings: "changed the setup", person_added: "added a person", person_changed: "changed a person", file_read: "read a file", report_saved: "saved the report", left_out: "left out a chart that could not be read" };

function logPage() {
  const l = S.log;
  if (!l) return error() || wait;
  return `<h1>Record of use</h1><p>Who looked at what, and who changed what. It cannot be changed or deleted.</p>${error()}<table><thead><tr><th>Time</th><th>Who</th><th>What</th><th>Chart</th></tr></thead><tbody>${l.map((e) => `<tr data-k="${e.seq}"><td>${esc(when(e.at))}</td><td>${esc(e.by)}</td><td>${esc(cap(DID[e.what] || e.what))}${e.what === "finished" ? `: ${esc((OUTCOME[e.detail?.outcome] || "").toLowerCase())}` : ""}${e.what.startsWith("person_") ? ` ${esc(e.detail?.person?.name || "")}` : ""}${e.what === "left_out" ? `: ${esc(e.detail || "")}` : ""}</td><td>${e.trip_id ? `<a href="${link("reviews", e.trip_id)}">${esc(e.run_number || e.trip_id)}</a>` : ""}</td></tr>`).join("")}</tbody></table>${l.length % 200 === 0 && l.length ? `<button class="plain" data-do="morelog">Show older</button>` : ""}`;
}

// ---------- drawing and loading ----------

const PAGES = { reviews: () => (S.arg ? reviewPage() : reviewsPage()), report: reportPage, tasks: tasksPage, charts: chartsPage, mine: minePage, setup: setupPage, people: peoplePage, log: logPage };

function draw() {
  const app = $("#app");
  if (!S.me) return morph(app, error() || `<p class="wait">Opening…</p>`);
  if (!S.me.gated && !S.me.signed_in) return morph(app, signInPage());
  const here = S.me.agencies.find((a) => a.agency_id === S.agency);
  if (!here) return morph(app, `<main id="main" class="door"><h1>Quality review</h1><p>You are not on a quality team. Ask your medical director to add you${S.me.user_id ? `, with the user ID ${esc(S.me.user_id)}` : ""}.</p></main>`);
  const main = here.person ? PAGES[S.page]?.() : here.may_start ? startPage() : `<h1>Quality review</h1><p>You are not on this agency's quality team.</p>`;
  morph(app, frame(main || ""));
}

async function load() {
  const p = person();
  if (!p) return;
  const team = p.role !== "crew", page = S.page, arg = S.arg;
  const still = () => page === S.page && arg === S.arg;
  try {
    if (team && !S.base) S.base = await api("GET", at("/settings"));
    if (page === "reviews" && !arg) await list(0);
    else if (page === "reviews") {
      const r = await api("GET", at(`/reviews/${encodeURIComponent(arg)}`));
      if (!still()) return;
      S.review = r;
      S.answers = Object.fromEntries(r.answers.map((a) => [a.id, { answer: a.answer, note: a.note }]));
      S.saving = "";
      if (!S.counts) S.counts = (await api("GET", at("/reviews?status=mine"))).counts;
    } else if (page === "report") {
      S.months ||= (await api("GET", at("/months"))).months;
      if (!arg) { if (S.months.length) location.replace(link("report", S.months[0])); return; }
      if (S.report?.month !== arg) { S.report = null; draw(); S.report = await api("GET", at(`/report?month=${encodeURIComponent(arg)}`)); }
      if (S.more) { const id = S.more; S.measure = null; draw(); const m = await api("GET", at(`/measures/${encodeURIComponent(id)}?month=${encodeURIComponent(arg)}`)); if (S.more === id) S.measure = m; }
    } else if (page === "tasks") S.tasks = (await api("GET", at("/tasks"))).tasks;
    else if (page === "charts") await charts(0);
    else if (page === "mine" && arg) S.call = await api("GET", at(`/mine/${encodeURIComponent(arg)}`));
    else if (page === "mine") S.mine = await api("GET", at("/mine"));
    else if (page === "setup") { S.base = await api("GET", at("/settings")); S.set = structuredClone(S.base.settings); }
    else if (page === "people") S.people = await api("GET", at("/people"));
    else if (page === "log") S.log = (await api("GET", at("/events"))).events;
  } catch (e) { if (still()) fail(e); }
  draw();
}

function fail(e) {
  if (e.code === "sign_in") { S.me.signed_in = false; S.error = "Your sign-in has ended. Sign in again."; boot(true); return; }
  S.error = e.message;
}

let turn = 0;
async function list(from) {
  const f = S.find, mine = ++turn;
  const out = await api("GET", at(`/reviews?${new URLSearchParams({ status: f.status, reason: f.reason, crew: f.crew, q: f.q, from })}`));
  if (mine !== turn) return;
  if (from) out.reviews = [...S.list.reviews, ...out.reviews];
  S.list = out; S.counts = out.counts;
}

async function charts(from) {
  const mine = ++turn, out = await api("GET", at(`/charts?${new URLSearchParams({ q: S.draft.chartq || "", crew: S.draft.chartcrew || "", from })}`));
  if (mine !== turn) return;
  if (from) out.charts = [...S.charts.charts, ...out.charts];
  S.charts = out;
}

function route() {
  const [a, page, arg, more] = location.hash.replace(/^#\/?/, "").split("/").map((x) => { try { return decodeURIComponent(x); } catch { return ""; } });
  if (!S.me || (!S.me.gated && !S.me.signed_in)) return draw();
  const known = S.me.agencies.find((x) => x.agency_id === a) || S.me.agencies.find((x) => x.person) || S.me.agencies[0];
  if (!known) return draw();
  if (S.agency !== known.agency_id) Object.assign(S, { agency: known.agency_id, base: null, months: null, report: null, counts: null, list: null });
  const home = known.person?.role === "crew" ? "mine" : "reviews";
  if (a !== known.agency_id || !PAGES[page]) { location.replace(link(home)); return; }
  const first = !S.page, moved = S.page !== page || S.arg !== (arg || "") || S.more !== (more || "");
  Object.assign(S, { page, arg: arg || "", more: more || "", error: "" });
  if (moved) { S.review = S.call = S.measure = null; S.draft = {}; S.person = null; if (page !== "report") S.report = null; }
  draw();
  if (moved && !first) { scrollTo(0, 0); $("#main")?.focus({ preventScroll: true }); }
  document.title = `${{ reviews: "Reviews", report: "Report", tasks: "Follow-up", charts: "Find a chart", mine: "My calls", setup: "Setup", people: "People", log: "Record of use" }[page]}, quality review`;
  load();
}

async function boot(keep) {
  const said = S.error;
  try { S.me = await api("GET", "/me"); S.error = keep ? said : ""; } catch (e) { S.error = e.message; setTimeout(boot, 3000); }
  if (S.me && (S.me.gated || S.me.signed_in)) route(); else draw();
}

// ---------- doing ----------

async function act(f, said) {
  if (S.busy) return;
  S.busy = true; S.error = "";
  try { await f(); if (said) toast(said); } catch (e) { fail(e); if (e.code !== "sign_in") $("#main")?.scrollIntoView({ block: "start" }); } finally { S.busy = false; }
  draw();
}

let timer = 0, saver = Promise.resolve();
function save(soon) {
  clearTimeout(timer);
  S.saving = "Saving…";
  const trip = S.arg;
  const go = () => (saver = saver.then(async () => {
    const r = S.review;
    if (!r || r.trip_id !== trip || !r.mine) return;
    const answers = r.questions.map((q) => ({ id: q.id, text: q.text, answer: S.answers[q.id]?.answer || "", note: S.answers[q.id]?.note || "" })), sent = JSON.stringify(answers);
    if (S.sent === trip + sent) { S.saving = "Saved"; draw(); return; }
    try {
      r.edits = (await api("PUT", at(`/reviews/${encodeURIComponent(trip)}/answers`), { edits: r.edits, answers })).edits;
      r.answers = answers; S.sent = trip + sent; S.saving = "Saved";
    } catch (e) {
      if (e.code === "changed") { r.edits = e.edits; S.answers = Object.fromEntries(e.answers.map((a) => [a.id, { answer: a.answer, note: a.note }])); S.saving = e.message; } else if (e.code === "away") { S.saving = "Not saved. This program does not answer. Trying again."; timer = setTimeout(go, 3000); } else { S.saving = "Not saved. " + e.message; }
    }
    draw();
  }));
  if (soon) return go();
  timer = setTimeout(go, 700);
}
const settle = async () => { await save(true); if (S.saving !== "Saved") throw new Error(S.saving); };

const post = (path, body) => api("POST", at(path), body);
const rev = (what, body) => post(`/reviews/${encodeURIComponent(S.arg)}/${what}`, body);

const clicks = {
  signout: () => act(async () => { await api("POST", "/sign-out", {}); Object.assign(S, { me: null, agency: "", page: "", base: null, review: null, list: null, counts: null, report: null, mine: null, call: null }); location.hash = ""; await boot(); }),
  next: () => act(async () => { const { trip_id } = await post("/reviews/next", {}); location.hash = link("reviews", trip_id); }),
  tab: (b) => { S.find.status = b.dataset.v; S.list = null; draw(); load(); },
  more: () => act(() => list(S.list.reviews.length)),
  morecharts: () => act(() => charts(S.charts.charts.length)),
  morelog: () => act(async () => { S.log = [...S.log, ...(await api("GET", at(`/events?before=${S.log.at(-1).seq}`))).events]; }),
  open: () => act(async () => { await rev("open", {}); await load(); }),
  putback: () => act(async () => { await settle(); await rev("put-back", {}); location.hash = link("reviews"); }, "Put back"),
  finish: (b) => act(async () => { await settle(); await rev("finish", { outcome: b.dataset.v, note: "" }); location.hash = link("reviews"); }, "Finished"),
  print: () => window.print(),
  pick: (b) => act(async () => { await post(`/charts/${encodeURIComponent(b.dataset.id)}/review`, { why: b.dataset.why.slice(0, 300) }); location.hash = link("reviews", b.dataset.id); }),
  pickask: (b) => { S.draft.pick = b.dataset.id; draw(); $("form[data-do=pickform] input")?.focus(); },
  newperson: () => { S.person = { role: "reviewer" }; draw(); $("#pn").focus(); },
  editperson: (b) => { S.person = { ...S.people.people.find((p) => p.person_id === b.dataset.id) }; draw(); $("#pn").focus(); },
  noperson: () => { S.person = null; S.error = ""; draw(); },
  addq: () => { readSetup(); S.set.questions.push({ id: "", text: "" }); S.set.questions.at(-1).id = "Q-" + crypto.randomUUID().slice(0, 13).toUpperCase(); draw(); $(".edit li:last-child input").focus(); },
  dropq: (b) => { readSetup(); S.set.questions = S.set.questions.filter((q) => q.id !== b.dataset.id); draw(); },
};

function readSetup() {
  const f = $("form[data-do=setup]"), s = S.set, v = (n) => Number(f.elements[n].value);
  for (const r of S.base.reasons) s.rules[r.code] = { on: f.elements["on-" + r.code].checked, share: v("share-" + r.code), first: f.elements["first-" + r.code].checked };
  for (const k of ["random", "least", "days", "first_days"]) s[k] = v(k);
  s.missed = S.base.measures.filter((m) => f.elements["missed-" + m.id].checked).map((m) => m.id);
  s.goals = Object.fromEntries(S.base.measures.map((m) => [m.id, v("goal-" + m.id)]).filter((x) => x[1]));
  for (const q of s.questions) q.text = f.elements["q-" + q.id].value;
}

const forms = {
  signin: (f) => act(async () => { await api("POST", "/sign-in", { agency_id: f.agency.value, user_id: f.user.value, pin: f.pin.value }); f.reset(); S.agency = ""; await boot(); }),
  start: (f) => act(async () => { await post("/start", { user_id: f.user.value, name: f.name.value }); await boot(); }),
  "note-new": (f, to) => act(async () => { await rev("notes", { kind: to, body: f.body.value }); f.reset(); const keep = S.answers; await load(); S.answers = { ...S.answers, ...keep }; }, to === "crew" ? "Sent to the crew" : "Kept for the team"),
  reply: (f) => act(async () => { await post(`/mine/${encodeURIComponent(S.arg)}/reply`, { body: f.body.value }); f.reset(); await load(); }, "Sent"),
  sendup: (f) => act(async () => { await settle(); await rev("send-up", { note: f.note.value }); location.hash = link("reviews"); }, "Sent to the medical director"),
  notneeded: (f) => act(async () => { await settle(); await rev("finish", { outcome: "not_needed", note: f.note.value }); location.hash = link("reviews"); }, "Finished"),
  task: (f) => act(async () => { await post("/tasks", { trip_id: f.trip.value, crew_id: f.crew.value, what: f.what.value, due: f.due.value }); f.reset(); const keep = S.answers; await load(); S.answers = { ...S.answers, ...keep }; }, "Task added"),
  taskdone: (f) => act(async () => { await post(`/tasks/${encodeURIComponent(f.dataset.id)}/done`, { note: f.note.value }); const keep = S.answers; await load(); if (S.page === "reviews") S.answers = { ...S.answers, ...keep }; }, "Done"),
  pickform: (f) => act(async () => { await post(`/charts/${encodeURIComponent(f.dataset.id)}/review`, { why: f.why.value }); S.draft.pick = ""; location.hash = link("reviews", f.dataset.id); }),
  setup: () => act(async () => { readSetup(); await api("PUT", at("/settings"), { version: S.base.version, settings: S.set }); await load(); }, "Saved"),
  person: (f) => act(async () => {
    const p = S.person, body = { user_id: f.user_id.value, name: f.elements.name.value, role: f.role.value, crew_id: f.crew_id.value, active: f.active ? f.active.checked : true, pin: f.pin?.value || "" };
    await api(p.person_id ? "PUT" : "POST", at("/people" + (p.person_id ? "/" + encodeURIComponent(p.person_id) : "")), body);
    S.person = null; await load();
  }, "Saved"),
};

document.addEventListener("click", (e) => { const b = e.target.closest("button[data-do], a[data-do]"); if (b && clicks[b.dataset.do]) { e.preventDefault(); clicks[b.dataset.do](b); } });
document.addEventListener("submit", (e) => { const f = e.target; if (forms[f.dataset.do]) { e.preventDefault(); forms[f.dataset.do](f, e.submitter?.value); } });

let finder = 0;
document.addEventListener("input", (e) => {
  const t = e.target, k = t.dataset.do;
  if (k === "find") { S.find.q = t.value; clearTimeout(finder); finder = setTimeout(load, 250); }
  if (k === "findchart") { S.draft.chartq = t.value; clearTimeout(finder); finder = setTimeout(load, 250); }
  if (k === "note") { S.answers[t.dataset.id] = { ...S.answers[t.dataset.id], note: t.value }; save(); const b = ready(S.review.questions, S.answers); for (const x of document.querySelectorAll('[data-do="finish"]')) if (x.dataset.v === "good") x.disabled = !b.ok; }
});
document.addEventListener("change", (e) => {
  const t = e.target, k = t.dataset.do;
  if (k === "answer") { S.answers[t.dataset.id] = { ...S.answers[t.dataset.id], answer: t.value }; save(); draw(); }
  if (k === "note") draw();
  if (k === "sift") { S.find[t.dataset.f] = t.value; load(); }
  if (k === "chartcrew") { S.draft.chartcrew = t.value; load(); }
  if (k === "month") location.hash = link("report", t.value);
  if (k === "agency") location.hash = `#/${encodeURIComponent(t.value)}`;
  if (k === "file" && t.files[0]) { const f = t.files[0]; t.value = ""; act(async () => { const r = await post("/files", f); toast(`${plural(r.new, "new chart")}, ${r.changed} changed, ${r.same} already here, ${r.reviews} to review.`); await load(); }); }
});
addEventListener("hashchange", route);
addEventListener("beforeprint", () => { S.wide = true; draw(); });
addEventListener("afterprint", () => { S.wide = false; draw(); });
setInterval(() => { if (S.page === "reviews" && !S.arg && person() && !document.hidden && !S.busy) list(0).then(draw, () => {}); }, 60e3);
boot();
