// Loaded Mile dispatch screen. Everything shown comes from the API; nothing is decided here.
const $ = id => document.getElementById(id);
const S = { agency: '', user: '', date: '', view: 'board', filter: 'open', trip: '', setup: null, board: null, repeats: [], last: '' };
try { Object.assign(S, JSON.parse(localStorage.getItem('dispatch') || '{}')); } catch { /* private window */ }
const keep = () => { try { localStorage.setItem('dispatch', JSON.stringify({ agency: S.agency, user: S.user })); } catch { /* same */ } };

const STATUS = { booked: 'No unit yet', assigned: 'Assigned', enroute: 'Driving to pickup', on_scene: 'With patient', transporting: 'Transporting', arrived: 'At drop-off', completed: 'Done', cancelled: 'Cancelled' };
const NEXT = { assigned: ['enroute', 'Crew is driving'], enroute: ['on_scene', 'Crew has arrived'], on_scene: ['transporting', 'Patient loaded'], transporting: ['arrived', 'Arrived at drop-off'], arrived: ['completed', 'Crew is clear'] };
const EVENT = { booked: 'Booked', assigned: 'Given to', released: 'Taken off unit:', enroute: 'Driving to pickup', on_scene: 'Arrived at pickup', transporting: 'Patient loaded', arrived: 'Arrived at drop-off', completed: 'Crew clear', cancelled: 'Cancelled:', ready: 'Patient called ready', edited: 'Changed:', needs_relief: 'Needs a relief crew:', claim: 'Billed as' };
const LEVEL = { WC: 'Wheelchair van', BLS: 'Basic (BLS)', ALS: 'Advanced (ALS)', CCT: 'Critical care' };
const DAYS = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];

/* small helpers */
function h(tag, props, ...kids) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v === false || v == null) continue;
    if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
    else if (k === 'class') e.className = v;
    else if (k === 'value') e.value = v;
    else e.setAttribute(k, v === true ? '' : v);
  }
  e.append(...kids.flat(9).filter(x => x !== null && x !== undefined && x !== false));
  return e;
}
async function api(path, data, method) {
  const r = await fetch('/api/agencies' + (S.agency && path !== '' ? '/' + encodeURIComponent(S.agency) + path : ''), {
    method: method || (data ? 'POST' : 'GET'),
    headers: { 'X-User-Id': S.user, ...(data ? { 'Content-Type': 'application/json' } : {}) },
    body: data ? JSON.stringify(data) : undefined,
  });
  const out = await r.json();
  if (!r.ok) throw Object.assign(new Error(out.error.message), { code: out.error.code });
  return out;
}
let toastTimer;
function toast(msg) { $('toast').textContent = msg; clearTimeout(toastTimer); toastTimer = setTimeout(() => { $('toast').textContent = ''; }, 5000); }
async function act(msg, fn) { try { await fn(); toast(msg); } catch (e) { toast(e.message); } await refresh(true); }

