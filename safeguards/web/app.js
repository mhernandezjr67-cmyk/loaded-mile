/* The safeguards screen. Every word from outside is put on the page as text, never as HTML. */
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
let me, all, today = '', quiet;
const by = () => me.you || $('by').value.trim();
const say = text => { $('say').textContent = text; clearTimeout(quiet); quiet = setTimeout(() => { $('say').textContent = ''; }, 6000); };
const of = kind => all.entries.filter(e => e.kind === kind);
const person = id => all.people.find(p => p.user_id === id)?.name ?? id;
const agency = id => all.agencies.find(a => a.agency_id === id)?.name ?? id;
const stateWord = { good: 'In order', bad: 'Not in order', unknown: 'Not known yet', decided: 'Decided' };
const tag = (state, text = stateWord[state]) => h('span', { class: 'tag ' + state }, text);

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
/* save sends a whole entry. What the form does not show stays as it was. */
const save = (kind, old, doc) => api('/v1/entries/' + kind, { version: old?.version ?? 0, by: by(), doc: { ...old?.doc, ...doc } });
const kindWord = { contract: 'contract', taught: 'entry', risk: 'risk', device: 'device', policy: 'policy', incident: 'incident', decision: 'decision', company: 'settings' };
async function past(kind, id) {
  try {
    const { versions } = await api(`/v1/entries/${kind}/${encodeURIComponent(id)}`);
    const show = v => v === '' || v == null || Array.isArray(v) && !v.length ? 'nothing' : typeof v === 'object' ? JSON.stringify(v) : nice(v === true ? 'yes' : v === false ? 'no' : v);
    box('What was changed', h('ul', { class: 'log' }, versions.map((v, i) => { const old = versions[i + 1]?.doc; return h('li', {}, h('b', {}, `${new Date(v.at).toLocaleString('en-US', { dateStyle: 'medium', timeStyle: 'short' })}, ${v.by}`), h('br'), old ? Object.keys({ ...old, ...v.doc }).filter(k => JSON.stringify(old[k]) !== JSON.stringify(v.doc[k])).map(k => h('div', {}, `${k.replaceAll('_', ' ')}: from ${show(old[k])} to ${show(v.doc[k])}`)) : 'Written down'); })));
  } catch (e) { say(e.message); }
}
const acts = (kind, e, edit, name) => h('span', { class: 'row' }, me.work && btn(['Change', sr(name)], () => edit(e), 'small'), btn(['Past', sr(name)], () => past(kind, e.id), 'small'));

