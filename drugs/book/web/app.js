const $ = id => document.getElementById(id);
const h = (tag, props = {}, ...kids) => {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) { if (v == null || v === false) continue; if (k.startsWith('on')) e.addEventListener(k.slice(2), v); else if (k === 'class') e.className = v; else e.setAttribute(k, v === true ? '' : v); }
  e.append(...kids.flat(5).filter(x => x != null && x !== false)); return e;
};
const api = async (path, data) => {
  const r = await fetch(path, data && { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) });
  const out = await r.json(); if (!r.ok) throw new Error(out.message); return out;
};
const day = s => s ? new Date(s + (s.length === 10 ? 'T12:00:00' : '')).toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' }) : '';
const when = s => s ? new Date(s).toLocaleString('en-US', { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }) : 'never';
const today = () => { const d = new Date(); return new Date(d - d.getTimezoneOffset() * 6e4).toISOString().slice(0, 10); };
const now = () => { const d = new Date(); return new Date(d - d.getTimezoneOffset() * 6e4).toISOString().slice(0, 16); };
const words = s => s.replaceAll('_', ' ');
let agencies = [], signed = false, shown = '', here = '';
const A = () => agencies.find(a => a.agency_id === $('agency').value), enc = () => encodeURIComponent(A().agency_id);
const placeName = id => A().places.find(p => p.place_id === id)?.name || id;
const itemName = id => { const x = A().items.find(i => i.item_id === id); return x ? `${x.name}, ${x.form}` : 'Not known'; };
const b = (label, onclick, go) => h('button', { type: 'button', onclick, class: go && 'go' }, label);

// A form. Each field is {name, label, kind, options, hint, optional}. The number of the record is made when the form
// opens, so that a second press after a lost answer is not a second record.
function form(title, text, fields, submit) {
  const err = h('p', { class: 'err', role: 'alert' }), box = {}, id = crypto.randomUUID();
  const make = f => {
    const props = { required: !f.optional, name: f.name };
    if (f.options) return h('select', props, f.options.map(o => h('option', { value: o[0], selected: o[0] === f.value }, o[1])));
    if (f.kind === 'many') return h('textarea', { ...props, rows: 3, autocapitalize: 'characters', spellcheck: 'false' });
    const e = h('input', { ...props, type: f.kind || 'text', inputmode: f.kind === 'text' && f.number ? 'decimal' : null, step: f.kind === 'datetime-local' ? 60 : null }); e.value = f.value || ''; return e;
  };
  const el = h('form', { onsubmit: async e => {
    e.preventDefault(); err.textContent = '';
    if (!$('by').value) { err.textContent = 'Say at the top of the page who you are.'; return; }
    const go = el.querySelector('button.go'); go.disabled = true;
    try { const out = await submit(Object.fromEntries(Object.entries(box).map(([k, x]) => [k, x.value.trim()])), id); done(out); } catch (x) { err.textContent = x.message; } finally { go.disabled = false; }
  } }, h('h2', { id: 'title' }, title), text && h('p', {}, text), fields.filter(Boolean).map(f => { box[f.name] = make(f); return h('label', {}, f.label, box[f.name], f.hint && h('span', { class: 'hint' }, f.hint)); }),
  err, h('div', { class: 'row' }, b('Close', () => $('dialog').close()), h('button', { class: 'go' }, 'Save')));
  $('dialog').replaceChildren(el); if (!$('dialog').open) $('dialog').showModal();
  el.querySelector('textarea, input:not([type=datetime-local]), select')?.focus();
}
function done(out) {
  shown = ''; load();
  const qs = out?.questions || [];
  if (!qs.length) { $('dialog').close(); return; }
  $('dialog').replaceChildren(h('h2', { id: 'title' }, 'Saved, and somebody has to look at this'), h('ul', {}, qs.map(q => h('li', { class: 'q' }, q.text))), h('div', { class: 'row' }, b('Close', () => $('dialog').close(), true)));
}
const record = (id, type, f, more) => api('/v1/records', { message_id: id, agency_id: A().agency_id, type, at: new Date(f.at).toISOString(), by: $('by').value, ...more });
const split = s => [...new Set(s.toUpperCase().split(/[\s,;]+/).filter(Boolean))].map(vial_id => ({ vial_id }));
const at = () => ({ name: 'at', label: 'When', kind: 'datetime-local', value: now() });
const places = (label, name = 'place_id') => ({ name, label, options: A().places.filter(p => !p.closed).map(p => [p.place_id, p.name]), value: here });
const people = (label, name, optional) => ({ name, label, options: [...(optional ? [['', '']] : []), ...A().people.map(p => [p.person_id, p.name])], optional });
const vials = hint => ({ name: 'vials', label: 'Numbers on the labels', kind: 'many', hint: hint || 'Scan them one after another, or type them with a space between.' });

