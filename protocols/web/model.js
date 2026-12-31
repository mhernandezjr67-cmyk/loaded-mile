// The thinking behind the screens, without the page, so that it can be tested alone.

export const plural = (n, one, many = one + "s") => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;
export const cap = (s) => s && s[0].toUpperCase() + s.slice(1);
export const list = (l) => (l.length < 2 ? l.join("") : `${l.slice(0, -1).join(", ")} and ${l.at(-1)}`);

const noon = (d) => Date.parse(d + "T12:00:00Z");
export const addDays = (d, n) => new Date(noon(d) + n * 864e5).toISOString().slice(0, 10);
export const dayName = (d, today, how = {}) => new Date(noon(d)).toLocaleDateString("en-US", { timeZone: "UTC", month: "short", day: "numeric", ...(today && d.slice(0, 4) === today.slice(0, 4) ? {} : { year: "numeric" }), ...how });

export const KINDS = [["protocol", "Treatment protocol"], ["list", "Equipment, supplies and drugs"], ["policy", "Policy"], ["notice", "Notice"]];
export const medical = (kind) => kind === "protocol" || kind === "list";
export const LEVELS = [["office", "Office and dispatch"], ["driver", "Driver"], ["eca", "ECA"], ["emt", "EMT"], ["aemt", "Advanced EMT"], ["paramedic", "Paramedic"]];
export const levelName = (l) => LEVELS.find((x) => x[0] === l)?.[1] || l;

// ---------- the text ----------

// parse reads the few marks that a text may have: ## and ### headings, "- " and "1. " lists,
// "> " warnings, | tables |, **strong** words, and a level in front of a line: "EMT: ...".
const MARK = /^(ECA|EMT|AEMT|Paramedic): (.+)$/;
export function parse(text) {
  const out = [];
  let last = null;
  const open = (kind) => { if (last?.kind !== kind) out.push((last = { kind, items: [] })); return last; };
  for (const raw of String(text).split("\n")) {
    const line = raw.trim();
    if (!line) { last = null; continue; }
    let m;
    if ((m = /^(#{2,4}) (.+)$/.exec(line))) { out.push({ kind: "head", deep: Math.min(m[1].length, 3), words: m[2] }); last = null; continue; }
    if (/^\|.*\|$/.test(line)) { const cells = line.slice(1, -1).split("|").map((c) => c.trim()); if (!cells.every((c) => /^:?-+:?$/.test(c))) open("table").items.push(cells); continue; }
    if ((m = /^> ?(.*)$/.exec(line))) { open("warn").items.push({ words: m[1] }); continue; }
    if ((m = /^[-*] (.+)$/.exec(line))) { open("list").items.push(levelled(m[1])); continue; }
    if ((m = /^\d{1,2}[.)] (.+)$/.exec(line))) { open("steps").items.push(levelled(m[1])); continue; }
    open("text").items.push(levelled(line));
  }
  return out;
}
function levelled(words) { const m = MARK.exec(words); return m ? { level: m[1].toLowerCase(), words: m[2] } : { words }; }

// above says whether a step is for a higher level than this one.
const ORDER = LEVELS.map((l) => l[0]);
export const above = (step, mine) => !!step && !!mine && ORDER.indexOf(step) > ORDER.indexOf(mine);

// find looks for every word somewhere in the title or the text.
export function find(docs, words) {
  const w = words.toLowerCase().split(/\s+/).filter(Boolean);
  if (!w.length) return docs;
  const rank = (d) => { const t = `${d.section} ${d.title}`.toLowerCase(); return w.every((x) => t.includes(x)) ? 0 : 1; };
  return docs.filter((d) => { const t = `${d.section} ${d.title} ${(d.version || d.next).text}`.toLowerCase(); return w.every((x) => t.includes(x)); }).sort((a, b) => rank(a) - rank(b));
}

// compare lines two texts up: what stayed, what is gone, what is new.
export function compare(before, after) {
  const a = before.split("\n"), b = after.split("\n"), w = b.length + 1, t = new Uint32Array((a.length + 1) * w);
  for (let i = a.length - 1; i >= 0; i--) for (let k = b.length - 1; k >= 0; k--) t[i * w + k] = a[i] === b[k] ? t[(i + 1) * w + k + 1] + 1 : Math.max(t[(i + 1) * w + k], t[i * w + k + 1]);
  const out = [];
  for (let i = 0, k = 0; i < a.length || k < b.length; ) {
    if (i < a.length && k < b.length && a[i] === b[k]) { out.push(["same", a[i]]); i++; k++; }
    else if (k >= b.length || (i < a.length && t[(i + 1) * w + k] >= t[i * w + k + 1])) out.push(["gone", a[i++]]);
    else out.push(["new", b[k++]]);
  }
  return out;
}

// waiting is what a person still has to read, the soonest first.
export const waiting = (docs) => docs.filter((d) => d.read_by && !d.read_at).sort((a, b) => a.read_by.localeCompare(b.read_by));
export const toRead = (d) => (d.next && d.next.must_read ? d.next : d.version);
