/* Uses the real screen in a real browser, over a freshly filled database and a made-up office.
     DATABASE_URL=postgres://.../something_test node test/screen.js
   The database's schema "calls" is dropped first. Needs Go, psql and Playwright with Chromium.
   AXE=path/to/axe.min.js adds an outside accessibility check. SHOTS=1 saves pictures. */
const { chromium } = (() => { for (const p of ['playwright', '/opt/npm-tools/node_modules/playwright']) try { return require(p); } catch { /* try the next */ } throw new Error('Install playwright first.'); })();
const { spawn, execFileSync } = require('child_process'), fs = require('fs'), os = require('os'), path = require('path');
const root = path.join(__dirname, '..'), tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'calls-')), at = 'http://127.0.0.1:8411', db = process.env.DATABASE_URL, shots = path.join(root, 'shots');
if (!/test$/.test(db ?? '')) throw new Error('Name a database that ends in test.');
let bad = 0, count = 0, server; const ok = (name, good, more = '') => { count++; if (!good) bad++; console.log(`${good ? 'ok  ' : 'FAIL'} ${name}${good ? '' : '  ' + String(typeof more === 'string' ? more : JSON.stringify(more)).slice(0, 600)}`); };
(async () => {
  const bin = path.join(tmp, 'calls'), env = { ...process.env, DATABASE_URL: db, APP_URL: 'http://127.0.0.1:8200', PRIVACY_URL: 'http://127.0.0.1:8305' }; delete env.LM_ACCESS_KEYS;
  execFileSync('go', ['build', '-o', bin, '.'], { cwd: root }); execFileSync('psql', [db, '-qc', 'DROP SCHEMA IF EXISTS calls CASCADE'], { stdio: 'ignore' }); execFileSync(bin, ['demo'], { env });
  server = spawn(bin, ['serve', '-sample', '-addr', '127.0.0.1:8411'], { env, stdio: ['ignore', 'ignore', 'ignore'] }); for (let i = 0; i < 100; i++) { try { if ((await fetch(at + '/healthz')).ok) break; } catch { /* not yet */ } await new Promise(r => setTimeout(r, 100)); }
  const browser = await chromium.launch(), errors = [], axe = process.env.AXE && fs.readFileSync(process.env.AXE, 'utf8');
  const open = async opts => { const p = await (await browser.newContext({ viewport: { width: 1280, height: 860 }, timezoneId: 'America/Chicago', ...opts })).newPage(); p.setDefaultTimeout(8000); p.on('pageerror', e => errors.push(String(e))); p.on('console', m => m.type() === 'error' && !/status of 4/.test(m.text()) && errors.push(m.text())); return p; };
  const p = await open(), title = (q = p) => q.innerText('h1'), main = (q = p) => q.innerText('main'), go = async (h, q = p) => { await q.evaluate(x => { location.hash = x; }, h); await q.waitForTimeout(350); };
  const check = async (q, where) => {
    if (axe) { const c = await q.context().newCDPSession(q); await c.send('Page.setBypassCSP', { enabled: true }); await c.send('Runtime.evaluate', { expression: axe }); const v = await q.evaluate(() => window.axe.run(document, { runOnly: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'] }).then(r => r.violations.map(v => v.id + ': ' + v.nodes.slice(0, 3).map(n => n.target + ' ' + n.failureSummary?.split('\n')[1]).join(' | ')))); ok(where + ': axe finds nothing', !v.length, v); }
    ok(where + ': nothing scrolls sideways', await q.evaluate(() => document.scrollingElement.scrollWidth <= document.scrollingElement.clientWidth + 1));
    if (process.env.SHOTS) { fs.mkdirSync(shots, { recursive: true }); await q.screenshot({ path: path.join(shots, where.replace(/\W+/g, '-') + '.png'), fullPage: true }); }
  };
  const btn = (name, q = p) => q.getByRole('button', { name }), said = (q = p) => q.innerText('#say'), wrong = () => p.innerText('dialog .err');

  /* ---- today ---- */
  await p.goto(at + '/'); await p.waitForSelector('.facts'); await check(p, 'Today');
  ok('what is late stands first', /^Rosa Amador\s+Late\./.test(await p.locator('ul.stack li.box').first().innerText()), await p.locator('ul.stack li.box').first().innerText());
  ok('what insurers said is ready to copy', /Dana R\. of Gulf Prairie Health \(800-555-0104\) told K\. Pham by phone/.test(await main()));
  await btn('Somebody is calling').click(); await p.waitForTimeout(100); ok('without a name of one\'s own no call starts', /Write your name/.test(await said()) && await p.evaluate(() => document.activeElement.id === 'by'));
  await p.getByLabel('Your name').fill('Tess Tester'); await p.getByLabel('Your name').press('Tab');

  /* ---- a patient calls, by keyboard alone ---- */
  await p.keyboard.press('n'); await p.waitForSelector('dialog[open]'); await check(p, 'A new call');
  ok('the first choice has the cursor', await p.evaluate(() => document.activeElement.value === 'patient')); await p.keyboard.press('Tab'); await p.keyboard.type('Mrs. Galindo'); await p.keyboard.press('Tab'); await p.keyboard.type('281 555 0142'); await p.keyboard.press('Enter'); await p.waitForSelector('.desk');
  ok('the call runs', /^Calling: Mrs\. Galindo/.test(await title()) && /^0:0\d$/.test(await p.innerText('.time'))); await check(p, 'Whom is it about');
  await p.fill('[name=note]', 'Typed while looking'); await p.locator('.chips label', { hasText: 'Why this bill' }).click();
  await p.getByLabel('The patient\'s name').fill('beatrice galindo'); await p.keyboard.press('Enter'); await p.waitForSelector('text=This one');
  ok('two people with one name, and nothing that could be read out', await btn(/^This one/).count() === 2 && !/1951|Heron|77089|0142/.test(await p.locator('.desk > .stack').innerText()), await p.locator('.desk > .stack').innerText());
  await p.getByLabel('Birth date').fill('13/45/1951'); await btn('Look up').click(); await p.waitForTimeout(200); ok('a day that is none', /7\/4\/1962/.test(await p.innerText('.desk .err:not([hidden])')));
  await p.getByLabel('Birth date').fill('4/9/1951'); await btn('Look up').click(); await p.waitForTimeout(300); ok('the birth date finds the one', await btn(/^This one/).count() === 1);
  await btn(/^This one/).click(); await p.waitForSelector('text=Is it really them'); await check(p, 'Is it really them');
  ok('nothing is told yet', !/\$/.test(await p.locator('.desk > .stack').innerText()) && /The name matches/.test(await main())); ok('the cursor is in the answer', await p.evaluate(() => document.activeElement.name === 'answer'));
  await p.getByLabel('Ask').selectOption('zip'); await p.getByLabel('They say').fill('77090'); await p.keyboard.press('Enter'); await p.waitForSelector('text=1 of 3 wrong answers'); ok('a wrong answer is counted', /The ZIP code does not match/.test(await main()));
  await p.getByLabel('Ask').selectOption('street'); await p.getByLabel('They say').fill('12 heron bay lane'); await p.keyboard.press('Enter'); await p.waitForSelector('.may.yes');
  ok('now the bill is told', /You owe \$110\.30 for this ride\. It was due on/.test(await main()) && /Medicare Part B paid \$441\.20/.test(await main())); ok('what was typed is still there', await p.inputValue('[name=note]') === 'Typed while looking' && await p.locator('[name=reason][value=why]').isChecked()); await check(p, 'A bill told');
  ok('the address is behind a fold', !/12 Heron Bay Ln/.test(await main())); await p.getByText('Address and phone on file').click(); ok('and can be compared', /12 Heron Bay Ln/.test(await main()));
  ok('links lead to the bill and the trip', await p.locator('a', { hasText: 'Open the bill' }).first().getAttribute('href').then(h => /^http:\/\/127\.0\.0\.1:8201\/staff\/BAY\/trip\/BAY-/.test(h)) && await p.locator('a', { hasText: 'Open the trip' }).first().getAttribute('href').then(h => /^http:\/\/127\.0\.0\.1:8204\/#\/trip\/BAY\/BAY-/.test(h)));
  ok('the sum is right', await p.locator('.sum').last().evaluate(s => { const n = [...s.querySelectorAll('.num')].map(x => Math.round(Number(x.textContent.replace(/[$,]/g, '')) * 100)), last = n.pop(); return n.reduce((a, b) => a + b) === last && last === 11030; }));
  await btn('Español').click(); await p.waitForTimeout(300); ok('in Spanish, and marked so', /Usted debe \$110\.30 por este viaje/.test(await main()) && await p.locator('.say').first().getAttribute('lang') === 'es' && await btn('Español').getAttribute('aria-pressed') === 'true'); await check(p, 'In Spanish');
  await btn('End the call').click(); await p.waitForTimeout(200); ok('how did it end', /Say how the call ended/.test(await p.innerText('aside .err')));
  await p.getByLabel('We call back').check(); await p.fill('[name=until]', '15:30'); await p.getByLabel('What to say then').fill('<b>The check</b> came'); await check(p, 'The end of a call'); await btn('End the call').click(); await p.waitForTimeout(500);
  ok('back to today, with the promise', await title() === 'Today' && /Mrs\. Galindo/.test(await main()) && /<b>The check<\/b> came/.test(await main()) && /3:30 PM/.test(await main()), await main());

  /* ---- promises ---- */
  const mine = p.locator('li.box', { hasText: 'Mrs. Galindo' });
  await mine.getByRole('button', { name: /^Move/ }).click(); await p.getByLabel('Why').fill('She asked for Friday'); await p.getByLabel('By which time').fill('09:00'); await btn('Move it').click(); await p.waitForTimeout(400); ok('a promise moves', /9:00 AM/.test(await mine.innerText()));
  await mine.getByRole('button', { name: /^Call now/ }).click(); await p.waitForSelector('text=When somebody answers'); await p.waitForSelector('text=Is it really them');
  ok('we call: what to say on a machine has nothing of a bill', /only this: “This is Tess Tester, calling for Bayline EMS \(made up\)\. Please call us back at 555-010-0142/.test(await main()) && !/bill|\$/.test((await p.locator('.know p').last().innerText())), await p.locator('.know').first().innerText()); await check(p, 'We call back');
  await p.getByLabel('Left a message').check(); await btn('End the call').click(); await p.waitForTimeout(500); ok('a machine does not keep a promise', /Tried 1 time/.test(await mine.innerText()));
  await mine.getByRole('button', { name: /^Take off/ }).click(); await p.getByLabel('Why').fill('She called us'); await btn('Take it off').click(); await p.waitForTimeout(400); ok('taken off the list', await mine.count() === 0);

  /* ---- callers who hear less ---- */
  const start = async (kind, more = {}) => { await go('#/'); await btn('Somebody is calling').click(); await p.locator(`dialog [value=${kind}]`).check(); for (const [l, v] of Object.entries(more)) await p.locator('dialog').getByLabel(l).fill(v); await btn('Start the call').click(); await p.waitForTimeout(400); };
  const find = async (name, born) => { await p.getByLabel('The patient\'s name').fill(name); await p.getByLabel('Birth date').fill(born); await btn('Look up').click(); await btn(/^This one/).first().click(); await p.waitForTimeout(300); };
  const answer = async (what, v) => { await p.getByLabel('Ask').selectOption(what); await p.getByLabel('They say').fill(v); await btn('Compare').click(); await p.waitForTimeout(300); };
  await start('lawyer', { 'Their name': 'P. Marsh' }); ok('where do they work', /Ask where they work/.test(await wrong())); await p.getByLabel('Where do they work?').fill('Marsh and Dell'); await btn('Start the call').click(); await p.waitForSelector('.desk');
  ok('a lawyer hears nothing, and nobody can be looked up', /Say neither yes nor no/.test(await main()) && await p.getByLabel('The patient\'s name').count() === 0 && await p.locator('a', { hasText: 'Open Privacy' }).getAttribute('href') === 'http://127.0.0.1:8305/'); await check(p, 'A lawyer');
  await start('family', { 'Their name': 'Ana', 'How are they related to the patient?': 'daughter' }); await find('Beatrice Galindo', '4/9/1951'); await answer('zip', '77089');
  ok('family needs the patient\'s yes', /Did the patient say yes\?/.test(await main()) && !/\$/.test(await p.locator('.desk > .stack').innerText())); await check(p, 'Did the patient say yes');
  await p.getByLabel('The patient said yes to this').fill('On the line just now'); await btn('Write it down').click(); await p.waitForSelector('.may.yes'); ok('family hears the money, and not the places', /\$110\.30 is owed for this ride/.test(await main()) && !/Lakeshore|Basic life|Address and phone/.test(await main())); ok('what was agreed before is there', /Written down: Mrs\. Galindo was on the line and said yes/.test(await main())); await check(p, 'Family');
  await start('patient'); await find('Harold Lindqvist', '1/25/1938'); await answer('zip', '77484'); ok('somebody calls as a patient who died', /Hand the call to a manager/.test(await main()) && !/\$/.test(await p.locator('.desk > .stack').innerText()));
  await start('patient'); await find('Rosa Amador', '6/21/1979'); for (const z of ['11111', '22222', '33333']) await answer('zip', z); ok('three wrong answers end the questions', /Too many answers did not match/.test(await main()) && await btn('Compare').count() === 0); await check(p, 'Too many wrong answers');
  await start('insurer', { 'Their name': 'Dana', 'Where do they work?': 'Medicare' }); await find('Quinn O’Rourke', '12/5/1949'); await answer('member', '4EF56'); await answer('member', 'EF56'); ok('an insurer hears the claim and not the bill', /You may talk about what stands on the claim/.test(await main()) && /LMF00/.test(await main()) && !/owe/i.test(await p.locator('.desk > .stack').innerText()), await p.locator('.desk > .stack').innerText()); await check(p, 'An insurer calls');
  await start('patient'); await find('Dana Whitlock', '8/2/1990'); await answer('phone', '0120'); ok('what can be settled on the line', /Ask now, while they are on the line/.test(await main()) && /Which insurance did they have/.test(await main())); await check(p, 'Ask now');
  await go('#/'); ok('calls that go on are on the first page', /On the phone now/.test(await main()) && await p.locator('a', { hasText: 'Tess Tester, since' }).count() === 6, await main());
  await p.locator('a', { hasText: 'Tess Tester, since' }).first().click(); await p.waitForSelector('.desk'); ok('and can be taken up again', /This call/.test(await main()));

  /* ---- insurers ---- */
  await go('#/insurers'); await check(p, 'Insurers'); await p.locator('a', { hasText: 'Open' }).filter({ hasText: 'Gulf Prairie' }).click(); await p.waitForSelector('.claim'); await check(p, 'An insurer');
  const asked = await p.locator('details summary', { hasText: 'asked about already' }).innerText(); ok('claims that were asked about are out of the way', /^3 claims/.test(asked), asked); ok('no answers without a call', await btn(/^They paid it/).count() === 0);
  await btn('Change').click(); await p.getByLabel('Open', { exact: true }).fill('All day'); await btn('Save').click(); await p.waitForTimeout(400); ok('how to reach them can be changed', /All day/.test(await main()));
  await btn('Start the call').click(); await p.waitForSelector('text=You are on the phone with them'); await check(p, 'On the phone with an insurer');
  const claim = i => p.locator('section .claim').nth(i), who = await claim(0).locator('h3 span').first().innerText();
  ok('letters are spelled out', /Mike {1,2}1/.test(await claim(0).innerText()), await claim(0).innerText());
  await claim(0).getByRole('button', { name: /^They paid it/ }).click(); await btn('Write it down').click(); await p.waitForTimeout(300); ok('paid, but when', /on which day they paid/.test(await p.innerText('.claim .err')));
  const yesterday = new Date(Date.now() - 864e5).toLocaleDateString('en-CA', { timeZone: 'America/Chicago' });
  await p.getByLabel('On which day?').fill(yesterday); await p.getByLabel('How much?').fill('six'); await p.getByLabel('Number of the check or transfer').fill('EFT 55'); await btn('Write it down').click(); await p.waitForTimeout(200); ok('money is a number', /612\.44/.test(await p.innerText('.claim .err')));
  await p.getByLabel('How much?').fill('$1,612.44'); await btn('Write it down').click(); await p.waitForTimeout(500); ok('one is written down', new RegExp('Written down for ' + who).test(await said()) && /4 claims asked/.test(await main()), await said());
  await claim(0).getByRole('button', { name: /^They do not have it/ }).click(); await btn('Write it down').click(); await p.waitForTimeout(500); ok('and the next one', /5 claims asked/.test(await main()));
  await btn('End the call').click(); await p.locator('dialog').getByRole('button', { name: 'End the call' }).click(); await p.waitForTimeout(200); ok('who was it', /who you spoke with/.test(await wrong())); await check(p, 'The end of a call to an insurer');
  await p.getByLabel('Who spoke with you?').fill('Mo'); await p.locator('dialog').getByRole('button', { name: 'End the call' }).click(); await p.waitForTimeout(200); ok('and the number of the call', /reference number/.test(await wrong())); await p.getByLabel('They gave no number').check(); await p.getByLabel('Minutes on hold').fill('12'); await p.locator('dialog').getByRole('button', { name: 'End the call' }).click(); await p.waitForTimeout(500);
  ok('the call is among the last ones', /Mo\s+None\s+12 minutes/.test(await main()), await main());
  await go('#/'); ok('the work after it is on the first page', /with \$1,612\.44, check or transfer EFT 55\. They gave no reference number\./.test(await main()) && /Send the claim again/.test(await main()));
  const paid = p.locator('li.box', { hasText: 'EFT 55' }); await paid.getByRole('button', { name: /^Done/ }).click(); await p.getByLabel('What was done').fill('Found it'); await p.locator('dialog .go').click(); await p.waitForTimeout(400); ok('done', await paid.count() === 0);

  /* ---- lists and numbers ---- */
  await go('#/calls'); await check(p, 'Calls'); ok('every call is there', await p.locator('main tbody tr').count() === 17, await p.locator('main tbody tr').count()); await p.getByLabel('Who').selectOption('lawyer'); await btn('Show').click(); await p.waitForTimeout(400); ok('only lawyers', await p.locator('main tbody tr').count() === 2);
  await p.locator('main tbody tr', { hasText: 'Marsh' }).last().getByRole('link').click(); await p.waitForTimeout(400); ok('a call that has ended', /They send a signed permission/.test(await main())); await btn('Add a note').click(); await p.locator('dialog textarea').fill('It came by mail'); await btn('Add it').click(); await p.waitForTimeout(400); ok('a note below it', /Tess Tester\s+It came by mail/.test(await main())); await check(p, 'A call that has ended');
  await go('#/numbers'); await check(p, 'Numbers'); ok('numbers', /calls came in/.test(await main()) && /Why this bill/.test(await main())); await p.getByRole('link', { name: '7 days' }).click(); await p.waitForTimeout(300); ok('fewer days', /current/.test(await p.locator('a.btn.go').evaluate(a => a.outerHTML)) && await p.locator('a.btn.go').innerText() === '7 days');
  await go('#/call/CALL-NOTHERE'); ok('a call that is not there', /There is no such call/.test(await main())); await go('#/nothing'); ok('an odd address leads to the first page', await title() === 'Today');

  /* ---- other people and other screens ---- */
  const two = await open(); await two.goto(at + '/#/insurer/T0001'); await two.waitForSelector('.claim'); await two.getByLabel('Your name').fill('Bo'); await two.getByLabel('Your name').press('Tab'); await two.getByRole('button', { name: 'Start the call' }).click(); await two.waitForSelector('text=You are on the phone');
  await go('#/insurer/T0001'); ok('one sees that another is on the phone', /Bo is on the phone with them/.test(await main()) && await btn('Start the call').count() === 0 && await btn(/^They paid it/).count() === 0); await go('#/insurers'); ok('on the list too', /Bo is on the phone with them/.test(await main()));
  for (const [name, opts] of [['phone', { viewport: { width: 375, height: 740 }, hasTouch: true }], ['dark', { colorScheme: 'dark' }], ['large letters', { viewport: { width: 640, height: 430 } }]]) {
    const q = await open(opts); await q.goto(at + '/'); await q.waitForSelector('.facts'); await check(q, name + ', today'); await q.getByLabel('Your name').fill('T'); await q.getByLabel('Your name').press('Tab'); await q.getByRole('button', { name: 'Somebody is calling' }).click(); await check(q, name + ', a new call'); await q.getByRole('button', { name: 'Start the call' }).click(); await q.waitForSelector('.desk');
    await q.getByLabel('The patient\'s name').fill('Beatrice Galindo'); await q.getByLabel('Birth date').fill('4/9/1951'); await q.getByRole('button', { name: 'Look up' }).click(); await q.getByRole('button', { name: /^This one/ }).click(); await q.getByLabel('Ask').selectOption('zip'); await q.getByLabel('They say').fill('77089'); await q.getByRole('button', { name: 'Compare' }).click(); await q.waitForSelector('.may.yes'); await check(q, name + ', a bill told');
    for (const [h, n] of [['#/insurer/T0004', 'an insurer'], ['#/calls', 'calls'], ['#/numbers', 'numbers']]) { await go(h, q); await check(q, `${name}, ${n}`); } await q.context().close();
  }
  const skip = await open(); await skip.goto(at + '/'); await skip.waitForSelector('.facts'); await skip.evaluate(() => { document.activeElement.blur(); scrollTo(0, 0); }); await skip.keyboard.press('Tab'); await skip.evaluate(() => document.querySelector('.skip').focus()); await skip.keyboard.press('Enter'); await skip.waitForTimeout(300); ok('the skip link leads to the page and does not leave it', await skip.evaluate(() => document.activeElement.id === 'main') && await title(skip) === 'Today');
  ok('nothing about a patient stays in the browser', await p.evaluate(() => Object.keys(localStorage).join() === 'calls-by' && document.cookie === ''));
  ok('no script broke', errors.length === 0, errors);
  await browser.close(); console.log(`\n${count - bad} of ${count} passed`); server.kill(); fs.rmSync(tmp, { recursive: true, force: true }); process.exit(bad ? 1 : 0);
})().catch(e => { console.error(e); server?.kill(); process.exit(1); });
