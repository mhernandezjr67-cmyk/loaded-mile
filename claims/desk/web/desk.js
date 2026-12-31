const $ = s => document.querySelector(s), main = $('#main');
const el = (tag, props = {}, ...kids) => { const e = document.createElement(tag); for (const [k, v] of Object.entries(props)) { if (v == null || v === false) continue; if (k.startsWith('on')) e.addEventListener(k.slice(2), v); else if (k === 'class') e.className = v; else e.setAttribute(k, v === true ? '' : v); } e.append(...kids.flat().filter(k => k != null && k !== false)); return e; };
const plural = (n, one, many = one + 's') => `${n.toLocaleString('en-US')} ${n === 1 ? one : many}`;
const months = 'Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec'.split(' ');
const day = d => { if (!d) return ''; const [y, m, x] = d.split('-'); return `${months[m - 1]} ${+x}, ${y}`; };
let me = { agencies: [], may_answer: [] }, shown = 0;
const keep = { get: k => { try { return localStorage.getItem(k) || ''; } catch { return ''; } }, set: (k, v) => { try { localStorage.setItem(k, v); } catch { /* the name is typed again next time */ } } };

async function call(path, send) {
  let r;
  try { r = await fetch(path, send && { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(send) }); } catch { throw new Error('The server does not answer. Check that it is running, then try again.'); }
  const stale = r.headers.get('X-Stale'); $('#stale').hidden = !stale; $('#stale').textContent = stale || '';
  const j = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(j.error || 'Something went wrong. Try again.');
  return j;
}