/* ---- forms ---- */
const f = {
  contract(e, start = {}) {
    const d = e?.doc ?? start;
    ask(e ? 'Change a contract' : 'A contract', [{ name: 'kind', label: 'With whom?', type: 'pick', value: d.kind, options: [['agency', 'An agency we bill for'], ['helper', 'Somebody who works for us and sees records']] }, { name: 'agency_id', label: 'Which agency', type: 'pick', value: d.agency_id, options: [['', 'Choose'], ...all.agencies.map(a => [a.agency_id, a.name]), ...(d.agency_id && !all.agencies.some(a => a.agency_id === d.agency_id) ? [[d.agency_id, d.agency_id]] : [])], show: v => v.kind === 'agency' },
      { name: 'party', label: 'Its full name in the contract', value: d.party, required: true }, { name: 'what', label: 'What they do for us, or we for them', type: 'long', value: d.what, required: true }, { name: 'signed_on', label: 'Signed on', type: 'date', value: d.signed_on, hint: 'Empty: it is not signed yet.' }, { name: 'ends_on', label: 'Runs until', type: 'date', later: true, value: d.ends_on, hint: 'Empty: until somebody ends it.' }, { name: 'tell_within_days', label: 'Days to report a breach', type: 'number', value: d.tell_within_days || '', hint: 'What the contract says. Empty: it names no number.' },
      { name: 'clauses', label: 'The contract says', type: 'ticks', value: d.clauses, options: me.clauses.map(c => [c.id, c.text]), hint: 'Tick only what you have read in it.' }, { name: 'paper', label: 'Where the signed copy lies', value: d.paper }, { name: 'ended_on', label: 'Ended on', type: 'date', value: d.ended_on, show: () => !!e }, { name: 'records', label: 'What became of the records', type: 'pick', value: d.records, options: [['', 'Not said yet'], ['returned', 'They went back'], ['destroyed', 'They were destroyed']], show: v => !!v.ended_on }, { name: 'records_on', label: 'On which day', type: 'date', value: d.records_on, show: v => !!v.records && !!v.ended_on }],
    'Save', v => save('contract', e, v));
  },
  taught(who, what, course = '') {
    ask({ course: 'A course', agreement: 'A signed agreement', clearance: 'A check before the start' }[what], [{ name: 'user_id', label: 'Who', type: 'pick', value: who, options: all.people.filter(p => p.state !== 'removed').map(p => [p.user_id, p.name]) }, { name: 'course', label: 'Which course', type: 'pick', value: course, options: all.settings.courses.map(c => [c, c]), show: () => what === 'course' }, { name: 'on', label: 'On which day', type: 'date', value: today, required: true }, { name: 'paper', label: 'Where the proof lies', hint: 'Such as the certificate, or the personnel folder' }], 'Write it down', v => save('taught', null, { ...v, what }),
      { agreement: 'They have read the policies, and know what happens to someone who breaks them.', clearance: 'References or a background check, before the first sign-in.' }[what]);
  },
  risk(e, start = {}) {
    const d = e?.doc ?? start;
    ask(e ? 'Change a risk' : 'A risk', [{ name: 'what', label: 'What could happen', type: 'long', value: d.what, required: true }, { name: 'where', label: 'Where', value: d.where }, { name: 'likely', label: 'How likely is it?', type: 'pick', value: d.likely ?? 2, options: [[1, 'Hardly ever'], [2, 'Now and then'], [3, 'Often']] }, { name: 'harm', label: 'How bad would it be?', type: 'pick', value: d.harm ?? 2, options: [[1, 'Small'], [2, 'Some patients'], [3, 'Many patients']] }, { name: 'now', label: 'What is done about it already', type: 'long', value: d.now },
      { name: 'state', label: 'Where it stands', type: 'pick', value: d.state, options: [['open', 'Something has to be done'], ['reduced', 'Enough is done'], ['accepted', 'It can stay as it is']] }, { name: 'plan', label: 'What will be done', type: 'long', value: d.plan, show: v => v.state === 'open' }, { name: 'who', label: 'Who does it', value: d.who, show: v => v.state === 'open' }, { name: 'due_on', label: 'By which day', type: 'date', later: true, value: d.due_on, show: v => v.state === 'open' }, { name: 'reason', label: 'Why it can stay', type: 'long', value: d.reason, show: v => v.state === 'accepted' }],
    'Save', v => save('risk', e, { ...v, likely: Number(v.likely), harm: Number(v.harm), ...(v.state !== 'open' && { plan: d.plan ?? '', who: d.who ?? '', due_on: d.due_on ?? '' }) }));
  },
  device(e) {
    const d = e?.doc ?? {};
    ask(e ? 'Change a device' : 'A device', [{ name: 'kind', label: 'What it is', type: 'pick', value: d.kind, options: me.device_kinds.map(k => [k, k[0].toUpperCase() + k.slice(1)]) }, { name: 'name', label: 'What you call it', value: d.name, required: true }, { name: 'serial', label: 'Serial number', value: d.serial }, { name: 'user_id', label: 'Who has it', type: 'pick', value: d.user_id, options: [['', 'The company'], ...all.people.filter(p => p.state !== 'removed' || p.user_id === d.user_id).map(p => [p.user_id, p.name])] }, { name: 'got_on', label: 'Since when', type: 'date', value: d.got_on ?? today, required: true }, { name: 'encrypted', label: 'Its disk is encrypted', type: 'tick', value: d.encrypted }, { name: 'checked_on', label: 'Somebody looked on', type: 'date', value: d.checked_on || today, show: v => v.encrypted },
      { name: 'gone', label: 'What became of it', type: 'pick', value: d.gone, options: [['', 'It is still here'], ...me.gone_kinds.map(k => [k, k[0].toUpperCase() + k.slice(1)])], show: () => !!e }, { name: 'gone_on', label: 'On which day', type: 'date', value: d.gone_on || today, show: v => !!v.gone }, { name: 'proof', label: 'The proof', value: d.proof, hint: 'The number of the certificate, or of the incident when it was lost', show: v => !!v.gone }], 'Save', v => save('device', e, v));
  },
  policy(e, covers) {
    const d = e?.doc ?? { covers };
    ask(e ? 'Change a policy' : 'A policy', [{ name: 'title', label: 'Its title', value: d.title, required: true }, { name: 'covers', label: 'It says', type: 'ticks', value: d.covers, options: me.topics }, { name: 'version', label: 'Version', value: d.version }, { name: 'paper', label: 'Where its text lies', value: d.paper, required: true, hint: 'Everybody who has to follow it can read it there.' }, { name: 'approved_by', label: 'Approved by', value: d.approved_by ?? by(), required: true }, { name: 'approved_on', label: 'Approved on', type: 'date', value: d.approved_on ?? today, required: true }, { name: 'read_on', label: 'Last read again on, and still right', type: 'date', value: d.read_on, show: () => !!e }, { name: 'replaced_on', label: 'Replaced on', type: 'date', value: d.replaced_on, show: () => !!e, hint: 'It stays here. The rule keeps it for 6 years after its last day.' }], 'Save', v => save('policy', e, v));
  },
  incident(e) {
    const d = e?.doc ?? {};
    ask(e ? 'Change an incident' : 'Something went wrong', [{ name: 'what', label: 'What happened', type: 'long', value: d.what, required: true, hint: 'No patient\'s name. The trip number is enough.' }, { name: 'on', label: 'It happened on', type: 'date', value: d.on ?? today, required: true }, { name: 'found_on', label: 'Somebody noticed it on', type: 'date', value: d.found_on ?? today, required: true }, { name: 'done', label: 'What was done', type: 'long', value: d.done }, { name: 'records', label: 'Did patients\' records get out, or could they have?', type: 'pick', value: d.records ?? 'unknown', options: [['unknown', 'Nobody knows yet'], ['no', 'No'], ['yes', 'Yes']] }, { name: 'breach_id', label: 'Its number in Privacy, under Breaches', value: d.breach_id, show: v => v.records === 'yes', hint: 'The days to tell people begin when it was noticed. Open it there today.' }, { name: 'closed_on', label: 'It ended on', type: 'date', value: d.closed_on, show: () => !!e }, { name: 'learned', label: 'What changes because of it', type: 'long', value: d.learned, show: v => !!v.closed_on }], 'Save', v => save('incident', e, v));
  },
  round(d) { ask(d.title, [{ name: 'on', label: 'Done on', type: 'date', value: today, required: true }, { name: 'note', label: 'What you found', type: 'long', required: true, hint: 'Also when all was well. An auditor reads this.' }], 'Write it down', v => save('round', null, { ...v, duty: d.id }), d.how); },
  decision(p) {
    const e = of('decision').find(x => x.id === p.ref), d = e?.doc ?? {};
    ask('Decide: ' + p.title, [{ name: 'choice', label: 'For this company', type: 'pick', value: d.choice, options: [['done', 'We do it, in this way'], p.need === 'addressable' && ['instead', 'We do something else instead'], ['not_us', 'It is not for us'], e && ['open', 'Take the decision back']].filter(Boolean) }, { name: 'words', label: 'The reason, in full sentences', type: 'long', value: d.words, show: v => v.choice !== 'open', hint: p.need === 'addressable' ? 'The rule wants a written reason when something else is done.' : '' }], 'Save', v => save('decision', e, { ...v, id: p.ref }), p.here);
  },
  settings() {
    const e = of('company')[0], d = all.settings;
    ask('Settings', [{ name: 'company', label: 'The company', value: d.company, required: true }, { name: 'official', label: 'The security official', value: d.official, required: true, hint: 'The one person who is responsible for all of this' }, { name: 'contact', label: 'How to reach them', value: d.contact }, { name: 'since', label: 'Kept here since', type: 'date', value: d.since || today, required: true, hint: 'Nothing before this day is late.' }, { name: 'courses', label: 'Courses that everybody takes, one on each line', type: 'long', value: d.courses.join('\n'), required: true }, { name: 'again_days', label: 'Again after how many days', type: 'number', value: d.again_days }, { name: 'new_days', label: 'Days a new person has', type: 'number', value: d.new_days }],
      'Save', v => save('company', e, { ...d, ...v, courses: v.courses.split('\n').map(x => x.trim()).filter(Boolean) }));
  },
  duty(d) {
    const e = of('company')[0]; if (!e) { say('Fill in the settings first.'); location.hash = '#settings'; return; }
    ask(d.title, [{ name: 'who', label: 'Who does it', value: d.who }, { name: 'every', label: 'Every how many days', type: 'number', value: d.every_days, hint: `Usual here: ${d.usual_days}. The rule names no number.` }], 'Save', v => save('company', e, { who: { ...e.doc.who, [d.id]: v.who }, every: { ...e.doc.every, [d.id]: v.every } }), d.how);
  },
};

