/* Uses the real sign-in in front of the real work screen and the real dispatch, in a
   real browser. Run from the access folder:
     DATABASE_URL=...access_test DISPATCH_DATABASE_URL=...dispatch_test node test/open.js
   Both databases must be empty or from an earlier run; their names must end in test.
   Needs Go, psql and Playwright with Chromium. AXE=path/to/axe.min.js adds an outside
   accessibility check. SHOTS=1 saves pictures. */
const { chromium } = (() => { for (const p of ['playwright', '/opt/npm-tools/node_modules/playwright']) try { return require(p); } catch { /* try the next */ } throw new Error('Install playwright first.'); })();
const { spawn, execFileSync } = require('child_process'), fs = require('fs'), os = require('os'), path = require('path');
const root = path.join(__dirname, '..', '..'), tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'access-')), shots = path.join(__dirname, '..', 'shots');
const db = process.env.DATABASE_URL, db2 = process.env.DISPATCH_DATABASE_URL, hub = 'http://127.0.0.1:8310', work = 'http://127.0.0.1:8311', disp = 'http://127.0.0.1:8312', mail = 'http://127.0.0.1:8313';
if (![db, db2].every(d => /test$/.test(d ?? ''))) throw new Error('Name two databases that end in test.');
let bad = 0, count = 0; const running = [];
const ok = (name, good, more = '') => { count++; if (!good) bad++; console.log(`${good ? 'ok  ' : 'FAIL'} ${name}${good ? '' : '  ' + String(typeof more === 'string' ? more : JSON.stringify(more)).slice(0, 400)}`); };
const run = (bin, args, env = {}) => { const p = spawn(path.join(tmp, bin), args, { env: { ...process.env, ...env }, stdio: ['ignore', fs.openSync(path.join(tmp, bin + '.log'), 'a'), fs.openSync(path.join(tmp, bin + '.log'), 'a')] }); running.push(p); return p; };
const up = async u => { for (let i = 0; i < 200; i++) { try { if ((await fetch(u)).status < 500) return; } catch { /* not yet */ } await new Promise(r => setTimeout(r, 100)); } throw new Error(u + ' did not start: ' + fs.readdirSync(tmp).filter(f => f.endsWith('.log')).map(f => fs.readFileSync(path.join(tmp, f), 'utf8').slice(-600)).join('\n')); };

