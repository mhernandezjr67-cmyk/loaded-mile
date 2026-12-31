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
const usd = c => (c / 100).toLocaleString('en-US', { style: 'currency', currency: 'USD' });
const words = s => s.replaceAll('_', ' ');
const states = { held: 'Held', ready: 'Goes with the next file', placed: 'With them', stopping: 'Taken back, not confirmed', closed: 'Closed' };
let agencies = [], shown = '', filter = '', find = '';
try { $('by').value = localStorage.getItem('collections-name') || ''; } catch { /* private window */ }
$('by').onchange = () => { try { localStorage.setItem('collections-name', $('by').value); } catch { /* same */ } };
const agency = () => $('agency').value, enc = () => encodeURIComponent(agency()), by = () => $('by').value.trim();

function ask(title, text, fields, submit) {
  const err = h('p', { class: 'err', role: 'alert' }), box = {};
  const form = h('form', { onsubmit: async e => {
    e.preventDefault();
    if (!by()) { err.textContent = 'Enter your name at the top of the page first.'; return; }
    try { await submit(Object.fromEntries(Object.entries(box).map(([k, x]) => [k, x.value.trim()]))); $('dialog').close(); shown = ''; load(); } catch (x) { err.textContent = x.message; }
  } }, h('h2', { id: 'dialog-title' }, title), text && h('p', {}, text), fields.map(f => { box[f.name] = f.options ? h('select', {}, f.options.map(o => h('option', { value: o[0] }, o[1]))) : h('textarea', { required: true, rows: 3 }); return h('label', {}, f.label, box[f.name]); }),
  err, h('div', { class: 'row' }, h('button', { type: 'button', onclick: () => $('dialog').close() }, 'Close'), h('button', { class: 'go' }, 'Save')));
  $('dialog').replaceChildren(form); if (!$('dialog').open) $('dialog').showModal();
}
const decide = (ref, action, title, text, label, more = []) => () => ask(title, text, [...more, { name: 'note', label }], f => api(`/v1/accounts/${encodeURIComponent(ref)}/decide`, { agency_id: agency(), by: by(), action, note: f.note, collector_id: f.collector_id || '' }));
const b = (label, onclick, go) => h('button', { type: 'button', onclick, class: go && 'go' }, label);

function choices(x) {
  const mine = agencies.find(a => a.agency_id === agency()), out = [];
  if (x.disputed_on) out.push(b('The bill is right', decide(x.account_ref, 'bill_is_right', 'The bill is right', 'They go on collecting, and tell the patient what you write here.', 'What did you check?')), b('The bill is wrong', decide(x.account_ref, 'bill_is_wrong', 'The bill is wrong', 'They stop, and the debt comes back to billing.', 'What is wrong?')));
  if (x.status === 'held' && x.reasons.length && x.reasons.every(r => r.a_person_may_allow_it)) out.push(b('Send it anyway', decide(x.account_ref, 'allow', 'Send it anyway', x.reasons.map(r => r.text).join(' '), 'Why is it right to send it?')));
  if (['held', 'ready'].includes(x.status) && mine.collectors.length > 1) out.push(b('Choose a collection agency', decide(x.account_ref, 'collector', 'Choose a collection agency', '', 'Why this one?', [{ name: 'collector_id', label: 'Collection agency', options: mine.collectors.map(c => [c.collector_id, c.name]) }])));
  if (['held', 'ready'].includes(x.status)) out.push(b('Do not send it', decide(x.account_ref, 'recall', 'Do not send it', 'The debt stays with billing.', 'Why?')));
  if (x.status === 'placed') out.push(b('Take it back', decide(x.account_ref, 'recall', 'Take it back', 'They get told with the next file, within a minute.', 'Why?')));
  return out;
}

