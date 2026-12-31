// The crew desk: one screen where a dispatcher sees what crews report and
// answers. Everything on dispatch's own screen stays there.
import { esc, $, morph, toast } from "./ui.js";
import { siren, quiet, ping, canSound } from "./sound.js";

let token = sessionStorage.getItem("crew-desk") || "", d = null, lost = false, seen = null, turn, photos = new Map(), openThread = null, fresh = null;
const time = (iso) => (iso ? new Intl.DateTimeFormat("en-US", { timeZone: d.agency.timezone, hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).format(new Date(iso)) : "");

async function api(method, path, body) {
  const r = await fetch(path, { method, body: body && JSON.stringify(body), headers: { Authorization: `Bearer ${token}` }, signal: AbortSignal.timeout(15000) });
  if (r.status === 401 && token) { token = ""; sessionStorage.removeItem("crew-desk"); d = null; }
  const v = await r.json();
  if (!r.ok) throw Object.assign(new Error(v.error.message), { status: r.status });
  return v;
}

const yes = { breakdown: "Take the vehicle out of service", check: "Take the vehicle out of service", sick: "Take them off the shift", shift_request: "Give them the shift" };
const no = { breakdown: "Leave it in service", check: "Leave it in service", sick: "Leave them on the shift", shift_request: "Decline" };
function item(i) {
  if (i.closed_at) return `<li class="old" data-k="i${i.item_id}">${esc(i.message)} <em>${esc(i.decision)}, ${time(i.closed_at)}</em></li>`;
  const pics = (i.detail?.photo_ids || []).map((p) => (photos.get(p) ? `<a href="${photos.get(p)}" target="_blank"><img src="${photos.get(p)}" alt="Photo from the crew"></a>` : '<em class="small">Photo not here yet</em>')).join("");
  const buttons = yes[i.kind] ? `<button class="main" data-do="decide" data-id="${i.item_id}" data-yes="1">${yes[i.kind]}</button><button class="plain" data-do="decide" data-id="${i.item_id}">${no[i.kind]}</button>` : `<button class="plain" data-do="decide" data-id="${i.item_id}">Dealt with</button>`;
  return `<li class="${i.urgent ? "urgent" : ""}" data-k="i${i.item_id}"><p>${esc(i.message)} <em>${time(i.opened_at)}</em></p>${pics ? `<div class="do">${pics}</div>` : ""}<div class="do">${buttons}</div></li>`;
}

function unit(u) {
  const l = u.live, crew = u.crew.map((m) => `${esc(m.name)} <em>${m.out_at ? `out ${time(m.out_at)}` : m.in_at ? `in ${time(m.in_at)}` : "not clocked in"}</em>`).join("<br>") || "<em>No crew</em>";
  const place = l ? `<a href="https://www.google.com/maps/search/?api=1&query=${l.lat},${l.lon}" target="_blank" rel="noreferrer">${time(l.at)}</a>` : "<em>No position</em>";
  return `<tr data-k="${u.shift_id}"><td><strong>${esc(u.vehicle_name)}</strong><small>${time(u.start_at)} to ${time(u.end_at)}</small></td><td>${crew}${u.checked ? "" : "<small>Vehicle not checked yet</small>"}</td><td>${esc(u.doing)}${l?.arrive_at ? `<small class="${l.late_minutes > 5 ? "late" : ""}">There about ${time(l.arrive_at)}${l.late_minutes > 5 ? `, ${l.late_minutes} min late` : ""}</small>` : ""}</td><td>${place}</td></tr>`;
}

const bubble = (m) => `<li data-k="m${m.message_id}" class="${m.from_name ? "out" : "in"}"><p>${esc(m.text)}</p><small>${m.from_name ? `${esc(m.from_name)}, ` : ""}${time(m.at)}${m.from_name && m.read_at ? ", read" : ""}</small></li>`;
const thread = (t) => `<div class="thread" data-k="${t.staff_id}"><button class="link" data-do="thread" data-staff="${t.staff_id}" aria-expanded="${openThread === t.staff_id}">${esc(t.name)}${t.unread ? ` (${t.unread} new)` : ""}</button>${openThread === t.staff_id ? `<ul class="talk">${t.messages.slice(-30).map(bubble).join("")}</ul><form class="write" data-form="say" data-staff="${t.staff_id}"><textarea name="text" rows="1" maxlength="1000" aria-label="Message to ${esc(t.name)}"></textarea><button class="main">Send</button></form>` : ""}</div>`;

function render() {
  if (!token) return morph($("#app"), `<main class="signin"><h1>Crew desk</h1><p class="mute">For dispatchers.</p><form data-form="signin"><label>Staff ID<input name="staff" autocomplete="username" required></label><label>PIN<input name="pin" type="password" inputmode="numeric" autocomplete="current-password" required></label><p class="err" role="alert"></p><button class="main wide">Sign in</button></form></main>`);
  if (!d) return morph($("#app"), '<p class="starting">Opening the crew desk</p>');
  const open = d.items.filter((i) => !i.closed_at), closed = d.items.filter((i) => i.closed_at).slice(0, 6), ringing = d.emergencies.filter((e) => !e.acked_at);
  const people = new Map(d.units.flatMap((u) => u.crew.map((m) => [m.staff_id, m.name])));
  for (const t of d.threads) people.delete(t.staff_id);
  morph($("#app"), `<header><strong>Crew desk, ${esc(d.agency.name)}</strong><span class="${lost || !d.dispatch_ok ? "warn" : "mute"}">${lost ? "No connection. This is not up to date." : d.dispatch_ok ? time(d.now) : `Dispatch has not answered since ${time(d.dispatch_at)}`}</span>${canSound() ? "" : '<button class="plain" data-do="sound">Turn on the alarm sound</button>'}</header>
    ${d.emergencies.map((e) => `<section class="alarm ${e.acked_at ? "ok" : ""}" data-k="${e.emergency_id}" role="alert"><div><h1>${esc(e.name)}, ${esc(e.vehicle_name)}: emergency</h1><p>${e.acked_at ? `Answered by ${esc(e.acked_by)} at ${time(e.acked_at)}. Open until the crew says they are safe.` : `Pressed at ${time(e.at)}${e.ended_at ? `, ended by the crew at ${time(e.ended_at)}` : ""}.${e.unanswered ? " Nobody has answered for over a minute." : ""}`}${e.lat != null ? ` <a href="https://www.google.com/maps/search/?api=1&query=${e.lat},${e.lon}" target="_blank" rel="noreferrer">Where they were</a>` : ""}</p></div>${e.acked_at ? "" : `<button data-do="answer" data-id="${e.emergency_id}">I have it</button>`}</section>`).join("")}
    <main><div class="cols"><div><section><h2>Waiting for you</h2><ul class="items">${open.map(item).join("") || '<li class="mute">Nothing is waiting.</li>'}${closed.map(item).join("")}</ul></section>
    <section><h2>Units on duty</h2>${d.units.length ? `<table><thead><tr><th>Unit</th><th>Crew</th><th>Doing</th><th>Position</th></tr></thead><tbody>${d.units.map(unit).join("")}</tbody></table>` : '<p class="mute">No unit is on duty right now.</p>'}</section></div>
    <div><section><h2>Messages</h2>${d.threads.map(thread).join("")}${people.size ? `<form class="write" data-form="new"><select name="staff" class="plain" aria-label="Crew member">${[...people].map(([id, n]) => `<option value="${id}">${esc(n)}</option>`).join("")}</select><button class="plain">Write to them</button></form>` : ""}</section>
    <section><h2>Test texts</h2><p class="mute small">These would go to people's phones. Nothing is sent.</p><ul class="items">${d.test_texts.slice(0, 8).map((t) => `<li class="old">${time(t.at)} ${esc(t.to_name)}: ${esc(t.text)}</li>`).join("") || '<li class="mute">None yet.</li>'}</ul></section></div></div></main>`);
  if (ringing.length) siren(); else quiet();
  document.title = ringing.length ? "EMERGENCY, crew desk" : open.length ? `(${open.length}) Crew desk` : "Crew desk";
}

async function look() {
  clearTimeout(turn);
  if (token) {
    try {
      const n = await api("GET", "/api/v1/desk");
      d = n; lost = false;
      if (fresh && d.threads.some((t) => t.staff_id === fresh.staff_id)) fresh = null;
      if (fresh) d.threads.unshift(fresh);
      const now = new Set([...d.items.filter((i) => !i.closed_at).map((i) => `i${i.item_id}`), ...d.threads.map((t) => `t${t.staff_id}${t.unread}`).filter((x) => !x.endsWith("0"))]);
      if (seen && [...now].some((x) => !seen.has(x))) ping();
      seen = now;
      for (const p of d.items.flatMap((i) => i.detail?.photo_ids || [])) if (!photos.has(p)) fetch(`/api/v1/photos/${p}`, { headers: { Authorization: `Bearer ${token}` } }).then((r) => (r.ok ? r.blob() : null)).then((b) => { if (b) { photos.set(p, URL.createObjectURL(b)); render(); } }, () => {});
      if (openThread && d.threads.find((t) => t.staff_id === openThread)?.unread && !document.hidden) api("POST", "/api/v1/desk/messages/read", { staff_id: openThread }).catch(() => {});
    } catch { lost = true; }
  }
  render();
  turn = setTimeout(look, 2000);
}

const acts = {
  sound: () => setTimeout(render, 200),
  answer: (b) => api("POST", `/api/v1/desk/emergencies/${b.dataset.id}/answer`),
  decide: (b) => api("POST", `/api/v1/desk/items/${b.dataset.id}`, { yes: !!b.dataset.yes, note: "" }),
  thread: (b) => { openThread = openThread === b.dataset.staff ? null : b.dataset.staff; },
};
document.addEventListener("click", async (e) => {
  const b = e.target.closest("[data-do]");
  if (!b) return;
  b.disabled = true;
  try { await acts[b.dataset.do](b); } catch (x) { toast(x.status ? x.message : "No connection. Nothing was changed."); } finally { b.disabled = false; }
  look();
});
document.addEventListener("submit", async (e) => {
  e.preventDefault();
  const f = e.target, kind = f.dataset.form;
  try {
    if (kind === "signin") {
      const r = await fetch("/api/v1/sign-in", { method: "POST", body: JSON.stringify({ staff_id: f.staff.value.trim(), pin: f.pin.value }) }), v = await r.json();
      if (!r.ok) throw new Error(v.error.message);
      if (v.user.role !== "dispatcher") throw new Error("The crew desk is for dispatchers. Crews use the phone app.");
      token = v.token; sessionStorage.setItem("crew-desk", token);
    } else if (kind === "new") {
      const id = f.staff.value, n = f.staff.selectedOptions[0].textContent;
      fresh = { staff_id: id, name: n, unread: 0, messages: [] }; d.threads.unshift(fresh); openThread = id;
      render(); $(`[data-staff="${id}"] textarea`)?.focus();
      return;
    } else {
      if (!f.text.value.trim()) return;
      await api("POST", "/api/v1/desk/messages", { staff_id: f.dataset.staff, text: f.text.value }); f.text.value = "";
    }
    look();
  } catch (x) { const el = $(".err", f); if (el) el.textContent = x.message; else toast(x.message); }
});
document.addEventListener("pointerdown", () => { if (d) setTimeout(render, 300); }, { once: true });
look();