/* The words for each kind of question. */
const yesno = (yes, no) => f => [f.pick('v', 'no', ...no), f.pick('v', 'yes', ...yes)];
const kinds = {
  pays_without_transport: { title: q => `Does ${q.payer_name} pay when nobody is transported?`, short: 'Calls without a transport', plan: true, body: yesno(['Yes, for some calls', 'Those where the crew gave care are billed as A0998.'], ['No', 'These trips close with nothing to bill.']), value: f => ({ yes: f.v === 'yes' }), says: v => v.yes ? 'Pays for some' : 'Does not pay' },
  letters_without_transport: { title: q => `Which letters does ${q.payer_name} want when nobody is transported?`, short: 'Letters without a transport', plan: true, body: f => [f.pick('v', 'none', 'No letters', 'A0998 goes alone.'), f.pick('v', 'pickup_twice', 'The pickup place twice', 'SS at a scene, RR at a home.')], value: f => ({ text: f.v }), says: v => v.text === 'none' ? 'No letters' : 'The pickup place twice' },
  shared_ride: { title: q => `How does ${q.payer_name} want a ride with several patients?`, short: 'Several patients on board', plan: true, body: f => [f.pick('v', 'gm', 'With GM', 'GM on every line, as Medicare wants it.'), f.pick('v', 'none', 'With no mark', 'The claim looks like any other.')], value: f => ({ text: f.v }), says: v => v.text === 'gm' ? 'With GM' : 'With no mark' },
  claim_form: { title: q => `Which claim does ${q.payer_name} want from a hospital's ambulance?`, short: 'Kind of claim', plan: true, body: f => [f.pick('v', 'professional', 'The ambulance claim', '837P, or the CMS-1500 on paper.'), f.pick('v', 'institutional', "The hospital's claim", '837I, or the UB-04 on paper.')], value: f => ({ text: f.v }), says: v => v.text === 'institutional' ? "The hospital's claim" : 'The ambulance claim' },
  authorization_for_non_emergency: { title: q => `Does ${q.payer_name} need an authorization for planned trips?`, short: 'Authorization for planned trips', plan: true, body: yesno(['Yes', 'Trips without one keep waiting for it.'], ['No']), value: f => ({ yes: f.v === 'yes' }), says: v => v.yes ? 'Needed' : 'Not needed' },
  pcs_for_non_emergency: { title: q => `Does ${q.payer_name} want a physician certification for planned trips?`, short: 'Physician certification', plan: true, body: yesno(['Yes', 'Trips without a good one keep waiting for it.'], ['No']), value: f => ({ yes: f.v === 'yes' }), says: v => v.yes ? 'Wanted' : 'Not wanted' },
  filing_limit_days: { title: q => `How many days does ${q.payer_name} give to file a claim?`, short: 'Days to file', plan: true, body: f => [f.text('days', 'Days', 'Counted from the trip, or from the payer before this one.', { type: 'number', min: 1, max: 1100, required: true })], value: f => ({ days: +f.days }), says: v => `${v.days} days` },
  claim_filing_code: { title: q => `Which claim filing code does ${q.payer_name} use?`, short: 'Claim filing code', plan: true, body: f => [f.text('text', 'Filing code', 'Two letters or digits. The clearinghouse or the plan can tell you.', { maxlength: 2, size: 4, required: true, autocapitalize: 'characters' })], value: f => ({ text: f.text }), says: v => v.text },
  separate_trips: { title: () => 'Were these two trips, or one trip entered twice?', short: 'Two trips or one', body: (f, q) => [f.pick('v', 'two', 'Two trips', 'Both are billed. Keep both run reports ready, in case the payer takes the second for a copy.'), ...q.trip_ids.map(t => f.pick('v', t, `One trip. Keep ${t}`, 'The other one is not billed.'))], value: f => f.v === 'two' ? { yes: true } : { keep_trip_id: f.v }, says: v => v.keep_trip_id ? `One trip, kept ${v.keep_trip_id}` : 'Two trips' },
  signer_is_not_crew: { title: () => 'Is the signer a different person from the crew member?', short: 'Signer shares a crew name', body: f => [f.pick('v', 'yes', 'Yes, two people with the same name', 'If the crew member signed, leave this open and get a new certification.')], value: () => ({ yes: true }), says: () => 'Two people' },
  emergency_condition_code: { title: () => 'Which emergency condition code does the chart support?', short: 'Emergency condition code', body: f => [f.text('text', 'ICD-10 code', "From Texas Medicaid's list. It goes on the claim beside the other diagnoses. Example: R07.9, chest pain.", { required: true, maxlength: 8, size: 10, autocapitalize: 'characters' })], value: f => ({ text: f.text }), says: v => v.text },
  medicare_never_covers: { title: () => 'Medicare never covers this trip. What now?', short: 'Medicare never covers it', body: f => [f.pick('v', 'bill_for_denial', 'Ask Medicare to refuse it', 'Choose this when another payer may pay, or when the patient asks for it. The claim carries GY.'), f.pick('v', 'no_medicare_claim', 'Do not bill Medicare', 'The trip closes with no claim. The agency may charge the patient.')], value: f => ({ text: f.v }), says: v => v.text === 'bill_for_denial' ? 'Ask for a refusal' : 'Not billed' },
  liability_claim_withdrawn: { title: () => 'Give up the claim against the liability insurer, and bill Medicare?', short: 'Liability claim given up', body: f => [f.pick('v', 'yes', 'Yes, it is withdrawn', 'The claim against the insurer and any lien are taken back. Medicare is billed as if the insurer had paid nothing, and gets its money back if the insurer ever pays. The agency may not have both. To keep the claim, leave this open and watch the last day.')], value: () => ({ yes: true }), says: () => 'Given up' },
  medicare_denial_is_final: { title: () => "Is Medicare's denial final?", short: "Medicare's denial", body: f => [f.pick('v', 'yes', 'Yes, it is final', "A judge has decided the appeal, or Medicare denied it because the patient has no Part B or because of the destination. The claim then goes to Texas Medicaid on paper, with Medicare's notice and the judge's letter. If the appeal is still open, leave this open too.")], value: () => ({ yes: true }), says: () => 'Final' },
  nearest_facility: { title: () => 'Which nearer facility could have given the care?', short: 'Nearer facility', body: f => [f.text('text', 'Facility', '', { required: true, maxlength: 80, size: 34 }), f.text('miles', 'Loaded miles from the pickup', 'Only these miles are billed.', { inputmode: 'decimal', pattern: '\\d{1,4}(\\.\\d{1,3})?', required: true, size: 8 })], value: f => ({ text: f.text, loaded_miles: +f.miles }), says: v => `${v.text}, ${v.loaded_miles} miles` },
  service_first_hospital_lacked: { title: () => 'Which service did the first hospital not have?', short: 'Reason for the transfer', body: f => [f.text('text', 'Service', 'It goes on the claim, in up to 24 letters. Example: cardiac catheterization.', { required: true, maxlength: 24, size: 44 })], value: f => ({ text: f.text }), says: v => v.text },
};
const kind = w => kinds[w] || { title: () => w, short: w, says: v => JSON.stringify(v) };

