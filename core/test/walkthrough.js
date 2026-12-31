// Clicks through core in a browser and checks the hand-off with the real
// patients folder. Needs Node, Playwright with Chromium, Go, and two empty
// databases with owner logins:
//   CORE_DB=postgres://... PATIENTS_DB=postgres://... node test/walkthrough.js
const { chromium } = require('playwright');
const { execFileSync, spawn } = require('child_process');
const crypto = require('crypto'), fs = require('fs'), path = require('path'), os = require('os');

const dir = path.join(__dirname, '..'), tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'core-walk-')), shots = path.join(dir, 'shots');
const CORE = 'http://127.0.0.1:8490', HOUSE = 'http://127.0.0.1:8491', PATIENTS = 'http://127.0.0.1:8492';
const day = 864e5, iso = t => new Date(t).toISOString().slice(0, 10);
// Core lives 60 days back and catches up fast, so patient billing, on today's
// date, never gets a balance from the future.
const start = Date.now() - 60 * day, speed = 25000;
const pEnv = { ...process.env, DATABASE_URL: process.env.PATIENTS_DB, LISTEN: '127.0.0.1:8492', SITE_URL: PATIENTS };
const cEnv = { ...process.env, DATABASE_URL: process.env.CORE_DB, LISTEN: '127.0.0.1:8490', HOUSE_URL: HOUSE, PATIENTS_URL: PATIENTS, WORKERS: '6', CORE_TEST_TUNE: '10s,3s,1s,2s' };
const run = (bin, env, ...a) => execFileSync(path.join(tmp, bin), a, { env, encoding: 'utf8' });
let checks = 0;
const ok = (c, what) => { checks++; if (!c) throw new Error('FAILED: ' + what); };
const kids = [];
const up = async (url) => { for (let i = 0; i < 100; i++) { try { if ((await fetch(url)).ok) return; } catch { } await new Promise(r => setTimeout(r, 100)); } throw new Error('nothing at ' + url); };
const until = async (what, f, secs = 60) => { for (const end = Date.now() + secs * 1000; Date.now() < end;) { const v = await f(); if (v) { checks++; return v; } await new Promise(r => setTimeout(r, 300)); } throw new Error('FAILED: never saw: ' + what); };

function totp(secret) {
  let bits = ''; for (const c of secret) bits += 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0');
  const msg = Buffer.alloc(8); msg.writeBigInt64BE(BigInt(Math.floor(clock() / 30000)));
  const h = crypto.createHmac('sha1', Buffer.from(bits.match(/.{8}/g).map(b => parseInt(b, 2)))).update(msg).digest(), o = h[19] & 15;
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1e6).padStart(6, '0');
}
let began, clock = () => Date.now(); // sign-in uses core's clock

