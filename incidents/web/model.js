// The thinking behind the screens, without the page, so that it can be tested alone.

export const plural = (n, one, many = one + "s") => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;
export const cap = (s) => s && s[0].toUpperCase() + s.slice(1);
export const list = (l) => (l.length < 2 ? l.join("") : `${l.slice(0, -1).join(", ")} and ${l.at(-1)}`);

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

const noon = (d) => Date.parse(d + "T12:00:00Z");
export const addDays = (d, n) => new Date(noon(d) + n * 864e5).toISOString().slice(0, 10);
export const dayName = (d, today, how = {}) => new Date(noon(d)).toLocaleDateString("en-US", { timeZone: "UTC", month: "short", day: "numeric", ...(today && d.slice(0, 4) === today.slice(0, 4) ? {} : { year: "numeric" }), ...how });

// ---------- deadlines ----------

// due says when something has to be done, as people say it.
export function due(iso, exact, now, zone, today) {
  const ms = Date.parse(iso) - now, late = ms < 0, m = Math.floor(Math.abs(ms) / 60e3), h = Math.floor(m / 60);
  const d = Math.round((noon(wall(iso, zone).slice(0, 10)) - noon(today)) / 864e5);
  if (exact && h < 48) return { late, near: h < 24, text: `${m < 120 ? plural(m, "minute") : `${h} hours`} ${late ? "late" : "left"}` };
  if (late) return { late, near: true, text: d === 0 ? "late since today" : `${plural(-d, "day")} late` };
  return { late, near: d < 2, text: d === 0 ? "today" : d === 1 ? "tomorrow" : d < 7 ? `by ${new Date(noon(wall(iso, zone).slice(0, 10))).toLocaleDateString("en-US", { timeZone: "UTC", weekday: "long" })}` : `by ${dayName(wall(iso, zone).slice(0, 10), today)}` };
}
// first is the open step that comes first.
export const first = (c) => c.steps.filter((s) => !s.done_at).sort((a, b) => Date.parse(a.due_at) - Date.parse(b.due_at))[0];
// order puts what presses most on top, and cases without open steps at the end.
export const order = (l) => [...l].sort((a, b) => (Date.parse(first(a)?.due_at) || Infinity) - (Date.parse(first(b)?.due_at) || Infinity) || b.number - a.number);

// ---------- words ----------

export const SHORT = { complaint: "Complaint", patient: "Patient", device: "Device", vehicle: "Vehicle", abuse: "Abuse or neglect", property: "Lost or broken", other: "Something else", praise: "Thank you" };
export const HARM = { "": "harm not known yet", none: "no harm", minor: "some harm", serious: "serious harm", death: "a death" };

// lacks lists what keeps a case from being closed.
export function lacks(c) {
  const n = c.steps.filter((s) => !s.done_at).length, out = n ? [`${plural(n, "step")} still to do`] : [];
  if (c.facts.kind !== "praise" && !c.review.findings) out.push("what was found");
  if (c.facts.kind !== "praise" && !c.review.outcome) out.push("whether it happened as reported");
  return out;
}

// has says whether every word of a search is somewhere in a case.
export function has(c, words, names) {
  const text = [c.number, SHORT[c.facts.kind], c.form.happened, c.form.where, c.form.trip_id, c.form.patient_name, c.form.from.name, names(c), c.review.findings].join(" ").toLowerCase();
  return words.toLowerCase().split(/\s+/).every((w) => text.includes(w));
}

// start is a letter with nothing in it but who writes to whom.
export const start = (c, set) => `Dear ${c.form.from.name || "Sir or Madam"},\n\n\n\n${set.signs || ""}`;
