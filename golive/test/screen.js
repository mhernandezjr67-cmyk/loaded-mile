/* Uses the real screen in a real browser, over the made-up parts in testdata and a fresh database.
     DATABASE_URL=postgres://.../something_test node test/screen.js
   The database's schema "golive" is dropped first. Needs Go, psql and Playwright with
   Chromium. AXE=path/to/axe.min.js adds an outside accessibility check. SHOTS=1 saves pictures. */
const { chromium } = (() => { for (const p of ['playwright', '/opt/npm-tools/node_modules/playwright']) try { return require(p); } catch { /* try the next */ } throw new Error('Install playwright first.'); })();
const { spawn, execFileSync } = require('child_process'), fs = require('fs'), os = require('os'), path = require('path');
const root = path.join(__dirname, '..'), tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'golive-')), at = 'http://127.0.0.1:8421', db = process.env.DATABASE_URL, shots = path.join(tmp, 'shots');
if (!/test$/.test(db ?? '')) throw new Error('Name a database that ends in test.');
let bad = 0, count = 0, server; const ok = (name, good, more = '') => { count++; if (!good) bad++; console.log(`${good ? 'ok  ' : 'FAIL'} ${name}${good ? '' : '  ' + String(typeof more === 'string' ? more : JSON.stringify(more)).slice(0, 600)}`); };
(async () => {
  const bin = path.join(tmp, 'golive'), env = { ...process.env, DATABASE_URL: db }; delete env.LM_ACCESS_KEYS;
  const parts = path.join(tmp, 'parts'); fs.cpSync(path.join(root, 'testdata/parts'), parts, { recursive: true });
  const reword = (part, a, b) => { const f = path.join(parts, part, 'README.md'), t = fs.readFileSync(f, 'utf8'); if (!t.includes(a)) throw new Error(part + ' does not say ' + a); fs.writeFileSync(f, t.replace(a, b)); };
  reword('beta', '- Letters are not', '- <img src=x onerror=alert(1)> is **not here yet**, see [a site](javascript:alert(1)).\n- Letters are not');
  execFileSync('go', ['build', '-o', bin, '.'], { cwd: root }); execFileSync('psql', [db, '-qc', 'DROP SCHEMA IF EXISTS golive CASCADE'], { stdio: 'ignore' });
  server = spawn(bin, ['serve', '-addr', '127.0.0.1:8421', '-root', parts], { env, stdio: 'inherit' }); for (let i = 0; i < 100; i++) { try { if ((await fetch(at + '/healthz')).ok) break; } catch { /* not yet */ } await new Promise(r => setTimeout(r, 100)); }
  const browser = await chromium.launch(), errors = [], axe = process.env.AXE && fs.readFileSync(process.env.AXE, 'utf8');
  const open = async opts => { const c = await browser.newContext({ viewport: { width: 1280, height: 860 }, ...opts }); await c.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: at }); const p = await c.newPage(); p.on('pageerror', e => errors.push(String(e))); p.on('console', m => m.type() === 'error' && !/status of 4/.test(m.text()) && errors.push(m.text())); p.on('dialog', d => { errors.push('a script ran: ' + d.message()); d.dismiss(); }); return p; };
  const p = await open(), title = () => p.innerText('h1'), main = () => p.innerText('main'), go = async h => { await p.evaluate(x => { location.hash = x; }, h); await p.waitForTimeout(300); };
  const check = async (q, where) => {
    if (axe) { const c = await q.context().newCDPSession(q); await c.send('Page.setBypassCSP', { enabled: true }); await c.send('Runtime.evaluate', { expression: axe }); const v = await q.evaluate(() => window.axe.run(document, { runOnly: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'] }).then(r => r.violations.map(v => v.id + ' ' + v.nodes[0].html.slice(0, 140)))); ok(where + ': the outside accessibility check finds nothing', !v.length, v); }
    ok(where + ': nothing scrolls sideways', await q.evaluate(() => document.scrollingElement.scrollWidth <= document.scrollingElement.clientWidth + 1));
    if (process.env.SHOTS) { fs.mkdirSync(shots, { recursive: true }); await q.screenshot({ path: path.join(shots, where.replace(/\W+/g, '-') + '.png'), fullPage: true }); }
  };
  const fill = async fields => { const d = p.locator('dialog'); await d.locator('form').waitFor(); for (const [label, v] of fields) { const i = d.getByLabel(label); if (await i.evaluate(e => e.tagName) === 'SELECT') await i.selectOption(v); else await i.fill(v); } };
  const send = async () => { await p.locator('dialog button.go').click(); await p.waitForTimeout(450); };
  const shut = () => p.locator('dialog').evaluate(d => !d.open), wrong = () => p.innerText('dialog .err'), card = t => p.locator('article.point', { hasText: t }), press = async (t, name) => { await card(t).getByRole('button', { name }).click(); };
  const said = () => p.innerText('#say');

  /* ---- the first page ---- */
  await p.goto(at + '/'); await p.waitForSelector('main table');
  ok('the first page says how much is open', await title() === '7 points to settle before the first real patient', await title());
  ok('its four numbers', (await p.locator('.facts b').allInnerTexts()).join() === '7,0,0,4', await p.locator('.facts b').allInnerTexts());
  ok('and what comes next', (await p.locator('.next li').count()) === 7 && /Ask: Health care lawyer, 1 question/.test(await main()), await p.innerText('.next'));
  ok('a part that names nothing is named', /1 part names nothing/.test(await main()) && /Quiet/.test(await main()));
  await check(p, 'Overview');

  /* ---- whom to ask ---- */
  await p.getByRole('link', { name: 'Health care lawyer', exact: true }).click(); await p.waitForTimeout(300);
  ok('a link opens the person', await title() === 'Health care lawyer'); ok('and the page has the keyboard', await p.evaluate(() => document.activeElement.id === 'main'));
  ok('bold and links are shown', await card('legal advice').locator('p b').count() === 1 && await card('legal advice').locator('a[href="https://example.org/rule"]').count() === 1);
  await press('legal advice', /^Write the answer/); await fill([['What is right', 'x'], ['Who said so', 'Lee'], ['Where it can be read again', 'Mail'], ['What does the program do today?', 'yes']]); await send();
  ok('without a name of one\'s own nothing is saved', !await shut() && /Write your name/.test(await wrong())); await p.keyboard.press('Escape'); ok('Escape closes a form', await shut());
  await p.getByLabel('Your name').fill('Tess Tester'); await p.getByLabel('Your name').press('Tab');
  await p.getByRole('button', { name: 'Whom we ask' }).click(); await fill([['Name', 'Lee Stone'], ['Telephone or mail', '555-0100']]); await send(); ok('whom we ask is written down', /Lee Stone, 555-0100/.test(await main()), await main());
  await press('legal advice', /^Somebody was asked/); ok('the form knows whom', await p.getByLabel('Who was asked').inputValue() === 'Lee Stone'); await check(p, 'A form'); await send();
  ok('the card says that they were asked', /Lee Stone was asked on/.test(await card('legal advice').innerText()) && /Ask again on/.test(await card('legal advice').innerText()));
  await press('legal advice', /^Write the answer/); await p.locator('dialog button.go').click(); await p.waitForTimeout(150); ok('an answer needs words and a proof', !await shut());
  await fill([['What is right', 'Four years, <b>not</b> five.'], ['Where it can be read again', 'Mail of May 3'], ['What does the program do today?', 'no']]); await send(); ok('a wrong program stays open', /Saved. It stays open/.test(await said()) && /The program has to change/.test(await card('legal advice').innerText()), await said());
  ok('what somebody writes stays text', /<b>not<\/b>/.test(await card('legal advice').innerText())); await check(p, 'A person');
  await press('legal advice', /^It was changed/); ok('the form shows the answer', /The answer was: Four years/.test(await p.innerText('dialog'))); await fill([['What was changed', 'Now it is four.']]); await send(); ok('nothing is open for the lawyer', /Nothing is open/.test(await main()));
  await p.getByText('Settled: 1').click(); ok('the settled one can be opened', /Now it is four/.test(await card('legal advice').innerText()));

  /* ---- answers ---- */
  await go('#answers'); ok('the answer is on its page, with its proof', /Mail of May 3/.test(await main()) && /Settled: 1/.test(await main())); await check(p, 'Answers');
  reword('beta', 'should read [the rule](https://example.org/rule) first.', 'should read [the rule](https://example.org/rule) twice.');
  await go('#start'); await p.getByRole('button', { name: 'Read them again' }).click(); await p.waitForTimeout(500); ok('new words bring it back', /Read again: 1 answer of Health care lawyer/.test(await main()), await main());
  await go('#answers'); await press('legal advice', /^The answer still holds/); await p.waitForTimeout(450); ok('one press keeps the answer', /Settled: 1/.test(await main()) && !/Read again: 1/.test(await main()), await main());

  /* ---- one point ---- */
  await card('legal advice').getByRole('link', { name: /^Everything about it/ }).click(); await p.waitForTimeout(350); const one = await main();
  ok('one point shows all that happened, the last first', /The words changed, and the answer still holds[\s\S]*Changed on[\s\S]*Lee Stone answered on[\s\S]*Lee Stone was asked on/.test(one) && /What the part said before/.test(one) && /twice/.test(one) && /first/.test(one), one);
  await p.getByRole('button', { name: /^Add a remark/ }).click(); await fill([['The remark', 'Ask her about 2028.']]); await send(); ok('a remark is added', /Ask her about 2028/.test(await main())); await check(p, 'One point');
  await p.getByRole('button', { name: /^Open it again/ }).click(); await fill([['Why', 'A new law.']]); await send(); ok('it can be opened again', /Not asked yet/.test(await card('legal advice').innerText()));

  /* ---- moving, building, deciding, accepting ---- */
  await go('#ask/build'); ok('what is built has its own button, and nobody is asked', await card('Letters are not').getByRole('button', { name: /^It was built/ }).count() === 1 && await card('Letters are not').getByRole('button', { name: /asked/ }).count() === 0);
  ok('a foreign text runs nothing', await p.locator('main img').count() === 0 && await p.locator('main a[href^="javascript"]').count() === 0 && /<img src=x/.test(await main()));
  await press('Letters are not', /^Someone else, or later/); await fill([['Who can answer it', 'owner'], ['When', 'yes']]); await send(); await go('#ask/owner'); ok('a point moves to somebody else', /Before the first real patient: 2/.test(await main()), await main());
  await press('Letters are not', /^It can stay so/); await fill([['Why', 'We post them by hand.']]); await send(); ok('and can be accepted', /Settled: 1/.test(await main()));
  ok('the owner decides', await card('The disk has to be').getByRole('button', { name: /^Decide/ }).count() === 1);

  /* ---- a question of our own, and the sheet ---- */
  await go('#start'); await p.getByRole('button', { name: 'Add a question of our own' }).click(); await fill([['What has to be found out', 'May we keep the photos?'], ['What we do until somebody knows', 'We keep them.']]); await send();
  await go('#sheet/lawyer'); const sheet = await main(); ok('the sheet asks both questions, with numbers', /Lee Stone/.test(sheet) && /May we keep the photos/.test(sheet) && /Until we know: We keep them/.test(sheet) && /are 2 points/.test(sheet) && await p.locator('.sheet ol').nth(1).getAttribute('start') === '2', sheet); await check(p, 'A sheet');
  await p.getByRole('button', { name: 'Copy as text' }).click(); await p.waitForTimeout(200); const copied = await p.evaluate(() => navigator.clipboard.readText()); ok('it can be copied for a mail', /^Questions about/.test(copied) && /2\. May we keep the photos\?/.test(copied), copied);
  await go('#sheet/owner'); const few = await p.locator('.sheet li').count(); await p.getByLabel('Also what can wait').check(); await p.waitForTimeout(350); ok('what can wait is added when wanted', await p.locator('.sheet li').count() > few);
  await p.emulateMedia({ media: 'print' }); await p.evaluate(() => document.body.classList.add('binder')); ok('on paper there are only the questions', !await p.locator('header').isVisible() && await p.locator('.sheet').first().isVisible() && !await p.getByRole('button', { name: 'Print' }).isVisible()); await p.emulateMedia({ media: null }); await p.evaluate(() => document.body.classList.remove('binder'));

  /* ---- everything ---- */
  await go('#all'); const all = async () => Number((await p.innerText('main h2')).split(' ')[0]); const n = await all(); await p.getByLabel('Find').fill('contractor medicare'); ok('words find a point', await all() === 1 && n > 5, await main()); await p.getByLabel('Find').fill('');
  await p.getByLabel(/^Part/).selectOption('gamma'); ok('a part can be picked', await all() === 2); await p.getByLabel('Which').selectOption('done'); ok('or what is settled', await all() === 0); await p.getByLabel(/^Part/).selectOption(''); ok('of every part', await all() === 1); await check(p, 'Every point');
  await go('#part/beta'); ok('a part has a page', await title() === 'Beta' && /The second part/.test(await main())); await go('#ask/know'); ok('what is good to know has one, too', /Whoever trains/.test(await main()));

  /* ---- two people at once ---- */
  await go('#ask/medicare'); const q = await open(); await q.goto(at + '/#ask/medicare'); await q.waitForSelector('article.point'); await q.getByLabel('Your name').fill('Bo'); await q.getByLabel('Your name').press('Tab');
  await q.locator('article.point').first().getByRole('button', { name: /^It can stay so/ }).click(); await q.getByLabel('Why').fill('Bo says so.'); await q.locator('dialog button.go').click(); await q.waitForTimeout(400);
  await p.locator('article.point').first().getByRole('button', { name: /^It can stay so/ }).click(); await fill([['Why', 'Me, too.']]); await send(); ok('the second of two people is told', !await shut() && /Somebody else has written/.test(await wrong())); await p.keyboard.press('Escape');

  /* ---- all at once ---- */
  await go('#ask/coder'); await go('#ask/lawyer'); await p.getByRole('button', { name: 'All 2 were asked' }).click(); await send(); ok('a whole sheet can be marked as asked', (await main()).match(/Lee Stone was asked on/g)?.length === 2, await main());

  /* ---- keyboard, phone, dark ---- */
  await go('#start'); await p.reload(); await p.waitForSelector('main table'); await p.keyboard.press('Tab'); await p.keyboard.press('Enter'); ok('the first key press skips to the page', await p.evaluate(() => document.activeElement.id === 'main' && !location.hash.includes('main')));
  ok('the name is remembered', await p.getByLabel('Your name').inputValue() === 'Tess Tester');
  const phone = await open({ viewport: { width: 375, height: 740 } }); for (const h of ['start', 'ask/lawyer', 'all', 'sheet/lawyer']) { await phone.goto(`${at}/#${h}`); await phone.waitForTimeout(400); await check(phone, 'Phone ' + h); }
  const dark = await open({ colorScheme: 'dark' }); for (const h of ['start', 'answers', 'ask/coder']) { await dark.goto(`${at}/#${h}`); await dark.waitForTimeout(400); await check(dark, 'Dark ' + h); }
  ok('no page made an error', !errors.length, errors);
  await browser.close(); server.kill('SIGINT'); await new Promise(r => server.on('exit', r));
  if (process.env.SHOTS) console.log('pictures in ' + shots); else fs.rmSync(tmp, { recursive: true, force: true });
  console.log(`${count - bad} of ${count} good`); process.exit(bad ? 1 : 0);
})().catch(e => { console.error(e); server?.kill(); process.exit(1); });