const does = {
  count: () => form('Count', 'Take every container in your hand and scan it. Count without looking at the list.', [places('Place'), { ...vials('Leave it empty when there is nothing.'), optional: true }, { name: 'witness', label: 'Who counted with you', optional: true }, at()],
    (f, id) => { here = f.place_id; return record(id, 'count', f, { place_id: f.place_id, vials: split(f.vials), witness: f.witness }); }),
  move: () => form('Move', '', [places('From'), { ...places('To', 'to'), value: '' }, vials(), people('Handed to', 'handed_to', true), at()], (f, id) => record(id, 'move', f, { place_id: f.place_id, to_place_id: f.to, handed_to: f.handed_to, vials: split(f.vials) })),
  give: () => form('Dose given', '', [places('From'), { name: 'vial', label: 'Number on the label' }, { name: 'amount', label: 'Amount given', kind: 'text', number: true, hint: 'In mcg or mg, as the label counts.' }, { name: 'trip', label: 'Trip number' }, { name: 'verbal', label: 'Doctor who ordered it by radio or phone', optional: true, hint: 'Leave it empty when the standing order covers it.' }, at()],
    (f, id) => record(id, 'give', f, { place_id: f.place_id, trip_id: f.trip, verbal_order_by: f.verbal, vials: [{ vial_id: f.vial, amount: f.amount }] })),
  waste: () => form('Waste', 'Somebody else has to watch.', [places('Place'), { name: 'vial', label: 'Number on the label' }, { name: 'amount', label: 'Amount wasted', kind: 'text', number: true }, { name: 'manner', label: 'How was it destroyed?' }, { name: 'witness', label: 'Who watched?', optional: true, hint: 'A colleague, or a nurse at the hospital.' }, { name: 'reason', label: 'Why, if no patient got it', optional: true }, at()],
    (f, id) => record(id, 'waste', f, { place_id: f.place_id, manner: f.manner, witness: f.witness, reason: f.reason, vials: [{ vial_id: f.vial, amount: f.amount }] })),
  receive: () => form('Receive', 'From a supplier, or from a hospital after a call.', [places('Into'), { name: 'kind', label: 'From', options: [['supplier', 'A supplier'], ['hospital', 'A hospital']] }, { name: 'name', label: 'Its name' }, { name: 'address', label: 'Its address' }, { name: 'dea', label: 'Its DEA number' }, { name: 'invoice', label: 'Invoice or Form 222', optional: true }, { name: 'item', label: 'Drug', options: A().items.map(i => [i.item_id, itemName(i.item_id)]) }, { name: 'lot', label: 'Lot' }, { name: 'expires', label: 'Expires on', kind: 'date' }, vials('One lot at a time.'), at()],
    (f, id) => record(id, 'receive', f, { place_id: f.place_id, outside: { kind: f.kind, name: f.name, address: f.address, dea_number: f.dea, person: '', invoice: f.invoice }, vials: split(f.vials).map(v => ({ ...v, item_id: f.item, lot: f.lot, expires_on: f.expires })) })),
  send: () => form('Send away', 'Expired containers to be destroyed, or some for a hospital or another agency.', [places('From'), { name: 'kind', label: 'To', options: [['destroyer', 'Somebody who destroys them'], ['supplier', 'A supplier'], ['hospital', 'A hospital']] }, { name: 'name', label: 'Its name' }, { name: 'address', label: 'Its address' }, { name: 'dea', label: 'Its DEA number' }, { name: 'person', label: 'Name and title of who takes them' }, { name: 'manner', label: 'What happens to them' }, { name: 'reason', label: 'Why' }, vials(), at()],
    (f, id) => record(id, 'send', f, { place_id: f.place_id, manner: f.manner, reason: f.reason, outside: { kind: f.kind, name: f.name, address: f.address, dea_number: f.dea, person: f.person, invoice: '' }, vials: split(f.vials) })),
  inventory: () => form('Inventory', 'It is made from the counts of that day. Every place that holds something must have been counted.', [{ name: 'date', label: 'Day', kind: 'date', value: today() }, { name: 'hour', label: 'Counted at', options: [['closing', 'Close of business'], ['opening', 'Opening of business']] }],
    f => api('/v1/inventories', { agency_id: A().agency_id, date: f.date, hour: f.hour, by: A().people.find(p => p.person_id === $('by').value).name })),
};
const finding = vial => form('What became of ' + vial + '?', 'This is for a container that is not coming back.', [{ name: 'finding', label: 'You found', options: [['loss', 'It was lost'], ['theft', 'It was stolen'], ['error', 'The records were wrong']] }, { name: 'reason', label: 'What you found out' }, { name: 'dea', label: 'The DEA was told in writing on', kind: 'date', optional: true }, { name: 'form', label: 'Form 106 went in on', kind: 'date', optional: true }, at()],
  (f, id) => record(id, 'finding', f, { finding: f.finding, reason: f.reason, dea_told_on: f.dea, form_106_on: f.form, vials: [{ vial_id: vial }] }));
