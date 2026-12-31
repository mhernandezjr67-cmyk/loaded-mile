const $ = id => document.getElementById(id);
const h = (tag, props = {}, ...kids) => {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) { if (v == null || v === false) continue; if (k.startsWith('on')) e.addEventListener(k.slice(2), v); else if (k === 'class') e.className = v; else if (k === 'style') e.style.cssText = v; else e.setAttribute(k, v === true ? '' : v); }
  e.append(...kids.flat(5).filter(x => x != null && x !== false)); return e;
};
const api = async path => { const r = await fetch(path), out = await r.json(); if (!r.ok) throw new Error(out.message); return out; };
const usd = c => (c / 100).toLocaleString('en-US', { style: 'currency', currency: 'USD', maximumFractionDigits: 0 });
const cents = c => (c / 100).toLocaleString('en-US', { style: 'currency', currency: 'USD' });
const count = n => n.toLocaleString('en-US'), trips = n => count(n) + (n === 1 ? ' trip' : ' trips');
const days = d => d == null ? 'not yet' : d + (d === 1 ? ' day' : ' days'), pct = r => r ? r.percent.toFixed(1) + '%' : '-';
const month = m => new Date(m + '-15').toLocaleDateString('en-US', { month: 'short', year: 'numeric' });
let info, report, asked = 0;
const query = more => new URLSearchParams(Object.entries({ agency_id: $('agency').value, from: $('from').value, to: $('to').value, payer: $('payer').value, as_of: $('as_of').value, ...more }).filter(x => x[1]));

// Hover text for the bars. Everything in it also stands in the table.
const tip = text => ({ onpointermove: e => { $('tip').textContent = text; $('tip').hidden = false; const w = $('tip').offsetWidth; $('tip').style.left = Math.max(6, Math.min(e.clientX + 12, innerWidth - w - 8)) + 'px'; $('tip').style.top = e.clientY + 16 + 'px'; }, onpointerleave: () => { $('tip').hidden = true; } });
// A number that opens the trips behind it.
const num = (n, text, title) => n.trips ? h('button', { class: 'n', type: 'button', onclick: () => behind(n.cell, title) }, text) : text;

async function behind(cell, title) {
  const box = $('dialog');
  try {
    const out = await api('/v1/trips?' + query({ cell }));
    box.replaceChildren(h('h2', { id: 'dialog-title' }, title), h('p', { class: 'note' }, trips(out.all) + (out.all > out.trips.length ? `. The first ${out.trips.length} are shown, and the spreadsheet has them all.` : '.')),
      h('div', { class: 'scroll', tabindex: '0', role: 'region', 'aria-label': 'Trips' }, h('table', {}, h('thead', {}, h('tr', {}, ['Trip', 'Date', 'First payer', 'Level'].map(x => h('th', {}, x)), h('th', { class: 'r' }, 'Amount'), h('th', { class: 'r' }, 'Still owed'), h('th', {}, 'Who has to act'))),
        h('tbody', {}, out.trips.map(t => h('tr', {}, h('td', {}, t.trip_id), h('td', {}, t.service_date), h('td', {}, t.payer), h('td', {}, t.level), h('td', { class: 'r' }, cents(Math.abs(t.cents))), h('td', { class: 'r' }, cents(t.owed_cents)), h('td', {}, t.where)))))),
      h('div', { class: 'row' }, h('a', { href: '/v1/trips?' + query({ cell, as: 'csv' }) }, 'Get as a spreadsheet'), h('button', { type: 'button', onclick: () => box.close() }, 'Close')));
    box.showModal();
  } catch (e) { trouble(e.message); }
}
function trouble(text) { $('state').className = 'bad'; $('state').textContent = text; }

