const $ = id => document.getElementById(id), enc = encodeURIComponent;
const h = (tag, props = {}, ...kids) => {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) { if (v == null || v === false) continue; if (k.startsWith('on')) e.addEventListener(k.slice(2), v); else if (k === 'class') e.className = v; else e.setAttribute(k, v === true ? '' : v); }
  e.append(...kids.flat(5).filter(x => x != null && x !== false && x !== '')); return e;
};
const api = async (path, data) => {
  const r = await fetch(path, data && { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) });
  const out = await r.json(); if (!r.ok) throw new Error(out.message); return out;
};
const money = c => (c / 100).toLocaleString('en-US', { style: 'currency', currency: 'USD' });
const cents = s => { const n = s.replace(/[$,\s]/g, ''); if (!/^-?\d+(\.\d\d?)?$/.test(n)) throw new Error('Write the amount like 786.25.'); return Math.round(parseFloat(n) * 100); };
const zone = () => A().time_zone;
const when = s => new Date(s).toLocaleString('en-US', { timeZone: zone(), weekday: 'short', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
const day = s => new Date(s + 'T12:00:00').toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
// The agency's own clock, whatever the computer says.
const local = s => { const p = Object.fromEntries(new Intl.DateTimeFormat('en-CA', { timeZone: zone(), year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).formatToParts(new Date(s)).map(x => [x.type, x.value])); return `${p.year}-${p.month}-${p.day}T${p.hour}:${p.minute}`; };
const instant = s => { if (!s) return undefined; const want = Date.parse(s + ':00Z'); let t = want; for (let i = 0; i < 3; i++) t += want - Date.parse(local(t) + ':00Z'); return new Date(t).toISOString(); };
const today = () => local(Date.now()).slice(0, 10);
const stages = { asked: 'Asked for', quoted: 'Quoted', agreed: 'Agreed', over: 'Over', billed: 'Billed', paid: 'Paid', cancelled: 'Cancelled', declined: 'Nothing came of it' };
let all = [], every = false, shown = '', choices = null;
try { $('by').value = localStorage.getItem('events-name') || ''; } catch { /* private window */ }
$('by').onchange = () => { try { localStorage.setItem('events-name', $('by').value); } catch { /* same */ } };
const by = () => $('by').value.trim(), A = () => all.find(a => a.agency_id === $('agency').value), agency = () => $('agency').value;
const b = (label, onclick, go) => h('button', { type: 'button', onclick, class: go && 'go' }, label);
const order = (id, e, more) => api('/v1/orders', { message_id: id, agency_id: agency(), event_id: e?.event_id || '', by: by(), ...more });
const price = (e, id) => (e?.state.papers.find(p => p.number === e.state.agreed?.quote)?.prices || A().prices).find(p => p.price_id === id) || A().prices.find(p => p.price_id === id);
const units = e => e.state.facts.posts.flatMap(p => Array.from({ length: p.count }, (_, i) => ({ unit: `${p.post_id}/${i + 1}`, post: p })));

// A form. The number of the message is made when it opens, so a second press after a lost answer changes nothing.
function form(title, text, fields, submit, label) {
  const err = h('p', { class: 'err', role: 'alert' }), box = {}, id = crypto.randomUUID();
  const f = h('form', { onsubmit: async e => {
    e.preventDefault(); err.textContent = '';
    if (!by()) { err.textContent = 'Enter your name at the top of the page first.'; return; }
    const go = f.querySelector('button.go'); go.disabled = true;
    try { const note = await submit(Object.fromEntries(Object.entries(box).map(([k, x]) => [k, x.get ? x.get() : x.type === 'checkbox' ? x.checked : x.value.trim()])), id); $('dialog').close(); shown = ''; await load(); if (typeof note === 'string') say(note); } catch (x) { err.textContent = x.message; }
    go.disabled = false;
  } }, h('h2', { id: 'title' }, title), text && h('p', {}, text), fields.map(x => {
    if (x.el) { box[x.name] = { value: '', get: x.get }; return x.el; }
    const p = { required: !x.optional, name: x.name };
    box[x.name] = x.options ? h('select', p, x.options.map(o => h('option', { value: o[0], selected: o[0] === x.value }, o[1]))) : x.long ? h('textarea', { ...p, rows: 3 }) : h('input', { ...p, type: x.type || 'text', value: x.value, placeholder: x.placeholder, min: x.min, step: x.step, checked: x.checked });
    return h('label', { class: x.type === 'checkbox' && 'check' }, x.type === 'checkbox' && box[x.name], x.label, x.hint && h('span', { class: 'hint' }, x.hint), x.type !== 'checkbox' && box[x.name]);
  }), err, h('div', { class: 'row' }, b('Cancel', () => $('dialog').close()), h('button', { class: 'go' }, label || 'Save')));
  $('dialog').replaceChildren(f); if (!$('dialog').open) $('dialog').showModal();
  (f.querySelector('input,select,textarea') || f.querySelector('button.go')).focus();
}
let words = '';
function say(s) { $('state').className = ''; $('state').textContent = s || words; }

// The rows of a request: what stands by, how many, from when to when.
function rows(posts) {
  const box = h('div', { class: 'posts' }), list = [];
  const letter = () => { for (const c of 'ABCDEFGHIJKLMNOPQRSTUVWXYZ') if (!list.some(x => x.id === c)) return c; return 'Z' + list.length; };
  const add = p => {
    const r = { id: p?.post_id || letter() };
    r.price = h('select', {}, A().prices.map(k => h('option', { value: k.price_id, selected: k.price_id === p?.price_id }, `${k.name}, ${money(k.cents)} ${k.per === 'hour' ? 'an hour' : k.per === 'day' ? 'a day' : 'once'}`)));
    r.count = h('input', { type: 'number', min: 1, max: 50, value: p?.count || 1, required: true }); r.start = h('input', { type: 'datetime-local', value: p ? local(p.start) : '', required: true }); r.end = h('input', { type: 'datetime-local', value: p ? local(p.end) : '', required: true });
    r.start.onchange = () => { if (!r.end.value) r.end.value = r.start.value; };
    r.el = h('fieldset', {}, h('legend', {}, `Row ${r.id}`), h('label', {}, 'What', r.price), h('label', {}, 'How many', r.count), h('label', {}, 'From', r.start), h('label', {}, 'To', r.end), list.length > 0 && h('div', { class: 'row' }, b('Leave this row out', () => { list.splice(list.indexOf(r), 1); r.el.remove(); })));
    list.push(r); box.append(r.el);
  };
  (posts || [null]).forEach(add);
  return { name: 'posts', el: h('div', {}, h('h3', {}, 'What stands by'), box, h('div', { class: 'row' }, b('One more row', () => add()))), get: () => list.map(r => ({ post_id: r.id, price_id: r.price.value, count: +r.count.value, start: instant(r.start.value), end: instant(r.end.value) })) };
}
const request = e => {
  const f = e?.state.facts, t = f?.host;
  form(e ? 'Change the request' : 'A new event', e?.state.agreed ? 'The host has to agree again after a change.' : '', [{ name: 'name', label: 'Name of the event', value: f?.name }, { name: 'where', label: 'Where', value: f?.where },
    { name: 'people', label: 'People expected', type: 'number', min: 0, value: f?.people }, A().guides.length > 0 && { name: 'guide', label: 'Whose rule about ambulances holds there?', value: f?.guide, options: [['', 'None that we know'], ...A().guides.map(g => [g.place, `${g.place}: one for each ${g.one_for_each.toLocaleString('en-US')} people`])], optional: true },
    rows(f?.posts), { name: 'host', label: 'Who holds it', value: t?.name }, { name: 'contact', label: 'Whom to ask for', value: t?.contact, optional: true }, { name: 'phone', label: 'Telephone', type: 'tel', value: t?.phone, optional: true }, { name: 'email', label: 'Mail address', type: 'email', value: t?.email, optional: true }, { name: 'address', label: 'Address for the invoice', value: t?.address }, { name: 'nonprofit', label: 'It is a nonprofit, a school or a city', type: 'checkbox', checked: t?.nonprofit, optional: true }, { name: 'notes', label: 'Notes', long: true, value: f?.notes, optional: true }].filter(Boolean),
    (x, id) => order(id, e, { do: e ? 'change' : 'ask', facts: { name: x.name, where: x.where, guide: x.guide || '', people: +x.people, notes: x.notes, posts: x.posts, host: { name: x.host, contact: x.contact, phone: x.phone, email: x.email, address: x.address, nonprofit: x.nonprofit } } }));
};
const sure = (e, title, text, what, label, more = []) => form(title, text, more, (x, id) => order(id, e, { do: what, why: x.why || '' }), label);
const agree = e => form('The host agreed', 'Enter only what stands on the signed paper.', [{ name: 'who', label: 'Who signed for the host' }, { name: 'on', label: 'On which day', type: 'date', value: today() }, { name: 'proof', label: 'Where is the signed paper?', hint: 'Such as a folder or a file name.' }, { name: 'why', label: 'Only when the quote had run out: why does it still hold?', optional: true }],
  (x, id) => order(id, e, { do: 'agree', why: x.why, agreed: { quote: e.offer, who: x.who, on: x.on, proof: x.proof } }));
const cancel = e => form('Cancel the event', '', [{ name: 'by', label: 'Who cancelled?', options: [['', 'Choose'], ['host', 'The host'], ['agency', 'We did']] }, { name: 'at', label: 'When did they say so?', type: 'datetime-local', value: local(Date.now()) }, { name: 'why', label: 'Why?' }], (x, id) => order(id, e, { do: 'cancel', cancelled: { by: x.by, at: instant(x.at), why: x.why } }), 'Cancel the event');
async function hold(e, u) {
  try { choices = await api('/v1/dispatch?agency_id=' + enc(agency())); } catch (x) { say(x.message); return; }
  const crew = choices.staff.filter(x => x.kind !== 'dispatcher').map(x => [x.id, `${x.name} (${x.kind.toLowerCase()})`]);
  form(`Hold an ambulance for ${u.unit}`, `${when(u.post.start)} to ${when(u.post.end)}. Dispatch gives it no other rides. For an emergency a dispatcher can still take it.`, [{ name: 'v', label: 'Vehicle', options: [['', 'Choose'], ...choices.vehicles.map(x => [x.id, `${x.name} (${x.kind})`])] }, { name: 'c1', label: 'Crew', options: [['', 'Choose'], ...crew] }, { name: 'c2', label: 'And', options: [['', 'Nobody'], ...crew], optional: true }, { name: 'start', label: 'Shift from', type: 'datetime-local', value: local(u.post.start) }, { name: 'end', label: 'To', type: 'datetime-local', value: local(u.post.end) }, { name: 'd', label: 'Dispatcher', options: [['', 'Choose'], ...choices.staff.filter(x => x.kind === 'dispatcher').map(x => [x.id, x.name])] }],
    (x, id) => order(id, e, { do: 'hold', unit: u.unit, hold: { vehicle_id: x.v, crew: [x.c1, x.c2].filter(Boolean), dispatcher: x.d, start: instant(x.start), end: instant(x.end) } }), 'Hold it');
}
async function letGo(e, u) {
  try { choices = await api('/v1/dispatch?agency_id=' + enc(agency())); } catch (x) { say(x.message); return; }
  form(`Give back ${e.state.holds[u].vehicle}`, '', [{ name: 'd', label: 'Dispatcher', options: [['', 'Choose'], ...choices.staff.filter(x => x.kind === 'dispatcher').map(x => [x.id, x.name])] }, { name: 'why', label: 'Why?' }], (x, id) => order(id, e, { do: 'let_go', unit: u, why: x.why, hold: { vehicle_id: '', crew: [], dispatcher: x.d } }), 'Give it back');
}
const hours = (e, u) => { const w = e.state.worked[u.unit], a = w?.away[0]; form(`Hours of ${u.unit}`, 'From arrival at the event to release. A time away for an emergency is not charged.', [{ name: 'arrived', label: 'Arrived', type: 'datetime-local', value: local(w?.arrived || u.post.start) }, { name: 'released', label: 'Released', type: 'datetime-local', value: local(w?.released || u.post.end) }, { name: 'from', label: 'Had to leave at', type: 'datetime-local', value: a && local(a.from), optional: true }, { name: 'to', label: 'Back at', type: 'datetime-local', value: a && local(a.to), optional: true }, { name: 'why', label: 'Why did it leave?', value: a?.why, optional: true }, { name: 'note', label: 'Note', value: w?.note, optional: true }],
  (x, id) => order(id, e, { do: 'worked', unit: u.unit, worked: { arrived: instant(x.arrived), released: instant(x.released), note: x.note, away: x.from || x.to ? [{ from: instant(x.from || x.arrived), to: instant(x.to || x.released), why: x.why }] : [] } })); };
const pay = e => form('Money from the host', e.owed_cents > 0 ? `${money(e.owed_cents)} is open.` : e.owed_cents < 0 ? `${money(-e.owed_cents)} was paid too much. Write money that you give back with a minus.` : '', [{ name: 'cents', label: 'Amount in dollars', placeholder: '786.25' }, { name: 'on', label: 'On which day', type: 'date', value: today() }, { name: 'how', label: 'How', hint: 'Such as check 1042. Never a card number.' }], (x, id) => order(id, e, { do: 'pay', payment: { cents: cents(x.cents), on: x.on, how: x.how } }));

const said = { ask: 'Asked for', change: 'Request changed', quote: 'Quoted', agree: 'Agreed', decline: 'Nothing came of it', hold: 'Ambulance held', let_go: 'Ambulance given back', worked: 'Hours written down', cancel: 'Cancelled', invoice: 'Invoice made', credit: 'Invoice taken back', pay: 'Money' };
async function history(id) {
  let e; try { e = await api(`/v1/events/${enc(id)}?agency_id=${enc(agency())}`); } catch (x) { say(x.message); return; }
  $('dialog').replaceChildren(h('div', {}, h('h2', { id: 'title' }, `${e.state.facts.name}: what happened`), h('ul', {}, e.history.map(x => h('li', { class: 'q' }, h('b', {}, said[x.act.kind]), ' ', [x.act.unit, x.act.paper && `${x.act.paper.number}, ${money(x.act.paper.cents)}`, x.act.agreed && `by ${x.act.agreed.who} on ${day(x.act.agreed.on)} (${x.act.agreed.proof})`, x.act.hold && `${x.act.hold.vehicle}: ${x.act.hold.crew}`, x.act.payment && `${money(x.act.payment.cents)}, ${x.act.payment.how}`, x.act.cancelled && `by ${x.act.cancelled.by === 'host' ? 'the host' : 'us'}: ${x.act.cancelled.why}`, x.act.why].filter(Boolean).join('. '), h('div', { class: 'meta' }, `${x.by}, ${when(x.at)}`)))), h('div', { class: 'row' }, b('Close', () => $('dialog').close()))));
  $('dialog').showModal();
}

function card(e) {
  const s = e.state, f = s.facts, a = A(), w = a.may_work, m = a.may_bill, open = !['paid', 'cancelled', 'declined', 'billed'].includes(e.stage), bill = s.papers.filter(p => p.kind !== 'quote').at(-1)?.kind === 'invoice', done = new Set(e.todo.map(t => t.kind));
  return h('li', { class: 'q' }, h('h3', {}, f.name, h('span', { class: 'stage' }, stages[e.stage])), h('p', {}, `${f.where}. ${f.host.name}${f.host.contact ? ', ' + f.host.contact : ''}${f.host.phone ? ', ' + f.host.phone : ''}${f.host.email ? ', ' + f.host.email : ''}. ${f.people ? f.people.toLocaleString('en-US') + ' people.' : ''}`),
    e.todo.length > 0 && h('ul', { class: 'plain' }, e.todo.map(t => h('li', { class: t.late || t.kind === 'gone' || t.kind === 'too_few' ? 'late' : '' }, t.text, t.by && ` (${t.late ? 'was due' : 'until'} ${day(t.by)})`))),
    h('div', { class: 'scroll', tabindex: '0', role: 'region', 'aria-label': `What stands by at ${f.name}, ${e.event_id}` }, h('table', {}, h('thead', {}, h('tr', {}, ['Row', 'What', 'From', 'To', 'Ambulance', 'Really there'].map(x => h('th', {}, x)))), h('tbody', {}, units(e).map(u => { const k = price(e, u.post.price_id), d = s.holds[u.unit], x = s.worked[u.unit]; return h('tr', {}, h('td', {}, u.unit), h('td', {}, k?.name || u.post.price_id), h('td', {}, when(u.post.start)), h('td', {}, when(u.post.end)),
      h('td', {}, d ? [`${d.vehicle}, ${d.crew} `, w && b('Give back', () => letGo(e, u.unit))] : k?.ambulance && e.firm && open && a.dispatch && w && e.stage === 'agreed' ? b('Hold one', () => hold(e, u)) : ''), h('td', {}, x ? `${when(x.arrived)} to ${when(x.released)}${x.away.length ? `, away ${x.away.length === 1 ? 'once' : x.away.length + ' times'}` : ''} ` : '', w && e.stage === 'over' && b(x ? 'Correct' : 'Write down', () => hours(e, u)))); })))),
    s.papers.length > 0 && h('p', {}, 'Papers: ', s.papers.map(p => [h('a', { href: `/v1/papers/${enc(p.number)}?agency_id=${enc(agency())}`, target: '_blank' }, `${p.kind} ${p.number}`), ` ${money(p.cents)}  `])), (bill || s.payments.length > 0) && h('p', {}, `Paid ${money(s.payments.reduce((n, p) => n + p.cents, 0))}. `, bill && h('b', {}, e.owed_cents > 0 ? `${money(e.owed_cents)} open.` : 'Nothing open.')),
    h('div', { class: 'row' }, w && open && [b(e.offer || e.firm ? 'New quote' : 'Make a quote', () => sure(e, 'Make a quote', 'It takes the prices and terms of today, and never changes afterwards.', 'quote', 'Make it'), done.has('quote')), e.offer && b('The host agreed', () => agree(e), true), b('Change the request', () => request(e)), s.agreed ? !Object.keys(s.worked).length && b('Cancel', () => cancel(e)) : b('Nothing comes of it', () => sure(e, 'Nothing comes of it', '', 'decline', 'Close it', [{ name: 'why', label: 'Why?' }]))],
      m && [done.has('bill') && b('Make the invoice', () => sure(e, 'Make the invoice', 'It is worked out from the agreement and the hours, and never changes afterwards.', 'invoice', 'Make it', [{ name: 'why', label: 'A line for the host', optional: true }]), true), bill && b('Take the invoice back', () => sure(e, 'Take the invoice back', 'A credit takes back the whole invoice. After that the hours can be corrected and a new invoice made.', 'credit', 'Take it back', [{ name: 'why', label: 'Why? The host will read this.' }])), (s.agreed || s.payments.length > 0) && b('Money', () => pay(e), e.stage === 'billed')], b('What happened', () => history(e.event_id))));
}
async function load() {
  try {
    if (!agency()) return;
    const list = (await api(`/v1/events?agency_id=${enc(agency())}${every ? '&all=yes' : ''}`)).events, sig = JSON.stringify([agency(), every, list]);
    if (sig === shown || $('dialog').open) return;
    shown = sig;
    $('main').replaceChildren(h('div', { class: 'bar' }, h('h2', {}, 'Ambulances that stand by'), h('button', { type: 'button', 'aria-pressed': String(every), onclick: () => { every = !every; shown = ''; load(); } }, 'Finished ones too'), A().may_work ? b('New event', () => request(), true) : ''), list.length ? h('ul', {}, list.map(card)) : h('p', { class: 'none' }, 'Nothing is planned.'));
    if ($('state').className === 'bad') say();
  } catch (e) { $('state').className = 'bad'; $('state').textContent = 'Not getting updates: ' + e.message; }
}
try {
  const a = await api('/v1/agencies'); all = a.agencies;
  if (a.you) { $('by').value = a.you; $('by').readOnly = true; }
  $('agency').append(...all.map(x => h('option', { value: x.agency_id }, x.name))); $('agency').onchange = () => { shown = ''; load(); };
  words = 'Made-up data only. Nothing is sent to anybody.' + (all.some(x => !x.dispatch) ? ' Dispatch is not connected, so no ambulance can be held here.' : ''); say();
  await load(); setInterval(load, 15000);
} catch (e) { $('state').className = 'bad'; $('state').textContent = e.message; }
