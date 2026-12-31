// The thinking behind the screens, without the page, so that it can be tested alone.

export const plural = (n, one, many = one + "s") => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;
export const cap = (s) => s && s[0].toUpperCase() + s.slice(1);

// ---------- numbers people type ----------

// money reads what a person types and gives whole cents, or null.
export function money(text) {
  const m = /^\$?\s*(\d{1,3}(?:,\d{3})+|\d*)(?:\.(\d{1,2}))?$/.exec(String(text).trim());
  if (!m || (!m[1] && !m[2])) return null;
  return Number((m[1] || "0").replaceAll(",", "")) * 100 + Number((m[2] || "").padEnd(2, "0"));
}
export const dollars = (c) => `${c < 0 ? "-" : ""}$${(Math.floor(Math.abs(c) / 100)).toLocaleString("en-US")}.${String(Math.abs(c) % 100).padStart(2, "0")}`;

// tenths reads miles, with or without one decimal place, and gives tenths of a mile.
export function tenths(text) {
  const m = /^(\d{1,3}(?:,\d{3})+|\d+)(?:\.(\d))?$/.exec(String(text).trim());
  return m ? Number(m[1].replaceAll(",", "")) * 10 + Number(m[2] || 0) : null;
}
export const miles = (t) => (t === null || t === undefined ? "" : Math.round(t / 10).toLocaleString("en-US"));

// gallons gives thousandths.
export function gallons(text) {
  const m = /^(\d+)?(?:\.(\d{1,3}))?$/.exec(String(text).trim());
  return m && (m[1] || m[2]) ? Number(m[1] || 0) * 1000 + Number((m[2] || "").padEnd(3, "0")) : null;
}

// ---------- days ----------

const noon = (d) => Date.parse(d + "T12:00:00Z");
export const daysBetween = (a, b) => Math.round((noon(b) - noon(a)) / 864e5);
export const addDays = (d, n) => new Date(noon(d) + n * 864e5).toISOString().slice(0, 10);

export function inDays(n) {
  if (n === 0) return "today";
  if (n === 1) return "tomorrow";
  if (n === -1) return "yesterday";
  const a = Math.abs(n), text = a < 60 ? `${a} days` : `${Math.round(a / 30.4)} months`;
  return n < 0 ? `${text} ago` : `in ${text}`;
}

// dueWords says how one service stands, in the words a mechanic would use.
export function dueWords(l) {
  if (l.never && !l.due_on && l.due_odometer_tenths === null) return "No odometer reading yet";
  const byMiles = l.left_tenths !== null, byDate = l.days_left !== null, parts = [];
  if (byMiles) parts.push(l.left_tenths <= 0 ? `${plural(Math.round(-l.left_tenths / 10), "mile")} late` : `in ${plural(Math.round(l.left_tenths / 10), "mile")}`);
  if (byDate) parts.push(l.days_left < 0 ? `${plural(-l.days_left, "day")} late` : `${byMiles ? "or " : ""}${inDays(l.days_left)}`);
  // What is late by miles and not by date is late: the other half would only confuse.
  if (l.state === "late" && byMiles && byDate) return l.left_tenths <= 0 ? parts[0] : parts[1].replace("or ", "");
  // What is soon is soon by one of them. The likely date says which.
  if (l.state === "soon" && byMiles && byDate) return l.expected_on === l.due_on ? parts[1].replace("or ", "") : parts[0];
  return parts.join(" ");
}

// ---------- the next twelve weeks ----------

export const WEEKS = 12;

// ahead puts what is coming on a line of weeks, one line for each vehicle, so that three
// things can be done on one visit to the shop. Late ones stand before the first week.
export function ahead(vehicles, services, papers, today) {
  const end = WEEKS * 7, rows = [];
  for (const v of vehicles) {
    const marks = [];
    for (const s of services) if (s.vehicle_id === v.vehicle_id && (s.expected_on || s.state === "late")) marks.push({ kind: "service", id: s.service_id, name: s.name, state: s.state, day: s.state === "late" ? -1 : Math.max(0, daysBetween(today, s.expected_on)) });
    for (const p of papers) if (p.vehicle_id === v.vehicle_id) marks.push({ kind: "paper", id: p.paper_id, name: p.what, state: p.state, day: p.days_left < 0 ? -1 : p.days_left });
    const seen = marks.filter((m) => m.day < end).sort((a, b) => a.day - b.day || a.name.localeCompare(b.name));
    // Marks closer than five days share a place, because they can share a visit.
    const groups = [];
    for (const m of seen) {
      const last = groups.at(-1);
      if (last && (last.day < 0) === (m.day < 0) && m.day - last.day < 5) last.marks.push(m); else groups.push({ day: m.day, marks: [m] });
    }
    rows.push({ vehicle: v, groups });
  }
  return rows;
}

