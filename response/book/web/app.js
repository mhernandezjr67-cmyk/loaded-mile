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
const count = (n, one, many) => `${n.toLocaleString('en-US')} ${n === 1 ? one : many || one + 's'}`;
const share = n => `${Math.floor(n / 100)}.${String(n % 100).padStart(2, '0')}%`;
const money = c => (c / 100).toLocaleString('en-US', { style: 'currency', currency: 'USD' });
const when = s => new Date(s).toLocaleString('en-US', { month: 'short', day: 'numeric', year: 'numeric', hour: 'numeric', minute: '2-digit' });
const day = s => new Date(s + 'T12:00:00').toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
const states = { on_time: 'On time', late: 'Late', unclear: 'Not clear', left_out: 'Left out', running: 'Under way', outside: 'Not in the contract' };
let all = [], period = '', filter = 'late', month, shown = '';
try { $('by').value = localStorage.getItem('response-name') || ''; } catch { /* private window */ }
$('by').onchange = () => { try { localStorage.setItem('response-name', $('by').value); } catch { /* same */ } };
const by = () => $('by').value.trim();
const at = () => { const [agency_id, contract_id] = $('contract').value.split('|'); return { agency_id, contract_id }; };
const C = () => { const a = at(); return all.find(x => x.agency_id === a.agency_id).contracts.find(c => c.contract_id === a.contract_id); };
const link = more => new URLSearchParams({ ...at(), ...more });
const name = p => { const [y, m] = p.split('-'); return m[0] === 'Q' ? `Quarter ${m[1]} of ${y}` : new Date(+y, m - 1, 15).toLocaleDateString('en-US', { month: 'long', year: 'numeric' }); };
const move = (p, n) => { const [y, m] = p.split('-'); if (m[0] === 'Q') { const q = +y * 4 + +m[1] - 1 + n; return `${Math.floor(q / 4)}-Q${q % 4 + 1}`; } const k = +y * 12 + +m - 1 + n; return `${Math.floor(k / 12)}-${String(k % 12 + 1).padStart(2, '0')}`; };
const b = (label, onclick, go) => h('button', { type: 'button', onclick, class: go && 'go' }, label);

// A form. The number of the message is made when it opens, so a second press after a lost answer changes nothing.
function form(title, text, fields, submit, label) {
  const err = h('p', { class: 'err', role: 'alert' }), box = {}, id = crypto.randomUUID();
  const f = h('form', { onsubmit: async e => {
    e.preventDefault(); err.textContent = '';
    if (!by()) { err.textContent = 'Enter your name at the top of the page first.'; return; }
    const go = f.querySelector('button.go'); go.disabled = true;
    try { const note = await submit(Object.fromEntries(Object.entries(box).map(([k, x]) => [k, x.type === 'file' ? x.files[0] : x.value.trim()])), id); $('dialog').close(); shown = ''; await load(); if (typeof note === 'string') say(note); } catch (x) { err.textContent = x.message; }
    go.disabled = false;
  } }, h('h2', { id: 'title' }, title), text && h('p', {}, text), fields.map(x => {
    const p = { required: !x.optional, name: x.name };
    box[x.name] = x.options ? h('select', p, x.options.map(o => h('option', { value: o[0], selected: o[0] === x.value }, o[1]))) : x.long ? h('textarea', { ...p, rows: 3 }) : h('input', { ...p, type: x.type || 'text', value: x.value, placeholder: x.placeholder, accept: x.accept });
    return h('label', {}, x.label, x.hint && h('span', { class: 'hint' }, x.hint), box[x.name]);
  }), err, h('div', { class: 'row' }, b('Cancel', () => $('dialog').close()), h('button', { class: 'go' }, label || 'Save')));
  $('dialog').replaceChildren(f); if (!$('dialog').open) $('dialog').showModal();
  (f.querySelector('input,select,textarea') || f.querySelector('button.go')).focus();
}
let words = '';
function say(s) { $('state').className = ''; $('state').textContent = s || words; }

