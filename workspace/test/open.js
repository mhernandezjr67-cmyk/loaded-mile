/* Opens the real server in a real browser and uses every screen and every key.
   Run from the workspace folder:  go build -o workspace . && node test/open.js
   Needs Playwright with Chromium. Set TRIPS to try another size, SHOTS=1 for pictures. */
const { chromium, firefox } = (() => { for (const p of ['playwright', '/opt/npm-tools/node_modules/playwright']) try { return require(p); } catch { /* try the next */ } throw new Error('Install playwright first.'); })();
const { spawn } = require('child_process'), fs = require('fs'), os = require('os'), path = require('path');
const root = path.join(__dirname, '..'), port = 8791, url = `http://127.0.0.1:${port}/`, trips = +(process.env.TRIPS || 100000);
const state = fs.mkdtempSync(path.join(os.tmpdir(), 'ws-')), shots = path.join(__dirname, 'shots');
let bad = 0, count = 0, server;
const ok = (name, good, more = '') => { count++; if (!good) bad++; console.log(`${good ? 'ok  ' : 'FAIL'} ${name}${good ? '' : '  ' + (typeof more === 'string' ? more : JSON.stringify(more))}`); };
const start = async () => {
  server = spawn(process.env.WORKSPACE || path.join(root, 'workspace'), ['serve', '-addr', `127.0.0.1:${port}`, '-state', state, '-trips', String(trips)], { stdio: 'ignore' });
  for (let i = 0; i < 300; i++) { try { if ((await fetch(url + 'healthz')).ok) return; } catch { /* not yet */ } await new Promise(r => setTimeout(r, 100)); }
  throw new Error('The server did not start.');
};
const stop = () => new Promise(r => { server.on('exit', r); server.kill(); });