const wrong = of => form('This record is wrong', 'It stays in the log with your reason beside it, and no longer counts.', [{ name: 'reason', label: 'Why is it wrong?' }, at()], (f, id) => record(id, 'void', f, { of, reason: f.reason }));

async function life(id) {
  try {
    const v = await api(`/v1/vials/${encodeURIComponent(id)}?agency_id=${enc()}`), a = A();
    $('dialog').replaceChildren(h('div', {}, h('h2', { id: 'title' }, v.vial_id), h('dl', {}, [['Drug', itemName(v.item_id)], ['Lot', v.lot], ['Expires', day(v.expires_on)], ['State', words(v.status)], ['Place', placeName(v.place_id)], ['Given', v.given !== '0' && v.given], ['Wasted', v.wasted !== '0' && v.wasted], ['Left', v.status === 'open' && v.left], ['Trip', v.trip_id], ['Not found by the count of', v.not_found_at && when(v.not_found_at)]].filter(r => r[1]).map(r => [h('dt', {}, r[0]), h('dd', {}, r[1])])),
      h('h3', {}, 'What was written down, the newest first'), h('ul', {}, runs(v.records).reverse().map(run => run.length > 2 ? h('li', { class: 'rec' }, h('details', {}, h('summary', {}, `Counted ${run.length} times in ${placeName(run[0].place_id)}, ${when(run[0].at)} to ${when(run.at(-1).at)}`), h('ul', {}, run.toReversed().map(r => entry(r, a))))) : run.toReversed().map(r => entry(r, a)))),
      h('div', { class: 'row' }, b('Close', () => $('dialog').close()), v.status === 'missing' && a.may_manage && b('It is not coming back', () => finding(v.vial_id), true))));
    if (!$('dialog').open) $('dialog').showModal();
  } catch (e) { bad(e.message); }
}
// Counts of one place in a row are one line, so that what happened stands out.
const runs = list => list.reduce((out, r) => { const last = out.at(-1); if (r.type === 'count' && !r.taken_out_because && last?.[0].type === 'count' && !last[0].taken_out_because && last[0].place_id === r.place_id) last.push(r); else out.push([r]); return out; }, []);
const entry = (r, a) => h('li', { class: 'rec' }, h('div', { class: 'bar' }, r.taken_out_because ? h('span', {}, h('s', {}, line(r)), h('span', { class: 'meta' }, ' Taken out: ' + r.taken_out_because)) : h('span', {}, line(r)), !r.taken_out_because && a.may_manage && r.type !== 'finding' && h('button', { type: 'button', onclick: () => wrong(r.message_id), 'aria-label': 'This record is wrong: ' + line(r) }, 'Wrong?')));
const verbs = { receive: 'received', move: 'moved', count: 'counted', give: 'given', waste: 'wasted', send: 'sent away', finding: 'looked into' };
const line = r => `${when(r.at)}: ${verbs[r.type]}${r.amount ? ' ' + r.amount : ''}${r.place_id ? (r.type === 'move' ? ` from ${placeName(r.place_id)} to ${placeName(r.to_place_id)}` : `, ${placeName(r.place_id)}`) : ''}${r.trip_id ? ', trip ' + r.trip_id : ''}, ${r.by}${r.witness ? ', watched by ' + r.witness : ''}${r.words ? '. ' + r.words : ''}`;

