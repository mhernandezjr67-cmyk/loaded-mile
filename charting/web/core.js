// The chart rules, written in Go and shared with the server.
export let catalog, sections, lists;
const fields = new Map(), labels = {};

export async function loadRules() {
  const go = new Go();
  const ready = new Promise((ok) => { globalThis.chartReady = ok; });
  const res = await fetch("/chart.wasm");
  const { instance } = await WebAssembly.instantiate(await res.arrayBuffer(), go.importObject);
  go.run(instance);
  await ready;
  catalog = ask("chartCatalog");
  ({ sections, lists } = catalog);
  for (const s of sections) for (const f of s.fields) fields.set(`${s.key}/${f.key}`, { ...f, section: s });
  for (const [name, rows] of Object.entries(lists)) labels[name] = Object.fromEntries(rows);
}

function ask(name, arg) {
  const out = JSON.parse(globalThis[name](arg === undefined ? "" : JSON.stringify(arg)));
  if (out && out.error) throw new Error(out.error);
  return out;
}

export const fold = (records) => ask("chartFold", records);
export const checkEvent = (event) => ask("chartCheckEvent", event);
export function field(path) {
  const p = path.split("/");
  return fields.get(`${p[0]}/${p[p.length - 1]}`);
}
export const section = (key) => sections.find((s) => s.key === key);
export const label = (list, code) => labels[list]?.[code] ?? code;

export function uuid() {
  if (crypto.randomUUID) return crypto.randomUUID();
  const b = crypto.getRandomValues(new Uint8Array(16));
  b[6] = (b[6] & 15) | 64; b[8] = (b[8] & 63) | 128;
  const h = [...b].map((x) => x.toString(16).padStart(2, "0")).join("");
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
}

// Trip IDs are made on the tablet with no server to ask, so they carry the date,
// 30 random bits and a check letter that catches a mistyped character.
const LETTERS = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
const checkLetter = (six) => LETTERS[[...six].reduce((n, c, i) => n + LETTERS.indexOf(c) * (2 * i + 1), 0) % 32];
export function newTripID(date) {
  const six = [...crypto.getRandomValues(new Uint8Array(6))].map((b) => LETTERS[b % 32]).join("");
  return `${date.slice(2).replaceAll("-", "")}-${six}${checkLetter(six)}`;
}
// Dispatch makes its own trip IDs. A booked ride is charted under that ID, so the two records meet.
export const readDispatchID = (text) => { const m = /^TRP-?([A-Z2-7]{12})$/.exec(text.trim().toUpperCase()); return m ? `TRP-${m[1]}` : null; };
export function readTripID(text) {
  const booked = readDispatchID(text);
  if (booked) return booked;
  const t = text.toUpperCase().replace(/[^0-9A-Z]/g, "").replace(/O/g, "0").replace(/[IL]/g, "1");
  const m = /^(\d{6})(.{6})(.)$/.exec(t);
  return m && [...m[2]].every((c) => LETTERS.includes(c)) && checkLetter(m[2]) === m[3] ? `${m[1]}-${m[2]}${m[3]}` : null;
}

// Local time with its offset, to the minute: 2026-12-30T14:07:00-06:00
export function stamp(d) {
  const p = (n) => String(n).padStart(2, "0"), z = -d.getTimezoneOffset(), a = Math.abs(z);
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}:00${z < 0 ? "-" : "+"}${p(Math.floor(a / 60))}:${p(a % 60)}`;
}
