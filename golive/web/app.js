/* The golive screen. Every word from outside is put on the page as text, never as HTML. */
const $ = id => document.getElementById(id);
const h = (tag, props = {}, ...kids) => {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) { if (v == null || v === false) continue; if (k.startsWith('on')) e.addEventListener(k.slice(2), v); else if (k === 'value') e.value = v; else e.setAttribute(k, v === true ? '' : v); }
  e.append(...kids.flat(9).filter(x => x != null && x !== false && x !== '' && x !== 0)); return e;
};
const api = async (path, data) => {
  let r; try { r = await fetch(path, data === undefined ? {} : { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) }); } catch { throw new Error('The program did not answer. Nothing was changed.'); }
  const out = await r.json().catch(() => ({ error: 'The program did not answer.' })); if (!r.ok) throw new Error(out.error ?? out.message ?? 'Something went wrong.'); return out;
};
const day = s => { if (!s) return ''; const [y, m, d] = s.split('-').map(Number); return new Date(y, m - 1, d).toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' }); };
const nice = s => String(s).replace(/\b\d{4}-\d\d-\d\d\b/g, day); // days inside a sentence
const left = on => { const n = Math.round((Date.parse(on) - Date.parse(today)) / 864e5); return n < 0 ? `${-n} ${n === -1 ? 'day' : 'days'} late` : n === 0 ? 'Today' : n === 1 ? 'Tomorrow' : `${n} days left`; };
const add = (on, n) => new Date(Date.parse(on) + n * 864e5).toISOString().slice(0, 10);
const many = (n, one, more = one + 's') => `${n.toLocaleString('en-US')} ${n === 1 ? one : more}`;
const btn = (text, onclick, kind = '') => h('button', { type: 'button', class: 'btn ' + kind, onclick }, text);
const table = (label, heads, rows, none = 'Nothing here.') => rows.length ? h('div', { class: 'scroll', tabindex: 0, role: 'region', 'aria-label': label }, h('table', { 'aria-label': label }, h('thead', {}, h('tr', {}, heads.map(x => h('th', { scope: 'col' }, x || h('span', { class: 'sr' }, 'Action'))))), h('tbody', {}, rows.map(r => h('tr', {}, r.map(c => h('td', {}, c))))))) : h('p', { class: 'mute' }, none);
const sr = t => h('span', { class: 'sr' }, ' ' + t);
let me, all, today = '', quiet, wide = false;
const by = () => me.you || $('by').value.trim();
const say = text => { $('say').textContent = text; clearTimeout(quiet); quiet = setTimeout(() => { $('say').textContent = ''; }, 6000); };
const role = id => me.roles.find(r => r.id === id);
const partName = id => id === 'us' ? 'Our own' : all.parts[id]?.title ?? id;
const words = { open: ['Not asked yet', 'unknown'], asked: ['Asked', 'wait'], change: ['The program has to change', 'bad'], changed: ['Its words changed. Read it again', 'bad'], settled: ['Settled', 'good'], accepted: ['It stays so', 'decided'], know: ['Good to know', 'decided'], gone: ['Gone', 'unknown'] };
const tag = it => { const [t, c] = words[it.state]; return h('span', { class: 'tag ' + c }, it.state === 'open' && ['build', 'owner'].includes(it.who) ? 'Open' : t); };
/* The parts write Markdown. Bold, code and links are shown, the rest is plain text. */
const marks = s => { const out = []; let at = 0; for (const m of s.matchAll(/\*\*(.+?)\*\*|`([^`]+)`|\[([^\]]*)\]\(([^)\s]*)\)/g)) { out.push(s.slice(at, m.index)); at = m.index + m[0].length; out.push(m[1] ? h('b', {}, marks(m[1])) : m[2] ? h('code', {}, m[2]) : /^https?:/.test(m[4]) ? h('a', { href: m[4], target: '_blank', rel: 'noopener noreferrer' }, marks(m[3]), sr('(opens a new tab)')) : h('span', {}, marks(m[3]))); } out.push(s.slice(at)); return out; };
const plain = s => s.replace(/\*\*|`/g, '').replace(/\[([^\]]*)\]\([^)\s]*\)/g, '$1');
const brief = it => { const t = plain(it.text); return t.length > 70 ? t.slice(0, 67).replace(/\s+\S*$/, '') + ' ...' : t; };
const when = at => new Date(at).toLocaleString('en-US', { dateStyle: 'medium', timeStyle: 'short' });

