// The thinking behind the screens, without the page, so that it can be tested alone.

export const plural = (n, one, many = one + "s") => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;
export const pct = (v) => (v === null || v === undefined ? "" : `${Math.round(v * 100)}%`);

// ---------- one call as a strip ----------

// What a lane shows, and the readings that a grown-up's chart would mark. They are
// marks for the eye, not a judgement: a child's normal is different, so a child has none.
export const LANES = [
  { key: "sbp", low: "dbp", name: "Pressure", unit: "mmHg", from: 40, to: 200, odd: (v) => v < 90 || v > 210 },
  { key: "hr", name: "Pulse", unit: "a minute", from: 30, to: 160, odd: (v) => v < 45 || v > 125 },
  { key: "rr", name: "Breathing", unit: "a minute", from: 0, to: 40, odd: (v) => v < 9 || v > 28 },
  { key: "spo2", name: "Oxygen level", unit: "%", from: 75, to: 100, odd: (v) => v < 90 },
  { key: "etco2", name: "End-tidal CO2", unit: "mmHg", from: 0, to: 70, odd: (v) => v < 25 || v > 60 },
  { key: "gcs", name: "Coma score", unit: "of 15", from: 3, to: 15, odd: (v) => v < 14 },
  { key: "glucose", name: "Blood sugar", unit: "mg/dL", from: 20, to: 400, odd: (v) => v < 60 || v > 400 },
  { key: "pain", name: "Pain", unit: "of 10", from: 0, to: 10, odd: () => false },
];

const W = 760, LEFT = 132, RIGHT = 744, TALL = 46, SMALL = 28;

// strip works out where everything goes. All places are in the picture's own units.
export function strip(story) {
  const stamps = [...story.vitals, ...story.events].map((x) => Date.parse(x.at)).filter(Number.isFinite);
  const phases = story.times.filter((t) => ["On the scene", "At the patient", "Left the scene", "At the destination"].includes(t.text));
  for (const p of phases) stamps.push(Date.parse(p.at));
  if (!stamps.length) return null;
  let a = Math.min(...stamps), z = Math.max(...stamps);
  const room = Math.max((z - a) * 0.03, 60e3); a -= room; z += room;
  const x = (t) => LEFT + ((Date.parse(t) - a) / (z - a)) * (RIGHT - LEFT);
  const child = /month|day/.test(story.age) || parseInt(story.age, 10) < 16;
  const lanes = [];
  let top = 58;
  for (const l of LANES) {
    const has = story.vitals.filter((v) => v[l.key] !== null && v[l.key] !== undefined);
    if (!has.length) continue;
    const high = l.low ? TALL : SMALL, all = has.flatMap((v) => (l.low && v[l.low] !== null ? [v[l.key], v[l.low]] : [v[l.key]]));
    const from = Math.min(l.from, ...all), to = Math.max(l.to, ...all), y = (v) => top + 16 + (1 - (v - from) / (to - from)) * (high - 8);
    let last = -Infinity;
    const points = has.map((v, i) => {
      const at = x(v.at), text = l.low && v[l.low] !== null ? `${num(v[l.key])}/${num(v[l.low])}` : num(v[l.key]);
      const wide = text.length * 7.4 + 6, end = i === has.length - 1;
      const next = has[i + 1] ? x(has[i + 1].at) : Infinity;
      const show = at - last > wide && (end || next - at > wide * 0.5 || at - last > wide * 2); // a number only where it fits
      if (show) last = at;
      return { x: at, y: y(v[l.key]), low: l.low && v[l.low] !== null ? y(v[l.low]) : null, value: v[l.key], text, show, odd: !child && l.odd(v[l.key]), before: v.before, at: v.at };
    });
    lanes.push({ name: l.name, unit: l.unit, key: l.key, top, high: high + 16, points });
    top += high + 24;
  }
  const events = story.events.map((e, i) => ({ n: i + 1, x: x(e.at), ...e }));
  // A number that would sit on the one before it moves to the right. Its line stays.
  let edge = -Infinity;
  for (const e of [...events].sort((p, q) => p.x - q.x)) { e.mark = Math.max(e.x, edge + 21); edge = e.mark; }
  return { wide: W, left: LEFT, right: RIGHT, high: top + 24, bottom: top, lanes, events, phases: phases.map((p) => ({ x: x(p.at), text: p.text, at: p.at })), ticks: ticks(a, z).map((t) => ({ x: x(new Date(t).toISOString()), at: t })) };
}

