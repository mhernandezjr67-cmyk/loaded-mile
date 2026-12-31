import { $, esc, morph, toast } from "./ui.js";
import { addDays, ahead, cap, counted, daysBetween, dollars, dueWords, gallons, gs1, inDays, miles, money, months, plural, tenths, WEEKS } from "./model.js";

const S = { me: null, agency: "", page: "", arg: "", data: null, error: "", busy: false, open: "", edit: null, typed: {}, added: [], only: {}, from: "", to: "", find: "", lots: null, log: null, scan: null, shelf: "", every: false };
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
const may = () => here()?.may_work;

// ---------- words ----------

const day = (d, how = "short") => (d ? new Date(d.slice(0, 10) + "T12:00:00").toLocaleDateString("en-US", { month: how, day: "numeric", ...(Math.abs(daysBetween(S.me.today, d.slice(0, 10))) < 180 ? {} : { year: "numeric" }) }) : "");
const when = (t) => (t ? new Date(t).toLocaleString("en-US", { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" }) : "");
const error = () => (S.error ? `<div class="alert" role="alert"><p>${esc(S.error)}</p></div>` : "");
const wait = `<p class="wait">Reading…</p>`;
const stateWord = (s, text) => (s === "late" ? `<span class="late">${esc(text)}</span>` : s === "soon" ? `<span class="soon">${esc(text)}</span>` : esc(text));
const list = (words) => (words.length < 2 ? words.join("") : `${words.slice(0, -1).join(", ")} and ${words.at(-1)}`);
const lower = (s) => (/^[A-Z][a-z]/.test(s) ? s[0].toLowerCase() + s.slice(1) : s);
const input = (name, label, extra = "", value) => `<label>${label}<input name="${name}"${value === undefined ? "" : ` value="${esc(value)}"`} ${extra}></label>`;
const option = (v, text, now) => `<option value="${esc(v)}"${v === now ? " selected" : ""}>${esc(text)}</option>`;
const doing = (text) => `<button class="main"${S.busy ? " disabled" : ""}>${text}</button>`;
const toggle = (name, text, kind = "plain") => `<button class="${kind}" data-do="open" data-v="${name}" aria-expanded="${S.open === name}">${text}</button>`;
const cancel = `<button type="button" class="link" data-do="close">Cancel</button>`;

// ---------- frame ----------

const NAV = [["today", "Today"], ["repairs", "Repairs"], ["supplies", "Supplies"], ["costs", "Costs"], ["setup", "Setup"], ["log", "Record of use"]];

function frame(main) {
  const on = { vehicle: "today", place: "supplies", work: "repairs" }[S.page] || S.page;
  return `<header><div class="bar"><a class="brand" href="${link("today")}">Vehicles and supplies</a>${S.me.agencies.length > 1 ? `<label>Agency<select data-do="agency">${S.me.agencies.map((a) => option(a.agency_id, a.name || a.agency_id, S.agency)).join("")}</select></label>` : `<span>${esc(here().name || S.agency)}</span>`}</div>
    <nav aria-label="Pages">${NAV.map(([p, t]) => `<a href="${link(p)}"${p === on ? ' aria-current="page"' : ""}>${t}</a>`).join("")}</nav></header>
    <main id="main" tabindex="-1">${main}</main>
    <footer><p>${may() ? "" : "Your sign-in may look here, and not change anything. "}Controlled drugs are counted in the drug log, and not here.</p></footer>`;
}

// ---------- today ----------

function todayPage() {
  const d = S.data;
  if (!d) return error() || wait;
  const vs = d.vehicles, names = Object.fromEntries(vs.map((v) => [v.vehicle_id, v.name])), on = vs.filter((v) => v.status === "in_service");
  const bad = d.unsafe_on_road.map((x) => names[x]);
  if (!vs.length) return `<h1>There is no vehicle here yet</h1><p>${d.other_parts.dispatch ? "They come from dispatch by themselves. The next look is within a minute." : "Add your first one. With dispatch running, they come from there."}</p>${error()}${may() ? newVehicle(true) : ""}`;
  const head = bad.length ? `${list(bad)} ${bad.length === 1 ? "is" : "are"} on the road and ${bad.length === 1 ? "is" : "are"} not safe` : on.length === vs.length ? `All ${vs.length} vehicles are on the road` : `${on.length} of ${vs.length} vehicles are on the road`;
  const sup = d.supplies, need = sup.need.filter((n) => n.items), old = sup.soon.filter((h) => h.days_left < 0), next = sup.soon.filter((h) => h.days_left >= 0);
  const parts = d.other_parts;
  return `<h1>${esc(head)}</h1>${bad.length ? `<p>A crew found something that makes ${bad.length === 1 ? "it" : "them"} unsafe to drive. Take ${bad.length === 1 ? "it" : "them"} off the road until it is repaired.</p>` : ""}${error()}${parts.trouble ? `<div class="alert"><p>${esc(cap(parts.trouble))}.</p><p>${/Choose one/.test(parts.trouble) ? `<a href="${link("setup", "days")}">Choose one now</a>` : "What comes from there may be old. It is tried again by itself."}</p></div>` : ""}
    <table class="fleet"><thead><tr><th>Vehicle</th><th>Now</th><th class="n">Miles</th><th>Wrong with it</th><th>Next service</th></tr></thead><tbody>${vs.map((v) => vehicleRow(v, d)).join("")}</tbody></table>
    ${may() ? `<div class="buttons">${toggle("vehicle", "Add a vehicle")}</div>${S.open === "vehicle" ? newVehicle() : ""}` : ""}
    <section>${aheadHTML(d)}</section>
    <section><h2>Supplies</h2>${parts.dispatch && !parts.charting ? `<p>Charts are not read yet, so what a trip uses does not come off by itself. Count after each shift.</p>` : ""}<div class="three">
      <div><h3>Fill up</h3><p>${need.length ? `${plural(need.length, "vehicle needs", "vehicles need")} something.` : "Every vehicle has what it should have."}</p>${need.length ? `<a href="${link("supplies")}">See what to bring</a>` : ""}</div>
      <div><h3>Use by</h3><p>${old.length ? `<span class="late">${plural(old.reduce((n, h) => n + h.n, 0), "thing")} past the date.</span> ` : ""}${next.length ? `${plural(next.length, "lot expires", "lots expire")} within ${daysFor(d)} days.` : old.length ? "" : "Nothing expires soon."}</p>${sup.soon.length ? `<a href="${link("supplies", "expiring")}">See which ones</a>` : ""}</div>
      <div><h3>Order</h3><p>${sup.order.length ? `${plural(sup.order.length, "item is", "items are")} running low, ${dollars(sup.order.reduce((n, o) => n + o.cents, 0))} in all.` : "Nothing has to be ordered."}</p>${sup.order.length ? `<a href="${link("supplies", "order")}">See the order</a>` : ""}</div></div></section>`;
}
const daysFor = (d) => d.supplies.warn_days ?? 60;

function vehicleRow(v, d) {
  const faults = d.faults.filter((f) => f.vehicle_id === v.vehicle_id), next = d.services.find((s) => s.vehicle_id === v.vehicle_id), job = d.work.find((w) => w.vehicle_id === v.vehicle_id), seen = d.checked[v.vehicle_id];
  const gap = seen && v.status === "in_service" ? (Date.now() - Date.parse(seen)) / 864e5 : 0;
  return `<tr data-k="${esc(v.vehicle_id)}"><th scope="row"><a href="${link("vehicle", v.vehicle_id)}">${esc(v.name)}</a><small>${esc(v.level)}</small></th>
    <td><span class="${v.status === "in_service" ? "on" : "off"}">${v.status === "in_service" ? "On the road" : "Off the road"}</span>${v.status_note ? `<small>${esc(v.status_note)}</small>` : ""}${job ? `<small>With ${esc(job.shop || "a mechanic")} since ${esc(day(localDay(job.opened_at)))}</small>` : ""}${v.dispatch_not_told ? `<small>Dispatch has not heard yet</small>` : ""}${gap > 2 ? `<small class="late">Not checked since ${esc(day(localDay(seen)))}</small>` : ""}</td>
    <td class="n opt">${miles(v.odometer_tenths)}</td>
    <td class="long">${faults.length ? faults.map((f) => `<div>${f.unsafe ? `<span class="late">${esc(f.label)}</span>` : esc(f.label)}</div>`).join("") : `<span class="mute">Nothing known</span>`}</td>
    <td class="long">${next ? `${esc(next.name)}<small>${stateWord(next.state, dueWords(next))}</small>` : `<span class="mute">Nothing soon</span>`}</td></tr>`;
}
const localDay = (t) => { const n = new Date(t); return `${n.getFullYear()}-${String(n.getMonth() + 1).padStart(2, "0")}-${String(n.getDate()).padStart(2, "0")}`; };

const x = (d) => (d < 0 ? 3.5 : 7 + 1.5 + (d / (WEEKS * 7)) * 90);

function aheadHTML(d) {
  const rows = ahead(d.vehicles, d.services_all, d.papers_all, S.me.today), ms = months(S.me.today);
  const word = (g) => list(g.marks.map((m) => (m.kind === "paper" ? `${m.name} ${m.day < 0 ? "ended" : "ends"}` : `${m.name}${g.day < 0 ? " late" : ""}`)));
  const date = (g) => (g.day < 0 ? "" : day(addDays(S.me.today, g.day))), full = (g) => esc([word(g), date(g)].filter(Boolean).join(", "));
  return `<h2>The next 12 weeks</h2><p>Service and papers, by the date they are likely due at the miles each vehicle drives now. Round marks are service, square ones are papers. A mark with a number is that many things within a few days, for one visit.</p>
    <figure class="ahead"><div class="line names"><span></span><div class="track" aria-hidden="true"><span class="opt" data-left="0">Late</span>${ms.map((m) => `<span data-left="${x(m.day) - 1.5}">${m.name}</span>`).join("")}</div></div>
    ${rows.map((r) => `<div class="line" data-k="${esc(r.vehicle.vehicle_id)}"><a href="${link("vehicle", r.vehicle.vehicle_id)}">${esc(r.vehicle.name)}</a><div class="track">${ms.map((m) => `<i class="month" data-left="${x(m.day) - 1.5}"></i>`).join("")}${r.groups.map((g) => { const state = g.day < 0 ? " over" : g.marks.some((m) => m.state === "soon") ? " soonest" : "", text = full(g); return `<a class="mark${state}${g.marks.every((m) => m.kind === "paper") ? " paper" : ""}" data-left="${x(g.day)}" href="${link("vehicle", r.vehicle.vehicle_id)}" title="${text}" aria-label="${esc(r.vehicle.name)}: ${text}">${g.marks.length > 1 ? g.marks.length : ""}</a>`; }).join("")}</div></div>`).join("")}</figure>
    <ul class="what">${rows.filter((r) => r.groups.length).map((r) => `<li><strong>${esc(r.vehicle.name)}:</strong> ${r.groups.map((g) => (g.day < 0 ? `<span class="late">${full(g)}</span>` : full(g))).join("; ")}</li>`).join("") || `<li>Nothing is due.</li>`}</ul>
    ${d.papers_all.filter((p) => !p.vehicle_id && p.state !== "ok").map((p) => `<p>For the whole agency: ${esc(p.what)} ${stateWord(p.state, `ends ${inDays(p.days_left)}`)}</p>`).join("")}`;
}

const newVehicle = (first) => `<form class="sheet" data-do="newvehicle" data-k="f-newvehicle"><h2>Add a vehicle</h2><div class="fields">${input("name", "Name", "required maxlength=60")}<label>Kind<select name="level">${["ALS", "BLS", "CCT", "WC"].map((l) => option(l, { ALS: "ALS ambulance", BLS: "BLS ambulance", CCT: "Critical care", WC: "Wheelchair van" }[l])).join("")}</select></label>${input("miles", "Miles on it now", 'inputmode="decimal" required')}</div><div class="buttons">${doing("Add it")}${first ? "" : cancel}</div></form>`;

// ---------- one vehicle ----------

function vehiclePage() {
  const d = S.data;
  if (!d) return error() || wait;
  const v = d.vehicle, open = d.faults.filter((f) => f.status === "open"), past = d.faults.filter((f) => f.status !== "open"), jobs = d.work.filter((w) => w.status === "open"), off = v.status !== "in_service", unsafe = open.filter((f) => f.unsafe);
  const names = Object.fromEntries(d.all_services.map((s) => [s.service_id, s.name]));
  return `<a class="back" href="${link("today")}">All vehicles</a><div class="title"><div><h1>${esc(v.name)}</h1><p><span class="${off ? "off" : "on"}">${off ? "Off the road" : "On the road"}</span> since ${esc(when(v.status_at))}${v.status_note ? `. ${esc(v.status_note)}` : ""}${v.dispatch_not_told ? ". Dispatch has not heard yet" : ""}</p></div>
      ${may() ? `<div class="buttons">${off ? `<button class="${unsafe.length ? "plain" : "main"}" data-do="backon"${S.busy ? " disabled" : ""}>Put it back on the road</button>` : toggle("off", "Take it off the road", unsafe.length ? "main" : "plain")}${toggle("reading", "Write down the miles")}<a class="plain" href="${link("place", d.place_id)}">Supplies on it</a></div>` : ""}</div>${error()}${S.open === "sure" ? `<div class="sheet"><p>Is the number right all the same? Say yes after a new odometer, or when an earlier reading was wrong.</p><div class="buttons"><button class="main" data-do="sure">Yes, ${esc(S.typed.reading)} miles is right</button>${cancel}</div></div>` : ""}
    ${S.open === "off" ? `<form class="sheet" data-do="takeoff" data-k="f-takeoff">${input("note", "Why is it off the road?", 'required maxlength="300"', unsafe.length ? unsafe.map((f) => f.label).join(", ") : undefined)}<p class="mute">Dispatch hears this and gives it no more trips.</p><div class="buttons">${doing("Take it off the road")}${cancel}</div></form>` : ""}
    ${S.open === "reading" ? `<form class="sheet" data-do="reading" data-k="f-reading">${input("miles", "Miles on it now", 'inputmode="decimal" required')}<div class="buttons">${doing("Save")}${cancel}</div></form>` : ""}
    ${jobs.map((w) => jobHTML(w, d)).join("")}
    <section><h2>What is wrong</h2>${open.length ? `<form data-do="towork" data-k="f-towork"><ul class="rows">${open.map((f) => faultHTML(f, d)).join("")}</ul>${may() && open.some((f) => !f.work_id) ? `<div class="fields">${input("shop", "Who repairs it", 'maxlength="100" placeholder="A shop or a person"')}<label class="tick"><input type="checkbox" name="off"${unsafe.length || off ? " checked" : ""}> Off the road until then</label></div><div class="buttons">${doing("Send the ticked ones to repair")}</div>` : ""}</form>` : `<p>Crews have reported nothing that is still open.</p>`}
      ${may() ? `<div class="buttons">${toggle("fault", "Something is wrong")}</div>${S.open === "fault" ? `<form class="sheet" data-do="fault" data-k="f-fault">${input("what", "What is wrong?", 'required maxlength="300"')}<label class="tick"><input type="checkbox" name="unsafe"> It is not safe to drive</label><div class="buttons">${doing("Write it down")}${cancel}</div></form>` : ""}` : ""}</section>
    <section><h2>Service</h2>${d.services.length ? `<div class="roll" tabindex="0" role="group" aria-label="Service"><table><thead><tr><th>Service</th><th>Due</th><th class="n">At miles</th><th>Likely</th><th>Last done</th></tr></thead><tbody>${d.services.map((s) => `<tr data-k="${esc(s.service_id)}"><th scope="row">${esc(s.name)}</th><td>${stateWord(s.state, dueWords(s))}</td><td class="n">${miles(s.due_odometer_tenths)}</td><td>${s.expected_on && s.state !== "late" ? esc(day(s.expected_on)) : ""}</td><td>${s.never ? `<span class="mute">Not known. Counted from the day it was added here.</span>` : `${esc(day(s.last_on))} at ${miles(s.last_odometer_tenths)}`}</td></tr>`).join("")}</tbody></table></div><p class="mute">${d.tenths_a_day ? `It drives about ${miles(d.tenths_a_day)} miles a day.` : ""}</p>` : `<p>No service is planned. Add the kinds of service under <a href="${link("setup")}">Setup</a>.</p>`}
      ${may() && d.services.length ? `<div class="buttons">${toggle("done", "A service was done")}${toggle("plan", "Book a visit to the shop")}</div>${S.open === "done" ? `<form class="sheet" data-do="done" data-k="f-done"><p>For something done before, or with no job here. When a job is open, close the job instead.</p><div class="fields"><label>Service<select name="service">${d.services.map((s) => option(s.service_id, s.name)).join("")}</select></label>${input("on", "On", `type="date" required max="${S.me.today}"`, S.me.today)}${input("miles", "At miles", 'inputmode="decimal" required', miles(v.odometer_tenths))}</div><div class="buttons">${doing("Write it down")}${cancel}</div></form>` : ""}
      ${S.open === "plan" ? `<form class="sheet" data-do="plan" data-k="f-plan">${input("what", "What has to be done", 'required maxlength="500"', list(d.services.filter((s) => s.state !== "ok").map((s) => s.name)))}<div class="fields">${input("shop", "Who does it", 'maxlength="100"')}<label class="tick"><input type="checkbox" name="off"> Off the road until then</label></div><div class="buttons">${doing("Open the job")}${cancel}</div></form>` : ""}` : ""}</section>
    <div class="two"><section><h2>Papers</h2>${d.papers.length ? `<ul class="rows">${d.papers.map((p) => `<li data-k="${esc(p.paper_id)}" class="row"><span>${esc(p.what)}<small>${esc(p.number)}</small></span><span>${stateWord(p.state, `${p.days_left < 0 ? "Ended" : "Ends"} ${day(p.ends)}`)}</span></li>`).join("")}</ul>` : `<p>None are written down.</p>`}<p><a href="${link("setup", "papers")}">Add or renew a paper</a></p></section>
      <section><div class="row"><h2>About it</h2>${may() ? `<button class="link" data-do="open" data-v="about" aria-expanded="${S.open === "about"}">Change</button>` : ""}</div>${S.open === "about" ? aboutForm(v) : `<dl>${[["Make and model", [v.year, v.make, v.model].filter(Boolean).join(" ")], ["VIN", v.vin], ["Plate", v.plate], ["Call sign", v.call_sign], ["Note", v.note]].map(([k, t]) => `<div><dt>${k}</dt><dd>${t ? esc(t) : `<span class="mute">Not given</span>`}</dd></div>`).join("")}</dl>${v.call_sign ? "" : `<p class="mute">Give the call sign that crews write on a chart. Without it, supplies used on a chart cannot be taken off this vehicle.</p>`}`}</section></div>
    <section><details data-k="past"><summary>What was before</summary>
      ${past.length || d.work.length > jobs.length ? `<ul class="rows">${[...d.work.filter((w) => w.status !== "open").map((w) => ({ t: w.closed_at, h: `<strong>${esc(w.what)}</strong><small>${w.status === "done" ? `Done ${esc(day(w.done_on))} at ${miles(w.odometer_tenths)} miles, signed by ${esc(w.signed_by)}, ${dollars(w.parts_cents + w.labor_cents)}` : "Not needed"}${w.note ? `. ${esc(w.note)}` : ""}</small>` })), ...past.map((f) => ({ t: f.closed_at, h: `${esc(f.label)}${f.note ? `: ${esc(f.note)}` : ""}<small>${f.status === "fixed" ? "Repaired" : "Nothing was wrong"} ${esc(when(f.closed_at))}, ${esc(f.closed_by)}${f.closed_note ? `. ${esc(f.closed_note)}` : ""}</small>` }))].sort((a, b) => b.t.localeCompare(a.t)).map((e) => `<li>${e.h}</li>`).join("")}</ul>` : `<p>Nothing yet.</p>`}
      <h3>Checks by crews</h3><ul class="rows">${d.reports.map((r) => `<li class="row"><span>${esc(when(r.at))}, ${esc(r.staff_id)}</span><span>${r.kind === "breakdown" ? `<span class="late">Breakdown</span>` : r.problems ? plural(r.problems, "problem") : "All right"}</span></li>`).join("") || `<li>None yet.</li>`}</ul>
      <h3>Miles written down</h3><ul class="rows">${d.readings.map((r) => `<li class="row"><span>${esc(when(r.at))}, ${esc({ crew: "crew", check: "daily check", breakdown: "breakdown", repair: "repair" }[r.source] || r.source)}</span><span>${miles(r.odometer_tenths)}${r.doubt ? ` <span class="late">not counted: ${esc(r.doubt)}</span>` : ""}</span></li>`).join("")}</ul></details></section>`;
}

const aboutForm = (v) => `<form data-do="about" data-k="f-about"><div class="fields">${v.in_dispatch ? "" : input("name", "Name", "required", v.name)}${input("call_sign", "Call sign on charts", "", v.call_sign)}${input("year", "Year", 'inputmode="numeric"', v.year ?? "")}${input("make", "Make", "", v.make)}${input("model", "Model", "", v.model)}${input("vin", "VIN", 'maxlength="17"', v.vin)}${input("plate", "Plate", "", v.plate)}${v.in_dispatch ? "" : `<label class="tick"><input type="checkbox" name="active"${v.active ? " checked" : ""}> In use</label>`}<label class="wide">Note<textarea name="note" rows="2">${esc(v.note)}</textarea></label></div>${v.in_dispatch ? `<p class="mute">Its name and kind come from dispatch.</p>` : ""}<div class="buttons">${doing("Save")}${cancel}</div></form>`;

function faultHTML(f, d) {
  const again = f.again && d.faults.find((x) => x.fault_id === f.again), waiting = !f.work_id;
  return `<li data-k="${esc(f.fault_id)}"><div class="row"><${waiting && may() ? "label" : "span"} class="tick">${waiting && may() ? `<input type="checkbox" name="fault" value="${esc(f.fault_id)}" checked>` : ""}<span><strong>${esc(f.label)}</strong>${f.note ? ` ${esc(f.note)}` : ""}<small>${f.times === 1 ? `Reported ${esc(when(f.first_at))}` : `Reported ${f.times} times since ${esc(when(f.first_at))}, last ${esc(when(f.last_at))}`}${f.ok_since ? `. A crew found nothing on ${esc(when(f.ok_since))}` : ""}${waiting ? "" : ". In repair"}</small>${f.again ? `<small class="late">This was repaired before${again ? `, on ${esc(day(localDay(again.closed_at)))} by ${esc(again.closed_by)}` : ""}, and it is back.</small>` : ""}</span></${waiting && may() ? "label" : "span"}><span>${f.unsafe ? `<span class="late">Not safe to drive</span>` : ""}</span></div>
    ${may() && waiting ? (S.open === "none:" + f.fault_id ? `<div class="buttons"><input data-none aria-label="How do you know that nothing is wrong?" placeholder="How do you know?" maxlength="300"><button type="button" class="plain" data-do="none" data-id="${esc(f.fault_id)}">Close it</button>${cancel}</div>` : `<button type="button" class="link" data-do="open" data-v="none:${esc(f.fault_id)}">Nothing is wrong</button>`) : ""}</li>`;
}

// ---------- repairs ----------

function jobHTML(w, d) {
  const v = d.vehicle || d.vehicles.find((x) => x.vehicle_id === w.vehicle_id), faults = d.faults.filter((f) => f.work_id === w.work_id && f.status === "open"), due = d.services.filter((s) => s.vehicle_id === w.vehicle_id), key = "finish:" + w.work_id, no = "cancel:" + w.work_id;
  return `<section class="sheet" data-k="${esc(w.work_id)}"><div class="row"><h2>${d.vehicle ? "In repair" : `<a href="${link("vehicle", v.vehicle_id)}">${esc(v.name)}</a>`}: ${esc(w.what)}</h2><span class="mute">${esc(w.shop || "No shop named")}, since ${esc(when(w.opened_at))}</span></div>${faults.length ? `<p>${esc(cap(list(faults.map((f) => lower(f.label) + (f.note ? ` (${f.note})` : "")))))}</p>` : ""}
    ${S.open === key ? `<form data-do="finish" data-k="f-finish-${esc(w.work_id)}" data-id="${esc(w.work_id)}">${faults.length ? `<h3>Repaired</h3>${faults.map((f) => `<label class="tick"><input type="checkbox" name="fixed" value="${esc(f.fault_id)}" checked> ${esc(f.label)}</label>`).join("")}` : ""}
      ${due.length ? `<h3>Service done</h3>${due.map((s) => `<label class="tick"><input type="checkbox" name="service" value="${esc(s.service_id)}"${!faults.length && s.state !== "ok" ? " checked" : ""}> <span>${esc(s.name)} <span class="mute">${esc(dueWords(s))}</span></span></label>`).join("")}` : ""}
      <div class="fields">${input("on", "Done on", `type="date" required max="${S.me.today}"`, S.me.today)}${input("miles", "Miles on it", 'inputmode="decimal"', miles(v.odometer_tenths))}${input("signed", "Name of the mechanic", 'required maxlength="100"')}${input("parts", "Parts, in dollars", 'inputmode="decimal"')}${input("labor", "Labor, in dollars", 'inputmode="decimal"')}<label class="wide">What was done<textarea name="note" rows="2" maxlength="1000"></textarea></label></div>
      ${v.status === "in_service" ? "" : `<label class="tick"><input type="checkbox" name="back" checked> Put it back on the road</label>`}<div class="buttons">${doing("Close the job")}${cancel}</div></form>`
    : S.open === no ? `<form data-do="cancelwork" data-k="f-cancelwork" data-id="${esc(w.work_id)}">${input("note", "Why is it not needed?", 'required maxlength="300"')}<div class="buttons">${doing("Close it without repair")}${cancel}</div></form>`
    : may() ? `<div class="buttons">${toggle(key, "It is done", "main")}<button class="link" data-do="open" data-v="${esc(no)}">It is not needed</button></div>` : ""}</section>`;
}

function repairsPage() {
  const d = S.data;
  if (!d) return error() || wait;
  const open = d.work.filter((w) => w.status === "open"), past = d.work.filter((w) => w.status !== "open"), wait2 = d.faults.filter((f) => !f.work_id), names = Object.fromEntries(d.vehicles.map((v) => [v.vehicle_id, v]));
  return `<h1>${open.length ? `${plural(open.length, "job is", "jobs are")} open` : "Nothing is in repair"}</h1>${error()}${open.map((w) => jobHTML(w, d)).join("")}
    <section><h2>Not sent to repair yet</h2>${wait2.length ? `<ul class="rows">${wait2.map((f) => `<li class="row" data-k="${esc(f.fault_id)}"><span><a href="${link("vehicle", f.vehicle_id)}">${esc(names[f.vehicle_id]?.name)}</a> ${esc(f.label)}${f.note ? `: ${esc(f.note)}` : ""}<small>Since ${esc(when(f.first_at))}</small></span>${f.unsafe ? `<span class="late">Not safe to drive</span>` : ""}</li>`).join("")}</ul>` : `<p>Nothing is waiting.</p>`}</section>
    <section><h2>Done</h2>${past.length ? `<div class="roll" tabindex="0" role="group" aria-label="Done jobs"><table><thead><tr><th>Date</th><th>Vehicle</th><th>What</th><th>Signed by</th><th class="n">Cost</th></tr></thead><tbody>${past.slice(0, S.every ? 300 : 20).map((w) => `<tr data-k="${esc(w.work_id)}"><td>${esc(day(w.done_on || localDay(w.closed_at)))}</td><td><a href="${link("vehicle", w.vehicle_id)}">${esc(names[w.vehicle_id]?.name)}</a></td><td>${esc(w.what)}${w.note ? `<small>${esc(w.note)}</small>` : ""}</td><td>${w.status === "done" ? esc(w.signed_by) : `<span class="mute">Not needed</span>`}</td><td class="n">${w.status === "done" ? dollars(w.parts_cents + w.labor_cents) : ""}</td></tr>`).join("")}</tbody></table></div>${past.length > 20 && !S.every ? `<button class="plain" data-do="every">Show all ${past.length}</button>` : ""}` : `<p>No job is done yet.</p>`}</section>`;
}

// ---------- supplies ----------

const SUP = [["", "Fill up"], ["expiring", "Use by"], ["order", "Order"], ["find", "Find a lot"], ["places", "All places"]];

function suppliesPage() {
  const d = S.data;
  if (!d) return error() || wait;
  const item = Object.fromEntries(d.items.map((i) => [i.item_id, i])), place = Object.fromEntries(d.places.map((p) => [p.place_id, p]));
  const head = { "": "What to bring to each vehicle", expiring: "What expires", order: "What to order", find: "Where is a lot?", places: "All places" }[S.arg] || "Supplies";
  const tabs = `<div class="tabs">${SUP.map(([k, t]) => `<a href="${k ? link("supplies", k) : link("supplies")}"${S.arg === k ? ' aria-current="page"' : ""}>${t}</a>`).join("")}</div>`;
  if (!d.items.length) return `<h1>No supplies are set up yet</h1>${error()}<p>Start with a list of 28 usual things, and change the numbers to your own. Or type in your own list.</p><div class="buttons">${may() ? `<button class="main" data-do="usualitems">Start with the usual list</button>` : ""}<a class="plain" href="${link("setup", "items")}">Type in my own</a></div>`;
  const body = {
    "": () => {
      const need = d.need.filter((n) => place[n.place_id].vehicle_id && n.lines.length), shelves = d.places.filter((p) => !p.vehicle_id && p.active);
      return `${need.length ? need.map((n) => fillHTML(n, item, place, shelves)).join("") : `<p>Every vehicle has what it should have.</p>`}`;
    },
    expiring: () => `<p>What is past its date does not count as there. Take it off, then fill up.</p>${d.soon.length ? `<div class="roll" tabindex="0" role="group" aria-label="What expires"><table><thead><tr><th>Item</th><th>Where</th><th>Lot</th><th>Expires</th><th class="n">How many</th><td></td></tr></thead><tbody>${d.soon.map((h) => `<tr data-k="${esc(h.place_id + h.lot_id)}"><th scope="row">${esc(item[h.item_id].name)}</th><td><a href="${link("place", h.place_id)}">${esc(place[h.place_id].name)}</a></td><td>${esc(h.lot)}</td><td>${stateWord(h.days_left < 0 ? "late" : h.days_left < 30 ? "soon" : "ok", day(h.expires))}</td><td class="n">${h.n}</td><td>${may() && h.days_left < 0 ? `<button class="plain" data-do="waste" data-place="${esc(h.place_id)}" data-lot="${esc(h.lot_id)}" data-n="${h.n}">Taken off</button>` : ""}</td></tr>`).join("")}</tbody></table></div>` : `<p>Nothing expires within ${d.settings.expire_warn} days.</p>`}`,
    order: () => orderHTML(d, item),
    find: () => `<p>For a recall: where the lot is now, and which trips it was booked on. A chart does not say which lot was used, so the program takes the one that expires first. Look at the patients of both lots when a vehicle had two.</p><form data-do="findlot" data-k="f-findlot" class="buttons"><input name="q" aria-label="Lot number" placeholder="Lot number, or a part of it" value="${esc(S.find)}" required minlength="2">${doing("Find")}</form>${S.lots ? (S.lots.length ? `<ul class="rows">${S.lots.map((l) => `<li data-k="${esc(l.lot_id)}"><div class="row"><strong>${esc(item[l.item_id].name)}, lot ${esc(l.lot)}</strong><span class="mute">${l.expires ? `Expires ${esc(day(l.expires))}` : ""}</span></div><p>${l.here.length ? `Now: ${l.here.map((h) => `${h.n} on <a href="${link("place", h.place_id)}">${esc(place[h.place_id].name)}</a>`).join(", ")}.` : "None is left."}</p>${l.trips.length ? `<details><summary>${plural(l.trips.length, "trip")} may have used it</summary><ul class="what">${l.trips.map((t) => `<li>${esc(t.trip_id)}, ${esc(day(t.date))}${t.n > 1 ? `, ${t.n}` : ""}</li>`).join("")}</ul></details>` : `<p class="mute">No trip used it.</p>`}</li>`).join("")}</ul>` : `<p>No lot has that number.</p>`) : ""}`,
    places: () => `<table><thead><tr><th>Place</th><th>To bring</th><th class="opt">Last counted</th></tr></thead><tbody>${d.places.filter((p) => p.active).map((p) => { const n = d.need.find((z) => z.place_id === p.place_id); return `<tr data-k="${esc(p.place_id)}"><th scope="row"><a href="${link("place", p.place_id)}">${esc(p.name)}</a>${p.vehicle_id ? "" : `<small>Shelf</small>`}</th><td>${n?.items ? plural(n.items, "item") : `<span class="mute">Nothing</span>`}${n?.expired ? `<small class="late">${n.expired} expired</small>` : ""}</td><td class="opt">${p.counted_at ? esc(when(p.counted_at)) : `<span class="mute">Never</span>`}</td></tr>`; }).join("")}</tbody></table><p><a href="${link("setup", "places")}">Add a shelf</a></p>`,
  }[S.arg];
  const un = d.not_on_books.length && S.arg === "" ? `<div class="alert"><p>Charts used things that the books say were not there: ${list([...new Set(d.not_on_books.map((u) => u.place_id))].map((p) => `<a href="${link("place", p)}">${esc(place[p].name)}</a>`))}. Count there, and the books are right again.</p></div>` : "";
  return `<h1>${head}</h1>${tabs}${error()}${un}${(body || (() => ""))()}`;
}

function fillHTML(n, item, place, shelves) {
  const p = place[n.place_id], from = S.shelf || shelves[0]?.place_id;
  return `<form class="sheet" data-do="fill" data-id="${esc(p.place_id)}" data-k="${esc(p.place_id)}"><div class="row"><h2><a href="${link("place", p.place_id)}">${esc(p.name)}</a></h2><span class="mute">${plural(n.lines.length, "item")}</span></div>
    <table><thead><tr><th>Item</th><th class="n opt">Has</th><th class="n opt">Should have</th><th class="n">Bring</th></tr></thead><tbody>${n.lines.map((l) => { const i = item[l.item_id]; return `<tr data-k="${esc(l.item_id)}"><th scope="row">${esc(i.name)}</th><td class="n opt">${l.good}</td><td class="n opt">${l.want}</td><td class="n"><input inputmode="numeric" name="n-${esc(l.item_id)}" value="${l.bring}" aria-label="Bring ${esc(i.name)}"></td></tr>`; }).join("")}</tbody></table>
    ${may() ? (shelves.length ? `<div class="buttons">${shelves.length > 1 ? `<label class="tick">From<select name="from">${shelves.map((s) => option(s.place_id, s.name, from)).join("")}</select></label>` : `<input type="hidden" name="from" value="${esc(from)}">`}${doing("I put these on")}<button type="button" class="link" data-do="print">Print</button></div>` : `<p>Add a shelf first, under <a href="${link("setup", "places")}">Setup</a>, so that there is a place to take them from.</p>`) : ""}</form>`;
}

function orderHTML(d, item) {
  const total = d.order.reduce((n, o) => n + o.cents, 0);
  return `<p>Made from what was used in the last 90 days, what vehicles still need, and ${plural(d.settings.lead_days, "day")} for an order to come.</p>${d.order.length ? `<form data-do="ordered" data-k="f-ordered"><div class="roll" tabindex="0" role="group" aria-label="What to order"><table><thead><tr><th>Item</th><th class="n opt">On the shelf</th><th class="n opt">For vehicles</th><th class="n opt">On the way</th><th class="n opt">Used in 90 days</th><th class="n">Order</th><th class="n">Cost</th></tr></thead><tbody>${d.order.map((o) => { const i = item[o.item_id]; return `<tr data-k="${esc(o.item_id)}"><th scope="row">${esc(i.name)}<small>${esc(i.unit)}</small></th><td class="n opt">${o.on_shelves}</td><td class="n opt">${o.for_vehicles}</td><td class="n opt">${o.coming || ""}</td><td class="n opt">${o.used_90_days}</td><td class="n"><input inputmode="numeric" name="n-${esc(o.item_id)}" value="${o.order}" aria-label="Order ${esc(i.name)}"></td><td class="n">${dollars(o.cents)}</td></tr>`; }).join("")}</tbody><tfoot><tr><th colspan="1">In all</th><td class="opt" colspan="4"></td><td></td><td class="n">${dollars(total)}</td></tr></tfoot></table></div>
    <div class="buttons">${may() ? doing("I ordered these") : ""}<a class="plain" href="/api${at("/supplies?as=csv")}" download>Save as a spreadsheet</a><button type="button" class="link" data-do="print">Print</button></div></form>` : `<p><strong>Nothing has to be ordered.</strong></p>`}
    ${d.coming.length ? `<section><h2>On the way</h2><ul class="rows">${d.coming.map((c) => `<li class="row" data-k="${esc(c.order_id)}"><span>${c.left} ${esc(item[c.item_id].name)}${c.left < c.n ? ` <span class="mute">of ${c.n}</span>` : ""}<small>Ordered ${esc(day(localDay(c.at)))}, ${esc(c.by)}${c.late ? `. <span class="late">It should be here by now</span>` : ""}</small></span>${may() ? `<button class="link" data-do="notcoming" data-id="${esc(c.order_id)}">It does not come</button>` : ""}</li>`).join("")}</ul></section>` : ""}`;
}

// ---------- one place ----------

const WHY = { received: "Received", moved: "Moved", used: "Used", given_back: "Chart corrected", counted: "Counted", expired: "Expired", damaged: "Damaged", recalled: "Recalled", not_on_books: "Used, and not on the books", before_count: "Used before the last count" };
const lotText = (h) => `${h.lot ? `Lot ${esc(h.lot)}, ` : ""}${h.expires ? stateWord(h.days_left < 0 ? "late" : h.days_left < 30 ? "soon" : "ok", `${h.days_left < 0 ? "expired" : "until"} ${day(h.expires)}`) : "No date"}`;

function placePage() {
  const d = S.data;
  if (!d) return error() || wait;
  const p = d.place, item = Object.fromEntries(d.setup.items.map((i) => [i.item_id, i])), places = Object.fromEntries(d.setup.places.map((q) => [q.place_id, q])), count = S.open === "count";
  const extra = count ? S.added.filter((a) => !d.lines.some((l) => l.item_id === a.item_id)) : [];
  const line = (l) => `<tr data-k="${esc(l.item_id)}"><th scope="row">${esc(item[l.item_id].name)}<small>${esc(item[l.item_id].unit)}</small></th>${count ? "" : `<td class="n">${l.good}${l.expired ? `<small class="late">${l.expired} expired</small>` : ""}</td><td class="n opt">${l.want}</td>`}
    <td><ul class="lots">${(l.lots.length ? l.lots : count && !item[l.item_id].dated ? [{ lot_id: "none:" + l.item_id, lot: "", expires: "", n: 0, bare: true }] : []).map((h) => `<li>${count ? `<span>${h.lot || h.expires ? lotText(h) : "How many"}</span><input inputmode="numeric" data-count="${esc(h.lot_id)}" value="${esc(S.typed[h.lot_id] ?? "")}" aria-label="${esc(item[l.item_id].name)}${h.lot ? `, lot ${esc(h.lot)}` : ""}">` : `${l.lots.length > 1 ? `${h.n}: ` : ""}${lotText(h)}${may() ? ` <button class="link" data-do="lot" data-id="${esc(h.lot_id)}">Move or take off</button>` : ""}${S.open === "lot:" + h.lot_id ? lotForm(h, p, d) : ""}`}</li>`).join("")}${count ? S.added.map((a, i) => (a.item_id === l.item_id ? `<li><span>Lot ${esc(a.lot)}, until ${esc(day(a.expires))} <button type="button" class="link" data-do="dropadded" data-i="${i}">Remove</button></span><strong>${a.n}</strong></li>` : "")).join("") : ""}</ul>${!l.lots.length && !count ? `<span class="mute">None</span>` : ""}</td></tr>`;
  const un = d.not_on_books;
  return `<a class="back" href="${link("supplies", "places")}">All places</a><div class="title"><div><h1>Supplies on ${esc(p.name)}</h1><p>${p.counted_at ? `Counted ${esc(when(p.counted_at))}.` : "Never counted."}</p></div>${may() && !count ? `<div class="buttons">${toggle("receive", p.vehicle_id ? "Something came" : "A delivery came", p.vehicle_id ? "plain" : "main")}${toggle("count", "Count")}${p.vehicle_id ? `<a class="plain" href="${link("vehicle", p.vehicle_id)}">The vehicle</a>` : ""}</div>` : ""}</div>${error()}
    ${un.length ? `<div class="alert"><p>Charts used more than the books say was here: ${esc(un.map((u) => `${item[u.item_id].name}, ${u.n}`).join("; "))}. Count, and the books are right again.</p></div>` : ""}
    ${S.open === "receive" ? receiveForm(d, false) : ""}
    ${count ? `<div class="sheet"><p>Type how many are there. An item with every box empty is left as it is. Type 0 when there is none.</p>${receiveForm(d, true)}</div>` : ""}
    ${d.lines.length || extra.length ? `<form data-do="countdone" data-k="f-countdone"${count ? ' class="count"' : ""}><table><thead><tr><th>Item</th>${count ? "<th>On the books, and what you found</th>" : `<th class="n">Good</th><th class="n opt">Should have</th><th>Lots</th>`}</tr></thead><tbody>${d.lines.map(line).join("")}${[...new Set(extra.map((a) => a.item_id))].map((i) => line({ item_id: i, lots: [], want: 0, good: 0, expired: 0 })).join("")}</tbody></table>${count ? `<div class="buttons">${doing("Save the count")}<button type="button" class="link" data-do="close">Stop counting</button></div>` : ""}</form>` : `<p>Nothing is here, and nothing should be.</p>`}
    ${count ? "" : `<section><details data-k="moves"><summary>What came and went</summary><ul class="rows">${d.moves.slice(0, 80).map((m) => `<li class="row"><span>${esc(WHY[m.why])}: ${m.n} ${esc(item[m.item_id]?.name)}${m.lot ? `, lot ${esc(m.lot)}` : ""}<small>${m.why === "moved" ? (m.to_place === p.place_id ? `From ${esc(places[m.from_place]?.name)}` : `To ${esc(places[m.to_place]?.name)}`) + ", " : ""}${m.trip_id ? `trip ${esc(m.trip_id)}` : esc(m.by)}${m.note ? `. ${esc(m.note)}` : ""}</small></span><span class="mute">${esc(when(m.at))}</span></li>`).join("") || `<li>Nothing yet.</li>`}</ul></details></section>`}`;
}

const lotForm = (h, p, d) => `<form class="sheet" data-do="movelot" data-k="f-movelot-${esc(h.lot_id)}" data-id="${esc(h.lot_id)}"><div class="fields">${input("n", "How many", 'inputmode="numeric" required', h.n)}<label>What happens to it<select name="to">${d.setup.places.filter((q) => q.active && q.place_id !== p.place_id).map((q) => option("to:" + q.place_id, `Move to ${q.name}`)).join("")}${["used", "expired", "damaged", "recalled"].map((w) => option(w, WHY[w], h.days_left < 0 ? "expired" : "")).join("")}</select></label>${input("note", "Note", 'maxlength="300"')}</div><div class="buttons">${doing("Save")}${cancel}</div></form>`;

function receiveForm(d, counting) {
  const s = S.scan || {}, items = d.setup.items.filter((i) => i.active), now = items.find((i) => i.item_id === s.item_id);
  return `<form class="${counting ? "" : "sheet"}" data-do="${counting ? "addcount" : "receive"}" data-k="f-${counting ? "addcount" : "receive"}">${counting ? "<h2>A lot that is not on the list</h2>" : ""}<div class="fields"><label class="wide">Scan the package<input data-do="scan" autocomplete="off" placeholder="With a hand scanner, or leave it empty and type below"></label>${s.said ? `<p class="wide">${esc(s.said)}</p>` : ""}
    <label>Item<select name="item_id" data-do="scanitem" required><option value="">Choose</option>${items.map((i) => option(i.item_id, i.name, s.item_id)).join("")}</select></label>${now && !now.dated ? "" : `${input("lot", "Lot number", 'maxlength="60" autocapitalize="characters"', s.lot || "")}${input("expires", "Expires", 'type="date"', s.expires || "")}`}${input("n", "How many", 'inputmode="numeric" required')}${counting ? "" : input("note", "Note", 'maxlength="300"')}</div><div class="buttons">${counting ? `<button class="plain">Add it to the count</button>` : doing("Put it in the books") + cancel}</div></form>`;
}

// ---------- costs ----------

const KINDS = { fuel: "Fuel", repair: "Repair", tires: "Tires", insurance: "Insurance", other: "Other" };
const perMile = (v) => (v === null ? "" : `$${(v / 10000).toFixed(2)}`);

function costsPage() {
  const d = S.data;
  if (!d) return error() || wait;
  const t = d.total, top = Math.max(1, ...d.vehicles.map((v) => v.per_mile_hundredths || 0)), names = Object.fromEntries(d.vehicles.map((v) => [v.vehicle_id, v.name]));
  const bar = (v) => { if (v.per_mile_hundredths === null) return ""; const w = (c) => (c / v.cents) * (v.per_mile_hundredths / top) * 100, fuel = v.kinds.fuel || 0, fix = (v.kinds.repair || 0) + (v.kinds.tires || 0), rest = v.cents - fuel - fix; return `<div class="bars" aria-hidden="true">${fuel ? `<i class="fuel" data-wide="${w(fuel)}"></i>` : ""}${fix ? `<i data-wide="${w(fix)}"></i>` : ""}${rest ? `<i class="other" data-wide="${w(rest)}"></i>` : ""}</div>`; };
  return `<div class="title"><div><h1>${t.per_mile_hundredths === null ? "What the vehicles cost" : `${perMile(t.per_mile_hundredths)} a mile`}</h1><p>${dollars(t.cents)} for ${miles(t.miles_tenths)} miles, from ${esc(day(d.from))} to ${esc(day(d.to))}.</p></div>${may() ? `<div class="buttons">${toggle("cost", "Write down a cost", "main")}</div>` : ""}</div>${error()}
    ${S.open === "cost" ? `<form class="sheet" data-do="cost" data-k="f-cost"><div class="fields"><label>Vehicle<select name="vehicle">${d.vehicles.map((v) => option(v.vehicle_id, v.name)).join("")}</select></label><label>For<select name="kind">${Object.entries(KINDS).map(([k, n]) => option(k, n)).join("")}</select></label>${input("on", "On", `type="date" required max="${S.me.today}"`, S.me.today)}${input("cents", "Dollars", 'inputmode="decimal" required')}${input("gallons", "Gallons, for fuel", 'inputmode="decimal"')}${input("note", "Note", 'maxlength="300"')}</div><p class="mute">The cost of a repair comes by itself when its job is closed.</p><div class="buttons">${doing("Save")}${cancel}</div></form>` : ""}
    <form data-do="span" data-k="f-span" class="buttons noprint"><label class="tick">From<input type="date" name="from" value="${esc(d.from)}" required></label><label class="tick">to<input type="date" name="to" value="${esc(d.to)}" required></label><button class="plain">Show</button><a class="link" href="/api${at(`/costs?from=${id(d.from)}&to=${id(d.to)}&as=csv`)}" download>Save as a spreadsheet</a></form>
    <p class="key"><span><i class="fuel"></i>Fuel</span><span><i></i>Repair and tires</span><span><i class="other"></i>Insurance and other</span></p>
    <div class="roll" tabindex="0" role="group" aria-label="Costs by vehicle"><table><thead><tr><th>Vehicle</th><th class="n">A mile</th><td></td><th class="n">Miles</th><th class="n">Fuel</th><th class="n">Repair and tires</th><th class="n">Other</th><th class="n">In all</th><th class="n">Miles a gallon</th><th class="n">Days off the road</th></tr></thead><tbody>${d.vehicles.filter((v) => v.cents || v.miles_tenths).map((v) => `<tr data-k="${esc(v.vehicle_id)}"><th scope="row"><a href="${link("vehicle", v.vehicle_id)}">${esc(v.name)}</a></th><td class="n">${perMile(v.per_mile_hundredths)}</td><td>${bar(v)}</td>${costCells(v)}</tr>`).join("")}</tbody><tfoot><tr><th>All</th><td class="n">${perMile(t.per_mile_hundredths)}</td><td></td>${costCells(t)}</tr></tfoot></table></div>
    <p class="mute">Supplies used on these vehicles: ${dollars(t.supplies_cents)} at the prices in Setup. They are not in the sums above.</p>
    <section><h2>Every cost</h2>${d.costs.length ? `<table class="slim"><thead><tr><th>Date</th><th>Vehicle</th><th>For</th><th class="n">Dollars</th><td></td></tr></thead><tbody>${d.costs.slice(0, S.every ? 500 : 25).map((c) => `<tr data-k="${esc(c.cost_id)}"${c.undone ? ' class="undone"' : ""}><td>${esc(day(c.on_date))}</td><td>${esc(names[c.vehicle_id])}</td><td>${KINDS[c.kind]}${c.gallons_thousandths ? `, ${(c.gallons_thousandths / 1000).toFixed(1)} gallons` : ""}${c.note ? `<small>${esc(c.note)}</small>` : ""}</td><td class="n">${dollars(c.cents)}</td><td class="n">${may() && !c.undone && !c.work_id ? `<button class="link" data-do="undo" data-id="${esc(c.cost_id)}" aria-label="Typed wrong: ${KINDS[c.kind]}, ${esc(names[c.vehicle_id])}, ${esc(day(c.on_date))}">Typed wrong</button>` : ""}</td></tr>`).join("")}</tbody></table>${d.costs.length > 25 && !S.every ? `<button class="plain" data-do="every">Show ${d.costs.length === 500 ? "the newest 500" : "all " + d.costs.length}</button>` : ""}` : `<p>No cost is written down for these days.</p>`}</section>`;
}
const some = (c) => (c ? dollars(c) : "");
const costCells = (v) => { const fuel = v.kinds.fuel || 0, fix = (v.kinds.repair || 0) + (v.kinds.tires || 0); return `<td class="n">${miles(v.miles_tenths)}</td><td class="n">${some(fuel)}</td><td class="n">${some(fix)}</td><td class="n">${some(v.cents - fuel - fix)}</td><td class="n">${dollars(v.cents)}</td><td class="n">${v.mpg_tenths === null ? "" : (v.mpg_tenths / 10).toFixed(1)}</td><td class="n">${v.days_off_road || ""}</td>`; };

// ---------- setup ----------

const SET = [["", "Service"], ["papers", "Papers"], ["items", "Supplies"], ["places", "Shelves"], ["days", "Warnings"]];

function setupPage() {
  const d = S.data;
  if (!d) return error() || wait;
  const vs = Object.fromEntries(d.vehicles.map((v) => [v.vehicle_id, v.name])), e = S.edit, edit = (k, v, text) => (may() ? `<button class="link" data-do="edit" data-kind="${k}" data-id="${esc(v)}">${text || "Change"}</button>` : "");
  const add = (k, text) => (may() ? `<div class="buttons"><button class="main" data-do="edit" data-kind="${k}" data-id="">${text}</button></div>` : "");
  const body = {
    "": () => `<p>What has to be done, and how often: by miles, by days, or whichever comes first. The maker's manual says what is right for your vehicles.</p>${e?.kind === "service" ? serviceForm(e.v, d) : add("service", "Add a service")}
      ${d.services.length ? `<table><thead><tr><th>Service</th><th>Every</th><th class="opt">Vehicles</th><td></td></tr></thead><tbody>${d.services.map((s) => `<tr data-k="${esc(s.service_id)}"><th scope="row">${esc(s.name)}${s.active ? "" : `<small>Not in use</small>`}</th><td>${[s.every_miles ? `${s.every_miles.toLocaleString("en-US")} miles` : "", s.every_days ? plural(s.every_days, "day") : ""].filter(Boolean).join(" or ")}</td><td class="opt">${s.vehicles.length ? esc(list(s.vehicles.map((v) => vs[v] || v))) : "All"}</td><td>${edit("service", s.service_id)}</td></tr>`).join("")}</tbody></table>` : `<p>None yet.</p>${may() ? `<button class="plain" data-do="usualservices">Start with seven usual ones</button>` : ""}`}`,
    papers: () => `<p>Anything with an end date. A vehicle's papers show on its page and on the 12 weeks.</p>${e?.kind === "paper" ? paperForm(e.v, d) : add("paper", "Add a paper")}
      ${d.papers.length ? `<table><thead><tr><th>Paper</th><th>For</th><th>Ends</th><td></td></tr></thead><tbody>${d.papers.map((p) => `<tr data-k="${esc(p.paper_id)}"><th scope="row">${esc(p.what)}<small>${esc(p.number)}</small></th><td>${p.vehicle_id ? esc(vs[p.vehicle_id]) : "The whole agency"}</td><td>${stateWord(p.state, day(p.ends))}</td><td>${edit("paper", p.paper_id, "Renew or change")}</td></tr>`).join("")}</tbody></table>` : `<p>None yet.</p>`}`,
    items: () => `<p>What each ambulance should carry. This is not your state's equipment list: check it against the state's rules and your medical director's. A code tells the program which item a finished chart used.</p>${e?.kind === "item" ? itemForm(e.v) : add("item", "Add an item")}
      ${d.items.length ? `<div class="roll" tabindex="0" role="group" aria-label="Items"><table><thead><tr><th>Item</th><th class="n">On a vehicle</th><th class="n">On the shelf</th><th class="n">Price</th><th class="opt">Counted from charts</th><td></td></tr></thead><tbody>${d.items.map((i) => `<tr data-k="${esc(i.item_id)}"><th scope="row">${esc(i.name)}<small>${esc(i.unit)}${i.active ? "" : ". Not in use"}</small></th><td class="n">${i.want_vehicle}</td><td class="n">${i.want_shelf}</td><td class="n">${dollars(i.cents)}</td><td class="opt">${i.codes.length ? esc(i.codes.join(", ")) : `<span class="mute">No</span>`}</td><td>${edit("item", i.item_id)}</td></tr>`).join("")}</tbody></table></div>` : may() ? `<button class="plain" data-do="usualitems">Start with the usual list</button>` : ""}`,
    places: () => `<p>Every vehicle is a place by itself. Add the rooms and cabinets where supplies wait.</p>${e?.kind === "place" ? `<form class="sheet" data-do="saveplace" data-k="f-saveplace-${esc(e.v.place_id || "")}">${input("name", "Name", 'required maxlength="60"', e.v.name || "")}${e.v.place_id ? `<label class="tick"><input type="checkbox" name="active"${e.v.active ? " checked" : ""}> In use</label>` : ""}<div class="buttons">${doing("Save")}${cancel}</div></form>` : add("place", "Add a shelf")}<ul class="rows">${d.places.filter((p) => !p.vehicle_id).map((p) => `<li class="row" data-k="${esc(p.place_id)}"><span><a href="${link("place", p.place_id)}">${esc(p.name)}</a>${p.active ? "" : `<small>Not in use</small>`}</span>${edit("place", p.place_id)}</li>`).join("")}</ul>
      ${may() && d.items.length ? `<section><h2>Where a place differs</h2><p>A wheelchair van does not carry what an ambulance does. Choose a place to say what it should have.</p><label class="field">Place<select data-do="wantplace"><option value="">Choose</option>${d.places.filter((p) => p.active).map((p) => option(p.place_id, p.name, S.arg2)).join("")}</select></label>${S.wants ? `<table><thead><tr><th>Item</th><th class="n">Should have</th></tr></thead><tbody>${d.items.filter((i) => i.active).map((i) => `<tr data-k="${esc(i.item_id)}"><th scope="row">${esc(i.name)}</th><td class="n"><input inputmode="numeric" data-do="want" data-id="${esc(i.item_id)}" value="${S.wants[i.item_id] ?? 0}" aria-label="${esc(i.name)}"></td></tr>`).join("")}</tbody></table>` : ""}</section>` : ""}`,
    days: () => `<form data-do="settings" data-k="f-settings"><div class="fields">${input("lead_days", "Days for an order to come", 'inputmode="numeric"', d.settings.lead_days)}${input("expire_warn", "Warn this many days before something expires", 'inputmode="numeric"', d.settings.expire_warn)}${input("again_days", "A fault this many days after its repair is pointed out", 'inputmode="numeric"', d.settings.again_days)}${d.dispatchers.length ? `<label class="wide">Dispatch hears from this program as<select name="tell_as"><option value="">Nobody yet</option>${d.dispatchers.map((p) => option(p.id, p.name, d.settings.tell_as)).join("")}</select></label><p class="wide mute">Dispatch takes a vehicle off the road only on a dispatcher's word. When the person who does it here is no dispatcher, it goes under this name, with their own name in the note.</p>` : ""}</div>${here().may_manage ? `<div class="buttons">${doing("Save")}</div>` : `<p class="mute">Only a manager can change these.</p>`}</form>`,
  }[S.arg];
  return `<h1>Setup</h1><div class="tabs">${SET.map(([k, t]) => `<a href="${k ? link("setup", k) : link("setup")}"${S.arg === k ? ' aria-current="page"' : ""}>${t}</a>`).join("")}</div>${error()}${(body || (() => ""))()}`;
}

const serviceForm = (v, d) => `<form class="sheet" data-do="saveservice" data-k="f-saveservice-${esc(v.service_id || "")}"><div class="fields">${input("name", "Service", 'required maxlength="100"', v.name || "")}${input("every_miles", "Every how many miles", 'inputmode="numeric"', v.every_miles || "")}${input("every_days", "Every how many days", 'inputmode="numeric"', v.every_days || "")}${input("warn_miles", "Warn this many miles before", 'inputmode="numeric"', v.warn_miles ?? 500)}${input("warn_days", "Warn this many days before", 'inputmode="numeric"', v.warn_days ?? 14)}</div>
  <h3>For which vehicles</h3><p class="mute">Tick none for all of them.</p>${d.vehicles.filter((x) => x.active).map((x) => `<label class="tick"><input type="checkbox" name="vehicle" value="${esc(x.vehicle_id)}"${v.vehicles?.includes(x.vehicle_id) ? " checked" : ""}> ${esc(x.name)}</label>`).join("")}${v.service_id ? `<label class="tick"><input type="checkbox" name="active"${v.active ? " checked" : ""}> In use</label>` : ""}<div class="buttons">${doing("Save")}${cancel}</div></form>`;
const paperForm = (v, d) => `<form class="sheet" data-do="savepaper" data-k="f-savepaper-${esc(v.paper_id || "")}"><div class="fields"><label>Paper<input name="what" list="papers" required maxlength="100" value="${esc(v.what || "")}"></label><datalist id="papers">${d.usual_papers.map((p) => `<option value="${esc(p)}">`).join("")}</datalist>${v.paper_id ? "" : `<label>For<select name="vehicle"><option value="">The whole agency</option>${d.vehicles.filter((x) => x.active).map((x) => option(x.vehicle_id, x.name)).join("")}</select></label>`}${input("number", "Number", 'maxlength="60"', v.number || "")}${input("ends", "Ends on", 'type="date" required', v.ends || "")}${input("warn_days", "Warn this many days before", 'inputmode="numeric"', v.warn_days ?? d.settings.paper_warn)}</div>${v.paper_id ? `<label class="tick"><input type="checkbox" name="active" checked> We still need this paper</label>` : ""}<div class="buttons">${doing("Save")}${cancel}</div></form>`;
const itemForm = (v) => `<form class="sheet" data-do="saveitem" data-k="f-saveitem-${esc(v.item_id || "")}"><div class="fields">${input("name", "Item", 'required maxlength="100"', v.name || "")}${input("unit", "One of them is called", 'required maxlength="30" placeholder="each, vial, box"', v.unit || "")}${input("want_vehicle", "On each vehicle", 'inputmode="numeric"', v.want_vehicle ?? "")}${input("want_shelf", "On the shelf", 'inputmode="numeric"', v.want_shelf ?? "")}${input("least_shelf", "Order at this many", 'inputmode="numeric"', v.least_shelf ?? "")}${input("cents", "Price of one, in dollars", 'inputmode="decimal"', v.cents ? (v.cents / 100).toFixed(2) : "")}${input("codes", "Codes on a chart", 'placeholder="RxNorm or SNOMED, with commas"', (v.codes || []).join(", "))}${input("gtins", "Bar code numbers", 'placeholder="Learned from the first scan"', (v.gtins || []).join(", "))}</div><label class="tick"><input type="checkbox" name="dated"${v.dated ?? true ? " checked" : ""}> It has a lot number and an expiry date</label>${v.item_id ? `<label class="tick"><input type="checkbox" name="active"${v.active ? " checked" : ""}> In use</label>` : ""}<p class="mute">One use on a chart takes one from the vehicle. Give no code to something that serves many patients, such as a bottle of aspirin.</p><div class="buttons">${doing("Save")}${cancel}</div></form>`;

// ---------- the record ----------

const DID = { vehicle_saved: "Changed a vehicle", reading: "Wrote down the miles", out_of_service: "Took it off the road", in_service: "Put it back on the road", fault: "Said that something is wrong", no_fault: "Closed a fault: nothing was wrong", service_saved: "Changed a service", service_done: "Wrote down a service", paper_saved: "Saved a paper", work_opened: "Opened a job", work_done: "Closed a job", work_cancelled: "Closed a job without repair", cost: "Wrote down a cost", cost_undone: "Took back a cost", item_saved: "Changed an item", shelf_saved: "Changed a shelf", counted: "Counted", settings: "Changed the warnings", ordered: "Ordered supplies", order_closed: "Closed an order", unknown_unit: "A chart names a unit that is not known here" };
const about = (e) => (e.what === "reading" ? miles(Number(e.detail)) : e.what === "cost" ? e.detail.replace(/ (\d+)$/, (_, c) => `, ${dollars(+c)}`) : ["settings", "cost_undone", "service_done", "order_closed"].includes(e.what) ? "" : e.detail);

function logPage() {
  const l = S.log;
  if (!l) return error() || wait;
  return `<h1>Record of use</h1><p>Who changed what. It cannot be changed or deleted. What came and went is on each place's own page.</p>${error()}<table><thead><tr><th>Time</th><th>Who</th><th>What</th></tr></thead><tbody>${l.map((e) => `<tr data-k="${e.seq}"><td>${esc(when(e.at))}</td><td>${esc(e.who)}</td><td>${esc(DID[e.what] || e.what)}${e.vehicle ? `: <a href="${link("vehicle", e.vehicle_id)}">${esc(e.vehicle)}</a>` : ""}${about(e) ? `<small>${esc(about(e))}</small>` : ""}</td></tr>`).join("")}</tbody></table>${l.length && l.length % 200 === 0 ? `<button class="plain" data-do="morelog">Show older</button>` : ""}`;
}

// ---------- drawing and loading ----------

const PAGES = { today: todayPage, vehicle: vehiclePage, repairs: repairsPage, supplies: suppliesPage, place: placePage, costs: costsPage, setup: setupPage, log: logPage };
const TITLE = { today: "Today", vehicle: "Vehicle", repairs: "Repairs", supplies: "Supplies", place: "Supplies", costs: "Costs", setup: "Setup", log: "Record of use" };

function draw() {
  const app = $("#app");
  if (!S.me) return morph(app, error() || `<p class="wait">Opening…</p>`);
  if (!here()) return morph(app, `<main id="main"><h1>Vehicles and supplies</h1>${error()}${S.me.gated ? `<p>Your sign-in does not include this for any agency. Ask your manager.</p>` : `<p>Give the agency that this is for. With dispatch running, agencies come from there.</p><form class="sheet" data-do="agencynew" data-k="f-agencynew"><div class="fields">${input("agency_id", "Agency ID", 'required maxlength="60"')}${input("name", "Name", 'required maxlength="100"')}</div><div class="buttons">${doing("Start")}</div></form>`}</main>`);
  morph(app, frame(PAGES[S.page]?.() || ""));
  // The page's own rules allow no style written in the text, so places are set here.
  for (const e of document.querySelectorAll("[data-left]")) e.style.left = `${e.dataset.left}%`;
  for (const e of document.querySelectorAll("[data-wide]")) e.style.width = `${e.dataset.wide}%`;
}

const spanStart = () => addDays(S.me.today, -90);
const LOAD = {
  today: async () => { const [t, s] = await Promise.all([api("GET", at("/today")), api("GET", at("/work"))]); const p = await api("GET", at("/setup")); return { ...t, services_all: s.services, papers_all: p.papers, supplies: { ...t.supplies, warn_days: p.settings.expire_warn } }; },
  vehicle: (a) => api("GET", at(`/vehicles/${id(a)}`)),
  repairs: () => api("GET", at("/work")),
  supplies: () => api("GET", at("/supplies")),
  place: async (a) => { const [p, s, m] = await Promise.all([api("GET", at(`/places/${id(a)}`)), api("GET", at("/setup")), api("GET", at(`/places/${id(a)}/moves`))]); return { ...p, setup: s, moves: m.moves }; },
  costs: () => api("GET", at(`/costs?from=${id(S.from || spanStart())}&to=${id(S.to || S.me.today)}`)),
  setup: () => api("GET", at("/setup")),
  log: async () => { S.log = (await api("GET", at("/events"))).events; return {}; },
};

let turn = 0;
async function load() {
  const mine = ++turn;
  try { const d = await LOAD[S.page](S.arg); if (mine === turn) S.data = d; } catch (e) { if (mine === turn) S.error = e.message; }
  if (mine === turn) draw();
}

function route() {
  const [a, page, arg] = location.hash.replace(/^#\/?/, "").split("/").map((v) => { try { return decodeURIComponent(v); } catch { return ""; } });
  if (!S.me) return draw();
  const known = S.me.agencies.find((v) => v.agency_id === a) || S.me.agencies[0];
  if (!known) return draw();
  S.agency = known.agency_id;
  if (a !== known.agency_id || !PAGES[page]) { location.replace(link("today")); return; }
  const first = !S.page, moved = S.page !== page || S.arg !== (arg || "") || S.on !== a, samePage = S.page === page && S.on === a && page !== "vehicle" && page !== "place";
  Object.assign(S, { page, arg: arg || "", on: a, error: "" });
  if (moved) Object.assign(S, { data: samePage ? S.data : null, open: "", edit: null, typed: {}, added: [], scan: null, every: false, wants: null, arg2: "", lots: null, find: "" });
  draw();
  if (moved && !first) { scrollTo(0, 0); $("#main")?.focus({ preventScroll: true }); }
  document.title = `${TITLE[page]}, vehicles and supplies`;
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
  try { await f(); if (said) toast(said); } catch (e) { S.error = e.message; S.why = e; $("#main")?.scrollIntoView({ block: "start" }); } finally { S.busy = false; }
  draw();
}
const done = async () => { S.open = ""; S.edit = null; S.scan = null; await load(); };
const need = (v, words) => { if (v === null || Number.isNaN(v)) throw new Error(words); return v; };
const whole = (text, words = "Type a whole number.") => { const t = String(text).trim().replaceAll(",", ""); if (t === "") return 0; if (!/^\d+$/.test(t)) throw new Error(words); return Number(t); };
const odo = (text) => need(tenths(text), "Type the miles as a number, such as 88,120.");
const ticked = (f, name) => [...f.querySelectorAll(`input[name="${name}"]:checked`)].map((b) => b.value);
const amounts = (f) => { const out = {}; for (const b of f.querySelectorAll('input[name^="n-"]')) { const n = whole(b.value); if (n) out[b.name.slice(2)] = n; } return out; };
const val = (f, n) => f.elements[n]?.value.trim() ?? "";

// A count takes a while, so what was typed is kept in this browser until it is saved.
const draftKey = () => `fleet-count:${S.agency}:${S.arg}`;
function keepCount() { try { localStorage.setItem(draftKey(), JSON.stringify({ typed: S.typed, added: S.added, day: S.me.today })); } catch { /* it is only a help */ } }
function recall() {
  S.typed = {}; S.added = [];
  try { const d = JSON.parse(localStorage.getItem(draftKey())); if (d?.day === S.me.today) Object.assign(S, { typed: d.typed, added: d.added }); } catch { /* start with nothing */ }
}
function dropCount() { S.typed = {}; S.added = []; try { localStorage.removeItem(draftKey()); } catch { /* same */ } }

const clicks = {
  open: (b) => { S.open = S.open === b.dataset.v ? "" : b.dataset.v; S.scan = null; S.error = ""; if (S.open === "count") recall(); draw(); $("form.sheet input, form.sheet select, .sheet form input, [data-none]")?.focus(); },
  close: () => { S.open = ""; S.edit = null; S.scan = null; S.error = ""; draw(); },
  lot: (b) => { S.open = S.open === "lot:" + b.dataset.id ? "" : "lot:" + b.dataset.id; draw(); $("form.sheet input")?.focus(); },
  every: () => { S.every = true; draw(); },
  print: () => print(),
  backon: () => act(async () => { await post(`/vehicles/${id(S.arg)}/status`, { status: "in_service", note: "" }); await done(); }, "Back on the road"),
  sure: () => act(async () => { await post(`/vehicles/${id(S.arg)}/reading`, { odometer_tenths: tenths(S.typed.reading), sure: true }); await done(); }, "Saved"),
  none: (b) => act(async () => { await post(`/faults/${id(b.dataset.id)}/none`, { note: $("[data-none]").value }); await done(); }, "Closed"),
  waste: (b) => act(async () => { await post(`/places/${id(b.dataset.place)}/move`, { lot_id: b.dataset.lot, n: +b.dataset.n, to_place: "", why: "expired", note: "" }); await load(); }, "Taken off the books"),
  notcoming: (b) => act(async () => { await post(`/orders/${id(b.dataset.id)}/close`, {}); await load(); }),
  undo: (b) => act(async () => { await post(`/costs/${id(b.dataset.id)}/undo`, {}); await load(); }, "Taken back. It stays in the list, crossed out."),
  edit: (b) => { const l = { service: ["services", "service_id"], paper: ["papers", "paper_id"], item: ["items", "item_id"], place: ["places", "place_id"] }[b.dataset.kind]; S.edit = { kind: b.dataset.kind, v: b.dataset.id ? S.data[l[0]].find((v) => v[l[1]] === b.dataset.id) : {} }; draw(); $("form.sheet input").focus(); $("form.sheet").scrollIntoView({ block: "center" }); },
  usualservices: () => act(async () => { await post("/usual", { services: true, items: false }); await load(); }, "Added. Change the numbers to your own."),
  usualitems: () => act(async () => { await post("/usual", { services: false, items: true }); await load(); }, "Added. Change the numbers to your own."),
  dropadded: (b) => { S.added.splice(+b.dataset.i, 1); keepCount(); draw(); },
  morelog: () => act(async () => { S.log = [...S.log, ...(await api("GET", at(`/events?before=${S.log.at(-1).seq}`))).events]; }),
};

const forms = {
  agencynew: (f) => act(async () => { await api("POST", "/agencies", { agency_id: val(f, "agency_id"), name: val(f, "name") }); await boot(); }),
  newvehicle: (f) => act(async () => { const m = odo(val(f, "miles")), { vehicle_id } = await post("/vehicles", { name: val(f, "name"), level: val(f, "level"), active: true }); await post(`/vehicles/${id(vehicle_id)}/reading`, { odometer_tenths: m, sure: false }); await done(); }, "Added"),
  takeoff: (f) => act(async () => { await post(`/vehicles/${id(S.arg)}/status`, { status: "out_of_service", note: val(f, "note") }); await done(); }, "Off the road"),
  reading: (f) => act(async () => {
    const t = val(f, "miles"), m = odo(t);
    try { await post(`/vehicles/${id(S.arg)}/reading`, { odometer_tenths: m, sure: false }); } catch (e) { if (e.may_insist) { S.open = "sure"; S.typed.reading = t; } throw e; }
    await done();
  }, "Saved"),
  fault: (f) => act(async () => { await post(`/vehicles/${id(S.arg)}/faults`, { what: val(f, "what"), unsafe: f.unsafe.checked }); await done(); }, "Written down"),
  towork: (f) => act(async () => { const faults = ticked(f, "fault"); if (!faults.length) throw new Error("Tick at least one."); await post(`/vehicles/${id(S.arg)}/work`, { what: "", shop: val(f, "shop"), faults, off_road: f.off.checked }); await done(); }, "Sent to repair"),
  plan: (f) => act(async () => { await post(`/vehicles/${id(S.arg)}/work`, { what: val(f, "what"), shop: val(f, "shop"), faults: [], off_road: f.off.checked }); await done(); }, "The job is open"),
  done: (f) => act(async () => { await post(`/vehicles/${id(S.arg)}/services`, { service_id: val(f, "service"), on_date: val(f, "on"), odometer_tenths: odo(val(f, "miles")) }); await done(); }, "Written down"),
  about: (f) => act(async () => { const v = S.data.vehicle, year = val(f, "year"); await put(`/vehicles/${id(S.arg)}`, { name: val(f, "name") || v.name, level: v.level, call_sign: val(f, "call_sign"), vin: val(f, "vin"), plate: val(f, "plate"), make: val(f, "make"), model: val(f, "model"), year: year ? whole(year, "Type the year with four digits.") : null, note: val(f, "note"), active: v.in_dispatch || f.active.checked }); await done(); }, "Saved"),
  finish: (f) => act(async () => {
    const m = val(f, "miles"), cents = (n, w) => (val(f, n) ? need(money(val(f, n)), `Type the ${w} as dollars, such as 120.50.`) : 0);
    await post(`/work/${id(f.dataset.id)}/finish`, { done_on: val(f, "on"), signed_by: val(f, "signed"), odometer_tenths: m ? odo(m) : null, parts_cents: cents("parts", "parts"), labor_cents: cents("labor", "labor"), note: val(f, "note"), fixed: ticked(f, "fixed"), services: ticked(f, "service"), back_on_road: !!f.back?.checked });
    await done();
  }, "The job is closed"),
  cancelwork: (f) => act(async () => { await post(`/work/${id(f.dataset.id)}/cancel`, { note: val(f, "note") }); await done(); }, "Closed"),
  fill: (f) => act(async () => {
    const items = amounts(f), r = await post(`/places/${id(f.dataset.id)}/restock`, { from_place: val(f, "from"), items }), name = (i) => S.data.items.find((v) => v.item_id === i).name;
    await load();
    if (r.short.length) S.error = `The shelf does not have enough on the books: ${list(r.short.map((s) => `${s.n} ${name(s.item_id)}`))}. The rest was moved. If they are there, count the shelf.`;
    else toast("Moved to the vehicle");
  }),
  ordered: (f) => act(async () => { await post("/orders", { items: amounts(f) }); await load(); }, "Kept as ordered"),
  findlot: (f) => act(async () => { S.find = val(f, "q"); S.lots = (await api("GET", at(`/lots?q=${id(S.find)}`))).lots; }),
  receive: (f) => act(async () => { const i = val(f, "item_id"); await post(`/places/${id(S.arg)}/receive`, { item_id: i, lot: val(f, "lot"), expires: val(f, "expires"), n: whole(val(f, "n")), note: val(f, "note"), gtin: S.scan?.gtin || "" }); S.scan = null; f.reset(); await load(); $('[data-do="scan"]')?.focus(); }, "In the books"),
  addcount: (f) => {
    const i = S.data.setup.items.find((v) => v.item_id === val(f, "item_id")), n = Number(val(f, "n"));
    if (!(n > 0) || !Number.isInteger(n)) S.error = "How many are there?";
    else if (i.dated && (!val(f, "lot") || !val(f, "expires"))) S.error = "This item needs its lot number and the date it expires.";
    else { S.error = ""; const lot = val(f, "lot").toUpperCase(), known = S.data.lines.flatMap((l) => l.lots).find((h) => h.item_id === i.item_id && h.lot === lot && h.expires === val(f, "expires")); if (known) S.typed[known.lot_id] = String(Number(S.typed[known.lot_id] || 0) + n); else S.added.push({ item_id: i.item_id, lot, expires: val(f, "expires"), n }); S.scan = null; f.reset(); keepCount(); $('[data-do="scan"]')?.focus(); }
    draw();
  },
  countdone: () => act(async () => {
    const c = counted(S.data.lines, S.typed, S.added), name = (i) => S.data.setup.items.find((v) => v.item_id === i).name;
    if (Object.values(S.typed).some((v) => v !== "" && !/^\d+$/.test(v))) throw new Error("Type whole numbers in the boxes.");
    if (c.half.length) throw new Error(`Type a number for every lot of ${list(c.half.map(name))}. Type 0 for one that is gone.`);
    if (!c.items.length) throw new Error("Nothing was counted yet.");
    const r = await post(`/places/${id(S.arg)}/count`, { items: c.items, lines: c.lines });
    dropCount();
    toast(r.changes ? `The books changed in ${plural(r.changes, "place")}` : "The books were right");
    await done();
  }),
  movelot: (f) => act(async () => { const to = val(f, "to"); await post(`/places/${id(S.arg)}/move`, { lot_id: f.dataset.id, n: whole(val(f, "n")), to_place: to.startsWith("to:") ? to.slice(3) : "", why: to.startsWith("to:") ? "" : to, note: val(f, "note") }); await done(); }, "Saved"),
  cost: (f) => act(async () => { const g = val(f, "gallons"); await post("/costs", { vehicle_id: val(f, "vehicle"), on_date: val(f, "on"), kind: val(f, "kind"), cents: need(money(val(f, "cents")), "Type the dollars as a number, such as 84.20."), gallons_thousandths: g ? need(gallons(g), "Type the gallons as a number, such as 21.4.") : null, note: val(f, "note") }); await done(); }, "Saved"),
  span: (f) => { S.from = val(f, "from"); S.to = val(f, "to"); S.error = ""; load(); },
  saveservice: (f) => act(async () => { const v = S.edit.v, b = { name: val(f, "name"), every_miles: whole(val(f, "every_miles")), every_days: whole(val(f, "every_days")), warn_miles: whole(val(f, "warn_miles")), warn_days: whole(val(f, "warn_days")), vehicles: ticked(f, "vehicle"), active: f.active ? f.active.checked : true }; if (!b.every_miles) b.warn_miles = 0; if (!b.every_days) b.warn_days = 0; await (v.service_id ? put(`/services/${id(v.service_id)}`, b) : post("/services", b)); await done(); }, "Saved"),
  savepaper: (f) => act(async () => { const v = S.edit.v, b = { what: val(f, "what"), number: val(f, "number"), ends: val(f, "ends"), warn_days: whole(val(f, "warn_days")), vehicle_id: v.paper_id ? v.vehicle_id : val(f, "vehicle"), active: f.active ? f.active.checked : true }; await (v.paper_id ? put(`/papers/${id(v.paper_id)}`, b) : post("/papers", b)); await done(); }, "Saved"),
  saveitem: (f) => act(async () => { const v = S.edit.v, many = (n) => val(f, n).split(/[\s,]+/).filter(Boolean), b = { name: val(f, "name"), unit: val(f, "unit"), codes: many("codes"), gtins: many("gtins"), dated: f.dated.checked, want_vehicle: whole(val(f, "want_vehicle")), want_shelf: whole(val(f, "want_shelf")), least_shelf: whole(val(f, "least_shelf")), cents: val(f, "cents") ? need(money(val(f, "cents")), "Type the price as dollars, such as 4.50.") : 0, active: f.active ? f.active.checked : true }; await (v.item_id ? put(`/items/${id(v.item_id)}`, b) : post("/items", b)); await done(); }, "Saved"),
  saveplace: (f) => act(async () => { const v = S.edit.v, b = { name: val(f, "name"), active: f.active ? f.active.checked : true }; await (v.place_id ? put(`/places/${id(v.place_id)}`, b) : post("/places", b)); await done(); }, "Saved"),
  settings: (f) => act(async () => { const s = { ...S.data.settings }; for (const k of ["lead_days", "expire_warn", "again_days"]) s[k] = whole(val(f, k)); if (f.tell_as) s.tell_as = f.tell_as.value; await put("/settings", { version: S.data.version, settings: s }); await load(); }, "Saved"),
};

document.addEventListener("click", (e) => { const b = e.target.closest("button[data-do]"); if (b && clicks[b.dataset.do]) { e.preventDefault(); clicks[b.dataset.do](b); } });
document.addEventListener("submit", (e) => { const f = e.target; if (forms[f.dataset.do]) { e.preventDefault(); forms[f.dataset.do](f); } });

// A hand scanner types the whole code and presses Enter.
document.addEventListener("keydown", (e) => {
  if (e.target.dataset?.do !== "scan" || e.key !== "Enter") return;
  e.preventDefault();
  const text = e.target.value;
  if (!text.trim()) return;
  e.target.value = "";
  const g = gs1(text), item = g && S.data.setup.items.find((i) => i.gtins.includes(g.gtin));
  S.scan = !g ? { said: "This code has no item number, lot or date that can be read. Type them from the package." } : item ? { ...g, item_id: item.item_id, said: `${item.name}. How many?` } : { ...g, said: "A new package. Choose the item once, and it is known from then on." };
  if (g) for (const [n, v] of [["lot", g.lot], ["expires", g.expires], ["item_id", item?.item_id || ""]]) { const b = e.target.form.elements[n]; if (b) b.value = v; }
  draw();
  if (g) $(`form[data-do="${e.target.form.dataset.do}"] [name="${item ? "n" : "item_id"}"]`)?.focus();
});
document.addEventListener("input", (e) => { const t = e.target; if (t.dataset.count) { S.typed[t.dataset.count] = t.value.trim(); keepCount(); } });
document.addEventListener("change", (e) => {
  const t = e.target, k = t.dataset.do;
  if (k === "agency") location.hash = `#/${id(t.value)}/today`;
  if (k === "scanitem") { const f = t.form; S.scan = { ...(S.scan || {}), item_id: t.value, lot: val(f, "lot"), expires: val(f, "expires") }; draw(); }
  if (k === "wantplace") { S.arg2 = t.value; S.wants = null; draw(); if (t.value) act(wants); }
  if (k === "want") act(async () => { const i = S.data.items.find((v) => v.item_id === t.dataset.id), p = S.data.places.find((v) => v.place_id === S.arg2), n = whole(t.value); await put(`/places/${id(S.arg2)}/want/${id(i.item_id)}`, { want: n === (p.vehicle_id ? i.want_vehicle : i.want_shelf) ? null : n }); S.wants[i.item_id] = n; }, "Saved");
});
async function wants() {
  const p = S.data.places.find((v) => v.place_id === S.arg2), r = await api("GET", at(`/places/${id(S.arg2)}/want`));
  if (p) S.wants = r.want;
}
addEventListener("hashchange", route);
setInterval(() => { if (S.page === "today" && !document.hidden && !S.busy && !S.open) load(); }, 60e3);
boot();