/* ---- pages ---- */
const point = p => h('section', { class: 'point' }, h('h3', {}, h('span', {}, `${p.title} `, h('a', { class: 'small num', href: p.url, target: '_blank', rel: 'noopener noreferrer' }, p.ref)), tag(p.state)), h('p', {}, p.here),
  p.decision && h('p', {}, h('b', {}, { done: 'Done in this way: ', instead: 'Something else instead: ', not_us: 'Not for us: ' }[p.decision.choice]), p.decision.words), p.shown_by.length > 0 && h('ul', { class: 'shown' }, p.shown_by.map(s => h('li', {}, tag(s.state, s.title), h('span', { class: 'mute' }, nice(s.says))))),
  h('div', { class: 'row noprint' }, h('button', { type: 'button', class: 'link small', onclick: () => box(p.title, h('blockquote', {}, p.read === 'title' ? '' : '“', p.words, p.read === 'title' ? '' : '”'), h('p', {}, { standard: 'The general duty over the points below it.', required: 'It has to be done.', addressable: 'Do it, or write down why something else is reasonable (45 CFR 164.306(d)(3)).' }[p.need]), h('p', { class: 'mute small' }, me.read[p.read]), h('p', {}, h('a', { href: p.url, target: '_blank', rel: 'noopener noreferrer' }, 'The rule itself'))) }, ['What the rule says', sr('about ' + p.title)]), me.work && h('button', { type: 'button', class: 'link small', onclick: () => f.decision(p) }, [p.decision ? 'Change the decision' : 'Decide something else', sr('about ' + p.title)])));
