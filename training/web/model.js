// The thinking behind the screens, without the page, so that it can be tested alone.

export const plural = (n, one, many = one + "s") => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;
export const cap = (s) => s && s[0].toUpperCase() + s.slice(1);
export const list = (l) => (l.length < 2 ? l.join("") : `${l.slice(0, -1).join(", ")} and ${l.at(-1)}`);

const noon = (d) => Date.parse(d + "T12:00:00Z");
export const addDays = (d, n) => new Date(noon(d) + n * 864e5).toISOString().slice(0, 10);
export const between = (a, b) => Math.round((noon(b) - noon(a)) / 864e5);
export const dayName = (d, today, how = {}) => new Date(noon(d)).toLocaleDateString("en-US", { timeZone: "UTC", month: "short", day: "numeric", ...(today && d.slice(0, 4) === today.slice(0, 4) ? {} : { year: "numeric" }), ...how });

// LEVELS as people say them.
export const LEVELS = [["driver", "Driver"], ["eca", "ECA"], ["emt", "EMT"], ["aemt", "Advanced EMT"], ["paramedic", "Paramedic"]];
export const levelName = (l) => LEVELS.find((x) => x[0] === l)?.[1] || l;

// hours writes contact hours: 50 minutes make one.
export const hours = (minutes) => String(Math.floor((minutes / 50) * 10) / 10);
// minutesOf reads clock time as people type it: 2, 1.5, 1:30 are hours.
export function minutesOf(text) {
  const t = String(text).trim();
  let m = /^(\d{1,3}):([0-5]\d)$/.exec(t);
  if (m) return +m[1] * 60 + +m[2];
  m = /^(\d{1,3}(?:\.\d{1,2})?)$/.exec(t);
  return m ? Math.round(+m[1] * 60) : null;
}

// words says how one paper stands, short enough for a cell of the wall chart.
export function words(s, today) {
  const on = s.to_date ? dayName(s.to_date, today) : "";
  switch (s.state) {
    case "ended": return `Ended ${on}`;
    case "missing": return "Missing";
    case "low": return "For a lower level";
    case "due": return `Due ${on}`;
    case "declined": return "Declined";
    default: return on || "Yes";
  }
}
// late are the states that need a person, the worst first.
const ORDER = ["ended", "missing", "low", "soon", "due", "unchecked", "declined", "ok"];
export const worst = (states) => states.reduce((a, s) => Math.min(a, ORDER.indexOf(s.state)), ORDER.length - 1);
export const todo = (s) => ["ended", "missing", "low", "soon", "due", "unchecked"].includes(s.state);

// sentence says it in full, for a list.
export function sentence(s, kind, today) {
  const n = kind.name;
  switch (s.state) {
    case "ended": return `${n} ended ${dayName(s.to_date, today)}.`;
    case "missing": return `${n} is not on file.`;
    case "low": return `${n} is for a lower level.`;
    case "soon": return `${n} ends ${s.days_left === 0 ? "today" : s.days_left === 1 ? "tomorrow" : `in ${s.days_left} days, on ${dayName(s.to_date, today)}`}.`;
    case "due": return `${n} is due by ${dayName(s.to_date, today)}.`;
    case "unchecked": return `${n}: nobody has looked it up yet.`;
    default: return "";
  }
}

export const WAY = { education: "Continuing education", registry: "National Registry", course: "Recertification course", exam: "National Registry exam" };
// renewal says what is left to do.
export function renewal(r, edu) {
  const out = [];
  if (r.missing.includes("education")) out.push(edu ? `${hours(edu.left_minutes)} more hours of continuing education` : "More hours of continuing education");
  if (r.missing.includes("registry")) out.push("A National Registry card that has not ended");
  if (r.missing.includes("course")) out.push("The recertification course");
  if (r.missing.includes("exam")) out.push("The exam");
  if (r.missing.includes("law")) out.push("The test on the state's EMS rules");
  return out;
}