/* ---- dialogs ---- */
$('dialog').onclose = () => { if (!$('dialog').open) $('dialog').replaceChildren(); };
function box(title, ...kids) { $('dialog').replaceChildren(h('article', {}, h('h2', { id: 'dt' }, title), ...kids, h('div', { class: 'row' }, btn('Close', () => $('dialog').close())))); if (!$('dialog').open) $('dialog').showModal(); }
/* fields: {name, label, hint, type: text|date|long|pick|tick|ticks|number, options, value, required, show: f(values)} */
function ask(title, fields, button, send, lead) {
  const err = h('p', { class: 'err', role: 'alert', hidden: true }), rows = [];
  for (const f of fields) {
    const hint = f.hint && h('span', { class: 'hint' }, f.hint); let row, i, get;
    if (f.type === 'ticks') {
      const list = f.options.map(([v, t]) => { const c = h('input', { type: 'checkbox', value: v }); c.checked = (f.value ?? []).includes(v); return [c, h('label', { class: 'tick' }, c, h('span', {}, t))]; });
      row = h('fieldset', { class: 'ticks' }, h('legend', {}, f.label), list.map(x => x[1]), hint); i = row; get = () => list.filter(([c]) => c.checked).map(([c]) => c.value);
    } else {
      const p = { name: f.name, required: f.required, maxlength: f.type === 'long' ? 2000 : 200 };
      i = f.type === 'pick' ? h('select', { name: f.name, required: f.required }, f.options.map(([v, t]) => h('option', { value: v }, t))) : f.type === 'long' ? h('textarea', p) : f.type === 'tick' ? h('input', { type: 'checkbox', name: f.name }) : h('input', { ...p, type: f.type === 'number' ? 'text' : f.type ?? 'text', inputmode: f.type === 'number' ? 'numeric' : null, pattern: f.type === 'number' ? '[0-9]{1,3}' : null, max: f.type === 'date' && !f.later ? today : null });
      if (f.type === 'tick') i.checked = !!f.value; else if (f.value != null) i.value = f.value;
      row = f.type === 'tick' ? h('label', { class: 'tick' }, i, h('span', {}, f.label, hint)) : h('label', { class: 'field' }, f.label, i, hint);
      get = () => f.type === 'tick' ? i.checked : f.type === 'number' ? Number(i.value || 0) : i.value.trim();
    }
    rows.push([f, row, i, get]);
  }
  const values = () => Object.fromEntries(rows.map(([f, , , get]) => [f.name, get()]));
  const tidy = () => { const v = values(); for (const [f, row, i] of rows) if (f.show) { row.hidden = !f.show(v); i.disabled = row.hidden; } };
  const form = h('form', { oninput: tidy, onsubmit: async e => {
    e.preventDefault(); err.hidden = true;
    if (!by()) { err.textContent = 'Write your name at the top of the page first.'; err.hidden = false; return; }
    const go = form.querySelector('.go'); go.disabled = true;
    try { const v = values(); for (const [f, row] of rows) if (row.hidden) v[f.name] = f.empty ?? (f.type === 'ticks' ? [] : f.type === 'tick' ? false : f.type === 'number' ? 0 : ''); const said = await send(v); $('dialog').close(); await load(); await draw(); say(said || 'Saved.'); } catch (x) { err.textContent = nice(x.message); err.hidden = false; err.scrollIntoView({ block: 'nearest' }); }
    go.disabled = false;
  } }, h('h2', { id: 'dt' }, title), lead && h('p', { class: 'mute' }, lead), err, rows.map(r => r[1]), h('div', { class: 'row' }, h('button', { class: 'btn go' }, button), btn('Cancel', () => $('dialog').close())));
  $('dialog').replaceChildren(form); tidy(); $('dialog').showModal();
}
const write = (what, items, doc) => api('/v1/write/' + what, { by: by(), points: items.map(i => ({ id: i.id, last: i.last })), ...doc });
const people = () => me.roles.map(r => [r.id, r.name]);
const lead = it => plain(it.text).slice(0, 400);