// months gives where each month starts on that line.
export function months(today) {
  const out = [];
  for (let d = 0; d < WEEKS * 7; d++) {
    const day = addDays(today, d);
    if (d === 0 || day.endsWith("-01")) out.push({ day: d, name: new Date(noon(day)).toLocaleDateString("en-US", { month: "long", timeZone: "UTC" }) });
  }
  if (out.length > 1 && out[1].day < 12) out.shift(); // no room for its name
  return out;
}

// ---------- bar codes on packages ----------

// gs1 reads the text of a GS1 bar code, as a hand scanner types it: the item's number,
// the lot, and the date it expires. It gives null for anything else.
const FIXED = { "00": 18, "01": 14, "02": 14, 11: 6, 12: 6, 13: 6, 15: 6, 16: 6, 17: 6, 20: 2 }, OPEN = { 10: 20, 21: 20, 22: 20, 30: 8, 37: 8, 240: 30, 241: 30 };
export function gs1(text, year = new Date().getFullYear()) {
  let t = String(text).trim().replace(/^\](d2|C1|e0|Q3)/, "").replace(/<GS>|\\x1d|\{GS\}/gi, "\x1d");
  const out = { gtin: "", lot: "", expires: "" };
  if (t.startsWith("(")) { // the letters printed under the code
    const parts = [...t.matchAll(/\((\d{2,4})\)([^(]*)/g)];
    if (!parts.length) return null;
    for (const [, k, v] of parts) if (!keep(out, k, v.trim(), year)) return null;
    return out.gtin ? out : null;
  }
  while (t) {
    if (t[0] === "\x1d") { t = t.slice(1); continue; }
    const two = t.slice(0, 2), three = t.slice(0, 3), k = FIXED[two] || OPEN[two] ? two : OPEN[three] ? three : "";
    if (!k) return null;
    t = t.slice(k.length);
    let v;
    if (FIXED[k]) { v = t.slice(0, FIXED[k]); if (v.length < FIXED[k]) return null; t = t.slice(FIXED[k]); } else { const stop = t.indexOf("\x1d"); v = stop < 0 ? t : t.slice(0, stop); if (!v || v.length > OPEN[k]) return null; t = stop < 0 ? "" : t.slice(stop + 1); }
    if (!keep(out, k, v, year)) return null;
  }
  return out.gtin ? out : null;
}

function keep(out, k, v, year) {
  if (k === "01") { if (!goodGTIN(v)) return false; out.gtin = v; }
  if (k === "10") out.lot = v.toUpperCase();
  if (k === "17") {
    const m = /^(\d\d)(\d\d)(\d\d)$/.exec(v);
    if (!m || +m[2] < 1 || +m[2] > 12) return false;
    let y = Math.floor(year / 100) * 100 + +m[1]; // the year closest to now
    if (y - year > 50) y -= 100; else if (year - y > 49) y += 100;
    const last = new Date(Date.UTC(y, +m[2], 0)).getUTCDate(), d = +m[3] || last; // day 00 is the end of the month
    if (d > last) return false;
    out.expires = `${y}-${m[2]}-${String(d).padStart(2, "0")}`;
  }
  return true;
}

export function goodGTIN(g) {
  if (!/^\d{14}$/.test(g)) return false;
  return [...g].reduce((s, c, i) => s + +c * (i % 2 ? 1 : 3), 0) % 10 === 0;
}

// ---------- counting ----------

// counted turns the boxes of a count into the lines to send. Boxes left empty mean that
// the item was not counted, and it is left alone.
export function counted(lines, typed, added) {
  const items = [], out = [], half = [];
  for (const l of lines) {
    const lots = l.lots.length ? l.lots : [{ lot_id: "none:" + l.item_id, lot: "", expires: "" }];
    const more = added.filter((a) => a.item_id === l.item_id && a.n > 0), filled = lots.filter((h) => (typed[h.lot_id] ?? "") !== "");
    if (!filled.length && !more.length) continue;
    if (filled.length < lots.length && l.lots.length) { half.push(l.item_id); continue; }
    items.push(l.item_id);
    for (const h of filled) { const n = Number(typed[h.lot_id]); if (n > 0) out.push({ item_id: l.item_id, lot: h.lot, expires: h.expires, n }); }
    for (const a of more) out.push({ item_id: a.item_id, lot: a.lot, expires: a.expires, n: a.n });
  }
  for (const a of added) if (a.n > 0 && !lines.some((l) => l.item_id === a.item_id)) { if (!items.includes(a.item_id)) items.push(a.item_id); out.push({ item_id: a.item_id, lot: a.lot, expires: a.expires, n: a.n }); }
  return { items, lines: out, half };
}
