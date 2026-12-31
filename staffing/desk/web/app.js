const $ = id => document.getElementById(id);
const h = (tag, props = {}, ...kids) => {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) { if (v == null || v === false) continue; if (k.startsWith('on')) e.addEventListener(k.slice(2), v); else if (k === 'class') e.className = v; else e.setAttribute(k, v === true ? '' : v); }
  e.append(...kids.flat(5).filter(x => x != null && x !== false && x !== '')); return e;
};
const count = (n, one, many) => `${n.toLocaleString('en-US')} ${n === 1 ? one : many || one + 's'}`;
const share = n => `${(n / 100).toLocaleString('en-US', { maximumFractionDigits: 1 })}%`;
const money = c => (c / 100).toLocaleString('en-US', { style: 'currency', currency: 'USD', maximumFractionDigits: 0 });
const day = s => new Date(s + 'T12:00:00').toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
const clock = n => `${(n + 11) % 12 + 1} ${n % 24 < 12 ? 'am' : 'pm'}`;
const long = s => s < 60 ? `${s} seconds` : count(Math.round(s / 60), 'minute');
const names = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
const hours = n => `${Math.round(n).toLocaleString('en-US')} crew hours`;
let all = [], asked = 0, rules = {}, plan, view = 'plan', part = 0;
const at = () => { const [agency_id, fleet_id] = $('fleet').value.split('|'); return { agency_id, fleet_id }; };
const fleet = () => all.find(a => a.agency_id === at().agency_id).fleets.find(f => f.fleet_id === at().fleet_id);
const link = more => new URLSearchParams({ ...at(), ...rules, ...more });
function say(s, bad) { $('state').className = bad ? 'bad' : ''; $('state').textContent = s; }
const wage = n => fleet().crew_hour_cents > 0 && money(n);

function card(title, x, note, ours) {
  return h('section', { class: 'card' + (ours ? ' ours' : '') }, h('h3', {}, title), x.emergencies ? [h('p', { class: 'share' }, share(x.waited_hundredths_percent)), h('p', {}, `of the emergencies had no ambulance free at once: ${x.waited.toLocaleString('en-US')} of ${x.emergencies.toLocaleString('en-US')}.`), x.waited > 0 && h('p', {}, `They waited ${long(x.average_wait_seconds)} for one, the longest ${long(x.longest_wait_seconds)}.`)] : h('p', {}, 'There were no emergencies.'),
    x.booked_rides > 0 && h('p', {}, `${x.rides_over_15_minutes_late.toLocaleString('en-US')} of ${count(x.booked_rides, 'booked ride')} more than 15 minutes late.`), x.never_reached > 0 && h('p', { class: 'err' }, `${count(x.never_reached, 'trip')} got no ambulance at all.`),
    h('p', {}, h('b', {}, hours(x.crew_hours_a_week)), ` a week, ${x.busy_percent}% of them with a patient or on the way. ${hours(x.overtime_hours_a_week)} after the end of a shift.`), wage(x.cost_a_week_cents) && h('p', {}, `${wage(x.cost_a_week_cents)} a week.`), note && h('p', { class: 'meta' }, note));
}

function table(name, head, rows, cls) {
  return h('div', { class: 'scroll', tabindex: 0, role: 'region', 'aria-label': name }, h('table', { class: cls }, h('thead', {}, h('tr', {}, head.map((x, i) => h('th', { scope: 'col', class: i > 0 && 'n' }, x)))), h('tbody', {}, rows)));
}

function map(p) {
  const cell = (d, k) => {
    const x = p.hours[d * 24 + k], n = Math.round(x.now - x.need), c = n < 0 ? 's' + Math.min(3, -n) : n > 0 ? 'm' + Math.min(3, n) : '';
    return h('td', { class: c, title: `${names[d]} ${clock(k)}: ${x.now} on duty now, ${x.need} needed, ${x.plan} in this plan. ${x.busy} busy on average.` }, n > 0 ? '+' + n : n < 0 ? '−' + -n : '0');
  };
  return [h('div', { class: 'scroll', tabindex: 0, role: 'region', 'aria-label': 'Ambulances on duty now against what each hour needs' }, h('table', { class: 'map' }, h('thead', {}, h('tr', {}, h('th', { scope: 'col' }, 'Hour'), [...Array(24).keys()].map(k => h('th', { scope: 'col' }, clock(k).replace(' ', ''))))),
    h('tbody', {}, names.map((n, d) => h('tr', {}, h('th', { scope: 'row' }, n), [...Array(24).keys()].map(k => cell(d, k))))))),
  h('p', { class: 'key' }, h('span', {}, h('i', { class: 's2' }), '−2 means two too few'), h('span', {}, h('i', { class: 'ok' }), '0 is right'), h('span', {}, h('i', { class: 'm2' }), '+2 means two more than needed'))];
}

