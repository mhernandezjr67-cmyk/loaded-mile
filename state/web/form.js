// Draws the agency's data as a form, straight from the NEMSIS dictionary, so that no
// field can be forgotten.
import { esc } from "./ui.js";
import { attr, filled, get, listOf, name, say, shown, title, under, val, words } from "./model.js";

const P = (path) => esc(JSON.stringify(path));
const id = (path) => "f-" + words(path).replace(/[^A-Za-z0-9]/g, "-");
const opt = (v, label, on) => `<option value="${esc(v)}"${on ? " selected" : ""}>${esc(label)}</option>`;

// c is what the form needs: dict, problems, wants (fields the state asks for), all (show
// every field), open (paths of opened groups), find (a field by name), rec.
export function fields(c, def, path) {
  return def.kids.map((k) => (k.kids ? group(c, k, [...path, k.name]) : field(c, k, [...path, k.name]))).join("");
}

function problemsHTML(list) {
  return list.map((p) => `<p class="${p.level === "error" ? "bad" : "note"}">${esc(p.message)}</p>`).join("");
}

export function any(c, def, v) { // is there anything to show in a group on the short form?
  return def.kids.some((k) => (k.kids ? any(c, k, listOf(v?.[k.name])[0]) : shown(k, c.wants, filled(v?.[k.name]))));
}

function group(c, def, path) {
  const v = get(c.rec, path), label = c.dict.groups[def.name] || def.name;
  if (!c.all && !any(c, def, listOf(v)[0]) && !filled(v)) return "";
  if (def.max === 1) return `<fieldset class="part"><legend>${esc(cap(label))}</legend>${fields(c, def, path)}</fieldset>`;
  const rows = listOf(v);
  const own = c.problems.filter((p) => p.path === words(path));
  const only = def.min > 0 && rows.length <= 1;
  if (only) return `<section class="part one"><h3>${esc(cap(label))}</h3>${problemsHTML(own)}${fields(c, def, [...path, 0])}${addButton(def, path, label, "another ")}</section>`;
  return `<section class="part">${path.length === 2 && c.dict.sections.find((s) => s.name === path[0]).kids.length === 1 ? "" : `<h3>${esc(cap(many(label)))} <span class="count">${rows.length || ""}</span></h3>`}${problemsHTML(own)}
    ${rows.map((x, i) => {
      const at = [...path, i], bad = under(c.problems, at), errs = bad.filter((p) => p.level === "error").length;
      const open = c.open.has(words(at));
      return `<details class="entry" data-k="${esc(x?.["@UUID"] || words(at))}" data-open="${esc(words(at))}"${open ? " open" : ""}><summary><span>${esc(name(def.name, x, c.dict, c.find) || "New " + label.replace(/^.* for a level$/, "level"))}</span>${errs ? `<b class="tag bad">${errs === 1 ? "1 error" : errs + " errors"}</b>` : bad.length ? `<b class="tag note">look</b>` : ""}</summary>
        ${open ? `<div class="inside">${fields(c, def, at)}<p class="end"><button class="plain" data-do="drop" data-p="${P(at)}">Remove this ${esc(label.replace(/^.* for a level$/, "level"))}</button></p></div>` : ""}</details>`;
    }).join("")}
    ${addButton(def, path, label, "a ")}</section>`;
}
const cap = (s) => s[0].toUpperCase() + s.slice(1);
const many = (s) => ({ "yearly numbers": s, "yearly use": s, "usual crew": s, person: "people", facility: "facilities", "kind of facility": "kinds of facility", "area served": "areas served", "procedures for a level": "procedures by level", "medications for a level": "medications by level", "question of the state's own": "questions of the state's own", "answer to a question of the state's own": "answers" })[s] || s + "s";
const addButton = (def, path, label, a) => / for a level$/.test(label) ? `<button class="plain add" data-do="add" data-p="${P(path)}">Add a level</button>` : `<button class="plain add" data-do="add" data-p="${P(path)}">Add ${a === "a " && /^[aeio]/.test(label) ? "an " : / numbers$| use$/.test(label) && a === "a " ? "" : a}${esc(label)}</button>`;

