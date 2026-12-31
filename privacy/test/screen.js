/* Uses the real screen in a real browser, over a freshly filled database.
     DATABASE_URL=postgres://.../something_test node test/screen.js
   The database's schema "privacy" is dropped first. Needs Go, psql and Playwright with
   Chromium. AXE=path/to/axe.min.js adds an outside accessibility check. SHOTS=1 saves pictures. */
const { chromium } = (() => { for (const p of ['playwright', '/opt/npm-tools/node_modules/playwright']) try { return require(p); } catch { /* try the next */ } throw new Error('Install playwright first.'); })();
const { spawn, execFileSync } = require('child_process'), fs = require('fs'), os = require('os'), path = require('path');
const root = path.join(__dirname, '..'), tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'privacy-')), at = 'http://127.0.0.1:8371', db = process.env.DATABASE_URL, shots = path.join(root, 'shots');
if (!/test$/.test(db ?? '')) throw new Error('Name a database that ends in test.');
let bad = 0, count = 0, server; const ok = (name, good, more = '') => { count++; if (!good) bad++; console.log(`${good ? 'ok  ' : 'FAIL'} ${name}${good ? '' : '  ' + String(typeof more === 'string' ? more : JSON.stringify(more)).slice(0, 500)}`); };
(async () => {
  const bin = path.join(tmp, 'privacy'), env = { ...process.env, DATABASE_URL: db }; delete env.LM_ACCESS_KEYS;
  execFileSync('go', ['build', '-o', bin, '.'], { cwd: root }); execFileSync('psql', [db, '-qc', 'DROP SCHEMA IF EXISTS privacy CASCADE'], { stdio: 'ignore' }); execFileSync(bin, ['demo'], { env });
  const s = spawn(bin, ['serve', '-addr', '127.0.0.1:8371'], { env, stdio: 'inherit' }); server = s; for (let i = 0; i < 100; i++) { try { if ((await fetch(at + '/healthz')).ok) break; } catch { /* not yet */ } await new Promise(r => setTimeout(r, 100)); }
  const browser = await chromium.launch(), errors = [], axe = process.env.AXE && fs.readFileSync(process.env.AXE, 'utf8');
  const open = async opts => { const p = await (await browser.newContext({ viewport: { width: 1280, height: 860 }, ...opts })).newPage(); p.on('pageerror', e => errors.push(String(e))); p.on('console', m => m.type() === 'error' && !/status of 4/.test(m.text()) && errors.push(m.text())); return p; };
  const p = await open(), title = () => p.innerText('h1'), go = async h => { await p.evaluate(x => { location.hash = x; }, h); await p.waitForTimeout(350); };
  const check = async (q, where) => {
    if (axe) { const c = await q.context().newCDPSession(q); await c.send('Page.setBypassCSP', { enabled: true }); await c.send('Runtime.evaluate', { expression: axe }); const v = await q.evaluate(() => window.axe.run(document, { runOnly: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'] }).then(r => r.violations.map(v => v.id + ' ' + v.nodes[0].html.slice(0, 140)))); ok(where + ': the outside accessibility check finds nothing', !v.length, v); }
    ok(where + ': nothing scrolls sideways', await q.evaluate(() => document.scrollingElement.scrollWidth <= document.scrollingElement.clientWidth + 1));
    if (process.env.SHOTS) { fs.mkdirSync(shots, { recursive: true }); await q.screenshot({ path: path.join(shots, where.replace(/\W+/g, '-') + '.png'), fullPage: true }); }
  };
  /* Opens a form, fills it by its labels and sends it. */
  const form = async (button, fields, send) => { await p.getByRole('button', { name: button, exact: typeof button === 'string' }).first().click(); const d = p.locator('dialog'); await d.locator('form').waitFor(); for (const [label, v] of fields) { const i = d.getByLabel(label); if (typeof v === 'boolean') await i.setChecked(v); else if (await i.evaluate(e => e.tagName) === 'SELECT') await i.selectOption(v); else await i.fill(v); } if (send !== false) { await d.locator('button.go').click(); await p.waitForTimeout(450); } };
  const shut = () => p.locator('dialog').evaluate(d => !d.open), wrong = () => p.innerText('dialog .err');

  await p.goto(at + '/'); await p.waitForSelector('.work button'); await p.getByLabel('Agency').selectOption('BAY'); await p.waitForTimeout(400);
  ok('the first page says how much there is to do', /^\d+ things to do, \d+ late$/.test(await title()), await title());
  ok('the latest comes first', /late/.test(await p.innerText('.work button')), await p.innerText('.work button')); await check(p, 'To do');
  await form('Take a request', [], false); await p.locator('dialog button.go').click(); ok('the browser itself asks for what is missing', !await shut()); await p.keyboard.press('Escape'); ok('Escape closes a form', await shut());
  await form('Take a request', [['The patient\'s name', 'Nora Newcomer'], ['Birth date', '1970-05-06']]); ok('without a name of one\'s own nothing is saved', /Write your name/.test(await wrong())); await p.keyboard.press('Escape');
  await p.getByLabel('Your name').fill('Tess Tester'); await p.getByLabel('Your name').press('Tab');

  /* ---- a request, start to end ---- */
  await form('Take a request', [['What do they want?', 'copy'], ['The patient\'s name', 'Nora Newcomer'], ['Birth date', '1970-05-06'], ['In their words', '<img src=x onerror=alert(1)>']]);
  ok('a new request opens its page', /A copy of the record: Nora Newcomer/.test(await title()), await title()); ok('what a patient writes stays text', await p.locator('main img').count() === 0 && /<img src=x/.test(await p.innerText('main'))); await check(p, 'A request');
  ok('both the federal and the Texas day are there', /164\.524/.test(await p.innerText('main')) && /181\.102/.test(await p.innerText('main')));
  await p.getByRole('button', { name: /181\.102/ }).click(); ok('a rule says where it is from and how it was checked', /How it was checked/.test(await p.innerText('dialog')) && await p.locator('dialog a').getAttribute('href') !== null); await check(p, 'A rule'); await p.keyboard.press('Escape');
  await form('We checked who is asking', [['How', 'Called the number on file']]); ok('the check is in the history, with who did it', /Called the number on file/.test(await p.innerText('.log')) && /Tess Tester/.test(await p.innerText('.log')));
  await form('We need more time', [['Why, for the letter', 'The record is in storage'], ['Until when', '2099-01-01']]); ok('too much more time is refused, with the longest day in words', /no later than [A-Z][a-z]{2} \d+, \d{4}/.test(await wrong()), await wrong()); await p.keyboard.press('Escape');
  await form('Refuse', [['The reason. The rule allows no others.', 'danger']], false); ok('a refusal for danger asks for the professional', await p.getByLabel('The licensed professional who decided it').isVisible()); await p.getByLabel('The reason. The rule allows no others.').selectOption('for_a_case'); ok('and others do not', !await p.getByLabel('The licensed professional who decided it').isVisible()); await check(p, 'A form'); await p.keyboard.press('Escape');
  await form('We gave them the copy', []); ok('it is done', /Done/.test(await p.innerText('main .row.apart')), await p.innerText('main .row.apart'));
  await p.getByRole('button', { name: 'The answer', exact: true }).click(); await p.waitForSelector('.letter'); ok('nothing stray stands above it', !/^\d+$/m.test(await p.innerText('dialog'))); ok('the letter is ready', /Dear Nora Newcomer/.test(await p.innerText('.letter')) && /Bayline/.test(await p.innerText('.letter'))); await check(p, 'A letter');
  await p.emulateMedia({ media: 'print' }); ok('on paper there is only the letter', !await p.locator('header').isVisible() && await p.locator('.letter').isVisible() && !await p.getByRole('button', { name: 'Print' }).isVisible()); await p.emulateMedia({ media: null }); await p.keyboard.press('Escape');

  await go('requests'); await check(p, 'Requests'); ok('every kind of request is there', await p.locator('main tbody tr').count() === 10, await p.locator('main tbody tr').count());
  await p.getByRole('link', { name: 'Ray Madeup' }).click(); await p.waitForTimeout(350); ok('a limit that has to be agreed to says so', /Agree to it/.test(await p.innerText('.do'))); await form('We do not agree', [['In your words, for the letter', 'No']]); ok('and cannot be refused', /has to be agreed to/.test(await wrong())); await p.keyboard.press('Escape');
  await go('requests'); await p.locator('main tbody tr', { hasText: 'A list of who got' }).getByRole('link').click(); await p.waitForTimeout(350); await p.getByRole('button', { name: 'The list', exact: true }).click(); await p.waitForSelector('.letter'); const l = await p.innerText('.letter'); ok('a patient\'s list shows the court and not the payer', /District court/.test(l) && /Subpoena/.test(l) && !/Gulf Plan/.test(l), l); await p.keyboard.press('Escape');

  /* ---- sent ---- */
  await go('sent'); await check(p, 'Sent out'); const before = await p.locator('main tbody tr').count(), trip = (await p.locator('main tbody tr').first().locator('.small').first().innerText());
  await form('Write one down', [['Trip', 'NO-SUCH'], ['Who got it', 'Sheriff'], ['What went out', 'Run report'], [/^Why(?! it)/, 'A crash']]); ok('a trip there is not is refused', /no trip/.test(await wrong())); await p.getByLabel('Trip').fill(trip); await p.getByLabel('Why it was allowed').selectOption('police'); await p.locator('dialog button.go').click(); await p.waitForTimeout(450); ok('one is written down', await p.locator('main tbody tr').count() === before + 1, before);
  await p.getByRole('button', { name: /^Strike the line/ }).first().click(); await p.getByLabel('Why it is wrong').fill('Typed twice'); await p.locator('dialog button.go').click(); await p.waitForTimeout(450); ok('struck, and still readable', /Struck: Typed twice/.test(await p.innerText('tbody')));
  await form('An official asks us to wait', [['The patient\'s name', 'Pat Madeup'], ['Birth date', '1938-02-11'], [/^The office/, 'District court (made up)'], [/^The official/, 'Judge Example']]); ok('a wait by word is kept for 30 days', /by word/.test(await p.innerText('main')));

  /* ---- papers ---- */
  await go('papers'); await check(p, 'Papers'); ok('nothing is chosen for destruction by itself', await p.locator('main tbody input:checked').count() === 0 && await p.getByRole('button', { name: 'Make a lot' }).isDisabled());
  const ready = await p.locator('main tbody input').count(); await p.locator('main tbody input').first().check(); await p.locator('main tbody input').nth(1).check(); await form('Make a lot of 2', []); ok('two are in a lot, and off the list', await p.locator('main tbody input').count() === ready - 2 && /Waits for a second person/.test(await p.innerText('main')));
  await form('Approve', []); ok('one person cannot do both', /Someone else/.test(await wrong())); await p.keyboard.press('Escape'); await p.getByLabel('Your name').fill('Otto Other'); await p.getByLabel('Your name').press('Tab'); await form('Approve', []); await form('They were destroyed', [['How, and by whom', 'Shredded by Example Shredding'], ['The number of the certificate', 'C-1']]); ok('with proof they are gone', /Proof: C-1/.test(await p.innerText('main')), await p.innerText('main'));
  await form('Hold papers', [[/^Why/, 'A new lawsuit']]); ok('a hold on everything stops it all', /^0/.test(await p.locator('.facts div').nth(1).innerText()), await p.locator('.facts div').nth(1).innerText());
  await p.getByRole('button', { name: /^End it ?: A new lawsuit/ }).click(); await p.getByLabel('Why it is over').fill('Settled'); await p.locator('dialog button.go').click(); await p.waitForTimeout(450); ok('and its end frees them', !/^0/.test(await p.locator('.facts div').nth(1).innerText()));

  /* ---- a breach ---- */
  await go('breaches'); await check(p, 'Breaches'); await form('Something went where it should not', [['A short name for it', 'Lost tablet'], ['What happened', 'A tablet was lost.'], ['It was on a computer, a phone or a drive', true]]); ok('a breach opens its page', /Lost tablet/.test(await title()));
  await form('Add people', [[/^One person on each line/, 'Pat Madeup; 1938-02-11; TX; 1 Example Road; name, diagnosis\nKim Example; 1960-01-02; OK; 2 Example Road; name']]); ok('two people are added', /2 people/.test(await p.innerText('main')));
  await form('Decide whether it is a breach', [['The decision', 'low_chance']], false); ok('a low chance needs four answers', await p.locator('dialog textarea[required]:not([disabled])').count() === 4); await p.getByLabel('The decision').selectOption('breach'); await p.locator('dialog button.go').click(); await p.waitForTimeout(450);
  ok('now it says what the letter lacks, and that Oklahoma has its own law', /letter still needs/.test(await p.innerText('main')) && /in OK/.test(await p.innerText('main'))); await check(p, 'A breach');
  await form('Someone was told', [['Who', 'people'], [/^The proof/, 'Mailing 1']]); ok('a letter without its parts cannot have been sent', /not complete/.test(await wrong())); await p.keyboard.press('Escape');
  await form('Change the words', [['What they can do to protect themselves', 'Read your statements.'], ['What we do about it', 'Tablets lock themselves now.'], [/^Where they can ask/, '555-010-0100']]); await p.getByRole('button', { name: 'Letter to Kim Example' }).click(); await p.waitForSelector('.letter'); ok('the letter has all five parts', await p.evaluate(() => ['What happened:', 'What information it was:', 'What you can do:', 'What we are doing:', 'Where you can ask:'].every(x => document.querySelector('.letter').innerText.includes(x)))); await p.keyboard.press('Escape');
  await form('Close it', []); ok('it cannot be closed with work left', /Still to do by [A-Z]/.test(await wrong()), await wrong()); await p.keyboard.press('Escape');

  /* ---- settings, sizes, keyboard ---- */
  await go('settings'); await check(p, 'Settings'); ok('rules nobody read are marked', await p.locator('td .late').count() >= 6);
  await p.getByLabel('Agency').selectOption('AGY-CEDAR'); await p.waitForTimeout(400); ok('the other agency has no rule yet', /Not set\. Nothing may be destroyed/.test(await p.innerText('main'))); await p.reload(); await p.waitForTimeout(600); ok('the choice is remembered', await p.getByLabel('Agency').inputValue() === 'AGY-CEDAR');
  await p.getByLabel('Agency').selectOption('BAY'); await go('work'); ok('a new page takes the focus', await p.evaluate(() => document.activeElement.id === 'main')); await p.keyboard.press('Tab'); await p.keyboard.press('Enter'); await p.waitForTimeout(400); ok('work opens with the keyboard alone', /^#(request|breach)\//.test(await p.evaluate(() => location.hash)), await p.evaluate(() => location.hash));
  for (const [name, opts] of [['dark', { colorScheme: 'dark' }], ['phone', { viewport: { width: 360, height: 740 } }]]) { const q = await open(opts); for (const h of ['work', 'requests', 'papers', 'settings']) { await q.goto(at + '/#' + h); await q.waitForTimeout(500); if (h === 'work') { await q.getByLabel('Agency').selectOption('BAY'); await q.waitForTimeout(400); } await check(q, name + ' ' + h); } }
  ok('no errors in the browser', !errors.length, errors.slice(0, 4));
  { const k = await open(); await k.goto(at + '/#sent'); await k.waitForSelector('main h1'); await k.waitForTimeout(400); const was = await k.innerText('h1'); await k.keyboard.press('Tab'); await k.keyboard.press('Enter'); await k.waitForTimeout(400); ok('the link that skips to the page stays on the page', await k.innerText('h1') === was && await k.evaluate(() => document.activeElement.id) === 'main', await k.innerText('h1')); }
  await browser.close(); s.kill(); console.log(`\n${count - bad} of ${count} passed`); process.exit(bad ? 1 : 0);
})().catch(e => { server?.kill(); console.error(e); process.exit(1); });
