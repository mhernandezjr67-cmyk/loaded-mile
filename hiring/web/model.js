// The thinking behind the screens, without the page, so that it can be tested alone.

export const plural = (n, one, many = one + "s") => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;
export const cap = (s) => s && s[0].toUpperCase() + s.slice(1);
export const list = (l) => (l.length < 2 ? l.join("") : `${l.slice(0, -1).join(", ")} and ${l.at(-1)}`);

const noon = (d) => Date.parse(d + "T12:00:00Z");
export const addDays = (d, n) => new Date(noon(d) + n * 864e5).toISOString().slice(0, 10);
export const gap = (a, b) => Math.round((noon(b) - noon(a)) / 864e5);
export const dayName = (d, today, how = {}) => (d ? new Date(noon(d)).toLocaleDateString("en-US", { timeZone: "UTC", month: "short", day: "numeric", ...(today && d.slice(0, 4) === today.slice(0, 4) ? {} : { year: "numeric" }), ...how }) : "");

// due says when something has to be done, as people say it.
export function due(d, today) {
  if (!d) return { late: false, near: false, text: "when the day is set" };
  const n = gap(today, d);
  if (n < 0) return { late: true, near: true, text: `${plural(-n, "day")} late` };
  return { late: false, near: n < 2, text: n === 0 ? "today" : n === 1 ? "tomorrow" : n < 7 ? `by ${dayName(d, today, { weekday: "long", month: undefined, day: undefined, year: undefined })}` : `by ${dayName(d, today)}` };
}

export const open = (p) => p.steps.filter((s) => !s.done_on);
// first is the open step that comes first. Steps without a day come last.
export const first = (p) => open(p).filter((s) => s.due_on).sort((a, b) => a.due_on.localeCompare(b.due_on))[0];

// now picks what to show today: people with something wrong or due within some days, the most
// urgent first, each with those steps.
export function now(people, today, days = 7) {
  const until = addDays(today, days);
  return people.map((p) => ({ p, steps: open(p).filter((s) => s.due_on && s.due_on <= until) })).filter((x) => x.steps.length || x.p.wrong.length)
    .sort((a, b) => !!b.p.wrong.length - !!a.p.wrong.length || (a.steps[0]?.due_on || "9").localeCompare(b.steps[0]?.due_on || "9") || a.p.name.localeCompare(b.p.name));
}

// where says in few words where somebody is.
export function where(p, today) {
  const f = p.facts, d = (x) => dayName(x, today);
  switch (p.stage) {
    case "applied": return `Applied ${d(f.applied_on)}`;
    case "talking": return `Talked on ${d(f.talked_on)}`;
    case "offered": return `Offer on ${d(f.offered_on)}`;
    case "starting": return `Begins ${gap(today, f.start_on) === 1 ? "tomorrow" : d(f.start_on)}`;
    case "here": return f.left_on ? `Last day ${d(f.left_on)}` : gap(f.start_on, today) === 0 ? "First day today" : `Here since ${d(f.start_on)}`;
    case "left": return `Left on ${d(f.left_on)}`;
  }
  return `${f.end === "declined" ? "Said no" : "Not hired"}, ${d(f.ended_on)}`;
}

// road gives the stations from the application to the last day.
export function road(p, today, alone) {
  const f = p.facts, done = p.steps.find((s) => s.step === "alone"), out = [["Applied", f.applied_on], ["Talked", f.talked_on], ["Offer", f.offered_on]];
  if (f.end) out.push([f.end === "declined" ? "They said no" : "Not hired", f.ended_on]);
  else if (f.worked_before) out.splice(0, 3, ["First day", f.start_on], ...(f.left_on ? [["Last day", f.left_on]] : []));
  else {
    out.push(["First day", f.start_on]);
    if (done || !p.steps.length) out.push(["Works alone", done ? done.done_on || done.due_on : f.start_on && addDays(f.start_on, alone), !!done?.done_on]);
    if (f.left_on) out.push(["Last day", f.left_on]);
  }
  return out.filter(([name, d]) => d || !["Talked"].includes(name) || !f.offered_on).map(([name, d, sure = true]) => ({ name, day: d || "", past: !!d && d <= today && sure }));
}

// next is what can happen to somebody from here.
export function next(p) {
  switch (p.stage) {
    case "applied": return ["talked", "offer", "start", "no"];
    case "talking": return ["offer", "start", "no", "declined"];
    case "offered": case "starting": return ["start", "declined", "no"];
    case "here": return ["left"];
  }
  return [];
}

// may says whether somebody's papers may be erased.
export const may = (p, today) => !p.erased_at && !!p.keep_until && p.keep_until < today && p.stage !== "here";
export const has = (p, words) => { const t = [p.name, p.form.staff_id, p.form.phone, p.form.email].join(" ").toLowerCase(); return words.toLowerCase().split(/\s+/).every((w) => t.includes(w)); };