const upload = () => form('Add a file with calls', "The city's spreadsheet (CSV), with one row for each call or each unit. The same file twice changes nothing.", [{ name: 'file', label: 'File', type: 'file', accept: '.csv,.txt' }], async f => {
  const r = await fetch('/v1/calls?' + link({ by: by() }), { method: 'POST', headers: { 'X-File-Name': enc(f.file.name) }, body: f.file });
  const out = await r.json(); if (!r.ok) throw new Error(out.message);
  if (out.refused.length) throw new Error(`${count(out.new, 'new call')}, ${out.changed} changed. ${count(out.refused.length, 'row')} not taken: ${out.refused.slice(0, 5).map(x => `row ${x.row} (${x.call_id || 'no number'}): ${x.why}`).join(' ')}`);
  return `${count(out.new, 'new call')}, ${out.changed} changed, ${out.same} as before.`;
}, 'Add');
const ask = r => form(`Ask the city about call ${r.call_id}`, `Late by ${r.late_by}. The last day to ask is ${day(r.ask_by)}. This writes down what you asked. Send it to the city yourself.`, [
  { name: 'cause', label: 'Cause that the contract knows', options: (C().exemptions.causes || []).map(x => [x, x]), hint: C().exemptions.never_a_cause ? 'Never a cause: ' + C().exemptions.never_a_cause.join(', ').toLowerCase() + '.' : '' }, { name: 'words', label: 'What happened', long: true },
  { name: 'pause', label: 'The clock only stood still', optional: true, placeholder: '4:00', hint: 'Such as a train across the only road. Leave it empty to ask that the call is not counted.' }],
  (f, id) => api('/v1/exemptions', { message_id: id, ...at(), call_id: r.call_id, ...f, by: by() }));
const reply = x => form("The city's answer", `${x.cause}: ${x.words}`, [{ name: 'granted', label: 'What did the city say?', options: [['', 'Choose'], ['yes', 'Granted'], ['no', 'Refused']] }, { name: 'who', label: 'Who at the city decided' }, { name: 'on', label: 'On which day', type: 'date' }, { name: 'words', label: 'In their words', long: true, optional: true }],
  f => api(`/v1/exemptions/${enc(x.exemption_id)}/answer`, { ...at(), granted: f.granted === 'yes', who: f.who, on: f.on, words: f.words, by: by() }));
const fix = l => form(`Correct call ${l.call.call_id}`, 'What the file said stays on record, beside your correction and the proof for it. The report lists it.', [
  { name: 'field', label: 'What is wrong?', options: [['arrived', 'Arrival'], ['received', 'Call came in'], ['complete', 'Address and complaint known'], ['dispatched', 'Ambulance sent'], ['cancelled', 'Cancelled'], ['category', 'Category'], ['zone', 'Zone']] },
  { name: 'value', label: 'What is right?', hint: `A time such as 2026-12-31 14:05:09. A category: ${C().categories.map(x => x.code).join(', ')}. A zone: ${C().zones.map(x => x.zone_id).join(', ')}.` }, { name: 'proof', label: 'What proves it?', hint: "Such as the vehicle's position record." }],
  (f, id) => api('/v1/corrections', { message_id: id, ...at(), call_id: l.call.call_id, ...f, by: by() }));
const span = (a, z) => { const s = Math.max(0, Math.round((new Date(z) - new Date(a)) / 1000)); return `${Math.floor(s / 60)} minutes ${s % 60} seconds`; };
const settle = l => { const k = { received: 'received', complete: 'complete', dispatched: 'dispatched' }[C().clock_from], end = m => m.arrived || m.cancelled; form(`Which is right for call ${l.call.call_id}?`, l.doubt, [{ name: 'value', label: 'It took', options: [['', 'Choose'], ['short', span(l.or_shorter[k], end(l.or_shorter))], ['long', span(l.times[k], end(l.times))]] }, { name: 'proof', label: 'What proves it?', hint: 'Such as the radio record.' }],
  (f, id) => api('/v1/corrections', { message_id: id, ...at(), call_id: l.call.call_id, field: 'times', ...f, by: by() })); };

