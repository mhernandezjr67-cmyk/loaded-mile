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
const when = t => new Date(t).toLocaleString('en-US', { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
const words = s => s.replaceAll('_', ' ');
let agencies = [], shown = '';
try { $('by').value = localStorage.getItem('gateway-name') || ''; } catch { /* private window */ }
$('by').onchange = () => { try { localStorage.setItem('gateway-name', $('by').value); } catch { /* same */ } };

function ask(title, fields, submit) {
  const err = h('p', { class: 'err', role: 'alert' }), box = {};
  const form = h('form', { onsubmit: async e => {
    e.preventDefault();
    if (!$('by').value.trim()) { err.textContent = 'Enter your name at the top of the page first.'; return; }
    try { await submit(Object.fromEntries(Object.entries(box).map(([k, x]) => [k, x.value.trim()]))); $('dialog').close(); shown = ''; load(); } catch (x) { err.textContent = x.message; }
  } }, h('h2', {}, title), fields.map(f => { box[f.name] = f.options ? h('select', {}, f.options.map(o => h('option', { value: o[0] }, o[1]))) : h(f.long ? 'textarea' : 'input', { type: f.type, required: f.required, rows: f.long && 3 }); return h('label', {}, f.label, box[f.name]); }),
  err, h('div', { class: 'row' }, h('button', { type: 'button', onclick: () => $('dialog').close() }, 'Close'), h('button', { class: 'go' }, 'Save')));
  $('dialog').replaceChildren(form); $('dialog').showModal();
}
const by = () => $('by').value.trim();
function buttons(q) {
  const agency = agencies.find(a => a.agency_id === q.agency_id);
  if (q.kind === 'coverage' && q.trip_id) return [
    h('button', { class: 'go', onclick: () => ask('Enter the coverage', [{ name: 'payer', label: 'Insurance', options: agency.payers.map(p => [p.office_ally_payer_id, p.name]) }, { name: 'member', label: 'Member number', required: true }, { name: 'last', label: 'Last name, as the insurance has it', required: true }, { name: 'first', label: 'First name', required: true }, { name: 'birth', label: 'Birth date', type: 'date', required: true }, { name: 'sex', label: 'Sex', options: [['F', 'Female'], ['M', 'Male']] }, { name: 'note', label: 'How do you know?', long: true, required: true }],
      f => api('/eligibility/decisions', { agency_id: q.agency_id, trip_id: q.trip_id, by: by(), note: f.note, covers: [{ office_ally_payer_id: f.payer, member_id: f.member, last_name: f.last, first_name: f.first, birth_date: f.birth, sex: f.sex }] })) }, 'Enter the coverage'), ' ',
    h('button', { onclick: () => ask('The patient has no insurance', [{ name: 'note', label: 'How do you know?', long: true, required: true }], f => api('/eligibility/decisions', { agency_id: q.agency_id, trip_id: q.trip_id, by: by(), note: f.note, covers: [] })) }, 'No insurance')];
  if (q.kind === 'letter') {
    const id = q.subject.slice('letter:'.length);
    return [h('button', { class: 'go', onclick: () => ask('Send the letter', [{ name: 'fax', label: 'Fax number' }, { name: 'mail', label: 'Or an address, one line each', long: true }, { name: 'note', label: 'Where did you find it?', required: true }], f => api('/letters/' + encodeURIComponent(id) + '/resolve', { agency_id: q.agency_id, by: by(), action: 'send', note: f.note, fax: f.fax, mail: f.mail.split('\n').filter(Boolean) })) }, 'Send it'), ' ',
      h('button', { onclick: () => ask('Close without sending', [{ name: 'note', label: 'Why?', long: true, required: true }], f => api('/letters/' + encodeURIComponent(id) + '/resolve', { agency_id: q.agency_id, by: by(), action: 'close', note: f.note, fax: '', mail: [] })) }, 'Close without sending')];
  }
  if (q.kind === 'coverage') return null;
  return h('button', { onclick: () => ask('Settle this', [{ name: 'note', label: 'What did you do?', long: true, required: true }], f => api('/questions/' + q.question_id + '/close', { agency_id: q.agency_id, by: by(), note: f.note })) }, 'Settled');
}
const list = qs => qs.length ? h('ul', {}, qs.map(q => h('li', { class: 'q' }, h('p', {}, q.text), h('div', {}, h('span', { class: 'meta' }, (q.trip_id ? 'Trip ' + q.trip_id + ', ' : '') + when(q.opened_at) + ' '), buttons(q))))) : h('p', { class: 'none' }, 'Nothing.');

async function load() {
  try {
    const id = $('agency').value, enc = encodeURIComponent(id);
    const [mine, ours, letters, files] = await Promise.all([api('/questions?agency_id=' + enc), api('/questions?agency_id='), api('/letters?agency_id=' + enc), api('/bank/files')]);
    const sig = JSON.stringify([id, mine, ours, letters, files]);
    if (sig === shown || $('dialog').open) return;
    shown = sig;
    $('main').replaceChildren(h('h2', {}, 'Waiting for a person'), list(mine.questions), h('h2', {}, 'For the billing company'), list(ours.questions),
      h('h2', {}, 'Letters'), letters.letters.length ? h('div', { class: 'scroll' }, h('table', {}, h('thead', {}, h('tr', {}, ['Letter', 'Kind', 'State', 'By', 'Pages', 'Arrived', ''].map(x => h('th', {}, x)))), h('tbody', {}, letters.letters.map(l => h('tr', {}, h('td', {}, l.letter_id), h('td', {}, words(l.kind)), h('td', { class: l.status }, words(l.status)), h('td', {}, l.channel), h('td', {}, l.pages || ''), h('td', {}, l.delivered_at ? when(l.delivered_at) : ''), h('td', {}, l.pages > 0 && h('a', { href: `/letters/${encodeURIComponent(l.letter_id)}/document?agency_id=${enc}`, target: '_blank' }, 'Open'))))))) : h('p', { class: 'none' }, 'No letters yet.'),
      h('h2', {}, 'Bank files'), files.files.length ? h('div', { class: 'scroll' }, h('table', {}, h('thead', {}, h('tr', {}, ['File', 'Read', 'State', 'Lines', 'New'].map(x => h('th', {}, x)))), h('tbody', {}, files.files.map(f => h('tr', {}, h('td', {}, f.name), h('td', {}, when(f.read_at)), h('td', { class: f.status }, f.status, f.why && h('div', { class: 'meta' }, f.why)), h('td', {}, f.lines), h('td', {}, f.new_lines)))))) : h('p', { class: 'none' }, 'No bank files yet.'));
    if ($('state').className === 'bad') { $('state').className = ''; $('state').textContent = state; }
  } catch (e) { $('state').className = 'bad'; $('state').textContent = 'Not getting updates: ' + e.message; }
}
let state = '';
const a = await api('/agencies').catch(e => { $('state').className = 'bad'; $('state').textContent = e.message; });
if (a) {
  agencies = a.agencies;
  $('agency').append(...agencies.map(x => h('option', { value: x.agency_id }, x.name)));
  $('agency').onchange = () => { shown = ''; load(); };
  state = 'Test systems only. ' + (a.trial ? 'This is a trial on a copy: nothing is sent.' : [a.connected.payers ? '' : 'No payer is connected for coverage checks. ', a.connected.mail_and_fax ? '' : 'No mail and fax service is connected, so letters wait.'].join(''));
  $('state').textContent = state; load(); setInterval(load, 5000);
}