/* ---- forms ---- */
const f = {
  asked(items) {
    const list = [items].flat(), r = list[0].who, who = all.view.reach[r];
    ask(list.length > 1 ? `Somebody was asked ${many(list.length, 'question')}` : 'Somebody was asked', [{ name: 'name', label: 'Who was asked', value: who?.name || (r === 'know' || r === 'build' || r === 'owner' ? '' : role(r).name), required: true }, { name: 'on', label: 'On which day', type: 'date', value: today, required: true }, { name: 'again_on', label: 'Ask again on', type: 'date', later: true, value: add(today, 14), hint: 'If there is no answer by then, it comes back on the first page.' }, { name: 'text', label: 'Remark', type: 'long' }],
      'Write it down', async v => { await write('asked', list, v); }, list.length > 1 ? null : lead(list[0]));
  },
  settled(it) {
    ask('The answer', [{ name: 'text', label: 'What is right', type: 'long', required: true }, { name: 'name', label: 'Who said so', value: it.asked?.name || all.view.reach[it.who]?.name, required: true }, { name: 'on', label: 'On which day', type: 'date', value: today, required: true }, { name: 'proof', label: 'Where it can be read again', required: true, hint: 'Such as a letter, a mail, or a page of a manual. Somebody will ask for it one day.' }, { name: 'right', label: 'What does the program do today?', type: 'pick', required: true, options: [['', 'Choose'], ['yes', 'It does it this way already'], ['no', 'It does it in another way, so it has to change']] }],
      'Save the answer', async v => { await write('settled', [it], { ...v, right: v.right === 'yes' }); return v.right === 'yes' ? 'Settled.' : 'Saved. It stays open until the program was changed.'; }, lead(it));
  },
  fixed(it) { ask(it.state === 'change' ? 'The program was changed' : 'It was built', [{ name: 'text', label: 'What was changed', type: 'long', required: true }, { name: 'on', label: 'On which day', type: 'date', value: today, required: true }], 'Save', async v => { await write('fixed', [it], v); }, it.answer ? 'The answer was: ' + it.answer.text : lead(it)); },
  accepted(it) { ask('It can stay as it is', [{ name: 'text', label: 'Why', type: 'long', required: true, hint: 'Your name stands under it.' }], 'Save', async v => { await write('accepted', [it], v); }, lead(it)); },
  moved(it) { ask('Who can answer it, and when', [{ name: 'who', label: 'Who can answer it', type: 'pick', value: it.who, options: people() }, { name: 'must', label: 'When', type: 'pick', value: it.must ? 'yes' : 'no', options: [['yes', 'Before the first real patient'], ['no', 'It can wait']] }, { name: 'text', label: 'Remark', type: 'long' }], 'Save', async v => { await write('moved', [it], { ...v, must: v.must === 'yes' }); }, lead(it)); },
  opened(it) { ask('Open it again', [{ name: 'text', label: 'Why', type: 'long', required: true }], 'Open it again', async v => { await write('opened', [it], v); }, lead(it)); },
  noted(it) { ask('A remark', [{ name: 'text', label: 'The remark', type: 'long', required: true }], 'Save', async v => { await write('noted', [it], v); }, lead(it)); },
  reach(r) { const d = all.view.reach[r.id] ?? {}; ask('Whom we ask: ' + r.name, [{ name: 'name', label: 'Name', value: d.name, hint: 'It stands on the question sheet.' }, { name: 'reach', label: 'Telephone or mail', value: d.reach }, { name: 'text', label: 'Remark', type: 'long', value: d.text }], 'Save', async v => { await api('/v1/roles/' + r.id, { by: by(), ...v }); }, r.ask); },
  own(who = 'lawyer') { ask('A question of our own', [{ name: 'text', label: 'What has to be found out', type: 'long', required: true, hint: 'No patient\'s name.' }, { name: 'until', label: 'What we do until somebody knows', type: 'long' }, { name: 'who', label: 'Who can answer it', type: 'pick', value: who, options: people() }, { name: 'must', label: 'When', type: 'pick', value: 'yes', options: [['yes', 'Before the first real patient'], ['no', 'It can wait']] }], 'Add it', async v => { await api('/v1/points', { by: by(), ...v, must: v.must === 'yes' }); }); },
};