function form(p) {
  const r = p.rules, err = h('p', { class: 'err', role: 'alert' });
  const number = (name, label, hint, min, max) => h('label', {}, label, h('span', { class: 'hint' }, hint), h('input', { type: 'number', name, value: r[name], min, max, required: true }));
  const many = (name, title, list, text) => h('fieldset', {}, h('legend', {}, title), h('div', { class: 'pick' }, list.map(n => h('label', {}, h('input', { type: 'checkbox', name, value: n, checked: r[name].includes(n) }), text(n)))));
  const f = h('form', { class: 'rules', onsubmit: e => {
    e.preventDefault(); const d = new FormData(f), next = {};
    for (const k of ['wait_percent', 'at_least', 'different_shifts', 'ready_minutes']) next[k] = d.get(k);
    for (const k of ['shift_hours', 'shift_starts']) { next[k] = d.getAll(k).join(','); if (!next[k]) { err.textContent = k === 'shift_hours' ? 'Choose at least one length.' : 'Choose at least one start.'; return; } }
    err.textContent = ''; const was = rules; rules = next; load().then(ok => { if (!ok) { rules = was; err.textContent = $('state').textContent; } });
  } }, number('wait_percent', 'May find no free ambulance', 'So many of 100 emergencies, and as many booked rides over 15 minutes late.', 1, 50), number('at_least', 'Always on duty', 'Ambulances, at every hour.', 0, 50), number('different_shifts', 'Different shifts', 'A start and a length are one kind.', 1, 30), number('ready_minutes', 'Minutes to get ready', 'Paid time of a shift for checks and handing over.', 0, 120),
  many('shift_hours', 'Hours a shift may last', [...new Set([8, 10, 12, 16, 24, ...r.shift_hours])].sort((a, b) => a - b), n => String(n)), many('shift_starts', 'Shifts may start at', [...Array(24).keys()], clock), err,
  h('div', { class: 'end' }, h('button', { class: 'go' }, 'Work it out again'), Object.keys(rules).length > 0 && h('button', { type: 'button', onclick: () => { rules = {}; load(); } }, 'Back to our usual rules')));
  return f;
}

