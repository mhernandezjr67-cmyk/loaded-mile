// Drives the real app in a real browser against the real server.
//   node test/e2e.js [chart|offline|two|battery|server|removed]
// BROWSER=webkit runs it in the engine iPads use.
// Needs Playwright. Run ./build.sh first. Set CHROME to use another browser.
const playwright = require('playwright'), chromium = playwright[process.env.BROWSER || 'chromium'], { spawn } = require('child_process');
const fs = require('fs'), os = require('os'), path = require('path'), http = require('http');
const root = path.join(__dirname, '..'), out = path.join(__dirname, 'out');
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'charting-test-'));
fs.mkdirSync(out, { recursive: true });
const launch = { executablePath: process.env.CHROME || undefined };
const view = { viewport: { width: 1180, height: 820 }, hasTouch: true, timezoneId: 'America/Chicago' };
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
let failed = 0, passed = 0;
const ok = (name, good, extra = '') => { good ? passed++ : failed++; console.log(good ? 'ok  ' : 'FAIL', name, good ? '' : extra); };
const until = async (what, fn, ms = 15000) => { const end = Date.now() + ms; for (;;) { let v; try { v = await fn(); } catch { /* not yet */ } if (v) return v; if (Date.now() > end) throw new Error('waited too long for ' + what); await sleep(60); } };

// A free port each time, and every server is stopped with the test, so a leftover server can never be tested by mistake.
const freePort = () => new Promise((r) => { const x = http.createServer().listen(0, '127.0.0.1', () => { const n = x.address().port; x.close(() => r(n)); }); });
const running = new Set(); process.on('exit', () => running.forEach((p) => p.kill('SIGKILL'))); for (const x of ['SIGINT', 'SIGTERM']) process.on(x, () => process.exit(1));
class Server {
  constructor(name) { this.data = path.join(tmp, name); }
  async start(...more) {
    if (!this.port) { this.port = await freePort(); this.url = `http://127.0.0.1:${this.port}`; }
    this.p = spawn(path.join(root, 'charting'), ['-addr', `127.0.0.1:${this.port}`, '-data', this.data, ...more], { stdio: ['ignore', 'ignore', 'pipe'], env: { ...process.env, ...this.env } });
    running.add(this.p); this.log = ''; this.p.stderr.on('data', (d) => (this.log += d));
    await until('the server', async () => { if (this.p.exitCode !== null) throw new Error('the server stopped: ' + this.log); return (await fetch(this.url + '/api/v1/hello')).ok; }, 40000);
    return this;
  }
  stop(signal = 'SIGTERM') { return new Promise((r) => { if (this.p.exitCode !== null || this.p.signalCode) return r(); this.p.once('exit', r); this.p.kill(signal); }); }
  async token(user = 'BAY-101') { const r = await fetch(this.url + '/api/v1/sign-in', { method: 'POST', body: JSON.stringify({ user_id: user, pin: user === 'BILL-1' ? '135791' : '246810', device_id: 'test' }) }); return (await r.json()).token; }
  async get(p, user) { const r = await fetch(this.url + p, { headers: { Authorization: 'Bearer ' + await this.token(user) } }); const t = await r.text(); try { return JSON.parse(t); } catch { return t; } }
  chart(id, agency = 'BAY') { return this.get(`/api/v1/agencies/${agency}/trips/${id}`); }
}