function inspection() {
  const r = A().places.filter(p => p.kind === 'registered'), from = h('input', { type: 'date' }), to = h('input', { type: 'date' }), place = h('select', {}, r.map(p => h('option', { value: p.place_id }, p.name)));
  to.value = today(); from.value = (y => `${y}-${today().slice(5)}`)(+today().slice(0, 4) - 2).replace('-02-29', '-02-28');
  const link = (label, more) => h('a', { href: '#', onclick: e => { e.preventDefault(); window.open(`/v1/inspection?agency_id=${enc()}&place_id=${encodeURIComponent(place.value)}&from=${from.value}&to=${to.value}&${more}`, '_blank', 'noopener'); } }, label);
  $('dialog').replaceChildren(h('div', {}, h('h2', { id: 'title' }, 'For an inspector'), h('label', {}, 'Registered place', place), h('label', {}, 'From', from), h('label', {}, 'To', to), h('p', {}, link('All records to print', 'format=pdf')), h('p', {}, 'For a spreadsheet: ', [['doses', 'Doses and waste'], ['received', 'Received'], ['moved', 'Moved'], ['sent', 'Sent away'], ['missing', 'Thefts and losses'], ['taken_out', 'Taken out']].map((t, i) => [i ? ', ' : '', link(t[1], 'format=csv&table=' + t[0])])), h('div', { class: 'row' }, b('Close', () => $('dialog').close(), true))));
  $('dialog').showModal();
}

const byRecord = ['missing', 'left_over', 'never_received', 'too_much'], byTime = ['not_counted', 'expired', 'expires_soon', 'registration', 'inventory'];
const question = q => h('li', { class: 'q' }, h('p', {}, q.text), h('div', {}, q.due_on && h('span', { class: q.due_on <= today() ? 'due' : 'meta' }, `By ${day(q.due_on)} `), q.vial_id && b('Look at it', () => life(q.vial_id), true), q.kind === 'not_counted' && b('Count now', () => { here = q.subject; does.count(); }, true),
  A().may_manage && !byRecord.includes(q.kind) && !byTime.includes(q.kind) && b('Settled', () => form('Settle this', q.text, [{ name: 'note', label: 'What did you find out or do?' }], f => api(`/v1/questions/${q.question_id}/close`, { agency_id: A().agency_id, by: A().people.find(p => p.person_id === $('by').value)?.name || '', note: f.note })))));
const table = (head, rows, none) => rows.length ? h('div', { class: 'scroll', tabindex: '0', role: 'region', 'aria-label': 'Table with ' + head.map(x => x.replace('#', '')).filter(Boolean).join(', ') }, h('table', {}, h('thead', {}, h('tr', {}, head.map(x => h('th', { class: x[0] === '#' && 'n' }, x.replace('#', ''))))), h('tbody', {}, rows))) : h('p', { class: 'none' }, none);
const n = x => h('td', { class: 'n' }, x), t = (...x) => h('td', {}, ...x);
const bad = m => { $('state').className = 'bad'; $('state').textContent = m; };