const parts = [['164.308', 'People and procedures'], ['164.310', 'Buildings and machines'], ['164.312', 'What the program does'], ['164.314', 'Contracts'], ['164.316', 'Papers']];
const go = t => ({ proof: '#checks', duties: '#checks', rule: '#rule' }[t.page] ?? '#' + t.page);
const pages = {
  todo() {
    const t = all.view.to_do, late = t.filter(x => x.late).length, c = all.view.counts;
    return [h('h1', {}, t.length ? `${many(t.length, 'thing')} to do${late ? `, ${late} late` : ''}` : 'Nothing to do'),
      h('div', { class: 'facts' }, [['good', 'points of the rule in order'], ['decided', 'decided in another way'], ['unknown', 'not known yet'], ['bad', 'not in order']].map(([k, w]) => h('div', {}, h('button', { type: 'button', onclick: () => { location.hash = '#rule/' + k; } }, h('b', {}, String(c[k] ?? 0)), w)))),
      h('div', { class: 'work' }, t.map(w => h('button', { type: 'button', class: w.late ? 'over' : '', onclick: () => { location.hash = go(w); } }, w.on ? h('span', {}, day(w.on), h('br'), h('span', { class: w.late ? 'late' : 'mute' }, left(w.on))) : h('span', { class: 'late' }, 'Now'), h('b', {}, nice(w.what)), h('span', { class: 'mute' }, nice(w.about)))))];
  },
  rule(only) {
    const list = all.view.points.filter(p => !stateWord[only] || p.state === only);
    return [h('div', { class: 'row apart' }, h('h1', {}, stateWord[only] ? `${stateWord[only]}: ${many(list.length, 'point')}` : `The rule, ${many(list.length, 'point')}`), h('label', { class: 'pick' }, 'Show', h('select', { onchange: e => { location.hash = '#rule' + (e.target.value && '/' + e.target.value); }, value: stateWord[only] ? only : '' }, h('option', { value: '' }, 'All'), Object.entries(stateWord).map(([k, v]) => { const o = h('option', { value: k }, v); o.selected = k === only; return o; })))),
      h('p', { class: 'mute' }, 'The HIPAA Security Rule, 45 CFR 164.308 to 164.316. It binds a billing company directly.'), parts.map(([sec, name]) => { const l = list.filter(p => p.ref.startsWith(sec)); return l.length > 0 && [h('h2', {}, `${name} (${sec})`), l.map(point)]; })];
  },
  checks() {
    const v = all.view, from = { access: 'The sign-in', ops: 'The program that runs everything', privacy: 'Privacy' };
    return [h('h1', {}, 'Checks and rounds'), h('div', { class: 'row apart' }, h('h2', {}, 'What the program looks at by itself'), me.work && btn('Look again now', async e => { e.target.disabled = true; try { await api('/v1/again', {}); await load(); await draw(); say('Asked again.'); } catch (x) { say(x.message); e.target.disabled = false; } })),
      table('What the program looks at by itself', ['State', 'What', 'Found', 'Shown by'], v.checks.map(c => [tag(c.state), h('b', {}, c.title), nice(c.says), from[c.from]])),
      h('h2', {}, 'What people do again and again'), h('p', { class: 'mute' }, 'The rule says only that it has to be done from time to time. The days are ours, and you can change them.'),
      table('What people do again and again', ['State', 'What', 'Who', 'Last time', 'Next', ''], v.duties.map(d => [tag(d.state), h('b', {}, d.title), d.who || h('span', { class: 'late' }, 'Nobody'), d.last_on ? [h('span', { class: 'nowrap' }, day(d.last_on)), h('br'), h('span', { class: 'mute small' }, d.note)] : 'Never', h('span', { class: d.due_on < today ? 'late nowrap' : 'nowrap' }, day(d.due_on)), me.work && h('span', { class: 'row' }, btn(['Done', sr(d.title)], () => f.round(d), 'small go'), btn(['Change', sr(d.title)], () => f.duty(d), 'small'))])),
      h('details', {}, h('summary', {}, 'Every round so far'), table('Every round so far', ['Day', 'What', 'Found', 'By'], of('round').sort((a, b) => b.doc.on.localeCompare(a.doc.on)).map(e => [h('span', { class: 'nowrap' }, day(e.doc.on)), v.duties.find(d => d.id === e.doc.duty)?.title, e.doc.note, e.by])))];
  },
  people() {
    const list = all.people.filter(p => p.state === 'active'), s = all.settings, t = of('taught').map(e => e.doc), last = (id, what, course = '') => t.filter(x => x.user_id === id && x.what === what && x.course === course).map(x => x.on).sort().at(-1);
    const cell = (p, what, course) => { const on = last(p.user_id, what, course), due = what === 'course' && on ? add(on, s.again_days) : null, first = add([p.added_at.slice(0, 10), s.since].sort().at(-1), s.new_days); return h('span', {}, on ? h('span', { class: due && due < today ? 'late nowrap' : 'nowrap' }, day(on)) : first < today ? h('span', { class: 'late' }, 'Not done') : h('span', { class: 'mute' }, 'New here, by ' + day(first)), due && h('span', { class: 'mute small' }, h('br'), 'Again by ' + day(due)), me.work && (!on || due && due <= add(today, 60)) && [h('br'), btn(['Write down', sr(`${course || { agreement: 'signed agreement', clearance: 'check' }[what]}, ${p.name}`)], () => f.taught(p.user_id, what, course), 'small')]); };
    return [h('div', { class: 'row apart' }, h('h1', {}, many(list.length, 'person', 'people')), me.work && btn('Write down a course', () => f.taught(list[0]?.user_id, 'course', s.courses[0]))), h('p', { class: 'mute' }, 'Everybody who may sign in. The list comes from the sign-in by itself.'), table('People', ['Name', ...s.courses, 'Signed the rules', 'Checked before the start'], list.map(p => [h('b', {}, p.name), ...s.courses.map(c => cell(p, 'course', c)), cell(p, 'agreement'), cell(p, 'clearance')]), 'The sign-in is not connected, so nobody is on the list.'),
      h('details', {}, h('summary', {}, 'Everything that was written down'), table('Everything that was written down', ['Day', 'Who', 'What', 'Proof', 'By'], of('taught').sort((a, b) => b.doc.on.localeCompare(a.doc.on)).map(e => [h('span', { class: 'nowrap' }, day(e.doc.on)), person(e.doc.user_id), e.doc.course || { agreement: 'Signed the rules', clearance: 'Checked before the start' }[e.doc.what], e.doc.paper, e.by])))];
  },
  contracts() {
    const lack = all.agencies.filter(a => !of('contract').some(e => e.doc.kind === 'agency' && e.doc.agency_id === a.agency_id));
    const rows = kind => of('contract').filter(e => e.doc.kind === kind).map(e => { const d = e.doc, n = me.clauses.length - (d.clauses?.length ?? 0), over = d.ends_on && d.ends_on < today; return [h('b', {}, d.party), d.what, d.ended_on ? 'Ended ' + day(d.ended_on) : d.signed_on ? h('span', { class: over ? 'late' : '' }, `Signed ${day(d.signed_on)}`, d.ends_on && `, until ${day(d.ends_on)}`) : h('span', { class: 'late' }, 'Not signed'), d.ended_on ? d.records ? `Records ${d.records} ${day(d.records_on)}` : h('span', { class: 'late' }, 'What became of the records?') : n ? h('span', { class: 'late' }, many(n, 'clause is', 'clauses are') + ' missing') : 'Every clause', d.tell_within_days ? many(d.tell_within_days, 'day') : 'Not named', acts('contract', e, f.contract, d.party)]; });
    const heads = ['With', 'What for', 'Signed', 'It says', 'Report a breach in', ''];
    return [h('div', { class: 'row apart' }, h('h1', {}, 'Contracts'), me.work && btn('Add a contract', () => f.contract(null, {}), 'go')), h('p', { class: 'mute' }, 'Patients\' records may only go to or come from somebody who has signed a business associate contract.'),
      lack.length > 0 && h('div', { class: 'do' }, h('h2', {}, 'No contract is on the list for'), h('ul', {}, lack.map(a => h('li', { class: 'row' }, a.name, me.work && btn(['Add it', sr('for ' + a.name)], () => f.contract(null, { kind: 'agency', agency_id: a.agency_id, party: a.name, what: 'We bill for their ambulance trips.' }), 'small'))))),
      h('h2', {}, 'Agencies we bill for'), table('Agencies we bill for', heads, rows('agency')), h('h2', {}, 'Who works for us and sees records'), table('Who works for us and sees records', heads, rows('helper'), 'Nobody yet. Think of the clearinghouse, the mail house, and whoever hosts the server.')];
  },
  devices() {
    const row = e => { const d = e.doc; return [h('b', {}, d.name), d.kind, d.serial, d.user_id ? person(d.user_id) : 'The company', d.encrypted ? 'Encrypted, seen ' + day(d.checked_on) : h('span', { class: 'late' }, 'Not encrypted'), d.gone_on ? `${d.gone[0].toUpperCase() + d.gone.slice(1)} ${day(d.gone_on)}. ${d.proof}` : 'Since ' + day(d.got_on), acts('device', e, f.device, d.name)]; }, heads = ['Name', 'Kind', 'Serial number', 'Who has it', 'Disk', 'Where it is', ''];
    return [h('div', { class: 'row apart' }, h('h1', {}, 'Devices'), me.work && btn('Add a device', () => f.device(), 'go')), h('p', { class: 'mute' }, 'Every computer, phone and disk that can hold patients\' records, or on which somebody signs in.'), h('h2', {}, 'In use'), table('Devices in use', heads, of('device').filter(e => !e.doc.gone_on).map(row)), h('h2', {}, 'Gone'), table('Devices that are gone', heads, of('device').filter(e => e.doc.gone_on).map(row))];
  },
  policies() {
    const now = of('policy').filter(e => !e.doc.replaced_on), lack = me.topics.filter(([id]) => !now.some(e => e.doc.covers.includes(id)));
    const row = e => { const d = e.doc, again = add([d.approved_on, d.read_on].sort().at(-1), 365); return [h('b', {}, d.title, d.version && ` (${d.version})`), h('ul', {}, d.covers.map(c => h('li', {}, me.topics.find(t => t[0] === c)?.[1]))), d.paper, `${d.approved_by}, ${day(d.approved_on)}`, d.replaced_on ? 'Replaced ' + day(d.replaced_on) : h('span', { class: again < today ? 'late' : '' }, 'Read again by ' + day(again)), h('span', { class: 'row' }, me.work && !d.replaced_on && btn(['Read, still right', sr(d.title)], async () => { try { if (!by()) throw new Error('Write your name at the top of the page first.'); await save('policy', e, { read_on: today }); await load(); await draw(); say('Written down.'); } catch (x) { say(x.message); } }, 'small'), acts('policy', e, f.policy, d.title))]; }, heads = ['Title', 'It says', 'Its text', 'Approved', 'Next', ''];
    return [h('div', { class: 'row apart' }, h('h1', {}, 'Policies'), me.work && btn('Add a policy', () => f.policy(null, []), 'go')), h('p', { class: 'mute' }, 'The texts lie elsewhere. Here it stands which one counts, who approved it, and when somebody last read it.'), lack.length > 0 && h('div', { class: 'do' }, h('h2', {}, 'No policy says yet'), h('ul', {}, lack.map(([id, t]) => h('li', { class: 'row' }, t, me.work && btn(['Add one', sr('for: ' + t)], () => f.policy(null, [id]), 'small'))))), table('Policies that count', heads, now.map(row)), of('policy').some(e => e.doc.replaced_on) && [h('h2', {}, 'Replaced'), table('Policies that were replaced', heads, of('policy').filter(e => e.doc.replaced_on).map(row))]];
  },
  risks() {
    const lv = d => { const n = d.likely * d.harm; return n >= 6 ? 'high' : n >= 3 ? 'middle' : 'low'; }, list = of('risk').sort((a, b) => b.doc.likely * b.doc.harm - a.doc.likely * a.doc.harm), known = new Set(list.map(e => e.doc.what));
    return [h('div', { class: 'row apart' }, h('h1', {}, many(list.length, 'risk')), me.work && btn('Add a risk', () => f.risk(null, {}), 'go')), h('p', { class: 'mute' }, 'What could go wrong with patients\' records, and what is done about it. It is the first paper anyone asks for after a breach.'),
      table('Risks', ['How big', 'What could happen', 'What is done', 'What comes next', ''], list.map(e => { const d = e.doc; return [h('span', { class: 'level ' + lv(d) }, { high: 'High', middle: 'Middle', low: 'Low' }[lv(d)]), [h('b', {}, d.what), d.where && h('span', { class: 'mute' }, h('br'), d.where)], d.now, d.state === 'open' ? [d.plan, h('br'), h('span', { class: d.due_on < today ? 'late' : 'mute' }, `${d.who}, by ${day(d.due_on)}`)] : d.state === 'accepted' ? 'It can stay: ' + d.reason : 'Enough is done', acts('risk', e, f.risk, d.what)]; }), 'The list is empty.'),
      me.work && h('details', { open: !list.length }, h('summary', {}, 'Things to think about'), h('p', { class: 'mute' }, 'Common ones in a billing office. Take what fits, and say yourself how likely and how bad it is.'), h('ul', { class: 'ticks' }, ideas.filter(x => !known.has(x)).map(x => h('li', { class: 'row' }, btn(['Take it', sr(x)], () => f.risk(null, { what: x }), 'small'), x))))];
  },
  incidents() {
    const list = of('incident').sort((a, b) => b.doc.found_on.localeCompare(a.doc.found_on));
    return [h('div', { class: 'row apart' }, h('h1', {}, 'Incidents'), me.work && btn('Something went wrong', () => f.incident(), 'go')), h('p', { class: 'mute' }, 'Also small things, and things that nearly happened: a false email, a lost phone, a letter in the wrong envelope. When records got out, it is a breach, and Privacy counts the days.'), table('Incidents', ['Noticed', 'What happened', 'What was done', 'Did records get out?', 'End', ''], list.map(e => { const d = e.doc; return [h('span', { class: 'nowrap' }, day(d.found_on)), d.what, d.done, d.records === 'yes' ? h('span', { class: d.breach_id ? '' : 'late' }, 'Yes. ', d.breach_id || 'Not in Privacy yet') : { no: 'No', unknown: h('span', { class: 'late' }, 'Nobody knows yet') }[d.records], d.closed_on ? [day(d.closed_on), d.learned && h('span', { class: 'mute' }, h('br'), d.learned)] : h('span', { class: 'late' }, 'Open'), acts('incident', e, f.incident, e.id)]; }))];
  },
  async binder() {
    const s = all.settings, v = all.view, c = v.counts, { days } = await api('/v1/days');
    return [h('div', { class: 'row apart' }, h('h1', {}, 'The binder'), btn('Print', () => { document.body.classList.add('binder'); print(); }, 'go noprint')), h('p', { class: 'mute noprint' }, 'Everything on paper, for an agency or an auditor who asks how patients\' records are kept safe. It names the people who work here, and no patient.'),
      h('section', { class: 'box' }, h('h2', {}, s.company || 'The company'), h('p', {}, `How the HIPAA Security Rule (45 CFR 164.302 to 164.318) is kept, on ${day(today)}.`), h('p', {}, `Security official: ${s.official || 'nobody is named'}${s.contact ? ', ' + s.contact : ''}.`), h('p', {}, `Of ${v.points.length} points, ${c.good ?? 0} are in order, ${c.decided ?? 0} are decided in another way, ${c.unknown ?? 0} are not known yet, and ${c.bad ?? 0} are not in order.`)),
      parts.map(([sec, name]) => [h('h2', {}, `${name} (${sec})`), v.points.filter(p => p.ref.startsWith(sec)).map(point)]), h('h2', {}, 'Rounds in the last year'), table('Rounds in the last year', ['Day', 'What', 'Found', 'By'], of('round').filter(e => e.doc.on > add(today, -366)).sort((a, b) => b.doc.on.localeCompare(a.doc.on)).map(e => [day(e.doc.on), v.duties.find(d => d.id === e.doc.duty)?.title, e.doc.note, e.by])),
      h('h2', {}, 'Contracts'), table('Contracts', ['With', 'Signed', 'Ended'], of('contract').map(e => [e.doc.party, day(e.doc.signed_on) || 'Not signed', day(e.doc.ended_on)])), h('h2', {}, 'Each day so far'), table('Each day so far', ['Day', 'In order', 'Decided', 'Not known', 'Not in order'], days.slice(0, 400).map(d => [day(d.day), ...['good', 'decided', 'unknown', 'bad'].map(k => String(d.counts?.[k] ?? 0))]))];
  },
  settings() {
    const d = all.settings, e = of('company')[0];
    return [h('div', { class: 'row apart' }, h('h1', {}, 'Settings'), h('span', { class: 'row' }, me.work && btn(e ? 'Change' : 'Fill them in', f.settings, 'go'), e && btn('Past', () => past('company', 'company')))), !e && h('div', { class: 'do' }, h('h2', {}, 'Begin here'), h('p', {}, 'Name the company and the person who is responsible.')), h('div', { class: 'facts' }, [[d.company || 'Not named', 'The company'], [d.official || 'Nobody', 'The security official'], [d.contact || 'Not said', 'How to reach them'], [day(d.since), 'Kept here since']].map(([a, b]) => h('div', {}, h('b', { class: 'small' }, a), b))), h('section', { class: 'box' }, h('h2', {}, 'Courses'), h('ul', {}, d.courses.map(x => h('li', {}, x))), h('p', { class: 'mute' }, `A new person has ${many(d.new_days, 'day')}. Again after ${many(d.again_days, 'day')}.`)),
      h('section', { class: 'box' }, h('h2', {}, 'How the rule was read'), Object.entries(me.read).map(([k, t]) => h('p', {}, h('b', {}, `${all.view.points.filter(p => p.read === k).length} points. `), t)), h('p', { class: 'mute' }, 'The clauses of a contract (45 CFR 164.504(e)(2)) and the 60 days for a breach (164.410) are from general knowledge. A lawyer should look at all of it once.'))];
  },
};
const ideas = ['Somebody opens a false email and gives away a password', 'A laptop or phone is lost or stolen', 'Programs that lock all files and ask for money', 'Somebody looks up a neighbor, a relative or a famous patient', 'A bill or a letter goes to the wrong person', 'A fax goes to a wrong number', 'Somebody who left can still sign in', 'Somebody works at home on a computer that others use too', 'The clearinghouse or the mail house loses our records', 'Fire or water destroys the server and the copies together', 'The power or the network is away for days', 'Old disks or papers are thrown away without being destroyed', 'Two people use one sign-in', 'An update is not put in, and a known hole stays open'];

