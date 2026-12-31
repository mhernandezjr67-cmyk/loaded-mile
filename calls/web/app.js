/* The phone desk. Every word from outside is put on the page as text, never as HTML. Nothing about a patient is kept in the browser. */
const $ = id => document.getElementById(id);
const h = (tag, props = {}, ...kids) => {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) { if (v == null || v === false) continue; if (k.startsWith('on')) e.addEventListener(k.slice(2), v); else if (k === 'value') e.value = v; else e.setAttribute(k, v === true ? '' : v); }
  e.append(...kids.flat(9).filter(x => x != null && x !== false && x !== '')); return e;
};
const api = async (path, data) => {
  let r; try { r = await fetch(path, data === undefined ? {} : { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) }); } catch { throw new Error('The program did not answer. Nothing was changed.'); }
  const out = await r.json().catch(() => ({ error: 'The program did not answer.' })); if (!r.ok) throw Object.assign(new Error(out.error ?? out.message ?? 'Something went wrong.'), { code: out.code }); return out;
};
const put = (e, ...kids) => e.replaceChildren(...kids.flat(9).filter(x => x != null && x !== false && x !== ''));
const q = encodeURIComponent;
const day = s => { if (!s) return ''; const [y, m, d] = s.split('-').map(Number); return new Date(y, m - 1, d).toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' }); };
const nice = s => String(s).replace(/\b\d{4}-\d\d-\d\d\b/g, day);
const when = s => new Date(s).toLocaleString('en-US', { dateStyle: 'medium', timeStyle: 'short' });
const hour = s => { if (!s) return ''; const [a, b] = s.split(':').map(Number); return `${a % 12 || 12}:${String(b).padStart(2, '0')} ${a < 12 ? 'AM' : 'PM'}`; };
const add = (on, n) => new Date(Date.parse(on) + n * 864e5).toISOString().slice(0, 10);
const old = on => Math.round((Date.parse(me.today) - Date.parse(on)) / 864e5);
const cash = c => (c / 100).toLocaleString('en-US', { style: 'currency', currency: 'USD' });
const many = (n, one, more = one + 's') => `${n.toLocaleString('en-US')} ${n === 1 ? one : more}`;
const tel = s => s?.length === 10 ? `${s.slice(0, 3)}-${s.slice(3, 6)}-${s.slice(6)}` : s ?? '';
const dial = s => s ? h('a', { href: 'tel:+1' + s.replace(/\D/g, ''), class: 'nowrap' }, tel(s.replace(/\D/g, ''))) : '';
const btn = (text, onclick, kind = '', more = {}) => h('button', { type: 'button', class: 'btn ' + kind, onclick, ...more }, text);
const sr = t => h('span', { class: 'sr' }, ' ' + t);
const table = (label, heads, rows, none = 'Nothing here.') => rows.length ? h('div', { class: 'scroll', tabindex: 0, role: 'region', 'aria-label': label }, h('table', { 'aria-label': label }, h('thead', {}, h('tr', {}, heads.map(x => h('th', { scope: 'col' }, x || h('span', { class: 'sr' }, 'Action'))))), h('tbody', {}, rows.map(r => h('tr', {}, r.map(c => h('td', {}, c))))))) : h('p', { class: 'mute' }, none);
const tag = (good, text) => h('span', { class: 'tag ' + (good ? 'good' : 'bad') }, text);
const copy = (what, label) => btn(['Copy', sr(label)], async () => { try { await navigator.clipboard.writeText(what); say('Copied.'); } catch { say('The browser did not allow copying.'); } }, 'small');
let me, quiet, ticking;
const by = () => me.you || $('by').value.trim();
const say = text => { $('say').textContent = text; clearTimeout(quiet); quiet = setTimeout(() => { $('say').textContent = ''; }, 6000); };
const agency = id => me.agencies.find(a => a.agency_id === id)?.name ?? id;
const kind = id => me.kinds.find(k => k.id === id);
const named = (list, id) => list.find(x => x.id === id)?.name ?? id;
const site = part => document.querySelector(`#parts a[data-part=${part}]`)?.href.replace(/\/$/, '');
const out = (part, path, text) => site(part) && h('a', { href: site(part) + path, target: '_blank', rel: 'noopener' }, text, sr('(opens in a new tab)'));
const needName = () => { if (by()) return true; say('Write your name at the top of the page first.'); $('by').focus(); return false; };
const field = (label, input, hint) => h('label', { class: 'field' }, label, input, hint && h('span', { class: 'hint' }, hint));
const NATO = 'Alfa Bravo Charlie Delta Echo Foxtrot Golf Hotel India Juliett Kilo Lima Mike November Oscar Papa Quebec Romeo Sierra Tango Uniform Victor Whiskey X-ray Yankee Zulu'.split(' ');
const spell = s => [...s.toUpperCase()].map(c => /[A-Z]/.test(c) ? NATO[c.charCodeAt(0) - 65] : c).join('  ');
const groups = s => h('span', { class: 'code' }, s);

/* ---- dialogs ---- */
$('dialog').onclose = () => { if (!$('dialog').open) $('dialog').replaceChildren(); };
const shut = () => $('dialog').close();
function form(title, kids, button, send, lead) {
  const err = h('p', { class: 'err', role: 'alert', hidden: true });
  const go = h('button', { class: 'btn go' }, button);
  const f = h('form', { onsubmit: async e => {
    e.preventDefault(); err.hidden = true;
    if (!by()) { err.textContent = 'Write your name at the top of the page first.'; err.hidden = false; return; }
    go.disabled = true;
    try { await send(new FormData(f)); shut(); } catch (x) { err.textContent = nice(x.message); err.hidden = false; err.scrollIntoView({ block: 'nearest' }); }
    go.disabled = false;
  } }, h('h2', { id: 'dt' }, title), lead && h('p', { class: 'mute' }, lead), err, kids, h('div', { class: 'row' }, go, btn('Cancel', shut)));
  $('dialog').replaceChildren(f); $('dialog').showModal(); return f;
}

function newCall(weCall = false) {
  if (!needName()) return;
  const names = h('datalist', { id: 'firms' }, me.insurers.map(n => h('option', { value: n }))), firm = field('Where do they work?', h('input', { name: 'firm', maxlength: 200, list: 'firms' })), rel = field('How are they related to the patient?', h('input', { name: 'relation', maxlength: 200 }));
  const pick = h('fieldset', { class: 'kinds' }, h('legend', {}, weCall ? 'Whom do you call?' : 'Who is on the line?'), me.kinds.map((k, i) => h('label', {}, h('input', { type: 'radio', name: 'kind', value: k.id, required: true, checked: i === 0 }), k.name)));
  const tidy = () => { const k = kind(pick.querySelector(':checked')?.value); firm.hidden = !k?.firm; rel.hidden = !['parent', 'family', 'holder'].includes(k?.id); };
  const f = form(weCall ? 'We call somebody' : 'Somebody is calling', [pick, h('div', { class: 'grid' }, field('Their name', h('input', { name: 'name', maxlength: 200, autocomplete: 'off' })), firm, rel, field('Their phone number', h('input', { name: 'phone', inputmode: 'tel', autocomplete: 'off' }), 'In case the call breaks off')), names], 'Start the call', async d => {
    const c = await api('/v1/calls', { by: by(), we_called: weCall, caller: { kind: d.get('kind'), name: d.get('name'), firm: firm.hidden ? '' : d.get('firm'), relation: rel.hidden ? '' : d.get('relation'), phone: d.get('phone') } });
    location.hash = '#/call/' + c.call_id;
  });
  pick.onchange = tidy; tidy(); f.querySelector('input').focus();
}

/* ---- today ---- */
async function today() {
  const t = await api('/v1/today'), late = t.promises.filter(p => p.late).length; me.today = t.today;
  const promise = p => h('li', { class: 'box' },
    h('div', { class: 'row apart' }, h('b', {}, p.back.name || p.patient || 'No name'), h('span', { class: p.late ? 'late' : '' }, p.late ? 'Late. ' : '', p.back.on === t.today ? 'Today' : day(p.back.on), p.back.until ? ` by ${hour(p.back.until)}` : '')),
    h('p', {}, [p.back.about, p.patient && p.patient !== p.back.name && `About ${p.patient}`, p.agency_id && agency(p.agency_id)].filter(Boolean).join('. ') + '.'),
    h('p', { class: 'mute small' }, `Promised by ${p.promised_by}`, p.tries > 0 && `. Tried ${many(p.tries, 'time')}`, '. ', h('a', { href: '#/past/' + p.call_id }, 'The call', sr(`with ${p.back.name || p.patient}`))),
    h('div', { class: 'row' }, dial(p.back.phone), me.work && btn(['Call now', sr(p.back.name)], () => callBack(p), 'go small'), me.work && btn(['Move', sr(p.back.name)], () => settle(p, true), 'small'), me.work && btn(['Take off the list', sr(p.back.name)], () => settle(p), 'small')));
  const answer = a => h('li', { class: 'box' }, h('div', { class: 'row apart' }, h('b', {}, a.work), h('span', { class: 'mute' }, agency(a.agency_id))), h('p', {}, a.sentence),
    h('div', { class: 'row' }, out('workspace', `/#/trip/${q(a.agency_id)}/${q(a.trip_id)}`, 'Open the trip'), copy(a.sentence, 'the sentence for ' + a.claim_id), me.work && btn(['Done', sr(a.claim_id)], () => form('Is this done?', field('What was done', h('input', { name: 'note', maxlength: 1000 }), 'Such as: the appeal is in the mail'), 'Done', async d => { await api(`/v1/answers/${a.seq}/done`, { by: by(), note: d.get('note') }); await draw(); say('Done.'); }), 'small')));
  return ['Today', h('div', { class: 'row' }, me.work && btn('Somebody is calling', () => newCall(), 'go big', { 'aria-keyshortcuts': 'n', title: 'Key: n' }), me.work && btn('We call somebody', () => newCall(true), 'big')),
    h('div', { class: 'facts' }, fact(late, late === 1 ? 'call back is late' : 'calls back are late'), fact(t.promises.filter(p => !p.late && p.back.on === t.today).length, 'more to call back today'), h('div', {}, h('a', { href: '#/insurers' }, h('b', {}, t.claims.toLocaleString('en-US')), `claims to phone insurers about, worth ${cash(t.cents)}`))),
    t.open.length > 0 && h('section', { class: 'stack' }, h('h2', {}, 'On the phone now'), h('ul', { class: 'stack' }, t.open.map(c => h('li', { class: 'row' }, h('a', { href: c.payer_key ? '#/insurer/' + q(c.payer_key) : '#/call/' + c.call_id }, `${c.by}, since ${when(c.started_at)}`), c.patient && `about ${c.patient}`)))),
    h('div', { class: 'two' }, h('section', { class: 'stack' }, h('h2', {}, 'Call back'), t.promises.length ? h('ul', { class: 'stack' }, t.promises.map(promise)) : h('p', { class: 'mute' }, 'No call back is promised.')),
      h('section', { class: 'stack' }, h('h2', {}, 'What insurers said, and what comes next'), t.answers.length ? h('ul', { class: 'stack' }, t.answers.map(answer)) : h('p', { class: 'mute' }, 'Nothing to do after calls to insurers.')))];
}
const fact = (n, text) => h('div', {}, h('b', {}, n.toLocaleString('en-US')), text);
async function callBack(p) {
  if (!needName()) return;
  const known = kind(p.kind) ? p.kind : 'patient';
  if (kind(known).firm) return form('Call back', [field('Their name', h('input', { name: 'name', value: p.back.name, required: true })), field('Where do they work?', h('input', { name: 'firm', required: true }))], 'Start the call', async d => { const c = await api('/v1/calls', { by: by(), we_called: true, back_id: p.back_id, caller: { kind: known, name: d.get('name'), firm: d.get('firm'), phone: p.back.phone } }); location.hash = '#/call/' + c.call_id; });
  try { const c = await api('/v1/calls', { by: by(), we_called: true, back_id: p.back_id, caller: { kind: known, name: p.back.name, phone: p.back.phone } }); location.hash = '#/call/' + c.call_id; } catch (e) { say(e.message); await draw(); }
}
const settle = (p, move) => form(move ? 'Move this call back' : 'Take this off the list', [move && h('div', { class: 'grid' }, field('New day', h('input', { type: 'date', name: 'on', value: p.back.on < me.today ? me.today : p.back.on, min: me.today, required: true })), field('By which time', h('input', { type: 'time', name: 'until', value: p.back.until }))), field('Why', h('input', { name: 'why', required: true, maxlength: 500 }), move ? 'Did they agree to it?' : 'Such as: they called us themselves')], move ? 'Move it' : 'Take it off', async d => { await api('/v1/promises/' + p.back_id, { by: by(), why: d.get('why'), move: move ? { on: d.get('on'), until: d.get('until') } : null }); await draw(); say('Saved.'); });

/* ---- one call ---- */
async function callPage(id) {
  const c = await api('/v1/calls/' + q(id));
  if (c.ended_at) { location.replace('#/past/' + q(id)); return null; }
  const k = kind(c.caller.kind), left = h('div', { class: 'stack' }), look = h('div', { class: 'stack' }), told = h('section', { class: 'stack', 'aria-live': 'polite' });
  const typed = {}; let who = c.person ? { agency_id: c.agency_id, person: c.person, name: c.patient } : null, now = c, lang = '';
  const title = `${c.we_called ? 'We call' : 'Calling'}: ${c.caller.name || k.name}`;

  /* step 1: whom is it about */
  const inputs = Object.fromEntries([['name', "The patient's name", 'As the caller says it', { autocomplete: 'off' }], ['born', 'Birth date', 'Such as 7/4/1962', { autocomplete: 'off', inputmode: 'numeric' }], ['phone', 'Phone number', 'If they give one', { autocomplete: 'off', inputmode: 'tel' }], ['number', 'Number on the letter', 'Trip, claim or bill code', { autocomplete: 'off' }]].map(([n, label, hint, more]) => [n, [h('input', { name: n, maxlength: 200, ...more }), label, hint]]));
  const hits = h('div', { class: 'stack', 'aria-live': 'polite' });
  const find = h('form', { class: 'box', onsubmit: async e => {
    e.preventDefault(); put(hits, h('p', { class: 'mute' }, 'Looking.'));
    const v = Object.fromEntries(Object.entries(inputs).map(([n, [i]]) => [n, i.value.trim()])); Object.assign(typed, v);
    try {
      const r = await api(`/v1/calls/${q(id)}/find`, v);
      put(hits, r.people.length ? h('ul', { class: 'stack' }, r.people.map(p => h('li', { class: 'row apart box' }, h('div', { class: 'stack' }, h('b', {}, p.name), h('span', { class: 'mute' }, `${agency(p.agency_id)}, ${many(p.rides, 'ride')}`), matches(p.facts)), btn(['This one', sr(p.name)], () => { who = p; check({}); }, 'go')))) : h('p', {}, 'Nobody in the books matches this. Ask them to spell the name, or ask for the number on the letter.'),
        r.more ? h('p', { class: 'mute' }, 'There are more. Ask for the birth date.') : '');
    } catch (x) { put(hits, h('p', { class: 'err', role: 'alert' }, nice(x.message))); }
  } }, h('h2', {}, 'Whom is it about?'), h('div', { class: 'grid' }, Object.values(inputs).map(([i, label, hint]) => field(label, i, hint))), h('div', { class: 'row' }, h('button', { class: 'btn go' }, 'Look up')), hits);

  /* step 2: is it really them */
  const matches = facts => h('span', { class: 'match' }, facts.map(f => tag(f.good, `${fname[f.what]} ${f.good ? 'matches' : 'does not match'}`)));
  async function check(said, proof = '') {
    try {
      const r = await api(`/v1/calls/${q(id)}/check`, { agency_id: who.agency_id, person: who.person, said: { ...said, ...Object.fromEntries(Object.entries(typed).filter(([n, v]) => v && !(n in said) && (n !== 'phone' || v.replace(/\D/g, '').length > 3))) }, proof });
      for (const n in typed) delete typed[n];
      now = r.call; await show(r.may);
    } catch (x) { say(nice(x.message)); }
  }
  function questions(may) {
    const given = now.facts.filter(f => f.good).map(f => f.what), wrong = now.facts.filter(f => !f.good).length;
    if (may.needs === 'check' && wrong >= 3) return h('div', { class: 'may' }, h('h2', {}, 'Too many answers did not match'), h('p', {}, may.tell));
    if (may.needs === 'check') {
      const open = me.facts.filter(f => !given.includes(f.id)), first = open.find(f => f.id === 'name' || f.id === 'born') ?? open[0];
      const pick = h('select', { name: 'what' }, open.map(f => h('option', { value: f.id }, f.ask))), answer = h('input', { name: 'answer', autocomplete: 'off', required: true });
      pick.value = first.id; const hint = h('span', { class: 'hint' }, first.hint); pick.onchange = () => { hint.textContent = me.facts.find(f => f.id === pick.value).hint; answer.value = ''; };
      return h('form', { class: 'box', onsubmit: e => { e.preventDefault(); check({ [pick.value]: answer.value }); } }, h('h2', {}, 'Is it really them?'), h('p', {}, 'Ask, and type what they say. Never read the answer to them. The name, the birth date and one more have to match.'), h('div', { class: 'grid' }, field('Ask', pick), h('label', { class: 'field' }, 'They say', answer, hint)), h('div', { class: 'row' }, h('button', { class: 'btn go' }, 'Compare'), wrong > 0 && h('span', { class: 'late' }, `${wrong} of 3 wrong answers`)));
    }
    const box = h('input', { name: 'proof', required: true, maxlength: 500, autocomplete: 'off' });
    if (may.needs === 'paper' || may.needs === 'yes') return h('form', { class: 'box', onsubmit: e => { e.preventDefault(); check({}, box.value); } }, h('h2', {}, may.needs === 'yes' ? 'Did the patient say yes?' : 'Is the paper here?'), h('p', {}, may.tell), field(may.asks, box), h('div', { class: 'row' }, h('button', { class: 'btn go' }, 'Write it down')));
    return '';
  }

  /* step 3: what may be said */
  async function show(may) {
    find.hidden = true; put(look, h('div', { class: 'box' }, h('div', { class: 'row apart' }, h('h2', {}, now.patient), btn('Somebody else is meant', () => { who = null; find.hidden = false; put(look); put(told); inputs.name[0].focus(); }, 'small')), h('p', { class: 'mute' }, agency(now.agency_id)), matches(now.facts), now.proof && h('p', {}, h('b', {}, 'Written down: '), now.proof)), questions(may));
    if (may.level === 'nothing') { put(told, may.needs ? '' : h('div', { class: 'may' }, h('h2', {}, 'Say nothing about the patient'), h('p', {}, may.tell), h('p', { class: 'mute small' }, may.rule))); look.querySelector('[name=answer],[name=proof]')?.focus(); return; }
    const t = await api(`/v1/calls/${q(id)}/told?lang=${lang}`); lang = t.language;
    const head = { all: 'You may talk about everything here', money: 'You may talk about what is owed, and why. Not about the care or the places.', claim: 'You may talk about what stands on the claim' }[t.may.level];
    const owes = t.rides.filter(r => r.owes_cents > 0 && r.state !== 'agency');
    put(told, h('div', { class: 'may yes', tabindex: -1 }, h('h2', {}, head), t.may.level !== 'claim' && h('p', {}, owes.length ? `${cash(t.owes_cents)} is open, on ${many(owes.length, 'ride')}.` : 'Nothing is due from the patient.'), h('p', { class: 'mute small' }, t.may.rule)),
      (t.wishes.length > 0 || t.left_out > 0) && h('div', { class: 'may' }, h('h2', {}, 'The patient asked for this'), t.left_out > 0 && h('p', {}, h('b', {}, `${many(t.left_out, 'ride')} left out. This caller must not hear of ${t.left_out === 1 ? 'it' : 'them'}, and not that something is missing.`)), t.wishes.map(w => h('p', {}, w))),
      t.not_theirs > 0 && h('div', { class: 'do' }, h('p', {}, h('b', {}, `${many(t.not_theirs, 'ride')} not shown, because ${t.not_theirs === 1 ? 'it was' : 'they were'} never billed to ${now.caller.firm}. `), t.others.length > 0 && `Billed to: ${t.others.join(', ')}. If that is the same company, start a new call with that name. If not, say nothing about ${t.not_theirs === 1 ? 'it' : 'them'}.`)),
      t.unasked && h('div', { class: 'do' }, h('p', {}, 'Privacy did not answer, so a wish of the patient may be missing here. ', out('privacy', '/', 'Look in Privacy'))),
      h('div', { class: 'row' }, h('span', { id: 'll' }, 'Language of the sentences'), h('div', { class: 'row', role: 'group', 'aria-labelledby': 'll' }, [['en', 'English'], ['es', 'Español']].map(([v, n]) => btn(n, async () => { lang = v; await show(may); }, 'small' + (lang === v ? ' go' : ''), { 'aria-pressed': String(lang === v) })))),
      t.contact && h('details', { class: 'know' }, h('summary', {}, 'Address and phone on file. Ask first, then compare'), h('dl', { class: 'at' }, h('div', {}, h('dt', {}, 'Address'), h('dd', {}, `${t.contact.street}, ${t.contact.city}, ${t.contact.state} ${t.contact.zip}`)), h('div', {}, h('dt', {}, 'Phone'), h('dd', {}, t.contact.phones.map(tel).join(', ') || 'None')))),
      t.rides.map((r, i) => ride(t, r, i === 0 || t.rides.length < 3)),
      t.before.length > 0 && h('section', { class: 'stack' }, h('h2', {}, 'Earlier calls'), h('ul', { class: 'log' }, t.before.map(b => h('li', {}, h('b', {}, `${when(b.started_at)}, ${b.we_called ? 'we called' : 'called us'}: ${b.caller.name || kind(b.caller.kind)?.name}`), h('br'), b.reasons.map(x => named(me.reasons, x)).join(', '), b.note && [h('br'), b.note], b.proof && [h('br'), h('span', { class: 'mute' }, 'Written down: ' + b.proof)])))));
    told.querySelector('.may').focus({ preventScroll: true });
  }

  /* the right side: never drawn again while the call goes on, so that nothing typed is lost */
  const back = h('div', { class: 'stack', hidden: true }, h('div', { class: 'grid' }, field('Day', h('input', { type: 'date', name: 'on', min: me.today, value: add(me.today, 1) })), field('By which time', h('input', { type: 'time', name: 'until' }))), field('Number', h('input', { name: 'bphone', inputmode: 'tel', value: tel(c.caller.phone) })), field('What to say then', h('input', { name: 'about', maxlength: 200 })));
  const outcomes = me.outcomes.filter(o => c.we_called || !['voicemail', 'nobody'].includes(o.id));
  const err = h('p', { class: 'err', role: 'alert', hidden: true }), clock = h('span', { class: 'time' });
  const tick = () => { const s = Math.max(0, Math.floor((Date.now() - Date.parse(c.started_at)) / 1000)); clock.textContent = `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`; };
  clearInterval(ticking); ticking = setInterval(tick, 1000); tick();
  const end = h('form', { class: 'box', onsubmit: async e => {
    e.preventDefault(); err.hidden = true; const d = new FormData(end);
    try {
      await api(`/v1/calls/${q(id)}/end`, { reasons: d.getAll('reason'), note: d.get('note'), outcome: d.get('outcome') ?? '', back: d.get('outcome') === 'back' ? { on: d.get('on'), until: d.get('until'), phone: d.get('bphone'), name: c.caller.name, about: d.get('about') } : null });
      clearInterval(ticking); location.hash = '#/'; say('The call is written down.');
    } catch (x) { err.textContent = nice(x.message); err.hidden = false; err.scrollIntoView({ block: 'nearest' }); }
  } }, h('div', { class: 'row apart' }, h('h2', {}, 'This call'), clock), h('p', {}, h('b', {}, k.name), c.caller.name && [h('br'), c.caller.name], c.caller.firm && [h('br'), c.caller.firm], c.caller.relation && [h('br'), c.caller.relation], c.caller.phone && [h('br'), dial(c.caller.phone)]),
    h('fieldset', { class: 'chips' }, h('legend', {}, 'What is it about?'), me.reasons.map(r => h('label', {}, h('input', { type: 'checkbox', name: 'reason', value: r.id }), h('span', {}, r.name)))),
    field('What somebody has to know tomorrow', h('textarea', { name: 'note', maxlength: 4000 })),
    h('fieldset', { class: 'ticks', onchange: e => { back.hidden = e.target.value !== 'back'; } }, h('legend', {}, 'How does it end?'), outcomes.map(o => h('label', { class: 'tick' }, h('input', { type: 'radio', name: 'outcome', value: o.id }), h('span', {}, o.name)))), back, err, h('button', { class: 'btn go' }, 'End the call'));

  const nothing = k.level === 'nothing';
  left.append(...[c.we_called && !nothing && h('div', { class: 'know' }, h('h2', {}, 'When somebody answers'), h('p', {}, `Ask for ${c.caller.name || 'them'} by name. Give your own name and the agency's. Do not say what it is about until the answers match.`), c.agency_id && h('p', {}, h('b', {}, 'On a machine, only this: '), `“This is ${by() || 'your name'}, calling for ${agency(c.agency_id)}. Please call us back at ${me.agencies.find(a => a.agency_id === c.agency_id)?.phone ?? 'our number'}. Thank you.”`)),
    nothing ? h('div', { class: 'may' }, h('h2', {}, 'Say nothing about any patient'), h('p', {}, k.tell), h('p', { class: 'mute small' }, k.rule), out('privacy', '/', 'Open Privacy')) : find, look, told].filter(Boolean));
  if (who && !nothing) queueMicrotask(async () => { try { const r = await api(`/v1/calls/${q(id)}/check`, { agency_id: who.agency_id, person: who.person, said: {}, proof: '' }); now = r.call; await show(r.may); } catch (x) { say(x.message); } });
  return [title, h('div', { class: 'desk' }, left, h('aside', { 'aria-label': 'This call' }, end))];
}
const fname = { name: 'The name', born: 'The birth date', street: 'The address', zip: 'The ZIP code', phone: 'The phone number', day: 'The day of the ride', member: 'The card number', number: 'The number on the letter' };
function ride(t, r, open) {
  const m = r.money, sum = [['Full price', m.charged_cents], ['Paid by insurance', -m.insurers_paid_cents], ['Taken off', -m.taken_off_cents], ['Forgiven', -m.written_off_cents], ['Paid by the patient', -m.patient_paid_cents], ['With a collection agency', -m.collections_cents], ['Other', -m.other_cents]].filter(([, c], i) => i === 0 || c);
  const agencyID = t.agency_id;
  return h('details', { class: 'ride', open }, h('summary', {}, h('b', {}, r.head || (r.from ? `${r.from} to ${r.to}` : 'A ride')), h('span', { class: 'mute' }, `Ride of ${day(r.service_date)}`)), h('div', {},
    r.ask.length > 0 && h('div', { class: 'do' }, h('h2', {}, 'Ask now, while they are on the line'), r.ask.map(a => h('p', {}, a))),
    r.say.length > 0 && h('ul', { class: 'say', lang: t.language }, r.say.map(s => h('li', {}, s))),
    t.may.level !== 'claim' && m.charged_cents > 0 && h('div', { class: 'sum' }, sum.map(([n, c]) => h('div', {}, h('span', {}, n), h('span', { class: 'num' }, cash(c)))), r.rest_cents > 0 && h('div', {}, h('span', {}, 'Still with the insurance'), h('span', { class: 'num' }, cash(-r.rest_cents))), h('div', {}, h('span', {}, r.state === 'wait' ? 'Not settled yet' : 'Left to pay'), h('span', { class: 'num' }, cash(m.open_cents - r.rest_cents)))),
    r.lines && h('ul', { class: 'mute' }, r.lines.map(l => h('li', {}, `${l.what}: ${cash(l.cents)}`))),
    r.claims && table('Claims of the ride of ' + day(r.service_date), ['Insurer', 'Claim', 'Sent', 'Accepted', 'Answer'], r.claims.map(c => [c.payer, groups(c.number), day(c.sent_on), day(c.accepted_on), c.result ? `${c.result === 'paid' ? 'Paid' : c.result === 'denied' ? 'Denied' : c.result}, ${day(c.answered_on)}` : 'Waiting'])),
    r.has_code && t.may.level !== 'claim' && h('p', {}, 'They can pay, set up parts, give an insurance or ask for help on the website, with the code on the letter. Never take a card number by phone.'),
    h('p', { class: 'row' }, r.has_code && out('patients', `/staff/${q(agencyID)}/trip/${q(r.trip_id)}`, 'Open the bill to change something'), out('workspace', `/#/trip/${q(agencyID)}/${q(r.trip_id)}`, 'Open the trip'))));
}

/* ---- calls that have ended ---- */
async function past(id) {
  const c = await api('/v1/calls/' + q(id)); if (!c.ended_at && !c.payer_key) { location.replace('#/call/' + q(id)); return null; }
  const k = kind(c.caller.kind);
  return [`Call of ${when(c.started_at)}`, h('dl', { class: 'at box' }, [['Who', [k?.name, c.caller.name, c.caller.firm, c.caller.relation].filter(Boolean).join(', ')], ['Direction', c.we_called ? 'We called them' : 'They called us'], ['At the desk', c.by], ['About', c.patient ? `${c.patient}, ${agency(c.agency_id)}` : ''], ['Reasons', c.reasons.map(r => named(me.reasons, r)).join(', ')], ['Ended', c.ended_at ? `${named(me.outcomes, c.outcome)}, ${when(c.ended_at)}` : 'Still going on'], ['Reference', c.talk.reference], ['On hold', c.talk.hold_minutes ? many(c.talk.hold_minutes, 'minute') : '']].filter(([, v]) => v).map(([n, v]) => h('div', {}, h('dt', {}, n), h('dd', {}, v)))),
    c.facts.length > 0 && h('p', { class: 'match' }, c.facts.map(f => tag(f.good, `${fname[f.what]} ${f.good ? 'matched' : 'did not match'}`))), c.proof && h('p', {}, h('b', {}, 'Written down: '), c.proof),
    c.note && h('div', { class: 'know' }, h('h2', {}, 'Note'), h('p', {}, c.note)), c.later?.length > 0 && h('section', { class: 'stack' }, h('h2', {}, 'Added later'), h('ul', { class: 'log' }, c.later.map(n => h('li', {}, h('b', {}, `${when(n.at)}, ${n.by}`), h('br'), nice(n.text))))),
    h('div', { class: 'row' }, me.work && c.ended_at && btn('Add a note', () => form('Add a note', field('Note', h('textarea', { name: 'text', required: true, maxlength: 4000 })), 'Add it', async d => { await api(`/v1/calls/${q(id)}/notes`, { by: by(), text: d.get('text') }); await draw(); say('Added.'); }, 'A call that has ended stays as it was. This stands below it.')), h('a', { href: '#/calls' }, 'All calls'))];
}
async function calls() {
  const p = new URLSearchParams(location.hash.split('?')[1]), rows = h('div'); let last = '';
  const row = c => [when(c.started_at), c.we_called ? 'Out' : 'In', c.payer_key ? 'Insurer about claims' : [kind(c.caller.kind)?.name, c.caller.name].filter(Boolean).join(', '), c.patient, c.by, c.ended_at ? named(me.outcomes, c.outcome) : 'On the phone now', h('a', { href: c.payer_key && !c.ended_at ? '#/insurer/' + q(c.payer_key) : '#/past/' + c.call_id }, 'Open', sr(`the call of ${when(c.started_at)}`))];
  const list = []; const more = btn('Show more', () => load(), '', { hidden: true });
  const load = async () => { const r = await api('/v1/calls?' + new URLSearchParams({ from: p.get('from') ?? '', to: p.get('to') ?? '', kind: p.get('kind') ?? '', before: last })); list.push(...r.calls); last = list.at(-1)?.call_id ?? ''; more.hidden = !r.more; rows.replaceChildren(table('Calls', ['When', '', 'Who', 'Patient', 'At the desk', 'End', ''], list.map(row), 'No calls on these days.')); };
  await load();
  const f = h('form', { class: 'grid', onsubmit: e => { e.preventDefault(); location.hash = '#/calls?' + new URLSearchParams([...new FormData(f)].filter(([, v]) => v)); } }, field('From', h('input', { type: 'date', name: 'from', value: p.get('from') ?? '' })), field('To', h('input', { type: 'date', name: 'to', value: p.get('to') ?? '' })), field('Who', h('select', { name: 'kind' }, [['', 'Everybody'], ['insurers', 'Insurers about claims'], ...me.kinds.map(k => [k.id, k.name])].map(([v, n]) => h('option', { value: v, selected: v === (p.get('kind') ?? '') }, n)))), h('button', { class: 'btn go' }, 'Show'));
  return ['Calls', f, rows, more];
}

/* ---- insurers ---- */
async function insurers() {
  const { insurers: list } = await api('/v1/insurers'), busy = list.filter(x => x.claims || x.asked);
  return ['Insurers', h('p', { class: 'mute' }, 'Claims that should have had an answer by now. One call can settle many of them.'),
    table('Insurers', ['Insurer', 'Claims to ask about', 'Worth', 'Oldest', 'Asked, still waiting', 'Usual hold', ''], busy.map(x => [h('b', {}, x.name), h('span', { class: 'num' }, x.claims.toLocaleString('en-US')), cash(x.cents), x.oldest_sent_on ? `${day(x.oldest_sent_on)}, ${many(old(x.oldest_sent_on), 'day')} ago` : '', x.asked || '', [x.calls ? many(Math.round(x.hold_minutes), 'minute') : 'Not known', x.on_the_phone?.length ? h('div', { class: 'late' }, `${x.on_the_phone.join(', ')} is on the phone with them`) : ''], h('a', { href: '#/insurer/' + q(x.payer_key) }, 'Open', sr(x.name))]), 'No claim has waited too long.'),
    list.length > busy.length && h('details', {}, h('summary', {}, `${many(list.length - busy.length, 'insurer')} with nothing to ask`), h('ul', {}, list.filter(x => !busy.includes(x)).map(x => h('li', {}, h('a', { href: '#/insurer/' + q(x.payer_key) }, x.name)))))];
}
async function insurer(key) {
  const s = await api('/v1/insurers/' + q(key)), open = s.calls.find(c => !c.ended_at && c.by === by()) ?? s.calls.find(c => !c.ended_at), mine = open && open.by === by(), base = '/v1/insurers/' + q(key);
  const reach = () => form('How to reach ' + s.name, [h('div', { class: 'grid' }, field('Phone', h('input', { name: 'phone', inputmode: 'tel', value: tel(s.reach.phone) })), field('Claims on one call', h('input', { name: 'most', inputmode: 'numeric', pattern: '[0-9]{0,3}', value: s.reach.most_claims || '' }), 'Empty: no limit known')), field('Open', h('input', { name: 'hours', maxlength: 300, value: s.reach.hours })), field('What helps', h('textarea', { name: 'tips', maxlength: 2000 }, s.reach.tips), 'Which keys to press, what the machine asks for, when they answer fast')], 'Save', async d => { await api(base, { by: by(), version: s.version, reach: { phone: d.get('phone'), hours: d.get('hours'), tips: d.get('tips'), most_claims: Number(d.get('most') || 0) } }); await draw(); say('Saved.'); });
  const start = async () => { if (!needName()) return; try { await api(base + '/calls', { by: by() }); await draw(); say('The call is running.'); } catch (e) { say(e.message); } };
  const limit = s.reach.most_claims, first = limit && s.claims.length > limit ? limit : 0;
  const one = (c, i) => {
    const facts = [['Birth date', day(c.born)], ['Member number', [groups(c.member_id), h('span', { class: 'mute small' }, spell(c.member_id))]], ['Day of the ride', day(c.service_date)], ['Charge', cash(c.cents)], ['Our claim number', groups(c.claim_id)], ['Codes', c.codes.join(', ')], ['Diagnoses', c.diagnoses.join(', ')], ['Sent', `${day(c.sent_on)}, ${many(old(c.sent_on), 'day')} ago`], ['Approval', c.approval && groups(c.approval)], ['Replaces their claim', c.replaces && groups(c.replaces)], ['Last day to file', c.file_by && h('span', { class: c.soon ? 'late' : '' }, day(c.file_by))]].filter(([, v]) => v);
    const here = open && c.last?.call_id === open.call_id, box = h('div');
    return h('li', { class: 'claim' + (here ? ' done' : '') }, h('h3', {}, h('span', {}, c.patient), h('span', { class: 'mute' }, agency(c.agency_id))),
      first && i === first ? h('p', { class: 'late' }, `They usually stop after ${many(limit, 'claim')}. From here on it may take a second call.`) : '',
      h('dl', { class: 'at' }, facts.map(([n, v]) => h('div', {}, h('dt', {}, n), h('dd', {}, v)))),
      h('p', {}, c.why, c.proof && [' If they say that they do not have it: ', h('b', {}, `they accepted it on ${day(c.accepted_on)}. `), h('span', { class: 'mute' }, c.proof)]),
      c.last && h('p', { class: here ? 'good' : 'mute' }, `${here ? 'Written down' : `Said on ${when(c.last.at)}`}: ${named(me.results, c.last.said.result)}${c.last.said.on ? ', ' + day(c.last.said.on) : ''}${c.last.said.text ? '. ' + c.last.said.text : ''}${here ? '' : `. Look again on ${day(c.last.again_on)}`}`),
      mine && h('fieldset', { class: 'pickone' }, h('legend', {}, 'What do they say?'), h('div', { class: 'row' }, me.results.map(r => btn([r.name, sr('about ' + c.patient)], () => answer(c, r, box), 'small')))), box);
  };
  const answer = (c, r, box) => {
    const err = h('p', { class: 'err', role: 'alert', hidden: true }), w = r.id, on = { working: 'When do they expect to finish?', paid: 'On which day?', denied: 'On which day?' }[w];
    const f = h('form', { class: 'know', onsubmit: async e => {
      e.preventDefault(); err.hidden = true; const d = new FormData(f), money = String(d.get('cents') ?? '').replace(/[$,\s]/g, '');
      try { if (money && !/^\d+(\.\d\d)?$/.test(money)) throw new Error('Write the amount like 612.44.'); await api(`/v1/calls/${q(open.call_id)}/answers`, { agency_id: c.agency_id, claim_id: c.claim_id, trip_id: '', result: w, on: d.get('on') ?? '', cents: money ? Math.round(Number(money) * 100) : 0, check: d.get('check') ?? '', number: d.get('number') ?? '', text: d.get('text') ?? '' }); await draw(); say(`Written down for ${c.patient}.`); } catch (x) { err.textContent = nice(x.message); err.hidden = false; }
    } }, h('h3', {}, r.name), h('div', { class: 'grid' }, on && field(on, h('input', { type: 'date', name: 'on', ...(w === 'working' ? { min: me.today } : { max: me.today }) })), w === 'paid' && field('How much?', h('input', { name: 'cents', inputmode: 'decimal', autocomplete: 'off' })), w === 'paid' && field('Number of the check or transfer', h('input', { name: 'check', autocomplete: 'off' })), w !== 'missing' && field('Their claim number', h('input', { name: 'number', autocomplete: 'off' }))), ['denied', 'needs', 'other', 'missing'].includes(w) && field(w === 'denied' ? 'Why? In their words' : w === 'needs' ? 'What do they want, and where to?' : 'Their words', h('textarea', { name: 'text', maxlength: 1000 })), err, h('div', { class: 'row' }, h('button', { class: 'btn go' }, 'Write it down'), btn('Cancel', () => box.replaceChildren())));
    box.replaceChildren(f); f.querySelector('input,textarea').focus();
  };
  const finish = () => form('End the call', [h('fieldset', { class: 'ticks', onchange: e => { rest.hidden = e.target.value === 'no'; } }, h('legend', {}, 'Did somebody speak with you?'), [['yes', 'Yes'], ['no', 'No, I gave up']].map(([v, n], i) => h('label', { class: 'tick' }, h('input', { type: 'radio', name: 'reached', value: v, checked: i === 0 }), h('span', {}, n)))), rest, field('Minutes on hold', h('input', { name: 'hold', inputmode: 'numeric', pattern: '[0-9]{0,3}' })), field('Note', h('textarea', { name: 'note', maxlength: 4000 }))], 'End the call', async d => { await api(`/v1/calls/${q(open.call_id)}/finish`, { reached: d.get('reached') === 'yes', talk: { rep: d.get('rep'), reference: d.get('ref'), no_reference: d.get('none') === 'on', hold_minutes: Number(d.get('hold') || 0) }, note: d.get('note') }); clearInterval(ticking); await draw(); say('The call is written down.'); }, 'Before you hang up, ask for the name and the reference number. Later they are the only proof.');
  const rest = h('div', { class: 'stack' }, field('Who spoke with you?', h('input', { name: 'rep', maxlength: 200, autocomplete: 'off' })), field('Reference number of the call', h('input', { name: 'ref', maxlength: 200, autocomplete: 'off' })), h('label', { class: 'tick' }, h('input', { type: 'checkbox', name: 'none' }), h('span', {}, 'They gave no number')));
  const clock = h('span', { class: 'time' }); clearInterval(ticking); if (open) { const tick = () => { const n = Math.max(0, Math.floor((Date.now() - Date.parse(open.started_at)) / 1000)); clock.textContent = `${Math.floor(n / 60)}:${String(n % 60).padStart(2, '0')}`; }; tick(); ticking = setInterval(tick, 1000); }
  return [s.name, h('div', { class: 'two' }, h('div', { class: 'box' }, h('h2', {}, 'Reach them'), s.reach.phone ? h('p', { class: 'time' }, dial(s.reach.phone)) : h('p', { class: 'mute' }, 'No number yet. The patient’s card or a payment notice has one.'), s.reach.hours && h('p', {}, s.reach.hours), s.reach.tips && h('p', {}, s.reach.tips), h('div', { class: 'row' }, me.work && !open && s.claims.length > 0 && btn('Start the call', start, 'go'), me.work && btn('Change', reach, 'small'))),
    h('div', { class: 'box' }, h('h2', {}, 'Who we are'), s.us.length ? s.us.map(u => h('dl', { class: 'at' }, h('div', {}, h('dt', {}, 'Agency'), h('dd', {}, u.name)), h('div', {}, h('dt', {}, 'NPI'), h('dd', {}, groups(u.npi))), h('div', {}, h('dt', {}, 'Tax ID'), h('dd', {}, groups(u.tax_id))), h('div', {}, h('dt', {}, 'Address'), h('dd', {}, u.address)))) : h('p', { class: 'mute' }, 'No claim to ask about.'))),
    open && h('div', { class: mine ? 'may yes' : 'may' }, h('div', { class: 'row apart' }, h('h2', {}, mine ? 'You are on the phone with them' : `${open.by} is on the phone with them`), clock), mine ? h('p', {}, 'Write down each answer as it comes. End the call with the name and the reference number.') : h('p', {}, 'Ask them to add your claims to the call.'), mine && h('div', { class: 'row' }, btn('End the call', finish, 'go'))),
    h('section', { class: 'stack' }, h('h2', {}, s.claims.length ? `${many(s.claims.length, 'claim')} to ask about` : 'Nothing to ask about'), h('ul', { class: 'stack' }, s.claims.map(one))),
    s.asked.length > 0 && h('details', { class: 'stack', open: !!open }, h('summary', {}, `${many(s.asked.length, 'claim')} asked about already`), h('ul', { class: 'stack' }, s.asked.map(one))),
    s.calls.some(c => c.ended_at) && h('section', { class: 'stack' }, h('h2', {}, 'Last calls'), table('Last calls', ['When', 'By', 'Spoke with', 'Reference', 'Hold', ''], s.calls.filter(c => c.ended_at).map(c => [when(c.started_at), c.by, c.talk.rep || 'Nobody', c.talk.reference || 'None', c.talk.hold_minutes ? many(c.talk.hold_minutes, 'minute') : '', h('a', { href: '#/past/' + c.call_id }, 'Open', sr(`the call of ${when(c.started_at)}`))])))];
}

/* ---- numbers ---- */
async function numbers() {
  const days = Number(new URLSearchParams(location.hash.split('?')[1]).get('days') || 30), n = await api('/v1/numbers?days=' + days);
  const bars = (list, name) => { const top = Math.max(1, ...list.map(x => x.count)); return list.length ? h('ul', { class: 'bars' }, list.map(x => { const i = h('i'); i.style.width = `${100 * x.count / top}%`; return h('li', {}, h('span', {}, name(x.id)), h('span', { class: 'where' }, i), h('span', { class: 'num' }, x.count)); })) : h('p', { class: 'mute' }, 'No calls yet.'); };
  return ['Numbers', h('div', { class: 'row', role: 'group', 'aria-label': 'How many days' }, [7, 30, 90, 365].map(d => h('a', { href: '#/numbers?days=' + d, class: 'btn' + (d === days ? ' go' : ''), 'aria-current': d === days ? 'true' : null }, many(d, 'day')))),
    h('div', { class: 'facts' }, fact(n.calls_in, 'calls came in'), fact(n.calls_out, 'calls we made'), h('div', {}, h('b', {}, n.minutes.toFixed(1)), 'minutes for a call with a person'), fact(n.promises_kept, 'calls back in time'), fact(n.promises_late, 'calls back too late'), fact(n.not_matched, 'callers who did not match the books'), fact(n.claims_answered, 'claims answered by phone'), h('div', {}, h('b', {}, (n.hold_minutes / 60).toFixed(1)), 'hours on hold with insurers')),
    h('div', { class: 'two' }, h('section', { class: 'stack' }, h('h2', {}, 'Why people call'), h('p', { class: 'mute' }, 'The longest line is where a clearer letter saves the most calls.'), bars(n.reasons, x => named(me.reasons, x))), h('section', { class: 'stack' }, h('h2', {}, 'Who calls'), bars(n.kinds, x => kind(x)?.name ?? x), h('h2', {}, 'At which hour'), bars(n.hours, x => hour(x + ':00'))))];
}

/* ---- pages ---- */
const pages = [['', 'Today', today], ['insurers', 'Insurers', insurers], ['calls', 'Calls', calls], ['numbers', 'Numbers', numbers]];
let drawn = 0;
async function draw() {
  const n = ++drawn, [name, id] = location.hash.replace(/^#\/?/, '').split('?')[0].split('/'), at = name === 'insurer' ? 'insurers' : name === 'past' ? 'calls' : name === 'call' ? '' : name;
  $('nav').replaceChildren(...pages.map(([p, t]) => h('a', { href: '#/' + p, 'aria-current': p === at ? 'page' : null }, t)));
  try {
    const made = name === 'call' ? await callPage(decodeURIComponent(id)) : name === 'past' ? await past(decodeURIComponent(id)) : name === 'insurer' ? await insurer(decodeURIComponent(id)) : await (pages.find(p => p[0] === name) ?? pages[0])[2]();
    if (n !== drawn || !made) return;
    if (name !== 'call' && name !== 'insurer') clearInterval(ticking);
    const [title, ...kids] = made, back = document.activeElement?.closest?.('main') ? null : document.activeElement;
    document.title = `${title}, phone desk`; $('main').replaceChildren(h('h1', {}, title), ...kids.flat().filter(Boolean)); if (!back || back === document.body) $('main').focus({ preventScroll: true });
  } catch (e) { if (n === drawn) $('main').replaceChildren(h('h1', {}, 'This did not work'), h('p', { class: 'err', role: 'alert' }, nice(e.message)), h('p', {}, h('a', { href: '#/' }, 'Back to today'))); }
}
addEventListener('hashchange', async () => { shut(); await draw(); scrollTo(0, 0); });
addEventListener('keydown', e => { if (e.key === 'n' && !e.ctrlKey && !e.metaKey && !e.altKey && me?.work && !$('dialog').open && !e.target.closest('input,textarea,select') && !location.hash.startsWith('#/call/')) { e.preventDefault(); newCall(); } });
try {
  me = await api('/v1/me');
  if (me.you) $('byline').hidden = true; else { try { $('by').value = localStorage.getItem('calls-by') ?? ''; } catch { /* not allowed here */ } $('by').onchange = () => { try { localStorage.setItem('calls-by', $('by').value.trim()); } catch { /* not allowed here */ } }; }
  await draw();
} catch (e) { $('main').replaceChildren(h('h1', {}, 'The phone desk did not open'), h('p', { class: 'err', role: 'alert' }, e.message)); }