(async () => {
  const begun = Date.now();
  await start();
  const startMs = Date.now() - begun;
  const browser = await (process.env.BROWSER === 'firefox' ? firefox : chromium).launch(), ctx = await browser.newContext({ viewport: { width: 1366, height: 728 } });
  let page = await ctx.newPage();
  const errors = [];
  const listen = p => { p.on('console', m => { if (m.type() === 'error' && !/status of (4|5)\d\d/.test(m.text())) errors.push(m.text()); }); p.on('pageerror', e => errors.push(String(e))); };
  listen(page);
  const text = s => page.locator(s).first().innerText(), has = s => page.locator(s).count(), key = async k => { await page.keyboard.press(k); }, rest = (ms = 300) => page.waitForTimeout(ms);
  const active = () => page.evaluate(() => { const l = document.querySelector('.vl'), o = l && document.getElementById(l.getAttribute('aria-activedescendant')); return o && { name: o.getAttribute('aria-label') || o.textContent.replace(/\s+/g, ' ').trim(), at: +o.getAttribute('aria-posinset'), of: +o.getAttribute('aria-setsize'), chosen: o.getAttribute('aria-selected') }; });
  const said = () => page.evaluate(() => document.querySelector('#say').textContent), toast = () => text('#toast'), left = async () => (await active())?.of ?? 0;
  const get = p => page.evaluate(async p => (await fetch(p, { headers: { 'X-User-Id': 'msalinas' } })).json(), p);
  const inbox = async (q = '') => { await page.evaluate(q => { location.hash = '#/inbox?' + q; }, q); await rest(450); };
  const shot = async n => { if (process.env.SHOTS) { fs.mkdirSync(shots, { recursive: true }); await page.screenshot({ path: path.join(shots, n + '.png') }); } };
  /* Names, roles and contrast, read the way the browser gives them to a screen reader. */
  const check = async where => {
    const found = await page.evaluate(() => {
      const out = [], seen = e => { const r = e.getBoundingClientRect(), s = getComputedStyle(e); return r.width && r.height && s.visibility !== 'hidden' && !e.closest('[hidden]'); };
      const scope = document.querySelector('dialog[open]') ?? document;
      const name = e => (e.getAttribute('aria-label') || (e.getAttribute('aria-labelledby') || '').split(' ').map(i => document.getElementById(i)?.textContent).join('') || e.labels?.[0]?.textContent || e.textContent || e.title || '').trim();
      for (const e of scope.querySelectorAll('a,button,input,select,textarea,[role=listbox],[role=option],section[tabindex],[role=region],dialog')) if (seen(e) && !name(e)) out.push('no name: ' + e.outerHTML.slice(0, 90));
      const ids = {}; for (const e of document.querySelectorAll('[id]')) { if (ids[e.id]) out.push('id twice: ' + e.id); ids[e.id] = 1; }
      for (const e of document.querySelectorAll('[aria-labelledby],[aria-describedby],[aria-activedescendant]')) for (const a of ['aria-labelledby', 'aria-describedby', 'aria-activedescendant']) for (const i of (e.getAttribute(a) || '').split(' ').filter(Boolean)) if (!document.getElementById(i) && e.id !== 'dlg') out.push(a + ' points nowhere: ' + i);
      if (scope === document && document.querySelectorAll('h1').length !== 1) out.push('not one h1');
      const c = document.createElement('canvas').getContext('2d', { willReadFrequently: true });
      const rgb = v => { c.clearRect(0, 0, 1, 1); c.fillStyle = v; c.fillRect(0, 0, 1, 1); return [...c.getImageData(0, 0, 1, 1).data]; }, lum = p => { const f = p.slice(0, 3).map(v => (v /= 255) <= .03928 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4); return .2126 * f[0] + .7152 * f[1] + .0722 * f[2]; };
      const walk = document.createTreeWalker(scope === document ? document.body : scope, NodeFilter.SHOW_TEXT), done = new Set();
      for (let n; (n = walk.nextNode());) {
        const e = n.parentElement; if (!n.data.trim() || done.has(e) || !seen(e) || e.closest('.sr,script,style,noscript,option,[disabled]')) continue; done.add(e);
        let b = e, bg; for (; b; b = b.parentElement) { bg = rgb(getComputedStyle(b).backgroundColor); if (bg[3] === 255) break; } if (!b) bg = rgb(getComputedStyle(document.body).backgroundColor);
        const s = getComputedStyle(e), a = lum(rgb(s.color)), z = lum(bg), r = (Math.max(a, z) + .05) / (Math.min(a, z) + .05), big = parseFloat(s.fontSize) >= 24 || parseFloat(s.fontSize) >= 18.6 && +s.fontWeight >= 700;
        if (r < (big ? 3 : 4.5)) out.push(`contrast ${r.toFixed(2)}: "${n.data.trim().slice(0, 40)}"`);
      }
      for (const e of scope.querySelectorAll('a,button,input,select')) { const r = e.getBoundingClientRect(); if (seen(e) && (r.height < 18 || r.width < 18)) out.push('too small to press: ' + e.outerHTML.slice(0, 80)); }
      const wide = document.scrollingElement; if (wide.scrollWidth > wide.clientWidth + 1) out.push('scrolls sideways');
      return out;
    });
    ok(`${where}: names, headings, contrast, sizes`, !found.length, found.slice(0, 8));
  };

  /* ---- the inbox ---- */
  await page.goto(url); await page.waitForSelector('.answers'); await rest();
  await shot('inbox');
  ok('opens on the inbox with a count', /\d+ items/.test(await text('#h1')), await text('#h1'));
  ok('the list has the focus', await page.evaluate(() => document.activeElement.id === 'list'));
  const a0 = await active();
  ok('the first item is active and says its place', a0.at === 1 && a0.of > 100, a0);
  ok('its name reads as one sentence', /\. .*\$[\d,]+\.\d\d\. .*(has it|have it)\./.test(a0.name), a0.name);
  ok('due soon comes first', /Due today/.test(a0.name), a0.name);
  ok('only the rows in view are on the page', await has('.opt') < 40);
  ok('every reason has quoted proof', await has('#sheet .proofs mark') > 0);
  ok('the rule has an official link', /^https:\/\/(www\.ecfr|www\.cms|www\.law)/.test(await page.locator('#sheet .rule a').getAttribute('href')));
  await check('inbox');

  await key('j'); await rest(100); ok('j goes down', (await active()).at === 2);
  await key('ArrowDown'); await rest(100); ok('arrow goes down', (await active()).at === 3);
  await key('k'); await key('ArrowUp'); await rest(100); ok('k and arrow go up', (await active()).at === 1);
  await key('End'); await rest(300); ok('End goes to the last', (await active()).at === a0.of && (await active()).name !== 'Loading', await active());
  await key('Home'); await key('PageDown'); await rest(200); ok('Page Down moves a page', (await active()).at > 4);
  await key('PageUp'); await rest(200); ok('Page Up comes back', (await active()).at === 1);

  /* answers and undo */
  const nameOf = async () => (await active()).name;
  let before = await left(), was = await nameOf();
  await rest(300); await key('Enter'); await rest();
  ok('Enter takes the first answer', await left() === before - 1 && await nameOf() !== was, await toast());
  ok('it says what was done and what is next', /left\. Now: /.test(await said()), await said());
  ok('the toast offers undo', await has('#toast [data-do=undo]') === 1);
  await key('u'); await rest();
  ok('u puts it back and goes to it', await left() === before && await nameOf() === was, await toast());
  await rest(300); await key('3'); await rest(); ok('a number gives that answer', await left() === before - 1, await toast());
  await key('Control+z'); await rest(); ok('Ctrl Z undoes too', await left() === before);
  await key('Enter'); await key('Enter'); await key('Enter'); await rest();
  ok('three quick presses answer one item, not three', await left() >= before - 1, await left());
  while (await left() < before) { await key('u'); await rest(); }

  /* an answer that needs typing */
  await inbox('kind=birth&owner=all'); before = await left(); await rest(300);
  await key('2'); await rest(100);
  ok('an answer that needs typing opens a field', await page.evaluate(() => document.activeElement.type === 'date' && !!document.activeElement.labels[0].textContent));
  await check('typed answer');
  await key('Escape'); ok('Escape closes it', !await has('.answers form'));
  await rest(300); await key('2'); await page.locator('.answers form input').fill('1951-04-09'); await key('Enter'); await rest();
  ok('the typed date is kept', /1951-04-09/.test(await toast()) && await left() === before - 1, await toast());
  await key('u'); await rest();

  /* choosing many */
  await inbox('kind=credit&owner=all'); before = await left();
  await key('x'); await rest(150); ok('x chooses one', (await active()).chosen === 'true' && /1 item chosen/.test(await text('#sheeth')));
  await key('j'); await key(' '); await rest(200); ok('Space chooses another', /2 items chosen/.test(await text('#sheeth')), await text('#sheeth'));
  await key('Shift+ArrowDown'); await rest(200); ok('Shift and arrow stretch the choice', /3 items chosen/.test(await text('#sheeth')), await text('#sheeth'));
  await shot('bulk'); await check('bulk');
  await key('Escape'); await rest(150); ok('Escape lets go', !await has('#picked:not([hidden])'));
  await key('a'); await rest(200); ok('a chooses the whole list', (await text('#sheeth')).startsWith(before + ' items'), await text('#sheeth'));
  await key('x'); await rest(200); ok('x takes one back out', (await text('#sheeth')).startsWith(before - 1 + ' items'), await text('#sheeth'));
  await key('1'); await rest(200); ok('a bulk answer asks first', await has('dialog[open] #yes') === 1);
  await key('Escape'); await rest(150); ok('Escape there changes nothing', await left() === before);
  await key('1'); await rest(200); await key('Enter'); await rest(500);
  ok('a bulk answer answers all of them', await left() === 1, await toast());
  await key('u'); await rest(500); ok('one undo takes it all back', await left() === before, await toast());
  await inbox('owner=all'); await key('s'); await rest(300);
  const kindN = parseInt(await text('#sheeth')); ok('s chooses all of one kind', kindN > 1 && kindN < await left() && await has('.answers') === 1, await text('#sheeth'));
  await key('Escape'); await key('Control+a'); await rest(300);
  ok('Ctrl A chooses all, and mixed kinds cannot share an answer', !await has('#sheet .answers') && /different kinds/.test(await text('#sheet')));
  await key('g'); await rest(150); await key('3'); await rest(150); ok('giving away many asks first', await has('dialog[open] #yes') === 1);
  before = await left(); await key('Enter'); await rest(700); ok('and then gives them away', /Gave \d+ items to K\. Pham/.test(await toast()) && await left() === before, await toast());
  await key('u'); await rest(700); ok('undo gives them all back', /Undid: Gave/.test(await toast()), await toast());

  /* give, park, note */
  await inbox('owner=all&queue=coding'); was = await nameOf(); await key('g'); await rest(150);
  await check('give dialog');
  await key('ArrowDown'); ok('arrows move in a menu', await page.evaluate(() => !!document.activeElement.dataset.pick));
  await key(/K\. Pham/.test(was) ? '2' : '3'); await rest(400); ok('g gives it to someone', /Gave it to (K\. Pham|D\. Reyes)/.test(await toast()) && /(K\. Pham|D\. Reyes) has it/.test(await nameOf()), [await toast(), await nameOf()]);
  await key('u'); await rest(); ok('undo gives it back', await nameOf() === was, [was, await nameOf()]);
  before = await left(); await key('p'); await rest(150); await key('2'); await rest(400);
  ok('p parks for a week', /Parked it until Jan 6, 2027/.test(await toast()) && await left() === before - 1, await toast());
  await inbox('owner=all&state=parked'); ok('parked ones have their own list', await left() === 1);
  await shot('parked'); await key('p'); await rest(400); ok('p brings it back', /Brought it back/.test(await toast()), await toast());
  await inbox('owner=all&queue=coding'); await key('p'); await rest(150); await key('5'); await rest(200);
  await page.locator('#typed').fill('2027-01-20'); await key('Enter'); await rest(400); ok('a chosen day works', /Jan 20, 2027/.test(await toast()), await toast());
  await key('u'); await rest();
  await key('n'); await rest(150); await check('note dialog'); await page.keyboard.type('Called the station. Ask for <b>Dana</b>.'); await key('Control+Enter'); await rest(400);
  ok('n adds a note, shown as plain text', /<b>Dana<\/b>/.test(await text('#sheet .note')), await toast());

  /* moving between queues and filters */
  await inbox(''); await key(']'); await rest(400); ok('] goes to the next queue', /queue=papers/.test(page.url()));
  await key('['); await rest(400); ok('[ goes back', !/queue=/.test(page.url()), page.url());
  await page.locator('nav ul a').nth(2).click(); await rest(400); ok('the numbers in the menu and the heading agree', (await text('#h1')).includes(' ' + await text('nav ul a[aria-current] .n') + ' items') || (await text('#h1')).includes(await text('nav ul a[aria-current] .n') + ' items'), await text('#h1'));
  await key('f'); await page.keyboard.type('medicaid'); await key('Enter'); await rest(500); ok('f filters the list', /q=medicaid/.test(page.url()) && /Medicaid/.test(await text('#sheet')), page.url());
  await inbox(''); await page.locator('#fa').selectOption('BAY'); await rest(400); ok('choosing an agency narrows it', /Bayline/.test(await nameOf()));
  await page.locator('#fo').selectOption('all'); await rest(300); await page.locator('#fz').selectOption('money'); await rest(400);
  ok('filters add up', /agency_id=BAY/.test(page.url()) && /owner=all/.test(page.url()) && /sort=money/.test(page.url()), page.url());
  await page.locator('#fs').selectOption('done'); await rest(400); ok('an empty view says so', /Nothing here/.test(await text('#sheet')), await text('#sheet'));
  await check('empty view');
  await inbox('owner=all&queue=denials'); await key('e'); ok('e goes into the item', await page.evaluate(() => document.activeElement.id === 'sheeth'));

  /* ---- one trip ---- */
  await inbox('owner=all&kind=denied-need'); await key('j'); await rest(200); was = await nameOf(); await key('o'); await page.waitForSelector('.cols'); await rest();
  await shot('trip');
  ok('o opens the trip', was.startsWith(await text('#h1')), [was, await text('#h1')]);
  ok('chart, claim, payments, papers and history are all there', (await page.locator('.panel h2').allInnerTexts()).map(t => t.split(/\s/)[0]).join() === 'Chart,Claim,Payments,Papers,History');
  ok('they stand side by side', await page.evaluate(() => { const r = [...document.querySelectorAll('.col')].map(c => c.getBoundingClientRect()); return r.length === 3 && r.every(x => x.top === r[0].top && x.bottom <= innerHeight + 1); }));
  await check('trip');
  for (const [k, id] of [['c', 'chart'], ['l', 'claim'], ['m', 'money'], ['r', 'papers'], ['h', 'history']]) { await key(k); await rest(60); ok(`${k} goes to ${id}`, await page.evaluate(id => { const e = document.activeElement, r = e.getBoundingClientRect(); return e.id === 'p-' + id && r.top >= 0 && r.top < innerHeight; }, id)); }
  const events = await page.evaluate(() => [...document.querySelectorAll('#p-history li')].filter(l => l.querySelector('.who.a')).map(l => [l.querySelectorAll('p').length, l.querySelectorAll('.links a').length]));
  ok('everything the software did has a reason and proof', events.length > 3 && events.every(([p, a]) => p > 1 && a > 0), events);
  await page.locator('#p-history .links a').first().click(); await rest(200);
  ok('proof goes to the record and marks it', await has('.rec.hit') === 1 && await page.evaluate(() => { const r = document.querySelector('.rec.hit').getBoundingClientRect(); return r.top >= 0 && r.top < innerHeight && document.activeElement.classList.contains('hit'); }));
  await key('n'); await rest(150); await page.keyboard.type('On the trip.'); await key('Control+Enter'); await rest(400); ok('n works on a trip', /On the trip\./.test(await text('#p-history')));
  await key('u'); await rest(400); ok('u works on a trip', !/On the trip\./.test(await page.locator('#p-history .note').allInnerTexts().then(l => l.join())) && /undone/.test(await text('#p-history')));
  await key('p'); await rest(150); await key('1'); await rest(400); ok('p works on a trip', /Parked until/.test(await text('.tophead')), await text('.tophead'));
  await key('p'); await rest(400); await key('g'); await rest(150); await key('4'); await rest(400); ok('g works on a trip', /J\. Whitcomb/.test(await text('.tophead')) || /already/.test(await toast()), await text('.tophead'));
  await rest(300); await key('1'); await rest(400); ok('a number answers on the trip', /Signed the appeal/.test(await text('.tophead')) && /Signed the appeal/.test(await text('#p-history')), await text('.tophead'));
  await key('u'); await rest(400); ok('and undo brings the question back', await has('.strip') === 1);
  await page.locator('#p-history [data-flag]').first().click(); await rest(200); await page.keyboard.type('The miles look high.'); await key('Control+Enter'); await rest(500);
  ok('"This looks wrong" makes a second look', await has('.strip [data-do=nextitem]') === 1, await toast());
  await page.locator('[data-do=nextitem]').click(); await rest(200); ok('a trip can show its next item', /Second look/.test(await text('.strip h2')), await text('.strip h2'));
  await key('b'); await rest(500); ok('b goes back to the same item in the inbox', (await nameOf()).split('. ').slice(0, 3).join() === was.split('. ').slice(0, 3).join(), [was, await nameOf()]);
  await inbox('owner=all&queue=odd'); ok('the second look is in the inbox', /The miles look high/.test(await text('#sheet')), await text('#sheet'));
  await rest(300); await key('1'); await rest(400);
  await page.locator('nav a', { hasText: 'Papers' }).click(); await rest(400);
  await page.locator('#sheet .proofs a').first().click(); await page.waitForSelector('.rec.hit'); await rest(200);
  ok('proof in the inbox opens the trip at the exact words', await has('.rec.hit mark') === 1, page.url());
  await page.goBack(); await rest(500); ok('the browser\'s Back works', /inbox/.test(page.url()));
  await page.evaluate(() => { location.hash = '#/trip/BAY/1'; }); await rest(400); ok('a trip that is not there says so', /no such trip/i.test(await text('#h1')));

  /* ---- finding trips ---- */
  await inbox('owner=all'); const some = (await get('/api/inbox?limit=1')).rows[0];
  await key('/'); ok('/ goes to the search box', await page.evaluate(() => document.activeElement.id === 'find'));
  await page.keyboard.type(some.trip_id); await key('Enter'); await rest(500);
  ok('a trip number finds the trip first', (await nameOf()).includes(some.trip_id), await nameOf()); await shot('trips'); await check('trips');
  await key('Enter'); await page.waitForSelector('.cols'); await rest(200); ok('Enter opens it', (await text('.facts')).includes(some.trip_id));
  await key('b'); await rest(500); ok('b goes back to the search', /q=/.test(page.url()));
  await key('t'); await rest(600); ok('t shows every trip', await left() === trips, await active());
  await key('End'); await rest(600); ok('the last of them can be reached', (await active()).at === trips && (await active()).name !== 'Loading', await active());
  const place = await nameOf(); await key('o'); await page.waitForSelector('.cols'); await key('b'); await rest(700); ok('coming back keeps the place', await nameOf() === place, [place, await nameOf()]);
  await page.locator('#ts').selectOption('with_payer'); await rest(400); ok('trips can be narrowed by where they stand', /With /.test(await nameOf()));
  await key('/'); await page.keyboard.type('zzzz'); await key('Enter'); await rest(400); ok('finding nothing says so', /No trip fits/.test(await text('main')));

  /* ---- done for you ---- */
  await page.evaluate(() => { location.hash = '#/done'; }); await rest(700); await shot('done');
  ok('Done for you lists what the software did', await left() > 1000 && /Why:/.test(await text('#sheet')) && await has('#sheet .proofs li') > 0, await active()); await check('done for you');
  await key('j'); await rest(100); const doneName = await nameOf(); await key('w'); await rest(200); await key('Control+Enter'); await rest(600);
  ok('w sends one for a second look', /Marked for a second look/.test(await text('#sheet')), await toast());
  await key('u'); await rest(500); ok('and undo takes it back', !/Marked for a second look/.test(await text('#sheet')));
  await page.locator('#dk').selectOption('posted'); await rest(500); ok('it can be narrowed by kind', /Posted/.test(await nameOf()), doneName);
  await key('o'); await page.waitForSelector('.rec.hit'); ok('o opens the trip at that line of the history', /Posted/.test(await text('.rec.hit')));
  await key('i'); await rest(500); ok('i goes to the inbox', /inbox/.test(page.url())); await key('d'); await rest(500); ok('d goes to Done for you', /done/.test(page.url()));

  /* ---- the ask box ---- */
  await inbox('owner=all&queue=denials'); await key('q'); await rest(200); ok('q opens the ask box', await page.evaluate(() => document.activeElement.id === 'askq'));
  await page.keyboard.type('why was this denied?'); await key('Enter'); await rest(300); await shot('ask');
  ok('it answers from the trip', /denied it on|took its payment/.test(await text('#askr li')), await text('#askr'));
  ok('every line links to a record', await page.evaluate(() => [...document.querySelectorAll('#askr li')].every(l => l.querySelector('a')))); await check('ask box');
  await page.locator('#askr a').first().click(); await page.waitForSelector('.rec.hit'); ok('the link goes to that record', !await has('dialog[open]'));
  await key('q'); await rest(150); await page.keyboard.type('will the moon pay?'.replace('pay', 'rise')); await key('Enter'); await rest(300);
  ok('it says when the records do not answer', /do not answer that/.test(await text('#askr .reply')), await text('#askr .reply'));
  await page.locator('#askq').fill('How many denials are waiting?'); await key('Enter'); await rest(300); const n = (await get('/api/inbox?queue=denials')).total.items;
  ok('it counts right', (await text('#askr .reply')).includes(n + ' items'), await text('#askr .reply'));
  await page.locator('#askr a').first().click(); await rest(500); ok('and links to that list', await left() === n, [await left(), n]);
  await key('q'); await rest(150); await page.locator('#askq').fill('why was Okonkwo denied'); await key('Enter'); await rest(400);
  ok('with many patients of one name it asks which', await has('[data-which]') > 1); await page.locator('[data-which]').first().click(); await rest(300);
  ok('and then answers', /Read as: Why was it denied/.test(await text('#askr .reply')), await text('#askr .reply')); await key('Escape'); await rest(100);
  await page.locator('[data-do=ask]').click(); await rest(100); await page.locator('#askx button').first().click(); await rest(300); ok('the ready questions work', await has('#askr li') > 0); await key('Escape'); await rest(100);

  /* ---- keys, and doing without them ---- */
  await key('?'); await rest(150); await check('keys'); await shot('keys'); await page.locator('#kon').uncheck(); await page.locator('dialog .btn.go').click(); await rest(100);
  await inbox('owner=all'); before = await left(); await rest(300); for (const k of ['1', 'p', 'x', 'q', 'Enter']) await key(k); await rest(200);
  ok('with single keys off, letters and Enter change nothing', await left() === before && !await has('dialog[open]') && !await has('#picked:not([hidden])'));
  await key('Tab'); await rest(100);
  /* Now with Tab, Enter and the buttons alone. */
  await page.evaluate(() => document.querySelector('#list').focus());
  let steps = 0; while (steps++ < 14 && !await page.evaluate(() => document.activeElement.dataset.answer === '0')) await key('Tab');
  ok('Tab reaches the first answer', steps < 14, steps); await key('Enter'); await rest(400); ok('Enter on the button answers', await left() === before - 1, await toast());
  await page.evaluate(() => document.querySelector('header [data-do=undo]').focus()); await key('Enter'); await rest(400); ok('the Undo button works', await left() === before);
  await page.locator('[data-do=keys]').click(); await page.locator('#kon').check(); await key('Escape'); await rest(100);
  await page.evaluate(() => document.querySelector('#skip').focus()); await key('Enter'); await rest(50); ok('the skip link goes to the list', await page.evaluate(() => document.activeElement.id === 'list'));

  /* ---- two people, a restart, and a server that is gone ---- */
  const two = await ctx.newPage(); listen(two);
  await inbox('owner=all&queue=quiet'); was = await nameOf(); before = await left();
  await two.goto(url + '#/inbox?owner=all&queue=quiet'); await two.waitForSelector('.answers'); await two.locator('#user').selectOption('dreyes'); await two.waitForTimeout(600); await two.locator('#list').focus(); await two.keyboard.press('1'); await two.waitForTimeout(300);
  await key('1'); await rest(400); ok('the second person to answer is told who was first', /D\. Reyes/.test(await toast()) || await nameOf() !== was, await toast());
  await two.keyboard.press('1'); await two.waitForTimeout(300); const now = (await get('/api/inbox?queue=quiet')).total.items; await rest(5600); ok('the list follows what others do', await left() === now, [await left(), now]);
  await two.close(); await page.locator('#user').selectOption('msalinas'); await rest(400);
  await inbox('owner=all&kind=miles'); const keep = (await nameOf()).split('.')[0]; before = (await get('/api/inbox?state=all')).by_state;
  const clean = errors.length; await stop(); await rest(500); await key('1'); await rest(500); ok('with the server gone it says so', /not answering/.test(await toast()), await toast());
  await start(); const after = (await get('/api/inbox?state=all')).by_state; ok('a restart keeps every answer', JSON.stringify(before) === JSON.stringify(after), [before, after]);
  errors.splice(clean); /* the browser reports the refused connection itself */ await page.reload(); await page.waitForSelector('.answers'); await rest(); ok('a reload keeps the place', (await nameOf()).startsWith(keep), await nameOf());

  /* ---- how fast ---- */
  const timed = async (name, limit, run, times = 15) => {
    const l = []; for (let i = 0; i < times; i++) l.push(await run(i)); l.sort((a, b) => a - b);
    ok(`${name}: middle ${l[times >> 1].toFixed(0)} ms, worst ${l.at(-1).toFixed(0)} ms (limit ${limit})`, l[times >> 1] <= limit, l.map(Math.round).join(' '));
  };
  /* From the key press to the next painted frame that shows the result. */
  const press = (k, test) => page.evaluate(([k, test]) => new Promise(done => {
    const f = new Function('return ' + test), a = f(), t = performance.now();
    (document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true }));
    const look = () => { const b = f(); if (b && b !== a) requestAnimationFrame(() => done(performance.now() - t)); else if (performance.now() - t > 5000) done(9999); else requestAnimationFrame(look); }; look();
  }), [k, test]);
  const title = `document.querySelector('#sheet .top p')?.textContent`;
  await inbox('owner=all'); await rest(300);
  await timed('next item, on screen', 100, () => press('j', title));
  await timed('answer and show the next', 150, async () => { await rest(260); return press('1', title); });
  await timed('open a trip', 150, async i => { await inbox('owner=all'); await key('j'); await rest(50); return press('o', `document.querySelector('.cols') && 'yes'`); }, 7);
  await timed('find among ' + trips.toLocaleString('en-US'), 150, async i => { await page.evaluate(() => { location.hash = '#/inbox'; }); await rest(300); return page.evaluate(q => new Promise(done => { const t = performance.now(); document.querySelector('#find').value = q; document.querySelector('#findform').requestSubmit(); const look = () => { if (document.querySelector('#many')?.textContent) requestAnimationFrame(() => done(performance.now() - t)); else requestAnimationFrame(look); }; look(); }), ['okonkwo', 'quint', '1950', 'meridian ha', '7000'][i % 5]); }, 10);
  ok(`the server is ready in ${(startMs / 1000).toFixed(1)} s`, startMs < 15000);

  /* ---- other sizes and colours ---- */
  for (const [name, w, h, scheme] of [['dark', 1366, 728, 'dark'], ['wide', 1920, 1000, 'light'], ['zoomed to 200%', 683, 364, 'light'], ['phone', 360, 740, 'light']]) {
    await page.emulateMedia({ colorScheme: scheme }); await page.setViewportSize({ width: w, height: h });
    await inbox('owner=all&queue=money'); await shot('inbox-' + name.split(' ')[0]); await check(name + ' inbox');
    await page.evaluate(() => { location.hash = document.querySelector('#sheet a[data-do=open]').getAttribute('href'); }); await page.waitForSelector('.cols'); await rest(300); await shot('trip-' + name.split(' ')[0]); await check(name + ' trip');
    if (name === 'wide') ok('five columns when there is room', await has('.col') === 5);
    await page.evaluate(() => { location.hash = '#/done'; }); await rest(500); await check(name + ' done for you');
  }
  ok('no errors in the browser', !errors.length, errors.slice(0, 5));
  await browser.close(); await stop(); fs.rmSync(state, { recursive: true, force: true });
  console.log(`\n${count - bad} of ${count} passed`);
  process.exit(bad ? 1 : 0);
})().catch(async e => { console.error(e); server?.kill(); process.exit(1); });