(async () => {
  for (const [part, bin] of [['access', 'access'], ['workspace', 'workspace'], ['dispatch', 'dispatch'], ['mailroom', 'mailroom']]) execFileSync('go', ['build', '-o', path.join(tmp, bin), '.'], { cwd: path.join(root, part) });
  execFileSync('psql', [db, '-qc', 'DROP SCHEMA IF EXISTS access CASCADE']);
  execFileSync('psql', [db2, '-qc', 'DROP SCHEMA public CASCADE; CREATE SCHEMA public'], { stdio: 'ignore' }); execFileSync(path.join(tmp, 'dispatch'), ['seed'], { env: { ...process.env, DATABASE_URL: db2 }, stdio: 'ignore' });
  /* Twelve made-up papers for several agencies, read before the start. */
  const post = path.join(tmp, 'post'); execFileSync(path.join(tmp, 'mailroom'), ['samples', '-out', post, '-n', '12'], { stdio: 'ignore' }); execFileSync(path.join(tmp, 'mailroom'), ['run', '-in', path.join(post, 'inbox'), '-trips', path.join(post, 'trips.json'), '-out', path.join(post, 'out')], { stdio: 'ignore' });
  /* The parts need the gate's public key, which the gate makes on its first start. */
  const data = path.join(tmp, 'data'), gate = ['serve', '-addr', '127.0.0.1:8310', '-data', data, '-sample', '-part', 'workspace=http://127.0.0.1:8321', '-part', 'dispatch=http://127.0.0.1:8322', '-part', 'mailroom=http://127.0.0.1:8323'], known = { LM_ACCESS_KEYS: path.join(data, 'keys', 'public.txt') };
  run('access', gate); await up(hub + '/healthz');
  run('workspace', ['serve', '-addr', '127.0.0.1:8321', '-trips', '20000', '-state', path.join(tmp, 'state')], known);
  run('dispatch', ['serve', '-addr', '127.0.0.1:8322'], { DATABASE_URL: db2, ...known }); run('mailroom', ['serve', '-addr', '127.0.0.1:8323', '-trips', path.join(post, 'trips.json'), '-out', path.join(post, 'out')], known);
  await up('http://127.0.0.1:8321/healthz'); await up('http://127.0.0.1:8322/healthz'); await up('http://127.0.0.1:8323/healthz');
  const password = fs.readFileSync(path.join(data, 'sample-password.txt'), 'utf8').trim(), axe = process.env.AXE && fs.readFileSync(process.env.AXE, 'utf8');

  const browser = await chromium.launch(), errors = [];
  const person = async (opts = {}) => { const c = await browser.newContext({ viewport: { width: 1366, height: 728 }, ...opts }), p = await c.newPage(); p.on('pageerror', async e => { const at = p.url(); /* A covered page has nothing left on it for the part's own script to write in. */ if (!await p.locator('h1:has-text("You are signed out")').count().catch(() => 1)) errors.push(at + ' ' + e); }); p.on('console', m => { if (m.type() === 'error' && !/status of (4|5)\d\d/.test(m.text())) errors.push(p.url() + ' ' + m.text()); }); return p; };
  const shot = async (p, n) => { if (process.env.SHOTS) { fs.mkdirSync(shots, { recursive: true }); await p.screenshot({ path: path.join(shots, n + '.png') }); } };
  const code = async who => { for (;;) { const h = await (await fetch(hub + '/letters')).text(), m = h.match(new RegExp(who + '@sample\\.example</span></td><td>[^<]*</td><td class="mono">(\\d{6})<')); if (m) return m[1]; await new Promise(r => setTimeout(r, 1000)); } };
  const fill = async (p, who, pw = password) => { await p.getByLabel('Email').fill(who + '@sample.example'); await p.getByLabel('Password').fill(pw); await p.getByLabel(/^Code from/).fill(await code(who)); await p.keyboard.press('Enter'); };
  const check = async (p, where) => {
    if (axe) {
      const c = await p.context().newCDPSession(p); await c.send('Page.setBypassCSP', { enabled: true });
      await c.send('Runtime.evaluate', { expression: axe });
      const v = await p.evaluate(() => window.axe.run(document, { runOnly: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'] }).then(r => r.violations.map(v => v.id + ' ' + v.nodes[0].html.slice(0, 120))));
      ok(where + ': the outside accessibility check finds nothing', !v.length, v);
    }
    ok(where + ': nothing scrolls sideways', await p.evaluate(() => document.scrollingElement.scrollWidth <= document.scrollingElement.clientWidth + 1));
  };

  /* ---- signing in, on the way to somewhere ---- */
  let p = await person(); await p.goto(work + '/#/trips'); ok('without a sign-in, the work screen leads to the sign-in', p.url().startsWith(hub + '/signin'), p.url());
  await shot(p, 'signin'); await check(p, 'sign-in');
  await fill(p, 'kpham', 'not the password'); await p.waitForSelector('.err'); ok('a wrong password says only that it did not match', /did not match/.test(await p.innerText('.err')));
  await p.getByLabel('Password').fill(password); await p.getByLabel(/^Code from/).fill(await code('kpham')); await p.keyboard.press('Enter');
  await p.waitForSelector('.answers', { timeout: 15000 }); ok('then straight on to the work screen', p.url().startsWith(work), p.url());
  ok('the screen knows who it is, and offers no other name', await p.evaluate(() => { const u = document.querySelector('#user'); return u.disabled && u.selectedOptions[0].textContent === 'K. Pham'; }));
  await p.waitForFunction(() => document.querySelector('div[style*="2147483000"]')?.shadowRoot.textContent.includes('K. Pham'));
  ok('the corner says who is signed in', true); await shot(p, 'work');
  await p.goto(work + '/#/inbox?owner=all'); await p.waitForTimeout(500);
  const seen = await p.evaluate(() => [...document.querySelector('#fa').options].map(o => o.textContent.replace(/ \(.*/, '')));
  ok('a biller for two agencies sees two agencies', seen.length === 3 && seen.includes('Bayline EMS'), seen);
  const mine = await p.evaluate(async () => (await (await fetch('/api/trips?limit=1')).json()).total), all = await (await fetch('http://127.0.0.1:8321/healthz')).ok && 20000;
  ok('and only their trips', mine > 500 && mine < all / 2, mine);
  const direct = await fetch('http://127.0.0.1:8321/api/inbox', { headers: { 'X-User-Id': 'msalinas' } }); ok('going around the gate gets nothing', direct.status === 401, direct.status);
  await p.locator('#list').focus(); const before = await p.innerText('#h1'); await p.waitForTimeout(300); await p.keyboard.press('p'); await p.waitForTimeout(200); await p.keyboard.press('2'); await p.waitForTimeout(600);
  ok('work goes on as before: one is parked', /Parked it until/.test(await p.innerText('#toast')) && await p.innerText('#h1') !== before, await p.innerText('#toast'));
  await p.keyboard.press('o'); await p.waitForSelector('.cols'); const trip = await p.evaluate(() => location.hash.split('/').slice(2, 4).join('/').split('?')[0]); await p.waitForTimeout(400); await shot(p, 'trip');
  const r = await p.evaluate(async () => (await fetch('/api/trips/GUL/700001')).status); ok('a trip of another agency is refused', r === 404 || r === 403, r);
  await p.goto(disp + '/'); ok('dispatch is not part of a biller\'s job', /Not part of your job/.test(await p.innerText('h1')), p.url()); await check(p, 'refusal');

  /* ---- the real mailroom ---- */
  const papers = async q => q.evaluate(async () => (await (await fetch('/api/documents')).json()).documents.map(x => x.match.agency_id));
  await p.goto(mail + '/'); await p.waitForSelector('#tabs button'); await p.waitForTimeout(400); await shot(p, 'mailroom');
  const got = await papers(p); ok('a biller sees the papers of their two agencies, and no other', got.length > 0 && got.every(a => ['BAY', 'CFA'].includes(a)), got);
  for (const [port, at] of [[8322, '/api/agencies/AGY-CEDAR/board'], [8323, '/api/documents']]) { const s = (await fetch(`http://127.0.0.1:${port}${at}`, { headers: { 'X-User-Id': 'msalinas' } })).status; ok(`going around the gate to port ${port} gets nothing`, s === 401, s); }

  /* ---- a dispatcher, in the real dispatch ---- */
  const d = await person(); await d.goto(disp + '/'); await fill(d, 'tnguyen'); await d.waitForURL(disp + '/**'); await d.waitForTimeout(1200); await shot(d, 'dispatch');
  const boards = await d.evaluate(async () => (await (await fetch('/api/agencies')).json()).agencies.map(a => a.agency_id)); ok('dispatch shows who is signed in, with nothing to pick', await d.evaluate(() => document.querySelector('#user').hidden && document.querySelector('.who').innerText.includes('T. Nguyen')), await d.innerText('.who')); ok('a dispatcher sees one agency of two', boards.join() === 'AGY-CEDAR', boards);
  ok('the board opens', await d.evaluate(async () => (await fetch('/api/agencies/AGY-CEDAR/board')).status) === 200); ok('the other agency\'s does not', await d.evaluate(async () => (await fetch('/api/agencies/AGY-MESA/board')).status) === 403);
  const auto = await d.evaluate(async () => { const r = await fetch('/api/agencies/AGY-CEDAR/autopilot', { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-User-Id': 'somebody else' }, body: '{"on":true}' }); return [r.status, await r.text()]; });
  ok('a change goes through under the name dispatch knows', auto[0] === 200, auto);

  /* ---- the owner ---- */
  const o = await person(); await o.goto(hub + '/'); await fill(o, 'msalinas'); await o.waitForSelector('.cards'); await shot(o, 'home'); await check(o, 'first page');
  await o.waitForSelector('.waits'); const told = await o.locator('.waits').allInnerTexts(); ok('the cards say how much waits', told.length === 2 && told.every(x => /^([\d,]+ waiting|Nothing waiting)$/.test(x)) && told.some(x => /\d/.test(x)), told); ok('the owner sees three parts, running', await o.locator('a.card').count() === 3 && await o.locator('.group').count() === 0);
  await o.goto(mail + '/'); await o.waitForSelector('#tabs button'); const every = await papers(o); ok('someone with every agency sees every paper', every.length > got.length, every);
  await o.goto(hub + '/log?agency_id=' + trip.split('/')[0] + '&trip_id=' + trip.split('/')[1]); await shot(o, 'log'); await check(o, 'log');
  ok('the log says who opened that trip', /K\. Pham/.test(await o.innerText('tbody')) && /Opened the trip/.test(await o.innerText('tbody')), await o.innerText('tbody'));
  await o.goto(hub + '/log'); await o.getByRole('button', { name: 'Check the whole log' }).click(); await o.waitForSelector('.ok,.err'); ok('the log is as it was written', /as they were written/.test(await o.innerText('main')), await o.innerText('main'));
  await o.goto(hub + '/people'); await shot(o, 'people'); await check(o, 'people');
  await o.getByLabel('Name', { exact: true }).fill('Dana Example'); await o.getByLabel('Email').fill('dana@sample.example'); await o.getByLabel('User ID').fill('dana'); await o.locator('select[name=role]').selectOption('dispatcher'); await o.locator('select[name=agency_id]').selectOption('BAY');
  await o.getByRole('button', { name: /Add and send/ }).click(); await o.waitForSelector('.ok'); ok('a person is added', /Dana Example/.test(await o.innerText('table')));

  /* ---- the new person sets up a phone ---- */
  const n = await person(); await n.goto(hub + '/letters'); await check(n, 'letters'); await n.locator('article a[href*="link="]').first().click(); await n.waitForSelector('.qr'); await shot(n, 'welcome'); await check(n, 'welcome');
  const secret = (await n.locator('main .mono').first().innerText()).replace(/\s/g, ''), crypto = require('crypto');
  const totp = () => { const bits = [...secret].map(c => 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0')).join(''), key = Buffer.from(bits.match(/.{8}/g).map(b => parseInt(b, 2))), t = Buffer.alloc(8); t.writeBigInt64BE(BigInt(Math.floor(Date.now() / 30000))); const h = crypto.createHmac('sha1', key).update(t).digest(), at = h[19] & 15; return String((h.readUInt32BE(at) & 0x7fffffff) % 1e6).padStart(6, '0'); };
  await n.getByLabel(/New password/).fill('three tall lanterns'); await n.getByLabel(/code the app shows/).fill(totp()); await n.getByRole('button', { name: 'Save' }).click(); await n.waitForSelector('.spares');
  const spare = await n.locator('.spares li').first().innerText(); ok('ten spare codes are shown once', await n.locator('.spares li').count() === 10); await shot(n, 'spares');
  await n.goto(hub + '/signin'); await n.getByLabel('Email').fill('dana@sample.example'); await n.getByLabel('Password').fill('three tall lanterns'); await n.getByLabel(/^Code from/).fill(spare); await n.keyboard.press('Enter'); await n.waitForSelector('h1:has-text("Hello, Dana")'); ok('a spare code signs them in', true);
  await n.goto(hub + '/emergency'); await check(n, 'emergency'); await n.locator('select[name=agency_id]').selectOption('AGY-MESA'); await n.getByLabel(/Why do you need/).fill('Their dispatcher is ill and a crew needs an address'); if (await n.locator('input[name=code]').count()) await n.locator('input[name=code]').fill(await n.locator('body').evaluate(() => '')); await n.getByRole('button', { name: /Open emergency/ }).click();
  await n.waitForTimeout(500); ok('emergency access opens', /Emergency access to Blue Mesa/.test(await n.innerText('main')), await n.innerText('main'));
  await n.goto(disp + '/'); await n.waitForTimeout(800); ok('and shows that agency\'s board', await n.evaluate(async () => (await fetch('/api/agencies/AGY-MESA/board')).status) === 200);
  await o.goto(hub + '/alerts'); await shot(o, 'alerts'); await check(o, 'alerts'); ok('the owner is told', /Dana Example opened/.test(await o.innerText('main')));
  await o.getByLabel('What did you find?').first().fill('I called them. It was true.'); await o.getByRole('button', { name: 'Close it' }).first().click(); await o.waitForTimeout(400); ok('and closes it with a note', /I called them/.test(await o.innerText('.alert.closed')));

  /* ---- leaving ---- */
  await o.goto(hub + '/people/kpham'); await shot(o, 'person'); await check(o, 'person'); await o.getByLabel(/Type their user ID/).fill('kpham'); await o.getByRole('button', { name: /^Remove/ }).click(); await o.waitForSelector('.ok');
  await p.goBack().catch(() => {}); await p.goto(work + '/'); ok('someone removed is out at the next click', p.url().startsWith(hub + '/signin'), p.url());
  await d.goto(disp + '/'); await d.waitForTimeout(700); await o.goto(hub + '/people/tnguyen'); await o.getByLabel(/Type their user ID/).fill('tnguyen'); await o.getByRole('button', { name: /^Remove/ }).click(); await o.waitForSelector('.ok');
  await d.evaluate(() => document.dispatchEvent(new Event('visibilitychange'))); await d.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }))); await d.waitForSelector('h1:has-text("You are signed out")', { timeout: 10000 }); await shot(d, 'covered');
  ok('and an open page is covered, with no patient left on it', !/AGY|Trip|Patient/i.test(await d.innerText('body')), await d.innerText('body'));
  await o.goto(work + '/'); await o.waitForSelector('.answers'); await o.waitForTimeout(700); await o.evaluate(() => document.querySelector('div[style*="2147483000"]').shadowRoot.querySelector('button').click()); await o.waitForSelector('h1:has-text("You are signed out")'); ok('Sign out in the corner works', true);
  await o.goto(hub + '/people'); ok('and it counts everywhere', o.url().startsWith(hub + '/signin'), o.url());

  /* ---- a passkey, on a second sign-in that has a name, since browsers refuse them on 127.0.0.1 ---- */
  const named = 'http://localhost:8340'; run('access', ['serve', '-addr', '127.0.0.1:8340', '-data', data, '-sample', '-site', 'hub=' + named]); await up(named + '/healthz');
  const k = await person(), cdp = await k.context().newCDPSession(k); await cdp.send('WebAuthn.enable'); await cdp.send('WebAuthn.addVirtualAuthenticator', { options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } });
  await k.goto(named + '/signin'); ok('a passkey is offered', await k.getByRole('button', { name: 'Use a passkey' }).isVisible()); await shot(k, 'signin-passkey'); await check(k, 'sign-in with a passkey');
  await fill(k, 'jwhitcomb'); await k.waitForSelector('h1:has-text("Hello")'); await k.goto(named + '/account'); await k.getByLabel('Name for this device').fill('Test phone'); await k.getByRole('button', { name: 'Add a passkey' }).click(); await k.waitForSelector('.ok'); await shot(k, 'account'); await check(k, 'my sign-in');
  ok('the browser saved one', /Test phone/.test(await k.innerText('.keys')));
  await k.evaluate(() => fetch('/_access/out', { method: 'POST' })); await k.goto(named + '/account'); await k.getByRole('button', { name: 'Use a passkey' }).click(); await k.waitForSelector('.keys');
  ok('and signs in with it, with no password or code, to the page they wanted', /Last used/.test(await k.innerText('.keys')) && k.url() === named + '/account', k.url());
  await k.getByRole('button', { name: 'Take out Test phone' }).click(); await k.waitForSelector('.ok'); await k.evaluate(() => fetch('/_access/out', { method: 'POST' })); await k.goto(named + '/signin'); await k.getByRole('button', { name: 'Use a passkey' }).click(); await k.waitForSelector('#passkey-say:not([hidden])');
  ok('once taken out, it does not', /did not work here/.test(await k.innerText('#passkey-say')), await k.innerText('#passkey-say'));

  /* ---- other sizes and colors ---- */
  for (const [name, opts] of [['dark', { colorScheme: 'dark' }], ['phone', { viewport: { width: 360, height: 740 } }]]) { const q = await person(opts); await q.goto(hub + '/'); await fill(q, 'jwhitcomb'); await q.waitForSelector('.cards'); await shot(q, 'home-' + name); await check(q, name + ' first page'); const lines = await q.evaluate(() => { const r = [...document.querySelectorAll('header .brand, header nav a, header .me')].map(e => e.getBoundingClientRect()), hit = (a, b) => a.left < b.right - 1 && b.left < a.right - 1 && a.top < b.bottom - 1 && b.top < a.bottom - 1; return { over: r.some((a, i) => r.some((b, j) => j > i && hit(a, b))), tall: Math.max(...r.map(x => x.height)) }; }); ok(name + ': nothing in the header lies on something else, and no word is broken', !lines.over && lines.tall < 50, lines); await q.goto(hub + '/log'); await shot(q, 'log-' + name); await check(q, name + ' log'); await q.goto(hub + '/letters'); await check(q, name + ' letters'); }
  ok('no errors in the browser', !errors.length, errors.slice(0, 4));

  /* ---- a restart ---- */
  const s = await person(); await s.goto(hub + '/'); await fill(s, 'dreyes'); await s.waitForSelector('.cards'); const g = running[1]; await new Promise(r => { g.on('exit', r); g.kill('SIGKILL'); }); run('access', gate); await up(hub + '/healthz'); await s.goto(hub + '/account'); ok('after a crash people are still signed in', /My sign-in/.test(await s.innerText('h1')), await s.innerText('h1'));
  const out = execFileSync(path.join(tmp, 'access'), ['check-log', '-data', data], { env: { ...process.env, DATABASE_URL: db } }).toString(); ok('and the log is whole', JSON.parse(out).lines > 50, out);
  await browser.close();
  console.log(`\n${count - bad} of ${count} passed`);
})().catch(e => { console.error(e); bad++; }).finally(() => { for (const p of running) p.kill(); setTimeout(() => { fs.rmSync(tmp, { recursive: true, force: true }); process.exit(bad ? 1 : 0); }, 500); });