const problems = [];
const watch = (page) => { page.setDefaultTimeout(9000); page.on('pageerror', (e) => problems.push(e.message)); page.on('console', (m) => { if (m.type() === 'error' && !/Failed to load resource|net::ERR|WebSocket/.test(m.text())) problems.push(m.text()); }); return page; };
const signIn = async (p, user = 'BAY-101') => { await p.waitForSelector('#signin'); if (await p.isVisible('[name=user]')) await p.fill('[name=user]', user); await p.fill('[name=pin]', '246810'); await p.click('#signin .main'); await p.waitForSelector('header .right'); };
const readyOffline = (p) => p.waitForFunction(() => charting.state.offlineReady && navigator.serviceWorker.controller, null, { timeout: 30000 });
const tab = (p, name) => p.click(`nav button:has-text("${name}")`);
const type = async (p, end, text) => { await p.fill(`[data-path$="${end}"]`, text); await p.locator(`[data-path$="${end}"]`).blur(); };
const choose = async (p, end, text) => {
  const el = p.locator(`[data-path$="${end}"]`).first(), kind = await el.evaluate((e) => e.nodeName);
  if (kind === 'SELECT') return el.selectOption({ label: text });
  if (await el.getAttribute('data-do') === 'seg') return p.click(`[data-path$="${end}"]:text-is("${text}")`);
  await el.click(); await p.fill('dialog input[type=search]', text); await p.click(`dialog [data-code]:has-text("${text}")`);
  if (await p.isVisible('dialog [data-ok]')) await p.click('dialog [data-ok]');
};
const settled = async (p) => { await p.waitForFunction(() => new Promise((r) => setTimeout(r, 120)).then(() => true)); };
const sent = (p) => p.waitForFunction(() => document.querySelector('.sync')?.textContent === 'Saved and sent', null, { timeout: 40000 });
const value = (p, end) => p.evaluate((e) => { const k = Object.keys(charting.state.chart.values).find((x) => x.endsWith(e)); return k ? charting.state.chart.values[k] : null; }, end);
const newChart = async (p, run, crew = ['Tilda Lindqvist']) => { await p.click('[data-do=new]'); await p.click('dialog :text("Medic 4")'); for (const c of crew) await p.click(`dialog :text("${c}")`); await p.fill('dialog [name=run]', run); await p.click('dialog .main'); await p.waitForSelector('nav'); return p.evaluate(() => charting.state.trip.trip_id); };
const draw = async (p) => { const b = await p.locator('.signpad').boundingBox(); await p.mouse.move(b.x + 60, b.y + 100); await p.mouse.down(); for (let i = 0; i < 14; i++) await p.mouse.move(b.x + 60 + i * 26, b.y + (i % 2 ? 50 : 130)); await p.mouse.up(); await p.click('dialog [data-ok]'); };
const giveReason = async (p, why) => { await p.fill('dialog [name=why]', why); await p.click('dialog .main'); await settled(p); };
// Under WebKit, Playwright's own screenshots trip the page's security rules, and its offline switch breaks reloads. There the server is simply gone.
const webkit = process.env.BROWSER === 'webkit', cut = (c) => (webkit ? null : c.setOffline(true)), mend = (c) => (webkit ? null : c.setOffline(false));
const shot = (p, name) => webkit ? Promise.resolve() : p.screenshot({ path: path.join(out, name + '.png') });

// The facts every chart needs before it can be finished.
async function needed(p, contact = 'Cancelled on Scene') {
  await tab(p, 'Trip'); await choose(p, 'trip/service_type', 'Emergency Response (Primary Response Area)'); await choose(p, 'trip/dispatch_reason', 'Falls'); await choose(p, 'trip/response_mode', 'Non-Emergent');
  await tab(p, 'Times'); await p.click('[data-id="times/dispatched"]'); await p.click('[data-id="times/available"]');
  await tab(p, 'Transport'); await choose(p, 'transport/contact', contact);
  await tab(p, 'Signatures'); await p.click('[data-do=addSign]:has-text("Crew member")'); await p.click('[data-do=sign]'); await draw(p); await settled(p);
}
async function finish(p, words = 'Not known') {
  await tab(p, 'Check and finish'); await settled(p);
  for (const el of await p.locator('[data-answer]').all()) await el.fill(words);
  await p.click('[data-do=finish]'); await p.click('dialog [data-ok]'); await p.waitForSelector('.bar.lock');
}