let state = '';
async function load() {
  try {
    const a = A(), [qs, st, inv] = await Promise.all([api('/v1/questions?agency_id=' + enc()), api('/v1/stock?agency_id=' + enc()), a.may_manage ? api('/v1/inventories?agency_id=' + enc()) : { inventories: [] }]);
    const sig = JSON.stringify([a.agency_id, qs, st, inv]);
    if (sig === shown || $('dialog').open || shown && $('main').contains(document.activeElement) && document.activeElement.tagName === 'INPUT') return;
    shown = sig;
    const find = h('input', { size: 16, autocapitalize: 'characters' }), byPlace = Object.groupBy(st.stock, s => s.place_id);
    $('main').replaceChildren(...[
      a.may_handle && h('nav', { 'aria-label': 'Write down' }, b('Count', does.count, true), b('Dose given', does.give), b('Waste', does.waste), b('Move', does.move), b('Receive', does.receive), a.may_manage && b('Send away', does.send)),
      h('form', { class: 'bar', onsubmit: e => { e.preventDefault(); if (find.value.trim()) life(find.value.trim()); } }, h('label', {}, 'What happened to ', find, ' ', h('button', {}, 'Look'))),
      h('h2', {}, `Waiting for a person (${qs.questions.length})`), qs.questions.length ? h('ul', {}, qs.questions.slice(0, 60).map(question), qs.questions.length > 60 && h('li', { class: 'meta' }, `And ${qs.questions.length - 60} more.`)) : h('p', { class: 'none' }, 'Nothing.'),
      h('h2', {}, 'What lies where'), ...a.places.filter(p => byPlace[p.place_id]).map(p => [h('h3', {}, p.name, h('span', { class: 'meta' }, ` Last count: ${when(byPlace[p.place_id][0].counted_at)}`)), table(['Drug', '#Containers', '#Open', 'Next expires'], byPlace[p.place_id].map(s => h('tr', {}, t(itemName(s.item_id)), n(s.containers), n(s.open_containers || ''), h('td', { class: s.next_expires_on < today() && 'late' }, day(s.next_expires_on)))))]).flat(),
      st.stock.length === 0 && h('p', { class: 'none' }, 'Nothing has been received yet.'),
      a.may_manage && h('h2', {}, 'For the DEA'), a.may_manage && h('nav', {}, b('Records for an inspector', inspection), b('Take an inventory', does.inventory)), a.may_manage && table(['Inventory', 'Counted at', 'By', ''], inv.inventories.map(v => h('tr', {}, t(day(v.date)), t(v.hour), t(v.made_by), t(h('a', { href: `/v1/inventories/${v.date}/document?agency_id=${enc()}`, target: '_blank', rel: 'noopener' }, 'Open')))), 'No inventory yet.'),
    ].filter(Boolean));
    if ($('state').className === 'bad') { $('state').className = ''; $('state').textContent = state; }
  } catch (e) { bad('Not getting updates: ' + e.message); }
}
function who() {
  const a = A(); $('by').replaceChildren(h('option', { value: '' }, ''), ...a.people.map(p => h('option', { value: p.person_id }, p.name)));
  let was = a.you; if (!was && !signed) try { was = localStorage.getItem('drugs-person') || ''; } catch { /* private window */ }
  $('by').value = was; $('by').disabled = signed;
}
$('by').onchange = () => { try { localStorage.setItem('drugs-person', $('by').value); } catch { /* same */ } };
const a = await api('/v1/agencies').catch(e => bad(e.message));
if (a) {
  agencies = a.agencies; signed = a.signed;
  $('agency').append(...agencies.map(x => h('option', { value: x.agency_id }, x.name)));
  $('agency').onchange = () => { shown = ''; who(); load(); };
  state = 'Made-up data only.' + (a.charts ? '' : ' The charting part is not connected, so doses are not held against charts.') + (a.trial ? ' This is a trial on a copy.' : '');
  $('state').textContent = state;
  if (agencies.length) { who(); load(); setInterval(load, 5000); } else $('main').append(h('p', { class: 'none' }, 'There is no agency you may look at.'));
}