function field(c, def, path) {
  const v = get(c.rec, path), has = filled(v);
  if (!c.all && !shown(def, c.wants, has)) return "";
  const bad = under(c.problems, path);
  const nv = def.attributes?.find((a) => a.name === "NV");
  const none = listOf(v).map((x) => attr(x, "NV")).find(Boolean) || "";
  const blank = !listOf(v).some((x) => val(x));
  const codes = nv ? nv.codes || c.dict.types[nv.type].codes : [];
  const why = nv && blank && (def.min > 0 || none || c.all) ? `<select class="why" data-do="nv" data-p="${P(path)}" aria-label="Why there is no answer: ${esc(title(def))}">${opt("", def.min > 0 ? "No answer? Say why" : "No reason given", !none)}${codes.map((x) => opt(x[0], x[1], x[0] === none)).join("")}</select>` : "";
  const t = c.dict.types[def.type] || {};
  const wide = def.max !== 1 && (t.codes || ["snomed", "Medication"].includes(def.type));
  return `<div class="field${wide ? " wide" : ""}${bad.some((p) => p.level === "error") ? " wrong" : ""}" id="${id(path)}">
    <div class="ask"><label for="${id(path)}-in">${esc(title(def))}</label>${def.min > 0 && !none ? `<span class="must">needed</span>` : c.wants.has(def.name) && !has ? `<span class="must">asked for</span>` : ""}
      <details class="help"><summary aria-label="About ${esc(title(def))}">?</summary><p>${esc(def.means || "")}</p>${def.note ? `<p>${esc(def.note.slice(0, 500))}</p>` : ""}<p class="mute">NEMSIS ${esc(def.name)}, ${esc(def.title || "")}</p></details></div>
    <div class="reply">${def.max === 1 ? one(c, def, path, v) : several(c, def, path, v)}${why}${problemsHTML(bad)}</div></div>`;
}

function choices(c, def, path) {
  const t = c.dict.types[def.type];
  if (t?.codes) return t.codes.map((x) => [x[0], x[1], ""]);
  if (def.type === "snomed") return c.dict.lists.Procedure.codes.map((x) => [x[0], x[1], x[2]]);
  if (def.type === "Medication") return c.dict.lists.Medication.codes.map((x) => [x[0], x[1], ""]);
  return null;
}

