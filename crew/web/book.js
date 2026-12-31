// How a page of the protocols is read and found. The protocols part draws its pages by the
// same rules (protocols/web/model.js), so a page looks alike on both.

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
const ORDER = ["driver", "eca", "emt", "aemt", "paramedic"];
export const above = (step, mine) => !!step && ORDER.includes(mine) && ORDER.indexOf(step) > ORDER.indexOf(mine);
// levelOf reads the certificate that dispatch has.
export const levelOf = (cert) => { const c = String(cert || "").toLowerCase(); return c === "ccp" ? "paramedic" : c; };

// find looks for every word somewhere in the title or the text.
export function find(docs, words) {
  const w = words.toLowerCase().split(/\s+/).filter(Boolean);
  if (!w.length) return docs;
  const rank = (d) => { const t = `${d.section} ${d.title}`.toLowerCase(); return w.every((x) => t.includes(x)) ? 0 : 1; };
  return docs.filter((d) => { const t = `${d.section} ${d.title} ${d.shown.text}`.toLowerCase(); return w.every((x) => t.includes(x)); }).sort((a, b) => rank(a) - rank(b));
}