const agency = () => $('#agency').value, query = () => agency() ? `?agency_id=${encodeURIComponent(agency())}` : '';
const nameOf = id => me.agencies.find(a => a.agency_id === id)?.name || id;
const say = t => { $('#say').textContent = ''; setTimeout(() => { $('#say').textContent = t; }, 30); };

function fields(q) {
  let n = 0;
  return {
    pick: (name, value, label, more) => el('label', { class: 'pick' }, el('input', { type: 'radio', name, value, required: true }), el('span', {}, el('b', {}, label), more && el('small', {}, more))),
    text: (name, label, more, props) => { const id = `f${++n}`; return el('div', { class: 'f' }, el('label', { for: id }, label), more && el('small', { id: id + 'h' }, more), el('input', { id, name, type: 'text', autocomplete: 'off', 'aria-describedby': more ? id + 'h' : null, ...props })); },
  };
}

function effectWords(e) {
  const p = [];
  if (e.now_ready) p.push(`${plural(e.now_ready, 'trip')} can be billed`);
  if (e.now_closed) p.push(`${plural(e.now_closed, 'trip')} ${e.now_closed === 1 ? 'closes' : 'close'} with nothing to bill`);
  if (e.now_on_paper) p.push(`${plural(e.now_on_paper, 'trip')} can be printed and mailed`);
  if (e.still_held) p.push(`${plural(e.still_held, 'trip')} still ${e.still_held === 1 ? 'waits' : 'wait'} for something else`);
  if (e.other_trips_changed) p.push(`${plural(e.other_trips_changed, 'other trip')} ${e.other_trips_changed === 1 ? 'changes' : 'change'} too`);
  return p.length ? p.join('. ') + '.' : 'No trip changes.';
}
const reasons = e => e.still_held_by?.length ? el('details', {}, el('summary', {}, 'What they still wait for'), el('ul', {}, e.still_held_by.slice(0, 12).map(r => el('li', { class: 'small' }, `${plural(r.trips, 'trip')}: ${r.reason}`)))) : null;

function answerForm(q, after) {
  const k = kind(q.what), f = fields(q);
  if (!me.may_answer.includes(q.agency_id)) return el('p', { class: 'mute' }, 'You can read this question. Answering it needs a biller at this agency.');
  const err = el('p', { class: 'err', role: 'alert' }), does = el('p', { class: 'does', role: 'status' }), more = el('div'), go = el('button', { class: 'btn go' }, 'Save this answer');
  const form = el('form', { novalidate: true }, el('fieldset', {}, el('legend', {}, 'Your answer'), k.body(f, q)),
    el('div', { class: 'f' }, el('label', { for: 'basis' }, 'What does it rest on?'), el('small', { id: 'bh' }, k.plan ? 'The contract page, or who you spoke to and when.' : 'What you looked at, or who you spoke to.'), el('input', { id: 'basis', name: 'basis', maxlength: 300, required: true, 'aria-describedby': 'bh', autocomplete: 'off' })),
    k.plan && el('div', { class: 'row' }, el('div', { class: 'f' }, el('label', { for: 'from' }, 'From trip date'), el('input', { id: 'from', name: 'from', type: 'date', value: q.first_trip_date })), el('div', { class: 'f' }, el('label', { for: 'to' }, 'Until (leave empty if open)'), el('input', { id: 'to', name: 'to', type: 'date' }))),
    does, more, err, el('div', {}, go));
  const given = () => { const d = Object.fromEntries(new FormData(form)); return { question_id: q.question_id, value: k.value(d), basis: d.basis, from: d.from || '', to: d.to || '', last_answer_id: q.last_answer_id || '', ...(me.signed_in ? {} : { answered_by: $('#who').value }) }; };
  const filled = () => [...form.elements].every(e => e.name === 'basis' || !e.willValidate || e.checkValidity());
  let tick = 0;
  const preview = async () => {
    const mine = ++tick;
    err.textContent = '';
    if (!filled()) { does.textContent = ''; more.replaceChildren(); return; }
    try { const e = await call('api/try', given()); if (mine === tick) { does.textContent = 'With this answer: ' + effectWords(e); more.replaceChildren(...[reasons(e)].filter(Boolean)); } } catch (x) { if (mine === tick) { does.textContent = ''; more.replaceChildren(); err.textContent = x.message; } }
  };
  let wait; form.addEventListener('input', e => { if (e.target.name === 'basis') return; clearTimeout(wait); wait = setTimeout(preview, 250); });
  form.addEventListener('submit', async ev => {
    ev.preventDefault(); err.textContent = '';
    const bad = [...form.elements].find(e => e.willValidate && !e.checkValidity());
    if (bad) { err.textContent = bad.type === 'radio' ? 'Choose an answer.' : bad.validity.valueMissing ? `Fill in "${bad.labels[0].textContent}".` : `Check "${bad.labels[0].textContent}".`; bad.focus(); return; }
    if (!me.signed_in && !$('#who').value.trim()) { err.textContent = 'Type your name at the top right first. It is kept with the answer.'; $('#who').focus(); return; }
    clearTimeout(wait); tick++; go.disabled = true;
    try { after(await call('api/answers', given())); } catch (x) { err.textContent = x.message; go.disabled = false; }
  });
  return form;
}