const tile = (label, value, small) => h('div', { class: 'tile' }, h('p', { class: 'l' }, label), h('p', { class: 'v' }, value), h('p', { class: 's' }, small));
const table = (heads, rows) => h('div', { class: 'scroll', tabindex: '0', role: 'region', 'aria-label': 'Table with ' + heads.map(x => x[0]).filter(x => typeof x === 'string' && x).join(', ') }, h('table', {}, h('thead', {}, h('tr', {}, heads.map(x => h('th', { class: x[1] }, x[0])))), h('tbody', {}, rows)));
const td = (x, c) => h('td', { class: c }, x);
const legend = list => h('p', { class: 'legend' }, list.map(x => h('span', {}, h('i', { class: x[0] }), x[1])));
const share = r => r ? [pct(r), ' ', h('span', { class: 'range' }, `${r.low} to ${r.high}`)] : '-';

function draw(r) {
  const c = r.change, up = c && c.is.cents >= c.was.cents, early = m => m.settled && m.settled.percent < 80;
  const most = Math.max(1, ...r.months.map(m => m.charged.cents - m.taken_off.cents)), oldest = Math.max(1, ...r.ages.map(a => a.all.cents)), noes = Math.max(1, ...r.denied_for.map(x => x.trips));
  const swing = c ? Math.max(1, ...[c.more_or_fewer_trips_cents, c.other_kinds_of_trips_cents, c.more_or_less_for_each_trip_cents].map(Math.abs)) : 1;
  const cause = (name, v) => h('tr', {}, td(name), td((v < 0 ? '−' : '+') + usd(Math.abs(v)), 'r'), td(h('div', { class: 'swing' }, v !== 0 && h('i', { class: v > 0 ? 'up' : 'down', style: `width:${Math.abs(v) / swing * 48}%` })), 'bar'));
  $('main').replaceChildren(...[
    h('div', { class: 'tiles' }, tile('Collected', usd(r.collected_cents), `${count(r.rides)} patients carried, ${usd(r.charged.cents)} charged`), tile('Still open', num(r.open, usd(r.open.cents), 'Still open'), r.days_open == null ? '' : `${days(r.days_open)} of charging`),
      tile('Collected, of what is decided', pct(r.collected_of_decided), `${usd(r.written_off.cents + r.to_collections.cents)} lost`), tile('Half paid something within', days(r.speed.trip_to_first_money.median_days), `nine in ten: ${days(r.speed.trip_to_first_money.most_days)}`),
      tile('Paid the first time', pct(r.paid_first_time), r.paid_first_time ? `of ${count(r.paid_first_time.of)} claims` : ''), tile('Announced, not at the bank', num(r.announced, usd(r.announced.cents), 'Payers say they paid, and the bank has not seen it'), trips(r.announced.trips))),
    h('p', { class: 'links', style: 'margin:14px 0 0' }, h('a', { href: '/v1/report.pdf?' + query() }, 'Print this report (PDF)'), h('a', { href: '/v1/months.csv?' + query() }, 'Months as a spreadsheet')),

    h('h2', {}, 'What became of each month’s trips'), h('p', { class: 'note' }, 'The bar is the money that can be collected: what was charged, less what a contract or the law takes off. Until a payer answers, the whole charge counts, so new months look long. Months in gray have less than 80% decided, and it is too early to judge them.'),
    legend([['got', 'Collected'], ['open', 'Still open'], ['lost', 'Lost']]),
    table([['Month of the trip'], ['Trips', 'r'], ['Can be collected', 'r'], ['', 'bar'], ['Collected', 'r'], ['Open', 'r'], ['Lost', 'r'], ['Collected of decided', 'r'], ['Decided', 'r']], [...r.months].reverse().map(m => {
      const got = m.paid_by_payers.cents + m.paid_by_patients.cents, lost = m.written_off.cents + m.to_collections.cents, all = m.charged.cents - m.taken_off.cents;
      return h('tr', { class: early(m) && 'early' }, td(month(m.month)), td(num(m.rides, count(m.rides.trips), 'Trips of ' + month(m.month)), 'r'), td(usd(all), 'r'),
        td(h('div', { class: 'stack', style: `width:${Math.max(1, all / most * 100)}%`, ...tip(`${month(m.month)}: ${usd(got)} collected, ${usd(m.open.cents)} open, ${usd(lost)} lost`) }, [['got', got], ['open', m.open.cents], ['lost', lost]].filter(x => x[1] > 0).map(x => h('i', { class: x[0], style: `flex:${x[1]} 1 0` }))), 'bar'),
        td(usd(got), 'r'), td(num(m.open, usd(m.open.cents), 'Open from ' + month(m.month)), 'r'), td(usd(lost), 'r'), td(m.collected_of_decided ? pct(m.collected_of_decided) : '-', 'r'), td(m.settled ? pct(m.settled) : '-', 'r'));
    })),

    h('h2', {}, 'Who has to act on open money'), h('p', { class: 'note' }, 'By days since the trip. Until a payer has answered, the whole charge counts as open.'), legend(info.ages.map((x, i) => ['a' + i, x + ' days'])),
    r.ages.length ? table([['Who'], ['Trips', 'r'], ['Open', 'r'], ['', 'bar'], ...info.ages.map(x => [x, 'r'])], r.ages.map(a => h('tr', {}, td(a.name), td(count(a.all.trips), 'r'), td(num(a.all, usd(a.all.cents), 'Open with: ' + a.name), 'r'),
      td(h('div', { class: 'stack', style: `width:${Math.max(1, a.all.cents / oldest * 100)}%`, ...tip(a.name + ': ' + a.by_age.map((x, i) => `${usd(x.cents)} at ${info.ages[i]}`).join(', ')) }, a.by_age.map((x, i) => x.cents > 0 && h('i', { class: 'a' + i, style: `flex:${x.cents} 1 0` }))), 'bar'),
      a.by_age.map((x, i) => td(num(x, usd(x.cents), `${a.name}, ${info.ages[i]} days`), 'r'))))) : h('p', { class: 'none' }, 'Nothing is open.'),

    c && [h('h2', {}, `Why ${month(c.after)} brought ${up ? 'more' : 'less'} than ${month(c.before)}`), h('p', { class: 'note' }, `Money that came within ${c.days} days of the trip: ${usd(c.was.cents)} from ${trips(c.was.trips)} in ${month(c.before)}, and ${usd(c.is.cents)} from ${trips(c.is.trips)} in ${month(c.after)}. The three causes add up to the difference.`),
      table([['Because of'], ['Effect', 'r'], ['', 'bar']], [cause(c.more_or_fewer_trips_cents < 0 ? 'Fewer trips' : 'More trips', c.more_or_fewer_trips_cents), cause('Other payers and levels of service', c.other_kinds_of_trips_cents), cause(c.more_or_less_for_each_trip_cents < 0 ? 'Less paid for the same kind of trip' : 'More paid for the same kind of trip', c.more_or_less_for_each_trip_cents)])],

    h('h2', {}, 'Payers'), h('p', { class: 'note' }, 'The small numbers beside a share are the range that chance alone allows. With few claims it is wide, and the share says little.'),
    table([['Payer'], ['Paid', 'r'], ['Open with it', 'r'], ['Half answered within', 'r'], ['Nine in ten within', 'r'], ['Denied at first', 'r'], ['Paid the first time', 'r']], r.payers.map(p => h('tr', {}, td(p.name), td(num(p.paid, usd(p.paid.cents), 'Paid by ' + p.name), 'r'), td(num(p.open, usd(p.open.cents), 'Open with ' + p.name), 'r'),
      td(p.claim_to_answer ? days(p.claim_to_answer.median_days) : '-', 'r'), td(p.claim_to_answer ? days(p.claim_to_answer.most_days) : '-', 'r'), td(share(p.denied), 'r'), td(share(p.paid_first_time), 'r')))),

    h('h2', {}, 'Why payers said no'), r.denied_for.length ? [h('p', { class: 'note' }, `After a no, ${r.after_denial[0].trips} were paid later (${usd(r.after_denial[0].cents)}), ${r.after_denial[1].trips} are still open and ${r.after_denial[2].trips} were lost. A trip can have two reasons.`),
      table([['Reason'], ['Code', 'r'], ['Trips', 'r'], ['', 'bar'], ['Owed then', 'r']], r.denied_for.map(x => h('tr', {}, td(x.name), td(x.code, 'r'), td(num(x, count(x.trips), x.name), 'r'), td(h('div', { class: 'stack', style: `width:${x.trips / noes * 100}%`, ...tip(`${x.name}: ${trips(x.trips)}, ${usd(x.cents)}`) }, h('i', { class: 'got', style: 'flex:1' })), 'bar'), td(usd(x.cents), 'r'))))] : h('p', { class: 'none' }, 'Nobody said no.'),

    h('h2', {}, 'Waiting for the billing company'), r.waiting.length ? table([['What'], ['Trips', 'r'], ['Oldest', 'r'], ['Open', 'r']], r.waiting.map(x => h('tr', {}, td(x.name), td(num(x, count(x.trips), x.name), 'r'), td(days(x.oldest_days), 'r'), td(usd(x.cents), 'r')))) : h('p', { class: 'none' }, 'Nothing.'),

    h('h2', {}, 'Papers missing, by crew'), h('p', { class: 'note' }, `Trips where a signature or a certification was missing when the claim should have gone out: ${pct(r.papers_missing)} at this agency. A name stands out only when chance does not explain it.`),
    r.crew.length ? table([['Crew member'], ['Trips', 'r'], ['Missing', 'r'], ['Share', 'r'], ['']], r.crew.filter((x, i) => x.stands_out || i < 8).map(x => h('tr', {}, td(x.name), td(count(x.trips.trips), 'r'), td(num(x.missing, count(x.missing.trips), 'Papers missing: ' + x.name), 'r'), td(share(x.rate), 'r'), td(x.stands_out ? '▲ Stands out' : '')))) : h('p', { class: 'none' }, 'No finished charts.'),

    h('details', {}, h('summary', {}, 'What the words mean'), h('dl', {}, info.words.map(w => [h('dt', {}, w[0]), h('dd', {}, w[1])]))),
  ].flat(9).filter(Boolean));
}