/* ---- one point ---- */
function card(it, full) {
  const a = it.answer, name = sr('about: ' + brief(it)), b = (t, fn, k = '') => btn([t, name], fn, 'small ' + k), asks = !['build', 'owner', 'know'].includes(it.who);
  return h('article', { class: 'point', id: 'p-' + it.id }, h('div', { class: 'row apart' }, h('span', { class: 'row' }, tag(it), h('span', { class: 'mute small' }, partName(it.part))), h('span', { class: 'mute small' }, it.state === 'gone' ? '' : it.state === 'know' || !it.open ? '' : it.must ? 'Before the first real patient' : 'It can wait')),
    h('p', {}, marks(it.text)), it.until && h('p', { class: 'mute' }, 'Until then: ', marks(it.until)),
    it.asked && it.open && !['change', 'changed'].includes(it.state) && h('p', { class: it.late ? 'late' : 'mute' }, `${it.asked.name} was asked on ${day(it.asked.on)}.`, it.asked.again_on && ` Ask again on ${day(it.asked.again_on)}.`, it.asked.text && ' ' + it.asked.text),
    a && it.state !== 'open' && it.state !== 'asked' && h('div', { class: 'know' }, h('p', {}, a.what === 'accepted' ? `It stays so. ${a.by}, ${when(a.at)}:` : `${a.name}, ${day(a.on)}:`), h('p', {}, a.text), a.proof && h('p', { class: 'mute' }, 'Proof: ' + a.proof), it.fixed && h('p', {}, `Changed on ${day(it.fixed.on)}: ${it.fixed.text}`)),
    !a && it.fixed && it.state === 'settled' && h('div', { class: 'know' }, h('p', {}, `Built on ${day(it.fixed.on)}: ${it.fixed.text}`)),
    h('div', { class: 'row noprint' }, me.work && it.state !== 'gone' && [
      it.state === 'changed' && b('The answer still holds', () => quick('kept', it), 'go'),
      it.state === 'change' && b('It was changed', () => f.fixed(it), 'go'),
      it.open && it.state !== 'change' && it.who === 'build' && b('It was built', () => f.fixed(it), 'go'),
      it.open && it.state !== 'change' && it.who !== 'build' && b(it.who === 'owner' ? 'Decide' : 'Write the answer', () => f.settled(it), it.state === 'changed' ? '' : 'go'),
      it.open && asks && ['open', 'asked'].includes(it.state) && b(it.state === 'asked' ? 'Asked again' : 'Somebody was asked', () => f.asked(it)),
      it.open && it.state !== 'change' && b('It can stay so', () => f.accepted(it)),
      (it.state === 'settled' || it.state === 'accepted') && b('Open it again', () => f.opened(it)),
      it.state !== 'settled' && it.state !== 'accepted' && b('Someone else, or later', () => f.moved(it))],
    full ? me.work && it.state !== 'gone' && b('Add a remark', () => f.noted(it)) : h('a', { href: '#one/' + it.id, class: 'more' }, 'Everything about it', name)));
}
async function quick(what, it) { try { if (!by()) throw new Error('Write your name at the top of the page first.'); await write(what, [it], {}); await load(); await draw(); say('Saved.'); } catch (e) { say(e.message); } }
const facts = list => h('div', { class: 'facts' }, list.map(([n, t, to]) => h('div', {}, h('b', { class: 'num' }, n.toLocaleString('en-US')), to ? h('a', { href: to }, t) : t)));
const bar = (done, of, label) => h('span', { class: 'bar', role: 'img', 'aria-label': label }, h('progress', { max: of || 1, value: done, 'aria-hidden': 'true' }));