const cell = (label, ...v) => el('td', { 'data-l': label }, ...v);
const tripTable = trips => el('div', { class: 'scroll' }, el('table', { class: 'cards' }, el('thead', {}, el('tr', {}, ['Trip', 'Date', 'Patient', 'From and to', 'Miles', 'Crew'].map(h => el('th', { scope: 'col' }, h)))),
  el('tbody', {}, trips.flatMap(t => [el('tr', {}, cell('Trip', el('span', { class: 'num' }, t.trip_id)), cell('Date', el('span', {}, day(t.date_of_service), t.pickup_time && el('span', { class: 'mute' }, ` ${t.pickup_time}`))), cell('Patient', t.patient),
    cell('From and to', el('span', {}, `${t.from} to ${t.to}`, t.also_held_by.length ? el('span', { class: 'small mute' }, el('br'), `Also waits: ${t.also_held_by[0]}${t.also_held_by.length > 1 ? ` And ${t.also_held_by.length - 1} more.` : ''}`) : null)), cell('Miles', el('span', { class: 'num' }, t.miles || 'none')), cell('Crew', t.crew.join(', '))), el('tr', { class: 'more' }, el('td', { colspan: 6 }, el('details', {}, el('summary', { class: 'small', 'aria-label': `How trip ${t.trip_id} is worked out` }, 'How it is worked out'), el('pre', { class: 'small', tabindex: 0, role: 'region', 'aria-label': `Trip ${t.trip_id}` }, t.worked_out))))]))));

const pastList = l => l.length ? el('section', {}, el('h2', {}, 'Earlier answers'), el('ul', {}, l.map(a => el('li', { class: 'small' }, el('span', { class: a.withdrawn ? 'gone' : '' }, `${kind(a.what).says(a.value)}. ${a.basis}`), ` ${a.answered_by}, ${day(a.answered_on)}.`, a.withdrawn && ` Taken back by ${a.withdrawn.by}: ${a.withdrawn.why}`)))) : null;

