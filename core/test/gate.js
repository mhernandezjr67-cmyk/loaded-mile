// One sign-in: the real access program in front of the real core and the real
// patients, in a real browser. Needs Node, Playwright with Chromium, Go, and three
// empty databases with owner logins:
//   ACCESS_DB=... CORE_DB=... PATIENTS_DB=... node test/gate.js
const { chromium } = require('playwright');
const { execFileSync, spawn } = require('child_process');
const fs = require('fs'), path = require('path'), os = require('os');

const root = path.join(__dirname, '../..'), tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'core-gate-')), shots = path.join(__dirname, '../shots');
const HUB = 'http://127.0.0.1:8500', CORE = 'http://127.0.0.1:8521', PATIENTS = 'http://127.0.0.1:8522', HOUSE = 'http://127.0.0.1:8523';
const keys = path.join(tmp, 'data/keys/public.txt');
const env = { access: { DATABASE_URL: process.env.ACCESS_DB },
  core: { DATABASE_URL: process.env.CORE_DB, LISTEN: '127.0.0.1:8521', HOUSE_URL: HOUSE, PATIENTS_URL: PATIENTS, LM_ACCESS_KEYS: keys },
  patients: { DATABASE_URL: process.env.PATIENTS_DB, LISTEN: '127.0.0.1:8522', SITE_URL: PATIENTS, LM_ACCESS_KEYS: keys } };
let checks = 0; const kids = [];
const taken = async r => { if (!r.ok) throw new Error('FAILED: a trip was not taken: ' + await r.text()); checks++; };
const ok = (c, what) => { checks++; if (!c) throw new Error('FAILED: ' + what); };
const run = (bin, ...a) => execFileSync(path.join(tmp, bin), a, { env: { ...process.env, ...env[bin] }, encoding: 'utf8' });
const serve = (bin, ...a) => { const k = spawn(path.join(tmp, bin), a, { env: { ...process.env, ...env[bin] }, stdio: ['ignore', 'ignore', fs.openSync(path.join(tmp, bin + a[0] + '.log'), 'w')] }); kids.push(k); return k; };
const up = async url => { for (let i = 0; i < 150; i++) { try { if ((await fetch(url)).status < 500) return; } catch { } await new Promise(r => setTimeout(r, 100)); } throw new Error('nothing at ' + url); };

