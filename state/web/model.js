// The agency's data as the screens handle it. Nothing here touches the page, so it is
// tested by itself.

export const val = (x) => (typeof x === "string" ? x : x && typeof x === "object" && !Array.isArray(x) ? x.value || "" : "");
export const attr = (x, name) => (x && typeof x === "object" && !Array.isArray(x) ? x["@" + name] || "" : "");

// withAttr gives a value with one of its extras changed. A value with no extras is plain text.
export function withAttr(x, name, v) {
  const o = typeof x === "string" ? { value: x } : { ...(x || {}) };
  if (v) o["@" + name] = v; else delete o["@" + name];
  if (name === "NV" && v) delete o.value;
  return tidy(o);
}
export function withVal(x, v) {
  const o = typeof x === "object" && x ? { ...x } : {};
  if (v) { o.value = v; delete o["@NV"]; } else delete o.value;
  return tidy(o);
}
function tidy(o) {
  const k = Object.keys(o);
  if (!k.length) return "";
  if (k.length === 1 && k[0] === "value") return o.value;
  return o;
}

// A path is a list of names and places in lists: ["dVehicle", "dVehicle.VehicleGroup", 1, "dVehicle.01"].
export const get = (rec, path) => path.reduce((o, k) => (o == null ? undefined : o[k]), rec);
export function put(rec, path, v) {
  let o = rec;
  for (let i = 0; i < path.length - 1; i++) {
    if (o[path[i]] == null || typeof o[path[i]] !== "object") o[path[i]] = typeof path[i + 1] === "number" ? [] : {};
    o = o[path[i]];
  }
  o[path.at(-1)] = v;
}
// words writes a path the way the checks do: dVehicle/dVehicle.VehicleGroup[2]/dVehicle.01
export const words = (path) => path.reduce((s, k) => (typeof k === "number" ? `${s}[${k + 1}]` : s ? `${s}/${k}` : k), "");

// under picks the problems of one field, or of everything inside a group.
export function under(problems, path) {
  const w = words(path);
  return problems.filter((p) => p.path === w || p.path.startsWith(w + "/") || p.path.startsWith(w + "["));
}

// prune leaves out what nobody filled in, so an empty row is not saved.
export function prune(v) {
  if (typeof v === "string") return v.trim();
  if (Array.isArray(v)) return v.map(prune).filter((x) => !empty(x));
  if (v && typeof v === "object") return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, prune(x)]).filter(([, x]) => !empty(x)));
  return v ?? "";
}
function empty(v) {
  if (v === "" || v == null) return true;
  if (Array.isArray(v)) return !v.length;
  if (typeof v === "object") return Object.keys(v).every((k) => k === "@UUID");
  return false;
}

export const listOf = (v) => (v == null || v === "" ? [] : Array.isArray(v) ? v : [v]);