async function open(ref) {
  try {
    const x = await api(`/v1/accounts/${encodeURIComponent(ref)}?agency_id=${enc()}`), q = x.request;
    const rows = [['State', states[x.status] + (x.outcome ? ', ' + words(x.outcome) : '')], ['Collection agency', x.collector_id], ['Who owes it', `${x.name} (${q.bill_to})`], ['Trip', day(q.date_of_service)], ['Owed when asked', usd(q.amounts.owed_cents)], ['Approved', `${q.approved_by}, ${day(q.approved_on)}`], ['Statements', q.statements.map(day).join('; ')], ['Allowed by', x.allowed_by], ['With them since', day(x.placed_on)], ['They said they have it', day(x.accepted_on)], ['Taken back', x.stopped_on && `${day(x.stopped_on)}: ${words(x.stop_reason)}`], ['Closed', day(x.closed_on)], ['Dispute', x.disputed_on && `${day(x.disputed_on)}: ${x.dispute}`]];
    $('dialog').replaceChildren(h('div', {}, h('h2', { id: 'dialog-title' }, 'Trip ' + x.trip_id, ' ', h('span', { class: 'meta' }, x.account_ref)), h('dl', {}, rows.filter(r => r[1]).map(r => [h('dt', {}, r[0]), h('dd', {}, r[1])])),
      x.reasons.length > 0 && [h('h3', {}, 'Why it may not go'), h('ul', {}, x.reasons.map(r => h('li', { class: 'q' }, r.text, r.law && h('div', { class: 'meta' }, r.law))))],
      x.entries.length > 0 && [h('h3', {}, 'Money'), h('table', {}, h('tbody', {}, x.entries.map(e => h('tr', {}, h('td', {}, day(e.date)), h('td', {}, words(e.kind)), h('td', { class: 'n' }, usd(e.amount_cents)))), h('tr', {}, h('td', {}), h('td', {}, 'With them'), h('td', { class: 'n' }, usd(x.with_them_cents)))))],
      h('h3', {}, 'What happened'), h('ol', {}, x.steps.map(s => h('li', {}, `${day(s.at)}, ${s.by}: ${words(s.what)}`, s.words && h('span', { class: 'meta' }, ' ' + s.words)))),
      h('div', { class: 'row' }, b('Close', () => $('dialog').close()), choices(x))));
    if (!$('dialog').open) $('dialog').showModal();
  } catch (e) { $('state').className = 'bad'; $('state').textContent = e.message; }
}

const table = (head, rows, none) => rows.length ? h('div', { class: 'scroll', tabindex: '0', role: 'region', 'aria-label': 'Table with ' + head.map(x => x.replace('#', '')).filter(Boolean).join(', ') }, h('table', {}, h('thead', {}, h('tr', {}, head.map(x => h('th', { class: x[0] === '#' && 'n' }, x.replace('#', ''))))), h('tbody', {}, rows))) : h('p', { class: 'none' }, none);
const n = x => h('td', { class: 'n' }, x), t = (...x) => h('td', {}, ...x);

function question(q, late) {
  const ref = ['held', 'dispute', 'overpaid', 'no_answer', 'not_stopped'].includes(q.kind) && q.subject;
  return h('li', { class: 'q' }, h('p', {}, q.text), h('div', {}, q.due_on && h('span', { class: late ? 'due' : 'meta' }, `Answer by ${day(q.due_on)} `), ref && b('Look at it', () => open(ref), true),
    !['held', 'dispute'].includes(q.kind) && b('Settled', () => ask('Settle this', '', [{ name: 'note', label: 'What did you do?' }], f => api(`/v1/questions/${q.question_id}/close`, { agency_id: agency(), by: by(), note: f.note })))));
}

async function upload(e) {
  const file = e.target.files[0], c = $('from').value; if (!file) return;
  try {
    const r = await fetch(`/v1/files?agency_id=${enc()}&collector_id=${encodeURIComponent(c)}`, { method: 'POST', headers: { 'Content-Type': 'text/csv', 'X-File-Name': file.name.replace(/[^\x20-\x7e]/g, '_') }, body: file });
    const out = await r.json(); if (!r.ok) throw new Error(out.message);
    $('told').textContent = out.seen_before ? 'This file was read before. Nothing changed.' : out.status === 'refused' ? 'Not used: ' + out.why + '.' : `Read: ${out.lines} lines, ${usd(out.gross_cents)} collected.`;
  } catch (x) { $('told').textContent = x.message; }
  shown = ''; load();
}