async function questions(id, saved) {
  const turn = ++shown, p = await call('api/questions' + query());
  if (turn !== shown) return;
  $('#count').textContent = p.totals.questions || '';
  const t = p.totals, list = el('section', { class: 'list', 'aria-label': 'Questions' }, el('div', { class: 'top' }, el('h1', { tabindex: -1 }, plural(p.total, 'open question')), el('p', { class: 'mute small' }, `${plural(t.trips_waiting_on_answers, 'trip')} wait only for these answers. ${t.ready.toLocaleString('en-US')} can be billed, ${t.held.toLocaleString('en-US')} are held.`)),
    el('ul', {}, p.questions.map(q => el('li', {}, el('a', { href: `#/questions/${q.question_id}`, 'aria-current': q.question_id === id ? 'true' : null }, el('b', {}, kind(q.what).title(q)), el('span', {}, [q.agency_name, q.trip_ids?.length ? q.trip_ids.join(' and ') : plural(q.trips_waiting, 'trip'), q.file_by && !q.hurry && `file by ${day(q.file_by)}`].filter(Boolean).join(' · '), q.hurry && el('strong', { class: 'soon' }, q.file_by ? ` · File by ${day(q.file_by)}` : ` · First trip ${day(q.first_trip_date)}`)))))),
    p.total > p.questions.length && el('p', { class: 'empty small' }, `The ${p.questions.length} most useful are shown. More appear as these are answered.`));
  const one = el('section', { class: 'one', 'aria-label': 'The question' }), pair = el('div', { class: 'pair' + (id || saved ? ' on' : '') }, list, one);
  if (saved) {
    const e = saved, a = e.answer, next = p.questions[0];
    one.append(el('a', { class: 'back', href: '#/questions' }, 'All questions'), el('div', { class: 'done' }, el('h2', { tabindex: -1, id: 'saved' }, 'Saved'), el('p', {}, `${kind(a.what).says(a.value)}. ${effectWords(e)}`), reasons(e), el('p', { class: 'small' }, el('a', { href: '#/answers' }, 'See or take back this answer'))),
      next ? el('p', {}, el('a', { class: 'btn', href: `#/questions/${next.question_id}`, id: 'next' }, `Next: ${kind(next.what).title(next)}`)) : el('p', {}, 'No question is left.'));
  } else if (id) {
    try {
      const q = await call('api/questions/' + encodeURIComponent(id)); if (turn !== shown) return;
      const trips = el('section', {}, el('h2', {}, plural(q.trips_waiting, 'trip') + ' waiting'), q.trips_waiting > 50 && el('p', { class: 'small mute' }, 'The first 50 are shown.'), tripTable(q.trips)), first = q.trip_ids?.length; // the trips themselves are the evidence
      one.append(...[el('a', { class: 'back', href: '#/questions' }, 'All questions'), el('h2', { tabindex: -1, id: 'q' }, kind(q.what).title(q)),
        el('div', { class: 'why' }, el('p', {}, q.reason), el('p', { class: 'small mute' }, `${q.agency_name}. `, q.sources.filter(s => s.url).slice(0, 2).map(s => el('span', {}, el('a', { href: s.url, target: '_blank', rel: 'noopener noreferrer' }, s.title), s.section ? `, ${s.section}. ` : '. ')))),
        first && trips,
        answerForm(q, e => { say('Saved. ' + effectWords(e)); if (location.hash !== '#/questions') { history.replaceState(null, '', '#/questions'); } questions('', e).then(() => $('#saved')?.focus(), show); }),
        !first && trips, pastList(q.past_answers)].filter(Boolean));
    } catch (x) { one.append(el('a', { class: 'back', href: '#/questions' }, 'All questions'), el('p', { class: 'err', role: 'alert' }, x.message)); }
  } else one.append(p.total ? el('p', { class: 'mute' }, 'Choose a question. Those with a filing deadline in the next 14 days are on top, then the ones that free the most trips.') : el('p', {}, 'No question is open. Trips that are still held wait on facts from others.'));
  main.replaceChildren(pair);
}

async function elsewhere() {
  const turn = ++shown, p = await call('api/elsewhere' + query()); if (turn !== shown) return;
  main.replaceChildren(el('section', { class: 'wide' }, el('h1', { tabindex: -1 }, 'Waiting on others'), el('p', { class: 'mute' }, 'These trips need a fact from the crew, the patient or the payer. Put it on the trip record. It cannot be answered here. What must be filed within 14 days is on top.'),
    p.reasons.length ? el('div', { class: 'scroll' }, el('table', {}, el('thead', {}, el('tr', {}, el('th', { scope: 'col', class: 'r' }, 'Trips'), el('th', { scope: 'col' }, 'What is missing'), el('th', { scope: 'col' }, 'File by'), el('th', { scope: 'col' }, 'Example'))), el('tbody', {}, p.reasons.map(r => el('tr', {}, el('td', { class: 'r num' }, r.trips.toLocaleString('en-US')), el('td', {}, r.reason), el('td', {}, r.file_by ? el(r.hurry ? 'strong' : 'span', { class: r.hurry ? 'soon' : 'mute' }, day(r.file_by)) : ''), el('td', { class: 'num' }, r.example_trip_id)))))) : el('p', {}, 'Nothing.')));
}