/* ---- pages ---- */
const find = { text: '', state: 'open', part: '' };
const pages = {
  start() {
    const v = all.view, c = v.all, done = c.must - c.must_open;
    return [h('h1', {}, v.ready ? 'Nothing is open any more' : `${many(c.must_open, 'point')} to settle before the first real patient`),
      h('p', { class: 'mute' }, 'Every part of this program says in its own description what nobody could verify, what is not built, and what has to be looked at. This page holds all of it, sorted by who can settle it.'),
      facts([[c.must_open, 'Open before the first patient', '#all'], [c.asked, 'Of all open ones, asked'], [c.settled + c.accepted, 'Settled', '#answers'], [c.later, 'Can wait']]),
      all.to_do.length > 0 && h('section', { class: 'box' }, h('h2', {}, 'What to do next'), h('ul', { class: 'next' }, all.to_do.map(d => h('li', {}, h('a', { href: '#ask/' + d.role, class: d.late ? 'late' : '' }, d.text))))),
      h('div', { class: 'row apart' }, h('h2', {}, 'Who can settle it'), me.work && btn('Add a question of our own', () => f.own())),
      table('Who can settle it', ['Who', 'Before the first patient', 'Asked', 'Can wait', 'Settled', ''], me.roles.filter(r => r.id !== 'know').map(r => { const n = v.roles[r.id] ?? { must: 0, must_open: 0, later: 0, asked: 0, settled: 0, accepted: 0 }; return [[h('a', { href: '#ask/' + r.id }, h('b', {}, r.name)), h('span', { class: 'mute small block' }, v.reach[r.id]?.name || r.ask)], n.must ? [bar(n.must - n.must_open, n.must, `${n.must - n.must_open} of ${n.must} settled`), h('span', { class: 'small block' }, n.must_open ? `${n.must_open} open` : 'All settled')] : 'Nothing', String(n.asked), String(n.later), String(n.settled + n.accepted), !['build', 'owner'].includes(r.id) && n.must_open + n.later > 0 && h('a', { href: '#sheet/' + r.id, class: 'nowrap' }, 'Question sheet', sr('for ' + r.name))]; })),
      done > 0 && h('p', { class: 'mute' }, `${done} of ${c.must} are settled.`),
      h('details', {}, h('summary', {}, 'By part of the program'), table('By part of the program', ['Part', 'Before the first patient', 'Can wait', 'Settled', 'Good to know'], Object.entries(v.parts).sort((a, b) => b[1].must_open - a[1].must_open || a[0].localeCompare(b[0])).map(([p, n]) => [h('a', { href: '#part/' + p }, partName(p)), String(n.must_open), String(n.later), String(n.settled + n.accepted), String(n.know)]))),
      all.silent.length > 0 && h('div', { class: 'know' }, h('h2', {}, `${many(all.silent.length, 'part names', 'parts name')} nothing`), h('p', {}, 'Their descriptions have no list of open points. That does not mean that everything in them was verified: ' + all.silent.map(partName).join(', ') + '.')),
      h('div', { class: 'row' }, h('span', { class: 'mute small' }, all.read_at.startsWith('0001') ? 'The descriptions of the parts were not found.' : `The descriptions were read ${when(all.read_at)}.`), me.work && btn('Read them again', async e => { e.target.disabled = true; try { await api('/v1/again', {}); await load(); await draw(); say('Read again.'); } catch (x) { say(x.message); e.target.disabled = false; } }, 'small'))];
  },
  ask(id) {
    const r = role(id) ?? me.roles[0], d = all.view.reach[r.id], list = all.view.items.filter(i => i.who === r.id && i.state !== 'gone'), open = list.filter(i => i.open), first = open.filter(i => i.must), later = open.filter(i => !i.must), fresh = first.filter(i => i.state === 'open'), asks = !['build', 'owner', 'know'].includes(r.id);
    const order = (a, b) => ['change', 'changed', 'open', 'asked'].indexOf(a.state) - ['change', 'changed', 'open', 'asked'].indexOf(b.state);
    return [h('div', { class: 'row apart' }, h('h1', {}, r.name), h('label', { class: 'pick' }, 'Somebody else ', h('select', { onchange: e => { location.hash = '#ask/' + e.target.value; } }, me.roles.map(x => h('option', { value: x.id, selected: x.id === r.id }, x.name))))), h('p', {}, r.ask),
      asks && h('div', { class: 'row' }, h('a', { class: 'btn', href: '#sheet/' + r.id }, 'Question sheet'), me.work && fresh.length > 1 && btn(`All ${fresh.length} were asked`, () => f.asked(fresh)), me.work && btn('Whom we ask', () => f.reach(r))), d?.name && h('p', {}, h('b', {}, d.name), d.reach && ', ' + d.reach, d.text && h('span', { class: 'mute' }, '. ' + d.text)),
      r.id === 'know' ? [h('p', { class: 'mute' }, `${many(list.length, 'point')}. Whoever trains the first users should read them.`), list.map(i => card(i))] : [
        h('h2', {}, `Before the first real patient: ${first.length}`), first.length ? first.sort(order).map(i => card(i)) : h('p', { class: 'mute' }, 'Nothing is open.'),
        later.length > 0 && [h('h2', {}, `It can wait: ${later.length}`), later.sort(order).map(i => card(i))],
        list.length > open.length && h('details', {}, h('summary', {}, `Settled: ${list.length - open.length}`), h('div', { class: 'stack' }, list.filter(i => !i.open).map(i => card(i))))]];
  },
  part(id) {
    const list = all.view.items.filter(i => i.part === id && i.state !== 'gone');
    return [h('h1', {}, partName(id)), h('p', {}, all.parts[id]?.text), list.length ? list.map(i => card(i)) : h('p', { class: 'mute' }, 'This part names nothing open.')];
  },
  all() {
    const box = h('div', { class: 'stack' }), n = h('h2');
    const show = () => {
      const w = find.text.toLowerCase().split(/\s+/).filter(Boolean), hit = all.view.items.filter(i => ({ open: i.open, must: i.open && i.must, done: !i.open && !['know', 'gone'].includes(i.state), gone: i.state === 'gone', all: i.state !== 'gone' })[find.state] && (!find.part || i.part === find.part) && w.every(x => (plain(i.text) + ' ' + i.until + ' ' + i.id + ' ' + partName(i.part) + ' ' + role(i.who)?.name + ' ' + (i.answer?.text ?? '') + ' ' + (i.answer?.proof ?? '')).toLowerCase().includes(x)));
      n.textContent = many(hit.length, 'point'); const max = wide ? hit.length : 40; box.replaceChildren(...hit.slice(0, max).map(i => card(i)), ...(hit.length > max ? [btn(`Show all ${hit.length}`, () => { wide = true; show(); })] : []));
    };
    const pick = (label, key, options) => h('label', { class: 'field' }, label, h('select', { onchange: e => { find[key] = e.target.value; wide = false; show(); } }, options.map(([v, t]) => h('option', { value: v, selected: v === find[key] }, t))));
    const out = [h('h1', {}, 'Every point'), h('div', { class: 'filters' }, h('label', { class: 'field' }, 'Find', h('input', { type: 'search', value: find.text, oninput: e => { find.text = e.target.value; wide = false; show(); } })), pick('Which', 'state', [['must', 'Open, before the first patient'], ['open', 'All open ones'], ['done', 'Settled'], ['all', 'All, with those that are good to know'], ['gone', 'Those that a part no longer says']]), pick('Part', 'part', [['', 'Every part'], ...[...new Set(all.view.items.map(i => i.part))].sort().map(p => [p, partName(p)])])), h('div', { role: 'status' }, n), box];
    show(); return out;
  },
  answers() {
    const list = all.view.items.filter(i => i.answer && i.state !== 'gone').sort((a, b) => b.answer.at.localeCompare(a.answer.at)), change = list.filter(i => i.state === 'change'), again = list.filter(i => i.state === 'changed'), rest = list.filter(i => !i.open);
    return [h('div', { class: 'row apart' }, h('h1', {}, 'Answers'), btn('Print', () => { document.body.classList.add('binder'); print(); }, 'noprint')), h('p', { class: 'mute' }, 'What people told us, and where it can be read again.'),
      change.length > 0 && [h('h2', {}, `The program has to change: ${change.length}`), change.map(i => card(i))], again.length > 0 && [h('h2', {}, `Read again: ${again.length}`), h('p', { class: 'mute' }, 'The part describes this point in other words than on the day of the answer.'), again.map(i => card(i))],
      h('h2', {}, `Settled: ${rest.length}`), rest.length ? rest.map(i => card(i)) : h('p', { class: 'mute' }, 'Nothing yet.')];
  },
  async sheet(arg) {
    const [id, more] = (arg ?? '').split('+'), s = await api(`/v1/sheet/${encodeURIComponent(id)}${more ? '?all=1' : ''}`), n = s.groups.reduce((a, g) => a + g.points.length, 0); let i = 0;
    return [h('div', { class: 'row apart noprint' }, h('a', { href: '#ask/' + id }, 'Back to ' + s.role.name), h('span', { class: 'row' }, h('label', { class: 'tick' }, h('input', { type: 'checkbox', checked: !!more, onchange: e => { location.hash = `#sheet/${id}${e.target.checked ? '+all' : ''}`; } }), h('span', {}, 'Also what can wait')), btn('Copy as text', async () => { try { await navigator.clipboard.writeText(s.text); say('Copied. Paste it into a mail.'); } catch { box('The text', h('textarea', { rows: 16, readonly: true, 'aria-label': 'The text' }, s.text)); } }), btn('Print', () => { document.body.classList.add('binder'); print(); }, 'go'))),
      h('h1', {}, 'Questions about ambulance billing software'), h('p', {}, `${s.reach?.name || s.role.name}, ${day(s.today)}`), h('p', {}, `We build software that bills for ambulance services. It is not in use with real patients yet. Below ${n === 1 ? 'is one point' : `are ${n} points`} that we could not settle ourselves. For each, please tell us what is right, and where we can read it.`),
      s.groups.length ? s.groups.map(g => h('section', { class: 'sheet' }, h('h2', {}, g.about.title), h('p', { class: 'mute' }, g.about.text), h('ol', { start: i + 1 }, g.points.map(p => { i++; return h('li', {}, h('p', {}, marks(p.text)), p.until && h('p', { class: 'mute' }, 'Until we know: ', marks(p.until)), h('p', { class: 'answer' }, 'Answer', h('span', { class: 'mute small' }, ' ' + p.id))); })))) : h('p', { class: 'mute' }, 'There is nothing to ask.')];
  },
  async one(id) {
    const it = all.view.items.find(i => i.id === id); if (!it) return [h('h1', {}, 'This point is not here'), h('p', {}, h('a', { href: '#all' }, 'See every point'))];
    const p = await api('/v1/points/' + encodeURIComponent(id)), verb = { asked: e => `${e.name} was asked on ${day(e.on)}`, settled: e => `${e.name} answered on ${day(e.on)}. ${e.right ? 'The program did it this way already' : 'The program has to change'}`, fixed: e => `Changed on ${day(e.on)}`, accepted: () => 'It can stay as it is', moved: e => `${role(e.who)?.name}, ${e.must ? 'before the first patient' : 'it can wait'}`, kept: () => 'The words changed, and the answer still holds', opened: () => 'Open again', noted: () => 'A remark' };
    return [h('h1', {}, 'One point'), h('p', { class: 'mute' }, h('a', { href: '#part/' + it.part }, partName(it.part)), `, under "${it.under}". Number ${it.id}. `, h('a', { href: '#ask/' + it.who }, role(it.who)?.name)), card(it, true),
      h('h2', {}, 'What was written down'), p.notes?.length ? h('ul', { class: 'log' }, p.notes.map(e => h('li', {}, h('b', {}, `${when(e.at)}, ${e.by}`), h('p', {}, verb[e.what](e) + '.'), e.text && h('p', {}, e.text), e.proof && h('p', { class: 'mute' }, 'Proof: ' + e.proof)))) : h('p', { class: 'mute' }, 'Nothing yet.'),
      p.words.length > 1 && [h('h2', {}, 'What the part said before'), h('ul', { class: 'log' }, p.words.map(w => h('li', {}, h('b', {}, when(w.at)), h('p', {}, w.gone ? 'The part does not say it any more.' : marks(w.text)), !w.gone && w.until && h('p', { class: 'mute' }, 'Until then: ', marks(w.until)))))]];
  },
};