let turn = 0;
async function load() { all = await api('/v1/view'); today = all.view.today; }
async function draw(move) {
  const [name, id] = (location.hash.slice(1) || 'todo').split('/'), now = ++turn; document.body.classList.remove('binder');
  let kids; try { kids = await (Object.hasOwn(pages, name) ? pages[name] : pages.todo)(id); } catch (e) { kids = [h('h1', {}, 'That did not work'), h('p', { class: 'err' }, e.message)]; }
  if (now !== turn) return;
  $('main').replaceChildren(...kids.flat(9).filter(Boolean));
  $('nav').replaceChildren(...[['todo', 'To do'], ['rule', 'The rule'], ['checks', 'Checks'], ['people', 'People'], ['contracts', 'Contracts'], ['devices', 'Devices'], ['policies', 'Policies'], ['risks', 'Risks'], ['incidents', 'Incidents'], ['binder', 'Binder'], ['settings', 'Settings']].map(([k, t]) => h('a', { href: '#' + k, 'aria-current': k === (Object.hasOwn(pages, name) ? name : 'todo') ? 'page' : null }, t)));
  document.title = ($('main').querySelector('h1')?.textContent ?? '') + ', Loaded Mile safeguards';
  if (move) { $('main').focus({ preventScroll: true }); scrollTo(0, 0); }
}
addEventListener('afterprint', () => document.body.classList.remove('binder'));
try { $('by').value = localStorage.getItem('safeguards-name') ?? ''; } catch { /* private window */ }
$('by').onchange = () => { try { localStorage.setItem('safeguards-name', $('by').value); } catch { /* same */ } };
addEventListener('hashchange', () => draw(true));
document.querySelector('.skip').onclick = e => { e.preventDefault(); $('main').focus(); }; // its address would be taken for a page
try { me = await api('/v1/me'); $('byline').hidden = !!me.you; await load(); await draw(); } catch (e) { $('main').replaceChildren(h('h1', {}, 'Safeguards could not open'), h('p', { class: 'err' }, e.message)); }