async function answers() {
  const turn = ++shown, p = await call('api/answers' + query()); if (turn !== shown) return;
  const row = a => {
    const box = el('div');
    const back = () => { const why = el('input', { id: 'w' + a.answer_id, maxlength: 300, size: 28 }), err = el('p', { class: 'err', role: 'alert' });
      box.replaceChildren(el('form', { onsubmit: async ev => { ev.preventDefault(); if (!why.value.trim()) { err.textContent = 'Say why.'; why.focus(); return; } if (!me.signed_in && !$('#who').value.trim()) { err.textContent = 'Type your name at the top right first.'; $('#who').focus(); return; } try { await call(`api/answers/${a.answer_id}/take-back`, { why: why.value, ...(me.signed_in ? {} : { answered_by: $('#who').value }) }); say('Taken back.'); await answers(); main.querySelector('h1').focus(); } catch (x) { err.textContent = x.message; } } }, el('div', { class: 'f' }, el('label', { for: 'w' + a.answer_id }, 'Why take it back?'), why), err, el('div', {}, el('button', { class: 'btn' }, 'Take it back'))), el('p', { class: 'small mute' }, 'Claims already sent stay sent.')); why.focus(); };
    if (!a.withdrawn && me.may_answer.includes(a.agency_id)) box.append(el('button', { class: 'btn', type: 'button', onclick: back, 'aria-label': `Take back: ${kind(a.what).short}, ${a.payer_name || a.trip_ids?.join(', ')}` }, 'Take back'));
    return el('tr', {}, cell('Question', el('span', {}, el('b', {}, kind(a.what).short), el('br'), a.payer_name || a.trip_ids?.join(', '), el('span', { class: 'small mute' }, el('br'), nameOf(a.agency_id)))),
      cell('Answer', el('span', {}, el('span', { class: a.withdrawn ? 'gone' : '' }, kind(a.what).says(a.value)), a.from || a.to ? el('span', { class: 'small mute' }, el('br'), [a.from && `from ${day(a.from)}`, a.to && `until ${day(a.to)}`].filter(Boolean).join(' ')) : null)), cell('Rests on', a.basis),
      cell('Who', el('span', {}, `${a.answered_by}, ${day(a.answered_on)}`, a.withdrawn && el('span', { class: 'small' }, el('br'), `Taken back by ${a.withdrawn.by}: ${a.withdrawn.why}`))), el('td', {}, box)); };
  main.replaceChildren(el('section', { class: 'wide' }, el('h1', { tabindex: -1 }, plural(p.total, 'answer') + ' given'), p.answers.length ? el('div', { class: 'scroll' }, el('table', { class: 'cards' }, el('thead', {}, el('tr', {}, ['Question', 'Answer', 'Rests on', 'Who', ''].map(h => el('th', { scope: 'col' }, h || el('span', { class: 'sr' }, 'Action'))))), el('tbody', {}, p.answers.map(row)))) : el('p', {}, 'Nobody has answered yet.')));
}

const show = x => main.replaceChildren(el('div', { class: 'empty' }, el('p', { class: 'err', role: 'alert' }, x.message), el('p', {}, el('button', { class: 'btn', onclick: () => go() }, 'Try again'))));
async function go(focus) {
  const [, screen = 'questions', id = ''] = location.hash.split('/');
  for (const s of ['questions', 'elsewhere', 'answers']) $('#t-' + s).toggleAttribute('aria-current', s === screen), s === screen && $('#t-' + s).setAttribute('aria-current', 'page');
  try { await (screen === 'elsewhere' ? elsewhere() : screen === 'answers' ? answers() : questions(id)); if (focus) (main.querySelector('#q') || main.querySelector('h1'))?.focus(); } catch (x) { show(x); }
}

(async () => {
  try { me = await call('api/session'); } catch (x) { show(x); return; }
  for (const a of me.agencies) $('#agency').append(el('option', { value: a.agency_id }, a.name));
  if (me.signed_in) { $('#me').textContent = me.name; document.querySelectorAll('.who').forEach(e => { e.hidden = true; }); } else { $('#who').value = keep.get('who'); $('#who').addEventListener('input', e => keep.set('who', e.target.value)); }
  $('#agency').addEventListener('change', () => { if (location.hash.startsWith('#/questions/')) location.hash = '#/questions'; else go(); });
  addEventListener('hashchange', () => go(true));
  go();
})();
