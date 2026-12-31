// The thinking behind the screens, without the page, so that it can be tested alone.

export const plural = (n, one, many = one + "s") => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;
export const cap = (s) => s && s[0].toUpperCase() + s.slice(1);

// hm writes minutes as hours and minutes, such as 41:30.
export const hm = (m) => `${m < 0 ? "-" : ""}${Math.floor(Math.abs(m) / 60).toLocaleString("en-US")}:${String(Math.abs(m) % 60).padStart(2, "0")}`;
export const long = (m) => { const h = Math.floor(m / 60), r = m % 60; return h && r ? `${h.toLocaleString("en-US")} h ${r} min` : h ? plural(h, "hour") : plural(r, "minute"); };

export function money(text) {
  const m = /^\$?\s*(\d{1,3}(?:,\d{3})+|\d*)(?:\.(\d{1,2}))?$/.exec(String(text).trim());
  if (!m || (!m[1] && !m[2])) return null;
  return Number((m[1] || "0").replaceAll(",", "")) * 100 + Number((m[2] || "").padEnd(2, "0"));
}
export const dollars = (c) => `${c < 0 ? "-" : ""}$${Math.floor(Math.abs(c) / 100).toLocaleString("en-US")}.${String(Math.abs(c) % 100).padStart(2, "0")}`;

// minutesOf reads a length of time as people type it: 8, 7.5, 7:30.
export function minutesOf(text) {
  const t = String(text).trim();
  let m = /^(\d{1,3}):([0-5]\d)$/.exec(t);
  if (m) return +m[1] * 60 + +m[2];
  m = /^(\d{1,3})(?:\.(\d{1,2}))?$/.exec(t);
  return m ? +m[1] * 60 + Math.round((Number(("." + (m[2] || "0"))) * 60)) : null;
}

// ---------- time of day at the agency ----------

// The person at the screen may sit in another time zone than the agency, so every time is
// shown and typed as the agency's own.
const made = {};
function pieces(ms, zone) {
  const f = (made[zone] ||= new Intl.DateTimeFormat("en-US", { timeZone: zone, hourCycle: "h23", year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" }));
  return Object.fromEntries(f.formatToParts(ms).map((p) => [p.type, p.value]));
}
export function wall(iso, zone) {
  if (!iso) return "";
  const p = pieces(Date.parse(iso), zone);
  return `${p.year}-${p.month}-${p.day}T${p.hour}:${p.minute}`;
}
// unwall turns a time of day at the agency into a moment. An hour that the clocks skip
// moves on by an hour, and one that comes twice is the first.
export function unwall(text, zone) {
  const m = /^(\d{4})-(\d\d)-(\d\d)T(\d\d):(\d\d)/.exec(text);
  if (!m) return null;
  const want = Date.UTC(+m[1], +m[2] - 1, +m[3], +m[4], +m[5]);
  const off = (ms) => { const p = pieces(ms, zone); return Date.UTC(+p.year, +p.month - 1, +p.day, +p.hour, +p.minute) - ms; };
  const a = want - off(want - 864e5), b = want - off(want + 864e5);
  for (const t of [Math.min(a, b), Math.max(a, b)]) if (t + off(t) === want) return new Date(t).toISOString();
  return new Date(a).toISOString();
}
export const clockAt = (iso, zone) => new Date(iso).toLocaleTimeString("en-US", { timeZone: zone, hour: "numeric", minute: "2-digit" });
export const dayAt = (iso, zone, how = { weekday: "short", month: "short", day: "numeric" }) => new Date(iso).toLocaleDateString("en-US", { timeZone: zone, ...how });
export const addDays = (d, n) => new Date(Date.parse(d + "T12:00:00Z") + n * 864e5).toISOString().slice(0, 10);
export const dayName = (d, how = { month: "short", day: "numeric" }) => new Date(d + "T12:00:00Z").toLocaleDateString("en-US", { timeZone: "UTC", ...how });

// ---------- the week as bars ----------

export const LIMIT = 2400; // 40 hours

// bars puts everyone's week on one scale, with the line at 40 hours at the same place.
export function bars(people) {
  const top = Math.max(LIMIT * 1.2, ...people.map((p) => p.done_minutes + p.planned_minutes)), at = (m) => Math.round((m / top) * 1000) / 10;
  return {
    line: at(LIMIT),
    rows: people.map((p) => {
      const all = p.done_minutes + p.planned_minutes, stop = p.exempt ? Infinity : LIMIT, cut = (a, z) => Math.max(0, Math.min(z, stop) - a);
      const pieces = [];
      const add = (kind, from, minutes) => { if (minutes > 0) pieces.push({ kind, left: at(from), wide: at(minutes) }); };
      add("done", 0, cut(0, p.done_minutes));
      add("done over", Math.max(stop, 0), p.done_minutes - stop);
      add("plan", p.done_minutes, cut(p.done_minutes, all));
      add("plan over", Math.max(stop, p.done_minutes), all - Math.max(stop, p.done_minutes));
      return { ...p, all, room: p.exempt ? null : Math.max(0, LIMIT - all), pieces };
    }),
  };
}

// strip gives one duty as a line, with what is not counted cut out of it.
export function strip(d, now) {
  const a = Date.parse(d.from), z = d.to ? Date.parse(d.to) : d.forgot ? Date.parse(d.planned_to || d.from) : now;
  if (!(z > a)) return [];
  const x = (t) => Math.round(((t - a) / (z - a)) * 1000) / 10;
  return d.not_counted.map((o) => ({ left: x(Math.max(a, Date.parse(o.from))), wide: Math.round((x(Math.min(z, Date.parse(o.to))) - x(Math.max(a, Date.parse(o.from)))) * 10) / 10 }));
}