function several(c, def, path, v) {
  const list = listOf(v), codes = choices(c, def, path);
  if (codes) {
    const on = new Set(list.map(val)), extra = list.map(val).filter((x) => x && !codes.some((k) => k[0] === x));
    const groups = new Map();
    for (const x of codes) groups.set(x[2], [...(groups.get(x[2]) || []), x]);
    const q = (c.sift[words(path)] || "").toLowerCase(), away = (t) => (q && !t.toLowerCase().includes(q) ? " hidden" : "");
    const box = (x) => `<label class="check"${away(x[1])}><input type="checkbox" data-do="tick" data-p="${P(path)}" value="${esc(x[0])}"${on.has(x[0]) ? " checked" : ""}><span>${esc(x[1])}</span></label>`;
    const big = codes.length > 14, open = !big || c.open.has(words(path));
    const body = `${big ? `<p class="tools"><input type="search" data-do="sift" data-w="${esc(words(path))}" value="${esc(c.sift[words(path)] || "")}" placeholder="Find" aria-label="Find in ${esc(title(def))}"><button class="plain" data-do="every" data-p="${P(path)}">Tick all</button><button class="plain" data-do="none" data-p="${P(path)}">Untick all</button></p>` : ""}
      <div class="checks">${[...groups].map(([g, xs]) => (g ? `<div class="kind"${xs.every((x) => away(x[1])) ? " hidden" : ""}><h4>${esc(g)}</h4>${xs.map(box).join("")}</div>` : xs.map(box).join(""))).join("")}${extra.map((x) => box([x, "Code " + x])).join("")}</div>
      ${["snomed", "Medication"].includes(def.type) ? `<p class="tools"><input data-do="code" data-p="${P(path)}" inputmode="numeric" placeholder="${def.type === "snomed" ? "SNOMED code" : "RxNorm code"} not in the list" aria-label="Add a code to ${esc(title(def))}"></p>` : ""}`;
    if (!big) return body;
    const picked = codes.filter((x) => on.has(x[0]));
    return `<details class="pick" data-open="${esc(words(path))}"${open ? " open" : ""}><summary>${on.size ? `${on.size} chosen${picked.length ? ": " + esc(picked.slice(0, 3).map((x) => x[1]).join(", ")) + (picked.length > 3 ? "…" : "") : ""}` : "None chosen"}</summary>${open ? body : ""}</details>`;
  }
  if (def.type === "ANSICountyCode") {
    const state = get(c.rec, path.slice(0, -1))?.["dAgency.05"] || "";
    return `<ul class="chips">${list.map((x, i) => (val(x) ? `<li>${esc(say(c.dict, def.type, val(x)))}<button data-do="drop" data-p="${P([...path, i])}" aria-label="Remove ${esc(say(c.dict, def.type, val(x)))}">×</button></li>` : "")).join("")}</ul>
      <input id="${id(path)}-in" list="counties-${esc(state)}" data-do="county" data-p="${P(path)}" placeholder="${state ? "Type a county" : "Choose the state first"}"${state ? "" : " disabled"}>`;
  }
  const short = ["ZIP", "CensusTracts", "NationalProviderIdentifier", "AgencyCallSign", "FireDepartmentIDNumber", "EMDVendorType", "DispatchCenterCADNameorID"].includes(def.type);
  if (short && !def.attributes?.some((a) => /Type$/.test(a.name))) {
    return `<ul class="chips">${list.map((x, i) => (val(x) ? `<li>${esc(val(x))}<button data-do="drop" data-p="${P([...path, i])}" aria-label="Remove ${esc(val(x))}">×</button></li>` : "")).join("")}</ul>
      <input id="${id(path)}-in" data-do="more" data-p="${P(path)}" placeholder="Type one and press Enter"${/ZIP|Census|National/.test(def.type) ? ' inputmode="numeric"' : ""}>`;
  }
  const rows = list.length ? list : [""];
  return rows.map((x, i) => `<div class="row">${one(c, def, [...path, i], x, i === 0 ? id(path) + "-in" : "")}${list.length > 1 ? `<button class="plain" data-do="drop" data-p="${P([...path, i])}">Remove</button>` : ""}</div>`).join("") + `<button class="plain add" data-do="add" data-p="${P(path)}">Add another</button>`;
}

