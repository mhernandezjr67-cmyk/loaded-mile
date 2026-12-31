/* The privacy screen. Every word from outside is put on the page as text, never as HTML. */
const $ = id => document.getElementById(id);
const h = (tag, props = {}, ...kids) => {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) { if (v == null || v === false) continue; if (k.startsWith('on')) e.addEventListener(k.slice(2), v); else if (k === 'value') e.value = v; else e.setAttribute(k, v === true ? '' : v); }
  e.append(...kids.flat(9).filter(x => x != null && x !== false && x !== '' && x !== 0)); return e;
};
const api = async (path, data, method) => {
  let r; try { r = await fetch(path, data === undefined ? {} : { method: method ?? 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) }); } catch { throw new Error('The program did not answer. Nothing was changed.'); }
  const out = await r.json().catch(() => ({ error: 'The program did not answer.' })); if (!r.ok) throw new Error(out.error ?? out.message ?? 'Something went wrong.'); return out;
};
const day = s => { if (!s) return ''; const [y, m, d] = s.split('-').map(Number); return new Date(y, m - 1, d).toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' }); };
const nice = s => s.replace(/\b\d{4}-\d\d-\d\d\b/g, day); // days inside a sentence
const left = (today, on) => { const n = Math.round((Date.parse(on) - Date.parse(today)) / 864e5); return n < 0 ? `${-n} ${n === -1 ? 'day' : 'days'} late` : n === 0 ? 'Today' : n === 1 ? 'Tomorrow' : `${n} days left`; };
const many = (n, one, more = one + 's') => `${n.toLocaleString('en-US')} ${n === 1 ? one : more}`;
const btn = (text, onclick, kind = '') => h('button', { type: 'button', class: 'btn ' + kind, onclick }, text);
const table = (label, heads, rows) => rows.length ? h('div', { class: 'scroll', tabindex: 0, role: 'region', 'aria-label': label }, h('table', {}, h('thead', {}, h('tr', {}, heads.map(x => h('th', { scope: 'col' }, x || h('span', { class: 'sr' }, 'Action'))))), h('tbody', {}, rows.map(r => h('tr', {}, r.map(c => h('td', {}, c))))))) : h('p', { class: 'mute' }, 'Nothing here.');
let me, today = '', quiet;
const by = () => me.you || $('by').value.trim();
const mine = () => me.agencies.find(a => a.agency_id === $('agency').value) ?? {};
const at = (path = '') => '/v1/agencies/' + encodeURIComponent($('agency').value) + path;
const rule = id => me.rules.find(r => r.id === id);
const say = text => { $('say').textContent = text; clearTimeout(quiet); quiet = setTimeout(() => { $('say').textContent = ''; }, 6000); };
const why = id => { const r = rule(id); return r && h('button', { type: 'button', class: 'link small', onclick: () => box(r.title, h('p', {}, r.says), h('p', { class: 'mute small' }, 'How it was checked: ' + r.read + '.'), h('p', {}, h('a', { href: r.url, target: '_blank', rel: 'noopener noreferrer' }, 'The source'))) }, r.title); };

/* ---- dialogs ---- */
$('dialog').onclose = () => { if (!$('dialog').open) $('dialog').replaceChildren(); }; // no letter stays behind on the page
function box(title, ...kids) { $('dialog').replaceChildren(h('article', {}, h('h2', { id: 'dt' }, title), ...kids, h('div', { class: 'row noprint' }, btn('Close', () => $('dialog').close())))); if (!$('dialog').open) $('dialog').showModal(); }
/* fields: {name, label, hint, type: text|date|long|pick|tick|number, options, value, required, show: f(values)} */
function ask(title, fields, button, send, lead) {
  const err = h('p', { class: 'err', role: 'alert', hidden: true }), inputs = {}, rows = [];
  for (const f of fields) {
    const p = { name: f.name, required: f.required, maxlength: f.type === 'long' ? 4000 : 400 };
    const i = f.type === 'pick' ? h('select', { name: f.name, required: f.required }, f.options.map(([v, t]) => h('option', { value: v }, t))) : f.type === 'long' ? h('textarea', p) : f.type === 'tick' ? h('input', { type: 'checkbox', name: f.name }) : h('input', { ...p, type: f.type ?? 'text', inputmode: f.type === 'number' ? 'numeric' : null, max: f.type === 'date' && !f.later ? today : null });
    if (f.type === 'tick') i.checked = !!f.value; else if (f.value != null) i.value = f.value;
    const hint = f.hint && h('span', { class: 'hint' }, f.hint), row = f.type === 'tick' ? h('label', { class: 'tick' }, i, h('span', {}, f.label, hint)) : h('label', { class: 'field' }, f.label, i, hint);
    inputs[f.name] = i; rows.push([f, row, i]);
  }
  const values = () => Object.fromEntries(Object.entries(inputs).map(([k, i]) => [k, i.type === 'checkbox' ? i.checked : i.value.trim()]));
  const tidy = () => { const v = values(); for (const [f, row, i] of rows) if (f.show) { row.hidden = !f.show(v); i.disabled = row.hidden; } };
  const form = h('form', { oninput: tidy, onsubmit: async e => {
    e.preventDefault(); err.hidden = true;
    if (!by()) { err.textContent = 'Write your name at the top of the page first.'; err.hidden = false; return; }
    const go = form.querySelector('.go'); go.disabled = true;
    try { const v = values(); for (const [f, row] of rows) if (row.hidden) delete v[f.name]; const said = await send(v); $('dialog').close(); await draw(); say(said || 'Saved.'); } catch (x) { err.textContent = nice(x.message); err.hidden = false; err.scrollIntoView({ block: 'nearest' }); }
    go.disabled = false;
  } }, h('h2', { id: 'dt' }, title), lead && h('p', { class: 'mute' }, lead), err, rows.map(r => r[1]), h('div', { class: 'row' }, h('button', { class: 'btn go' }, button), btn('Cancel', () => $('dialog').close())));
  $('dialog').replaceChildren(form); tidy(); $('dialog').showModal();
}
const on = (label = 'On which day', more) => ({ name: 'on', label, type: 'date', value: today, required: true, ...more });
async function letter(path) {
  try {
    const { letter: l, for_staff: staff } = await api(path);
    box(l.title, l.lacks.length > 0 && h('div', { class: 'do noprint' }, h('b', {}, 'Before it goes, fill in:'), h('ul', {}, l.lacks.map(x => h('li', {}, x)))), staff?.length > 0 && h('div', { class: 'know noprint' }, h('b', {}, 'For you, not for the patient:'), h('ul', {}, staff.map(x => h('li', {}, x)))),
      h('div', { class: 'letter' }, l.to && h('p', {}, l.to), h('p', {}, day(today)), h('p', {}, h('b', {}, l.title)), l.lines.slice(0, -2).map(x => h('p', {}, x)), l.table && table('The list', l.table[0], l.table.slice(1)), l.lines.slice(-2).map(x => h('p', {}, x))), h('p', { class: 'mute small noprint' }, 'This program sends nothing. Print it, or give it to the letter part.'), h('div', { class: 'row noprint' }, btn('Print', () => print(), 'go')));
  } catch (e) { say(e.message); }
}

/* ---- pages ---- */
const dueRows = list => list.map(d => [h('span', { class: 'nowrap' }, day(d.on), h('br'), d.done_on ? h('span', { class: d.state === 'met' ? 'good' : 'late' }, d.state === 'met' ? 'Done ' + day(d.done_on) : 'Done late, ' + day(d.done_on)) : h('span', { class: d.state === 'missed' ? 'late' : 'mute' }, left(today, d.on))), d.what, d.kind === 'ours' ? h('span', { class: 'mute' }, 'A day we chose. The rule says only that it has to be soon.') : why(d.source)]);
const advice = v => [v.to_do.length > 0 && h('div', { class: 'do' }, h('h2', {}, 'To do'), h('ul', {}, v.to_do.map(x => h('li', {}, nice(x))))), v.good_to_know.length > 0 && h('div', { class: 'know' }, h('h2', {}, 'Good to know'), h('ul', {}, v.good_to_know.map(x => h('li', {}, nice(x)))))];
const states = { open: 'Open', done: 'Done', part: 'Done in part', refused: 'Refused', withdrawn: 'Taken back', breach: 'A breach', no_breach: 'Not a breach', closed: 'Closed' };

const pages = {
  async work() {
    const d = await api(at('/work')); today = d.today;
    const over = d.work.filter(w => w.late).length;
    return [h('h1', {}, d.work.length ? `${many(d.work.length, 'thing')} to do${over ? `, ${over} late` : ''}` : 'Nothing to do'),
      h('div', { class: 'work' }, d.work.map(w => h('button', { type: 'button', class: w.late ? 'over' : '', onclick: () => { location.hash = w.kind === 'request' ? '#request/' + w.id : w.kind === 'breach' ? '#breach/' + w.id : w.kind === 'lot' ? '#papers' : '#settings'; } }, w.on ? h('span', {}, day(w.on), h('br'), h('span', { class: w.late ? 'late' : 'mute' }, left(today, w.on))) : h('span', { class: 'mute' }, 'No day set'), h('b', {}, w.what), h('span', { class: 'mute' }, w.about)))),
      mine().work && h('div', { class: 'row' }, btn('Take a request', takeRequest, 'go'))];
  },
  async requests() {
    const { requests } = await api(at('/requests'));
    return [h('div', { class: 'row apart' }, h('h1', {}, 'Patients\' requests'), mine().work && btn('Take a request', takeRequest, 'go')),
      table('Requests', ['Patient', 'Asked for', 'Came', 'State', 'Next day'], requests.map(r => [h('a', { href: '#request/' + r.request_id, class: 'link' }, r.patient.name), me.kinds[r.kind], day(r.received_on), states[r.view.state], r.view.next_due ? [day(r.view.next_due), h('br'), h('span', { class: r.view.next_due < today ? 'late' : 'mute' }, left(today, r.view.next_due))] : '']))];
  },
  async request(id) {
    const { request: r, view: v } = await api(at('/requests/' + id)), can = mine().work, open = v.state === 'open';
    const add = (type, title, fields, button, fix = x => x, lead) => btn(title, () => ask(title, [on(), ...fields], button, async x => { await api(at(`/requests/${id}/events`), fix({ type, by: by(), ...x })); }, lead));
    const text = (label, more) => ({ name: 'text', label, type: 'long', required: true, ...more });
    const copy = r.kind === 'copy' || r.kind === 'send', grounds = copy ? me.no_copy : me.no_correction, clinic = x => grounds.find(g => g.id === x.ground)?.clinic, soft = r.kind === 'limit' || r.kind === 'reach';
    const reasons = more => [{ name: 'ground', label: 'The reason. The rule allows no others.', type: 'pick', options: grounds.map(g => [g.id, g.text]), ...more }, { name: 'judge', label: 'The licensed professional who decided it', required: true, show: x => clinic(x) && (!more || x.part) }];
    const refusedNow = r.events.some(e => e.type === 'refused' || e.type === 'granted' && e.part), has = t => r.events.some(e => e.type === t);
    const buttons = !can ? [] : [
      open && !has('who') && add('who', 'We checked who is asking', [text('How', { hint: 'Such as: called the number on file and asked for the birth date.' })], 'Save'),
      open && has('who') && add('granted', { copy: 'We gave them the copy', send: 'We sent the copy', correct: 'We made the correction', list: 'We gave them the list', limit: 'We agree', reach: 'We changed how we reach them' }[r.kind], [(copy || r.kind === 'correct') && { name: 'part', label: 'Only a part', type: 'tick', hint: 'The rest is refused.' }, (copy || r.kind === 'correct') && reasons({ show: x => x.part }), (copy || r.kind === 'correct') && { ...text('Why the rest is refused, for the letter'), show: x => x.part }].flat().filter(Boolean), 'Save'),
      open && r.kind !== 'list' && add('refused', soft ? 'We do not agree' : 'Refuse', [soft ? null : reasons(), text('In your words, for the letter')].flat().filter(Boolean), 'Refuse it'),
      open && !soft && !has('more_time') && add('more_time', 'We need more time', [text('Why, for the letter'), { name: 'until', label: 'Until when', type: 'date', later: true, required: true }], 'Save', undefined, 'They have to get the letter before the first day is over. It can be done once.'),
      open && (copy || r.kind === 'list') && add('fee', 'We told them what it costs', [{ name: 'cents', label: 'How much, such as 6.50', required: true }, { ...text('What it is for'), required: false }], 'Save', x => { const m = x.cents.replace(/[$,\s]/g, '').match(/^(\d+)(?:\.(\d\d))?$/); if (!m) throw new Error('Write dollars and cents, such as 6.50.'); return { ...x, cents: m[1] * 100 + +(m[2] ?? 0) }; }),
      open && add('withdrawn', 'They took it back', [text('How they said so')], 'Save'),
      copy && refusedNow && !has('ask_review') && add('ask_review', 'They want it looked at again', [], 'Save'),
      has('ask_review') && !has('reviewed') && add('reviewed', 'Another professional looked at it', [{ name: 'judge', label: 'Who. It has to be someone else.', required: true }, text('What they decided, for the letter')], 'Save'),
      r.kind === 'correct' && refusedNow && !has('disagrees') && add('disagrees', 'They disagree in writing', [text('What they wrote')], 'Save'),
      r.kind === 'correct' && refusedNow && !has('disagrees') && !has('attach') && add('attach', 'They want the refusal sent along', [], 'Save'),
      has('disagrees') && add('answer_back', 'We answered that', [text('What we wrote'), { name: 'copy', label: 'The patient got a copy', type: 'tick', value: true }], 'Save'),
      r.kind === 'correct' && has('granted') && add('told', 'We told someone about it', [{ name: 'to', label: 'Who', required: true }], 'Save'),
      v.in_force && soft && add('ended', 'It ended', [{ name: 'to', label: 'Who ended it', type: 'pick', options: [['patient', 'The patient'], ['us', 'We did']] }, text('How')], 'Save'),
      add('note', 'Add a note', [text('Note')], 'Save'),
    ].filter(Boolean);
    const facts = [['Came', day(r.received_on) + (r.written ? ', in writing' : ', by word')], ['Who asks', r.asked_by === 'patient' ? 'The patient' : `${r.asker_name} (${{ parent: 'parent', representative: 'representative', other: 'someone else' }[r.asked_by]})`], ['Birth date', day(r.patient.dob)], r.patient.died_on && ['Died', day(r.patient.died_on)], ['What', r.what], ['Trips', r.trip_ids.join(', ') || 'All'], r.to && ['Goes to', `${r.to}, ${r.address}`], !r.to && r.address && ['Reach them at', r.address], r.plan && ['Not to be told', r.plan + (r.paid_in_full ? '. Paid in full by someone else' : '')], r.who_is_not && ['Not to be told', r.who_is_not], r.since && ['From', day(r.since)]].filter(Boolean);
    const names = { more_time: 'More time', granted: 'The answer', refused: 'The refusal', reviewed: 'The second look', list: 'The list' };
    return [h('p', {}, h('a', { href: '#requests' }, 'All requests')), h('div', { class: 'row apart' }, h('h1', {}, `${me.kinds[r.kind]}: ${r.patient.name}`), h('b', { class: open ? '' : 'good' }, states[v.state] + (v.in_force ? ', in force' : ''))), advice(v),
      h('section', { class: 'box' }, h('h2', {}, 'Days that count'), table('Days', ['Day', 'What', 'Rule'], dueRows(v.due))),
      buttons.length > 0 && h('section', { class: 'box' }, h('h2', {}, 'What happened?'), h('div', { class: 'row' }, buttons)),
      h('div', { class: 'two' }, h('section', { class: 'box' }, h('h2', {}, 'The request'), h('dl', {}, facts.map(([k, x]) => [h('dt', { class: 'mute small' }, k), h('dd', {}, x)]))),
        h('section', { class: 'box' }, h('h2', {}, 'History'), v.letters.length > 0 && h('div', { class: 'row' }, h('span', { class: 'mute' }, 'Letters:'), v.letters.map(x => btn(names[x], () => letter(at(`/requests/${id}/letters/${x}`)), 'small'))), h('ul', { class: 'log' }, r.events.map(e => h('li', {}, h('b', {}, me.events[e.type].text), h('br'), h('span', { class: 'mute small' }, `${day(e.on)}, ${e.by}`), [e.ground && (grounds.find(g => g.id === e.ground)?.text), e.judge && 'Decided by ' + e.judge, e.until && 'Until ' + day(e.until), e.cents != null && '$' + (e.cents / 100).toFixed(2), e.to, e.text].filter(Boolean).map(x => h('div', {}, x)))), !r.events.length && h('li', { class: 'mute' }, 'Nothing yet.'))))];
  },
  async sent() {
    const [{ sent }, { pauses }] = await Promise.all([api(at('/sent')), api(at('/pauses'))]), basis = Object.fromEntries(me.bases.map(b => [b.id, b]));
    return [h('div', { class: 'row apart' }, h('h1', {}, 'Records that went out'), mine().work && h('div', { class: 'row' }, btn('Write one down', addSent, 'go'), btn('An official asks us to wait', addPause))),
      h('p', { class: 'mute' }, 'What the letter part sends is written down by itself. Add what left another way: by telephone, over the counter, or to police.'),
      table('Records that went out', ['Day', 'Patient', 'To', 'What and why', 'On the patient\'s list?', ''], sent.map(s => [day(s.on), [s.patient.name || h('span', { class: 'late' }, 'Not known yet'), h('br'), h('span', { class: 'mute small' }, s.trip_id)], [s.to, s.address && [h('br'), h('span', { class: 'mute small' }, s.address)]], [s.what, h('br'), h('span', { class: 'mute small' }, s.why)], s.struck ? h('span', { class: 'mute' }, 'Struck: ' + s.struck) : [basis[s.basis]?.on_the_list ? 'Yes' : 'No', h('br'), h('span', { class: 'mute small' }, basis[s.basis]?.text)], mine().work && !s.struck && btn(['Strike', h('span', { class: 'sr' }, ` the line of ${day(s.on)} to ${s.to}`)], () => ask('Strike this line', [{ name: 'why', label: 'Why it is wrong', type: 'long', required: true }], 'Strike it', x => api(at(`/sent/${s.seq}/strike`), { ...x, by: by() }).then(() => 'Struck. It stays readable.')), 'small')])),
      pauses.length > 0 && h('section', { class: 'box' }, h('h2', {}, 'Left off a list for a time'), table('Pauses', ['Patient', 'Office', 'Who asked', 'Until'], pauses.map(p => [p.patient.name, p.to, p.official + (p.written ? ', in writing' : ', by word'), day(p.until)])))];
  },
  async papers() {
    const [k, { holds }, { lots }] = await Promise.all([api(at('/keeping')), api(at('/holds')), api(at('/lots'))]), can = mine().work, boss = mine().manage, busy = new Set(lots.filter(l => ['waiting', 'approved'].includes(l.state)).flatMap(l => l.trip_ids)), ready = k.ready.filter(t => !busy.has(t.trip.trip_id)), chosen = new Set(), make = btn('', () => ask('Make a lot', [], 'Make it', () => api(at('/lots'), { trip_ids: [...chosen], by: by() }).then(() => 'Made. Someone else has to approve it.'), `${many(chosen.size, 'trip')}. Nothing is destroyed yet.`), 'go');
    const count = () => { make.textContent = chosen.size ? `Make a lot of ${chosen.size}` : 'Make a lot'; make.disabled = !chosen.size; }; count();
    const move = (l, d, title, fields, button) => btn(title, () => ask(title, fields, button, x => api(at('/lots/' + l.batch_id), { do: d, by: by(), ...x }).then(() => 'Saved.')), 'small');
    return [h('h1', {}, 'Papers and how long they are kept'), h('div', { class: 'facts' }, [[k.trips, 'trips on file'], [k.ready_count, 'may be destroyed'], [k.over_and_held, 'past their day, but held'], [k.nobody_can_say, 'nobody can say yet'], [k.destroyed, 'destroyed']].map(([n, t]) => h('div', {}, h('b', {}, n.toLocaleString('en-US')), t))),
      h('p', { class: 'mute' }, 'This program never deletes anything. It says which papers may go. Two people agree, someone destroys them, and the proof is kept here. ', k.next_day && `The next ones come up on ${day(k.next_day)}.`),
      lots.length > 0 && h('section', { class: 'box' }, h('h2', {}, 'Lots'), table('Lots', ['Made', 'Trips', 'State', ''], lots.map(l => [[day(l.made_on), h('br'), h('span', { class: 'mute small' }, l.made_by)], [many(l.trip_ids.length, 'trip'), l.kept_after_all?.length > 0 && [h('br'), h('span', { class: 'mute small' }, `${l.kept_after_all.length} taken out again`)]], { waiting: 'Waits for a second person', approved: `Approved by ${l.approved_by}`, done: `Destroyed ${day(l.done_on)}. ${l.how}. Proof: ${l.proof}`, stopped: 'Stopped' }[l.state], h('div', { class: 'row' }, boss && l.state === 'waiting' && move(l, 'approve', 'Approve', [], 'Approve it'), can && l.state === 'approved' && move(l, 'done', 'They were destroyed', [{ name: 'how', label: 'How, and by whom', required: true }, { name: 'proof', label: 'The number of the certificate', required: true }], 'Save'), can && ['waiting', 'approved'].includes(l.state) && move(l, 'stop', 'Stop', [], 'Stop it'))]))),
      ready.length > 0 && h('section', { class: 'box' }, h('div', { class: 'row apart' }, h('h2', {}, 'May be destroyed'), can && h('div', { class: 'row' }, btn('Choose all', () => { for (const i of $('main').querySelectorAll('input[type=checkbox]')) if (!i.checked) i.click(); }), make)), table('May be destroyed', ['Choose', 'Trip', 'Patient', 'Day', 'Why now'], ready.map(t => [h('input', { type: 'checkbox', 'aria-label': 'Take ' + t.trip.trip_id, onchange: e => { chosen[e.target.checked ? 'add' : 'delete'](t.trip.trip_id); count(); } }), t.trip.trip_id, t.trip.patient.name, day(t.trip.service_date), h('span', { class: 'small' }, t.why.filter(w => w.startsWith(t.until)).slice(0, 1).map(nice))]))),
      h('section', { class: 'box' }, h('div', { class: 'row apart' }, h('h2', {}, 'Holds'), can && btn('Hold papers', () => ask('Hold papers', [{ name: 'why', label: 'Why, such as the name of the lawsuit', required: true }, { name: 'trips', label: 'Which trips, with commas between', hint: 'Leave it empty for every trip of the agency.' }], 'Hold them', x => api(at('/holds'), { why: x.why, trip_ids: x.trips ? x.trips.split(/[\s,]+/).filter(Boolean) : [], by: by() }).then(() => 'They are held from this moment.')))), h('p', { class: 'mute' }, 'Papers in an open request or breach are held by themselves.'),
        table('Holds', ['Why', 'Trips', 'Since', ''], holds.map(x => [x.why, x.trip_ids.length ? x.trip_ids.join(', ') : 'All', [day(x.from), h('br'), h('span', { class: 'mute small' }, x.by)], x.ended_on ? `Ended ${day(x.ended_on)}: ${x.ended_why}` : boss && btn(['End it', h('span', { class: 'sr' }, ': ' + x.why)], () => ask('End this hold', [{ name: 'why', label: 'Why it is over', type: 'long', required: true }], 'End it', v => api(at(`/holds/${x.hold_id}/end`), { ...v, by: by() }).then(() => 'Ended.')), 'small')])))];
  },
  async breaches() {
    const { breaches } = await api('/v1/breaches');
    return [h('div', { class: 'row apart' }, h('h1', {}, 'Breaches'), me.breaches.work && btn('Something went where it should not', takeBreach, 'go')), h('p', { class: 'mute' }, 'These belong to the whole company, whichever agency is chosen above.'),
      table('Breaches', ['What', 'Found', 'People', 'State', 'Next day'], breaches.map(b => [h('a', { href: '#breach/' + b.breach_id, class: 'link' }, b.title), day(b.found_on), b.view.people, states[b.view.state], b.view.next_due && !b.view.closed_on ? [day(b.view.next_due), h('br'), h('span', { class: b.view.next_due < today ? 'late' : 'mute' }, left(today, b.view.next_due))] : '']))];
  },
  async breach(id) {
    const { breach: b, view: v } = await api('/v1/breaches/' + id), can = me.breaches.work, open = !v.closed_on, name = a => me.agencies.find(x => x.agency_id === a)?.name ?? a, ags = Object.keys(v.by_agency).map(a => [a, name(a)]);
    const add = (type, title, fields, button, fix = x => x, lead) => btn(title, () => ask(title, [on(), ...fields], button, async x => { await api(`/v1/breaches/${id}/events`, fix({ type, by: by(), ...x })); }, lead));
    const whom = [['agency', 'The agency'], ['people', 'The people'], ['hhs', 'The Secretary of Health (HHS site)'], ['media', 'The news media'], ['attorney_general', 'The Texas attorney general'], ['credit_bureaus', 'The credit bureaus']], one = x => ['agency', 'people', 'hhs'].includes(x.who);
    const words = [['what_happened', 'What happened', b.what_happened], ['what_they_can_do', 'What they can do to protect themselves', b.what_they_can_do], ['what_we_do', 'What we do about it', b.what_we_do], ['contact', 'Where they can ask: a free number, an email, a site or an address', b.contact]];
    return [h('p', {}, h('a', { href: '#breaches' }, 'All breaches')), h('div', { class: 'row apart' }, h('h1', {}, b.title), h('b', {}, states[v.state])), advice(v),
      v.letter_lacks.length > 0 && h('div', { class: 'do' }, h('h2', {}, 'The letter still needs'), h('ul', {}, v.letter_lacks.map(x => h('li', {}, x)))),
      h('section', { class: 'box' }, h('h2', {}, 'Days that count'), table('Days', ['Day', 'What', 'Rule'], dueRows(v.due))),
      can && h('section', { class: 'box' }, h('h2', {}, 'What happened since?'), h('div', { class: 'row' }, open ? [
        add('decided', 'Decide whether it is a breach', [{ name: 'result', label: 'The decision', type: 'pick', options: [['breach', 'It is a breach'], ['low_chance', 'The chance is low that the information was compromised'], ['exception', 'It is one of the three exceptions']] }, { name: 'which', label: 'Which exception', type: 'pick', options: Object.entries(me.exceptions), show: x => x.result === 'exception' }, ...me.factors.map(([k, t]) => ({ name: 'f_' + k, label: t, type: 'long', required: true, show: x => x.result === 'low_chance' })), { name: 'text', label: 'Why', type: 'long' }], 'Save the decision', x => { const f = {}; for (const [k] of me.factors) if (x['f_' + k] != null) { f[k] = x['f_' + k]; delete x['f_' + k]; } return x.result === 'low_chance' ? { ...x, factors: f } : x; }, 'If you say it is not one, you have to be able to prove it later. A lawyer should look at it.'),
        add('told', 'Someone was told', [{ name: 'who', label: 'Who', type: 'pick', options: whom }, { name: 'agency_id', label: 'For which agency', type: 'pick', options: ags, show: one }, { name: 'state', label: 'In which state, such as TX', required: true, show: x => x.who === 'media' }, { name: 'text', label: 'The proof', required: true, hint: 'Such as the mailing list\'s number, or the confirmation from the site.' }], 'Save'),
        add('wait', 'Police ask us to wait', [{ name: 'text', label: 'The official\'s name, title and office', required: true }, { name: 'written', label: 'They asked in writing', type: 'tick' }, { name: 'until', label: 'Until when', type: 'date', later: true, hint: 'By word only, 30 days at most.' }], 'Save'),
        btn('Change the words', () => ask('Change the words', words.map(([k, t, x]) => ({ name: k, label: t, type: 'long', value: x })), 'Save', async x => { await api(`/v1/breaches/${id}/change`, { words: x, by: by() }); }, 'They go into the letter as they stand.')),
        btn('Add people', () => addPeople(id)), add('closed', 'Close it', [], 'Close it'),
      ] : add('reopened', 'Open it again', [{ name: 'text', label: 'Why', type: 'long', required: true }], 'Open it'), add('note', 'Add a note', [{ name: 'text', label: 'Note', type: 'long', required: true }], 'Save'))),
      h('div', { class: 'two' }, h('section', { class: 'box' }, h('h2', {}, 'The words'), h('p', { class: 'mute' }, `Found ${day(b.found_on)}${b.happened_on ? ', happened ' + day(b.happened_on) : ''}. ${b.on_a_computer ? 'On a computer' : 'On paper'}${b.encrypted ? ', encrypted' : ''}.`), words.map(([, t, x]) => h('div', {}, h('div', { class: 'mute small' }, t), x || h('span', { class: 'late' }, 'Missing')))),
        h('section', { class: 'box' }, h('h2', {}, 'History'), h('ul', { class: 'log' }, b.events?.length ? b.events.map(e => h('li', {}, h('b', {}, { decided: { breach: 'Decided: it is a breach', low_chance: 'Decided: the chance is low', exception: 'Decided: an exception' }[e.result], wait: 'Police asked to wait until ' + day(e.until), told: 'Told: ' + (whom.find(w => w[0] === e.who)?.[1] ?? '') + (e.agency_id ? ', for ' + name(e.agency_id) : ''), closed: 'Closed', reopened: 'Opened again', note: 'Note' }[e.type]), h('br'), h('span', { class: 'mute small' }, `${day(e.on)}, ${e.by}`), e.which && h('div', {}, me.exceptions[e.which]), Object.entries(e.factors ?? {}).map(([k, x]) => h('div', {}, h('span', { class: 'mute small' }, me.factors.find(f => f[0] === k)?.[1] + ': '), x)), e.text && h('div', {}, e.text))) : h('li', { class: 'mute' }, 'Nothing yet.')))),
      h('section', { class: 'box' }, h('h2', {}, many(v.people, 'person', 'people')), table('People', ['Name', 'Agency', 'Lives in', 'What', ''], b.people.slice(0, 300).map((p, i) => [p.patient.name + (p.patient.died_on ? ' (died)' : ''), name(p.agency_id), p.state || h('span', { class: 'late' }, 'Not known'), p.what?.join(', ') || h('span', { class: 'late' }, 'Missing'), btn(['Letter', h('span', { class: 'sr' }, ' to ' + p.patient.name)], () => letter(`/v1/breaches/${id}/letters/${i}`), 'small')])), b.people.length > 300 && h('p', { class: 'mute' }, 'The first 300 are shown.'))];
  },
  async settings() {
    const [s, { log }] = await Promise.all([api(at('/settings')), api(at('/log'))]), k = s.keeping;
    const edit = () => ask('Settings', [{ name: 'name', label: 'Name', value: s.name, required: true }, { name: 'address', label: 'Address, for letters', value: s.address }, { name: 'state', label: 'State', value: s.state, required: true }, { name: 'timezone', label: 'Time zone', value: s.timezone, required: true }, { name: 'contact', label: 'Privacy contact: name or title, and telephone', value: s.contact, hint: 'Every refusal has to name it.' }, { name: 'days', label: 'How soon the contract says we tell them about a breach, in days', type: 'number', value: s.tell_within_days, hint: '0 when it says nothing. Then it is 60 at most.' }, { name: 'we', label: 'We write to the patients after a breach', type: 'tick', value: s.we_tell_people, hint: 'Only if the contract says so.' }, { name: 'years', label: 'Papers are kept this many years after the trip', type: 'number', value: k.years || 10, hint: '7 at least.' }, { name: 'age', label: 'For a child: until this age, and then those years', type: 'number', value: k.until_age || 21 }, { name: 'law', label: 'What the state\'s own law asks for', type: 'long', value: k.state_law }, { name: 'lawyer', label: 'The lawyer or compliance person who checked it', value: k.checked_with, hint: 'Leave it empty while nobody has. Then no papers may be destroyed.' }], 'Save', x => api(at('/settings'), { name: x.name, address: x.address, state: x.state.toUpperCase(), timezone: x.timezone, contact: x.contact, tell_within_days: +x.days, we_tell_people: x.we, keeping: x.lawyer ? { years: +x.years, until_age: +x.age, checked_with: x.lawyer, state_law: x.law } : {}, by: by() }, 'PUT').then(() => 'Saved.'));
    return [h('div', { class: 'row apart' }, h('h1', {}, s.name), mine().manage && btn('Change', edit, 'go')), h('section', { class: 'box' }, h('dl', {}, [['Address', s.address], ['State', s.state], ['Privacy contact', s.contact], ['We tell them about a breach within', s.tell_within_days ? many(s.tell_within_days, 'day') : '60 days, as the rule says'], ['Who writes to the patients after a breach', s.we_tell_people ? 'We do' : 'The agency'], ['Papers are kept', k.set_on ? `${k.years} years. For a child, until age ${k.until_age} and ${k.years} years more` : 'Not set. Nothing may be destroyed'], k.set_on && ['Checked with', `${k.checked_with}. Set ${day(k.set_on)} by ${k.set_by}`], k.set_on && ['The state\'s own law', k.state_law]].filter(Boolean).map(([a, b]) => [h('dt', { class: 'mute small' }, a), h('dd', {}, b || h('span', { class: 'late' }, 'Missing'))]))),
      h('section', { class: 'box' }, h('h2', {}, 'The rules in here'), h('p', { class: 'mute' }, 'Where each one is written, and whether it was read there. This is software, not legal advice.'), table('Rules', ['Rule', 'What it says', 'How it was checked'], me.rules.map(r => [h('a', { href: r.url, target: '_blank', rel: 'noopener noreferrer' }, r.title), r.says, h('span', { class: r.read.startsWith('Not') ? 'late' : '' }, r.read)]))),
      h('section', { class: 'box' }, h('h2', {}, 'Who changed what'), table('Changes', ['When', 'Who', 'What'], log.map(x => [new Date(x.at).toLocaleString('en-US'), x.by, x.what])))];
  },
};

/* ---- forms ---- */
const person = [{ name: 'name', label: 'The patient\'s name', required: true }, { name: 'dob', label: 'Birth date', type: 'date', required: true }];
function takeRequest() {
  const is = (...k) => x => k.includes(x.kind);
  ask('Take a request', [{ name: 'kind', label: 'What do they want?', type: 'pick', options: Object.entries(me.kinds) }, ...person, { name: 'received_on', label: 'The day it came', type: 'date', value: today, required: true, hint: 'The clock starts here, not when you type it in.' }, { name: 'asked_by', label: 'Who asks', type: 'pick', options: [['patient', 'The patient'], ['parent', 'A parent'], ['representative', 'A representative'], ['other', 'Someone else']] }, { name: 'asker_name', label: 'Their name', required: true, show: x => x.asked_by !== 'patient' }, { name: 'died_on', label: 'If the patient died, the day', type: 'date', show: x => x.asked_by !== 'patient' }, { name: 'written', label: 'It came in writing', type: 'tick', value: true }, { name: 'electronic', label: 'We can give it electronically', type: 'tick', value: true, show: is('copy', 'send') }, { name: 'signed', label: 'The patient signed it', type: 'tick', show: is('send') }, { name: 'what', label: 'In their words', type: 'long' }, { name: 'to', label: 'Who gets the copy', required: true, show: is('send') }, { name: 'address', label: 'Where it goes, or how to reach them', required: true, show: is('send', 'reach') }, { name: 'plan', label: 'The health plan that is not to be told', show: is('limit') }, { name: 'paid_in_full', label: 'Someone other than the plan paid it in full', type: 'tick', show: is('limit'), hint: 'Then we have to agree.' }, { name: 'who_is_not', label: 'Or someone else who is not to be told', show: is('limit') }, { name: 'since', label: 'Only from this day on', type: 'date', show: is('list'), hint: 'Empty: six years back.' }, { name: 'trips', label: 'Which trips, with commas between', hint: 'Empty: all of them.' }], 'Take it', async x => {
    const { name, dob, died_on, trips, ...rest } = x, r = await api(at('/requests'), { ...rest, patient: { name, dob, ...(died_on ? { died_on } : {}) }, trip_ids: trips ? trips.split(/[\s,]+/).filter(Boolean) : [], by: by() });
    location.hash = '#request/' + r.request.request_id; return 'Taken.';
  });
}
const addSent = () => ask('Write down a record that went out', [on('The day it went out'), { name: 'trip_id', label: 'Trip', required: true }, { name: 'to', label: 'Who got it', required: true }, { name: 'address', label: 'Their address, if known' }, { name: 'what', label: 'What went out', required: true, hint: 'Such as: run report.' }, { name: 'why', label: 'Why', required: true, hint: 'The patient may read this.' }, { name: 'basis', label: 'Why it was allowed', type: 'pick', options: me.bases.filter(b => b.id !== 'unknown').map(b => [b.id, b.text + (b.on_the_list ? ' (on the patient\'s list)' : '')]) }], 'Save', async x => { await api(at('/sent'), { ...x, by: by() }); });
const addPause = () => ask('An official asks us to wait', [...person, { name: 'to', label: 'The office that got the record, as it is written in the list', required: true }, { name: 'official', label: 'The official\'s name and title', required: true }, { name: 'written', label: 'They asked in writing', type: 'tick' }, { name: 'from', label: 'The day they asked', type: 'date', value: today, required: true }, { name: 'until', label: 'Until when', type: 'date', later: true, hint: 'By word only, 30 days at most.' }], 'Save', async x => { const { name, dob, ...r } = x; await api(at('/pauses'), { ...r, patient: { name, dob }, by: by() }); }, 'Until then, the patient\'s list leaves that office out.');
const takeBreach = () => ask('Something went where it should not', [{ name: 'title', label: 'A short name for it', required: true }, { name: 'what_happened', label: 'What happened', type: 'long', required: true, hint: 'These words go into the letter.' }, { name: 'found_on', label: 'The day it was found', type: 'date', value: today, required: true, hint: 'The first day anyone here knew. The clock starts here.' }, { name: 'happened_on', label: 'The day it happened, if known', type: 'date' }, { name: 'on_a_computer', label: 'It was on a computer, a phone or a drive', type: 'tick' }, { name: 'encrypted', label: 'It was encrypted, and the key was not taken', type: 'tick', show: x => x.on_a_computer }], 'Save', async x => { const r = await api('/v1/breaches', { ...x, people: [], by: by() }); location.hash = '#breach/' + r.breach.breach_id; return 'Saved. Now add the people.'; });
const addPeople = id => ask('Add people', [{ name: 'agency_id', label: 'Agency', type: 'pick', options: me.agencies.map(a => [a.agency_id, a.name]) }, { name: 'list', label: 'One person on each line', type: 'long', required: true, hint: 'Name; birth date; state; address; what it was, with commas between. Such as: Pat Madeup; 1950-01-02; TX; 1 Example Road, Sampleton; name, diagnosis' }], 'Add them', async x => {
  const people = x.list.split('\n').filter(l => l.trim()).map(l => { const [name, dob = '', state = '', address = '', what = ''] = l.split(';').map(s => s.trim()); return { agency_id: x.agency_id, patient: { name, dob }, state: state.toUpperCase(), address, what: what.split(',').map(s => s.trim()).filter(Boolean), trip_ids: [] }; });
  await api(`/v1/breaches/${id}/change`, { people, by: by() }); return many(people.length, 'person', 'people') + ' added.';
});

/* ---- getting around ---- */
let turn = 0;
async function draw(move) {
  const [name, id] = (location.hash.slice(1) || 'work').split('/'), now = ++turn;
  let kids; try { if (!$('agency').value && !name.startsWith('breach')) throw new Error('There is no agency yet. Run "privacy demo", or have an owner add one.'); kids = await (pages[name] ?? pages.work)(id && encodeURIComponent(decodeURIComponent(id))); } catch (e) { kids = [h('h1', {}, 'That did not work'), h('p', { class: 'err' }, e.message)]; }
  if (now !== turn) return;
  $('main').replaceChildren(...kids.flat(9).filter(Boolean));
  const here = { request: 'requests', breach: 'breaches' }[name] ?? (pages[name] ? name : 'work');
  $('nav').replaceChildren(...[['work', 'To do'], ['requests', 'Requests'], ['sent', 'Sent out'], ['papers', 'Papers'], me.breaches.look && ['breaches', 'Breaches'], ['settings', 'Settings']].filter(Boolean).map(([k, t]) => h('a', { href: '#' + k, 'aria-current': k === here ? 'page' : null }, t)));
  document.title = ($('main').querySelector('h1')?.textContent ?? '') + ', Loaded Mile privacy';
  if (move) { $('main').focus({ preventScroll: true }); scrollTo(0, 0); }
}
try { $('by').value = localStorage.getItem('privacy-name') ?? ''; } catch { /* private window */ }
$('by').onchange = () => { try { localStorage.setItem('privacy-name', $('by').value); } catch { /* same */ } };
addEventListener('hashchange', () => draw(true));
document.querySelector('.skip').onclick = e => { e.preventDefault(); $('main').focus(); }; // its address would be taken for a page
try {
  me = await api('/v1/me'); today = me.today; $('byline').hidden = !!me.you;
  $('agency').append(...me.agencies.map(a => h('option', { value: a.agency_id }, a.name)));
  let last = ''; try { last = localStorage.getItem('privacy-agency') ?? ''; } catch { /* same */ }
  if (me.agencies.some(a => a.agency_id === last)) $('agency').value = last;
  $('agency').onchange = () => { try { localStorage.setItem('privacy-agency', $('agency').value); } catch { /* same */ } if (/^#request\//.test(location.hash)) location.hash = '#requests'; else draw(true); };
  await draw();
} catch (e) { $('main').replaceChildren(h('h1', {}, 'Privacy could not open'), h('p', { class: 'err' }, e.message)); }