function body(p) {
  const b = p.plan, now = p.now, had = now.crew_hours_a_week > 0, c = [...p.others, b].sort((x, y) => x.wait_percent - y.wait_percent), missed = b.learned_wait_hundredths_percent > b.wait_percent * 100;
  const more = Math.round(b.crew_hours_a_week - now.crew_hours_a_week);
  return [h('p', { class: 'lead' }, `${hours(b.crew_hours_a_week)} a week. In the last ${p.weeks} weeks ${share(b.learned_wait_hundredths_percent)} of the emergencies would have found no ambulance free${missed ? `. That is more than the ${b.wait_percent}% you allow, and these shifts can do no better` : ''}. `, had && (Math.abs(more) < 1 ? 'That is as many hours as now.' : `That is ${hours(Math.abs(more))} ${more > 0 ? 'more' : 'fewer'} than now.`)),
    p.made_up && h('p', { class: 'meta' }, 'This is made-up work, to try the page out. No dispatch is connected.'),
    h('h2', {}, `Tried on ${p.tried_weeks} weeks it had not seen`), h('p', { class: 'none' }, `${day(p.tried_from)} to ${day(p.to)}. The same trips, given to other crews. The plans tried here were made from the weeks before.`),
    h('div', { class: 'cards' }, had && card('The shifts you had', now), had && p.same_hours && card('The same hours, at better times', p.same_hours.tried, 'The best plan with no more crew hours than you had.'), card('This plan', b.tried, `Made from all ${p.weeks} weeks, it now has ${hours(b.crew_hours_a_week)}.`, true)),
    h('div', { class: 'bar' }, h('h2', {}, 'The shifts of this plan'), h('a', { class: 'button', href: '/v1/plan.csv?' + link() }, 'Download for a spreadsheet')), h('p', { class: 'none' }, 'Ambulances that start on each day.'),
    table('The shifts of this plan', ['Shift', ...names.map(n => n.slice(0, 3))], b.shifts.map(r => h('tr', {}, h('td', {}, `${clock(+r.start.slice(0, 2))} to ${clock(+r.end.slice(0, 2))}, ${r.hours} hours`), r.each_day.map(n => h('td', { class: n ? 'n' : 'n zero' }, String(n))))), 'week'),
    b.paid_hours_a_week > b.fewest_paid_hours_possible && h('p', { class: 'meta' }, `${count(b.shifts_a_week, 'shift')} a week. With more different shifts it could save up to ${Math.round(b.paid_hours_a_week - b.fewest_paid_hours_possible)} paid hours with the same ambulances at every hour.`),
    had && [h('h2', {}, 'Where the shifts you had were short'), h('p', { class: 'none' }, 'Ambulances on duty, less what the hour needs.'), map(p)],
    h('h2', {}, 'What another promise costs'), table('What another promise costs', ['May wait', 'Crew hours a week', ...(fleet().crew_hour_cents ? ['Cost a week'] : []), 'Waited when tried', 'Rides late when tried'], c.map(x => h('tr', { class: x === b && 'this' }, h('td', {}, `${x.wait_percent}%`), h('td', { class: 'n' }, x.crew_hours_a_week.toLocaleString('en-US')), wage(x.cost_a_week_cents) && h('td', { class: 'n' }, wage(x.cost_a_week_cents)), h('td', { class: 'n' }, x.tried.emergencies ? share(x.tried.waited_hundredths_percent) : 'None'), h('td', { class: 'n' }, x.tried.booked_rides ? share(x.tried.rides_over_15_minutes_late / x.tried.booked_rides * 10000) : 'None')))),
    h('h2', {}, 'Change the rules'), form(p),
    h('h2', {}, 'What it rests on'), h('p', {}, `${count(p.trips, 'finished trip')} from ${day(p.from)} to ${day(p.to)}. ${p.trips_without_times ? `${count(p.trips_without_times, 'trip')} could not be counted, because a time is missing. ` : ''}The last ${p.tried_weeks} weeks had ${p.trips_change_percent === 0 ? 'as many trips a week as' : `${Math.abs(p.trips_change_percent)}% ${p.trips_change_percent > 0 ? 'more' : 'fewer'} trips a week than`} the weeks before.`),
    h('p', {}, 'It does not know: longer or shorter ways when an ambulance starts from another place, vehicles that break down, who can work when, meal breaks, and holidays or storms to come. This plan changes nothing in dispatch. A person enters the shifts there.'),
    h('p', {}, h('button', { type: 'button', onclick: () => load({ again: 'yes' }) }, 'Read dispatch again'))];
}

const svg = (tag, props, ...kids) => { const e = document.createElementNS('http://www.w3.org/2000/svg', tag); for (const [k, v] of Object.entries(props)) e.setAttribute(k, v); e.append(...kids); return e; };
const minutes = n => n < 0 ? 'more than one in ten got none' : `${n.toLocaleString('en-US')} minutes`;
const span = x => x.from === x.to ? 'All day' : `${clock(x.from)} to ${clock(x.to)}`;

// The town as dots: how many emergencies came from each square, and the places with their number on the list.
function town(p, x) {
  const spots = x.places, seen = p.map.concat(spots), k = Math.cos(seen[0].lat * Math.PI / 180), X = seen.map(q => q.lon * k), Y = seen.map(q => q.lat);
  const l = Math.min(...X), t = Math.max(...Y), wide = Math.max(Math.max(...X) - l, .02), high = Math.max(t - Math.min(...Y), .02), s = 520 / Math.max(wide, high), top = Math.max(...p.map.map(c => c.emergencies), 1);
  const at = q => [30 + (q.lon * k - l) * s + (520 - wide * s) / 2, 30 + (t - q.lat) * s], out = svg('svg', { viewBox: `0 0 580 ${Math.round(high * s + 60)}`, class: 'town', role: 'img', 'aria-label': 'Map of the emergencies and the places to wait. The list beside it has the same places.' });
  for (const c of p.map) { const [cx, cy] = at(c); out.append(svg('circle', { cx, cy, r: 3 + 13 * Math.sqrt(c.emergencies / top), class: c.in_reach ? 'in' : 'out' }, svg('title', {}, `${count(c.emergencies, 'emergency', 'emergencies')}, ${c.in_reach ? 'in reach of a place' : 'out of reach'}`))); }
  const same = {};
  spots.forEach((q, i) => { (same[q.place_id] ||= []).push(i + 1); });
  for (const q of spots) if (same[q.place_id]) { const [cx, cy] = at(q), words = same[q.place_id].join('+'), w = 16 + 9 * words.length; delete same[q.place_id]; out.append(svg('rect', { x: cx - w / 2, y: cy - 12, width: w, height: 24, rx: 5, class: 'spot' }, svg('title', {}, q.name)), svg('text', { x: cx, y: cy + 5 }, words)); }
  return out;
}

