import { $, esc, morph, toast } from "./ui.js";
import { SECTIONS, filled, get, headline, listOf, plural, prune, put, say, strip, title, val, withAttr, withVal, words } from "./model.js";
import { fields, questions } from "./form.js";

const S = { me: null, dict: null, agency: null, page: "", arg: "", view: null, missing: null, problems: [], rec: null, version: 0, was: "", setup: null, all: false, open: new Set(), sift: {}, cities: new Map(), files: null, file: null, places: null, form: null, history: null, busy: "", error: "", import: null, filter: "" };
window.S = S; // for the screen tests

// ---------- talking to the program ----------

async function api(method, path, body) {
  let res;
  try {
    res = await fetch("/api" + path, { method, headers: body !== undefined && !(body instanceof Blob) ? { "Content-Type": "application/json" } : {}, body: body instanceof Blob ? body : body === undefined ? undefined : JSON.stringify(body) });
  } catch {
    throw Object.assign(new Error("This program does not answer. Check that it is running."), { code: "away" });
  }
  let out = {};
  try { out = await res.json(); } catch { /* said below */ }
  if (!res.ok) throw Object.assign(new Error(out.error || `The program answered with error ${res.status}.`), out);
  return out;
}
const at = (path) => `/agencies/${encodeURIComponent(S.agency)}${path}`;
const may = (what) => S.me.agencies.find((a) => a.agency_id === S.agency)?.may[what];

// ---------- words ----------