async function load() {
  const me = ++asked;
  try {
    const r = await api('/v1/report?' + query());
    if (me !== asked) return; // a newer question is on its way
    report = r; $('from').value = r.filter.from; $('to').value = r.filter.to; $('as_of').value = r.filter.as_of; $('as_of').max = r.read_on;
    $('state').className = info.trouble ? 'bad' : ''; $('state').textContent = info.trouble || `Made-up data only. The books end on ${r.read_on}.` + (r.filter.as_of < r.read_on ? ` Charts and payers' files that came in after ${r.filter.as_of} with an earlier date are in this report, so one made on that day can differ.` : '');
    draw(r);
  } catch (e) { if (me === asked) trouble(e.message); }
}
function payers() { const a = info.agencies.find(x => x.agency_id === $('agency').value); $('payer').replaceChildren(h('option', { value: '' }, 'All'), ...a.payers.map(p => h('option', { value: p.payer_id }, p.name)), h('option', { value: 'none' }, 'No insurance')); }
$('filter').onsubmit = e => e.preventDefault();
$('filter').onchange = e => { if (e.target.id === 'agency') { payers(); for (const k of ['from', 'to', 'as_of']) $(k).value = ''; } if (e.target.value || e.target.tagName === 'SELECT') load(); };
async function begin() {
  try {
    info = await api('/v1/agencies');
    if (!info.agencies.length) { trouble(info.trouble || 'There is nothing you may see here yet.'); setTimeout(begin, 3000); return; }
    $('agency').replaceChildren(...info.agencies.map(a => h('option', { value: a.agency_id }, a.name))); payers(); await load();
  } catch (e) { trouble(e.message); }
}
begin();
