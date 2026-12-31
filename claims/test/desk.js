/* Uses the questions screen in a real browser, the way a biller would.
   Run in the claims folder:  go build -o claims ./cmd/claims && node test/desk.js
   Needs Playwright with Chromium. SHOTS=folder keeps pictures. */
const { chromium } = (() => { for (const p of ['playwright', '/opt/npm-tools/node_modules/playwright']) try { return require(p); } catch { /* next */ } throw new Error('Install playwright first.'); })();
const { spawn, execFileSync } = require('child_process'), fs = require('fs'), os = require('os'), path = require('path');
const bin = process.env.CLAIMS || path.join(__dirname, '..', 'claims'), dir = fs.mkdtempSync(path.join(os.tmpdir(), 'desk-')), port = 8796, url = `http://127.0.0.1:${port}/`;
let bad = 0, n = 0;
const ok = (name, good, more = '') => { n++; if (!good) bad++; console.log(`${good ? 'ok  ' : 'FAIL'} ${name}${good ? '' : '  ' + JSON.stringify(more)}`); };

/* The sample batch, with one of each question in it. */
const base = JSON.parse(execFileSync(bin, ['sample'])), by = id => structuredClone(base.trips.find(t => t.trip_id === id));
const plan = (name, id, contract) => ({ kind: 'commercial', name, office_ally_payer_id: id, member_id: '0RP5172048' + id.length, active_on_date_of_service: true, contract });
const trips = [];
for (let i = 0; i < 12; i++) { const t = by('2001'); t.trip_id = 'N' + i; t.outcome = 'no_transport'; t.payers = [plan('Meridian Health Plan', 'TESTMER', { source: 'contract, page 4', filing_limit_days: 180, authorization_for_non_emergency: false, pcs_for_non_emergency: false })]; trips.push(t); }
const one = by('2001'), two = by('2001'); two.trip_id = '2001B'; two.pickup_time = '17:20'; trips.push(one, two);
const far = by('2002'); far.nearest_appropriate = false; far.transport_reason = 'preferred_physician'; trips.push(far);
const slow = by('2003'); slow.payers = [plan('<b>Quiet</b> Plan', 'TESTQ', { source: 'contract', authorization_for_non_emergency: false, pcs_for_non_emergency: false })]; trips.push(slow);
const lost = by('2004'); lost.crew = lost.crew.slice(0, 1); lost.pcs = undefined; trips.push(lost);
for (const a of base.agencies) a.accepts_assignment = true;
const batch = path.join(dir, 'batch.json'), answers = path.join(dir, 'answers.jsonl');
fs.writeFileSync(batch, JSON.stringify({ ...base, trips }));

let server;
const start = async () => { server = spawn(bin, ['desk', '-in', batch, '-answers', answers, '-addr', `127.0.0.1:${port}`], { stdio: ['ignore', 'ignore', 'inherit'] }); for (let i = 0; i < 100; i++) { try { if ((await fetch(url + 'healthz')).ok) return; } catch { /* not yet */ } await new Promise(r => setTimeout(r, 50)); } throw new Error('It did not start.'); };
const die = s => new Promise(r => { server.on('exit', r); server.kill(s); });

