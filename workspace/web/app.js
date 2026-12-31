import { List } from './list.js';

/* ---------- small helpers ---------- */
const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
const esc = v => String(v ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
/* Money stays whole cents until it is written. */
const money = c => { const a = Math.abs(c); return (c < 0 ? '-' : '') + '$' + Math.floor(a / 100).toLocaleString('en-US') + '.' + String(a % 100).padStart(2, '0'); };
const plural = (n, one, many = one + 's') => `${n.toLocaleString('en-US')} ${n === 1 ? one : many}`;
/* Dates are plain YYYY-MM-DD, read as UTC both ways so no time zone can shift a day. */
const DAY = 864e5, toDay = s => Date.parse(s + 'T00:00:00Z');
const addDays = (s, n) => new Date(toDay(s) + n * DAY).toISOString().slice(0, 10), daysTo = s => Math.round((toDay(s) - toDay(S.as_of)) / DAY);
const day = s => s ? new Date(toDay(s)).toLocaleDateString('en-US', { timeZone: 'UTC', month: 'short', day: 'numeric', ...(s.slice(0, 4) === S.as_of.slice(0, 4) ? {} : { year: 'numeric' }) }) : '';
const clock = at => { const [h, m] = at.slice(11, 16).split(':').map(Number); return `${day(at.slice(0, 10))}, ${h % 12 || 12}:${String(m).padStart(2, '0')} ${h < 12 ? 'AM' : 'PM'}`; };
const id16 = () => [...crypto.getRandomValues(new Uint8Array(12))].map(b => b.toString(16).padStart(2, '0')).join('');
const store = { get(k) { try { return localStorage.getItem('lm-' + k); } catch { return null; } }, set(k, v) { try { localStorage.setItem('lm-' + k, v); } catch { /* a private window still works */ } } };
const query = o => new URLSearchParams(Object.entries(o).filter(([, v]) => v !== '' && v != null)).toString();
/* A full stop only a screen reader hears, so a row reads as sentences. */
const dot = '<span class="sr">. </span>';
const key = k => `<kbd aria-hidden="true">${k}</kbd>`;

let S, me, keysOn = store.get('keys') !== 'off', view = {}, lastSeq = 0;
const agency = id => S.agencies.find(a => a.agency_id === id)?.name ?? id;
const person = id => id === 'autopilot' ? 'Autopilot' : id === me ? 'You' : S.users.find(u => u.user_id === id)?.name ?? id;
const queueOf = q => S.queues.find(x => x.queue === q);

async function api(path, body) {
  let r;
  try {
    r = await fetch(path, { method: body ? 'POST' : 'GET', headers: { 'X-User-Id': me ?? '', ...(body ? { 'Content-Type': 'application/json' } : {}) }, body: body && JSON.stringify(body) });
  } catch { throw new Error('The server is not answering. Nothing was changed.'); }
  const out = await r.json().catch(() => ({ error: 'The server gave an answer that cannot be read.' }));
  if (!r.ok) throw Object.assign(new Error(out.error), { code: r.status });
  return out;
}

/* ---------- telling the person ---------- */
let toastT, sayT;
function say(text) { clearTimeout(sayT); $('#say').textContent = ''; sayT = setTimeout(() => { $('#say').textContent = text; }, 40); }
function toast(text, undoes) {
  const t = $('#toast');
  t.innerHTML = `<span>${esc(text)}</span>${undoes ? '<button type="button" data-do="undo">Undo</button>' : ''}`;
  t.hidden = false; clearTimeout(toastT);
  toastT = setTimeout(() => { if (!t.contains(document.activeElement)) t.hidden = true; }, undoes ? 12000 : 7000);
}
function trouble(e) { toast(e.message); $('#alarm').textContent = ''; setTimeout(() => { $('#alarm').textContent = e.message; }, 40); const d = $('#dlgerr'); if (d) { d.textContent = e.message; d.hidden = false; } }

/* ---------- pieces used on more than one screen ---------- */
const tripHash = (a, t, record, quote) => `#/trip/${encodeURIComponent(a)}/${encodeURIComponent(t)}${record ? '?' + query({ record, quote }) : ''}`;
const AREA = { chart: 'the chart', claim: 'the claim', payments: 'the payments', papers: 'the papers', history: 'the history' };

function excerpt(text, quote) {
  const at = quote ? text.indexOf(quote) : -1;
  if (at < 0) return esc(text.length > 230 ? text.slice(0, 220).replace(/\s\S*$/, '') + ' …' : text);
  let a = Math.max(0, at - 90), b = Math.min(text.length, at + quote.length + 90);
  if (a) a = text.indexOf(' ', a) + 1 || a; if (a > at) a = at;
  if (b < text.length) b = Math.max(at + quote.length, text.lastIndexOf(' ', b));
  return (a ? '… ' : '') + esc(text.slice(a, at)) + '<mark>' + esc(quote) + '</mark>' + esc(text.slice(at + quote.length, b)) + (b < text.length ? ' …' : '');
}
const proofs = (list, a, t) => `<ul class="proofs" aria-label="Proof">${list.map(p => `<li><div class="h"><span>${esc(p.label)}${p.on ? ', ' + day(p.on) : ''}</span><a href="${esc(tripHash(a, t, p.record_id, p.quote))}">See it in ${AREA[p.area]}<span class="sr">: ${esc(p.label)}</span></a></div><blockquote>${excerpt(p.text, p.quote)}</blockquote></li>`).join('')}</ul>`;
const ruleLine = r => `<p class="rule"><b>The rule:</b> ${esc(r.text)} ${r.url ? `<a href="${esc(r.url)}" target="_blank" rel="noopener noreferrer">${esc(r.title)}<span class="sr"> (opens in a new tab)</span></a>` : `(${esc(r.title)})`}</p>`;
const answerList = (answers, bulk) => `<ol class="answers" aria-label="Answers">${answers.map((a, i) => `<li><button type="button" data-answer="${i}">${key(i + 1)}<span class="l">${esc(bulk && a.together || a.label)}</span>${i ? '<span></span>' : key('Enter')}<span class="x">${esc(a.next)}${a.wait_days && !/back to you|days/.test(a.next) ? ` It comes back in ${plural(a.wait_days, 'day')} if nothing arrives.` : ''}</span></button></li>`).join('')}</ol>`;
const notesHTML = l => l.map(n => `<div class="note"><b>${esc(person(n.user_id))}</b> <span class="mute small">${clock(n.at)}</span><br>${esc(n.text)}</div>`).join('');
const dueWords = d => { if (!d) return ''; const n = daysTo(d); return n < 0 ? `Was due ${day(d)}` : n === 0 ? 'Due today' : n === 1 ? 'Due tomorrow' : `Due ${day(d)}`; };

/* One item with its reason, proof and answers. The inbox and the trip page share it. */
function itemHTML(d, slim) {
  const s = d.state, open = s.state === 'open', i = d.item;
  const head = slim ? '' : `<div class="top"><div class="r"><h2 class="big" id="sheeth" tabindex="-1">${esc(d.title)}</h2><span class="big num">${money(d.amount_cents)}</span></div>
    <p><b>${esc(d.patient_name)}</b>, ${day(d.date_of_service)}, ${esc(agency(d.agency_id))}, ${esc(d.payer)}</p>
    <div class="acts"><a class="btn slim" href="${esc(tripHash(d.agency_id, d.trip_id))}" data-do="open">Open the trip ${key('o')}</a>
    <button type="button" class="btn slim" data-do="assign">${s.owner_id ? esc(person(s.owner_id)) + (s.owner_id === me ? ' have it' : ' has it') : 'Nobody has it'} ${key('g')}</button>
    <button type="button" class="btn slim" data-do="${open ? 'park' : 'unpark'}">${open ? 'Park' : 'Bring it back'} ${key('p')}</button>
    <button type="button" class="btn slim" data-do="note">Note ${key('n')}</button></div></div>`;
  const why = `<p class="why">${esc(i.why)}${i.due ? ` <b>${dueWords(i.due)}.</b> ${esc(i.due_why)}` : ''}</p>`;
  if (s.state === 'done' || !open) {
    const came = s.state === 'done' ? 'Answered' : s.state === 'parked' ? `Parked until ${day(s.until)}` : `Waiting, back on ${day(s.until)}`;
    return head + `<div class="why ok"><span class="st ${s.state}">${came}</span><br>${esc(person(s.by))}, ${clock(s.at)}: ${esc(s.says)}. ${esc(s.next)}</div>` + why + proofs(d.proof, d.agency_id, d.trip_id) + ruleLine(i.rule) + (slim ? '' : notesHTML(d.trip_notes)) + (s.state === 'done' ? '' : answerList(i.answers));
  }
  return slim ? [why + ruleLine(i.rule), answerList(i.answers)] : head + why + proofs(d.proof, d.agency_id, d.trip_id) + answerList(i.answers) + ruleLine(i.rule) + notesHTML(d.trip_notes);
}

/* ---------- changing things ---------- */
let busy = false, shownAt = 0;
async function change(body) {
  if (busy) return null;
  busy = true;
  try {
    const r = await api('/api/changes', { request_id: id16(), ...body });
    lastSeq = r.seq;
    const more = r.skipped.length ? ` ${plural(r.skipped.length, 'item')} did not change: ${r.skipped[0].why}` : '';
    toast(`${r.says}.${r.next ? ' ' + r.next : ''}${more}`.replace('..', '.'), true);
    await view.changed?.(r);
    return r;
  } catch (e) { trouble(e); if (e.code === 409) await view.changed?.(null); return null; } finally { busy = false; }
}
async function undo() {
  if (busy) return;
  busy = true;
  try {
    const r = await api('/api/undo', { request_id: id16() });
    lastSeq = r.seq;
    toast(r.says + '.' + (r.skipped.length ? ` ${plural(r.skipped.length, 'item')} stayed: ${r.skipped[0].why}` : ''));
    await view.changed?.(r, true);
  } catch (e) { trouble(e); } finally { busy = false; }
}

/* Answers one item. An answer that needs something typed opens a box first. */
function answer(n) {
  if (view.bulk?.()) return bulkAnswer(n);
  const d = view.item?.(), a = d?.item.answers[n];
  if (!a || d.state.state === 'done') return;
  if (performance.now() - shownAt < 250) return; /* nobody can have read it yet */
  if (!a.input) return change({ kind: 'answer', answer_id: a.answer_id, items: [{ item_id: d.item_id, version: d.state.version }] });
  const li = $(`[data-answer="${n}"]`).parentElement;
  if ($('form', li)) return $('input', li).focus();
  $$('.answers form').forEach(f => f.remove());
  li.insertAdjacentHTML('beforeend', `<form><label>${esc(a.input.label)}<input class="in" ${a.input.type === 'date' ? `type="date" max="${S.as_of}"` : 'type="text" maxlength="400"'} required autocomplete="off" aria-describedby="hint${n}"></label><button class="btn go">Save</button><span class="small mute" id="hint${n}">${esc(a.input.hint)}</span></form>`);
  const f = $('form', li);
  f.addEventListener('submit', ev => { ev.preventDefault(); change({ kind: 'answer', answer_id: a.answer_id, typed: $('input', f).value, items: [{ item_id: d.item_id, version: d.state.version }] }); });
  $('input', f).focus();
}

/* What the next change is about: the chosen ones, or the one on the screen. */
const target = () => view.bulk?.() ?? (view.item?.() ? { items: [{ item_id: view.item().item_id, version: view.item().state.version }], n: 1 } : null);
const send = (t, body) => { const { n, ...what } = t; return change({ ...body, ...what }); };

async function assign() {
  const t = target(); if (!t) return;
  const opts = [...S.users.map(u => ({ label: u.user_id === me ? `${u.name} (you)` : u.name, value: u.user_id })), { label: 'Nobody', value: '', key: '0' }];
  const v = await menu(t.n > 1 ? `Who takes these ${t.n} items?` : 'Who takes this one?', opts);
  if (v !== undefined && await sure(t.n, 25, `Give ${plural(t.n, 'item')} to ${v ? person(v) : 'nobody'}?`)) send(t, { kind: 'assign', owner_id: v });
}
async function park() {
  const t = target(); if (!t) return;
  if (t.n === 1 && !view.bulk?.() && view.item().state.state !== 'open') return send(t, { kind: 'unpark' });
  const d = S.as_of;
  let v = await menu(t.n > 1 ? `Bring these ${t.n} items back when?` : 'Bring it back when?', [['Tomorrow', 1], ['In a week', 7], ['In two weeks', 14], ['In 30 days', 30]].map(([l, n]) => ({ label: `${l}, ${day(addDays(d, n))}`, value: addDays(d, n) })).concat({ label: 'On a day I choose', value: 'day' }), 'An item with a due date comes back at least 3 days before it.');
  if (v === 'day') v = await typed('Bring it back on', `<input class="in" type="date" id="typed" required min="${addDays(d, 1)}" max="${addDays(d, 366)}">`, 'Park');
  if (v && await sure(t.n, 25, `Park ${plural(t.n, 'item')} until ${day(v)}?`)) send(t, { kind: 'park', until: v });
}
async function note() {
  const w = view.trip?.(); if (!w) return;
  const v = await typed('Add a note', '<textarea id="typed" rows="4" maxlength="4000" required aria-label="Note"></textarea><span class="small mute">Everyone sees it on the trip. Ctrl and Enter saves it.</span>', 'Save the note');
  if (v?.trim()) change({ kind: 'note', agency_id: w.agency_id, trip_id: w.trip_id, text: v });
}
async function flag(a, t, record, did) {
  const v = await typed('This looks wrong', `<p>${esc(did)}</p><textarea id="typed" rows="3" maxlength="4000" aria-label="What looks wrong"></textarea><span class="small mute">Say what looks wrong, if you know. It goes to Second look with the software's reason and proof.</span>`, 'Send it to Second look');
  if (v !== undefined) change({ kind: 'flag', agency_id: a, trip_id: t, record_id: record, text: v });
}
async function bulkAnswer(n) {
  const t = view.bulk(), a = view.bulkAnswers()?.[n];
  if (!a) return;
  if (a.input) return trouble(new Error(`"${a.label}" needs something typed for each one, so answer them one at a time.`));
  if (await sure(t.n, 1, `${a.together || a.label}: ${plural(t.n, 'item')}, ${money(view.bulkCents())}?`, a.next)) send(t, { kind: 'answer', answer_id: a.answer_id });
}

/* ---------- dialogs ---------- */
const dlg = $('#dlg');
let dlgDone = null;
/* The close event comes late: by then the next dialog may already be open. */
dlg.addEventListener('close', () => { if (dlg.open) return; const f = dlgDone; dlgDone = null; f?.(undefined); });
function dialog(title, inside) {
  return new Promise(done => {
    if (dlg.open) dlg.close();
    dlg.innerHTML = `<div class="dlg"><h2 id="dlgh">${esc(title)}</h2>${inside}<p id="dlgerr" role="alert" hidden></p></div>`;
    dlgDone = done; dlg.showModal();
  });
}
const finish = v => { const f = dlgDone; dlgDone = null; dlg.close(); f?.(v); };
function menu(title, options, foot = '') {
  options.forEach((o, i) => { o.key ??= String(i + 1); });
  const p = dialog(title, `<div class="menu">${options.map((o, i) => `<button type="button" data-pick="${i}" data-key="${o.key}">${key(o.key)} ${esc(o.label)}</button>`).join('')}</div>${foot ? `<p class="small mute">${esc(foot)}</p>` : ''}`);
  $$('[data-pick]', dlg).forEach(b => b.addEventListener('click', () => finish(options[+b.dataset.pick].value)));
  return p;
}
function typed(title, field, go) {
  const p = dialog(title, `<form class="dlgf">${field}<div class="acts"><button class="btn go">${esc(go)}</button><button type="button" class="btn" data-close>Cancel</button></div></form>`);
  const f = $('form', dlg), i = $('#typed');
  if (i.tagName === 'INPUT') i.setAttribute('aria-labelledby', 'dlgh');
  f.addEventListener('submit', ev => { ev.preventDefault(); finish(i.value); });
  i.addEventListener('keydown', ev => { if (ev.key === 'Enter' && (ev.ctrlKey || ev.metaKey)) { ev.preventDefault(); f.requestSubmit(); } });
  i.focus();
  return p;
}
/* Asks first when a change touches many items. */
async function sure(n, over, text, more = '') {
  if (n <= over) return true;
  const p = dialog(text, `${more ? `<p>${esc(more)}</p>` : ''}<p class="mute">One undo takes all of it back.</p><div class="acts"><button type="button" class="btn go" id="yes">Yes, all ${n}</button><button type="button" class="btn" data-close>Cancel</button></div>`);
  $('#yes').addEventListener('click', () => finish(true)); $('#yes').focus();
  return p;
}
dlg.addEventListener('click', ev => { if (ev.target.closest('[data-close]') || ev.target === dlg) dlg.close(); });
dlg.addEventListener('keydown', ev => {
  if (ev.ctrlKey || ev.metaKey || ev.altKey || /INPUT|TEXTAREA|SELECT/.test(ev.target.tagName)) return;
  const b = $(`[data-key="${CSS.escape(ev.key)}"]`, dlg);
  if (b) { ev.preventDefault(); b.click(); return; }
  const all = $$('.menu button', dlg), at = all.indexOf(document.activeElement);
  if (all.length && /^Arrow(Up|Down)$/.test(ev.key)) { ev.preventDefault(); all[(at + (ev.key === 'ArrowDown' ? 1 : all.length - 1)) % all.length].focus(); }
});

const KEYS = [['j k', 'Next, previous'], ['1 to 9', 'Give that answer'], ['Enter', 'Take the first answer'], ['o', 'Open the trip'], ['p', 'Park it, or bring it back'], ['g', 'Give it to someone'], ['n', 'Add a note'], ['u', 'Undo (also Ctrl Z)'], ['q', 'Ask a question'], ['/', 'Find a trip'], ['f', 'Filter this list'], ['[ ]', 'Previous, next queue'], ['x', 'Choose this one (also Space)'], ['s', 'Choose all of this kind'], ['a', 'Choose the whole list'], ['Esc', 'Let go, or close'], ['i', 'Go to the inbox'], ['t', 'Go to trips'], ['d', 'Go to Done for you'], ['b', 'Back from a trip'], ['c l m r h', 'Chart, claim, money, papers, history'], ['w', 'On Done for you: this looks wrong'], ['e', 'Go into the details beside the list'], ['?', 'This list']];
function keysHelp() {
  dialog('Keys', `<label class="switch"><input type="checkbox" id="kon" ${keysOn ? 'checked' : ''}> Use single keys</label><p class="small mute">Turn them off if they get in the way of speech input or a screen reader. Arrow keys, Tab, Space, Enter and every button still work.</p><div class="keys">${KEYS.map(([k, t]) => `<div><span>${esc(t)}</span><span>${k.split(' ').map(x => x === 'to' ? 'to' : `<kbd>${esc(x)}</kbd>`).join(' ')}</span></div>`).join('')}</div><div class="acts"><button type="button" class="btn go" data-close>Close</button></div>`);
  $('#kon').addEventListener('change', ev => { keysOn = ev.target.checked; store.set('keys', keysOn ? 'on' : 'off'); document.body.classList.toggle('nokeys', !keysOn); });
}

/* ---------- the ask box ---------- */
const asked = [];
let about = null;
function askBox() {
  about = view.trip?.() ?? null;
  dialog('Ask a question', `<form id="askf"><label for="askq">${about ? `About ${esc(about.patient_name)}, trip ${esc(about.trip_id)}. Name another patient or trip to ask about that one.` : 'About the inbox, or about a trip if you name the patient or the number.'}</label><div class="find"><input id="askq" class="in" autocomplete="off" maxlength="500" placeholder="${about ? 'Why was this denied?' : 'How many denials are waiting?'}"></div></form>
    <div class="acts" id="askx">${(about ? ['Why was this denied?', 'What was paid?', 'What is the deadline?', 'What did the software do?'] : ['How many denials are waiting?', 'Which agency has the most money waiting?', 'What did the software do today?']).map(q => `<button type="button" class="btn slim">${q}</button>`).join('')}</div>
    <p class="small mute">Answers come only from the saved records, and every line links to its record. No guessing: if the records do not say, it tells you.</p><div class="replies" id="askr" aria-live="polite" tabindex="-1"></div>`);
  dlg.querySelector('.find').style.maxWidth = 'none';
  $('#askf').addEventListener('submit', ev => { ev.preventDefault(); ask($('#askq').value); });
  $$('#askx button').forEach(b => b.addEventListener('click', () => { $('#askq').value = b.textContent; ask(b.textContent); }));
  drawAsked(); $('#askq').focus();
}
async function ask(q, on = about) {
  try {
    const r = await api('/api/ask', { question: q, agency_id: on?.agency_id ?? '', trip_id: on?.trip_id ?? '' });
    asked.unshift({ q, r }); asked.length = Math.min(asked.length, 20); drawAsked(); $('#askq')?.select(); $('#dlgerr').hidden = true;
  } catch (e) { trouble(e); }
}
const linkTo = l => l.to === 'record' ? tripHash(l.agency_id, l.trip_id, l.record_id, l.quote) : l.to === 'trips' ? '#/trips?' + query({ agency_id: l.agency_id, status: l.status }) : l.to === 'activity' ? '#/done?' + query({ agency_id: l.agency_id, kind: l.kind }) : '#/inbox?' + query({ ...l.filter, owner: l.filter.owner || 'all', state: l.filter.state === 'open' ? '' : l.filter.state });
function drawAsked() {
  const box = $('#askr'); if (!box) return;
  box.innerHTML = asked.map(({ q, r }, n) => `<div class="reply"><h3>${esc(q)}</h3>
    ${r.understood ? `<p class="small mute">${r.trip ? `${esc(r.trip.patient_name)}, trip ${esc(r.trip.trip_id)}. ` : ''}Read as: ${esc(r.understood)}</p>` : ''}
    ${r.lines.length ? `<ul>${r.lines.map(l => `<li>${esc(l.text)}<div class="links">${[...new Map(l.links.map(x => [linkTo(x), x])).values()].map(x => `<a href="${esc(linkTo(x))}">${esc(x.label)}</a>`).join('')}</div></li>`).join('')}</ul>` : ''}
    ${r.which ? `<p>${plural(r.which.total, 'trip')} fit that name. Which one?${r.which.total > r.which.rows.length ? ' These need a person or are the newest. Add a date to narrow it.' : ''}</p><ul>${r.which.rows.map((h, i) => `<li><button type="button" class="link" data-which="${n}/${i}">${esc(h.patient_name)}, ${day(h.date_of_service)}, ${esc(h.payer)}</button> <span class="mute">${esc(h.status.text)}</span></li>`).join('')}</ul>` : ''}
    ${!r.answered && !r.which ? `<p>The saved records do not answer that${r.closest.length ? '. These are the closest:' : '. Try naming a patient, a trip number, or a queue.'}</p>${r.closest.length ? `<ul>${r.closest.map(c => `<li>${esc(c.text)}<div class="links"><a href="${esc(tripHash(c.agency_id, c.trip_id, c.record_id))}">${esc(c.title)}</a></div></li>`).join('')}</ul>` : ''}` : ''}</div>`).join('');
  $$('[data-which]', box).forEach(b => b.addEventListener('click', () => { const [n, i] = b.dataset.which.split('/'), x = asked[n]; ask(x.q.replace(/[?.!]*$/, '') + ' ' + x.r.which.rows[i].trip_id, x.r.which.rows[i]); }));
  $$('a', box).forEach(a => a.addEventListener('click', () => dlg.close()));
}

/* ---------- the rail ---------- */
let counts = null, lastF = { owner: 'me', state: 'open' };
async function rail(from) {
  counts = from ?? await api('/api/inbox?' + query({ ...askFor({ ...lastF, kind: '' }), limit: 0 }));
  drawRail();
}
function drawRail() {
  const on = view.name === 'trip' ? view.from : view.name, f = view.f ?? {};
  const link = (h, name, screen, k, n) => `<a href="${h}" ${on === screen && !(screen === 'inbox' && f.queue) ? 'aria-current="page"' : ''}><span>${name}</span>${n === undefined ? key(k) : `<span class="n">${n.toLocaleString('en-US')}</span>`}</a>`;
  const q = x => query({ ...hashFilter(lastF), kind: '', queue: x });
  $('#nav').innerHTML = link('#/inbox?' + q(''), 'Inbox', 'inbox', 'i', counts?.all_queues.items ?? 0) +
    `<ul aria-label="Queues">${S.queues.filter(x => counts?.by_queue[x.queue] || f.queue === x.queue).map(x => `<li><a href="#/inbox?${esc(q(x.queue))}" title="${esc(x.text)}" ${view.name === 'inbox' && f.queue === x.queue ? 'aria-current="page"' : ''}><span>${esc(x.name)}</span><span class="n q">${(counts?.by_queue[x.queue]?.items ?? 0).toLocaleString('en-US')}</span></a></li>`).join('')}</ul>` +
    link('#/trips', 'Trips', 'trips', 't') + link('#/done', 'Done for you', 'done', 'd') +
    `<div class="foot">${S.made_up ? 'Made-up data. ' : ''}${day(S.as_of)}</div>`;
}

/* ---------- the inbox ---------- */
const hashFilter = f => ({ queue: f.queue, kind: f.kind, agency_id: f.agency_id, payer: f.payer, owner: f.owner === 'me' ? '' : f.owner, state: f.state === 'open' ? '' : f.state, sort: f.sort, q: f.q, due: f.due });
const askFor = f => ({ queue: f.queue ?? '', kind: f.kind ?? '', agency_id: f.agency_id ?? '', payer: f.payer ?? '', owner: f.owner === 'all' ? '' : f.owner, state: f.state, sort: f.sort ?? '', q: f.q ?? '', due: f.due ?? '' });
const select = (id, label, opts, v) => `<label><span class="sr">${label}</span><select id="${id}">${opts.map(([k, t]) => `<option value="${esc(k)}" ${k === (v ?? '') ? 'selected' : ''}>${esc(t)}</option>`).join('')}</select></label>`;

async function inbox(p) {
  const f = { ...p, owner: p.owner || 'me', state: p.state || 'open' }, want = p.item; delete f.item; lastF = f;
  let cur = null, sel = null, info = null, bulkItem = null, n = 0;
  const load = async (offset, limit) => { const r = await api('/api/inbox?' + query({ ...askFor(f), offset, limit })); info = r; lastSeq = r.seq; return { total: r.total.items, rows: r.rows }; };
  const main = $('#main');
  const go = more => { location.hash = '#/inbox?' + query(hashFilter({ ...f, ...more })); };
  const chosen = r => !!sel && (sel.ids ? sel.ids.has(r.item_id) : (!sel.kind || r.kind === sel.kind) && !sel.except.has(r.item_id));
  const size = () => !sel ? 0 : sel.ids ? sel.ids.size : sel.total - sel.except.size;
  const cents = () => sel.ids ? [...sel.ids.values()].reduce((a, r) => a + r.amount_cents, 0) : sel.cents - [...sel.except.values()].reduce((a, r) => a + r.amount_cents, 0);
  const oneKind = () => { if (!sel) return ''; if (!sel.ids) return sel.kind || f.kind || ''; const k = new Set([...sel.ids.values()].map(r => r.kind)); return k.size === 1 ? [...k][0] : ''; };

  main.innerHTML = `<div class="bar" id="ibar"></div><div class="pair"><div class="side"><div class="picked" id="picked" hidden></div><div id="list"></div></div><section class="sheet" id="sheet" aria-label="The item" tabindex="0"></section></div>`;
  const list = new List({
    el: $('#list'), height: 74, label: 'Items that need a person', multi: true, load, chosen,
    html: r => {
      const o = r.state.owner_id, has = o === me ? ' have it.' : ' has it.', who = o ? esc(person(o)) : 'Nobody', s = r.state;
      const right = s.state === 'done' ? `Answered<span class="sr">: ${esc(s.says)}. ${who}${has}</span>` : s.state !== 'open' ? `Back ${day(s.until)}<span class="sr">. ${esc(s.says)}. ${who}${has}</span>` : r.due && daysTo(r.due) <= 14 ? `<span class="due">${dueWords(r.due)}</span><span class="sr">. ${who}${has}</span>` : `${who}<span class="sr">${has}${r.due ? ' ' + dueWords(r.due) + '.' : ''}</span>`;
      return `<span class="box"></span><div class="r"><b>${esc(r.patient_name)}</b>${dot}<span class="num">${money(r.amount_cents)}</span></div>${dot}<div class="t">${esc(r.title)}</div>${dot}<div class="r m"><span class="t">${esc(agency(r.agency_id))}</span>${dot}<span class="nowrap">${right}</span></div>${r.notes ? `<span class="sr"> ${plural(r.notes, 'note')}.</span>` : ''}`;
    },
    say: r => `${r.patient_name}. ${r.title}. ${money(r.amount_cents)}. ${agency(r.agency_id)}. ${r.due ? dueWords(r.due) + '. ' : ''}${r.state.state !== 'open' ? r.state.says + '. ' : ''}${r.state.owner_id ? person(r.state.owner_id) + (r.state.owner_id === me ? ' have it' : ' has it') : 'Nobody has it'}.${r.notes ? ` ${plural(r.notes, 'note')}.` : ''}`,
    move: (r, i, how, from) => {
      if (how === 'choose') return toggle(r);
      if (how === 'stretch') { const a = list.row(from); if (a) pick(a); pick(r); picked(); }
      detail(r.item_id);
    },
    open: r => { location.hash = tripHash(r.agency_id, r.trip_id); },
  });
  $('#list').setAttribute('aria-describedby', 'listhint');

  function pick(r) { if (!sel) sel = { ids: new Map() }; if (sel.ids) sel.ids.set(r.item_id, r); else sel.except.delete(r.item_id); }
  function toggle(r = list.row()) {
    if (!r) return;
    if (!sel) sel = { ids: new Map() };
    const was = chosen(r);
    if (sel.ids) was ? sel.ids.delete(r.item_id) : sel.ids.set(r.item_id, r);
    else if (sel.kind && r.kind !== sel.kind) return say('Only this kind is being chosen.');
    else was ? sel.except.set(r.item_id, r) : sel.except.delete(r.item_id);
    if (!size()) sel = null;
    picked(); say(`${was ? 'Not chosen' : 'Chosen'}. ${size()} chosen.`);
  }
  async function chooseAll(kind) {
    const r = await api('/api/inbox?' + query({ ...askFor(f), ...(kind ? { kind } : {}), limit: 0 }));
    if (!r.total.items) return;
    sel = { kind: kind || '', total: r.total.items, cents: r.total.amount_cents, except: new Map() };
    picked(); say(`${plural(size(), 'item')} chosen.`);
  }
  async function picked() {
    const p = $('#picked'), k = size();
    p.hidden = !k;
    if (k) p.innerHTML = `<b>${k.toLocaleString('en-US')} chosen</b><button type="button" class="link" data-do="all">Choose the whole list</button><button type="button" class="link" data-do="none">Let go</button>`;
    list.draw(); await sheet();
  }
  async function detail(id) {
    const turn = ++n;
    try { const d = await api('/api/items/' + encodeURIComponent(id)); if (turn !== n) return; cur = d; shownAt = performance.now(); } catch (e) { if (turn === n) { cur = null; if (e.code !== 404) trouble(e); } }
    history.replaceState(null, '', '#/inbox?' + query({ ...hashFilter(f), item: id }));
    if (!sel) await sheet(); 
  }
  async function sheet() {
    const box = $('#sheet'); if (!box) return;
    const k = size();
    if (k) {
      const kind = oneKind(), some = sel.ids ? [...sel.ids.values()][0] : null;
      const id = kind ? some?.item_id ?? (await api('/api/inbox?' + query({ ...askFor(f), kind, limit: 1 }))).rows[0]?.item_id : null;
      bulkItem = id ? await api('/api/items/' + encodeURIComponent(id)).catch(() => null) : null;
      if (size() !== k) return;
      box.innerHTML = `<h2 class="big" id="sheeth" tabindex="-1">${plural(k, 'item')} chosen, ${money(cents())}</h2><div class="acts"><button type="button" class="btn slim" data-do="assign">Give to someone ${key('g')}</button><button type="button" class="btn slim" data-do="park">Park ${key('p')}</button><button type="button" class="btn slim" data-do="none">Let go ${key('Esc')}</button></div>` +
        (bulkItem ? `<p class="why did">All of them are: ${esc(bulkItem.title.replace(/^(Paid) \$[\d,.]+ (too little)$/, '$1 $2').replace(/^No answer in \d+ days$/, 'No answer from the payer'))}. One answer goes to each. Read them first: each has its own records.</p>${answerList(bulkItem.item.answers, true)}${ruleLine(bulkItem.item.rule)}` : '<p class="why did">They are different kinds of item, so one answer cannot fit all of them. You can still give them to someone or park them.</p>');
      return;
    }
    bulkItem = null;
    if (!list.total) { box.innerHTML = `<div class="empty"><h2>${f.state === 'open' ? 'Nothing here needs you' : 'Nothing here'}</h2><p>${f.owner === 'me' && f.state === 'open' ? 'Everything left in this view belongs to someone else, or the software has it.' : 'Change the filters above to see more.'}</p></div>`; return; }
    box.innerHTML = cur ? itemHTML(cur) : '<p class="empty">This item is no longer here.</p>';
    box.scrollTop = 0;
  }
  function bar() {
    const c = info?.by_agency ?? {}, st = info?.by_state ?? {}, num = k => (st[k]?.items ?? 0).toLocaleString('en-US');
    const had = document.activeElement?.id;
    $('#ibar').innerHTML = `<h1 id="h1" tabindex="-1">${esc(f.queue ? queueOf(f.queue)?.name ?? 'Inbox' : 'Inbox')} <small>${plural(list.total, 'item')}, ${money(info?.total.amount_cents ?? 0)}${f.payer ? ', ' + esc(f.payer) : ''}${f.due ? ', due by ' + day(f.due) : ''}</small></h1><p class="sr" id="listhint">Up and down move. Space chooses. ${keysOn ? 'A number gives that answer, Enter takes the first.' : 'Tab goes to the answers.'}</p>
      ${select('fa', 'Agency', [['', 'All agencies'], ...S.agencies.filter(a => c[a.agency_id] || a.agency_id === f.agency_id).map(a => [a.agency_id, `${a.name} (${c[a.agency_id]?.items ?? 0})`])], f.agency_id)}
      ${select('fo', 'Who', [['me', 'Mine and nobody\'s'], ['all', 'Everyone'], ['none', 'Nobody\'s'], ...S.users.map(u => [u.user_id, u.user_id === me ? 'Only mine' : u.name])], f.owner)}
      ${select('fs', 'Show', [['open', `Needs a person (${num('open')})`], ['parked', `Parked (${num('parked')})`], ['waiting', `Waiting (${num('waiting')})`], ['done', `Answered (${num('done')})`]], f.state)}
      ${select('fz', 'Order', [['', 'Due, then money'], ['money', 'Most money'], ['oldest', 'Oldest'], ['due', 'Due date']], f.sort)}
      <label><span class="sr">Filter this list by patient, payer or number</span><input class="in" id="fq" type="search" placeholder="Filter this list" value="${esc(f.q ?? '')}" autocomplete="off"></label>`;
    $('#fa').onchange = e => go({ agency_id: e.target.value }); $('#fo').onchange = e => go({ owner: e.target.value }); $('#fs').onchange = e => go({ state: e.target.value }); $('#fz').onchange = e => go({ sort: e.target.value });
    $('#fq').onchange = e => go({ q: e.target.value.trim() });
    $('#fq').onkeydown = e => { if (e.key === 'Enter') { e.preventDefault(); e.target.value.trim() === (f.q ?? '') ? list.el.focus() : e.target.blur(); } };
    if (had && /^f[aoszq]$/.test(had)) $('#' + had)?.focus();
    document.title = `${list.total.toLocaleString('en-US')} in the inbox, Loaded Mile`;
  }
  /* The rail counts what this view would show, so its numbers and the heading agree. */
  const railFor = async () => rail(f.kind || f.state !== 'open' ? await api('/api/inbox?' + query({ ...askFor({ ...f, kind: '' }), state: f.state, limit: 0 })) : info);
  async function refresh(at) {
    if (at) { const r = await api('/api/inbox?' + query({ ...askFor(f), limit: 0, at })); if (r.at >= 0) await list.reload(r.at); else await list.reload(); } else await list.reload();
    if (!$('#ibar')) return;
    bar(); railFor();
    const r = list.row(); cur = null;
    if (r) await detail(r.item_id); else await sheet();
  }
  Object.assign(view, {
    f, list, item: () => sel ? null : cur, trip: () => cur, toggle, chooseAll, letGo: () => { if (!sel) return false; sel = null; picked(); say('Nothing is chosen.'); return true; },
    bulk: () => sel ? { n: size(), ...(sel.ids ? { items: [...sel.ids.values()].map(r => ({ item_id: r.item_id, version: r.state.version })) } : { match: { ...askFor(f), ...(sel.kind ? { kind: sel.kind } : {}), except: [...sel.except.keys()], expect: size() } }) } : null,
    bulkAnswers: () => bulkItem?.item.answers, bulkCents: cents,
    changed: async (r, undone) => {
      const inSheet = $('#sheet').contains(document.activeElement);
      sel = null; $('#picked').hidden = true;
      const same = r && r.changed.length === 1 && r.changed[0].state.state === f.state;
      await refresh(undone || same ? r.changed[0]?.item_id : undefined);
      if (!dlg.open && (inSheet || document.activeElement === document.body)) list.el.focus();
      if (r) say(`${r.says}. ${plural(list.total, 'item')} left. ${list.row() ? 'Now: ' + list.say(list.row()) : 'Nothing left in this view.'}`);
    },
    queue: by => { const q = ['', ...S.queues.map(x => x.queue).filter(x => info.by_queue[x])]; const at = q.indexOf(f.queue ?? ''); go({ queue: q[(at + by + q.length) % q.length] }); },
    poll: async () => {
      const r = await api('/api/inbox?' + query({ ...askFor(f), limit: 0, at: cur?.item_id }));
      if (r.seq === lastSeq || busy || dlg.open || $('.answers form') || sel) return;
      const mine = r.at >= 0;
      await refresh(cur?.item_id);
      say(mine ? 'The list was updated.' : 'Someone else took care of the item you had. The next one is here.');
    },
    stop: () => list.stop(),
  });
  let at = 0;
  if (want) { const r = await api('/api/inbox?' + query({ ...askFor(f), limit: 0, at: want })); at = Math.max(0, r.at); }
  await list.reload(at); if (view.list !== list) return;
  bar(); railFor();
  const r = list.row(); if (r) await detail(r.item_id); else await sheet();
  if (!dlg.open && !/INPUT|SELECT/.test(document.activeElement.tagName)) list.el.focus();
}

/* ---------- one trip ---------- */
const ICON = {
  pass: '<svg class="ic-pass" viewBox="0 0 18 18" role="img" aria-label="Passed"><path d="M3 9.5l4 4 8-9" fill="none" stroke="currentColor" stroke-width="2.6"/></svg>',
  stop: '<svg class="ic-stop" viewBox="0 0 18 18" role="img" aria-label="Stopped"><rect x="2" y="2" width="14" height="14" rx="2" fill="currentColor"/></svg>',
  note: '<svg class="ic-note" viewBox="0 0 18 18" role="img" aria-label="Note"><circle cx="9" cy="9" r="7" fill="none" stroke="currentColor" stroke-width="2"/></svg>',
};
const PAY = { payment: 'Payment', denial: 'Denial', adjustment: 'Written down', takeback: 'Taken back', patient_payment: 'Patient paid', statement: 'Statement' };

async function trip(p, [a, t]) {
  const main = $('#main');
  let d, which = 0;
  const cur = () => d.open_items.filter(x => x.state.state === 'open')[which] ?? d.open_items[0] ?? null;
  const rec = (id, h, body) => `<div class="rec" data-record="${esc(id)}" tabindex="-1">${h ? `<h3>${h}</h3>` : ''}${body}</div>`;
  const panel = (id, name, k, body) => `<section class="panel" id="p-${id}" aria-labelledby="h-${id}" tabindex="-1"><h2 id="h-${id}">${name} ${key(k)}</h2>${body}</section>`;

  function draw() {
    const c = d.claim, five = innerWidth >= 1700, open = d.open_items.filter(x => x.state.state === 'open'), x = cur();
    const event = (e, here) => `<li class="rec" data-record="${esc(e.record_id)}" tabindex="-1"><h3><span class="who ${e.user_id === 'autopilot' ? 'a' : 'h'}">${esc(person(e.user_id))}</span><span>${clock(e.at)}</span></h3><p><b class="${e.undone ? 'gone' : ''}">${esc(e.did)}</b>${e.undone ? ' (undone)' : ''}</p>${e.reason ? `<p>${esc(e.reason)}</p>` : ''}${e.proof.length ? `<div class="links"><span class="mute">Proof:</span>${e.proof.map(p => `<a href="${esc(tripHash(a, t, p.record_id, p.quote))}">${esc(p.label)}</a>`).join('')}</div>` : ''}${here || e.user_id !== 'autopilot' ? '' : `<button type="button" class="link small" data-flag="${esc(e.record_id)}">This looks wrong<span class="sr">: ${esc(e.did)}</span></button>`}</li>`;
    const all = [...d.history.map(e => [e, false]), ...d.done_here.map(e => [e, true])].reverse();
    const chart = panel('chart', 'Chart', 'c', `<dl class="kv"><dt>From</dt><dd>${esc(d.chart.from)}</dd><dt>To</dt><dd>${esc(d.chart.to)}</dd><dt>Crew</dt><dd>${esc(d.chart.unit)}: ${esc(d.chart.crew.join(', '))}</dd></dl>` + d.chart.sections.map(s => rec(s.record_id, esc(s.title), `<p>${esc(s.text)}</p>`)).join(''));
    const claim = panel('claim', 'Claim', 'l', rec(c.record_id, '', `<dl class="kv"><dt>Claim</dt><dd class="mono">${esc(d.claim_id || 'Not made yet')}</dd><dt>Payer</dt><dd>${esc(d.payer)}</dd><dt>Sent</dt><dd>${c.sent_on ? 'Sent on ' + c.sent_on : 'It has not been sent'}</dd>${c.payer_claim_number ? `<dt>Payer's number</dt><dd class="mono">${esc(c.payer_claim_number)}</dd>` : ''}<dt>Diagnoses</dt><dd>${c.diagnoses.map(x => `<span class="mono">${esc(x.code)}</span> ${esc(x.text)}`).join('<br>')}</dd></dl>`) +
      c.lines.map(l => rec(l.record_id, `<span class="mono">${esc(l.hcpcs)} ${esc(l.modifiers.join(' '))}</span><span class="num">${money(l.charge_cents)}</span>`, `<p>${esc(l.text)}, ${esc(l.units)}</p>`)).join('') +
      (c.checks.length ? `<ul aria-label="Checks">${c.checks.map(k => `<li class="rec chk" data-record="${esc(k.record_id)}" tabindex="-1">${ICON[k.result] ?? ICON.note}<div><b>${esc(k.name)}</b><br>${esc(k.text)}</div></li>`).join('')}</ul>` : '<p class="mute">The checks have not finished.</p>') +
      c.replies.map(r => rec(r.record_id, `<span>Reply from ${esc(r.from)}</span><span>${day(r.on)}</span>`, `<p>${esc(r.text)}</p>`)).join(''));
    const paid = panel('money', 'Payments', 'm', `<dl class="kv"><dt>Charge</dt><dd class="num">${money(d.charge_cents)}</dd><dt>Balance</dt><dd class="num">${money(d.balance_cents)}</dd></dl>` + (d.payments.length ? d.payments.map(x => rec(x.record_id, `<span>${PAY[x.kind] ?? esc(x.kind)}, ${esc(x.from)}</span><span>${day(x.on)}</span>`, `<p>${x.kind === 'denial' ? '' : `<b class="num">${money(x.amount_cents)}</b> `}${x.code ? `<span class="mono">${esc(x.code)}</span> ` : ''}${esc(x.text)}</p>`)).join('') : '<p class="mute">Nothing has been paid or denied yet.</p>'));
    const papers = panel('papers', 'Papers', 'r', d.papers.length ? d.papers.map(x => rec(x.record_id, `<span>${esc(x.title)}</span><span class="st ${x.state}">${{ on_file: 'On file', problem: 'Problem', missing: 'Missing' }[x.state]}</span>`, `<p>${esc(x.text)}</p>`)).join('') : '<p class="mute">No papers yet.</p>');
    const hist = panel('history', 'History', 'h', `${d.notes.map(n => `<div class="note rec" data-record="${esc(n.change_id)}n" tabindex="-1"><b>Note, ${esc(person(n.user_id))}</b><br>${esc(n.text)}</div>`).join('')}<ol aria-label="Everything that happened, newest first">${all.map(([e, here]) => event(e, here)).join('')}</ol>`);
    const cols = five ? [chart, claim, paid, papers, hist] : [chart, claim + paid, papers + hist];
    const parts = x && x.state.state === 'open' ? itemHTML(x, true) : null;
    main.innerHTML = `<div class="tophead"><div class="r"><h1 id="h1" tabindex="-1">${esc(d.patient_name)}</h1><span class="st ${esc(d.status_now.status)}">${esc(d.status_now.text)}</span>
      <div class="acts">${x ? `<button type="button" class="btn slim" data-do="assign">${x.state.owner_id ? esc(person(x.state.owner_id)) + (x.state.owner_id === me ? ' have it' : ' has it') : 'Nobody has it'} ${key('g')}</button>${x.state.state === 'done' ? '' : `<button type="button" class="btn slim" data-do="park">${x.state.state === 'open' ? 'Park' : 'Bring it back'} ${key('p')}</button>`}` : ''}<button type="button" class="btn slim" data-do="note">Note ${key('n')}</button><button type="button" class="btn slim" data-do="back">Back ${key('b')}</button></div></div>
      <div class="facts"><span><span>Trip</span> ${esc(d.trip_id)}, ${day(d.date_of_service)}</span><span><span>Agency</span> ${esc(d.agency_name)}</span><span><span>Payer</span> ${esc(d.payer)}</span>${d.member_id ? `<span><span>Member</span> <span class="mono">${esc(d.member_id)}</span></span>` : ''}<span><span>Born</span> ${esc(d.birth_date)}</span><span>${esc(d.patient.address || 'No address on file')}</span><span>${esc(d.patient.phone)}</span></div></div>
      ${parts ? `<section class="strip" aria-label="What needs you"><div><h2>${esc(x.title)}, ${money(x.amount_cents)}</h2>${open.length > 1 ? `<p><button type="button" class="link" data-do="nextitem">${plural(open.length - 1, 'more item')} on this trip. Show the next one</button></p>` : ''}${parts[0]}</div>${parts[1]}</section>` : ''}
      <div class="cols${five ? ' five' : ''}">${cols.map((x, i) => `<div class="col" tabindex="0" role="group" aria-label="${five ? ['Chart', 'Claim', 'Payments', 'Papers', 'History'][i] : ['Chart', 'Claim and payments', 'Papers and history'][i]}">${x}</div>`).join('')}</div>`;
    $$('[data-flag]', main).forEach(b => b.addEventListener('click', () => flag(a, t, b.dataset.flag, d.history.find(e => e.record_id === b.dataset.flag).did)));
    document.title = `${d.patient_name}, trip ${t}, Loaded Mile`;
    shownAt = performance.now();
  }
  async function fetchIt() { d = await api(`/api/trips/${encodeURIComponent(a)}/${encodeURIComponent(t)}`); }
  function light(record, quote, focus = true) {
    $$('.rec.hit', main).forEach(x => x.classList.remove('hit'));
    $$('mark', main).forEach(m => { const p = m.parentNode; m.replaceWith(...m.childNodes); p.normalize(); });
    const e = $(`[data-record="${CSS.escape(record)}"]`, main) ?? $(`[data-record="${CSS.escape(record)}n"]`, main);
    if (!e) return;
    e.classList.add('hit');
    if (quote) {
      const walk = document.createTreeWalker(e, NodeFilter.SHOW_TEXT);
      for (let n; (n = walk.nextNode());) {
        const at = n.data.indexOf(quote);
        if (at >= 0) { const r = document.createRange(); r.setStart(n, at); r.setEnd(n, at + quote.length); r.surroundContents(document.createElement('mark')); break; }
      }
    }
    e.scrollIntoView({ block: 'center' }); if (focus) e.focus({ preventScroll: true });
  }
  const resize = () => { if ((innerWidth >= 1700) !== !!$('.cols.five')) draw(); };
  addEventListener('resize', resize);
  Object.assign(view, {
    at: a + '/' + t, item: cur, trip: () => d, light, changed: async r => { which = 0; const had = document.activeElement?.closest?.('.col') ? null : 1; await fetchIt(); draw(); rail(); if (had && !dlg.open) $('#h1').focus(); if (r) say(`${r.says}. The trip now stands at: ${d.status_now.text}.`); },
    nextItem: () => { which = (which + 1) % d.open_items.filter(x => x.state.state === 'open').length; draw(); $('#h1').focus(); },
    jump: id => { const e = $('#p-' + id); e.scrollIntoView({ block: 'start' }); e.focus({ preventScroll: true }); },
    stop: () => removeEventListener('resize', resize),
  });
  const mine = view;
  try { await fetchIt(); } catch (e) { if (view !== mine) return; main.innerHTML = `<div class="empty"><h1 id="h1" tabindex="-1">${esc(e.message)}</h1><p>Check the address, or find the trip with the search box.</p></div>`; $('#h1').focus(); view.item = view.trip = () => null; view.changed = null; drawRail(); return; }
  if (view !== mine) return;
  draw(); counts ? drawRail() : rail();
  if (p.record) light(p.record, p.quote); else $('#h1').focus();
}

/* ---------- finding trips ---------- */
async function trips(p) {
  let total = 0;
  const f = { q: p.q ?? '', agency_id: p.agency_id ?? '', status: p.status ?? '' }, go = m => { location.hash = '#/trips?' + query({ ...f, ...m }); };
  $('#find').value = f.q;
  $('#main').innerHTML = `<div class="bar"><h1 id="h1" tabindex="-1">Trips <small id="many"></small></h1>${select('ta', 'Agency', [['', 'All agencies'], ...S.agencies.map(a => [a.agency_id, a.name])], f.agency_id)}${select('ts', 'Where it stands', [['', 'Anywhere'], ...Object.entries(S.statuses)], f.status)}</div><div id="list" class="tripsl"></div>`;
  $('#ta').onchange = e => go({ agency_id: e.target.value }); $('#ts').onchange = e => go({ status: e.target.value });
  const list = new List({
    el: $('#list'), height: 58, label: 'Trips', id: r => r.trip_id,
    load: async (offset, limit) => { const r = await api('/api/trips?' + query({ ...f, offset, limit })); total = r.total; return r; },
    html: r => `<div class="r"><b>${esc(r.patient_name)}</b>${dot}<span class="num">${money(r.charge_cents)}</span></div>${dot}<div class="r m"><span class="t">${day(r.date_of_service)}, trip ${esc(r.trip_id)}, ${esc(agency(r.agency_id))}, ${esc(r.payer)}, ${esc(r.service)}</span>${dot}<span class="st ${esc(r.status.status)}">${esc(r.status.text)}</span></div>`,
    move: (r, i, how) => { if (how === 'click') list.open(r); }, open: r => { if (r) { store.set('tripat', JSON.stringify([location.hash, list.at])); location.hash = tripHash(r.agency_id, r.trip_id); } },
  });
  $('#list').classList.add('plain');
  Object.assign(view, { list, stop: () => list.stop() });
  let back = []; try { back = JSON.parse(store.get('tripat')) ?? []; } catch { /* start at the top */ }
  await list.reload(back[0] === location.hash ? back[1] : 0); if (view.list !== list) return;
  $('#many').textContent = plural(total, 'trip') + (f.q ? ` for "${f.q}"` : '');
  document.title = `${total.toLocaleString('en-US')} trips, Loaded Mile`;
  if (!total) { $('#list').insertAdjacentHTML('afterend', '<div class="empty"><h2>No trip fits</h2><p>Try part of a last name, a trip or claim number, a member number, or a date such as 12/28/2026.</p></div>'); $('#list').hidden = true; $('#h1').focus(); } else list.el.focus();
  say(plural(total, 'trip') + ' found.');
  counts ? drawRail() : rail();
}

/* ---------- what the software did ---------- */
async function done(p) {
  let info = null, cur = null, n = 0;
  const f = { kind: p.kind ?? '', agency_id: p.agency_id ?? '', q: p.q ?? '' }, go = m => { location.hash = '#/done?' + query({ ...f, ...m }); };
  $('#main').innerHTML = `<div class="bar" id="ibar"></div><div class="pair"><div class="side"><div id="list"></div></div><section class="sheet" id="sheet" aria-label="What it did and why" tabindex="0"></section></div>`;
  const list = new List({
    el: $('#list'), height: 74, label: 'What the software did, newest first', load: async (offset, limit) => { info = await api('/api/activity?' + query({ ...f, offset, limit })); return info; },
    html: r => `<div class="r"><b>${esc(r.did)}</b></div>${dot}<div class="t">${esc(r.patient_name)}, ${esc(r.payer)}</div>${dot}<div class="r m"><span class="t">${esc(agency(r.agency_id))}</span>${dot}<span class="nowrap">${clock(r.at)}</span></div>`,
    move: r => { cur = r; sheet(); }, open: r => { if (r) location.hash = tripHash(r.agency_id, r.trip_id, r.record_id); },
  });
  $('#list').classList.add('plain');
  function sheet() {
    $('#sheet').innerHTML = !cur ? '<div class="empty"><h2>Nothing here</h2><p>The software did nothing of this kind in the last 14 days.</p></div>' : `<div class="top"><h2 class="big" id="sheeth" tabindex="-1">${esc(cur.did)}</h2><p><b>${esc(cur.patient_name)}</b>, ${esc(agency(cur.agency_id))}, ${esc(cur.payer)}. ${clock(cur.at)}</p><div class="acts"><a class="btn slim" data-do="open" href="${esc(tripHash(cur.agency_id, cur.trip_id, cur.record_id))}">Open the trip ${key('o')}</a>${cur.flagged ? '<span class="st needs_person">Marked for a second look</span>' : `<button type="button" class="btn slim" data-do="wrong">This looks wrong ${key('w')}</button>`}</div></div><p class="why did"><b>Why:</b> ${esc(cur.reason)}</p>${proofs(cur.proof_text, cur.agency_id, cur.trip_id)}`;
    $('#sheet').scrollTop = 0;
  }
  Object.assign(view, {
    list, trip: () => cur, stop: () => list.stop(), wrong: () => { if (cur && !cur.flagged) flag(cur.agency_id, cur.trip_id, cur.record_id, cur.did); },
    open: () => list.open(cur), changed: async r => { await list.reload(); cur = list.row(); sheet(); rail(); list.el.focus(); if (r) say(r.says + '.'); },
  });
  await list.reload(0); if (view.list !== list) return;
  $('#ibar').innerHTML = `<h1 id="h1" tabindex="-1">Done for you <small>${plural(list.total, 'thing')} in 14 days, ${info.today.toLocaleString('en-US')} today</small></h1>${select('dk', 'What', [['', 'Everything'], ...S.activity_kinds.filter(k => info.by_kind[k.kind] || k.kind === f.kind).map(k => [k.kind, `${k.name} (${(info.by_kind[k.kind] ?? 0).toLocaleString('en-US')})`])], f.kind)}${select('da', 'Agency', [['', 'All agencies'], ...S.agencies.map(a => [a.agency_id, a.name])], f.agency_id)}<label><span class="sr">Filter this list by patient, payer or number</span><input class="in" id="fq" type="search" placeholder="Filter this list" value="${esc(f.q)}" autocomplete="off"></label>`;
  $('#dk').onchange = e => go({ kind: e.target.value }); $('#da').onchange = e => go({ agency_id: e.target.value }); $('#fq').onchange = e => go({ q: e.target.value.trim() });
  document.title = 'Done for you, Loaded Mile';
  cur = list.row() ?? null; sheet(); counts ? drawRail() : rail(); list.el.focus();
}

/* ---------- moving between screens ---------- */
let inboxAt = '#/inbox', n = 0;
async function route() {
  const [path, qs] = location.hash.slice(2).split('?'), parts = path.split('/').map(decodeURIComponent), p = Object.fromEntries(new URLSearchParams(qs));
  const name = { trip, trips, done, inbox }[parts[0]] ? parts[0] : 'inbox';
  if (name === 'trip' && view.at === parts[1] + '/' + parts[2] && view.light) { if (p.record) view.light(p.record, p.quote); return; }
  view.stop?.();
  const from = view.name === 'trip' ? view.from : view.name ?? 'inbox', back = view.name === 'trip' ? view.back : leaving ?? inboxAt;
  view = { name, from, back }; if (name !== 'trips') $('#find').value = '';
  const turn = ++n;
  try { await { trip, trips, done, inbox }[name](p, parts.slice(1)); } catch (e) { if (turn === n) trouble(e); }
}
let leaving = null;
addEventListener('hashchange', ev => { const h = new URL(ev.oldURL).hash; if (!h.startsWith('#/trip/')) leaving = h || '#/inbox'; if (/^(#\/inbox.*)?$/.test(h)) inboxAt = h || '#/inbox'; route(); });

const DO = {
  ask: askBox, undo, keys: keysHelp, assign, park, unpark: park, note, back: () => { location.hash = view.back ?? '#/inbox'; },
  all: () => view.chooseAll?.(), none: () => view.letGo?.(), nextitem: () => view.nextItem(), wrong: () => view.wrong?.(),
};
document.addEventListener('click', ev => {
  const b = ev.target.closest('[data-do]');
  if (b && DO[b.dataset.do]) { ev.preventDefault(); DO[b.dataset.do](); return; }
  const a = ev.target.closest('[data-answer]');
  if (a) answer(+a.dataset.answer);
});
$('#skip').addEventListener('click', ev => { ev.preventDefault(); (view.list?.el ?? $('#h1') ?? $('#main')).focus(); });
$('#findform').addEventListener('submit', ev => { ev.preventDefault(); const h = '#/trips?' + query({ q: $('#find').value.trim() }); if (location.hash === h) route(); else location.hash = h; });

document.addEventListener('keydown', ev => {
  const e = ev.target, field = /INPUT|TEXTAREA|SELECT/.test(e.tagName), press = /^(A|BUTTON)$/.test(e.tagName), k = ev.key;
  if (dlg.open) return;
  if (field) {
    if (k === 'Escape') { const f = e.closest('.answers form'); if (f) { const b = $('button', f.parentElement); f.remove(); b.focus(); } else { e.blur(); (view.list?.el ?? $('#h1'))?.focus(); } }
    return;
  }
  const inList = view.list && e === view.list.el;
  if ((ev.ctrlKey || ev.metaKey) && !ev.shiftKey && !ev.altKey) {
    if (k === 'z') { ev.preventDefault(); undo(); }
    if (k === 'a' && inList && view.chooseAll) { ev.preventDefault(); view.chooseAll(); }
    return;
  }
  if (ev.ctrlKey || ev.metaKey || ev.altKey) return;
  if (k === 'Escape') { if (!$('#toast').hidden && !view.bulk?.()) $('#toast').hidden = true; view.letGo?.(); return; }
  if (k === ' ' && inList) { ev.preventDefault(); view.toggle?.(); return; }
  if (k === 'Enter' && !press) {
    if (ev.repeat) return;
    if (view.name === 'trips' || view.name === 'done') { ev.preventDefault(); view.list.open(view.list.row()); return; }
    if (!keysOn) { if (inList) { ev.preventDefault(); $('#sheeth')?.focus(); } return; }
    ev.preventDefault(); answer(0); return;
  }
  if (!keysOn || k === 'Enter' || k === ' ' || k.length !== 1) return;
  if (ev.repeat && !/[jk]/.test(k)) return;
  if (/[1-9]/.test(k)) { ev.preventDefault(); answer(+k - 1); return; }
  const f = {
    j: () => view.list?.go(view.list.at + 1), k: () => view.list?.go(view.list.at - 1), o: () => { if (view.name === 'done') view.open(); else if (view.name === 'trips') view.list.open(view.list.row()); else if (view.name === 'inbox' && view.trip()) location.hash = tripHash(view.trip().agency_id, view.trip().trip_id); },
    p: park, g: assign, n: note, u: undo, q: askBox, '?': keysHelp, '/': () => { $('#find').focus(); $('#find').select(); }, f: () => $('#fq')?.focus(),
    '[': () => view.queue?.(-1), ']': () => view.queue?.(1), x: () => view.toggle?.(), s: () => { const r = view.list?.row(); if (r && view.chooseAll) view.chooseAll(r.kind); }, a: () => view.chooseAll?.(),
    i: () => { location.hash = view.name === 'inbox' ? '#/inbox' : inboxAt; }, t: () => { location.hash = '#/trips'; }, d: () => { location.hash = '#/done'; }, b: () => { if (view.name === 'trip') DO.back(); }, w: () => view.wrong?.(), e: () => $('#sheeth')?.focus(),
    c: () => view.jump?.('chart'), l: () => view.jump?.('claim'), m: () => view.jump?.('money'), r: () => view.jump?.('papers'), h: () => view.jump?.('history'),
  }[k];
  if (f) { ev.preventDefault(); f(); }
});

/* ---------- start ---------- */
try {
  S = await api('/api/session');
  me = S.you ? S.you : S.users.some(u => u.user_id === store.get('user')) ? store.get('user') : S.users[0].user_id;
  $('#user').innerHTML = S.users.map(u => `<option value="${esc(u.user_id)}" ${u.user_id === me ? 'selected' : ''}>${esc(u.name)}</option>`).join('');
  /* Behind the sign-in, the person is who signed in. There is nothing to choose. */
  if (S.you) { if (!S.users.some(u => u.user_id === me)) $('#user').innerHTML = `<option value="${esc(me)}">${esc(me)}</option>`; $('#user').value = me; $('#user').disabled = true; }
  $('#user').addEventListener('change', ev => { me = ev.target.value; store.set('user', me); counts = null; view.at = null; route(); });
  document.body.classList.toggle('nokeys', !keysOn);
  await route();
  setInterval(() => { if (!document.hidden) view.poll?.().catch(() => { /* the next change will say so */ }); }, 5000);
} catch (e) { $('#main').innerHTML = `<div class="empty"><h1>${esc(e.message)}</h1><p>Start the server, then load this page again.</p></div>`; }