(async () => {
  for (const [bin, dir, pkg] of [['access', 'access', '.'], ['core', 'core', './cmd/core'], ['patients', 'patients', './cmd/patientbilling']]) execFileSync('go', ['build', '-o', path.join(tmp, bin), pkg], { cwd: path.join(root, dir), stdio: 'inherit' });
  for (const b of ['access', 'core', 'patients']) run(b, 'migrate');
  const pKeys = [];
  for (const [id, name] of [['BAY', 'Bayline EMS'], ['GUL', 'Gullwing Ambulance'], ['AGY-CEDAR', 'Cedar Fork EMS']]) {
    run('core', 'add-agency', id, name, '9000000015'); run('patients', 'add-agency', id, name, '555-010-0142', '100 Example Road');
    pKeys.push(id + '=' + run('patients', 'add-key', id, 'core').trim().split(' ').pop());
  }
  env.core.PATIENT_KEYS = pKeys.join(',');
  // core and patients start before the gate has made its keys, as they may in real life.
  serve('core', 'pretend'); serve('core', 'serve'); serve('patients', 'serve');
  await up(CORE + '/v1/health'); await up(PATIENTS + '/v1/health');
  ok((await fetch(CORE + '/a/BAY')).status === 401, 'nothing opens before the gate is there');
  serve('access', 'serve', '-addr', '127.0.0.1:8500', '-data', path.join(tmp, 'data'), '-sample', '-part', 'core=' + CORE, '-part', 'patients=' + PATIENTS);
  await up(HUB + '/healthz');
  const password = fs.readFileSync(path.join(tmp, 'data/sample-password.txt'), 'utf8').trim();

  // One trip at each agency that lacks facts, and one patient bill.
  const today = new Date(Date.now() - 2 * 864e5).toISOString().slice(0, 10), home = { street: '1 Example Street', city: 'Pecan', state: 'TX', zip: '75000' };
  for (const id of ['BAY', 'GUL', 'AGY-CEDAR']) {
    const key = run('core', 'add-key', id, 'gate test').trim().split(' ').pop();
    const send = (trip, more) => fetch(CORE + '/v1/trips', { method: 'POST', headers: { Authorization: 'Bearer ' + key }, body: JSON.stringify({ message_id: trip, trip: { agency_id: id, trip_id: trip, date_of_service: today, vehicle: 'ground', outcome: 'transported',
      patient: { first_name: 'Pat', last_name: 'Example' + trip, birth_date: '1950-02-03', address: home }, ...more } }) });
    await taken(await send('WAIT-1'));
    await taken(await send('BILL-1', { call: { immediate_response: true }, care: { procedures: [] }, origin: { kind: 'residence', address: home }, destination: { kind: 'hospital', address: home }, mileage: { charted_miles: 6 },
      necessity: { why_other_transport_unsafe: 'broken leg' }, signature: { kind: 'patient', authorizes_billing: true }, payers: [] }));
  }
  for (const [id, k] of pKeys.map(x => x.split('='))) for (let i = 0; ; i++) { if ((await fetch(PATIENTS + '/v1/trips/BILL-1', { headers: { Authorization: 'Bearer ' + k } })).ok) break; if (i > 200) throw new Error('no bill at ' + id); await new Promise(r => setTimeout(r, 100)); }

  fs.mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch(process.env.CHROME ? { executablePath: process.env.CHROME } : {}), errors = [];
  const code = async who => { for (;;) { const m = (await (await fetch(HUB + '/letters')).text()).match(new RegExp(who + '@sample\\.example</span></td><td>[^<]*</td><td class="mono">(\\d{6})<')); if (m) return m[1]; await new Promise(r => setTimeout(r, 1000)); } };
  const person = async who => {
    const p = await (await browser.newContext({ viewport: { width: 1280, height: 800 } })).newPage(); p.on('pageerror', e => errors.push(who + ': ' + e));
    await p.goto(HUB + '/'); await p.getByLabel('Email').fill(who + '@sample.example'); await p.getByLabel('Password').fill(password); await p.getByLabel(/^Code from/).fill(await code(who)); await p.keyboard.press('Enter');
    await p.waitForSelector('.cards'); return p;
  };
  const enter = async (p, name) => { await p.goto(HUB + '/'); const links = await p.$$eval('a', a => a.map(x => [x.textContent, x.href])); const l = links.find(([t]) => t.includes(name)); if (!l) return null; await p.goto(l[1]); return new URL(p.url()).origin; };
  const text = p => p.innerText('body'), shot = (p, n) => p.screenshot({ path: path.join(shots, 'gate-' + n + '.png'), fullPage: true });

  // A biller for two agencies, one of which is here.
  const b = await person('kpham'), core = await enter(b, 'Billing engine');
  ok(core && core !== CORE, 'core opens behind the gate'); ok(b.url().endsWith('/a/BAY'), 'straight to their agency, with no second sign-in: ' + b.url());
  ok(/K\. Pham, biller/.test(await text(b)), 'core knows who it is'); ok(!/Gullwing|Audit log/.test(await text(b)), 'and shows no other agency, and no log'); await shot(b, 'core');
  await b.goto(core + '/a/BAY/trip/WAIT-1'); await b.click('text=Take it'); ok(/Taken by K\. Pham/.test(await text(b)), 'work carries their name'); await shot(b, 'core-trip');
  ok((await b.goto(core + '/a/GUL')).status() === 403, 'another agency is refused');
  const pat = await enter(b, 'Patient bills'); ok(pat, 'patient billing opens too'); await b.goto(pat + '/staff/BAY/trip/BILL-1'); ok(/K\. Pham, biller/.test(await text(b)), 'with the same sign-in'); await shot(b, 'patients');
  await b.click('summary:has-text("Open the form") >> nth=1'); await b.fill('form[action$=writeoff] [name=amount]', '10.00'); await b.fill('form[action$=writeoff] textarea', 'Made-up reason'); await b.click('form[action$=writeoff] button'); await b.waitForURL('**?done');
  await b.goto(pat + '/staff/BAY'); ok(/Waiting for an approver/.test(await text(b)), 'a biller asks and cannot approve');
  // Around the gate there is nothing, whatever the browser claims.
  for (const u of [CORE + '/a/BAY', CORE + '/a/BAY/trip/WAIT-1', PATIENTS + '/staff/BAY', PATIENTS + '/staff/BAY/trip/BILL-1']) ok((await fetch(u, { headers: { 'X-User-Id': 'msalinas', 'X-Loaded-Mile-Pass': 'loaded-mile-pass-1.x.y.z' } })).status === 401, 'around the gate: ' + u);
  ok((await fetch(PATIENTS + '/')).status === 200, 'patients still reach their own bills');

  // An auditor reads everything and changes nothing.
  const a = await person('jwhitcomb'); await enter(a, 'Billing engine'); await a.goto(core + '/a/GUL/trip/WAIT-1');
  ok(/J\. Whitcomb, viewer/.test(await text(a)) && !(await a.$('main form')), 'an auditor sees no buttons'); ok((await a.goto(core + '/a/GUL/audit')).status() === 200, 'and may read the log'); await shot(a, 'auditor-log');
  await enter(a, 'Patient bills'); await a.goto(pat + '/staff/BAY/trip/BILL-1'); ok(!(await a.$('main form')) && /Why this amount/.test(await text(a)), 'the same in patient billing'); await shot(a, 'auditor-bill');

  // The owner approves what the biller asked, and may close a trip.
  const o = await person('msalinas'); await enter(o, 'Patient bills'); await o.goto(pat + '/staff/BAY'); await o.click('button:has-text("Approve")'); await o.waitForURL('**?done'); ok(/Nothing is waiting/.test(await text(o)), 'the owner approves it');
  await enter(o, 'Billing engine'); await o.goto(core + '/a/GUL/trip/WAIT-1'); await o.click('summary:has-text("Close without billing")'); await o.fill('form[action$=close] textarea', 'Made-up reason'); await o.click('form[action$=close] button'); await o.waitForURL('**?done*');
  ok(true, 'the owner closes a trip'); await o.goto(HUB + '/log'); const log = await text(o); ok(/K\. Pham/.test(log) && /Decided a bill question|Acted on the trip/.test(log), 'the gate wrote it all down');

  // Removed at the gate means out of both, at the next click.
  await o.goto(HUB + '/people/kpham'); await o.getByLabel(/Type their user ID/).fill('kpham'); await o.getByRole('button', { name: /^Remove/ }).click(); await o.waitForTimeout(500);
  await b.goto(core + '/a/BAY'); ok(b.url().startsWith(HUB), 'someone removed is out of core: ' + b.url()); await b.goto(pat + '/staff/BAY'); ok(b.url().startsWith(HUB), 'and out of patient billing');
  ok(!errors.length, 'no errors in the browser: ' + errors.slice(0, 3));
  console.log(`Gate walkthrough passed: ${checks} checks.`); await browser.close();
})().then(() => 0, e => { console.error(e.message ?? e); return 1; }).then(c => { for (const k of kids) k.kill(); process.exit(c); });