// Words the form does not have to repeat on every line.
const NOISE = [/^EMS Personnel's (State's |State EMS )?/, /^EMS Agency('s)? (?!Number|Name)/, /^Agency Contact /, /^EMS Agency Contact /, /^EMS Location /, /^EMS Station or Location /, /^Facility /, /^Medical Device /, /^Agency (?=Medical Director)/, /^EMS Medical Director /];
const NAMES = {
  "dAgency.01": "State's unique ID for the agency", "dAgency.02": "Agency number", "dAgency.03": "Agency name", "dAgency.04": "State that gave the number", "dAgency.05": "State served", "dAgency.06": "Counties served", "dAgency.07": "Census tracts served", "dAgency.08": "ZIP codes served",
  "dAgency.09": "Main type of service", "dAgency.11": "Highest level of service", "dAgency.14": "Tax status", "dAgency.16": "Service area, square miles", "dAgency.17": "People living in the service area", "dAgency.24": "Uses daylight saving time", "dAgency.25": "NPI", "dAgency.26": "Fire Department ID number", "dAgency.27": "Has a state license",
  "dConfiguration.01": "State", "dConfiguration.06": "Level", "dConfiguration.07": "Procedures this level may do", "dConfiguration.08": "Level", "dConfiguration.09": "Medications this level may give", "dConfiguration.10": "Protocols the agency uses", "dConfiguration.11": "Special services", "dConfiguration.12": "Bills for its service", "dConfiguration.13": "Is there emergency medical dispatch in the area?", "dConfiguration.14": "Emergency medical dispatch vendor", "dConfiguration.15": "Patient monitoring it can do", "dConfiguration.16": "Call signs", "dConfiguration.17": "Dispatch center",
  "dVehicle.01": "Vehicle number", "dVehicle.02": "VIN", "dVehicle.03": "Call sign", "dVehicle.05": "Crew level", "dVehicle.06": "How many, on a 911 ambulance", "dVehicle.07": "How many, on a 911 vehicle that does not transport", "dVehicle.08": "How many, on a non-911 transport", "dVehicle.09": "Cost when bought, dollars", "dVehicle.10": "Model year", "dVehicle.11": "Year", "dVehicle.12": "Hours that year", "dVehicle.13": "Miles or kilometers that year",
  "dPersonnel.22": "State", "dPersonnel.23": "License number", "dPersonnel.24": "License level", "dPersonnel.25": "Certified on", "dPersonnel.26": "First licensed on", "dPersonnel.27": "Runs out on", "dPersonnel.12": "Gender (no longer used)", "dPersonnel.36": "Years of service", "dPersonnel.21": "Employee ID", "dContact.12": "Website", "dFacility.03": "Location code",
};
export function title(def) {
  if (NAMES[def.name]) return NAMES[def.name];
  let t = def.title || def.name;
  for (const n of NOISE) t = t.replace(n, "");
  // Sentence case, but leave NPI, GPS and State Names of things alone.
  return t.split(" ").map((w, i) => (i && /^[A-Z][a-z]+(\/[A-Z][a-z]+)?$/.test(w) && !/^(National|Registry|US|Grid)$/.test(w) ? w.toLowerCase() : w)).join(" ");
}

export const SECTIONS = {
  dAgency: ["The agency", "Who it is, where it works, and its numbers for the year."],
  dContact: ["Contacts", "Who the state calls. The medical director goes here too."],
  dConfiguration: ["What crews may do", "The procedures, medications and protocols the agency uses, by license level."],
  dLocation: ["Stations", "Where the agency works from."],
  dVehicle: ["Vehicles", "Every vehicle that answers calls."],
  dPersonnel: ["People", "Everyone who works on a vehicle, with their licenses."],
  dDevice: ["Devices", "Monitors, defibrillators and other equipment."],
  dFacility: ["Hospitals and other places", "Where the agency takes patients to and from."],
  dCustomResults: ["The state's own questions", "Questions that only this state asks."],
};

// shown says whether a field is on the short form: what every state needs, what this
// state asks for, and whatever is filled in.
export const shown = (def, wants, filled) => filled || def.min > 0 || def.usage === "Recommended" && !def.deprecated && !/DEPRECATED/.test(def.title || "") || wants.has(def.name);

export function filled(v) { return !empty(prune(v)); }

// The one-line name of an entry in a list, such as a person or a vehicle.
export function name(group, v, dict, find) {
  const out = [];
  for (const f of dict.named[group] || []) {
    let x = v?.[f];
    if (x === undefined) for (const k of Object.keys(v || {})) if (v[k] && typeof v[k] === "object" && !Array.isArray(v[k]) && f in v[k]) x = v[k][f];
    const s = say(dict, find(f)?.type, val(x));
    if (s && !out.includes(s)) out.push(s);
  }
  return out.join(" ");
}

export function say(dict, type, code) {
  if (!code) return "";
  const t = dict.types[type];
  if (t?.codes) return t.codes.find((c) => c[0] === code)?.[1] || code;
  if (type === "ANSIStateCode") return dict.states[code] || code;
  if (type === "ANSICountyCode") return dict.counties[code] || code;
  if (type === "snomed") return dict.lists.Procedure.codes.find((c) => c[0] === code)?.[1] || code;
  if (type === "Medication") return dict.lists.Medication.codes.find((c) => c[0] === code)?.[1] || code;
  return code;
}

// strip lays out the days a state still allows: one column a day. The oldest is due today.
export function strip(place, today) {
  const n = place.days_allowed, one = 86400000, end = Date.parse(today + "T00:00:00Z");
  const by = new Map((place.days || []).map((d) => [d.date, d]));
  const cols = [];
  for (let i = n; i >= 0; i--) {
    const date = new Date(end - i * one).toISOString().slice(0, 10);
    cols.push({ date, left: n - i, ...(by.get(date) || { there: 0, going: 0, stuck: 0 }) });
  }
  const late = [...by.values()].filter((d) => d.date < cols[0].date).reduce((s, d) => s + d.going + d.stuck, 0);
  return { cols, top: Math.max(5, ...cols.map((c) => c.there + c.going + c.stuck)), late };
}

export const plural = (n, one, many = one + "s") => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;

// headline is the one sentence that says how things stand.
export function headline(o) {
  const on = o.places.filter((p) => p.active);
  if (!o.places.length) return ["Nothing is being sent yet", "Add where this agency reports, and the rest goes by itself."];
  if (!on.length) return ["Sending is switched off", "Switch a state on under Where to send."];
  const stopped = on.find((p) => p.stopped);
  if (stopped) return [`Sending to ${stopped.name} has stopped`, stopped.stopped];
  if (!o.agency_data.version) return ["Fill in the agency's own data first", "A state has to know the agency before it takes a chart."];
  if (o.agency_data.errors) return [`The agency's data has ${plural(o.agency_data.errors, "error")}`, "It cannot be sent until they are corrected."];
  const late = o.due.filter((d) => d.days_left < 0).length;
  const need = o.attention.length + o.due.filter((d) => d.status === "not_ready").length;
  if (late) return [`${plural(late, "chart")} ${late === 1 ? "is" : "are"} past the deadline`, "They still have to be sent."];
  if (need) return [`${plural(need, "file")} ${need === 1 ? "needs" : "need"} a person`, "Everything else goes by itself."];
  if (o.charting.error) return ["Charting cannot be read right now", o.charting.error];
  const trouble = on.find((p) => p.trouble);
  if (trouble) return [`${trouble.name} is not answering`, "It is tried again by itself. Nothing is lost."];
  const going = on.reduce((s, p) => s + (p.counts.waiting || 0) + (p.counts.sending || 0) + (p.counts.pending || 0), 0);
  if (going) return [`${plural(going, "chart")} on the way`, "Nothing needs you."];
  if (!o.charting.connected) return ["The agency's data is with the state", "Charting is not connected, so no charts are sent."];
  return ["The state has everything", "Nothing needs you."];
}