const day = (d) => new Date(d + (d.length === 10 ? "T12:00:00" : "")).toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric" });
const when = (t) => (t ? new Date(t).toLocaleString("en-US", { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" }) : "");
const month = (m) => new Date(m + "-15T12:00:00").toLocaleDateString("en-US", { month: "long", year: "numeric" });
const STATUS = { waiting: "In line", sending: "Sending", pending: "The state is working on it", accepted: "Accepted", already: "The state has it", partly: "Partly accepted", refused: "Refused", held: "Not sent", too_big: "Too large", lost: "Lost track of it", replaced: "Replaced by a newer one", not_ready: "Not ready" };
const GOOD = ["accepted", "already"], NEED = ["refused", "held", "too_big", "lost", "partly"];
const tone = (s) => (GOOD.includes(s) ? "good" : NEED.includes(s) || s === "not_ready" ? "need" : "quiet");
const daysLeft = (n) => (n < 0 ? `${plural(-n, "day")} late` : n === 0 ? "due today" : `${plural(n, "day")} left`);

// ---------- frame ----------

function frame(main) {
  const link = (page, text, tag = "") => `<a href="#/${esc(S.agency)}/${page}"${S.page + (S.arg ? "/" + S.arg : "") === page || S.page === page && page !== "data" ? ' aria-current="page"' : ""}><span>${esc(text)}</span>${tag}</a>`;
  const bad = (sec) => {
    const list = S.problems.filter((p) => p.path === sec || p.path.startsWith(sec + "/")), e = list.filter((p) => p.level === "error").length;
    return e ? `<b class="tag bad" title="errors">${e}</b>` : list.length ? `<b class="tag note" title="to look at">${list.length}</b>` : "";
  };
  const work = may("work");
  return `<header><a class="brand" href="#/${esc(S.agency)}/sending">State reporting</a>
    ${S.me.agencies.length > 1 ? `<label class="who">Agency <select data-do="agency">${S.me.agencies.map((a) => `<option value="${esc(a.agency_id)}"${a.agency_id === S.agency ? " selected" : ""}>${esc(a.name || a.agency_id)}</option>`).join("")}</select></label>` : `<span class="who">${esc(S.me.agencies[0]?.name || S.agency)}</span>`}</header>
  <div class="body"><nav aria-label="Pages">
    ${link("sending", "Sending")}${link("files", "Everything sent")}${link("places", "Where to send")}
    ${work ? `<h2>The agency's data</h2>${link("data", "Overview")}${Object.entries(SECTIONS).map(([k, v]) => link("data/" + k, v[0], bad(k))).join("")}${link("history", "Changes")}` : ""}
  </nav><main id="main" tabindex="-1">${main}</main></div>${S.rec && dirty() ? saveBar() : ""}${lists()}`;
}

function lists() {
  if (!S.dict) return "";
  const need = new Set(listOf(get(S.rec || {}, ["dAgency", "dAgency.AgencyServiceGroup"])).map((g) => g?.["dAgency.05"]).filter(Boolean));
  const c = Object.entries(S.dict.counties);
  return [...need].map((s) => `<datalist id="counties-${esc(s)}">${c.filter((x) => x[0].startsWith(s)).map((x) => `<option value="${esc(x[1])}">`).join("")}</datalist>`).join("")
    + (S.arg === "dLocation" || S.arg === "dFacility" ? `<datalist id="counties-all">${c.map((x) => `<option value="${esc(x[1] + ", " + S.dict.states[x[0].slice(0, 2)])}">`).join("")}</datalist>` : "") + `<datalist id="cities"></datalist>`;
}

// ---------- sending ----------

function stripHTML(p) {
  if (!p.send_charts) return "";
  const s = strip(p, S.view.today), h = (n) => (100 * n) / s.top;
  const label = `The last ${p.days_allowed} days: ${plural(s.cols.reduce((a, c) => a + c.there, 0), "chart")} with the state, ${s.cols.reduce((a, c) => a + c.going, 0)} on the way, ${s.cols.reduce((a, c) => a + c.stuck, 0)} waiting for a person.`;
  return `<figure class="strip" role="img" aria-label="${esc(label)}"><div class="cols">${s.cols.map((c) => {
    const n = c.there + c.going + c.stuck;
    return `<i${c.left <= 14 ? ' class="near"' : ""} title="${esc(day(c.date))}: ${n ? [c.there && c.there + " with the state", c.going && c.going + " on the way", c.stuck && c.stuck + " waiting for a person"].filter(Boolean).join(", ") : "no charts"}. ${esc(daysLeft(c.left))}.">${c.stuck ? `<b class="stuck" data-h="${h(c.stuck)}"></b>` : ""}${c.going ? `<b class="going" data-h="${h(c.going)}"></b>` : ""}${c.there ? `<b class="there" data-h="${h(c.there)}"></b>` : ""}</i>`;
  }).join("")}</div><figcaption><span>${esc(day(s.cols[0].date))}<br><small>deadline today</small></span><span class="key"><span><b class="there"></b>with the state</span><span><b class="going"></b>on the way</span><span><b class="stuck"></b>needs a person</span></span><span class="right">${esc(day(s.cols.at(-1).date))}<br><small>${esc(daysLeft(s.cols.at(-1).left))}</small></span></figcaption></figure>`;
}

function placeHTML(p) {
  const n = p.counts, there = (n.accepted || 0) + (n.already || 0);
  const lines = [];
  if (!p.active) lines.push(`<p class="mute">Switched off.</p>`);
  if (p.stopped) lines.push(`<div class="alert"><p><strong>Nothing is being sent.</strong> ${esc(p.stopped)}</p><p>Correct the sign-in under <a href="#/${esc(S.agency)}/places/${esc(p.place_id)}">Where to send</a>, or start again if it is right.</p>${may("work") ? `<button class="main" data-do="resume" data-id="${esc(p.place_id)}">Start sending again</button>` : ""}</div>`);
  else if (p.trouble && p.active) lines.push(`<p class="note">${esc(p.trouble[0].toUpperCase() + p.trouble.slice(1))}. Since ${esc(when(p.trouble_since))}. The next try is ${p.rest_until ? "at " + esc(new Date(p.rest_until).toLocaleTimeString("en-US", { hour: "numeric", minute: "2-digit" })) : "soon"}.</p>`);
  if (p.active && p.send_agency_data && !p.agency_known) lines.push(`<p class="note">Charts wait until this state has accepted the agency's own data.</p>`);
  if (p.months_without_runs.length) lines.push(`<div class="months"><p>No runs in these months. A state that asks for it wants to hear that too. Tell it on its own web page, then mark it here.</p>${p.months_without_runs.map((m) => `<button class="plain" data-do="month" data-id="${esc(p.place_id)}" data-m="${m}">${esc(month(m))}: reported</button>`).join("")}</div>`);
  return `<section class="place" data-k="${esc(p.place_id)}"><h2>${esc(p.name)}</h2><p class="mute">${there ? plural(there, "chart") + " with the state" : "No charts with the state yet"}${p.last_ok ? `. It last answered ${esc(when(p.last_ok))}` : ""}.</p>${lines.join("")}${stripHTML(p)}</section>`;
}

const fieldName = (f) => (S.dict.names[f] ? `${S.dict.names[f]}` : f);
function messagesHTML(list, more = 0, most = 6) {
  const order = { error: 0, note: 1, warning: 2 }, l = [...list].sort((a, b) => order[a.level] - order[b.level]);
  const row = (m) => `<li class="${m.level}">${m.fields?.length ? `<strong>${esc([...new Set(m.fields.map(fieldName))].slice(0, 4).join(", "))}</strong> ` : ""}${esc(m.text)}</li>`;
  return l.length ? `<ul class="said">${l.slice(0, most).map(row).join("")}</ul>${l.length > most ? `<details><summary>${plural(l.length - most + more, "more message")}</summary><ul class="said">${l.slice(most).map(row).join("")}</ul></details>` : ""}` : "";
}

function fileName(x) { return x.kind === "agency" ? "The agency's data" : `Chart ${esc(x.subject)}`; }

function sendingPage() {
  const o = S.view;
  const [h, sub] = headline(o);
  const place = Object.fromEntries(o.places.map((p) => [p.place_id, p.name]));
  const soon = o.due.filter((d) => d.status !== "not_ready" && !NEED.includes(d.status)), notReady = o.due.filter((d) => d.status === "not_ready");
  return `<div class="lead"><h1>${esc(h)}</h1><p>${esc(sub)}</p>${o.home_only ? `<p class="mute">This copy sends only to a made-up state on this computer.</p>` : ""}${!o.places.length && may("manage") ? `<p><a class="main" href="#/${esc(S.agency)}/places/new">Add where to send</a></p>` : ""}</div>
    ${o.places.map(placeHTML).join("")}
    ${o.attention.length ? `<section><h2>Needs a person</h2><ul class="rows">${o.attention.slice(0, S.allRows ? 200 : 6).map((x) => `<li data-k="${x.send_id}"><div class="top"><a href="#/${esc(S.agency)}/files/${x.send_id}">${fileName(x)}</a><span class="${tone(x.status)}">${esc(STATUS[x.status])}</span><span class="mute">${x.service_date ? esc(day(x.service_date)) : ""}${o.places.length > 1 ? " " + esc(place[x.place_id]) : ""}</span></div>${x.status === "refused" && x.messages.length ? "" : `<p>${esc(x.said)}</p>`}${messagesHTML(x.messages, x.more_messages, 4)}</li>`).join("")}</ul>${o.attention.length > 6 && !S.allRows ? `<button class="plain" data-do="allrows">Show all ${o.attention.length}</button>` : ""}</section>` : ""}
    ${notReady.length ? `<section><h2>Finished, but not settled</h2><ul class="rows">${notReady.map((d) => `<li><div class="top"><strong>Chart ${esc(d.trip_id)}</strong><span class="mute">${esc(day(d.service_date))}, ${esc(daysLeft(d.days_left))}</span></div><p>${esc(d.why)}</p></li>`).join("")}</ul></section>` : ""}
    ${soon.length ? `<section><h2>Close to the deadline</h2><table><thead><tr><th>Chart</th><th>Trip date</th><th>Time left</th><th>Now</th></tr></thead><tbody>${soon.map((d) => `<tr><td>${d.send_id ? `<a href="#/${esc(S.agency)}/files/${d.send_id}">${esc(d.trip_id)}</a>` : esc(d.trip_id)}</td><td>${esc(day(d.service_date))}</td><td${d.days_left < 0 ? ' class="need"' : ""}>${esc(daysLeft(d.days_left))}</td><td>${esc(STATUS[d.status] || d.status)}</td></tr>`).join("")}</tbody></table></section>` : ""}
    ${S.missing?.runs?.length ? `<section><h2>Runs with no finished chart</h2><p>Dispatch sent a crew, and no finished chart has come. A state wants every run, also one with no patient.</p><table><thead><tr><th>Trip</th><th>Date</th><th>Vehicle</th><th>Ended as</th></tr></thead><tbody>${S.missing.runs.slice(0, 50).map((r) => `<tr><td>${esc(r.trip_id)}</td><td>${esc(day(r.service_date))}</td><td>${esc(r.vehicle_name || "")}</td><td>${esc(r.status)}</td></tr>`).join("")}</tbody></table>${S.missing.runs.length + S.missing.more > 50 ? `<p class="mute">${plural(S.missing.runs.length + S.missing.more - 50, "more run")}.</p>` : ""}</section>` : ""}
    ${S.missing?.error ? `<p class="mute">${esc(S.missing.error)}</p>` : ""}`;
}

function filesPage() {
  const f = S.files;
  const tabs = [["", "All"], ["waiting,sending,pending", "On the way"], ["accepted,already", "With the state"], ["refused,held,too_big,lost,partly", "Need a person"]];
  return `<h1>Everything sent</h1><div class="tabs" role="group" aria-label="Show">${tabs.map(([k, t]) => `<button data-do="filter" data-f="${k}" aria-pressed="${S.filter === k}">${t}</button>`).join("")}<input type="search" data-do="find" placeholder="Trip number" aria-label="Find a trip number" value="${esc(S.find || "")}"></div>
    ${!f ? `<p class="wait">Reading…</p>` : f.sends.length ? `<table><thead><tr><th>File</th><th>Trip date</th><th>Now</th><th>Sent</th></tr></thead><tbody>${f.sends.map((x) => `<tr data-k="${x.send_id}"><td><a href="#/${esc(S.agency)}/files/${x.send_id}">${fileName(x)}</a></td><td>${x.service_date ? esc(day(x.service_date)) : ""}</td><td class="${tone(x.status)}">${esc(STATUS[x.status])}</td><td>${esc(when(x.sent_at))}</td></tr>`).join("")}</tbody></table>${f.more ? `<button class="plain" data-do="older">Show older</button>` : ""}` : `<p>${S.find ? "No trip with this number." : "Nothing here."}</p>`}`;
}

function filePage() {
  const f = S.file;
  if (!f) return `<p class="wait">Reading…</p>`;
  const x = f.send;
  return `<p><a href="#/${esc(S.agency)}/files">Everything sent</a></p><h1>${fileName(x)}</h1>
    <p class="big ${tone(x.status)}">${esc(STATUS[x.status])}</p><p>${esc(x.said)}</p>${messagesHTML(x.messages, x.more_messages, 40)}
    ${NEED.includes(x.status) && may("work") ? `<p><button class="main" data-do="again" data-id="${x.send_id}">Send it again as it is</button></p><p class="mute">${x.kind === "chart" ? "A corrected chart goes out by itself. There is no need to press this after a correction." : "Corrected data goes out by itself."}</p>` : ""}
    <dl>${x.service_date ? `<dt>Trip date</dt><dd>${esc(day(x.service_date))}</dd>` : ""}<dt>Version</dt><dd>${x.version}</dd>${x.receipt ? `<dt>State's receipt</dt><dd>${esc(x.receipt)}</dd>` : ""}${x.code !== null ? `<dt>State's code</dt><dd>${x.code}</dd>` : ""}<dt>Checked before sending</dt><dd>${esc(x.checked || "not yet")}</dd>${x.bytes ? `<dt>Size</dt><dd>${Math.ceil(x.bytes / 1024)} KB</dd>` : ""}</dl>
    ${f.requests.length ? `<h2>Every request</h2><table><thead><tr><th>Time</th><th>Asked</th><th>Answer</th></tr></thead><tbody>${f.requests.map((r) => `<tr><td>${esc(when(r.at))}</td><td>${r.what === "SubmitData" ? "Sent the file" : "Asked for the result"}</td><td>${r.code !== null ? r.code + ": " : ""}${esc(r.result)}</td></tr>`).join("")}</tbody></table>` : ""}`;
}

// ---------- where to send ----------

function placesPage() {
  if (!S.places) return `<p class="wait">Reading…</p>`;
  if (S.arg) return placeForm();
  return `<h1>Where to send</h1>${S.places.places.length ? `<ul class="rows">${S.places.places.map((p) => `<li><div class="top"><a href="#/${esc(S.agency)}/places/${esc(p.place_id)}">${esc(p.name)}</a><span class="${p.active && !p.stopped ? "good" : "quiet"}">${p.active ? (p.stopped ? "Stopped" : "On") : "Off"}</span></div><p class="mute">${esc(p.url)}</p></li>`).join("")}</ul>` : `<p>This agency reports nowhere yet.</p>`}
    ${may("manage") ? `<p><a class="main" href="#/${esc(S.agency)}/places/new">Add where to send</a></p>` : ""}
    <section><h2>What this state asks for</h2>${S.setup ? `<p>${esc(S.dict.states[S.setup.state])}'s setup file is loaded${S.setup.effective ? `, in force from ${esc(day(S.setup.effective.slice(0, 10)))}` : ""}. It asks for ${plural(S.setup.fields.length, "agency field")} and has ${plural(S.setup.questions.length, "question")} of its own.</p>` : `<p>A state can publish a setup file (StateDataSet) that says which fields it wants, what each license level may do, and its own questions. With it, the forms here mark what the state asks for.</p>`}
    ${may("manage") ? `<label class="file">${S.setup ? "Load a newer file" : "Load the state's file"}<input type="file" accept=".xml" data-do="setup"></label>` : ""}</section>`;
}

const FRESH = { state: "48", name: "", url: "https://", username: "", organization: "", schema_version: "3.5.1", active: true, send_charts: true, send_agency_data: true, from_date: new Date().toISOString().slice(0, 8) + "01", days_allowed: 90, report_empty_months: true };
function placeForm() {
  const f = S.form;
  if (!f) return `<p>There is no such place. <a href="#/${esc(S.agency)}/places">Where to send</a></p>`;
  const e = S.formError || {}, no = may("manage") ? "" : " disabled";
  const row = (k, label, input, help = "") => `<div class="field${e.field === k ? " wrong" : ""}"><div class="ask"><label for="p-${k}">${label}</label></div><div class="reply">${input}${help ? `<p class="mute">${help}</p>` : ""}${e.field === k ? `<p class="bad">${esc(e.message)}</p>` : ""}</div></div>`;
  const inp = (k, more = "") => `<input id="p-${k}" data-do="pf" data-f="${k}" value="${esc(f[k])}" ${more}${no}>`;
  const box = (k, label) => `<label class="check"><input type="checkbox" data-do="pf" data-f="${k}"${f[k] ? " checked" : ""}${no}><span>${label}</span></label>`;
  return `<p><a href="#/${esc(S.agency)}/places">Where to send</a></p><h1>${S.arg === "new" ? "Add where to send" : esc(f.name || "Where to send")}</h1>
    ${row("state", "State", `<select id="p-state" class="small" data-do="pf" data-f="state"${no}>${Object.entries(S.dict.states).sort((a, b) => a[1].localeCompare(b[1])).map((s) => `<option value="${s[0]}"${s[0] === f.state ? " selected" : ""}>${s[1]}</option>`).join("")}</select>`)}
    ${row("name", "Name to show here", inp("name", 'placeholder="Texas EMS registry"'))}
    ${row("url", "Address of the state's service", inp("url", 'spellcheck="false"'), "The state gives this. It is the NEMSIS web service, not the web page for people.")}
    ${row("username", "User name", inp("username", 'autocomplete="off" spellcheck="false"'))}
    ${row("password", "Password", `<input id="p-password" type="password" data-do="pf" data-f="password" value="${esc(f.password || "")}" autocomplete="new-password" placeholder="${f.has_password ? "Leave blank to keep the one there is" : ""}"${no}>`, "It is locked with a key kept outside the database, and is never shown again.")}
    ${row("organization", "Organization", inp("organization"), "How the state knows this agency. In Texas it is the six-digit DSHS ID.")}
    ${row("additional_info", "Additional information", `<input id="p-additional_info" data-do="pf" data-f="additional_info" value="${esc(f.additional_info || "")}" placeholder="${f.has_additional_info ? "Leave blank to keep what there is" : ""}" autocomplete="off"${no}>`, "Only if the state gave something for it. Texas gives a token.")}
    ${row("schema_version", "Version the state asks for", `<select id="p-schema_version" class="small" data-do="pf" data-f="schema_version"${no}>${["3.5.1", "3.5.0"].map((v) => `<option${v === f.schema_version ? " selected" : ""}>${v}</option>`).join("")}</select>`, "Files are written in 3.5.1.")}
    ${row("from_date", "First trip date to send", inp("from_date", 'type="date"'))}
    ${row("days_allowed", "Days allowed after a trip", inp("days_allowed", 'type="number" min="1" max="3650" class="small"'), "Texas allows 90.")}
    <div class="field"><div class="ask"><span>What to send</span></div><div class="reply">${box("active", "Sending is on")}${box("send_agency_data", "The agency's own data, first and whenever it changes")}${box("send_charts", "Every finished chart, and every correction")}${box("report_empty_months", "Remind me to report months with no runs. Texas asks for this")}</div></div>
    ${e.message && !e.field ? `<p class="bad">${esc(e.message)}</p>` : ""}
    ${may("manage") ? `<p class="buttons"><button class="main" data-do="saveplace">Save</button>${S.arg !== "new" ? `<button class="plain" data-do="tryplace">Try the sign-in</button>` : ""}</p>${S.tried ? `<p class="${S.tried.ok ? "good" : "bad"}">${S.tried.ok ? `It works. ${S.tried.limit_kb ? `The largest file it takes is ${S.tried.limit_kb.toLocaleString("en-US")} KB.` : ""}` : esc(S.tried.said)}</p>` : `<p class="mute">Trying the sign-in sends nothing about a patient.</p>`}` : ""}`;
}

// ---------- the agency's data ----------

const dirty = () => JSON.stringify(prune(S.rec)) !== S.was;
const find = (() => { let m; return (n) => { if (!m) { m = new Map(); const walk = (d) => { m.set(d.name, d); (d.kids || []).forEach(walk); }; S.dict.sections.forEach(walk); } return m.get(n); }; })();
const ctx = () => ({ dict: S.dict, problems: S.problems, wants: new Set(S.setup?.fields || []), all: S.all, open: S.open, find, rec: S.rec, cities: S.cities, sift: S.sift });

function saveBar() {
  const e = S.problems.filter((p) => p.level === "error").length;
  return `<div class="save" role="region" aria-label="Unsaved changes"><p>${S.saveError ? `<strong>${esc(S.saveError)}</strong>` : `Unsaved changes. ${e ? `${plural(e, "error")} left, so it will not be sent yet.` : "It goes to the state by itself after you save."}`}</p><button class="plain" data-do="undo">Put it back</button><button class="main" data-do="save"${S.busy === "save" ? " disabled" : ""}>Save</button></div>`;
}

function dataPage() {
  if (!S.rec) return `<p class="wait">Reading…</p>`;
  if (S.arg) return sectionPage();
  const e = S.problems.filter((p) => p.level === "error"), w = S.problems.length - e.length;
  const row = (p) => { const s = p.path.split("/")[0]; return `<li class="${p.level}"><a href="#/${esc(S.agency)}/data/${esc(SECTIONS[s] ? s : "dAgency")}" data-do="goto" data-path="${esc(p.path)}">${esc(find(p.field) ? title(find(p.field)) : p.title)}</a> ${esc(p.message)}</li>`; };
  return `<h1>The agency's data</h1><p>What the agency tells the state about itself. ${S.version ? `Version ${S.version}.` : "Nothing is saved yet."} ${!S.problems.length ? "It passes every check." : e.length ? `${plural(e.length, "error")} must be corrected before it can be sent.` : `It can be sent. ${plural(w, "thing")} to look at.`}</p>
    ${S.import ? importHTML() : ""}
    ${S.problems.length ? `<ul class="said list">${S.problems.slice(0, 60).map(row).join("")}</ul>${S.problems.length > 60 ? `<p class="mute">${S.problems.length - 60} more.</p>` : ""}` : ""}
    <h2>Faster ways to fill it in</h2><div class="ways">
      ${S.me.dispatch || S.me.charting ? `<div><button class="plain" data-do="fill">Add what dispatch and charting know</button><p class="mute">People, vehicles, stations, hospitals and call signs that are not here yet. You check them before saving.</p></div>` : ""}
      <div><label class="file">Read a file from another program<input type="file" accept=".xml" data-do="import"></label><p class="mute">A NEMSIS 3 agency file (DEMDataSet), such as one exported from the program used before.</p></div>
      <div><a class="plain" href="/api${at("/record/file")}" download>Download the file the state gets</a><p class="mute">The saved version, as NEMSIS 3.5.1.</p></div></div>`;
}

function importHTML() {
  const im = S.import;
  return `<div class="alert"><p><strong>${im.agencies.length === 1 ? "One agency in this file" : `${im.agencies.length} agencies in this file. Choose this one`}</strong></p><p>It takes the place of everything filled in here. Nothing is saved until you press Save.</p>${im.left_out.length ? `<p class="bad">${plural(im.left_out.length, "part")} of the file could not be placed and would be left out: ${esc(im.left_out.slice(0, 3).join(", "))}.</p>` : ""}<p class="buttons">${im.agencies.map((a, i) => `<button class="plain" data-do="useimport" data-i="${i}">Use ${esc(a.name || a.agency_number || "it")}${a.problems.length ? ` (${plural(a.problems.length, "thing")} to look at)` : ""}</button>`).join("")}<button class="plain" data-do="noimport">Leave it</button></p></div>`;
}

function sectionPage() {
  const [h, sub] = SECTIONS[S.arg] || ["", ""], c = ctx();
  const def = S.dict.sections.find((s) => s.name === S.arg);
  if (!def) return `<p>There is no such page.</p>`;
  if (S.arg === "dCustomResults") {
    return `<h1>${esc(h)}</h1><p>${esc(sub)}</p>${S.setup?.questions.length ? questions(c, S.setup) : `<p>${S.setup ? "This state has none for agencies." : `They come with the state's setup file. Load it under <a href="#/${esc(S.agency)}/places">Where to send</a>.`}</p>`}`;
  }
  const own = S.problems.filter((p) => p.path === S.arg);
  return `<div class="title"><h1>${esc(h)}</h1><label class="check"><input type="checkbox" data-do="all"${S.all ? " checked" : ""}><span>Show every field</span></label></div><p>${esc(sub)}</p>${own.map((p) => `<p class="${p.level === "error" ? "bad" : "note"}">${esc(find(p.field) && p.field !== S.arg ? title(find(p.field)) + ": " : "")}${esc(p.message)}</p>`).join("")}<div class="form">${fields(c, def, [S.arg])}</div>`;
}

function historyPage() {
  if (!S.history) return `<p class="wait">Reading…</p>`;
  const all = [...S.history.versions.map((v) => ({ at: v.at, who: v.by, html: `<strong>Version ${v.version}</strong>${v.note ? " " + esc(v.note) : ""}${v.changes.length ? `<ul>${v.changes.slice(0, 12).map((c) => `<li>${esc(c[0].toUpperCase() + c.slice(1))}</li>`).join("")}</ul>${v.changes.length > 12 ? `<p class="mute">${v.changes.length - 12} more changes.</p>` : ""}` : ""}` })), ...S.history.events.map((e) => ({ at: e.at, who: e.who, html: `<strong>${esc(e.what[0].toUpperCase() + e.what.slice(1))}</strong> ${esc(e.detail)}` }))].sort((a, b) => (a.at < b.at ? 1 : -1));
  return `<h1>Changes</h1><p>Every saved version of the agency's data and every change to where it is sent. Nobody can edit this list.</p>${all.length ? `<ol class="log">${all.map((x) => `<li><p class="mute">${esc(when(x.at))}${x.who ? ", " + esc(x.who) : ", by itself"}</p>${x.html}</li>`).join("")}</ol>` : "<p>Nothing yet.</p>"}`;
}

// ---------- drawing ----------

export function draw() {
  const app = $("#app");
  if (S.error) { morph(app, `<div class="wait"><h1>This page could not open</h1><p>${esc(S.error)}</p><p><button class="main" data-do="reload">Try again</button></p></div>`); return; }
  if (!S.me || !S.dict || !S.view) return;
  const pages = { sending: sendingPage, files: () => (S.arg ? filePage() : filesPage()), places: placesPage, data: dataPage, history: historyPage };
  morph(app, frame((pages[S.page] || sendingPage)()));
  for (const b of app.querySelectorAll("b[data-h]")) b.style.height = b.dataset.h + "%";
  document.title = `${S.arg && SECTIONS[S.arg] ? SECTIONS[S.arg][0] : { sending: "Sending", files: "Everything sent", places: "Where to send", data: "The agency's data", history: "Changes" }[S.page] || "Sending"}, ${S.me.agencies.find((a) => a.agency_id === S.agency)?.name || S.agency}`;
}

// ---------- reading ----------

async function open() {
  try {
    [S.me, S.dict] = await Promise.all([api("GET", "/agencies"), api("GET", "/dictionary")]);
    if (!S.me.agencies.length) { S.error = "No agency is known here yet. Connect charting or dispatch, or add one with: state agency ID NAME"; draw(); return; }
    await go();
  } catch (e) { S.error = e.message; draw(); }
}

async function go() {
  const [, agency, page, arg] = location.hash.split("/").map(decodeURIComponent);
  const known = S.me.agencies.some((a) => a.agency_id === agency) ? agency : S.agency || S.me.agencies[0].agency_id;
  const moved = known !== S.agency, turned = page !== S.page || (arg || "") !== S.arg;
  if (moved) Object.assign(S, { agency: known, view: null, missing: null, allRows: false, rec: null, problems: [], setup: null, files: null, file: null, places: null, form: null, history: null, import: null, open: new Set(), sift: {}, saveError: "" });
  S.page = page || "sending"; S.arg = arg || ""; S.error = "";
  if (turned) { S.formError = null; S.tried = null; S.file = null; }
  try {
    if (moved || !S.view) {
      const work = may("work");
      const [view, rec, setup] = await Promise.all([api("GET", at("/overview")), work ? api("GET", at("/record")) : null, api("GET", at("/setup"))]);
      S.view = view; S.setup = setup.setup;
      if (rec) take(rec);
      if (S.me.dispatch) api("GET", at("/missing")).then((m) => { S.missing = m; draw(); }).catch(() => {});
    }
    draw();
    if (turned) { scrollTo(0, 0); $("#main")?.focus({ preventScroll: true }); }
    await more();
    draw();
    if (S.goto) { const el = document.getElementById("f-" + S.goto.replace(/[^A-Za-z0-9]/g, "-")); S.goto = ""; el?.scrollIntoView({ block: "center" }); el?.querySelector("input, select, summary")?.focus({ preventScroll: true }); }
  } catch (e) { if (S.view) toast(e.message); else { S.error = e.message; draw(); } }
}

async function more() {
  if (S.page === "files" && S.arg) S.file = await api("GET", at("/sends/" + encodeURIComponent(S.arg)));
  else if (S.page === "files") S.files = await api("GET", at(`/sends?status=${S.filter}${S.find ? "&subject=" + encodeURIComponent(S.find) : ""}`));
  else if (S.page === "sending") S.view = await api("GET", at("/overview"));
  else if (S.page === "places") {
    S.places = await api("GET", at("/places"));
    if (S.arg && (!S.form || S.form.for !== S.arg)) { const p = S.places.places.find((x) => x.place_id === S.arg); S.form = S.arg === "new" ? { ...FRESH, for: "new" } : p ? { ...p, for: S.arg } : null; }
    if (!S.arg) S.form = null;
  } else if (S.page === "history") { const [v, e] = await Promise.all([api("GET", at("/record/history")), api("GET", at("/events"))]); S.history = { ...v, ...e }; }
  else if (S.page === "data" && S.rec) await cityNames();
}

function take(r) {
  S.rec = r.record; S.version = r.version; S.problems = r.problems; S.was = JSON.stringify(prune(r.record)); S.saveError = "";
}

// Cities are kept as numbers. Their names are looked up when a page shows one.
async function cityNames() {
  const ask = new Set();
  const walk = (def, v) => { if (def.kids) for (const x of listOf(v)) for (const k of def.kids) walk(k, x?.[k.name]); else if (def.type === "CityGnisCode") for (const x of listOf(v)) if (val(x) && !S.cities.has(val(x))) ask.add(val(x)); };
  const def = S.dict.sections.find((s) => s.name === S.arg);
  if (def) walk(def, S.rec[S.arg]);
  if (!ask.size) return;
  const r = await api("GET", "/cities?codes=" + [...ask].slice(0, 200).join(","));
  for (const c of r.cities) S.cities.set(c.code, `${c.name}, ${c.state}`);
}

let checking = 0, timer;
function changed(redraw = true) {
  if (redraw) draw(); else if (!$(".save")) draw();
  clearTimeout(timer);
  timer = setTimeout(async () => {
    const n = ++checking;
    try { const r = await api("POST", at("/record/check"), { record: S.rec }); if (n === checking) { S.problems = r.problems; draw(); } } catch { /* saving says it */ }
  }, 500);
}

// ---------- doing ----------

const path = (el) => JSON.parse(el.dataset.p);
const setValue = (p, v) => put(S.rec, p, withVal(get(S.rec, p), v));

const act = {
  reload: () => { S.error = ""; open(); },
  agency: (el) => leave(() => { location.hash = `#/${el.value}/${S.page}`; }, () => { el.value = S.agency; }),
  // the form
  type: (el) => { setValue(path(el), el.value); changed(false); },
  set: (el) => { setValue(path(el), el.value); changed(); },
  attr: (el) => { put(S.rec, path(el), withAttr(get(S.rec, path(el)), el.dataset.a, el.value)); changed(el.tagName === "SELECT"); },
  nv: (el) => { const p = path(el), def = find(p.at(-1)), v = el.value ? { "@NV": el.value } : ""; put(S.rec, p, def.max === 1 ? v : v ? [v] : []); changed(); },
  tick: (el) => {
    const p = path(el), def = find(p.at(-1)), list = listOf(get(S.rec, p)).filter((x) => val(x) && val(x) !== el.value);
    if (el.checked) list.push(coded(def, el.value));
    put(S.rec, p, list); changed();
  },
  every: (el) => { const p = path(el), def = find(p.at(-1)), all = codesOf(def), have = listOf(get(S.rec, p)).filter((x) => !all.includes(val(x))); put(S.rec, p, [...have, ...all.map((c) => coded(def, c))]); changed(); },
  none: (el) => { put(S.rec, path(el), []); changed(); },
  code: (el) => { const v = el.value.trim(), p = path(el), def = find(p.at(-1)), list = listOf(get(S.rec, p)); if (v && !list.some((x) => val(x) === v)) put(S.rec, p, [...list, coded(def, v)]); el.value = ""; changed(); },
  sift: (el) => { S.sift[el.dataset.w] = el.value; draw(); },
  more: (el) => { const p = path(el), list = listOf(get(S.rec, p)).filter((x) => val(x)), add = el.value.split(/[,;\n]+/).map((s) => s.trim()).filter((s) => s && !list.some((x) => val(x) === s)); if (!el.value.trim()) return; put(S.rec, p, [...list, ...add]); el.value = ""; changed(); },
  county: (el) => {
    const p = path(el), state = get(S.rec, p.slice(0, -1))["dAgency.05"], hit = Object.entries(S.dict.counties).find((c) => c[0].startsWith(state) && c[1].toLowerCase() === el.value.trim().toLowerCase()) || Object.entries(S.dict.counties).find((c) => c[0].startsWith(state) && c[1].toLowerCase() === el.value.trim().toLowerCase() + " county");
    if (!el.value.trim()) return;
    if (!hit) { toast(`There is no ${el.value} in ${S.dict.states[state]}.`); return; }
    const list = listOf(get(S.rec, p)).filter((x) => val(x)); if (!list.some((x) => val(x) === hit[0])) put(S.rec, p, [...list, hit[0]]); el.value = ""; changed();
  },
  acounty: (el) => { const w = el.value.trim().toLowerCase(), hit = Object.entries(S.dict.counties).find((c) => `${c[1]}, ${S.dict.states[c[0].slice(0, 2)]}`.toLowerCase() === w); if (w && !hit) { toast("Pick a county from the list."); return; } setValue(path(el), hit?.[0] || ""); changed(); },
  add: (el) => { const p = path(el), def = find(p.at(-1)), list = [...listOf(get(S.rec, p))]; if (!list.length && !def.kids) list.push(""); if (def.kids && def.min > 0 && !list.length) list.push({}); list.push(def.kids ? {} : ""); put(S.rec, p, list); if (def.kids) S.open.add(words([...p, list.length - 1])); changed(); if (def.kids) document.querySelector(`[data-open="${CSS.escape(words([...p, list.length - 1]))}"] input, [data-open="${CSS.escape(words([...p, list.length - 1]))}"] select`)?.focus(); },
  drop: (el) => {
    const p = path(el), i = p.at(-1), list = get(S.rec, p.slice(0, -1)), was = structuredClone(S.rec);
    list.splice(i, 1);
    const base = words(p.slice(0, -1)), moved = new Set(); // entries after it move up one
    for (const o of S.open) { const m = o.startsWith(base + "[") && /^\[(\d+)\](.*)$/.exec(o.slice(base.length)); if (!m) moved.add(o); else if (+m[1] - 1 < i) moved.add(o); else if (+m[1] - 1 > i) moved.add(`${base}[${m[1] - 1}]${m[2]}`); }
    S.open = moved; changed();
    if (find(p.at(-2))?.kids) toast("Removed.", "Undo", () => { S.rec = was; changed(); });
  },
  answer: (el) => {
    const g = ["dCustomResults", "dCustomResults.ResultsGroup"], list = [...listOf(get(S.rec, g))], q = el.dataset.q, i = list.findIndex((x) => x["dCustomResults.02"] === q);
    let v = listOf(list[i]?.["dCustomResults.01"]).map(val).filter(Boolean);
    v = el.dataset.many ? (el.checked ? [...v, el.value] : v.filter((x) => x !== el.value)) : el.value ? [el.value] : [];
    if (i >= 0) list.splice(i, 1);
    if (v.length) list.push({ "dCustomResults.01": v, "dCustomResults.02": q });
    put(S.rec, g, list); changed(el.tagName !== "INPUT" || el.type === "checkbox");
  },
  all: (el) => { S.all = el.checked; draw(); },
  goto: (el) => { S.goto = el.dataset.path; const parts = el.dataset.path.split("/"); for (let i = 1; i <= parts.length; i++) S.open.add(parts.slice(0, i).join("/")); },
  save: async () => {
    S.busy = "save"; draw();
    try {
      const out = await api("PUT", at("/record"), { version: S.version, record: prune(S.rec), note: "" });
      take(out); S.view = await api("GET", at("/overview")); toast(`Saved as version ${S.version}.`);
      const a = S.me.agencies.find((x) => x.agency_id === S.agency); if (a) a.name = out.name;
    } catch (e) {
      S.saveError = e.code === "changed" ? `${e.message} Yours is still here. Copy what you need, then press Put it back to see theirs.` : e.message;
    }
    S.busy = ""; draw();
  },
  undo: async () => { try { take(await api("GET", at("/record"))); S.import = null; draw(); } catch (e) { toast(e.message); } },
  fill: async () => {
    try {
      const f = await api("GET", at("/record/fill")), add = (p, xs) => { if (xs.length) put(S.rec, p, [...listOf(get(S.rec, p)), ...xs]); };
      const n = f.people.length + f.vehicles.length + f.stations.length + f.facilities.length + f.call_signs.length;
      add(["dPersonnel", "dPersonnel.PersonnelGroup"], f.people); add(["dVehicle", "dVehicle.VehicleGroup"], f.vehicles); add(["dLocation", "dLocation.LocationGroup"], f.stations); add(["dFacility", "dFacilityGroup"], f.facilities);
      if (f.call_signs.length) add(["dConfiguration", "dConfiguration.ConfigurationGroup", 0, "dConfiguration.16"], f.call_signs);
      toast(n ? `Added ${plural(f.people.length, "person", "people")}, ${plural(f.vehicles.length, "vehicle")}, ${plural(f.stations.length, "station")}, ${plural(f.facilities.length, "facility", "facilities")} and ${plural(f.call_signs.length, "call sign")}.` : "Everything they know is already here.");
      for (const a of f.away) toast(a);
      if (n) changed();
    } catch (e) { toast(e.message); }
  },
  import: async (el) => { const f = el.files[0]; el.value = ""; if (!f) return; try { S.import = await api("POST", at("/record/import"), f); draw(); } catch (e) { toast(e.message); } },
  useimport: (el) => { const a = S.import.agencies[+el.dataset.i]; S.rec = a.record; S.problems = a.problems; S.import = null; changed(); },
  noimport: () => { S.import = null; draw(); },
  // sending
  resume: async (el) => { try { await api("POST", at(`/places/${el.dataset.id}/resume`)); S.view = await api("GET", at("/overview")); draw(); toast("Sending again."); } catch (e) { toast(e.message); } },
  again: async (el) => { try { S.file = await api("POST", at(`/sends/${el.dataset.id}/again`)); draw(); toast("Back in line."); } catch (e) { toast(e.message); } },
  month: async (el) => { try { await api("PUT", at(`/places/${el.dataset.id}/empty-months/${el.dataset.m}`), { note: "" }); S.view = await api("GET", at("/overview")); draw(); } catch (e) { toast(e.message); } },
  allrows: () => { S.allRows = true; draw(); },
  filter: async (el) => { S.filter = el.dataset.f; await refresh(); },
  find: async (el) => { S.find = el.value.trim(); await refresh(); },
  older: async () => { const last = S.files.sends.at(-1).send_id, r = await api("GET", at(`/sends?status=${S.filter}&before=${last}`)); S.files = { sends: [...S.files.sends, ...r.sends], more: r.more }; draw(); },
  // where to send
  pf: (el) => { const k = el.dataset.f; S.form[k] = el.type === "checkbox" ? el.checked : k === "days_allowed" ? +el.value : el.value; },
  saveplace: async () => {
    const f = S.form, body = Object.fromEntries(["state", "name", "url", "username", "organization", "schema_version", "active", "send_charts", "send_agency_data", "from_date", "days_allowed", "report_empty_months"].map((k) => [k, f[k]]));
    if (f.password) body.password = f.password;
    if (f.additional_info) body.additional_info = f.additional_info;
    try {
      const p = S.arg === "new" ? await api("POST", at("/places"), body) : await api("PUT", at("/places/" + S.arg), body);
      S.form = { ...p, for: p.place_id }; S.formError = null; S.tried = null; S.view = await api("GET", at("/overview")); toast("Saved.");
      if (S.arg === "new") location.hash = `#/${S.agency}/places/${p.place_id}`; else draw();
    } catch (e) { S.formError = { field: e.field, message: e.message }; draw(); document.getElementById("p-" + e.field)?.focus(); }
  },
  tryplace: async (el) => { el.disabled = true; try { S.tried = await api("POST", at(`/places/${S.arg}/try`)); } catch (e) { S.tried = { ok: false, said: e.message }; } el.disabled = false; draw(); },
  setup: async (el) => { const f = el.files[0]; el.value = ""; if (!f) return; try { S.setup = (await api("POST", at("/setup"), f)).setup; if (may("work")) take({ ...(await api("GET", at("/record"))) }); draw(); toast("Loaded."); } catch (e) { toast(e.message); } },
};
const codesOf = (def) => { const t = S.dict.types[def.type]; return t?.codes ? t.codes.map((c) => c[0]) : S.dict.lists[def.type === "snomed" ? "Procedure" : "Medication"].codes.map((c) => c[0]); };
const coded = (def, code) => { if (def.type !== "Medication") return code; const k = S.dict.lists.Medication.codes.find((c) => c[0] === code)?.[3]; return k ? { value: code, "@CodeType": k } : code; };
async function refresh() { try { await more(); draw(); } catch (e) { toast(e.message); } }

function leave(yes, no) { if (S.rec && dirty() && !confirm("There are unsaved changes. Leave them?")) no?.(); else yes(); }

let cityTimer;
const onType = { type: 1, sift: 1, answer: 1, attr: 1, pf: 1 };
document.addEventListener("input", (e) => {
  const el = e.target.closest("[data-do]"), what = el?.dataset.do;
  if (!what) return;
  if (what === "city") {
    const list = $("#cities"), hit = [...list.options].find((o) => o.value === el.value);
    if (hit || !el.value) { if (hit) S.cities.set(hit.dataset.code, el.value.replace(/ \(.*\)$/, "")); setValue(path(el), hit?.dataset.code || ""); changed(false); return; }
    clearTimeout(cityTimer);
    cityTimer = setTimeout(async () => { try { const r = await api("GET", "/cities?q=" + encodeURIComponent(el.value)); list.replaceChildren(...r.cities.map((c) => { const o = document.createElement("option"); o.value = `${c.name}, ${c.state} (${c.counties.replaceAll("~~~", ", ")})`; o.dataset.code = c.code; return o; })); } catch { /* the next letter asks again */ } }, 150);
  } else if (onType[what] && el.tagName === "INPUT" && !["checkbox", "file"].includes(el.type)) act[what](el);
});
document.addEventListener("change", (e) => {
  const el = e.target.closest("[data-do]"), what = el?.dataset.do;
  if (!what || what === "city" || onType[what] && el.tagName === "INPUT" && !["checkbox", "file"].includes(el.type)) return;
  if (["SELECT", "INPUT"].includes(el.tagName)) act[what](el);
});
document.addEventListener("click", (e) => {
  const el = e.target.closest("button[data-do], a[data-do]");
  if (el && act[el.dataset.do]) act[el.dataset.do](el);
});
document.addEventListener("keydown", (e) => { if (e.key === "Enter" && ["more", "county", "code"].includes(e.target.dataset?.do)) { e.preventDefault(); act[e.target.dataset.do](e.target); } });
document.addEventListener("toggle", (e) => { const k = e.target.dataset?.open; if (!k) return; if (e.target.open === S.open.has(k)) return; if (e.target.open) S.open.add(k); else S.open.delete(k); draw(); }, true);
addEventListener("hashchange", go);
addEventListener("beforeunload", (e) => { if (S.rec && dirty()) e.preventDefault(); });
setInterval(() => { if (S.view && !document.hidden && (S.page === "sending" || S.page === "files" && !(S.files?.sends.length > 100))) refresh(); }, 15000);

open();