async function open(id) {
  let l; try { l = await api(`/v1/calls/${enc(id)}?` + link()); } catch (x) { say(x.message); return; }
  const r = l.call, may = all.find(x => x.agency_id === at().agency_id).may_work, clock = t => t && t.slice(0, 19).replace('T', ' '), waits = r.asked.find(x => x.granted == null);
  $('dialog').replaceChildren(h('div', {}, h('h2', { id: 'title' }, `Call ${id}`), h('p', {}, h('b', { class: r.state === 'late' || r.state === 'unclear' ? 'missed' : '' }, states[r.state]), r.took && `: ${r.took} for ${r.limit}`, r.never_over && ', longer than the contract ever allows', r.why && '. ' + r.why),
    h('dl', {}, [['Line', r.line >= 0 ? C().line_names[r.line] : 'Not known'], ['Came in as', r.category_at_first], ...l.changes.map(x => ['Changed to ' + x.to, new Date(x.at).toLocaleTimeString('en-US', { timeZone: C().time_zone })]), ['Zone', r.zone], ['Call came in', clock(l.times.received)], ['Address known', clock(l.times.complete)], ['Ambulance sent', clock(l.times.dispatched)], ['Arrived', clock(l.times.arrived)], ['Cancelled', clock(l.times.cancelled)], ['Unit', r.unit]].filter(x => x[1]).map(x => [h('dt', {}, x[0]), h('dd', {}, x[1])])),
    r.asked.length > 0 && [h('h3', {}, 'Asked the city'), r.asked.map(x => h('p', {}, `${x.cause}${x.pause_seconds ? `, clock stopped for ${Math.floor(x.pause_seconds / 60)}:${String(x.pause_seconds % 60).padStart(2, '0')}` : ''}: ${x.words} `, h('span', { class: 'meta' }, `${x.asked_by}, ${when(x.asked_at)}. `), x.granted == null ? 'No answer yet.' : `${x.granted ? 'Granted' : 'Refused'} by ${x.who} on ${day(x.on)}. ${x.answer || ''}`))],
    l.corrections.length > 0 && [h('h3', {}, 'Corrected by hand'), l.corrections.map(x => h('p', {}, `${x.field}: ${x.value || 'nothing'} instead of ${x.was || 'nothing'}. ${x.proof} `, h('span', { class: 'meta' }, `${x.by}, ${when(x.at)}`)))],
    h('h3', {}, 'Where it comes from'), l.versions.map(v => h('p', { class: 'meta' }, `${v.source}, added by ${v.by}, ${when(v.at)}`)),
    h('div', { class: 'row' }, b('Close', () => $('dialog').close()), may && [b('Correct it', () => fix(l)), l.or_shorter && b('Say which is right', () => settle(l), true), waits ? b("Write down the city's answer", () => reply(waits), true) : r.state === 'late' && b('Ask the city', () => ask(r), true)])));
  if (!$('dialog').open) $('dialog').showModal();
}

function line(l, i, m) {
  const g = m.if_granted?.lines[i], none = !l.judged_calls;
  return h('section', { class: 'card' }, h('h3', {}, l.name), h('div', { class: 'meta' }, `Within ${l.within}`), h('p', { class: 'share' }, none ? 'No calls' : share(l.percent_hundredths), !none && h('small', { class: l.passed ? 'met' : 'missed' }, l.passed ? (m.ended ? 'Met' : 'Met so far') : m.ended ? 'Missed' : 'Missed so far')),
    !none && h('div', { class: 'meter', 'aria-hidden': 'true' }, h('i'), h('b')), h('p', {}, `${count(l.calls, 'call')}, ${l.late} late${l.unclear ? `, ${l.unclear} not clear` : ''}${l.left_out ? `, ${l.left_out} left out` : ''}`),
    l.older_calls > 0 && h('p', {}, `Too few by themselves. Judged with ${count(l.older_calls, 'earlier call')}: ${l.judged_on_time} of ${l.judged_calls} on time.`),
    !m.ended && l.room > 0 && h('p', {}, `${count(l.room, 'more late call')} and it still passes.`), !m.ended && l.room === 0 && l.passed && !none && h('p', {}, 'One more late call and it is missed.'), !m.ended && l.need > 0 && h('p', {}, `${count(l.need, 'call')} on time in a row and it passes again.`),
    g && g.percent_hundredths !== l.percent_hundredths && h('p', {}, `${share(g.percent_hundredths)} if the city grants everything it was asked for.`), m.broken[i] && h('p', { class: 'late' }, m.broken[i] + (m.ended ? '' : ', if it ends like this')));
}