/* times are always the agency's local time, whatever the browser is set to */
const zone = () => S.board?.agency.timezone || S.setup?.agency.timezone || 'UTC';
const fmt = (o) => new Intl.DateTimeFormat('en-US', { timeZone: zone(), ...o });
const clock = t => t ? fmt({ hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(new Date(t)) : '';
const dayOf = t => { const p = Object.fromEntries(fmt({ year: 'numeric', month: '2-digit', day: '2-digit' }).formatToParts(new Date(t)).map(x => [x.type, x.value])); return `${p.year}-${p.month}-${p.day}`; };
const nice = d => new Intl.DateTimeFormat('en-US', { timeZone: 'UTC', weekday: 'short', month: 'short', day: 'numeric' }).format(new Date(d + 'T12:00:00Z'));
const shiftDay = (d, n) => { const x = new Date(d + 'T12:00:00Z'); x.setUTCDate(x.getUTCDate() + n); return x.toISOString().slice(0, 10); };
function toISO(date, time) { // agency wall time to an exact moment
  const want = Date.parse(`${date}T${time}:00Z`);
  let t = want;
  for (let i = 0; i < 3; i++) t += want - Date.parse(`${dayOf(t)}T${clock(t)}:00Z`);
  return new Date(t).toISOString();
}
const miles = t => (t / 10).toFixed(1) + ' miles';
const money = c => '$' + (Math.floor(c / 100)).toLocaleString('en-US') + '.' + String(c % 100).padStart(2, '0');

/* patients: an agency has thousands after some years, so the list holds only those that fit what is typed */
const known = new Map();
const findPatients = async q => { const list = (await api('/patients?q=' + encodeURIComponent(q))).patients; list.forEach(p => known.set(p.id, p)); return list; };
const called = p => p.kind ? `${p.name} (born ${p.kind})` : p.name;

/* forms: one dialog builds every form from a list of fields */
function form(title, fields, button, submit, note) {
  const d = $('dialog'), err = h('p', { class: 'err', role: 'alert' });
  const inputs = {};
  const make = f => {
    if (f.days) {
      inputs[f.name] = DAYS.map((_, i) => h('input', { type: 'checkbox', value: i }));
      return h('fieldset', { class: 'wide' }, h('legend', {}, f.label), h('div', { class: 'days7' }, DAYS.map((n, i) => h('label', {}, inputs[f.name][i], n))));
    }
    let e;
    if (f.options) {
      e = h('select', { name: f.name, required: f.required, onchange: f.change }, f.blank !== undefined && h('option', { value: '' }, f.blank), f.options.map(o => h('option', { value: o[0] }, o[1])));
      if (f.value !== undefined) e.value = f.value;
    } else if (f.type === 'area') e = h('textarea', { name: f.name, rows: 2, required: f.required, placeholder: f.placeholder });
    else e = h('input', { name: f.name, type: f.type || 'text', required: f.required, value: f.value, placeholder: f.placeholder, min: f.min, step: f.step, onchange: f.change, autocomplete: 'off' });
    if (f.type === 'checkbox' && f.value) e.checked = true;
    if (f.type === 'area' && f.value) e.value = f.value;
    inputs[f.name] = e;
    if (f.find) {
      let asked = 0, wait;
      const fill = async q => {
        const n = ++asked, list = await findPatients(q).catch(er => { err.textContent = er.message; });
        if (!list || n !== asked) return; // a later letter has asked again
        const was = e.value, kept = was && !f.options.some(o => o[0] === was) && !list.some(p => p.id === was) && known.get(was);
        const had = [...e.options].find(o => o.value === was)?.textContent;
        e.replaceChildren(...(f.blank !== undefined ? [['', f.blank]] : []).concat(f.options, was && !f.options.some(o => o[0] === was) && !list.some(p => p.id === was) ? [[was, kept ? called(kept) : had]] : [], list.map(p => [p.id, called(p)])).map(o => h('option', { value: o[0] }, o[1])));
        e.value = was;
        said.textContent = list.length === 30 ? 'The first 30 are in the list. Type more of the name.' : q ? `${list.length} found.` : '';
        if (q && list.length === 1 && !was) { e.value = list[0].id; f.change?.(); }
      };
      const said = h('span', { class: 'hint', role: 'status' });
      const look = h('input', { type: 'search', autocomplete: 'off', placeholder: 'Name or birth date', oninput: () => { clearTimeout(wait); wait = setTimeout(() => fill(look.value.trim()), 200); }, onkeydown: ev => { if (ev.key === 'Enter') { ev.preventDefault(); clearTimeout(wait); fill(look.value.trim()); } } });
      fill('');
      return h('div', { class: 'wide' }, h('label', {}, 'Find a patient', look), said, h('label', {}, f.label, e));
    }
    f.box = h('label', { class: (f.wide ? 'wide ' : '') + (f.type === 'checkbox' ? 'check' : '') }, f.type === 'checkbox' ? [e, f.label] : [f.label, e], f.hint && h('span', { class: 'hint' }, f.hint));
    return f.box;
  };
  const get = () => Object.fromEntries(Object.entries(inputs).map(([k, e]) => [k, Array.isArray(e) ? e.filter(x => x.checked).map(x => +x.value) : e.type === 'checkbox' ? e.checked : e.value.trim()]));
  const go = h('button', { class: 'go' }, button);
  const f = h('form', {
    onsubmit: async ev => {
      ev.preventDefault(); err.textContent = ''; go.disabled = true;
      try { if (await submit(get(), inputs) !== false) d.close(); } catch (e) { err.textContent = e.message; err.scrollIntoView({ block: 'nearest' }); }
      go.disabled = false; refresh(true);
    },
  }, h('h2', { id: 'dialog-title' }, title), note && h('p', { class: 'mute' }, note), h('div', { class: 'grid' }, fields.map(make)), err,
  h('div', { class: 'actions' }, h('button', { type: 'button', onclick: () => d.close() }, 'Close'), go));
  d.replaceChildren(f); d.showModal();
  return { inputs, fields: Object.fromEntries(fields.map(x => [x.name, x])), get, form: f, err };
}

/* call taking */
function takeCall() {
  const u = S.setup, now = S.board.now, places = u.places.filter(p => p.kind !== 'base').map(p => [p.id, p.name]);
  const soon = new Date(Date.parse(now) + 60 * 60000);
  soon.setMinutes(Math.ceil(soon.getMinutes() / 15) * 15, 0, 0);
  const sync = () => {
    const v = F.get(), emergency = v.priority === 'emergency';
    const show = (n, on) => { F.fields[n].box.hidden = !on; };
    for (const n of ['date', 'time', 'appointment']) show(n, !emergency);
    show('back', !emergency); show('back_time', v.back && !emergency);
    show('new_name', v.patient === 'new'); show('birth_date', v.patient === 'new'); show('weight', v.patient === 'new');
    show('address', v.from === 'new'); show('near', v.from === 'new');
    show('why', v.level !== 'WC' && !emergency);
    F.inputs.date.required = F.inputs.time.required = !emergency;
    F.inputs.new_name.required = v.patient === 'new'; F.inputs.address.required = F.inputs.near.required = v.from === 'new';
    F.inputs.back_time.required = v.back && !emergency;
  };
  const patient = () => {
    const p = known.get(F.inputs.patient.value);
    if (p) { F.inputs.payer.value = p.payer_id || ''; F.inputs.member.value = p.member_id || ''; }
    sync();
  };
  const build = v => {
    const pickup = v.priority === 'emergency' ? null : toISO(v.date, v.time);
    const near = u.places.find(p => p.id === v.near);
    return {
      priority: v.priority, level: v.level, caller_name: v.caller, caller_phone: v.phone,
      patient_id: v.patient === 'new' ? '' : v.patient, new_patient: v.patient === 'new' ? { name: v.new_name, birth_date: v.birth_date, weight_lb: +v.weight || 0 } : null,
      origin_id: v.from === 'new' ? '' : v.from, new_origin: v.from === 'new' ? { name: v.address, address: v.address, kind: 'scene', lat: near.lat, lon: near.lon } : null,
      destination_id: v.to, pickup_at: pickup, appointment_at: pickup && v.appointment ? toISO(v.date, v.appointment) : null,
      return: pickup && v.back ? { pickup_at: toISO(v.date, v.back_time), will_call: true } : null,
      reason: v.reason, why_ambulance: v.why, payer_id: v.payer, member_id: v.member,
    };
  };
  const F = form('Take a call', [
    { name: 'priority', label: 'How soon?', options: [['scheduled', 'Booked ahead'], ['urgent', 'Today, as soon as we can'], ['emergency', 'Emergency, now']], change: () => sync() },
    { name: 'level', label: 'Level of care', options: Object.entries(LEVEL), value: 'BLS', change: () => sync() },
    { name: 'patient', label: 'Patient', blank: 'Not known yet', find: true, options: [['new', 'New patient…']], change: () => patient() },
    { name: 'new_name', label: 'New patient’s name' }, { name: 'birth_date', label: 'Birth date', type: 'date' }, { name: 'weight', label: 'Weight in pounds', type: 'number', min: 1 },
    { name: 'from', label: 'Pick up from', required: true, blank: 'Choose', options: [...places, ['new', 'Address not listed…']], change: () => sync() },
    { name: 'to', label: 'Take to', required: true, blank: 'Choose', options: places },
    { name: 'address', label: 'Pickup address', wide: true }, { name: 'near', label: 'Closest place we know', blank: 'Choose', options: places, hint: 'Used for its map position when picking a crew.', wide: true },
    { name: 'date', label: 'Pickup date', type: 'date', value: S.date }, { name: 'time', label: 'Pickup time', type: 'time', value: clock(soon) },
    { name: 'appointment', label: 'Appointment time', type: 'time' }, { name: 'back', label: 'Needs a ride back', type: 'checkbox', change: () => sync() },
    { name: 'back_time', label: 'Expected ready time', type: 'time', hint: 'The crew goes when the patient calls ready.' },
    { name: 'reason', label: 'Reason for transport', type: 'area', placeholder: 'What is wrong, and what is being done at the other end', wide: true },
    { name: 'why', label: 'Why an ambulance?', type: 'area', placeholder: 'Why a car or wheelchair van would not be safe', wide: true },
    { name: 'payer', label: 'Insurance', blank: 'Not known yet', options: u.payers.map(p => [p.id, p.name]) }, { name: 'member', label: 'Member number' },
    { name: 'caller', label: 'Caller’s name' }, { name: 'phone', label: 'Caller’s phone' },
  ], 'Book trip', async v => {
    let out;
    try { out = await api('/trips', build(v)); } catch (e) {
      if (e.code !== 'possible_duplicate' || !confirm(e.message.split('. ')[0] + '.\n\nBook this one as well?')) throw e;
      out = await api('/trips', { ...build(v), allow_duplicate: true });
    }
    S.trip = out.trips[0].trip_id; S.setup = await api('/setup?patients=no');
    const n = out.trips[0].billing_gaps.length;
    toast(n ? `Booked. Billing still needs ${n} ${n === 1 ? 'thing' : 'things'}, listed on the trip.` : 'Booked, with everything billing needs.');
  });
  const answer = h('p', { class: 'wide', role: 'status' });
  F.form.querySelector('.grid').append(answer);
  F.form.querySelector('.actions').prepend(h('button', {
    type: 'button', onclick: async () => {
      const b = build(F.get());
      if (!b.pickup_at || !(b.origin_id || b.new_origin) || !b.destination_id) { answer.textContent = 'Fill in both places and a pickup time first.'; return; }
      try {
        const from = b.origin_id || F.get().near;
        const o = await api('/openings', { level: b.level, origin_id: from, destination_id: b.destination_id, pickup_at: b.pickup_at, weight_lb: 0 });
        answer.replaceChildren(o.requested_ok ? 'A crew is free at that time. ' : o.other_times.length ? 'No crew is free at that time. Open instead: ' : 'No crew is free within three hours of that time.',
          ...(o.requested_ok ? [] : o.other_times.map(t => h('button', { type: 'button', onclick: () => { F.inputs.time.value = clock(t); answer.textContent = 'Pickup set to ' + clock(t) + '. Check the appointment time too.'; } }, clock(t)))));
      } catch (e) { answer.textContent = e.message; }
    },
  }, 'Check the time'));
  sync();
}

/* board */
const who = t => t.patient_name || 'Unknown patient';
const needsPerson = t => t.priority === 'emergency' || t.needs_relief;
const isOpen = t => t.status !== 'completed' && t.status !== 'cancelled';
const moving = t => ['enroute', 'on_scene', 'transporting', 'arrived'].includes(t.status);
function badge(t) {
  if (t.status === 'booked') return h('span', { class: 'tag ' + (needsPerson(t) ? 'red' : 'orange') }, t.needs_relief ? 'Needs relief crew' : needsPerson(t) ? 'Confirm a unit' : 'No unit yet');
  return h('span', { class: 'tag ' + ({ completed: 'green', cancelled: '' }[t.status] ?? 'blue') }, t.will_call && t.status === 'assigned' ? 'Waiting for ready call' : STATUS[t.status]);
}
const KIND = { confirm_emergency: 'Emergency', relief_needed: 'Relief crew needed', not_moving: 'Crew not moving', late: 'Running late', no_crew: 'No crew', crew_problem: 'Crew or vehicle', paperwork: 'Paperwork' };
function alertItem(a) {
  const go = () => {
    if (a.subject_id.startsWith('TRP')) open(a.subject_id);
    else view(a.subject_id.startsWith('RPT') ? 'repeats' : 'crews');
  };
  return h('li', { class: a.severity }, h('button', { onclick: go }, h('b', {}, a.kind === 'late' && a.message.startsWith('The best plan') ? 'Tight plan' : KIND[a.kind]), a.message));
}
function lanes(b) {
  const today = b.date === dayOf(b.now), midnight = Date.parse(toISO(b.date, '00:00')), H = 3600000;
  const from = today ? Math.floor(Date.parse(b.now) / H) * H - 2 * H : midnight + 4 * H, span = (today ? 12 : 20) * H;
  const x = t => (Date.parse(t) - from) / span * 100;
  const at = (e, a, z) => { e.style.left = a + '%'; if (z !== undefined) e.style.width = Math.max(0, z - a) + '%'; return e; };
  const inner = (...kids) => { const e = h('div', { class: 'in' }, ...kids); e.style.minWidth = 168 + span / H * 92 + 'px'; return e; }; // room to read a name on a 45-minute trip
  const ticks = [];
  for (let t = from; t < from + span; t += H * (today ? 1 : 2)) ticks.push(t);
  const now = () => today && at(h('div', { class: 'nowline' }), x(b.now));
  const byID = new Map(b.trips.map(t => [t.trip_id, t]));
  const rows = b.units.filter(u => u.status === 'ready' && Date.parse(u.end_at) > from && Date.parse(u.start_at) < from + span).map(u => {
    const mine = b.trips.filter(t => t.shift_id === u.shift_id && t.status !== 'cancelled');
    for (const id of u.trip_ids) if (!mine.some(t => t.trip_id === id) && byID.has(id)) mine.push(byID.get(id));
    return h('div', { class: 'lane' + (u.on_duty && !u.vehicle_out ? '' : ' off') },
      h('button', { onclick: () => view('crews') }, h('b', {}, u.vehicle_name), h('span', { class: 'small' }, u.vehicle_out ? 'Out of service' : u.held_for ? `At ${u.held_for}` : u.level ? `${u.level}, ${clock(u.start_at)} to ${clock(u.end_at)}` : 'No crew')),
      h('div', { class: 'track' }, at(h('div', { class: 'shiftbar' }), x(u.start_at), x(u.end_at)), ticks.map(t => at(h('div', { class: 'tick' }), x(new Date(t)))),
        mine.map(t => {
          const start = t.enroute_at || t.projected_pickup_at || t.pickup_at, end = t.completed_at || t.projected_done_at || new Date(Date.parse(start) + 45 * 60000);
          if (x(end) < 0 || x(start) > 100) return null;
          const cls = ['block', t.priority, t.status === 'completed' && 'done', moving(t) && 'moving', t.will_call && 'wait', t.late_minutes >= b.agency.late_warn_minutes && !t.will_call && !moving(t) && isOpen(t) && 'late'].filter(Boolean).join(' ');
          return at(h('button', { class: cls, onclick: () => open(t.trip_id), title: `${clock(t.pickup_at)} ${who(t)}: ${t.origin_name} to ${t.destination_name}` }, who(t), h('small', {}, `${clock(t.pickup_at)} ${STATUS[t.status]}`)), x(start), x(end));
        }), now()));
  });
  return h('div', { class: 'lanes', tabindex: 0, role: 'region', 'aria-label': 'Units through the day' }, inner(
    h('div', { class: 'hours' }, h('div'), h('div', { class: 'track' }, ticks.map(t => at(h('time', {}, clock(t)), x(new Date(t)))), now())),
    rows.length ? rows : h('p', { class: 'empty' }, 'No crews are working in these hours.')));
}
const FILTER = { open: ['Still to do', isOpen], unit: ['Needs a unit', t => t.status === 'booked'], done: ['Done', t => t.status === 'completed'], cancelled: ['Cancelled', t => t.status === 'cancelled'], all: ['All', () => true] };
function boardView(b) {
  const main = b.alerts.filter(a => a.severity !== 'task'), tasks = b.alerts.filter(a => a.severity === 'task');
  const list = b.trips.filter(FILTER[S.filter][1]);
  return h('div', { class: 'board' },
    h('section', { class: 'needs' }, h('h2', {}, main.length ? `Needs you (${main.length})` : 'Needs you'),
      main.length ? h('ul', {}, main.map(alertItem)) : h('p', { class: 'empty' }, b.agency.autopilot ? 'Nothing right now. Autopilot is placing trips and watching the clock.' : 'No warnings. Autopilot is off, so trips wait for you to place them.'),
      tasks.length > 0 && h('details', { open: S.tasks, ontoggle: e => { S.tasks = e.target.open; } }, h('summary', {}, `Paperwork to collect (${tasks.length})`), h('ul', {}, tasks.map(alertItem)))),
    h('div', {}, lanes(b),
      h('div', { class: 'bar' }, h('h2', {}, 'Trips, ' + nice(b.date)), h('div', { class: 'seg' }, Object.entries(FILTER).map(([k, [n, f]]) => h('button', { 'aria-pressed': String(S.filter === k), onclick: () => { S.filter = k; draw(); } }, `${n} ${b.trips.filter(f).length}`)))),
      list.length ? h('div', { class: 'scroll', tabindex: '0', role: 'region', 'aria-label': 'Table' }, h('table', {}, h('thead', {}, h('tr', {}, ['Pickup', 'Patient', 'From and to', 'Level', 'Unit', 'Status'].map(x => h('th', {}, x)))),
        h('tbody', {}, list.map(t => h('tr', { class: 'pick' + (S.trip === t.trip_id ? ' sel' : ''), onclick: () => open(t.trip_id) },
          h('td', {}, h('time', {}, clock(t.pickup_at)), t.will_call && h('div', { class: 'small mute' }, 'about')),
          h('td', {}, h('button', { class: 'link' }, who(t)), t.priority !== 'scheduled' && h('div', {}, h('span', { class: 'tag ' + (t.priority === 'emergency' ? 'red' : 'orange') }, t.priority === 'emergency' ? 'Emergency' : 'Today'))),
          h('td', {}, t.origin_name, h('div', { class: 'mute' }, 'to ' + t.destination_name)), h('td', {}, t.level), h('td', {}, t.vehicle_name || ''),
          h('td', {}, badge(t), isOpen(t) && !t.will_call && t.late_minutes >= b.agency.late_warn_minutes && ['assigned', 'enroute'].includes(t.status) && h('div', { class: 'small' }, `about ${t.late_minutes} min late`))))))) :
        h('p', { class: 'empty' }, S.filter === 'open' ? 'No trips left to do on this day.' : 'No trips here.')));
}

/* crews and vehicles */
function crewsView(b) {
  const staff = S.setup.staff.filter(s => s.kind !== 'dispatcher').map(s => [s.id, `${s.name} (${s.kind})`]);
  const outForm = v => form(`Take ${v.name} out of service`, [
    { name: 'note', label: 'What is wrong?', required: true, wide: true }, { name: 'date', label: 'Expected back, date', type: 'date' }, { name: 'time', label: 'Expected back, time', type: 'time' },
    { name: 'odo', label: 'Odometer where it stopped, in miles', type: 'number', step: '0.1', min: 0, hint: 'Only needed if a patient was aboard.', wide: true },
  ], 'Take out of service', async f => {
    if (!!f.date !== !!f.time) throw new Error('Give both a date and a time, or neither.');
    const r = await api(`/vehicles/${v.id}/status`, { status: 'out_of_service', note: f.note, back_at: f.date ? toISO(f.date, f.time) : null, odometer_tenths: f.odo ? Math.round(f.odo * 10) : null });
    S.setup = await api('/setup?patients=no'); toast(`${v.name} is out. ${r.assigned + r.moved} trips moved, ${r.unplaced} still need a unit.`);
  }, 'Its trips are planned again right away.');
  return h('div', {},
    h('div', { class: 'bar' }, h('h2', {}, 'Crews, ' + nice(b.date)), h('button', { onclick: () => weekly(staff) }, 'Add a weekly shift')),
    h('div', { class: 'scroll', tabindex: '0', role: 'region', 'aria-label': 'Table' }, h('table', {}, h('thead', {}, h('tr', {}, ['Hours', 'Vehicle', 'Crew', 'Can do', 'Trips', ''].map(x => h('th', {}, x)))),
      h('tbody', {}, b.units.map(u => h('tr', {}, h('td', {}, h('time', {}, `${clock(u.start_at)} to ${clock(u.end_at)}`)), h('td', {}, u.vehicle_name, u.held_for && h('div', { class: 'small mute' }, 'Stands by at ' + u.held_for)), h('td', {}, u.crew.map(c => h('div', {}, `${c.name} (${c.cert})`))),
        h('td', {}, u.status === 'dropped' ? h('span', { class: 'tag red' }, 'Dropped out') : u.vehicle_out ? h('span', { class: 'tag red' }, 'Vehicle out') : h('span', { class: 'tag ' + (u.level === u.vehicle_level ? 'green' : 'orange') }, u.level || 'Nothing')),
        h('td', { class: 'num' }, u.trip_ids.length),
        h('td', {}, u.status === 'ready' && Date.parse(u.end_at) > Date.parse(b.now) && h('div', { class: 'actions' },
          h('button', { onclick: () => form(`Change the crew on ${u.vehicle_name}`, [{ name: 'off', label: 'Take off', blank: 'Nobody', options: u.crew.map(c => [c.staff_id, c.name]) }, { name: 'on', label: 'Put on', blank: 'Nobody', options: staff }, { name: 'reason', label: 'Reason', required: true, wide: true }], 'Change crew', async f => { await api(`/shifts/${u.shift_id}/crew`, { off_staff_id: f.off, on_staff_id: f.on, reason: f.reason }); toast('Crew changed and plan rebuilt.'); }) }, 'Change crew'),
          h('button', { onclick: () => form(`Move this crew out of ${u.vehicle_name}`, [{ name: 'v', label: 'New vehicle', required: true, blank: 'Choose', options: S.setup.vehicles.filter(v => v.status === 'in_service' && v.id !== u.vehicle_id).map(v => [v.id, `${v.name} (${v.kind})`]), wide: true }], 'Move crew', async f => { await api(`/shifts/${u.shift_id}/vehicle`, { vehicle_id: f.v }); toast('Crew moved and plan rebuilt.'); }) }, 'Swap vehicle'),
          h('button', { class: 'stop', onclick: () => form(`Drop the ${u.vehicle_name} shift`, [{ name: 'reason', label: 'Why?', required: true, wide: true }], 'Drop shift', async f => { const r = await api(`/shifts/${u.shift_id}/drop`, { reason: f.reason }); toast(`Shift dropped. ${r.assigned + r.moved} trips moved, ${r.unplaced} still need a unit.`); }, 'The whole crew comes off and its trips are planned again.') }, 'Drop shift')))))))),
    h('div', { class: 'bar' }, h('h2', {}, 'Vehicles')),
    h('div', { class: 'scroll', tabindex: '0', role: 'region', 'aria-label': 'Table' }, h('table', {}, h('thead', {}, h('tr', {}, ['Vehicle', 'Level', 'Status', ''].map(x => h('th', {}, x)))), h('tbody', {}, S.setup.vehicles.map(v => h('tr', {}, h('td', {}, v.name), h('td', {}, v.kind),
      h('td', {}, h('span', { class: 'tag ' + (v.status === 'in_service' ? 'green' : 'red') }, v.status === 'in_service' ? 'In service' : 'Out of service'), v.note && h('div', { class: 'small' }, v.note)),
      h('td', {}, v.status === 'in_service' ? h('button', { onclick: () => outForm(v) }, 'Take out of service') : h('button', { onclick: () => act(`${v.name} is back in service.`, async () => { await api(`/vehicles/${v.id}/status`, { status: 'in_service' }); S.setup = await api('/setup?patients=no'); }) }, 'Put back in service'))))))));
}
const weekly = staff => form('Add a weekly shift', [
  { name: 'v', label: 'Vehicle', required: true, blank: 'Choose', options: S.setup.vehicles.map(v => [v.id, `${v.name} (${v.kind})`]), wide: true },
  { name: 'a', label: 'First crew member', required: true, blank: 'Choose', options: staff }, { name: 'b', label: 'Second crew member', blank: 'None', options: staff },
  { name: 'days', label: 'Days', days: true }, { name: 'start', label: 'Starts at', type: 'time', required: true, value: '07:00' }, { name: 'hours', label: 'Hours long', type: 'number', min: 1, value: 12, required: true },
  { name: 'first', label: 'First day', type: 'date', required: true, value: S.date },
], 'Add shift', async f => {
  if (!f.days.length) throw new Error('Choose at least one day.');
  await api('/shift-patterns', { vehicle_id: f.v, crew: [f.a, f.b].filter(Boolean), weekdays: f.days, start_local: f.start, hours: +f.hours, start_date: f.first, end_date: null }); toast('Weekly shift added.');
});

/* repeat rides */
function repeatsView() {
  const u = S.setup, places = u.places.filter(p => p.kind !== 'base').map(p => [p.id, p.name]);
  const add = () => form('Add a repeat ride', [
    { name: 'p', label: 'Patient', required: true, blank: 'Choose', find: true, options: [] },
    { name: 'from', label: 'Pick up from', required: true, blank: 'Choose', options: places }, { name: 'to', label: 'Take to', required: true, blank: 'Choose', options: places },
    { name: 'days', label: 'Days', days: true }, { name: 'level', label: 'Level of care', options: Object.entries(LEVEL), value: 'BLS' }, { name: 'start', label: 'First day', type: 'date', required: true, value: S.date },
    { name: 'pick', label: 'Pickup time', type: 'time', required: true }, { name: 'appt', label: 'Appointment time', type: 'time', required: true }, { name: 'back', label: 'Expected ride back', type: 'time', hint: 'Leave empty for one way.' },
    { name: 'reason', label: 'Reason for transport', type: 'area', required: true, wide: true }, { name: 'why', label: 'Why an ambulance?', type: 'area', wide: true },
  ], 'Add repeat ride', async f => {
    if (!f.days.length) throw new Error('Choose at least one day.');
    await api('/repeats', { patient_id: f.p, origin_id: f.from, destination_id: f.to, level: f.level, weekdays: f.days, pickup_local: f.pick, appointment_local: f.appt, return_local: f.back || null, reason: f.reason, why_ambulance: f.why, start_date: f.start, end_date: null });
    S.repeats = (await api('/repeats')).repeats; toast('Repeat ride added. Its trips are booked for the next two weeks.');
  });
  const dated = (r, end) => form(end ? `End ${r.patient_name}’s repeat ride` : `Skip a day for ${r.patient_name}`, [{ name: 'date', label: end ? 'Last day to ride' : 'Day to skip', type: 'date', required: true }, { name: 'reason', label: 'Why?', required: true }], end ? 'End ride' : 'Skip day', async f => {
    await api(`/repeats/${r.repeat_id}/${end ? 'end' : 'skip'}`, f); S.repeats = (await api('/repeats')).repeats; toast(end ? 'Ride ended. Later trips are cancelled.' : 'That day is skipped.');
  });
  return h('div', {}, h('div', { class: 'bar' }, h('h2', {}, 'Repeat rides'), h('button', { class: 'go', onclick: add }, 'Add a repeat ride')),
    S.repeats.length ? h('div', { class: 'scroll', tabindex: '0', role: 'region', 'aria-label': 'Table' }, h('table', {}, h('thead', {}, h('tr', {}, ['Patient', 'Days', 'Pickup', 'Ride back', 'From and to', 'Level', 'Ends', ''].map(x => h('th', {}, x)))), h('tbody', {}, S.repeats.map(r => h('tr', {},
      h('td', {}, r.patient_name, (() => { const a = S.board.alerts.find(a => a.subject_id === r.repeat_id); return a && h('div', { class: 'small mute' }, a.message.split(': ').slice(1).join(': ')); })()),
      h('td', {}, r.weekdays.map(d => DAYS[d]).join(', ')), h('td', {}, h('time', {}, r.pickup_local)), h('td', {}, r.return_local ? h('time', {}, 'about ' + r.return_local) : 'One way'), h('td', {}, r.origin_name, h('div', { class: 'mute' }, 'to ' + r.destination_name)), h('td', {}, r.level),
      h('td', {}, r.end_date ? nice(r.end_date) : 'No end date'), h('td', {}, r.active && h('div', { class: 'actions' }, h('button', { onclick: () => dated(r) }, 'Skip a day'), h('button', { class: 'stop', onclick: () => dated(r, true) }, 'End'))))))))
      : h('p', { class: 'empty' }, 'No repeat rides yet. Add one and its trips are booked two weeks ahead.'));
}

/* one trip */
let drawn = '';
async function open(id) { S.trip = id; drawn = ''; draw(); await drawer(); $('drawer').querySelector('button')?.focus(); }
async function drawer() {
  const el = $('drawer');
  if (!S.trip) { el.hidden = true; return; }
  let d, sug = [];
  try {
    d = await api('/trips/' + S.trip);
    if (['booked', 'assigned'].includes(d.trip.status)) sug = (await api(`/trips/${S.trip}/suggestions`)).suggestions;
  } catch (e) { if (el.hidden) toast(e.message); return; }
  if (S.trip !== d.trip.trip_id) return;
  const sig = JSON.stringify([d, sug]);
  if (sig === drawn) return;
  drawn = sig;
  const t = d.trip, p = `/trips/${t.trip_id}`, next = t.shift_id && NEXT[t.status], reads = next && ['transporting', 'arrived'].includes(next[0]);
  const step = () => reads ? form(next[1], [{ name: 'odo', label: 'Odometer, in miles', type: 'number', step: '0.1', min: 0, wide: true, hint: 'Billing uses the odometer, never the estimate.' }], next[1], async f => { await api(p + '/status', { status: next[0], odometer_tenths: f.odo === '' ? null : Math.round(f.odo * 10) }); })
    : act(next[1] + '.', () => api(p + '/status', { status: next[0] }));
  const unit = (s, i) => h('div', { class: 'unit' + (i === 0 && s.ok ? ' first' : '') }, h('div', {}, h('b', {}, s.vehicle_name), h('span', { class: 'mute' }, ` ${s.level || 'no crew'}`), h('div', { class: 'small' }, s.reasons.join(', '))),
    s.shift_id === t.shift_id ? h('span', { class: 'tag blue' }, 'On this trip') : s.arrive_at && h('button', { class: i === 0 && s.ok && t.status === 'booked' ? 'go' : '', onclick: () => act(`${s.vehicle_name} has the trip.`, () => api(p + '/assign', { shift_id: s.shift_id })) }, needsPerson(t) ? 'Confirm' : 'Assign'));
  const good = sug.filter(s => s.ok), rest = sug.filter(s => !s.ok);
  const pcs = () => form('Record a signed PCS', [{ name: 'n', label: 'Who signed it?', required: true }, { name: 'r', label: 'Their role', options: [['MD', 'Physician (MD)'], ['DO', 'Physician (DO)'], ['NP', 'Nurse practitioner'], ['PA', 'Physician assistant'], ['CNS', 'Clinical nurse specialist'], ['RN', 'Registered nurse'], ['LPN', 'Practical nurse'], ['SW', 'Social worker'], ['CM', 'Case manager'], ['DP', 'Discharge planner']] },
    { name: 's', label: 'Date signed', type: 'date', required: true }, { name: 'e', label: 'Good until', type: 'date', required: true }, { name: 'rep', label: 'Covers repeat rides', type: 'checkbox', value: !!t.repeat_id, wide: true }], 'Record PCS',
  async f => { await api('/pcs', { patient_id: t.patient_id, signer_name: f.n, signer_role: f.r, signed_date: f.s, expires_date: f.e, repeat_use: f.rep }); toast('PCS recorded.'); }, 'Only record a PCS you have in hand, signed. Repeat rides need a physician’s signature and it lasts at most 60 days.');
  const auth = () => form('Record an authorization', [{ name: 'n', label: 'Authorization number', required: true }, { name: 'c', label: 'Trips allowed', type: 'number', min: 1, required: true, hint: 'Count each way as one.' }, { name: 's', label: 'Starts', type: 'date', required: true }, { name: 'e', label: 'Ends', type: 'date', required: true }], 'Record authorization',
    async f => { await api('/authorizations', { patient_id: t.patient_id, payer_id: t.payer_id, auth_number: f.n, start_date: f.s, end_date: f.e, trips_allowed: +f.c }); toast('Authorization recorded.'); });
  const paper = () => form('Fill in what billing needs', [
    { name: 'patient_id', label: 'Patient', blank: 'Not known yet', find: true, options: t.patient_id ? [[t.patient_id, t.patient_name]] : [], value: t.patient_id || '' },
    { name: 'payer_id', label: 'Insurance', blank: 'Not known yet', options: S.setup.payers.map(x => [x.id, x.name]), value: t.payer_id || '' }, { name: 'member_id', label: 'Member number', value: t.member_id },
    { name: 'reason', label: 'Reason for transport', type: 'area', value: t.reason, wide: true }, { name: 'why_ambulance', label: 'Why an ambulance?', type: 'area', value: t.why_ambulance, wide: true }], 'Save',
  async f => { await api(p, Object.fromEntries(Object.entries(f).filter(([, v]) => v !== '')), 'PATCH'); toast('Saved.'); });
  const change = () => form('Change this trip', [
    { name: 'priority', label: 'How soon?', options: [['scheduled', 'Booked ahead'], ['urgent', 'Today'], ['emergency', 'Emergency, now']], value: t.priority }, { name: 'level', label: 'Level of care', options: Object.entries(LEVEL), value: t.level },
    { name: 'date', label: 'Pickup date', type: 'date', value: dayOf(t.pickup_at) }, { name: 'time', label: 'Pickup time', type: 'time', value: clock(t.pickup_at) },
    { name: 'to', label: 'Take to', options: S.setup.places.filter(x => x.kind !== 'base').map(x => [x.id, x.name]), value: t.destination_id, wide: true }], 'Save',
  async f => {
    const e = {}, at = toISO(f.date, f.time);
    if (f.priority !== t.priority) e.priority = f.priority;
    if (f.level !== t.level) e.level = f.level;
    if (f.to && f.to !== t.destination_id) e.destination_id = f.to;
    if (clock(at) !== clock(t.pickup_at) || f.date !== dayOf(t.pickup_at)) e.pickup_at = at;
    if (Object.keys(e).length) await api(p, e, 'PATCH');
    toast('Saved.');
  }, 'Changing the destination cancels a ride back that has not started.');
  const cancel = () => form('Cancel this trip', [{ name: 'reason', label: 'Why?', required: true, wide: true }, { name: 'handed_to', label: 'Another service took the patient', placeholder: 'Name of the service, if so', wide: true }], 'Cancel trip', async f => { await api(p + '/cancel', f); toast('Trip cancelled.'); });
  const has = c => t.billing_gaps.some(g => g.code === c);
  el.replaceChildren(
    h('div', { class: 'top' }, h('div', {}, h('h2', {}, who(t)), badge(t)), h('button', { onclick: () => { S.trip = ''; el.hidden = true; draw(); } }, 'Close')),
    h('section', {}, h('dl', {},
      h('dt', {}, 'Pickup'), h('dd', {}, `${nice(t.service_date)}, ${t.will_call ? 'about ' : ''}${clock(t.pickup_at)}`, t.status === 'assigned' && t.projected_pickup_at && !t.will_call && h('div', { class: 'small mute' }, `expected ${clock(t.projected_pickup_at)}`)),
      t.appointment_at && [h('dt', {}, 'Appointment'), h('dd', {}, clock(t.appointment_at))],
      h('dt', {}, 'From'), h('dd', {}, t.origin_name), h('dt', {}, 'To'), h('dd', {}, t.destination_name), h('dt', {}, 'Level'), h('dd', {}, LEVEL[t.level] + (t.priority === 'emergency' ? ', emergency' : '')),
      t.vehicle_name && [h('dt', {}, 'Unit'), h('dd', {}, t.vehicle_name, h('div', { class: 'small mute' }, t.assigned_by === 'autopilot' ? 'placed by autopilot' : 'confirmed by ' + (S.setup.staff.find(s => s.id === t.assigned_by)?.name || t.assigned_by)))],
      h('dt', {}, 'Miles'), h('dd', {}, t.miles_loaded_tenths != null ? miles(t.miles_loaded_tenths) + ' by odometer' : 'about ' + miles(t.miles_estimated_tenths)),
      h('dt', {}, 'Estimate'), h('dd', {}, money(t.quote_cents)), t.caller_name && [h('dt', {}, 'Caller'), h('dd', {}, `${t.caller_name} ${t.caller_phone}`)], h('dt', {}, 'Trip ID'), h('dd', { class: 'num' }, t.trip_id), t.cancel_reason && [h('dt', {}, 'Cancelled'), h('dd', {}, t.cancel_reason)]),
    isOpen(t) && h('div', { class: 'actions' }, t.will_call ? h('button', { class: 'go', onclick: () => act('Marked ready.', () => api(p + '/ready', {})) }, 'Patient is ready') : next && h('button', { class: 'go', onclick: step }, next[1]),
      ['assigned', 'enroute'].includes(t.status) && h('button', { onclick: () => act('Taken off its unit.', () => api(p + '/unassign', {})) }, 'Take off unit'), h('button', { onclick: change }, 'Change'),
      !['transporting', 'arrived'].includes(t.status) && h('button', { class: 'stop', onclick: cancel }, 'Cancel trip'))),
    sug.length > 0 && h('section', {}, h('h3', {}, needsPerson(t) && t.status === 'booked' ? 'Confirm a unit' : 'Best units for this trip'), good.length === 0 && h('p', { class: 'mute' }, 'No unit is a good fit right now.'), good.slice(0, 4).map(unit),
      (rest.length > 0 || good.length > 4) && h('details', {}, h('summary', {}, 'Other units'), [...good.slice(4), ...rest].map(s => unit(s, 9)))),
    t.status !== 'cancelled' && h('section', {}, h('h3', {}, 'For billing'), t.claim_id && h('p', {}, `Billed as ${t.claim_id}.`),
      t.billing_gaps.length ? h('ul', {}, t.billing_gaps.map(g => h('li', {}, h('span', { class: 'tag orange' }, 'Missing'), ' ', g.message))) : h('p', {}, h('span', { class: 'tag green' }, 'Complete')),
      !t.claim_id && h('div', { class: 'actions' }, has('pcs_missing') && t.patient_id && h('button', { onclick: pcs }, 'Record PCS'), has('auth_missing') && t.patient_id && h('button', { onclick: auth }, 'Record authorization'), h('button', { onclick: paper }, 'Edit details'))),
    h('section', {}, h('h3', {}, 'History'), h('ol', { class: 'history' }, d.events.map(e => h('li', {}, h('time', {}, clock(e.at)), h('span', {}, `${EVENT[e.kind] || e.kind} ${e.kind === 'assigned' ? e.detail.replace(/^.*\((.*)\)$/, '$1') : e.kind === 'booked' ? '' : e.detail}`, h('span', { class: 'mute' }, ` by ${e.actor}`)))))));
  el.hidden = false;
}

/* drawing and refreshing */
function draw() {
  if (!S.board) return;
  const m = $('main'), y = m.scrollTop, side = m.querySelector('.lanes')?.scrollLeft;
  m.replaceChildren(S.view === 'board' ? boardView(S.board) : S.view === 'crews' ? crewsView(S.board) : repeatsView());
  m.scrollTop = y;
  if (side) m.querySelector('.lanes')?.scrollTo(side, 0);
}
function view(v) {
  S.view = v;
  document.querySelectorAll('[data-view]').forEach(b => b.dataset.view === v ? b.setAttribute('aria-current', 'page') : b.removeAttribute('aria-current'));
  $('main').scrollTop = 0; draw();
}
let running = false, again = false;
async function refresh(force) {
  if (running) { again = again || force; return; }
  running = true;
  try {
    const b = await api('/board?date=' + S.date);
    S.board = b; S.date = b.date; $('date').value = b.date; $('auto').checked = b.agency.autopilot; $('clock').textContent = clock(b.now); $('clock').dateTime = b.now;
    const sig = JSON.stringify({ ...b, now: b.now.slice(0, 15) });
    if (force || sig !== S.last) { S.last = sig; if (!$('main').contains(document.activeElement) || force) draw(); else S.last = ''; }
    await drawer();
    $('offline').hidden = true;
  } catch (e) {
    $('offline').textContent = 'Not getting updates. What you see may be out of date. ' + (e instanceof TypeError ? 'Trying again.' : e.message); $('offline').hidden = false;
  }
  running = false;
  if (again) { again = false; refresh(true); }
}
async function pickAgency(id) {
  S.agency = id; S.trip = ''; S.date = ''; $('drawer').hidden = true;
  S.setup = await api('/setup?patients=no');
  const d = S.setup.staff.filter(s => s.kind === 'dispatcher');
  if (!d.some(x => x.id === S.user)) S.user = d[0]?.id || '';
  $('user').replaceChildren(...d.map(x => h('option', { value: x.id }, x.name))); $('user').value = S.user;
  S.repeats = (await api('/repeats')).repeats;
  keep(); await refresh(true);
}
$('agency').onchange = e => pickAgency(e.target.value);
$('user').onchange = e => { S.user = e.target.value; keep(); };
$('call').onclick = takeCall;
$('auto').onchange = e => { const on = e.target.checked; act(on ? 'Autopilot is on.' : 'Autopilot is off. You place every trip.', () => api('/autopilot', { on })); };
const goDay = d => { S.date = d; refresh(true); };
$('date').onchange = e => e.target.value && goDay(e.target.value);
$('prev').onclick = () => goDay(shiftDay(S.date, -1));
$('next').onclick = () => goDay(shiftDay(S.date, 1));
$('today').onclick = () => goDay('');
document.querySelectorAll('[data-view]').forEach(b => { b.onclick = () => view(b.dataset.view); });

try {
  const agency = S.agency; S.agency = '';
  const { agencies, you } = await api('');
  if (you) { $('user').hidden = true; $('user').after(you.name); } // the sign-in says who it is, so there is nothing to pick
  if (!agencies.length) { $('main').append(h('p', { class: 'empty' }, 'There are no agencies yet. Run "dispatch seed" to add the sample ones.')); } else {
    $('agency').replaceChildren(...agencies.map(a => h('option', { value: a.agency_id }, a.name)));
    const id = agencies.some(a => a.agency_id === agency) ? agency : agencies[0].agency_id;
    $('agency').value = id; await pickAgency(id);
    setInterval(() => { if (!document.hidden) refresh(false); }, 5000);
  }
} catch (e) { $('offline').textContent = 'Dispatch could not load: ' + e.message; $('offline').hidden = false; }