function stood(title, x, note, ours) {
  return h('section', { class: 'card' + (ours ? ' ours' : '') }, h('h3', {}, title), h('p', { class: 'share' }, share(x.reached_hundredths_percent)), h('p', {}, `of the emergencies reached in time: ${x.reached.toLocaleString('en-US')} of ${x.emergencies.toLocaleString('en-US')}.`), h('p', {}, `Half within ${minutes(x.half_within_minutes)}, nine in ten within ${minutes(x.nine_in_ten_within_minutes)}.`),
    x.miles_to_wait_a_day > 0 && h('p', {}, `${Math.round(x.miles_to_wait_a_day).toLocaleString('en-US')} miles a day to get to where they wait.${x.moves_a_day ? ` ${Math.round(x.moves_a_day)} times a day a waiting crew moves.` : ''}`), note && h('p', { class: 'meta' }, note));
}

function places(p) {
  const r = p.rules, x = p.parts[part] || p.parts[part = 0], err = h('p', { class: 'err', role: 'alert' });
  const number = (name, label, hint, min, max, step) => h('label', {}, label, h('span', { class: 'hint' }, hint), h('input', { type: 'number', name, value: r[name], min, max, step, required: true }));
  const f = h('form', { class: 'rules', onsubmit: e => {
    e.preventDefault(); const d = new FormData(f), was = rules, next = {}; for (const k of ['minutes', 'turnout_seconds', 'lights_percent']) next[k] = d.get(k);
    next.parts_of_the_day_begin = d.getAll('parts_of_the_day_begin').join(','); if (!next.parts_of_the_day_begin) { err.textContent = 'Choose at least one hour.'; return; }
    err.textContent = ''; rules = next; load().then(ok => { if (!ok) { rules = was; err.textContent = $('state').textContent; } });
  } }, number('minutes', 'Minutes to be there', 'From the call. 8 minutes 59 seconds is 8.98.', 3, 60, .01), number('turnout_seconds', 'Seconds until they roll', 'From the call until the crew drives.', 0, 600, 1), number('lights_percent', 'With lights', 'So many percent of the usual driving time.', 30, 100, 1),
  h('fieldset', {}, h('legend', {}, 'A new list begins at'), h('div', { class: 'pick' }, [...Array(24).keys()].map(n => h('label', {}, h('input', { type: 'checkbox', name: 'parts_of_the_day_begin', value: n, checked: r.parts_of_the_day_begin.includes(n) }), clock(n))))), err,
  h('div', { class: 'end' }, h('button', { class: 'go' }, 'Work it out again'), Object.keys(rules).length > 0 && h('button', { type: 'button', onclick: () => { rules = {}; load(); } }, 'Back to our usual rules')));
  const gain = p.stay.reached_hundredths_percent - p.now.reached_hundredths_percent;
  return [h('p', { class: 'lead' }, gain > 0 ? `If free ambulances waited at these places instead of their bases, ${share(p.stay.reached_hundredths_percent)} of the emergencies would be reached in ${r.minutes} minutes instead of ${share(p.now.reached_hundredths_percent)}.` : 'Waiting at the bases is as good as any of these places.'),
    p.made_up && h('p', { class: 'meta' }, 'This is a made-up town, to try the page out. No dispatch is connected.'),
    h('h2', {}, 'The list'), h('p', { class: 'none' }, 'With one ambulance free it waits at the first place. With three free they wait at the first three.'),
    p.parts.length > 1 && h('div', { class: 'parts', role: 'group', 'aria-label': 'Part of the day' }, p.parts.map((q, i) => h('button', { type: 'button', 'aria-pressed': String(i === part), onclick: () => { part = i; draw(); document.querySelectorAll('.parts button')[i].focus(); } }, span(q)))),
    h('div', { class: 'split' }, !x.places.length ? h('p', {}, 'No emergencies came in this part of the day.') : h('ol', { class: 'places' }, x.places.map((q, i) => h('li', {}, h('b', {}, q.name), h('span', { class: 'meta' }, `${i ? `With ${i + 1} free` : 'With one free'}, ${share(q.reached_hundredths_percent)} of the emergencies are in reach. ${share(q.free_hundredths_percent)} of the time so many are free.`)))), h('div', {}, town(p, x),
      h('p', { class: 'key' }, h('span', {}, h('i', { class: 'spot' }), 'Place on the list'), h('span', {}, h('i', { class: 'in' }), 'Emergencies in reach of a place on any list, more in larger dots'), h('span', {}, h('i', { class: 'out' }), 'Out of reach of all')), h('p', { class: 'meta' }, 'Squares with fewer than three emergencies are left out, so that nobody\'s home shows.'))),
    h('h2', {}, `Tried on ${p.tried_weeks} weeks it had not seen`), h('p', { class: 'none' }, `${day(p.tried_from)} to ${day(p.to)}. The same emergencies and the same shifts. The list tried here was made from the weeks before.`),
    h('div', { class: 'cards' }, stood('Each at its own base', p.now), stood('To the first empty place', p.stay, 'A crew that comes free goes to the first empty place on the list and stays there.', true), stood('And the others move up', p.move_up, 'When an ambulance leaves its place, one from further down the list takes it. More crews reach in time, and they drive more.')),
    p.real && h('p', {}, `As a check: dispatch wrote down that ${share(p.real.reached_hundredths_percent)} of them were really reached in time, half within ${minutes(p.real.half_within_minutes)}. The nearer this is to the first box, the more the other two can be trusted.`),
    h('h2', {}, 'Change the rules'), f,
    h('h2', {}, 'What it rests on'), h('p', {}, `${p.speed.rides ? `How fast one drives was learned from ${count(p.speed.rides, 'ride')} with a patient` : 'There were too few rides to learn from, so town driving is assumed'}: ${p.speed.minutes_to_get_going.toFixed(1)} minutes to get going and ${p.speed.minutes_a_mile.toFixed(1)} for each mile as the crow flies. It looked at ${count(p.places_looked_at.length, 'place')}: bases and hospitals from dispatch, and those in the setup.${p.emergencies_without_a_place ? ` ${count(p.emergencies_without_a_place, 'emergency', 'emergencies')} could not be counted, because a place or a time is missing.` : ''}`),
    h('p', {}, 'It does not know: rivers, highways and rush hours, whether a place has a toilet and shade and lets you wait, and how tired crews get from moving. Ask the owner of a place first.'),
    h('p', {}, h('button', { type: 'button', onclick: () => load({ again: 'yes' }) }, 'Read dispatch again'))];
}
const draw = () => $('main').replaceChildren(h('div', {}, view === 'plan' ? body(plan) : places(plan)));