function one(c, def, path, v, own) {
  const x = val(v), t = c.dict.types[def.type] || {}, at = `id="${own ?? id(path) + "-in"}" data-p="${P(path)}"`;
  let box;
  if (t.codes) {
    box = `<select ${at} data-do="set">${opt("", "Choose", !x)}${t.codes.map((k) => opt(k[0], k[1], k[0] === x)).join("")}${x && !t.codes.some((k) => k[0] === x) ? opt(x, x, true) : ""}</select>`;
  } else if (def.type === "ANSIStateCode") {
    box = `<select ${at} data-do="set" class="small">${opt("", "Choose", !x)}${Object.entries(c.dict.states).sort((a, b) => a[1].localeCompare(b[1])).map((k) => opt(k[0], k[1], k[0] === x)).join("")}</select>`;
  } else if (def.type === "ANSICountyCode") {
    box = `<input ${at} data-do="acounty" list="counties-all" value="${esc(x ? say(c.dict, def.type, x) + (c.dict.states[x.slice(0, 2)] ? ", " + c.dict.states[x.slice(0, 2)] : "") : "")}" placeholder="Type a county">`;
  } else if (def.type === "CityGnisCode") {
    const n = c.cities.get(x);
    box = `<input ${at} data-do="city" list="cities" value="${esc(n || (x ? "City number " + x : ""))}" placeholder="Type a city" autocomplete="off">`;
  } else if (t.base === "xs:date") {
    box = `<input ${at} data-do="set" type="date" value="${esc(x.slice(0, 10))}" min="1900-01-01" max="2050-01-01">`;
  } else {
    const digits = /integer|decimal/i.test(t.base || "") || ["ZIP", "NationalProviderIdentifier"].includes(def.type);
    const hint = { PhoneNumber: "817-555-0142", GPSLocation: "29.560000,-95.090000", EmailAddress: "name@example.com", Year: "2026", ANSICountryCode: "US" }[def.type] || "";
    const small = digits || ["PhoneNumber", "ANSICountryCode", "Year"].includes(def.type);
    box = `<input ${at} data-do="type" value="${esc(x)}"${digits ? ' inputmode="decimal"' : ""}${small ? ' class="small"' : ""}${t.maxLength ? ` maxlength="${t.maxLength}"` : ""} placeholder="${hint}" autocomplete="off">`;
  }
  for (const a of def.attributes || []) {
    if (["PhoneNumberType", "EmailAddressType", "DistanceUnit"].includes(a.name)) {
      const y = attr(v, a.name);
      box += `<select data-do="attr" data-a="${a.name}" data-p="${P(path)}" aria-label="${a.name === "DistanceUnit" ? "Unit" : "Kind"} for ${esc(title(def))}">${opt("", "Kind", !y)}${c.dict.types[a.type].codes.map((k) => opt(k[0], k[1], k[0] === y)).join("")}</select>`;
    }
    if (a.name === "StreetAddress2") box += `<input data-do="attr" data-a="StreetAddress2" data-p="${P(path)}" value="${esc(attr(v, a.name))}" placeholder="Suite or second line" aria-label="Second line of the address">`;
  }
  return box;
}

// A state's own questions, from its setup file.
export function questions(c, setup) {
  const got = (get(c.rec, ["dCustomResults", "dCustomResults.ResultsGroup"]) || []);
  return setup.questions.map((q) => {
    const qid = q["@CustomElementID"], t = val(q["dCustomConfiguration.01"]), base = attr(q["dCustomConfiguration.01"], "nemsisElement");
    const a = got.find((x) => x["dCustomResults.02"] === qid);
    const now = listOf(a?.["dCustomResults.01"]).map(val), opts = listOf(q["dCustomConfiguration.06"]);
    const many = q["dCustomConfiguration.04"] === "9923003", need = ["9903001", "9903003"].includes(q["dCustomConfiguration.05"]);
    const inp = opts.length
      ? many
        ? `<div class="checks">${opts.map((o) => `<label class="check"><input type="checkbox" data-do="answer" data-q="${esc(qid)}" data-many="1" value="${esc(val(o))}"${now.includes(val(o)) ? " checked" : ""}><span>${esc(attr(o, "customValueDescription") || val(o))}</span></label>`).join("")}</div>`
        : `<select id="q-${esc(qid)}" data-do="answer" data-q="${esc(qid)}">${opt("", "Choose", !now[0])}${opts.map((o) => opt(val(o), attr(o, "customValueDescription") || val(o), now[0] === val(o))).join("")}</select>`
      : `<input id="q-${esc(qid)}" data-do="answer" data-q="${esc(qid)}" value="${esc(now[0] || "")}">`;
    const bad = c.problems.filter((p) => p.path === "dCustomResults/" + qid);
    return `<div class="field"><div class="ask"><label for="q-${esc(qid)}">${esc(t)}</label>${need ? `<span class="must">needed</span>` : ""}<details class="help"><summary aria-label="About ${esc(t)}">?</summary><p>${esc(val(q["dCustomConfiguration.02"]))}</p><p class="mute">${esc(qid)}${base && base !== qid ? `, about ${esc(base)}` : ""}</p></details></div><div class="reply">${inp}${problemsHTML(bad)}</div></div>`;
  }).join("");
}