let told = h('span', { id: 'told', class: 'meta', role: 'status' });
async function load() {
  try {
    const id = enc(), mine = agencies.find(a => a.agency_id === agency());
    const [qs, sum, acc, files] = await Promise.all([api('/v1/questions?agency_id=' + id), api('/v1/summary?agency_id=' + id), api(`/v1/accounts?agency_id=${id}&status=${filter}&trip_id=${encodeURIComponent(find)}`), api('/v1/files?agency_id=' + id)]);
    const sig = JSON.stringify([id, filter, find, qs, sum, acc, files]);
    if (sig === shown || $('dialog').open || shown && ['SELECT', 'INPUT'].includes(document.activeElement?.tagName) && $('main').contains(document.activeElement)) return;
    shown = sig;
    const soon = new Date(Date.now() + 5 * 864e5).toISOString().slice(0, 10), name = c => mine.collectors.find(x => x.collector_id === c)?.name || c;
    $('main').replaceChildren(h('h2', {}, `Waiting for a person (${qs.questions.length})`), qs.questions.length ? h('ul', {}, qs.questions.slice(0, 50).map(q => question(q, q.due_on && q.due_on <= soon)), qs.questions.length > 50 && h('li', { class: 'meta' }, `And ${qs.questions.length - 50} more.`)) : h('p', { class: 'none' }, 'Nothing.'),
      h('h2', {}, 'Collection agencies'), table(['Collection agency', '#Debts there', '#Owed there', '#Sent there ever', '#Collected', '#Their part', '#Reached the bank'], sum.collectors.map(c => h('tr', {}, t(name(c.collector_id), mine.collectors.find(x => x.collector_id === c.collector_id)?.may_get_nothing_new_because && h('div', { class: 'due' }, 'Gets nothing new')), n(c.debts_with_them), n(usd(c.with_them_cents)), n(usd(c.placed_cents)), n([usd(c.collected_cents), h('div', { class: 'meta' }, c.placed_cents ? (100 * c.collected_cents / c.placed_cents).toFixed(1) + '%' : '')]), n(usd(c.fee_cents)), n(usd(c.at_the_bank_cents)))), 'Nothing has gone out yet.'),
      h('div', { class: 'bar' }, h('h2', {}, 'Debts'), h('span', {}, h('label', {}, 'Trip ', h('input', { value: find, size: 18, onchange: e => { find = e.target.value.trim(); shown = ''; load(); } })), ' ', h('label', {}, 'Show ', h('select', { onchange: e => { filter = e.target.value; shown = ''; e.target.blur(); load(); } }, [['', 'All'], ...Object.entries(states)].map(s => h('option', { value: s[0], selected: s[0] === filter }, s[1])))))),
      table(['Trip', 'Who owes it', 'State', '#Asked for', '#With them', '#Collected', ''], acc.accounts.map(x => h('tr', {}, t(x.trip_id), t(x.name), h('td', { class: x.status }, x.disputed_on ? 'Disputed' : states[x.status], x.outcome && h('div', { class: 'meta' }, words(x.outcome))), n(usd(x.owed_cents)), n(usd(x.with_them_cents)), n(usd(x.collected_cents)), t(b('Open', () => open(x.account_ref))))), 'None.'), acc.accounts.length === 500 && h('p', { class: 'meta' }, 'The newest 500 are shown. Enter a trip number to find another.') || '',
      h('h2', {}, 'Files from them'), h('p', {}, h('label', {}, 'From ', h('select', { id: 'from' }, mine.collectors.map(c => h('option', { value: c.collector_id }, c.name)))), ' ', h('input', { type: 'file', accept: '.csv', 'aria-label': 'File', onchange: upload }), ' ', told),
      table(['File', 'From', 'Read', '#Collected', '#Their part', '#Sent', 'At the bank'], files.from_them.map(f => h('tr', {}, t(f.name, f.why && h('div', { class: 'refused' }, f.why)), t(name(f.collector_id)), h('td', { class: f.status }, f.status), n(usd(f.gross_cents)), n(usd(f.fee_cents)), n(usd(f.net_cents)), t(day(f.banked_on)))), 'None yet.'),
      h('h2', {}, 'Files to them'), table(['File', 'To', 'Made', '#Lines'], files.to_them.map(f => h('tr', {}, t(h('a', { href: `/v1/files/${encodeURIComponent(f.collector_id)}/${f.file_no}?agency_id=${id}` }, f.name)), t(name(f.collector_id)), t(day(f.date)), n(f.lines))), 'None yet.'));
    if ($('state').className === 'bad') { $('state').className = ''; $('state').textContent = state; }
  } catch (e) { $('state').className = 'bad'; $('state').textContent = 'Not getting updates: ' + e.message; }
}
let state = '';
const a = await api('/v1/agencies').catch(e => { $('state').className = 'bad'; $('state').textContent = e.message; });
if (a) {
  if (a.you) { $('by').value = a.you; $('by').readOnly = true; }
  agencies = a.agencies;
  $('agency').append(...agencies.map(x => h('option', { value: x.agency_id }, x.name)));
  $('agency').onchange = () => { shown = ''; load(); };
  state = 'Made-up data only. Files lie in a folder on this computer; nothing is sent to anybody.' + (a.trial ? ' This is a trial on a copy: no files are put out or taken in.' : '');
  $('state').textContent = state;
  if (agencies.length) { load(); setInterval(load, 5000); } else $('main').append(h('p', { class: 'none' }, 'There is no agency you may look at.'));
}
