const $ = id => document.getElementById(id);
const h = (tag, props = {}, ...kids) => {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) { if (v == null || v === false) continue; if (k.startsWith('on')) e.addEventListener(k.slice(2), v); else if (k === 'class') e.className = v; else e.setAttribute(k, v === true ? '' : v); }
  e.append(...kids.flat(5).filter(x => x != null && x !== false)); return e;
};
const enc = encodeURIComponent;
const api = async (path, data) => {
  const r = await fetch(path, data && { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) });
  const out = await r.json(); if (!r.ok) throw new Error(out.message); return out;
};
const words = s => s.replaceAll('_', ' '), big = s => s.charAt(0).toUpperCase() + s.slice(1);
const when = t => new Date(t).toLocaleString('en-US', { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
let old = false, tab = 'waiting', shown = '', trip = '', info = { kinds: [], printable: [] };
try { $('by').value = localStorage.getItem('packets-name') || ''; } catch { /* private window */ }
$('by').onchange = () => { try { localStorage.setItem('packets-name', $('by').value); } catch { /* same */ } };
const by = () => $('by').value.trim(), agency = () => $('agency').value;

function form(title, fields, submit, extra) {
  const err = h('p', { class: 'err', role: 'alert' }), box = {};
  const f = h('form', { onsubmit: async e => {
    e.preventDefault();
    if (!by()) { err.textContent = 'Enter your name at the top of the page first.'; return; }
    const go = f.querySelector('.go'); go.disabled = true;
    try { await submit(Object.fromEntries(Object.entries(box).map(([k, x]) => [k, x.kinds ? x.kinds() : x.type === 'file' ? x.files[0] : x.value.trim()]))); $('dialog').close(); shown = ''; await load(); } catch (x) { err.textContent = x.message; }
    go.disabled = false;
  } }, h('h2', { id: 'dialog-title' }, title), extra, fields.map(x => {
    if (x.kinds) {
      const all = x.kinds.map(k => h('input', { type: 'checkbox', value: k, checked: x.on?.includes(k) }));
      box[x.name] = { kinds: () => all.filter(c => c.checked).map(c => c.value) };
      return h('fieldset', {}, h('legend', {}, x.label), all.map(c => h('label', {}, c, ' ' + big(words(c.value)))));
    }
    box[x.name] = x.options ? h('select', {}, x.options.map((o, i) => h('option', { value: o, selected: o === x.value }, x.names?.[i] || big(words(o))))) : h(x.long ? 'textarea' : 'input', { type: x.type, value: x.value, required: x.required, rows: x.long && 3, accept: x.accept });
    return h('label', {}, x.label, box[x.name]);
  }), err, h('div', { class: 'row' }, h('button', { type: 'button', onclick: () => $('dialog').close() }, 'Close'), h('button', { class: 'go' }, 'Save')));
  $('dialog').replaceChildren(f); $('dialog').showModal();
}

function add(m) {
  form('Add a paper', [{ name: 'file', label: 'File (PDF, JPEG or PNG)', type: 'file', required: true, accept: '.pdf,.jpg,.jpeg,.png' }, !m.kind && { name: 'kind', label: 'What is it?', options: info.kinds },
    { name: 'date', label: 'Date that stands on the paper', type: 'date', required: true }, (!m.kind || m.kind === 'physician_certification') && { name: 'signer', label: 'Who signed it, as written on the paper', required: m.kind === 'physician_certification' }].filter(Boolean), async f => {
    const q = new URLSearchParams({ agency_id: agency(), trip_id: m.trip_id || '', kind: m.kind || f.kind, reference: m.trip_id ? '' : m.reference || '', date: f.date, signer: f.signer || '', by: by() });
    const r = await fetch('/documents?' + q, { method: 'POST', headers: { 'X-File-Name': enc(f.file.name) }, body: f.file });
    if (!r.ok) throw new Error((await r.json()).message);
    if (m.letter) await fetch('/enclosures', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(m.letter) }); // look again right away
  }, h('p', { class: 'meta' }, m.trip_id ? `For trip ${m.trip_id}. Make sure the paper is about this patient and this trip.` : `For ${m.reference}.`));
}

const paper = (kind, t) => info.printable.includes(kind) && t && h('a', { href: `/print/${kind}?agency_id=${enc(agency())}&trip_id=${enc(t)}`, target: '_blank' }, 'Open the paper');
const decide = (p, x) => api('/packets/' + enc(p.letter_id) + '/decide', { agency_id: agency(), by: by(), kinds: [], trip_id: '', doubt_id: '', ...x });
function card(p) {
  return h('li', { class: 'q' }, h('p', {}, h('b', {}, `${big(words(p.letter.kind))} for claim ${p.letter.claim_number}`), h('span', { class: 'meta' }, '  ' + p.letter_id)),
    p.missing.map(m => h('div', { class: 'need' }, m.kind ? h('p', {}, `Missing: ${words(m.kind)}${m.date ? ' of ' + m.date : ''}. ${m.why}`) : h('p', {}, m.why),
      m.kind ? h('button', { class: 'go', onclick: () => add({ ...m, letter: p.letter }) }, 'Add it') : h('button', { class: 'go', onclick: () => form('Which papers go with this letter?', [{ name: 'trip', label: 'Trip number', required: true }, { name: 'kinds', label: 'Papers', kinds: info.kinds }, { name: 'note', label: 'How do you know?', required: true }], f => decide(p, { action: 'choose', trip_id: f.trip, kinds: f.kinds, note: f.note })) }, 'Choose them'))),
    p.doubts.map(q => h('div', { class: 'need' }, h('p', {}, `${big(words(q.kind))}: ${q.text}`), q.quote && h('blockquote', {}, q.quote), h('p', {}, paper(q.kind, q.trip_id)),
      h('button', { onclick: () => form('You compared them', [{ name: 'note', label: 'What did you find?', long: true, required: true }], f => decide(p, { action: 'compared', doubt_id: q.doubt_id, note: f.note })) }, 'I compared them, it is right'))),
    h('details', {}, h('summary', {}, 'The letter'), h('pre', {}, p.letter.text)));
}

// Electronic attachments: what a payer asks for, the file that answers, and what the payer says about it.
const states = { made: 'Ready to upload', uploaded: 'Uploaded, no answer yet', arrived: 'Arrived', look: 'The payer has a remark', refused: 'Refused', dropped: 'Dropped' };
const bring = (title, path, note, tell) => form(title, [{ name: 'file', label: 'File from the payer', type: 'file', required: true }], async f => {
  const r = await fetch(`${path}?${new URLSearchParams({ agency_id: agency(), by: by() })}`, { method: 'POST', headers: { 'X-File-Name': enc(f.file.name) }, body: f.file });
  const out = await r.json(); if (!r.ok) throw new Error(out.message);
  $('state').textContent = tell(out);
}, h('p', { class: 'meta' }, note));
const news = (f, title, states, label) => () => form(title, [states.length > 1 && { name: 'state', label: 'What is it?', options: states }, { name: 'words', label, required: states[0] !== 'uploaded' }].filter(Boolean), x => api(`/attachments/${enc(f.attachment_id)}/news`, { agency_id: agency(), by: by(), state: x.state || states[0], words: x.words }));
const fileCard = f => h('div', { class: 'need' }, h('p', {}, h('b', {}, states[f.state]), ` - ${f.papers.map(p => `${p.title}, ${p.pages} ${p.pages === 1 ? 'page' : 'pages'}`).join('; ')}`),
  h('div', { class: 'meta' }, `File ${f.number} for claim ${f.claim_number}, made by ${f.made_by}, ${when(f.made_at)}`), f.papers.some(p => p.control_number) && h('p', {}, `Attachment control numbers for the claim (PWK06): ${f.papers.map(p => p.control_number).join(', ')}`),
  f.notes.map(n => h('p', {}, n)), f.news.map(n => h('p', { class: n.state === 'refused' || n.state === 'look' ? 'needs_person' : '' }, `${n.source === 'person' ? n.by : n.source}: ${n.words}`)),
  h('div', { class: 'row' }, h('a', { class: 'button', href: `/attachments/${enc(f.attachment_id)}/file?agency_id=${enc(agency())}`, download: f.attachment_id + '.x12' }, 'Download the file'),
    f.state === 'made' && [h('button', { class: 'go', onclick: news(f, 'You uploaded the file', ['uploaded'], 'Anything to add?') }, 'I uploaded it'), h('button', { onclick: news(f, 'Drop this file', ['dropped'], 'What is wrong with it?') }, 'Drop it')],
    ['uploaded', 'look', 'arrived'].includes(f.state) && h('button', { onclick: news(f, "What does the payer's website say?", ['arrived', 'refused'], 'What did you read there?') }, 'The payer told me')));

function answer(r) {
  const id = crypto.randomUUID(), wants = r.ask.wants;
  const fields = [{ name: 'trip', label: 'Trip number', required: true }];
  wants.forEach((w, i) => fields.push({ name: 'k' + i, label: `Papers for: ${asked(w)}`, kinds: info.kinds, on: w.kinds }, { name: 'n' + i, label: 'If there is none, why?' }));
  fields.push({ name: 'compared', label: 'Only when the program asks you to compare: what did you find?', long: true, value: '' });
  form('Answer the payer', fields, f => api(`/requests/${enc(r.request_id)}/answer`, { request_id: id, agency_id: agency(), by: by(), trip_id: f.trip, compared: f.compared, answers: wants.map((w, i) => ({ kinds: f['k' + i], none: f['n' + i] })) }), h('p', { class: 'meta' }, 'Send only what was asked for.'));
}
const asked = w => (w.name || `code ${w.code || '(none)'} (this program does not know it, look it up at loinc.org)`) + (w.more?.length ? `, narrowed down by ${w.more.join(' and ')}` : '') + (w.line ? `, for claim line ${w.line}` : '') + (w.words ? `. "${w.words}"` : '');
const left = n => n == null ? 'The file gives no last day.' : n < 0 ? `${-n} ${n === -1 ? 'day' : 'days'} late` : n === 0 ? 'Due today' : `${n} ${n === 1 ? 'day' : 'days'} left`;
function request(r) {
  const a = r.ask, busy = ['made', 'answered', 'look', 'closed'].includes(r.state);
  return h('li', { class: 'q' }, h('p', {}, h('b', {}, `${a.first_name} ${a.last_name}`), `, ${a.from || 'no day given'}, our claim ${a.claim_number || '(not given)'}`), h('p', { class: r.days_left != null && r.days_left < 6 && !busy ? 'needs_person' : '' }, h('b', {}, left(r.days_left)), a.due && ` (${a.due})`),
    h('ul', { class: 'plain' }, a.wants.map(w => h('li', {}, big(asked(w))))),
    h('div', { class: 'meta' }, `${a.payer_name || a.payer_id}, their claim ${a.payer_claim_number}${a.case_number ? ', case ' + a.case_number : ''}${a.contact ? '. ' + a.contact + (a.reach ? ', ' + a.reach : '') : ''}${a.address ? '. ' + a.address : ''}`), a.other && h('details', {}, h('summary', {}, 'Also in the file'), h('pre', {}, a.other.join('\n'))),
    r.files.map(fileCard), r.closed_at && h('p', {}, `Closed by ${r.closed_by}: ${r.closed_why}`),
    !busy && h('div', { class: 'row' }, h('button', { onclick: () => form('Close without a file', [{ name: 'why', label: 'Why? For example: sent by fax on December 30', required: true }], f => api(`/requests/${enc(r.request_id)}/close`, { agency_id: agency(), by: by(), why: f.why })) }, 'Close'), r.can_write ? h('button', { class: 'go', onclick: () => answer(r) }, 'Answer') : h('span', {}, 'The setup does not say how this payer takes files. Send the papers by fax or mail, then close this.')));
}
function withClaim() {
  const id = crypto.randomUUID(), payers = info.agencies.find(x => x.agency_id === agency())?.attachment_payers || [];
  if (!payers.length) { $('state').textContent = 'The setup names no payer that takes electronic papers from this agency.'; return; }
  form('Papers for a claim', [{ name: 'payer', label: 'Payer', options: payers.map(p => p.payer_id), names: payers.map(p => p.name) }, { name: 'claim', label: 'Our claim number', required: true }, { name: 'member', label: "The patient's member number", required: true }, { name: 'kinds', label: 'Papers', kinds: info.kinds }, { name: 'compared', label: 'Only when the program asks you to compare: what did you find?', long: true, value: '' }],
    f => api('/attachments', { request_id: id, agency_id: agency(), by: by(), trip_id: trip, payer_id: f.payer, claim_number: f.claim, member_id: f.member, kinds: f.kinds, compared: f.compared }), h('p', { class: 'meta' }, 'Only when the payer did not ask. The claim has to carry the control numbers that you get here.'));
}

async function load() {
  try {
    const a = enc(agency());
    let sig, body;
    if (tab === 'trip') {
      const t = enc(trip), docs = trip ? (await api(`/documents?agency_id=${a}&trip_id=${t}`)).documents : [], rel = trip ? (await api(`/releases?agency_id=${a}&trip_id=${t}`)).releases : [], files = trip ? (await api(`/attachments?agency_id=${a}&trip_id=${t}`)).attachments : [];
      sig = JSON.stringify([tab, a, trip, docs, rel, files]);
      body = () => [h('form', { onsubmit: e => { e.preventDefault(); trip = $('trip').value.trim(); shown = ''; load(); } }, h('label', {}, 'Trip number ', h('input', { id: 'trip', value: trip, required: true })), ' ', h('button', { class: 'go' }, 'Open')),
        trip && [h('h2', {}, 'Printed from the records'), h('p', {}, info.printable.map(k => [h('a', { href: `/print/${k}?agency_id=${a}&trip_id=${t}`, target: '_blank' }, big(words(k))), '   '])),
          h('h2', {}, 'Added by people'), docs.length ? h('ul', {}, docs.map(x => h('li', { class: 'q' }, h('p', {}, h('a', { href: `/documents/${x.document_id}/file?agency_id=${a}`, target: '_blank' }, x.title), ` of ${x.date}, ${x.pages} ${x.pages === 1 ? 'page' : 'pages'}`), h('div', { class: 'meta' }, x.removed_at ? `Taken out by ${x.removed_by}: ${x.removed_why}` : `Added by ${x.added_by}, ${when(x.added_at)}`), !x.removed_at && h('button', { onclick: () => form('Take this paper out', [{ name: 'why', label: 'Why?', required: true }], f => api(`/documents/${x.document_id}/remove`, { agency_id: agency(), by: by(), why: f.why })) }, 'Take it out')))) : h('p', { class: 'none' }, 'Nothing.'),
          h('button', { onclick: () => add({ trip_id: trip }) }, 'Add a paper'), ' ', h('button', { class: 'go', onclick: () => { const id = crypto.randomUUID(); form('Send records to a payer', [{ name: 'payer', label: 'Office Ally payer number', required: true }, { name: 'claim', label: 'Our claim number', required: true }, { name: 'theirs', label: "The payer's claim number" }, { name: 'kinds', label: 'Send only what was asked for', kinds: info.kinds }, { name: 'words', label: 'Words of the letter', long: true, value: '' }], f => api('/records', { request_id: id, agency_id: agency(), by: by(), trip_id: trip, office_ally_payer_id: f.payer, claim_number: f.claim, payer_claim_number: f.theirs, kinds: f.kinds, words: f.words })); } }, 'Send records'), ' ', h('button', { onclick: withClaim }, 'Make a file for a claim'),
          files.length > 0 && [h('h2', {}, 'Electronic files'), files.map(f => h('div', { class: 'card' }, fileCard(f)))],
          h('h2', {}, 'Handed over for sending'), rel.length ? h('ul', {}, rel.map(x => h('li', { class: 'q' }, h('p', {}, x.papers.join(', ')), h('div', { class: 'meta' }, `${big(words(x.purpose))} to payer ${x.office_ally_payer_id}, ${when(x.at)}, letter ${x.letter_id}`)))) : h('p', { class: 'none' }, 'Nothing.')]];
    } else if (tab === 'asks') {
      const list = (await api(`/requests?agency_id=${a}${old ? '&all=yes' : ''}`)).requests;
      sig = JSON.stringify([tab, a, old, list]);
      body = () => [h('div', { class: 'row start' }, h('button', { class: 'go', onclick: () => bring("Add a payer's request", '/requests', 'The file with the requests (X12 277), as the payer or the clearinghouse gives it.', o => `${o.found} ${o.found === 1 ? 'request' : 'requests'} in the file, ${o.new} new.`) }, 'Add a request file'),
        h('button', { onclick: () => bring("Add a payer's answer", '/replies', 'The answer to a file that you uploaded (TA1, 999 or 824).', o => o.replies.map(x => (x.attachment_id ? '' : 'No file here fits this answer. ') + x.words).join(' ')) }, 'Add an answer file'), h('button', { 'aria-pressed': String(old), onclick: () => { old = !old; shown = ''; load(); } }, 'Show finished ones too')),
        h('h2', {}, 'Papers that payers ask for'), list.length ? h('ul', {}, list.map(request)) : h('p', { class: 'none' }, 'Nothing.')];
    } else {
      const list = (await api(`/packets?agency_id=${a}&status=${tab}`)).packets;
      sig = JSON.stringify([tab, a, list]);
      body = () => tab === 'waiting' ? [h('h2', {}, 'Letters that wait for papers'), list.length ? h('ul', {}, list.map(card)) : h('p', { class: 'none' }, 'Nothing.')]
        : [h('h2', {}, 'Letters whose papers are bound'), list.length ? h('div', { class: 'scroll', tabindex: '0', role: 'region', 'aria-label': 'Letters' }, h('table', {}, h('thead', {}, h('tr', {}, ['Letter', 'Kind', 'Papers', 'Pages', 'Bound', 'Document'].map(x => h('th', {}, x)))), h('tbody', {}, list.map(p => h('tr', {}, h('td', {}, p.letter_id), h('td', {}, words(p.letter.kind)), h('td', {}, p.items.map(i => i.title).join(', ')), h('td', {}, p.pages), h('td', {}, when(p.made_at)), h('td', {}, h('a', { href: `/packets/${enc(p.letter_id)}/document?agency_id=${a}`, target: '_blank' }, 'Open'))))))) : h('p', { class: 'none' }, 'Nothing.')];
    }
    if (sig === shown || $('dialog').open) return;
    shown = sig;
    $('main').replaceChildren(...[body()].flat(5).filter(Boolean));
    if ($('state').className === 'bad') { $('state').className = ''; $('state').textContent = state; }
  } catch (e) { $('state').className = 'bad'; $('state').textContent = 'Not getting updates: ' + e.message; }
}
function go(t) { tab = t; shown = ''; for (const b of document.querySelectorAll('nav button')) b.setAttribute('aria-current', b.dataset.tab === t); load(); }
for (const b of document.querySelectorAll('nav button')) b.onclick = () => go(b.dataset.tab);
let state = '';
const a = await api('/agencies').catch(e => { $('state').className = 'bad'; $('state').textContent = e.message; });
if (a) {
  info = a; if (a.you) { $('by').value = a.you; $('by').readOnly = true; }
  $('agency').append(...a.agencies.map(x => h('option', { value: x.agency_id }, x.name)));
  $('agency').onchange = () => { shown = ''; load(); };
  const off = Object.entries(a.connected).filter(x => !x[1]).map(x => x[0]);
  $('state').textContent = state = 'Made-up data only.' + (off.length ? ` Not connected: ${off.join(', ')}.` : '');
  go('waiting'); setInterval(() => tab !== 'trip' && load(), 5000);
}