let turn = 0;
async function load() { all = await api('/v1/view'); today = all.view.today; }
async function draw(move) {
  const [name, id] = (location.hash.slice(1) || 'start').split('/').map(decodeURIComponent), now = ++turn; document.body.classList.remove('binder');
  let kids; try { kids = await (Object.hasOwn(pages, name) ? pages[name] : pages.start)(id); } catch (e) { kids = [h('h1', {}, 'That did not work'), h('p', { class: 'err' }, e.message)]; }
  if (now !== turn) return;
  $('main').replaceChildren(...kids.flat(9).filter(Boolean));
  $('nav').replaceChildren(...[['start', 'Overview'], ['ask', 'Whom to ask'], ['all', 'Every point'], ['answers', 'Answers']].map(([k, t]) => h('a', { href: '#' + k, 'aria-current': k === ({ sheet: 'ask', one: 'all', part: 'all' }[name] ?? (Object.hasOwn(pages, name) ? name : 'start')) ? 'page' : null }, t)));
  document.title = ($('main').querySelector('h1')?.textContent ?? '') + ', Loaded Mile go-live';
  if (move) { $('main').focus({ preventScroll: true }); scrollTo(0, 0); }
}
addEventListener('afterprint', () => document.body.classList.remove('binder'));
try { $('by').value = localStorage.getItem('golive-name') ?? ''; } catch { /* private window */ }
$('by').onchange = () => { try { localStorage.setItem('golive-name', $('by').value); } catch { /* same */ } };
addEventListener('hashchange', () => draw(true));
document.querySelector('.skip').onclick = e => { e.preventDefault(); $('main').focus(); }; // its address would be taken for a page
try { me = await api('/v1/me'); $('byline').hidden = !!me.you; await load(); await draw(); } catch (e) { $('main').replaceChildren(h('h1', {}, 'The list could not open'), h('p', { class: 'err' }, e.message)); }