(async () => {
  await start();
  const browser = await chromium.launch(), ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } }), page = await ctx.newPage(), errors = [];
  page.on('console', m => { if (m.type() === 'error' && !/status of 4\d\d|CONNECTION_REFUSED/.test(m.text())) errors.push(m.text()); }); page.on('pageerror', e => errors.push(String(e)));
  const text = async s => (await page.locator(s).first().innerText()).replace(/\s+/g, ' '), rest = (ms = 350) => page.waitForTimeout(ms), open = async t => { await page.locator('.list a', { hasText: t }).first().click(); await rest(); };
  const shot = async name => { if (process.env.SHOTS) { fs.mkdirSync(process.env.SHOTS, { recursive: true }); await page.screenshot({ path: path.join(process.env.SHOTS, name + '.png') }); } };
  const audit = async where => {
    const found = await page.evaluate(() => {
      const out = [], seen = e => { const r = e.getBoundingClientRect(); return r.width && r.height && !e.closest('[hidden]') && getComputedStyle(e).visibility !== 'hidden'; };
      for (const e of document.querySelectorAll('a,button,input,select')) if (seen(e) && !(e.getAttribute('aria-label') || e.labels?.[0]?.textContent || e.textContent || '').trim()) out.push('no name: ' + e.outerHTML.slice(0, 80));
      const ids = {}; for (const e of document.querySelectorAll('[id]')) { if (ids[e.id]) out.push('id twice: ' + e.id); ids[e.id] = 1; }
      if (document.documentElement.scrollWidth > innerWidth + 1) out.push(`wider than the screen: ${document.documentElement.scrollWidth}`);
      const lum = c => { const [r, g, b] = c.map(v => { v /= 255; return v <= .03928 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4; }); return .2126 * r + .7152 * g + .0722 * b; }, cv = document.createElement('canvas').getContext('2d', { willReadFrequently: true });
      const rgb = c => { cv.clearRect(0, 0, 1, 1); cv.fillStyle = c; cv.fillRect(0, 0, 1, 1); return [...cv.getImageData(0, 0, 1, 1).data]; };
      for (const e of document.querySelectorAll('body *')) { if (!seen(e) || ![...e.childNodes].some(x => x.nodeType === 3 && x.textContent.trim()) || e.matches('option,.sr,.skip,:disabled')) continue; let b = e, bg; while (b && (bg = rgb(getComputedStyle(b).backgroundColor))[3] < 255) b = b.parentElement; const f = lum(rgb(getComputedStyle(e).color)), g = lum(b ? bg : [255, 255, 255]), k = (Math.max(f, g) + .05) / (Math.min(f, g) + .05); if (k < 4.5) out.push(`contrast ${k.toFixed(1)}: ${e.textContent.trim().slice(0, 40)}`); }
      return out;
    });
    ok(`${where}: names, contrast and width`, !found.length, found.slice(0, 5));
  };

  await page.goto(url); await rest();
  ok('the most useful question is first', /Does Meridian Health Plan pay when nobody is transported/.test(await text('.list li')), await text('.list li'));
  ok('it says how many trips wait', /12 trips/.test(await text('.list li')));
  await audit('list'); await shot('1-list');
  await open('Meridian'); await audit('plan question'); await shot('2-plan');
  await page.getByText('Save this answer').click(); ok('nothing is saved without an answer', /Choose an answer/.test(await text('.one .err')));
  await page.locator('.pick', { hasText: 'No' }).first().click(); await rest(700);
  ok('it shows the effect before saving', /12 trips close with nothing to bill/.test(await text('.does')), await text('.does'));
  await page.getByText('Save this answer').click(); ok('it asks what the answer rests on', /Fill in "What does it rest on/.test(await text('.one .err')), await text('.one .err'));
  await page.fill('#basis', 'contract amendment 2, page 3'); await page.getByText('Save this answer').click(); ok('it asks for a name', /Type your name/.test(await text('.one .err')));
  ok('nothing was written yet', !fs.readFileSync(answers, 'utf8'));
  await page.fill('#who', 'R. Quill'); await shot('3-filled'); await page.getByText('Save this answer').click(); await rest();
  ok('it says what happened', /Saved.*12 trips close/.test(await text('.done')), await text('.done')); ok('the reader is put on it', await page.evaluate(() => document.activeElement.id === 'saved')); await audit('saved'); await shot('4-saved');
  ok('one line is on the disk', fs.readFileSync(answers, 'utf8').trim().split('\n').length === 1);

  await open('two trips, or one'); await audit('twins'); await shot('5-twins');
  ok('both trips are shown side by side', /2001 .*2001B/s.test(await text('.one table')), await text('.one table'));
  await page.locator('.pick', { hasText: 'Two trips' }).click(); await page.fill('#basis', 'two run reports'); await rest(600); await page.keyboard.press('Enter'); await rest();
  ok('two trips can be billed', /2 trips can be billed/.test(await text('.done')), await text('.done'));

  await open('nearer facility'); await page.fill('[name=text]', 'Bay Clinic Hospital'); await page.fill('[name=miles]', 'four'); await page.fill('#basis', 'map, main entrance'); await page.getByText('Save this answer').click();
  ok('miles must be a number', /Check "Loaded miles/.test(await text('.one .err')), await text('.one .err'));
  await page.fill('[name=miles]', '3.2'); await rest(600); await shot('6-miles'); await page.getByText('Save this answer').click(); await rest();
  ok('the trip can be billed', /1 trip can be billed/.test(await text('.done')), await text('.done'));

  await open('Quiet'); ok('names are shown as text, never run', /<b>Quiet<\/b> Plan/.test(await text('#q')), await text('#q'));
  const other = await ctx.newPage(); await other.goto(page.url()); await other.waitForTimeout(400); await other.fill('[name=days]', '90'); await other.fill('#basis', 'called the plan'); await other.getByText('Save this answer').click(); await other.waitForTimeout(400); await other.close();
  await page.fill('[name=days]', '365'); await page.fill('#basis', 'my own reading'); await page.getByText('Save this answer').click(); await rest();
  ok('a second person does not overwrite the first', /not open any more|answered this while/.test(await text('.one .err')), await text('.one .err'));

  await page.click('#t-answers'); await rest(); ok('every answer is listed', /4 answers given/.test(await text('h1')), await text('h1')); await audit('answers'); await shot('7-answers');
  await page.getByRole('button', { name: /Take back: Calls without/ }).click(); await page.getByLabel('Why take it back?').fill('wrong plan year'); await page.keyboard.press('Enter'); await rest();
  ok('it can be taken back', /Taken back by R. Quill: wrong plan year/.test(await text('table')), await text('table'));
  await page.click('#t-questions'); await rest(); ok('and the question is open again', /Meridian/.test(await text('.list'))); await open('Meridian'); ok('with its history', /wrong plan year/.test(await text('.one')));

  await page.click('#t-elsewhere'); await rest(); ok('facts for others are listed apart', /fewer than two crew members/.test(await text('main')), await text('main')); await audit('elsewhere'); await shot('8-elsewhere');

  await die('SIGKILL'); await page.click('#t-questions'); await rest(); ok('a dead server is said in words', /server does not answer/.test(await text('main')), await text('main'));
  await start(); await page.getByRole('button', { name: 'Try again' }).click(); await rest(); ok('answers survive a crash', /open question/.test(await text('h1'))); await page.click('#t-answers'); await rest(); ok('all of them', /4 answers/.test(await text('h1')));

  fs.writeFileSync(batch, '{'); await new Promise(r => setTimeout(r, 2100)); await page.click('#t-questions'); await rest(); ok('a broken trip file keeps the last good one and says so', /could not be read/.test(await text('#stale')) && /open question/.test(await text('h1')), await text('body'));
  fs.writeFileSync(batch, JSON.stringify({ ...base, trips })); await new Promise(r => setTimeout(r, 2100)); await page.reload(); await rest(); ok('and picks up the next good one', await page.locator('#stale').isHidden());

  await page.setViewportSize({ width: 390, height: 780 }); await page.goto(url); await rest(); await audit('phone, list'); await shot('9-phone'); await open('Meridian'); await audit('phone, question'); await shot('10-phone-question'); await page.click('#t-answers'); await rest(); await audit('phone, answers'); await page.click('#t-elsewhere'); await rest(); await audit('phone, elsewhere');
  await page.setViewportSize({ width: 1366, height: 768 }); await page.emulateMedia({ colorScheme: 'dark' }); await page.goto(url + '#/questions'); await rest(); await open('Meridian'); await audit('dark'); await shot('11-dark');
  const rep = JSON.parse(execFileSync(bin, ['check', '-in', batch, '-answers', answers], { maxBuffer: 1e8 })); ok('check -answers counts them too', rep.results.filter(r => ['2001', '2001B', '2002'].includes(r.trip_id)).every(r => r.status === 'ready'), rep.counts);
  ok('no error in the browser', !errors.length, errors);
  await browser.close(); await die(); fs.rmSync(dir, { recursive: true });
  console.log(`${n - bad} of ${n} passed`); process.exit(bad ? 1 : 0);
})().catch(e => { console.error(e); server?.kill(); process.exit(1); });
