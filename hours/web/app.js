import { $, esc, morph, toast } from "./ui.js";
import { addDays, bars, cap, clockAt, dayAt, dayName, dollars, hm, long, minutesOf, money, plural, strip, unwall, wall } from "./model.js";

const S = { me: null, agency: "", page: "", arg: "", more: "", data: null, error: "", busy: false, open: "", typed: {}, bad: 0, log: null, every: false };
window.S = S; // for the screen tests

// ---------- talking to the program ----------

async function api(method, path, body) {
  let res;
  try {
    res = await fetch("/api" + path, { method, headers: body === undefined ? {} : { "Content-Type": "application/json" }, body: body === undefined ? undefined : JSON.stringify(body) });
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
const post = (path, body) => api("POST", at(path), body);
const put = (path, body) => api("PUT", at(path), body);
const link = (...parts) => `#/${[S.agency, ...parts].map(id).join("/")}`;
const here = () => S.me?.agencies.find((a) => a.agency_id === S.agency);
const zone = () => here().zone;
const today = () => here().today;

// ---------- words ----------

const day = (d) => dayName(d, d.slice(0, 4) === today().slice(0, 4) ? undefined : { month: "short", day: "numeric", year: "numeric" });
const when = (t) => `${dayAt(t, zone())}, ${clockAt(t, zone())}`;
const span = (a, z, forgot) => (z ? (dayAt(a, zone()) === dayAt(z, zone()) ? `${dayAt(a, zone())}, ${clockAt(a, zone())} to ${clockAt(z, zone())}` : `${when(a)} to ${when(z)}`) : `${when(a)}, ${forgot ? "with no end" : "and still on"}`);
const error = () => (S.error ? `<div class="alert" role="alert"><p>${esc(S.error)}</p></div>` : "");
const wait = `<p class="wait">Reading…</p>`;
const input = (name, label, extra = "", value) => `<label>${label}<input name="${name}"${value === undefined ? "" : ` value="${esc(value)}"`} ${extra}></label>`;
const option = (v, text, now) => `<option value="${esc(v)}"${v === now ? " selected" : ""}>${esc(text)}</option>`;
const doing = (text) => `<button class="main"${S.busy ? " disabled" : ""}>${text}</button>`;
const toggle = (name, text, kind = "plain") => `<button type="button" class="${kind}" data-do="open" data-v="${esc(name)}" aria-expanded="${S.open === name}">${text}</button>`;
const cancel = `<button type="button" class="link" data-do="close">Cancel</button>`;
const kindName = (d, k) => (d.kinds || []).find((x) => x.key === k)?.name || "Usual work";

// ---------- frame ----------

function frame(main) {
  const item = (p, t, n) => `<a href="${link(p)}"${p === S.page ? ' aria-current="page"' : ""}>${t}${n ? `<b>${n}</b>` : ""}</a>`, a = here();
  return `<header><a class="brand" href="${link("week")}">Hours</a><nav aria-label="Pages">${item("week", "This week")}${item("fix", "To settle", S.bad)}${item("time", "Times")}${a.may_manage ? item("pay", "Pay") + item("people", "People") + item("setup", "Setup") + item("log", "Record of use") : ""}</nav>
    <div class="who">${S.me.agencies.length > 1 ? `<label>Agency<select data-do="agency">${S.me.agencies.map((x) => option(x.agency_id, x.name || x.agency_id, S.agency)).join("")}</select></label>` : esc(a.name || S.agency)}</div></header>
    <main id="main" tabindex="-1">${main}</main><footer><p>Times are the agency's own (${esc(zone().replace("_", " "))}). This program works out pay. It pays nobody and files no tax.</p></footer>`;
}

// ---------- this week ----------

function weekPage() {
  const d = S.data;
  if (!d) return error() || wait;
  const b = bars(d.people), over = b.rows.filter((r) => r.over_minutes > 0), room = b.rows.filter((r) => r.room >= 480 && !r.exempt).length, off = d.past ? "went" : "will go";
  const head = over.length ? `${plural(over.length, "person", "people")} ${off} over 40 hours` : d.past ? "Nobody went over 40 hours" : "Nobody goes over 40 hours as planned";
  return `<div class="title"><div><h1>${head}</h1><p>${day(d.start_date)} to ${day(d.end_date)}.${over.length ? ` ${cap(long(d.over_minutes))} of overtime${d.overtime_cents !== undefined ? `, ${dollars(d.overtime_cents)} on top of the usual pay` : ""}.` : ""}${!d.past && room ? ` ${plural(room, "person has", "people have")} room for 8 hours or more.` : ""}</p></div>
      <div class="buttons"><a class="plain" href="${link("week", addDays(d.start_date, -7))}">Week before</a>${d.past || S.arg ? `<a class="plain" href="${link("week")}">This week</a>` : ""}<a class="plain" href="${link("week", addDays(d.start_date, 7))}">Week after</a></div></div>${error()}${trouble(d.other_parts)}
    ${b.rows.length ? `<ul class="week"><li class="head" aria-hidden="true"><span></span><div class="bar"><span data-left="${b.line}">40 hours</span></div><span class="sum">Done and planned</span></li>${b.rows.map((r) => `<li data-k="${esc(r.staff_id)}"><div><a href="${link("time", r.staff_id)}">${esc(r.name)}</a>${r.on_duty ? `<small class="good">On duty now</small>` : r.next ? `<small>Next ${esc(r.next)}</small>` : ""}</div>
      <div class="bar" aria-hidden="true">${r.pieces.map((p) => `<i class="${p.kind}" data-left="${p.left}" data-wide="${p.wide}"></i>`).join("")}<b data-left="${b.line}"></b></div>
      <div class="sum">${hm(r.done_minutes)}${r.planned_minutes ? ` + ${hm(r.planned_minutes)}` : ""}<small${r.over_minutes ? ' class="late"' : ""}>${r.exempt ? "No overtime" : r.over_minutes ? `${hm(r.over_minutes)} over` : `Room for ${hm(r.room)}`}</small></div></li>`).join("")}</ul>
    <p class="key"><span><i></i>Done</span><span><i class="plan"></i>Planned</span><span><i class="over"></i>Over 40, done</span><span><i class="planover"></i>Over 40, planned</span></p>` : `<p>Nobody worked, and nobody is planned.</p>`}
    ${notesOf(d)}`;
}

function notesOf(d) {
  const list = d.people.map((p) => [p, p.notes.filter((n) => ["little_rest", "long_duty"].includes(n.code))]).filter(([, n]) => n.length);
  return list.length ? `<section><h2>Long duties and short rest</h2><p>Tired crews make mistakes. These people had little time to sleep.</p><table class="stack"><tbody>${list.map(([p, n]) => `<tr><th scope="row"><a href="${link("time", p.staff_id)}">${esc(p.name)}</a></th><td class="long">${n.map((x) => esc(x.words)).join(" ")}</td></tr>`).join("")}</tbody></table></section>` : "";
}

const trouble = (p) => (p?.trouble ? `<div class="alert"><p>${esc(cap(p.trouble))}. What comes from there may be old. It is tried again by itself.</p></div>` : "");

// ---------- to settle ----------

function changeForm(d, kinds, words = "Save") {
  const off = d.off || [];
  return `<form class="sheet" data-do="change" data-id="${esc(d.duty_id || "")}" data-staff="${esc(d.staff_id || "")}" data-shift="${esc(d.shift_id || "")}" data-k="f-change-${esc(d.duty_id || d.shift_id || "new")}"><div class="fields">
    ${d.pick ? `<label>Who<select name="staff_id" required><option value="">Choose</option>${d.pick.map(([k, n]) => option(k, n)).join("")}</select></label>` : ""}
    ${input("from", "From", 'type="datetime-local" required', wall(d.from || d.planned_from, zone()))}${input("to", "To", 'type="datetime-local" required', wall(d.to || (d.duty_id && !d.forgot ? "" : d.planned_to), zone()))}
    <label>Work<select name="kind"><option value="">Usual work</option>${kinds.map((k) => option(k.key, k.name, d.kind)).join("")}</select></label>
    ${input("off_from", "Fully off duty from", 'type="datetime-local"', wall(off[0]?.from, zone()))}${input("off_to", "Until", 'type="datetime-local"', wall(off[0]?.to, zone()))}
    <label class="tick"><input type="checkbox" name="long"${d.long ? " checked" : ""}> A duty of 24 hours</label>
    <label class="wide">How do you know?<input name="why" required maxlength="300"></label></div><p class="mute">A meal counts as time off only when it was 30 minutes or more with no duty at all. What the phone said is kept beside your change.</p><div class="buttons">${doing(words)}${cancel}</div></form>`;
}

function fixPage() {
  const d = S.data;
  if (!d) return error() || wait;
  const bad = d.issues.filter((i) => i.blocking), may = here().may_work;
  const one = (i) => {
    const key = `${i.code}:${i.duty_id || i.shift_id}:${i.staff_id}`, duty = d.duties[i.duty_id], plan = d.shifts.find((s) => s.shift_id === i.shift_id && s.staff_id === i.staff_id), open = S.open === key;
    const buttons = {
      open: () => toggle(key, "Give the time it ended", "main"),
      missed: () => `${toggle(key, "They worked", "main")}<button class="plain" data-do="notworked" data-id="${esc(i.shift_id)}" data-staff="${esc(i.staff_id)}">They did not come</button>`,
      class: () => `${toggle(key, "Count it as work", "main")}${toggle("notwork:" + key, "It was not work")}`,
      late_out: () => `<button class="main" data-do="okay" data-id="${esc(i.duty_id)}" data-code="late_out">Yes, it is right</button>${toggle(key, "Change the time")}`,
      early_in: () => `<button class="main" data-do="okay" data-id="${esc(i.duty_id)}" data-code="early_in">Yes, it is right</button>${toggle(key, "Change the time")}`,
      phone_news: () => `<button class="main" data-do="okay" data-id="${esc(i.duty_id)}" data-code="phone_news">Keep ours</button><button class="plain" data-do="phone" data-id="${esc(i.duty_id)}">Take the phone's</button>`,
      overlap: () => `${toggle(key, "Change this one")}${toggle("remove:" + i.duty_id, "Take this one out")}`,
      no_rate: () => (here().may_manage ? `<a class="main" href="${link("people", i.staff_id)}">Give a rate</a>` : `<span class="mute">A manager has to give a rate.</span>`),
    }[i.code] || (() => "");
    return `<li data-k="${esc(key)}"><div class="row"><div><strong>${esc(d.names[i.staff_id])}</strong>${duty ? ` <span>${esc(span(duty.from, duty.to, duty.forgot))}${duty.vehicle ? `, ${esc(duty.vehicle)}` : ""}</span>` : ""}<small>${esc(i.words)}</small>${i.code === "phone_news" ? `<small>The phone: ${esc(span(duty.phone_from, duty.phone_to))}</small>` : ""}${duty?.planned_to && ["open", "late_out"].includes(i.code) ? `<small>Planned until ${esc(clockAt(duty.planned_to, zone()))}</small>` : ""}</div></div>
      ${may ? `<div class="buttons">${buttons()}</div>` : ""}${open ? changeForm(duty || { ...plan, shift_id: i.code === "class" ? "" : plan.shift_id }, d.kinds) : ""}${S.open === "notwork:" + key ? notWorkForm(i) : ""}${S.open === "remove:" + i.duty_id && i.duty_id ? removeForm(i.duty_id) : ""}</li>`;
  };
  return `<h1>${bad.length ? `${plural(bad.length, "thing")} to settle` : "Nothing to settle"}</h1><p>${bad.length ? "Ask now, while people still remember. A pay period cannot be approved before this is empty." : `Every time since ${day(d.from)} is complete.`}</p>${error()}${bad.length ? `<ul class="rows">${bad.map(one).join("")}</ul>` : ""}`;
}
const removeForm = (duty) => `<form class="sheet" data-do="remove" data-id="${esc(duty)}" data-k="f-remove-${esc(duty)}"><label class="field">Why does it not count?<input name="why" required maxlength="300"></label><div class="buttons">${doing("Take it out")}${cancel}</div></form>`;

const notWorkForm = (i) => `<form class="sheet" data-do="notwork" data-id="${esc(i.shift_id)}" data-staff="${esc(i.staff_id)}" data-k="f-notwork-${esc(i.shift_id + i.staff_id)}"><label class="field">Why was it not work?<input name="why" required maxlength="300"></label><p class="mute">All four have to be true: outside their working hours, truly of their own will, not about their job, and no work done there (29 CFR 785.27). A class that you ask for is work.</p><div class="buttons">${doing("Keep it")}${cancel}</div></form>`;

// ---------- times ----------

function timePage() {
  const d = S.data;
  if (!d) return error() || wait;
  const who = S.arg, name = d.names[who], names = Object.entries(d.names).sort((a, b) => a[1].localeCompare(b[1])), may = here().may_work, sum = d.duties.reduce((n, x) => n + (x.forgot ? 0 : x.work_minutes), 0);
  return `<div class="title"><div><h1>${name ? esc(name) : "Everyone's times"}</h1><p>${day(d.from)} to ${day(d.to)}, ${long(sum)} of work.</p></div>${may ? `<div class="buttons">${toggle("new", "Add time", "main")}</div>` : ""}</div>${error()}
    ${S.open === "new" ? changeForm(who ? { staff_id: who } : { pick: names }, d.kinds, "Add it") : ""}
    <form class="buttons noprint" data-do="span" data-k="f-span"><label class="tick">Who<select name="who"><option value="">Everyone</option>${names.map(([k, n]) => option(k, n, who)).join("")}</select></label><label class="tick">From<input type="date" name="from" value="${esc(d.from)}" required></label><label class="tick">to<input type="date" name="to" value="${esc(d.to)}" required></label><button class="plain">Show</button></form>
    ${d.duties.length ? `<table class="stack"><thead><tr>${who ? "" : "<th>Who</th>"}<th>On duty</th><th>Counted</th><th class="opt">What it was</th><td></td></tr></thead><tbody>${d.duties.map((x) => dutyRow(x, d, who, may)).join("")}</tbody></table>` : `<p class="empty">Nobody was on duty in these days.</p>`}`;
}

function dutyRow(x, d, who, may) {
  const key = "edit:" + x.duty_id, bad = d.issues.filter((i) => i.duty_id === x.duty_id && i.blocking), cols = who ? 4 : 5;
  return `<tr data-k="${esc(x.duty_id)}"${S.open === key || S.open === "remove:" + x.duty_id || S.more === x.duty_id ? ' class="open"' : ""}>${who ? "" : `<th scope="row"><a href="${link("time", x.staff_id)}">${esc(d.names[x.staff_id])}</a></th>`}
    <td class="long">${esc(span(x.from, x.to, x.forgot))}<div class="strip" aria-hidden="true">${strip(x, Date.now()).map((s) => `<i data-left="${s.left}" data-wide="${s.wide}"></i>`).join("")}</div>${x.fixed && x.phone_from ? `<small>Changed by a person. The phone said ${esc(span(x.phone_from, x.phone_to))}</small>` : x.fixed ? `<small>Added by a person</small>` : ""}</td>
    <td><strong>${x.forgot ? "Not yet" : hm(x.work_minutes)}</strong>${x.sleep_minutes ? `<small>${hm(x.sleep_minutes)} of sleep left out</small>` : ""}</td>
    <td class="long">${esc(x.vehicle || kindName(d, x.kind))}${x.kind && x.vehicle ? `<small>${esc(kindName(d, x.kind))}</small>` : ""}${bad.map((i) => `<small class="late">${esc(i.words)}</small>`).join("")}${x.notes.map((n) => `<small>${esc(n.words)}</small>`).join("")}</td>
    <td class="n">${may ? `<button class="link" data-do="open" data-v="${esc(key)}" aria-expanded="${S.open === key}" aria-label="Change ${esc(span(x.from, x.to))}">Change</button>` : ""}</td></tr>
    ${S.open === key || S.open === "remove:" + x.duty_id ? `<tr data-k="e-${esc(x.duty_id)}"><td colspan="${cols}" class="long">${S.open === key ? changeForm(x, d.kinds) + `<div class="buttons">${toggle("remove:" + x.duty_id, "It should not count at all")}<button type="button" class="link" data-do="history" data-id="${esc(x.duty_id)}">What was changed before</button></div>${S.history?.id === x.duty_id ? historyHTML() : ""}` : removeForm(x.duty_id)}</td></tr>` : ""}`;
}
const told = (d) => span(d.from, d.to) + (d.off?.length ? `, off duty ${d.off.map((o) => span(o.from, o.to)).join(" and ")}` : "") + (d.kind ? `, ${kindName(S.data, d.kind)}` : "");
const historyHTML = () => (S.history.list.length ? `<ul class="rows">${S.history.list.map((h) => `<li>${esc(when(h.at))}, ${esc(h.who)}: ${esc(h.why)}<small>${h.after.removed ? "Taken out" : h.after.okay ? "Left as it was" : h.before ? `Before: ${esc(told(h.before))}. After: ${esc(told(h.after))}` : esc(told(h.after))}</small></li>`).join("")}</ul>` : `<p>Nothing was changed.</p>`);

// ---------- pay ----------

const CODE = { regular: "", extra: "On top: ", overtime: "Overtime premium, ", bonus_overtime: "", correction: "Correction for " };

function payPage() {
  const d = S.data;
  if (!d) return error() || wait;
  const sh = d.sheet, ap = sh.approved, others = Object.fromEntries(d.kinds.map((k) => [k.key, k]));
  const state = ap ? `Approved by ${esc(ap.approved_by)}, ${esc(when(ap.approved_at))}.` : !sh.ended ? "Not over yet. The numbers still grow." : sh.blocked ? `<a href="${link("fix")}">${plural(sh.blocked, "thing")} to settle first</a>.` : "Ready to approve.";
  return `<div class="title"><div><h1>${dollars(sh.cents)} for ${long(sh.minutes)}</h1><p>${day(sh.start_date)} to ${day(sh.end_date)}, with ${long(sh.overtime_minutes)} of overtime. ${state}</p></div>
      <div class="buttons">${ap ? `<a class="main" href="/api${at(`/periods/${sh.start_date}?as=csv`)}" download>Save for the payroll company</a>` : sh.ended && !sh.blocked ? `<button class="main" data-do="approve"${S.busy ? " disabled" : ""}>Approve ${dollars(sh.cents)}</button>` : ""}<button class="link" data-do="print">Print the slips</button></div></div>${error()}
    <form class="buttons noprint" data-k="f-period"><label class="tick">Pay period<select data-do="period">${d.periods.map((p) => option(p.start_date, `${day(p.start_date)} to ${day(p.end_date)}${p.approved_by ? ", approved" : p.ended ? "" : ", now"}`, sh.start_date)).join("")}</select></label></form>
    ${sh.slips.length ? `<table class="stack noprint"><thead><tr><th>Name</th><th class="n">Hours</th><th class="n opt">Overtime</th><th class="n opt">Sleep left out</th><th class="n">Pay</th><td></td></tr></thead><tbody>${sh.slips.map((s) => slipRow(s, sh, others)).join("")}</tbody><tfoot class="opt"><tr><th>All</th><td class="n">${hm(sh.minutes)}</td><td class="n">${hm(sh.overtime_minutes)}</td><td></td><td class="n">${dollars(sh.cents)}</td><td></td></tr></tfoot></table>` : `<p>Nobody worked in this period.</p>`}
    ${ap ? "" : `<section class="noprint"><h2>Other pay</h2><p>Paid leave, bonuses and money that is not for time on duty.</p>${toggle("other", "Add other pay")}${S.open === "other" ? otherForm(d, sh) : ""}${d.others.length ? `<ul class="rows">${d.others.map((o) => `<li class="row" data-k="${esc(o.other_id)}"><span${o.undone ? ' class="mute"' : ""}>${esc(d.names[o.staff_id])}: ${esc(others[o.kind]?.name)}${o.minutes ? `, ${long(o.minutes)}` : ""}<small>${day(o.on_date)}${o.note ? `. ${esc(o.note)}` : ""}${o.undone ? ". Taken back" : ""}</small></span><span>${o.undone ? "" : dollars(o.cents)} ${o.undone ? "" : `<button class="link" data-do="undo" data-id="${esc(o.other_id)}" aria-label="Take back ${esc(others[o.kind]?.name)} for ${esc(d.names[o.staff_id])}">Take back</button>`}</span></li>`).join("")}</ul>` : ""}</section>`}
    <div class="slips">${S.every ? sh.slips.map((s) => `<section class="slip"><h2>${esc(s.name)}</h2><p>${esc(here().name)}. ${day(sh.start_date)} to ${day(sh.end_date)}.${ap ? "" : " Not approved yet."}</p>${linesHTML(s, others)}${weeksHTML(s)}</section>`).join("") : ""}</div>`;
}

const lineName = (l, others) => (l.code === "bonus_overtime" ? "Overtime on the bonus" : others[l.code] ? l.kind : (CODE[l.code] ?? "") + (l.code === "correction" ? l.kind.split(" to ").map(day).join(" to ") : l.kind));
const linesHTML = (s, others) => `<table class="lines"><thead><tr><th>For</th><th class="n">Hours</th><th class="n">Rate</th><th class="n">Amount</th></tr></thead><tbody>${s.lines.map((l) => `<tr><th scope="row">${esc(lineName(l, others))}${l.why ? `<small>${esc(l.why)}</small>` : ""}</th><td class="n">${l.minutes ? hm(l.minutes) : ""}</td><td class="n">${l.rate_cents ? dollars(l.rate_cents) : ""}</td><td class="n">${dollars(l.cents)}</td></tr>`).join("")}</tbody><tfoot><tr><th>In all</th><td></td><td></td><td class="n">${dollars(s.cents)}</td></tr></tfoot></table>`;
const weeksHTML = (s) => s.weeks.map((w) => `<p><strong>Week of ${day(w.start_date)}:</strong> ${long(w.minutes)}${w.overtime_minutes ? `, ${long(w.overtime_minutes)} over 40, regular rate $${(w.regular_rate_hundredths / 10000).toFixed(4)}` : ""}${w.overtime_later ? ". The week ends after this period, and its overtime comes with the next one" : ""}. ${w.days.map((x) => `${dayName(x.date, { weekday: "short" })} ${+x.date.slice(8)} ${hm(x.minutes)}`).join(", ")}.</p>`).join("");

function slipRow(s, sh, others) {
  const open = S.open === "slip:" + s.staff_id, bad = s.issues.filter((i) => i.blocking && !sh.approved).length, info = s.issues.filter((i) => !i.blocking);
  return `<tr data-k="${esc(s.staff_id)}"${open ? ' class="open"' : ""}><th scope="row">${esc(s.name)}${bad ? `<small class="late">${plural(bad, "thing")} to settle</small>` : ""}${info.map((i) => `<small class="late">${esc(i.words)}</small>`).join("")}</th><td class="n">${hm(s.minutes)}</td><td class="n opt">${s.exempt ? `<span class="mute">None</span>` : s.overtime_minutes ? hm(s.overtime_minutes) : ""}</td><td class="n opt">${s.sleep_minutes ? hm(s.sleep_minutes) : ""}</td><td class="n">${dollars(s.cents)}</td><td class="n"><button class="link" data-do="open" data-v="slip:${esc(s.staff_id)}" aria-expanded="${open}" aria-label="How ${esc(s.name)} gets to this">How</button></td></tr>
    ${open ? `<tr data-k="h-${esc(s.staff_id)}"><td colspan="6" class="long"><div class="sheet">${linesHTML(s, others)}${weeksHTML(s)}<p><a href="${link("time", s.staff_id, sh.start_date + "_" + sh.end_date)}">Every time on duty</a></p></div></td></tr>` : ""}`;
}

const otherForm = (d, sh) => `<form class="sheet" data-do="other" data-k="f-other"><div class="fields"><label>Who<select name="staff_id" required><option value="">Choose</option>${Object.entries(d.names).sort((a, b) => a[1].localeCompare(b[1])).map(([k, n]) => option(k, n)).join("")}</select></label><label>What<select name="kind" data-do="otherkind">${d.kinds.map((k) => option(k.key, k.name, S.typed.kind)).join("")}</select></label>${input("on_date", "Paid with the period of", 'type="date" required', today() < sh.end_date ? today() : sh.end_date)}
  ${d.kinds.find((k) => k.key === (S.typed.kind || "leave")).in_hours ? input("hours", "Hours", 'inputmode="decimal" required placeholder="8 or 7:30"') : input("amount", "Dollars", 'inputmode="decimal" required')}${S.typed.kind === "bonus" ? input("from_date", "Earned from", 'type="date" required') + input("to_date", "to", 'type="date" required') : ""}${input("note", "Note", `maxlength="300"${S.typed.kind === "deduction" ? " required" : ""}`)}</div><p class="mute">${esc(d.kinds.find((k) => k.key === (S.typed.kind || "leave")).why)}</p><div class="buttons">${doing("Add it")}${cancel}</div></form>`;

// ---------- people ----------

const rateNow = (p, set) => { const k = p.kind || set.kinds[0].key; return p.rates.find((r) => r.kind === k && r.from_date <= today()); };

function peoplePage() {
  const d = S.data;
  if (!d) return error() || wait;
  const set = d.settings;
  if (S.arg) {
    const p = S.arg === "new" ? { name: "", active: true, rates: [], kind: "", payroll_id: "", note: "" } : d.people.find((x) => x.staff_id === S.arg);
    if (!p) return `<h1>There is no such person</h1><p><a href="${link("people")}">All people</a></p>`;
    return `<a class="back" href="${link("people")}">All people</a><h1>${p.staff_id ? esc(p.name) : "A new person"}</h1>${error()}
      <form data-do="person" data-id="${esc(p.staff_id || "")}" data-k="f-person-${esc(p.staff_id || "new")}"><div class="fields">${p.in_dispatch ? "" : input("name", "Name", "required", p.name)}${p.staff_id ? "" : input("staff_id", "Staff ID", 'maxlength="60" placeholder="Leave empty for a new one"')}${input("payroll_id", "Number at the payroll company", 'maxlength="40"', p.payroll_id)}<label>Usual work<select name="kind">${set.kinds.map((k, i) => option(i ? k.key : "", k.name, p.kind)).join("")}</select></label>
        ${input("agreed_on", "Agreed to leave sleep out, from", 'type="date"', p.agreed_on || "")}${input("agreed_until", "Until", 'type="date"', p.agreed_until || "")}<label class="wide">Note<input name="note" maxlength="1000" value="${esc(p.note)}"></label></div>
        <label class="tick"><input type="checkbox" name="exempt"${p.exempt ? " checked" : ""}> Gets no overtime, because of the job</label><p class="mute">Only a few jobs are free of overtime. A title or a salary alone does not make it so. Paramedics and EMTs are owed overtime (29 CFR 541.3(b)). Ask a lawyer before you tick this. It counts from the first pay period that is not approved yet.</p><label class="tick"><input type="checkbox" name="active"${p.active ? " checked" : ""}> Works here</label><div class="buttons">${doing("Save")}</div></form>
      ${p.staff_id ? `<section><h2>Hourly rates</h2><form data-do="rate" data-id="${esc(p.staff_id)}" data-k="f-rate-${esc(p.staff_id)}"><div class="fields"><label>Work<select name="kind">${set.kinds.map((k) => option(k.key, k.name, p.kind || set.kinds[0].key)).join("")}</select></label>${input("rate", "Dollars an hour", 'inputmode="decimal" required')}${input("from_date", "From", 'type="date" required', today())}</div><div class="buttons">${doing("Set the rate")}</div></form>
        ${p.rates.length ? `<table><thead><tr><th>Work</th><th>From</th><th class="n">An hour</th></tr></thead><tbody>${p.rates.map((r) => `<tr><th scope="row">${esc(kindName(set, r.kind))}</th><td>${day(r.from_date)}</td><td class="n">${dollars(r.cents)}</td></tr>`).join("")}</tbody></table>` : `<p>None yet. Without a rate for a kind of work, the one for their usual work counts.</p>`}<p class="mute">A rate from an earlier day changes what was worked since. When that was approved already, the difference comes with the next pay.</p></section>` : ""}`;
  }
  return `<div class="title"><h1>${plural(d.people.filter((p) => p.active).length, "person works", "people work")} here</h1><div class="buttons"><a class="main" href="${link("people", "new")}">Add a person</a></div></div>${error()}<p>Crews come from dispatch by themselves. Add office staff here.</p>
    <table class="stack"><thead><tr><th>Name</th><th class="n">An hour</th><th>Sleep agreement</th><th class="opt">At the payroll company</th></tr></thead><tbody>${d.people.map((p) => { const r = rateNow(p, set); return `<tr data-k="${esc(p.staff_id)}"><th scope="row"><a href="${link("people", p.staff_id)}">${esc(p.name)}</a>${p.active ? "" : `<small>Not here any more</small>`}${p.exempt ? `<small>No overtime</small>` : ""}</th><td class="n">${r ? dollars(r.cents) : p.exempt ? `<span class="mute">Not by the hour</span>` : `<span class="late">None</span>`}</td><td class="long">${p.agreed_on ? `Since ${day(p.agreed_on)}` : `<span class="mute">No sleep agreement</span>`}</td><td class="opt">${esc(p.payroll_id)}</td></tr>`; }).join("")}</tbody></table>`;
}

// ---------- setup ----------

const DAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
const clock = (m) => `${String(Math.floor(m / 60)).padStart(2, "0")}:${String(m % 60).padStart(2, "0")}`;
const fromClock = (t) => { const [h, m] = t.split(":").map(Number); return h * 60 + m; };

function setupPage() {
  const d = S.data;
  if (!d) return error() || wait;
  const s = d.draft;
  return `<h1>Setup</h1><p>A change counts from the first day that is not approved yet. What is approved stays as it was worked out.</p>${error()}<form data-do="setup" data-k="f-setup">
    <section><h2>The workweek</h2><p>Seven days that always start at the same time. Overtime is counted for each by itself (29 CFR 778.105). Change it only for good.</p><div class="fields"><label>Starts on<select name="week_day">${DAYS.map((n, i) => option(String(i), n, String(s.week_day))).join("")}</select></label>${input("week_start", "At", 'type="time" required', clock(s.week_start))}</div></section>
    <section><h2>The pay period</h2><div class="fields"><label>Length<select name="period">${[["two_weeks", "Two weeks"], ["week", "One week"], ["half_month", "Half a month"], ["month", "A month"]].map(([k, n]) => option(k, n, s.period)).join("")}</select></label>${input("period_first", "First day of any two-week period", 'type="date"', s.period_first)}</div><p class="mute">Texas wants hourly staff paid at least twice a month (Labor Code 61.011). With half a month, the overtime of a week that is not over comes with the next period.</p></section>
    <section><h2>Clock times</h2><label class="field">Rounding<select name="round">${[["1", "None, to the minute"], ["5", "To the nearest 5 minutes"], ["6", "To the nearest tenth of an hour"], ["15", "To the nearest quarter of an hour"]].map(([k, n]) => option(k, n, String(s.round || 1))).join("")}</select></label><p class="mute">Rounding has to go both ways, and here it does (29 CFR 785.48).</p></section>
    <section><h2>Sleep on 24-hour duties</h2><label class="tick"><input type="checkbox" name="sleep"${s.sleep ? " checked" : ""}> Leave sleep out of the hours</label><p>Only when the person agreed to it, the agency gives a proper place to sleep, and most nights are quiet. Calls count as work. When calls leave less than 5 hours, the whole night counts (29 CFR 785.22). A private ambulance service had to pay back wages for getting this wrong.</p>
      <div class="fields">${input("sleep_from", "From", 'type="time" required', clock(s.sleep_from))}${input("sleep_to", "to", 'type="time" required', clock(s.sleep_to))}${input("after_call", "Minutes from the end of a call until sleep", 'inputmode="numeric" required', s.after_call)}</div><label class="tick"><input type="checkbox" name="sleep_one_piece"${s.sleep_one_piece ? " checked" : ""}> Our agreement says 5 hours in one piece</label></section>
    <section><h2>Kinds of work</h2><p>Each can have its own rate. The first one is the usual one.</p>${s.kinds.map((k, i) => `<div class="buttons" data-k="k-${esc(k.key)}"><input name="kind-${i}" value="${esc(k.name)}" aria-label="Kind of work ${i + 1}" required maxlength="60">${i ? `<button type="button" class="link" data-do="dropkind" data-i="${i}">Take it out</button>` : ""}</div>`).join("")}<button type="button" class="plain" data-do="addkind">Add a kind</button></section>
    <section><h2>More for some hours</h2><p>Such as nights or weekends. It is part of the regular rate, so overtime is owed on it too.</p>${s.extras.map((e, i) => `<div class="fields" data-k="e-${i}">${input(`x-name-${i}`, "Name", 'required maxlength="60"', e.name)}${input(`x-cents-${i}`, "Dollars an hour on top", 'inputmode="decimal" required', (e.cents / 100).toFixed(2))}${input(`x-from-${i}`, "From", 'type="time" required', clock(e.from))}${input(`x-to-${i}`, "to", 'type="time" required', clock(e.to))}<label>On<select name="x-days-${i}">${[["", "Every day"], ["6,0", "Saturday and Sunday"], ...DAYS.map((n, k) => [String(k), n])].map(([k, n]) => option(k, n, (e.weekdays || []).join(","))).join("")}</select></label><button type="button" class="link" data-do="dropextra" data-i="${i}">Take it out</button></div>`).join("")}<button type="button" class="plain" data-do="addextra">Add one</button></section>
    <div class="buttons">${doing("Save the setup")}</div></form>`;
}

function readSetup() {
  const f = $('form[data-do="setup"]').elements, s = S.data.draft, v = (n) => f[n].value;
  Object.assign(s, { week_day: +v("week_day"), week_start: fromClock(v("week_start")), period: v("period"), period_first: v("period_first") || s.period_first, round: +v("round"), sleep: f.sleep.checked, sleep_from: fromClock(v("sleep_from")), sleep_to: fromClock(v("sleep_to")), sleep_one_piece: f.sleep_one_piece.checked, after_call: whole(v("after_call")) });
  s.kinds.forEach((k, i) => { k.name = v(`kind-${i}`).trim(); });
  s.extras.forEach((e, i) => { const c = money(v(`x-cents-${i}`)); if (c === null) throw new Error("Type the extra money as dollars, such as 1.25."); Object.assign(e, { name: v(`x-name-${i}`).trim(), cents: c, from: fromClock(v(`x-from-${i}`)), to: fromClock(v(`x-to-${i}`)), weekdays: v(`x-days-${i}`) ? v(`x-days-${i}`).split(",").map(Number) : [] }); });
}

// ---------- the record ----------

const DID = { settings: "Changed the setup", person_saved: "Changed a person", rate: "Set a rate", duty_added: "Added time", not_worked: "Said that they did not come", not_work: "Said that a class was not work", other: "Added other pay", other_undone: "Took back other pay", approved: "Approved the pay period of" };
function logPage() {
  const l = S.log;
  if (!l) return error() || wait;
  return `<h1>Record of use</h1><p>Who changed what. It cannot be changed or deleted. Changes to a time are kept with that time.</p>${error()}<table><thead><tr><th>Time</th><th>Who</th><th>What</th></tr></thead><tbody>${l.map((e) => `<tr data-k="${e.seq}"><td>${esc(when(e.at))}</td><td>${esc(e.who)}</td><td>${esc(DID[e.what] || e.what)}${e.person ? `: ${esc(e.person)}` : ""}${e.what === "approved" ? ` ${esc(day(e.detail))}` : ["duty_added", "other", "not_work"].includes(e.what) && e.detail ? `<small>${esc(e.detail)}</small>` : ""}</td></tr>`).join("")}</tbody></table>${l.length && l.length % 200 === 0 ? `<button class="plain" data-do="morelog">Show older</button>` : ""}`;
}

// ---------- drawing and loading ----------

const PAGES = { week: weekPage, fix: fixPage, time: timePage, pay: payPage, people: peoplePage, setup: setupPage, log: logPage };
const TITLE = { week: "This week", fix: "To settle", time: "Times", pay: "Pay", people: "People", setup: "Setup", log: "Record of use" };

function draw() {
  const app = $("#app");
  if (!S.me) return morph(app, error() || `<p class="wait">Opening…</p>`);
  if (!here()) return morph(app, `<main id="main"><h1>Hours</h1>${error()}${S.me.gated ? `<p>Your sign-in does not include this for any agency. Ask your manager.</p>` : `<p>Give the agency that this is for. With dispatch running, agencies come from there.</p><form class="sheet" data-do="agencynew" data-k="f-agency"><div class="fields">${input("agency_id", "Agency ID", 'required maxlength="60"')}${input("name", "Name", 'required maxlength="100"')}${input("timezone", "Time zone", 'required maxlength="60"', "America/Chicago")}</div><div class="buttons">${doing("Start")}</div></form>`}</main>`);
  morph(app, frame(PAGES[S.page]?.() || ""));
  const tab = $("nav [aria-current]"), nav = tab?.parentElement;
  if (nav && S.shown !== S.page) { nav.scrollLeft = tab.offsetLeft - nav.offsetLeft - (nav.clientWidth - tab.offsetWidth) / 2; S.shown = S.page; }
  // The page's own rules allow no style written in the text, so places are set here.
  for (const e of document.querySelectorAll("[data-left]")) e.style.left = `${e.dataset.left}%`;
  for (const e of document.querySelectorAll("[data-wide]")) e.style.width = `${e.dataset.wide}%`;
}

const get = (path) => api("GET", at(path));
const LOAD = {
  week: async () => { const [w, s] = await Promise.all([get(`/week${S.arg ? `?day=${id(S.arg)}` : ""}`), get("/settings")]); return { ...w, other_parts: s.other_parts }; },
  fix: async () => { const f = await get("/fix"); S.bad = f.issues.filter((i) => i.blocking).length; return f; },
  time: () => { const [a, z] = S.more ? S.more.split("_") : [addDays(today(), -13), today()]; return get(`/time?from=${id(a)}&to=${id(z)}&staff_id=${id(S.arg)}`); },
  pay: async () => {
    const { periods } = await get("/periods"), first = S.arg || (periods.findLast((p) => p.ended && !p.approved_by) || periods[0]).start_date;
    const [sheet, people] = await Promise.all([get(`/periods/${id(first)}`), get("/people")]), o = await get(`/others?from=${sheet.start_date}&to=${sheet.end_date}`);
    return { periods, sheet, others: o.others, kinds: o.kinds, names: Object.fromEntries(people.people.map((p) => [p.staff_id, p.name])) };
  },
  people: async () => { const [p, s] = await Promise.all([get("/people"), get("/settings")]); return { ...p, ...s }; },
  setup: async () => { const s = await get("/settings"); return { ...s, draft: structuredClone(s.settings) }; },
  log: async () => { S.log = (await get("/events")).events; return {}; },
};

let turn = 0;
async function load() {
  const mine = ++turn;
  try { const d = await LOAD[S.page](); if (mine === turn) S.data = d; } catch (e) { if (mine === turn) S.error = e.message; }
  if (mine === turn) draw();
}
async function count() { try { S.bad = (await get("/fix")).issues.filter((i) => i.blocking).length; draw(); } catch { /* the page itself says so */ } }

function route() {
  const [a, page, arg, more] = location.hash.replace(/^#\/?/, "").split("/").map((v) => { try { return decodeURIComponent(v); } catch { return ""; } });
  if (!S.me) return draw();
  const known = S.me.agencies.find((v) => v.agency_id === a) || S.me.agencies[0];
  if (!known) return draw();
  const other = S.agency !== known.agency_id;
  S.agency = known.agency_id;
  const may = known.may_manage || ["week", "fix", "time"].includes(page);
  if (a !== known.agency_id || !PAGES[page] || !may) { location.replace(link("week")); return; }
  const first = !S.page, moved = S.page !== page || S.arg !== (arg || "") || S.more !== (more || "") || other;
  const keep = S.page === page && !other && page !== "people";
  Object.assign(S, { page, arg: arg || "", more: more || "", error: "" });
  if (moved) Object.assign(S, { data: keep ? S.data : null, open: "", typed: {}, history: null, every: false });
  draw();
  if (moved && !first && !keep) { scrollTo(0, 0); $("#main")?.focus({ preventScroll: true }); }
  document.title = `${TITLE[page]}, hours`;
  load();
  if (other && page !== "fix") count();
}

async function boot() {
  try { S.me = await api("GET", "/agencies"); S.error = ""; } catch (e) { S.error = e.message; setTimeout(boot, 3000); }
  S.me ? route() : draw();
}

// ---------- doing ----------

async function act(f, said) {
  if (S.busy) return;
  S.busy = true; S.error = ""; draw();
  try { await f(); if (said) toast(said); } catch (e) { S.error = e.message; $("#main")?.scrollIntoView({ block: "start" }); } finally { S.busy = false; }
  draw();
}
const done = async () => { S.open = ""; S.typed = {}; S.history = null; await load(); if (S.page !== "fix") count(); };
const val = (f, n) => f.elements[n]?.value.trim() ?? "";
const whole = (t) => { if (!/^\d+$/.test(String(t).trim())) throw new Error("Type a whole number."); return Number(t); };

const clicks = {
  open: (b) => { S.open = S.open === b.dataset.v ? "" : b.dataset.v; S.error = ""; S.typed = {}; draw(); $("form.sheet input, form.sheet select")?.focus(); },
  close: () => { S.open = ""; S.error = ""; draw(); },
  okay: (b) => act(async () => { await post(`/duties/${id(b.dataset.id)}/okay`, { code: b.dataset.code }); await done(); }, "Left as it is"),
  phone: (b) => act(async () => { const d = S.data.duties[b.dataset.id]; await put(`/duties/${id(b.dataset.id)}`, { kind: d.kind, from: d.phone_from, to: d.phone_to, long: d.long, off: d.off, why: "The phone's time is right" }); await done(); }, "Taken from the phone"),
  notworked: (b) => act(async () => { await post(`/shifts/${id(b.dataset.id)}/not-worked`, { staff_id: b.dataset.staff }); await done(); }, "Kept"),
  history: (b) => act(async () => { S.history = { id: b.dataset.id, list: (await get(`/duties/${id(b.dataset.id)}/changes`)).changes }; }),
  approve: () => act(async () => { const s = S.data.sheet; await post(`/periods/${s.start_date}/approve`, { cents: s.cents }); await done(); if (S.arg !== s.start_date) location.hash = link("pay", s.start_date); }, "Approved"),
  undo: (b) => act(async () => { await post(`/others/${id(b.dataset.id)}/undo`, {}); await done(); }, "Taken back"),
  print: () => { S.every = true; draw(); print(); },
  addkind: () => act(async () => { readSetup(); S.data.draft.kinds.push({ key: "k" + Date.now().toString(36), name: "" }); draw(); $(`[name="kind-${S.data.draft.kinds.length - 1}"]`)?.focus(); }),
  dropkind: (b) => act(async () => { readSetup(); S.data.draft.kinds.splice(+b.dataset.i, 1); }),
  addextra: () => act(async () => { readSetup(); S.data.draft.extras.push({ name: "", cents: 100, from: 1140, to: 420, weekdays: [] }); }),
  dropextra: (b) => act(async () => { readSetup(); S.data.draft.extras.splice(+b.dataset.i, 1); }),
  morelog: () => act(async () => { S.log = [...S.log, ...(await get(`/events?before=${S.log.at(-1).seq}`)).events]; }),
};

const forms = {
  agencynew: (f) => act(async () => { await api("POST", "/agencies", { agency_id: val(f, "agency_id"), name: val(f, "name"), timezone: val(f, "timezone") }); await boot(); }),
  change: (f) => act(async () => {
    const a = val(f, "off_from"), z = val(f, "off_to");
    if (!a !== !z) throw new Error("Give both ends of the time off.");
    const body = { kind: val(f, "kind"), from: unwall(val(f, "from"), zone()), to: unwall(val(f, "to"), zone()), long: f.elements.long.checked, off: a ? [{ from: unwall(a, zone()), to: unwall(z, zone()) }] : [], why: val(f, "why") };
    if (f.dataset.id) await put(`/duties/${id(f.dataset.id)}`, body); else await post("/duties", { ...body, staff_id: f.dataset.staff || val(f, "staff_id"), shift_id: f.dataset.shift });
    await done();
  }, "Kept, with your reason"),
  remove: (f) => act(async () => { await post(`/duties/${id(f.dataset.id)}/remove`, { why: val(f, "why") }); await done(); }, "Taken out"),
  notwork: (f) => act(async () => { await post(`/classes/${id(f.dataset.id)}/not-work`, { staff_id: f.dataset.staff, why: val(f, "why") }); await done(); }, "Kept, with your reason"),
  span: (f) => { location.hash = link("time", val(f, "who"), `${val(f, "from")}_${val(f, "to")}`); },
  other: (f) => act(async () => {
    const k = S.data.kinds.find((x) => x.key === val(f, "kind")), o = { staff_id: val(f, "staff_id"), kind: k.key, on_date: val(f, "on_date"), note: val(f, "note"), minutes: 0, cents: 0, from_date: val(f, "from_date"), to_date: val(f, "to_date") };
    if (k.in_hours) { o.minutes = minutesOf(val(f, "hours")); if (!o.minutes) throw new Error("Type the hours, such as 8 or 7:30."); } else { o.cents = money(val(f, "amount")); if (!o.cents) throw new Error("Type the amount as dollars, such as 150."); }
    await post("/others", o); await done();
  }, "Added"),
  person: (f) => act(async () => {
    const p = S.data.people.find((x) => x.staff_id === f.dataset.id), body = { staff_id: f.dataset.id || val(f, "staff_id"), name: val(f, "name") || p?.name || "", active: f.elements.active.checked, exempt: f.elements.exempt.checked, agreed_on: val(f, "agreed_on") || null, agreed_until: val(f, "agreed_until") || null, kind: val(f, "kind"), payroll_id: val(f, "payroll_id"), note: val(f, "note") };
    const r = f.dataset.id ? await put(`/people/${id(f.dataset.id)}`, body) : await post("/people", body);
    await done(); if (!f.dataset.id) location.hash = link("people", r.staff_id);
  }, "Saved"),
  rate: (f) => act(async () => { const c = money(val(f, "rate")); if (!c) throw new Error("Type the rate as dollars, such as 24.50."); await post(`/people/${id(f.dataset.id)}/rates`, { kind: val(f, "kind"), from_date: val(f, "from_date"), cents: c }); f.reset(); await done(); }, "The rate is set"),
  setup: () => act(async () => { readSetup(); await put("/settings", { version: S.data.version, settings: S.data.draft }); await done(); }, "Saved"),
};

document.addEventListener("click", (e) => { const b = e.target.closest("button[data-do]"); if (b && clicks[b.dataset.do]) { e.preventDefault(); clicks[b.dataset.do](b); } });
document.addEventListener("submit", (e) => { const f = e.target; e.preventDefault(); if (forms[f.dataset.do]) forms[f.dataset.do](f); });
document.addEventListener("change", (e) => {
  const t = e.target, k = t.dataset.do;
  if (k === "agency") location.hash = `#/${id(t.value)}/week`;
  if (k === "period") location.hash = link("pay", t.value);
  if (k === "otherkind") { S.typed.kind = t.value; draw(); }
});
addEventListener("hashchange", route);
addEventListener("beforeprint", () => { if (S.page === "pay") { S.every = true; draw(); } });
setInterval(() => { if (S.page === "week" && !document.hidden && !S.busy && !S.open) load(); }, 60e3);
boot();