async function load(more) {
  const me = ++asked; $('main').className = 'old'; say('Working it out.');
  try {
    const r = await fetch(`/v1/${view}?` + link(more)), out = await r.json(); if (me !== asked) return true;
    if (!r.ok) throw new Error(out.message);
    plan = out; draw(); $('main').className = ''; say(''); return true;
  } catch (e) { if (me === asked) { say(e.message, true); if (plan) $('main').className = ''; } return false; }
}

for (const v of ['plan', 'posts']) $('see-' + v).onclick = () => { if (v === view) return; view = v; rules = {}; plan = null; $('main').replaceChildren(); for (const x of ['plan', 'posts']) $('see-' + x).setAttribute('aria-pressed', String(x === v)); load(); };
const fits = () => { $('see-posts').hidden = !fleet().reach; if (view === 'posts' && !fleet().reach) $('see-plan').click(); };
$('fleet').onchange = () => { rules = {}; plan = null; $('main').replaceChildren(); if (view === 'posts' && !fleet().reach) fits(); else { fits(); load(); } };
try {
  const r = await fetch('/v1/fleets'), out = await r.json(); if (!r.ok) throw new Error(out.message);
  all = out.agencies; $('fleet').append(...all.flatMap(a => a.fleets.map(f => h('option', { value: `${a.agency_id}|${f.fleet_id}` }, all.length > 1 ? `${a.name}: ${f.name}` : f.name))));
  if (all.length) { fits(); await load(); } else say('There is no agency here that you may see.');
} catch (e) { say(e.message, true); }