(async () => {
  execFileSync('go', ['build', '-o', path.join(tmp, 'core'), './cmd/core'], { cwd: dir, stdio: 'inherit' });
  execFileSync('go', ['build', '-o', path.join(tmp, 'patients'), './cmd/patientbilling'], { cwd: path.join(dir, '../patients'), stdio: 'inherit' });
  run('patients', pEnv, 'migrate'); run('core', cEnv, 'migrate');
  run('patients', pEnv, 'add-agency', 'pecan-ems', 'Pecan County EMS (made up)', '555-010-0142', '100 Example Road');
  const pKey = run('patients', pEnv, 'add-key', 'pecan-ems', 'core').trim().split(' ').pop();
  const logins = {}; for (const m of run('core', cEnv, 'demo').matchAll(/^Login: (\w+)@.*password (\S+), authenticator secret (\S+)$/gm)) logins[m[1]] = [m[2], m[3]];
  const key = run('core', cEnv, 'add-key', 'pecan-ems', 'walk').trim().split(' ').pop();
  const serve = (bin, env, ...a) => { const k = spawn(path.join(tmp, bin), a, { env, stdio: ['ignore', 'ignore', fs.openSync(path.join(tmp, bin + a[0] + '.log'), 'w')] }); kids.push(k); return k; };
  serve('patients', pEnv, 'serve'); serve('core', cEnv, 'pretend');
  await up(PATIENTS + '/v1/health');
  const api = async (base, k, m, p, body) => { const r = await fetch(base + p, { method: m, headers: { Authorization: 'Bearer ' + k }, body: body && JSON.stringify(body) }); return [r.status, await r.json()]; };

  // First the browser, with core at normal speed and the demo trips settled.
  fs.mkdirSync(shots, { recursive: true });
  cEnv.PATIENT_KEYS = 'pecan-ems=' + pKey;
  let core = serve('core', cEnv, 'serve');
  await up(CORE + '/v1/health');
  const browser = await chromium.launch(process.env.CHROME ? { executablePath: process.env.CHROME } : {});
  try {
    let n = 0;
    const look = async (p, name) => {
      const bad = await p.evaluate(() => {
        const out = [];
        if (document.documentElement.scrollWidth > innerWidth) out.push('runs off the side');
        if (/%!|<no value>|undefined|\bnil\b/.test(document.body.innerText)) out.push('broken text');
        if (document.querySelectorAll('h1').length !== 1) out.push('needs one h1');
        for (const f of document.querySelectorAll('input:not([type=hidden]),textarea,select')) if (!f.labels.length) out.push('no label: ' + f.name);
        return out;
      });
      ok(!bad.length, name + ': ' + bad.join('; '));
      await p.screenshot({ path: path.join(shots, String(++n).padStart(2, '0') + '-' + name + '.png'), fullPage: true });
    };
    const signIn = async (who, opt = {}) => {
      const p = await (await browser.newContext({ viewport: { width: 1280, height: 850 }, ...opt })).newPage();
      p.on('console', m => { if (m.type() === 'error' && !/status of 4/.test(m.text())) throw new Error(m.text()); });
      await p.goto(CORE + '/'); await p.fill('#email', who + '@example.com'); await p.fill('#password', logins[who][0]); await p.fill('#code', totp(logins[who][1]));
      await p.click('main button'); await p.waitForURL('**/a/bayline'); await p.goto(CORE + '/a/pecan-ems'); return p;
    };
    const text = p => p.innerText('body');

    const b = await signIn('biller');
    await until('the demo settles', async () => { await b.reload(); return /[5-9] waiting for a person|1\d waiting for a person/.test(await text(b)); });
    await look(b, 'work');
    await b.click('text=waiting for a person'); await look(b, 'waiting');
    const open = async (p, reason) => { await p.goto(CORE + '/a/pecan-ems/queue'); await p.click(`tr:has-text("${reason}") a`); };
    await open(b, 'The chart is missing facts'); await look(b, 'trip-missing-facts');
    const facts = b.url();
    ok(!(await text(b)).includes('Close without billing'), 'a biller cannot close');
    await b.click('text=Take it'); ok((await text(b)).includes('Taken by Bea Biller'), 'taking work'); await b.goto(CORE + '/a/pecan-ems/queue?mine'); await look(b, 'my-work');
    await b.goto(facts); await b.fill('form[action$=facts] [name=miles]', '7.5'); await b.fill('form[action$=facts] textarea', 'Too weak to stand, on oxygen'); await b.click('form[action$=facts] button');
    await b.waitForURL('**?done*'); await until('the trip moves on', async () => { await b.goto(facts); return /Moving by itself/.test(await text(b)) && /A0429 RH|A0427 RH/.test(await text(b)); }); await look(b, 'trip-moving');

    // A biller's day: a note, a day to look again, the next one, and many at once.
    await open(b, 'The claim was refused'); const refused = b.url();
    await b.fill('form[action$=note] textarea', 'Called the payer, spoke with Ann.\nReference EX-123'); await b.click('form[action$=note] button'); await b.waitForURL('**done=note');
    ok(/Reference EX-123/.test(await b.innerText('.written')), 'a note is on the trip');
    await b.click('summary:has-text("another day")'); await b.fill('[name=until]', new Date(Date.now() + 5 * 864e5).toISOString().slice(0, 10)); await b.click('button:has-text("Put it aside")'); await b.waitForURL('**done=aside*');
    ok(/Put aside until/.test(await text(b)) && await b.$('.next a'), 'put aside, and the next one is offered'); await look(b, 'put-aside');
    await b.goto(CORE + '/a/pecan-ems/queue'); ok(!(await b.$(`main a[href="${new URL(refused).pathname}"]`)), 'it left the list');
    await b.goto(CORE + '/a/pecan-ems'); await b.click('text=1 put aside'); ok(await b.$(`main a[href="${new URL(refused).pathname}"]`), 'and waits on its own list');
    await b.goto(refused); await b.click('summary:has-text("bring it back")'); await b.click('button:has-text("Bring it back now")'); await b.waitForURL('**done=back*');
    await b.goto(CORE + '/a/pecan-ems/queue'); await b.click('.kinds a:has-text("A paper never came"), .kinds a:has-text("The claim was refused")'); await look(b, 'one-kind');

    const v = await signIn('viewer'); await open(v, 'Choose the level of service');
    ok(!(await v.$('main form')), 'a viewer cannot change anything'); await look(v, 'viewer');
    const forced = await v.request.post(v.url() + '/level', { form: { level: 'A0433' } }); ok(forced.status() === 403, 'a viewer cannot force it either');
    ok((await v.goto(CORE + '/a/pecan-ems/audit')).status() === 404, 'a viewer has no audit log');
    const rv = await signIn('reviewer'); await open(rv, 'The claim was refused'); ok(!(await rv.$('form[action$=resend]')) && await rv.$('form[action$=note]'), 'a reviewer does not touch claims, but may write a note');

    const m = await signIn('manager'); await open(m, 'The claim was refused'); await look(m, 'trip-refused');
    await m.click('summary:has-text("Close without billing")'); await m.fill('form[action$=close] textarea', 'Made-up reason'); await m.click('form[action$=close] button'); await m.waitForURL('**?done*'); ok((await text(m)).includes('closed by manager'), 'a manager can close');
    await m.goto(CORE + '/a/pecan-ems/audit'); ok(/Mo Manager/.test(await text(m)) && /person close/.test(await text(m)), 'the audit log has it'); await look(m, 'audit');
    await m.goto(CORE + '/a/pecan-ems/find?q=sample0000'); await look(m, 'find'); ok((await m.$$('main tr')).length > 5, 'finding by name');

    // A manager sets prices and the lists of procedures, and lets somebody in.
    ok(!(await b.$('nav a:has-text("Settings")')) && (await b.goto(CORE + '/a/pecan-ems/settings')).status() === 404, 'a biller has no settings');
    await m.goto(CORE + '/a/pecan-ems'); await m.click('nav a:has-text("Settings")'); await look(m, 'settings');
    await m.fill('#A0434', '2,450'); await m.click('text=Save the prices'); await m.waitForURL('**saved=prices'); ok(await m.inputValue('#A0434') === '2,450.00', 'a price is saved');
    await m.fill('#bls', 'Oxygen\nSplint'); await m.click('text=Save both lists'); await m.waitForURL('**saved=skills'); ok(!/second list is empty/.test(await text(m)), 'and the procedures');
    await m.click('summary:has-text("Add a contract")'); await m.fill('#namesnew', 'Example Health Plan\nExample HP'); await m.fill('#appealnew', '6'); await m.fill('#sourcenew', 'Contract of 2026, page 4'); await m.click('button:has-text("Add this contract")');
    ok(/from 15 to 1500/.test(await text(m)) && await m.inputValue('#namesnew') === 'Example Health Plan\nExample HP', 'a mistake keeps what was typed'); await look(m, 'settings-contract');
    await m.fill('#appealnew', '60'); await m.selectOption('#authnew', 'no'); await m.click('button:has-text("Add this contract")'); await m.waitForURL('**saved=plan'); ok(await m.$('summary:has-text("Example Health Plan")'), 'the contract is on file');
    await m.fill('#person', 'Nia New'); await m.fill('#email', 'nia@example.com'); await m.selectOption('#role', 'biller'); await m.click('button:has-text("Add this person")'); await m.waitForSelector('#link');
    const link = await m.innerText('#link'); ok(link.startsWith(CORE + '/join?link=') && /Has not used the link yet/.test(await text(m)), 'a link for the new person'); await look(m, 'settings-link');
    const nia = await (await browser.newContext({ viewport: { width: 390, height: 800 }, isMobile: true })).newPage(); await nia.goto(link); await look(nia, 'phone-join');
    const secret = (await nia.innerText('#secret')).replace(/\s/g, '');
    ok((await nia.getAttribute('main a', 'href')).startsWith('otpauth://totp/'), 'the app opens from a phone');
    await nia.fill('#code', '000000'); for (const f of ['#password', '#again']) await nia.fill(f, 'nia has a long one'); await nia.click('main button'); ok(/does not fit/.test(await text(nia)), 'a wrong code is refused');
    await nia.fill('#code', totp(secret)); for (const f of ['#password', '#again']) await nia.fill(f, 'nia has a long one'); await nia.click('main button'); await nia.waitForURL('**/signin?joined');
    await nia.fill('#email', 'nia@example.com'); await nia.fill('#password', 'nia has a long one'); await nia.fill('#code', totp(secret)); await nia.click('main button'); await nia.waitForURL('**/a/pecan-ems'); ok(/Nia New, biller/.test(await text(nia)), 'and she is in');
    ok((await nia.goto(link)).status() === 404, 'the link works once');
    await m.goto(CORE + '/a/pecan-ems/settings'); const row = m.locator('.work li:has-text("nia@example.com")'); await row.locator('summary').click(); await row.locator('button:has-text("End their access here")').click(); await m.waitForURL('**saved=remove');
    await nia.goto(CORE + '/a/pecan-ems'); ok(/signin/.test(nia.url()), 'and out at once: ' + nia.url());
    await m.goto(CORE + '/a/pecan-ems/audit'); ok(/person removed/.test(await text(m)) && /Now: A0434 \$2,450\.00/.test(await text(m)), 'all of it is in the log');
    ok((await m.goto(CORE + '/a/nowhere')).status() === 404, 'other agencies are closed');
    ok((await fetch(CORE + '/signin', { method: 'POST', headers: { 'Sec-Fetch-Site': 'cross-site' }, body: new URLSearchParams({ email: 'x' }) })).status === 403, 'forms from other sites are refused');

    for (const [who, scheme] of [['manager', 'dark']]) { // the same pages on a phone
      await new Promise(r => setTimeout(r, 30500)); // a code works once
      const p = await signIn(who, { viewport: { width: 390, height: 800 }, isMobile: true, colorScheme: scheme });
      await look(p, 'phone-work'); await p.goto(CORE + '/a/pecan-ems/queue'); await look(p, 'phone-waiting'); await open(p, 'Which insurance pays first'); await look(p, 'phone-trip');
    }

    // Now the hand-off. Core restarts 60 days back and runs fast.
    core.kill(); await new Promise(r => core.on('exit', r));
    began = Math.floor(Date.now() / 1000);
    serve('core', { ...cEnv, CORE_TEST_CLOCK: `${new Date(start).toISOString().slice(0, 19)}Z,${began},${speed}` }, 'serve'); await up(CORE + '/v1/health');
    const home = { street: '1 Example Street', city: 'Pecan', state: 'TX', zip: '75000' };
    const [code, st] = await api(CORE, key, 'POST', '/v1/trips', { message_id: 'e2e-1', trip: { agency_id: 'pecan-ems', trip_id: 'E2E-1', date_of_service: iso(start - 2 * day), pickup_time: '10:15', vehicle: 'ground', outcome: 'transported',
      patient: { first_name: 'Elena', last_name: 'Prueba', birth_date: '1980-04-05', address: home, language: 'es' }, call: { immediate_response: true }, care: { procedures: [] }, origin: { kind: 'residence', address: home }, destination: { kind: 'hospital', address: home },
      mileage: { charted_miles: 6 }, necessity: { why_other_transport_unsafe: 'broken leg' }, signature: { kind: 'patient', authorizes_billing: true }, payers: [] } });
    ok(code === 200 && st.stage === 'received', 'the trip is taken');
    const bill = await until('patient billing has the balance', async () => { const [s, t] = await api(PATIENTS, pKey, 'GET', '/v1/trips/E2E-1'); return s === 200 && t; });
    ok(bill.balance_cents === 115000 + 13200 && bill.action === 'bill', 'the whole charge, for a patient with no coverage: ' + JSON.stringify(bill));

    // The patient signs in on the patients site and adds Medicaid.
    const codeOf = execFileSync('psql', [process.env.PATIENTS_DB, '-Atc', "SELECT code FROM patients.bill_codes WHERE trip_id='E2E-1'"], { encoding: 'utf8' }).trim();
    const p = await (await browser.newContext({ viewport: { width: 390, height: 800 } })).newPage();
    await p.goto(`${PATIENTS}/?code=${codeOf}`); await p.fill('#birth', '1980-04-05'); await p.click('main button'); await p.waitForURL('**/bill');
    await p.goto(PATIENTS + '/bill/insurance'); await p.check('[value=medicaid]'); await p.fill('#payer', 'Texas Medicaid'); await p.fill('#member', 'TEST-PAID-77'); await p.check('[value=self]'); await p.click('main button'); await p.waitForURL('**/bill?done=insurance');
    await until('core files the claim again', async () => { const [, t] = await api(CORE, key, 'GET', '/v1/trips/E2E-1'); return t.claims.length === 1 && t.claims[0].payer === 'Texas Medicaid' && t; });
    const end = await until('the trip finishes', async () => { const [, t] = await api(CORE, key, 'GET', '/v1/trips/E2E-1'); return t.status === 'finished' && t; }, 150); // the payer may take 17 days, and a minute is 17 days here
    ok(end.outcome === 'patient_owes_nothing' && end.claims[0].status === 'paid', JSON.stringify(end));
    const [, after] = await api(PATIENTS, pKey, 'GET', '/v1/trips/E2E-1');
    ok(after.status === 'not_billable' && after.balance_cents === 0 && !after.paused.length, 'patient billing let it go: ' + JSON.stringify(after));
    await p.goto(PATIENTS + '/bill'); ok(/No debe nada|You owe nothing/.test(await p.innerText('body')), 'the patient sees it');
    console.log(`Walkthrough passed: ${checks} checks, ${n} pictures in shots/. The hand-off with patients works both ways.`);
  } finally { await browser.close(); }
})().catch(e => { console.error(e.message); process.exitCode = 1; }).finally(() => { kids.forEach(k => k.kill()); });
