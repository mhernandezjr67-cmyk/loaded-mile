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

// ---------- the clock ----------

// left says how much time there is, as people say it: a big figure and a word.
export function left(due, now) {
  const ms = Date.parse(due) - now, late = ms < 0, m = Math.floor(Math.abs(ms) / 60e3), h = Math.floor(m / 60), d = Math.floor(h / 24);
  const [n, word] = m < 120 ? [m, m === 1 ? "minute" : "minutes"] : h < 48 ? [h, "hours"] : [d, "days"];
  return { late, n, word, text: late ? `${n} ${word} late` : `${n} ${word} left` };
}
// heat is how much it presses: late, now (a day), soon (a week) or later.
export const heat = (due, now) => { const h = (Date.parse(due) - now) / 36e5; return h < 0 ? "late" : h < 24 ? "now" : h < 168 ? "soon" : "later"; };

// ---------- words ----------

export const KINDS = [
  ["injury", "Somebody was hurt", "Hurt"],
  ["sharps", "A needle or something sharp broke the skin", "Needle or sharp"],
  ["splash", "Blood or a body fluid got into the eyes, the mouth or broken skin", "Splash"],
  ["airborne", "They were near a patient who may have TB, measles or the like", "Disease in the air"],
  ["illness", "The work made somebody sick", "Illness"],
  ["near", "Nobody was hurt, but it was close", "Close call"],
];
export const kindName = (k) => KINDS.find((x) => x[0] === k)?.[2] || k;
export const COLUMN = { death: "Death", away: "Days away from work", limited: "Limited work", other: "Other recorded case" };
export const TYPES = [["injury", "Injury"], ["skin", "Skin disorder"], ["breathing", "Breathing condition"], ["poisoning", "Poisoning"], ["hearing", "Hearing loss"], ["other", "Any other illness"]];

// standing says in few words where a case is.
export function standing(c) {
  if (c.decision.record === "ask") return "Not decided";
  if (c.decision.record === "no") return c.number ? "Crossed out" : "Not on the log";
  const d = c.decision;
  return `${COLUMN[d.column]}${d.days_away + d.days_limited ? `, ${plural(d.days_away + d.days_limited, "day")}` : ""}`;
}

// missing lists what the 301 report still lacks.
export function missing(c) {
  const f = c.form, out = [], ask = (v, w) => { if (!v) out.push(w); };
  ask(f.home_address, "home address"); ask(f.birth_date, "birth date"); ask(f.hired_on, "first day of work here"); ask(f.sex, "sex"); ask(f.began_work, "when they began work that day");
  ask(f.doing, "what they were doing"); ask(f.happened, "what happened"); ask(f.harm, "what was hurt"); ask(f.object, "what hurt them");
  if (c.facts.care === "medical") { ask(f.doctor, "who treated them"); ask(f.clinic, "where they were treated"); }
  return out;
}
export const tenths = (n) => (n / 10).toFixed(1);