function body(m, calls) {
  const s = m.sum, c = C(), may = all.find(x => x.agency_id === at().agency_id).may_work, last = m.reports.at(-1);
  const cards = s.lines.map((l, i) => { const e = line(l, i, m), bar = e.querySelector('.meter'); if (bar) { bar.firstChild.style.width = l.percent_hundredths / 100 + '%'; bar.lastChild.style.left = m.percent + '%'; } return e; });
  return [h('div', { class: 'bar' }, h('h2', {}, name(s.period)), h('button', { type: 'button', 'aria-label': 'Earlier', onclick: () => go(move(s.period, -1)) }, '←'), h('button', { type: 'button', 'aria-label': 'Later', disabled: s.period >= c.period_now, onclick: () => go(move(s.period, 1)) }, '→'), may && b('Add a file with calls', upload)),
    h('p', { class: 'meta' }, `${m.name} asks for ${m.percent} of 100 calls on time, for each line by itself.${s.running ? ` ${count(s.running, 'call is', 'calls are')} under way.` : ''}${s.outside ? ` ${count(s.outside, 'call is', 'calls are')} from before or after the contract.` : ''}`),
    h('div', { class: 'lines' }, cards),
    h('h2', {}, 'To do'), m.todo.length ? h('ul', {}, m.todo.slice(0, 60).map(t => h('li', { class: 'q todo' }, h('div', {}, t.call_id && h('b', {}, t.call_id + ' '), t.text, t.by && h('div', { class: t.late ? 'late' : 'meta' }, `${t.late ? 'Was due' : 'Until'} ${day(t.by)}`)), t.call_id ? b('Open the call', () => open(t.call_id)) : may && (t.kind === 'send' ? b('I sent it', () => form('You sent the report', '', [{ name: 'how', label: 'How? For example: by mail to the contract officer' }], f => api(`/v1/reports/${enc(last.report_id)}/sent`, { ...at(), period: s.period, how: f.how, by: by() })), true) : b(t.kind === 'changed' ? 'Make a corrected report' : 'Make the report', () => form(t.kind === 'changed' ? 'Make a corrected report' : 'Make the report', 'A report never changes after it is made.', t.kind === 'changed' ? [{ name: 'note', label: 'Why is it corrected? The city will read this.' }] : [], (f, id) => api('/v1/reports', { message_id: id, ...at(), period: s.period, note: f.note || '', by: by() }), 'Make it'), true)))), m.todo.length > 60 && h('li', { class: 'none' }, `And ${m.todo.length - 60} more.`)) : h('p', { class: 'none' }, 'Nothing.'),
    h('h2', {}, m.ended ? 'What the contract takes for it' : 'What the contract would take if the period ended now'), s.damages.length ? h('div', { class: 'scroll', tabindex: '0', role: 'region', 'aria-label': 'Damages' }, h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Line'), h('th', {}, 'For'), h('th', { class: 'n' }, 'Times'), h('th', { class: 'n' }, 'Amount'))), h('tbody', {}, s.damages.map(x => h('tr', {}, h('td', {}, c.line_names[x.line]), h('td', {}, x.what), h('td', { class: 'n' }, x.count), h('td', { class: 'n' }, money(x.cents)))), h('tr', {}, h('td', {}, h('b', {}, s.damages_at_the_most ? 'All together, at the most the contract takes' : 'All together')), h('td'), h('td'), h('td', { class: 'n' }, h('b', {}, money(s.damages_cents))))))) : h('p', { class: 'none' }, 'Nothing.'), s.damages.length > 0 && h('p', { class: 'meta' }, 'Worked out from the figures in the contract. The city decides whether it asks for it.'),
    h('h2', {}, 'Calls'), h('div', { class: 'bar' }, [['late', 'Late'], ['unclear', 'Not clear'], ['left_out', 'Left out'], ['', 'All']].map(x => h('button', { type: 'button', 'aria-pressed': String(filter === x[0]), onclick: () => { filter = x[0]; shown = ''; load(); } }, x[1]))),
    calls.length ? h('div', { class: 'scroll', tabindex: '0', role: 'region', 'aria-label': 'Calls' }, h('table', {}, h('thead', {}, h('tr', {}, ['Call', 'Clock starts', 'Line'].map(x => h('th', {}, x)), h('th', { class: 'n' }, 'Took'), h('th', { class: 'n' }, 'Limit'), h('th', {}, 'Result'))), h('tbody', {}, calls.slice(0, 300).map(r => h('tr', {}, h('td', {}, b(r.call_id, () => open(r.call_id))), h('td', {}, r.start), h('td', {}, r.line >= 0 ? c.line_names[r.line] : 'Not known'), h('td', { class: 'n' }, r.took), h('td', { class: 'n' }, r.limit), h('td', {}, h('span', { class: r.state === 'late' || r.state === 'unclear' ? 'missed' : '' }, states[r.state]), r.late_by && ` by ${r.late_by}`, r.overload && r.state === 'late' && h('div', { class: 'meta' }, 'Many calls at once'), r.asked.length > 0 && h('div', { class: 'meta' }, r.asked.at(-1).granted == null ? 'The city was asked' : r.asked.at(-1).granted ? 'Granted' : 'Refused')))))), calls.length > 300 && h('p', { class: 'meta' }, `The first 300 of ${calls.length}. The report's spreadsheet has all of them.`)) : h('p', { class: 'none' }, 'None.'),
    h('h2', {}, 'Reports for the city'), m.reports.length ? h('ul', {}, m.reports.map(r => h('li', { class: 'q' }, h('p', {}, h('b', {}, `Report ${r.number}`), ` made by ${r.made_by}, ${when(r.made_at)}. ${r.sent_at ? `Sent by ${r.sent_by}, ${when(r.sent_at)}: ${r.sent_how}` : 'Not sent.'}`), r.note && r.number > 1 && h('p', {}, r.note), h('div', { class: 'bar' }, ['pdf', 'csv'].map(k => h('a', { class: 'button', target: '_blank', href: `/v1/reports/${enc(r.report_id)}/${k}?` + link() }, k === 'pdf' ? 'On paper (PDF)' : 'Every call (CSV)')))))) : h('p', { class: 'none' }, m.ended ? 'None yet.' : `Due on ${day(m.report_due)}.`),
    m.past.length > 0 && [h('h2', {}, 'Earlier'), h('div', { class: 'scroll', tabindex: '0', role: 'region', 'aria-label': 'Earlier periods' }, h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Period'), c.line_names.map(x => h('th', { class: 'n' }, x)))), h('tbody', {}, m.past.map(p => h('tr', {}, h('td', {}, name(p.period)), p.lines.map(l => h('td', { class: 'n' }, l.calls ? [share(l.percent_hundredths) + ' ', h('span', { class: l.passed ? 'met' : 'missed' }, l.passed ? 'met' : 'missed')] : 'no calls')))))))]];
}

function go(p) { period = p; shown = ''; load(); }
async function load() {
  try {
    if (!$('contract').value) return;
    const m = await api('/v1/period?' + link({ period })), calls = (await api('/v1/calls?' + link({ period: m.sum.period, state: filter }))).calls, sig = JSON.stringify([m, calls]);
    if (sig === shown || $('dialog').open) return;
    shown = sig; period = m.sum.period;
    $('main').replaceChildren(...body(m, calls).flat(5).filter(x => x != null && x !== false));
    if ($('state').className === 'bad') say();
  } catch (e) { $('state').className = 'bad'; $('state').textContent = 'Not getting updates: ' + e.message; }
}
try {
  const a = await api('/v1/contracts'); all = a.agencies;
  if (a.you) { $('by').value = a.you; $('by').readOnly = true; }
  $('contract').append(...all.flatMap(x => x.contracts.map(c => h('option', { value: x.agency_id + '|' + c.contract_id }, `${c.name} (${x.name})`))));
  $('contract').onchange = () => go('');
  words = 'Made-up data only.' + (all.some(x => x.dispatch?.trouble) ? ' ' + all.find(x => x.dispatch?.trouble).dispatch.trouble : ''); say();
  if (!all.some(x => x.contracts.length)) $('main').replaceChildren(h('p', {}, 'No contract is in the setup yet.'));
  await load(); setInterval(load, 15000);
} catch (e) { $('state').className = 'bad'; $('state').textContent = e.message; }