const parts = {
  async chart(b) {
    console.log('\nOne whole chart');
    const check = fs.existsSync(path.join(root, 'tools/nemsis-files/XSDs')) ? ['-nemsis-check', `python3 -I ${path.join(root, 'tools/check_nemsis.py')} --json`] : [];
    const s = await new Server('chart').start(...check), c = await b.newContext(view), p = watch(await c.newPage());
    await p.goto(s.url); await signIn(p); await shot(p, 'charts');
    const id = await newChart(p, '26-200001');
    const iso = (min) => { const d = new Date(Date.now() - (90 - min) * 60000), z = (n) => String(n).padStart(2, '0'); const l = new Date(d.toLocaleString('en-US', { timeZone: 'America/Chicago' })); return `${l.getFullYear()}-${z(l.getMonth() + 1)}-${z(l.getDate())}T${z(l.getHours())}:${z(l.getMinutes())}`; };
    await type(p, 'trip/service_date', iso(1).slice(0, 10));
    await choose(p, 'trip/service_type', 'Emergency Response (Primary Response Area)'); await choose(p, 'trip/dispatch_reason', 'Breathing Problem'); await choose(p, 'trip/response_mode', 'Emergent (Immediate Response)');
    await tab(p, 'Times');
    for (const [k, m] of Object.entries({ call_received: 0, dispatched: 1, en_route: 2, at_scene: 9, at_patient: 11, left_scene: 25, at_destination: 40, transfer_of_care: 48, available: 60 })) await type(p, 'times/' + k, iso(m));
    await shot(p, 'times');
    await tab(p, 'Patient');
    for (const [k, v] of Object.entries({ last_name: 'Galindo', first_name: 'Beatrice', birth_date: '1951-04-09', address: '12 Heron Bay Ln', home_zip: '77089', phone: '(281) 555-0142' })) await type(p, 'patient/' + k, v);
    await choose(p, 'patient/sex', 'Female'); await settled(p);
    ok('a known ZIP code fills in the city and county', await value(p, 'home_city') === 'Houston' && await value(p, 'home_county') === '48201');
    ok('phone numbers are tidied', await value(p, 'patient/phone') === '281-555-0142');
    await tab(p, 'Coverage'); await choose(p, 'payment_method', 'Medicare'); await type(p, 'payer_name', 'Medicare'); await type(p, 'member_id', '0X11-YZ2-AB34');
    await tab(p, 'Situation'); await type(p, 'complaint', 'Cannot catch my breath'); await type(p, 'situation/onset', iso(-30)); await choose(p, 'situation/symptom', 'Abnormal breathing'); await choose(p, 'situation/acuity', 'Emergent (Yellow)'); await choose(p, 'situation/impression', 'Heart failure'); await choose(p, 'possible_injury', 'No'); await choose(p, 'cardiac_arrest', 'No'); await choose(p, 'patients_at_scene', 'Single');
    await tab(p, 'Vital signs'); await p.click('[data-do=add]'); await type(p, '/time', iso(13));
    for (const [k, v] of Object.entries({ sbp: '168', dbp: '94', hr: '104', rr: '26', spo2: '89' })) await type(p, '/' + k, v);
    await choose(p, '/avpu', 'Alert'); await type(p, '/spo2', '189'); await settled(p);
    ok('an impossible reading is pointed out and not saved', /0 to 100/.test(await p.textContent('.err')) && await value(p, '/spo2') === 89);
    await type(p, '/spo2', '89'); await settled(p); await shot(p, 'vitals');
    await tab(p, 'Assessments'); await p.click('[data-do=add]'); await type(p, '/time', iso(12)); await choose(p, '/could_walk', 'No'); await choose(p, '/could_sit', 'Yes, without help'); await choose(p, '/lungs', 'Rales'); await type(p, '/notes', 'Swelling in both ankles.');
    await tab(p, 'Treatments'); await p.click('[data-do=add]'); await type(p, '/time', iso(14)); await choose(p, '/procedure', 'CPAP'); await type(p, '/attempts', '1'); await choose(p, '/successful', 'Yes'); await choose(p, '/response', 'Improved');
    await tab(p, 'Medications'); await p.click('[data-do=add]'); await type(p, '/time', iso(15)); await choose(p, '/medication', 'Nitroglycerin'); await type(p, '/dose', '0.4'); await choose(p, '/dose_unit', 'Milligrams (mg)'); await choose(p, '/route', 'Sublingual'); await choose(p, '/response', 'Improved');
    await tab(p, 'Transport');
    for (const [k, v] of [['contact', 'Patient Contact Made'], ['evaluation', 'Patient Evaluated and Care Provided'], ['crew_outcome', 'Initiated and Continued Primary Care'], ['outcome', 'Transport by This EMS Unit (This Crew Only)'], ['pickup_type', 'Other private residence'], ['destination_type', 'Hospital-Emergency Department'], ['destination_reason', 'Closest Facility'], ['moved_to_ambulance', 'Stretcher'], ['position', 'Fowlers'], ['mode', 'Emergent (Immediate Response)'], ['final_acuity', 'Emergent (Yellow)']]) await choose(p, 'transport/' + k, v);
    for (const [k, v] of Object.entries({ pickup_address: '12 Heron Bay Ln', pickup_zip: '77089', destination_name: 'Lakeshore General Hospital', destination_address: '900 Cutwater Dr', destination_zip: '77058', patients_in_unit: '1' })) await type(p, 'transport/' + k, v);
    await tab(p, 'Mileage'); await type(p, 'odo_scene', '51220.4'); await type(p, 'odo_destination', '51229.1'); await type(p, 'trip_meter', '12'); await settled(p);
    ok('loaded miles come from the readings', /8\.7/.test(await p.textContent('.total')));
    await tab(p, 'Narrative'); await type(p, 'narrative/text', 'Found sitting upright on the porch, working to breathe. CPAP was started and one nitroglycerin was given. Breathing eased on the way.');
    await tab(p, 'Signatures');
    for (const who of ['Patient', 'Destination staff', 'Crew member']) {
      await p.click(`[data-do=addSign]:text-is("${who}")`); await p.click('[data-do=sign]'); await draw(p); await settled(p);
      if (who === 'Destination staff') { await type(p, '/last_name', 'Ashworth'); await type(p, '/first_name', 'Vernon'); }
      if (who === 'Patient') { await choose(p, '/reasons', 'Permission to Treat'); await shot(p, 'signature'); }
    }
    await tab(p, 'Check and finish'); await settled(p); await shot(p, 'check');
    const text = await p.textContent('main');
    ok('two different mileages raise one plain question', /8\.7 miles apart and the trip meter says 12\. Which is right\?/.test(text) && await p.locator('.q').count() === 1, text);
    ok('the finish button waits for it', await p.isDisabled('[data-do=finish]'));
    await p.click('.q [data-do=goto]'); await settled(p); await type(p, 'trip_meter', ''); await finish(p); await shot(p, 'finished');
    ok('a finished chart has no boxes to type in', (await tab(p, 'Mileage'), await settled(p), await p.locator('main input, main textarea').count()) === 0);
    await p.click('[data-do=correct]'); await type(p, 'odo_destination', '51229.3'); await settled(p);
    ok('a correction waits for a reason', (await value(p, 'odo_destination')) === 51229.1);
    await p.click('[data-do=saveFixes]'); await p.click('dialog .main'); ok('an empty reason is not accepted', await p.isVisible('dialog[open]')); await giveReason(p, 'Read the odometer wrong');
    await tab(p, 'Finished chart'); await settled(p); await shot(p, 'corrected');
    const fixed = await p.textContent('main');
    ok('the correction shows who, when, why and both readings', /Jude Okafor, \d{4}-\d\d-\d\d \d\d:\d\d/.test(fixed) && /Read the odometer wrong/.test(fixed) && /51229\.1 mi.*51229\.3 mi/.test(fixed), fixed);
    await sent(p);
    const doc = await s.chart(id);
    ok('the server has the finished chart', doc.status === 'finished' && doc.loaded_miles === 8.9 && doc.amendments[0].reason === 'Read the odometer wrong' && doc.needs_review.length === 0, JSON.stringify(doc.needs_review));
    const r = await s.get(`/api/v1/agencies/BAY/trips/${id}/nemsis/check`, 'BILL-1');
    if (check.length) ok('its NEMSIS file passes the official check', r.checked && r.passed, JSON.stringify(r)); else console.log('SKIP the official NEMSIS check; run tools/fetch_nemsis.sh');
    if (r.report) console.log('     warnings:', r.report.rule_warnings.map((w) => w.message).join(' | ') || 'none');
    const x = await s.get(`/api/v1/agencies/BAY/trips/${id}/nemsis`, 'BILL-1'); fs.writeFileSync(path.join(out, 'whole-chart.xml'), x);
    await p.setViewportSize({ width: 820, height: 1180 }); await tab(p, 'Patient'); await settled(p); await shot(p, 'portrait');
    ok('nothing runs off the side in portrait', await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    await p.evaluate(() => { document.documentElement.dataset.theme = 'dark'; }); await tab(p, 'Finished chart'); await settled(p); await shot(p, 'dark');
    await c.close(); await s.stop();
  },

  async offline(b) {
    console.log('\nLost internet');
    const s = await new Server('offline').start(), c = await b.newContext(view), p = watch(await c.newPage());
    await p.goto(s.url); await signIn(p); await readyOffline(p);
    const id = await newChart(p, '26-200002'); await sent(p);
    await cut(c); await s.stop();
    await tab(p, 'Patient'); await type(p, 'last_name', 'Dinh'); await type(p, 'first_name', 'Anh');
    await tab(p, 'Vital signs'); await p.click('[data-do=add]'); await type(p, '/hr', '77');
    await until('the offline sign', async () => /No connection\. \d+ entries saved here/.test(await p.textContent('.sync')), 40000);
    ok('it says there is no connection and counts what is saved', true); await shot(p, 'offline');
    await p.reload(); await p.waitForSelector('nav');
    ok('it opens with no internet and nothing is missing', await value(p, 'patient/last_name') === 'Dinh' && await value(p, '/hr') === 77);
    await p.click('[data-do=menu]'); await p.click('dialog [data-v=lock]'); await p.fill('[name=pin]', '111111'); await p.click('#signin .main'); await until('the message', async () => /do not match/.test(await p.textContent('.signin .err')));
    ok('a wrong PIN is refused with no internet', true);
    await p.fill('[name=pin]', '246810'); await p.click('#signin .main'); await p.waitForSelector('header');
    ok('a known crew member can sign in with no internet', true);
    await p.evaluate((id) => document.querySelector(`[data-do=open][data-id="${id}"]`)?.click(), id); await p.waitForSelector('nav');
    await needed(p); await finish(p);
    ok('a chart can be finished with no internet', await p.evaluate(() => charting.state.chart.status) === 'finished');
    const local = await p.evaluate(() => charting.state.recs.map((r) => r.event_id).sort());
    await s.start(); await mend(c); await p.click('[data-do=menu]'); await p.click('dialog [data-v=send]'); await sent(p);
    const h = await s.get(`/api/v1/agencies/BAY/trips/${id}/history`);
    ok('every entry reaches the server once', JSON.stringify(h.records.map((r) => r.event_id).sort()) === JSON.stringify(local), `${h.records.length} of ${local.length}`);
    ok('the server agrees the chart is finished', (await s.chart(id)).status === 'finished');

    if (webkit) { console.log('SKIP lost answers: Playwright cannot cut them off in WebKit'); await c.close(); return s.stop(); }
    // The worst moment to lose the signal: the server saved the entries but its answer never arrived.
    await p.click('[data-do=charts]'); const id2 = await newChart(p, '26-200003'); await sent(p);
    let lost = 0;
    await c.route('**/api/v1/sync', async (r) => { if (lost < 3) { lost++; await r.fetch(); await r.abort('connectionreset'); } else await r.continue(); });
    await tab(p, 'Patient'); await type(p, 'last_name', 'Zeller'); await settled(p);
    await until('three lost answers', async () => { await p.click('[data-do=menu]'); await p.click('dialog [data-v=send]'); return lost >= 3; }, 30000);
    ok('an entry without an answer stays on the tablet', true);
    await sent(p);
    const h2 = await s.get(`/api/v1/agencies/BAY/trips/${id2}/history`);
    ok('sending it again does not make a second copy', h2.records.filter((r) => r.changes?.some((x) => x.value === 'Zeller')).length === 1);
    await c.close(); await s.stop();
  },

  async two(b) {
    console.log('\nTwo tablets');
    const s = await new Server('two').start(), A = await b.newContext(view), B = await b.newContext(view), a = watch(await A.newPage()), z = watch(await B.newPage());
    await a.goto(s.url); await z.goto(s.url); await signIn(a, 'BAY-101'); await signIn(z, 'BAY-102'); await readyOffline(a); await readyOffline(z);
    await A.setOffline(true); await B.setOffline(true);
    const id = await newChart(a, '26-200004');
    await z.click('[data-do=join]'); await z.fill('dialog [name=id]', id.slice(0, -1) + (id.endsWith('0') ? '1' : '0')); await z.click('dialog .main');
    ok('a mistyped trip ID is caught', /does not match/.test(await z.textContent('dialog .err')));
    await z.fill('dialog [name=id]', id.toLowerCase()); await z.click('dialog .main'); await z.waitForSelector('nav');
    ok('a second tablet can join by trip ID with no internet', true);
    // Both work on the same patient without seeing each other.
    await tab(a, 'Mileage'); await type(a, 'odo_scene', '100.5'); await tab(z, 'Mileage'); await type(z, 'odo_scene', '105.5');
    await tab(a, 'Vital signs'); await a.click('[data-do=add]'); await type(a, '/hr', '80'); await tab(z, 'Vital signs'); await z.click('[data-do=add]'); await type(z, '/hr', '90');
    await tab(a, 'Narrative'); await type(a, 'narrative/text', 'Words from the medic. <img src=x onerror=alert(1)>'); await tab(z, 'Narrative'); await type(z, 'narrative/text', 'Words from the EMT.');
    await A.setOffline(false); await B.setOffline(false);
    const nudge = async (p) => { await settled(p); const was = await p.evaluate(() => +charting.status.at); await p.click('[data-do=menu]'); await p.click('dialog [data-v=send]'); await p.waitForFunction((was) => +charting.status.at > was, was, { timeout: 40000 }); await sent(p); await settled(p); };
    await nudge(a); await nudge(z); await nudge(a);
    await until('both sets of vital signs', () => a.evaluate(() => charting.state.chart.items.vitals?.length === 2));
    ok('both sets of vital signs are kept', await z.evaluate(() => charting.state.chart.items.vitals.length) === 2);
    ok('both versions of the odometer and the narrative are kept', await a.evaluate(() => charting.state.chart.conflicts.length) === 2 && await z.evaluate(() => charting.state.chart.conflicts.length) === 2);
    await tab(a, 'Mileage'); await settled(a); await shot(a, 'two-versions');
    const both = await a.textContent('.versions'); ok('the crew sees both, and who wrote each', /100\.5.*105\.5|105\.5.*100\.5/s.test(both) && /Jude Okafor/.test(both) && /Tilda Lindqvist/.test(both), both);
    await a.click('.version:has-text("105.5") [data-do=keep]'); await tab(a, 'Narrative'); await a.click('[data-do=keepBoth]'); await settled(a);
    ok('choosing settles it', await a.evaluate(() => charting.state.chart.conflicts.length) === 0 && await value(a, 'odo_scene') === 105.5);
    await tab(a, 'History'); await settled(a); ok('typed code is shown as words, never run', await a.locator('main img').count() === 0 && /<img src=x/.test(await a.textContent('main')));
    ok('two narratives can be joined without losing words', /medic/.test(await value(a, 'narrative/text')) && /EMT/.test(await value(a, 'narrative/text')));
    await nudge(a); await nudge(z);
    ok('the other tablet gets the choice', await z.evaluate(() => charting.state.chart.conflicts.length) === 0 && await value(z, 'odo_scene') === 105.5);

    // One tablet finishes the chart while the other is still writing with no signal.
    await B.setOffline(true); await tab(z, 'Patient'); await type(z, 'first_name', 'Hector'); await settled(z);
    await needed(a); await finish(a); await nudge(a);
    const before = JSON.stringify((await s.chart(id)).patient);
    await B.setOffline(false); await nudge(z); await nudge(a);
    const doc = await s.chart(id);
    ok('a late entry does not change the finished chart', JSON.stringify(doc.patient) === before && doc.patient.first_name === null);
    ok('a late entry is kept and waits for a person', doc.late_entries.length === 1 && doc.late_entries[0].user_name === 'Tilda Lindqvist' && doc.needs_review.includes('late_entries_waiting'));
    await tab(a, 'Finished chart'); await settled(a); await shot(a, 'late-entry');
    await a.click('[data-do=settle][data-yes]'); await giveReason(a, 'Name taken by my partner'); await nudge(a);
    const done = await s.chart(id); ok('accepting it adds it with a reason', done.patient.first_name === 'Hector' && done.amendments[0].reason === 'Name taken by my partner' && done.needs_review.length === 0);
    const h = await s.get(`/api/v1/agencies/BAY/trips/${id}/history`), words = JSON.stringify(h);
    ok('nothing either person typed is gone', ['100.5', '105.5', 'Words from the medic.', 'Words from the EMT.', 'Hector'].every((w) => words.includes(w)));

    const a2 = watch(await A.newPage()); await a2.goto(s.url); await signIn(a2); await a2.waitForSelector('nav'); await a.click('[data-do=correct]'); await tab(a, 'Coverage'); await type(a, 'payer_name', 'Gulf Prairie Health'); await a.click('[data-do=saveFixes]'); await giveReason(a, 'Card found later');
    await until('the second tab', () => a2.evaluate(() => charting.state.chart.values['coverage/payer_name'] === 'Gulf Prairie Health')); ok('two open tabs on one tablet stay together', true); await a2.close();

    // Two people share one tablet: each entry goes out under the person who made it.
    await z.click('[data-do=charts]'); const id2 = await newChart(z, '26-200005', []); await sent(z); await B.setOffline(true);
    await tab(z, 'Patient'); await type(z, 'last_name', 'Alton'); await z.click('[data-do=menu]'); await z.click('dialog [data-v=lock]');
    ok('someone new cannot sign in with no internet', (await z.click('[data-do=pick][data-id=""]'), await z.fill('[name=user]', 'BAY-103'), await z.fill('[name=pin]', '246810'), await z.click('#signin .main'), await until('the message', async () => /has not signed in on this tablet/.test(await z.textContent('.signin .err')))));
    await B.setOffline(false); await z.click('#signin .main'); await z.waitForSelector('header'); await sent(z);
    const h2 = await s.get(`/api/v1/agencies/BAY/trips/${id2}/history`); ok('entries keep the name of the person who made them', h2.records.every((r) => r.user_name === 'Tilda Lindqvist') && h2.records.length === 2, h2.records.length);

    // A ride booked in dispatch is charted under dispatch's trip ID, by link or by typing it.
    const booked = 'TRP-26NWPCMFSBJT'; await z.goto(s.url + '/#trip=' + booked); await z.waitForSelector('dialog .main'); await settled(z);
    ok('a link from the crew app offers a chart with the booked trip ID', new RegExp(booked).test(await z.textContent('dialog')) && !z.url().includes('TRP'));
    await z.click('dialog .main'); await z.waitForSelector('nav'); await tab(z, 'Patient'); await type(z, 'last_name', 'Booker'); await nudge(z);
    await a.goto(s.url + '/#trip=' + booked); await until('the shared chart', async () => await value(a, 'patient/last_name') === 'Booker');
    ok('the same link on a second tablet opens the same chart', (await s.chart(booked)).patient.last_name === 'Booker');
    await a.click('[data-do=charts]'); await a.click('[data-do=new]'); await a.fill('dialog [name=trip]', 'TRP-26NWPC1'); await a.click('dialog .main');
    ok('a mistyped booked trip ID is caught', /Check each one/.test(await a.textContent('dialog .err')));
    await A.close(); await B.close(); await s.stop();
  },

  async battery() {
    console.log('\nDead battery');
    const s = await new Server('battery').start(), dir = path.join(tmp, 'tablet');
    const on = async () => { const c = await chromium.launchPersistentContext(dir, { ...launch, ...view, args: webkit ? [] : ['--disable-session-crashed-bubble'] }); return [c, watch(c.pages()[0] || await c.newPage())]; };
    // Kills every process of this browser at once, with no chance to tidy up.
    const pull = async (c) => { const mine = fs.readdirSync('/proc').filter((x) => /^\d+$/.test(x)).filter((x) => { try { return fs.readFileSync(`/proc/${x}/cmdline`, 'utf8').includes(dir); } catch { return false; } }); for (const x of mine) try { process.kill(+x, 'SIGKILL'); } catch { /* gone already */ } await c.close().catch(() => {}); await until('the browser to be gone', () => mine.every((x) => !fs.existsSync(`/proc/${x}`) || /\nState:\s+Z/.test(fs.readFileSync(`/proc/${x}/status`, 'utf8')))); fs.rmSync(path.join(dir, 'SingletonLock'), { force: true }); return mine.length; };
    let [c, p] = await on();
    await p.goto(s.url); await signIn(p); await readyOffline(p); const id = await newChart(p, '26-200006'); await sent(p); await s.stop();
    await tab(p, 'Patient'); await type(p, 'last_name', 'Rutledge'); await settled(p);
    await tab(p, 'Narrative'); await p.click('textarea'); await p.keyboard.type('Patient was found in the garden, awake and', { delay: 15 }); await sleep(450);
    const n = await pull(c); console.log(`     killed ${n} browser processes in the middle of a sentence, with no server`);
    [c, p] = await on(); await p.goto(s.url); await p.waitForSelector('#signin');
    ok('after the battery dies it asks for the PIN again', true);
    await signIn(p); await p.waitForSelector('nav');
    ok('it opens the same chart', await p.evaluate(() => charting.state.trip.trip_id) === id);
    ok('saved entries are there', await value(p, 'patient/last_name') === 'Rutledge');
    ok('the half-written sentence is there', await value(p, 'narrative/text') === 'Patient was found in the garden, awake and', await value(p, 'narrative/text'));

    // Pull the power at random moments while entries are being made.
    let safe = new Set(), lost = 0, cuts = 0;
    for (; cuts < 12; cuts++) {
      const seen = new Set(safe); await tab(p, 'Vital signs');
      p.on('console', (m) => { if (m.text().startsWith('saved ')) seen.add(m.text().slice(6)); });
      await p.evaluate(() => { let had = new Set(charting.state.recs.map((r) => r.event_id)); setInterval(() => { for (const r of charting.state.recs) if (!had.has(r.event_id)) { had.add(r.event_id); console.log('saved ' + r.event_id); } }, 1); setInterval(() => document.querySelector('[data-do=add]')?.click(), 25); });
      await sleep(250 + Math.random() * 900); await pull(c);
      [c, p] = await on(); await p.goto(s.url); await signIn(p); await p.waitForSelector('nav');
      const have = new Set(await p.evaluate(() => charting.state.recs.map((r) => r.event_id)));
      for (const x of seen) if (!have.has(x)) lost++;
      safe = have;
    }
    ok(`${cuts} power cuts at random moments lost nothing shown as saved (${safe.size} entries)`, lost === 0 && safe.size > 60, `${lost} lost`);
    await s.start(); await p.click('[data-do=menu]'); await p.click('dialog [data-v=send]'); await sent(p);
    const h = await s.get(`/api/v1/agencies/BAY/trips/${id}/history`); ok('all of it reaches the server when power and signal return', h.records.length === safe.size, `${h.records.length} of ${safe.size}`);
    await c.close(); await s.stop();
  },

  async server() {
    console.log('\nThe server loses power');
    const s = await new Server('crash').start(); let n = 0; const answered = new Set(); let token = await s.token();
    const uuid = () => require('crypto').randomUUID();
    const send = (events) => new Promise((ok, no) => { const r = http.request(s.url + '/api/v1/sync', { method: 'POST', headers: { Authorization: 'Bearer ' + token } }, (x) => { let t = ''; x.on('data', (d) => (t += d)); x.on('end', () => { try { ok(JSON.parse(t)); } catch (e) { no(e); } }); x.on('error', no); }); r.on('error', no); r.end(JSON.stringify({ events })); });
    for (let round = 0; round < 8; round++) {
      let stop = false;
      const push = (async () => { while (!stop) { const ev = Array.from({ length: 5 }, () => ({ event_id: uuid(), agency_id: 'BAY', trip_id: '261230-CRASH1', device_id: 'd', user_id: 'BAY-101', kind: 'edit', made_at: '2026-12-30T10:00:00-06:00', changes: [{ path: `vitals/item-${n++}/hr`, value: 80 }] })); try { for (const r of (await send(ev)).results) if (r.status === 'stored') answered.add(r.event_id); } catch { /* cut off */ } } })();
      await sleep(150 + Math.random() * 500); await s.stop('SIGKILL'); stop = true; await push; await s.start();
    }
    const h = await s.get('/api/v1/agencies/BAY/trips/261230-CRASH1/history'), have = new Set(h.records.map((r) => r.event_id));
    ok(`8 sudden stops lost nothing the server had confirmed (${answered.size} entries)`, answered.size > 50 && [...answered].every((x) => have.has(x)));
    await s.stop();
  },
  async removed(b) {
    console.log('\nSomeone is removed in the shared sign-in');
    const gone = {}, seen = [];
    const desk = http.createServer((q, r) => { let t = ''; q.on('data', (d) => (t += d)); q.on('end', () => { const x = JSON.parse(t); if (q.url === '/v1/seen') seen.push(x); r.end(JSON.stringify(q.url === '/v1/seen' ? { written: true } : { allowed: !(x.user_id in gone), ended_at: gone[x.user_id] ?? null })); }); });
    await new Promise((r) => desk.listen(0, '127.0.0.1', r));
    const s = new Server('removed'); s.env = { ACCESS_URL: `http://127.0.0.1:${desk.address().port}`, LM_ACCESS_KEY: 'k' }; await s.start();
    const c = await b.newContext(view), p = watch(await c.newPage()), c2 = await b.newContext(view), q = watch(await c2.newPage());
    await p.goto(s.url); await readyOffline(p); await signIn(p); await newChart(p, '26-200901'); const id = await p.evaluate(() => charting.state.trip.trip_id); await sent(p);
    await q.goto(s.url); await readyOffline(q); await signIn(q, 'BAY-102'); await newChart(q, '26-200902', ['Jude Okafor']); await sent(q);
    const looked = seen.length;
    await cut(c); await cut(c2); await s.stop();
    await tab(p, 'Patient'); await type(p, 'patient/last_name', 'Quillfeather'); await tab(q, 'Patient'); await type(q, 'patient/last_name', 'Marrow');
    gone['BAY-101'] = new Date(Date.now() + 500).toISOString(); gone['BAY-102'] = null;
    await sleep(600); await s.start(); await mend(c); await mend(c2);
    await p.waitForSelector('#signin', { timeout: 90000 }); await q.waitForSelector('#signin', { timeout: 90000 });
    ok('the screen of someone removed closes, and says why', (await p.textContent('body')).includes('Jude Okafor cannot chart now'));
    await shot(p, 'removed');
    const text = async (page, user) => { if (!(await page.isVisible('[name=user]'))) await page.click('[data-do=other]').catch(() => {}); await page.fill('[name=user]', user); await page.fill('[name=pin]', '246810'); await page.click('#signin .main'); await page.waitForFunction(() => /Ask your manager/.test(document.querySelector('#signin').textContent), null, { timeout: 12000 }); return true; };
    ok('their PIN no longer opens the tablet', await text(p, 'BAY-101'));
    await cut(c); if (webkit) await s.stop();
    ok('nor with no connection', await text(p, 'BAY-101'));
    if (webkit) await s.start(); await mend(c);
    await until('what they charted', async () => (await s.chart(id).catch(() => 0), JSON.stringify(await s.get(`/api/v1/agencies/BAY/trips/${id}/history`, 'BAY-103')).includes('Quillfeather')));
    ok('what they charted before that arrived', true);
    ok('nothing of theirs waits on the tablet', await p.evaluate(() => new Promise((r) => { const o = indexedDB.open('loaded-mile-charting', 1); o.onsuccess = () => { const g = o.result.transaction('outbox').objectStore('outbox').count(); g.onsuccess = () => r(g.result === 0); }; })));
    await p.reload(); await p.waitForSelector('#signin'); await p.fill('[name=user]', 'BAY-103'); await p.fill('[name=pin]', '246810'); await p.click('#signin .main'); await p.waitForSelector('header .right');
    await sent(p); await p.click(`[data-trip="${id}"], :text("26-200901")`); await p.waitForSelector('nav');
    ok('the next crew goes on with the chart', await value(p, 'patient/last_name') === 'Quillfeather');
    ok('someone whose job was taken away keeps their entries on the tablet', await q.evaluate(() => new Promise((r) => { const o = indexedDB.open('loaded-mile-charting', 1); o.onsuccess = () => { const g = o.result.transaction('outbox').objectStore('outbox').count(); g.onsuccess = () => r(g.result === 1); }; })));
    delete gone['BAY-102']; await until('the server to ask again', async () => (await s.token('BAY-102')) !== undefined, 70000);
    await q.reload(); await signIn(q, 'BAY-102'); await sent(q);
    ok('and they are sent when the job is back', true);
    await until('the looks', () => seen.some((x) => x.user_id === 'BAY-103' && x.trip_ids[0] === id), 15000);
    ok('who opened the chart is told to the sign-in part', seen.length > looked && !JSON.stringify(seen).includes('Quillfeather'));
    await c.close(); await c2.close(); await s.stop(); desk.close();
  },
};

(async () => {
  const want = process.argv.slice(2); const b = await chromium.launch(launch);
  for (const [name, run] of Object.entries(parts)) { if (want.length && !want.includes(name)) continue; const at = Date.now(); try { await run(b); } catch (e) { let i = 0; for (const c of b.contexts()) for (const p of c.pages()) { await shot(p, `stuck-${name}-${i++}`).catch(() => {}); console.log('     at failure:', (await p.evaluate(() => JSON.stringify({ view: charting.state.view, trip: charting.state.trip, me: charting.state.me?.user_id, err: charting.state.signError, dialog: document.querySelector('#dialog').open })).catch((x) => x.message))); await c.close(); break; } ok(`${name} ran to the end`, false, e.stack.split('\n').slice(0, 6).join('\n')); } console.log(`     ${((Date.now() - at) / 1000).toFixed(0)} s`); }
  await b.close();
  ok('no errors in the browser', problems.length === 0, problems.slice(0, 5).join('\n'));
  fs.rmSync(tmp, { recursive: true, force: true });
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
})();