const num = (v) => String(Math.round(v * 10) / 10);

function ticks(a, z) {
  const min = 60e3, step = [1, 2, 5, 10, 15, 30, 60, 120, 240, 720, 1440].map((m) => m * min).find((s) => (z - a) / s <= 8) || (z - a) / 6;
  const out = [];
  for (let t = Math.ceil(a / step) * step; t <= z; t += step) out.push(t);
  return out;
}

// clock gives a time as the chart has it, in the chart's own time zone.
export function clock(at) {
  const m = /T(\d\d):(\d\d)/.exec(at);
  if (!m) return "";
  const h = +m[1];
  return `${h % 12 || 12}:${m[2]} ${h < 12 ? "AM" : "PM"}`;
}
export const offset = (at) => { const m = /([+-])(\d\d):(\d\d)$/.exec(at || ""); return m ? (m[1] === "-" ? -1 : 1) * (+m[2] * 60 + +m[3]) : 0; };
export const tickClock = (t, off) => clock(new Date(t + off * 60e3).toISOString());

// ---------- the report ----------

export function verdict(l) {
  const share = l.of ? l.met / l.of : null;
  if (!l.of) return { text: "No charts this month", tone: "mute" };
  if (l.signal === "down") return { text: "Lower than usual, and not by chance", tone: "need" };
  if (l.signal === "up") return { text: "Higher than usual, and not by chance", tone: "good" };
  if (l.goal) {
    if (l.high * 100 < l.goal) return { text: `Under the goal of ${l.goal}%`, tone: "need" };
    if (share * 100 >= l.goal) return { text: `At the goal of ${l.goal}%`, tone: "good" };
    return { text: `Goal ${l.goal}%. Too few charts to say more`, tone: "mute" };
  }
  return { text: l.usual.of >= 30 ? "As usual" : "Too few charts to say more", tone: "mute" };
}

// spark places the months of one measure. A month without charts is a gap.
export function spark(months, goal, wide = 190, high = 44) {
  const step = (wide - 12) / (months.length - 1), y = (s) => 5 + (1 - s) * (high - 10);
  const dots = months.map((m, i) => (m.of ? { x: 6 + i * step, y: y(m.met / m.of), of: m.of, met: m.met, i } : null));
  const lines = [];
  let run = [];
  for (const d of [...dots, null]) { if (d) run.push(`${d.x.toFixed(1)},${d.y.toFixed(1)}`); else { if (run.length > 1) lines.push(run.join(" ")); run = []; } }
  return { wide, high, dots: dots.filter(Boolean), lines, goal: goal ? y(goal / 100) : null };
}

// ---------- the queue ----------

export function dueWords(due, today) {
  const n = Math.round((Date.parse(due + "T12:00:00Z") - Date.parse(today + "T12:00:00Z")) / 864e5);
  return n < 0 ? `${plural(-n, "day")} late` : n === 0 ? "due today" : n === 1 ? "due tomorrow" : `due in ${n} days`;
}

// ready says what is still open before a review can be finished.
export function ready(questions, answers) {
  const open = questions.filter((q) => !answers[q.id]?.answer).length;
  const bare = questions.filter((q) => answers[q.id]?.answer === "no" && !answers[q.id].note?.trim()).length;
  return { open, bare, ok: !open && !bare };
}
