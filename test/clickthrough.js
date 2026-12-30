// The full click-through. In a browser: node test/clickthrough.js. In the real app: APP="Loaded Mile Test.exe" node test/clickthrough.js
const { openApp, openPage, closeApp, ok, finish, shot } = require('./open');
const SCREENS = ['today', 'needs-you', 'queues', 'trips', 'clearinghouse', 'denials', 'payments', 'patients', 'agencies', 'limits', 'learning', 'whats-new'];
const BROKEN = /undefined|NaN|\[object/;

(async () => {
  const real = process.env.APP, o = real ? await openApp(real) : await openPage(), p = o.page;
  const errs = [], outside = [], home = real ? 'http://wails.localhost/' : o.url;
  p.on('pageerror', e => errs.push(e.message)); p.on('console', m => m.type() === 'error' && errs.push(m.text() + ' ' + (m.location().url || '')));
  p.on('request', r => { if (!r.url().startsWith(home) && !r.url().startsWith('data:')) outside.push(r.url()); });
  const h1 = () => p.textContent('h1'), at = async v => { await p.evaluate(v => { closeDialog(); location.hash = v; }, v); await p.waitForTimeout(150); };
  if (!real) await p.goto(o.url);
  ok(real ? 'the Windows app opens' : 'the page opens', true, await p.title());
  ok('opens on the morning', /48 trips came in/.test(await h1()), await h1());
  ok('fonts load offline', await p.evaluate(async () => { await document.fonts.ready; return ['16px "Atkinson Hyperlegible Next"', '16px "Atkinson Hyperlegible Mono"'].every(f => document.fonts.check(f)) && [...document.fonts].filter(f => f.status === 'loaded').length >= 2; }));
  await shot(p, '01-morning');

  await p.click('#run'); await p.waitForFunction(() => S.ran, null, { timeout: 60000 });
  ok('batch runs animated', true, await h1());

  /* Every screen, reached the way a person does: by its menu link. */
  let n = 2;
  for (const v of SCREENS) {
    await p.click(`#nav a[href="#${v}"],#nav [data-to="${v}"]`); await p.waitForTimeout(200);
    const t = await p.textContent('main');
    ok('screen ' + v, t.length > 200 && !BROKEN.test(t), (await h1()).slice(0, 70));
    await shot(p, String(n++).padStart(2, '0') + '-' + v);
  }
  await at('today'); const first = await p.evaluate(() => S.trips.at(-1).id); await at('trip-' + first);
  ok('one trip', (await p.textContent('main')).includes('Trip ' + first)); await shot(p, String(n++) + '-trip');

  /* Every button and list on every screen, each from the same starting point, before and after the batch. */
  const crawl = async when => {
    let pressed = 0; const bad = [];
    for (const v of [...SCREENS, 'trip-' + first]) {
      await p.evaluate(() => { window.__keep = structuredClone(S); window.__q = [qn, qkey]; }); await at(v);
      const list = await p.evaluate(() => { const seen = {}; return [...document.querySelectorAll('header [data-do],#nav [data-do],main [data-do]')].filter(b => !b.disabled && b.offsetParent).map((b, i) => { b.dataset.k = b.dataset.do; return b; }).filter(b => { const k = b.dataset.do; seen[k] = (seen[k] || 0) + 1; return seen[k] <= 6 && !['run', 'upInstall', 'upCheck'].includes(k); }).map(b => { const same = [...document.querySelectorAll(`[data-do="${b.dataset.do}"]`)].filter(x => x.offsetParent); return [b.dataset.do, same.indexOf(b)]; }); });
      for (const [k, i] of list) {
        await p.evaluate(v => { closeDialog(); show = 'all'; [qn, qkey] = window.__q; S = structuredClone(window.__keep); location.hash = v; render(); }, v); await p.waitForTimeout(20);
        const b = p.locator(`[data-do="${k}"]:visible`).nth(i);
        try { await b.click({ timeout: 4000 }); pressed++; } catch (e) { bad.push(`${v}/${k}#${i}: ${e.message.split('\n')[0]}`); continue; }
        await p.waitForTimeout(20);
        const text = await p.evaluate(() => document.querySelector('main').textContent + document.querySelector('#dlg').textContent + document.querySelector('#toast').textContent);
        if (BROKEN.test(text)) bad.push(`${v}/${k}#${i} shows broken text`);
      }
      await p.evaluate(v => { closeDialog(); show = 'all'; [qn, qkey] = window.__q; S = structuredClone(window.__keep); location.hash = v; render(); }, v);
      const back = () => p.evaluate(v => { closeDialog(); show = 'all'; [qn, qkey] = window.__q; S = structuredClone(window.__keep); location.hash = v; render(); }, v);
      for (let i = 0; i < Math.min(4, await p.locator('main select:visible').count()); i++) {
        for (const val of await p.locator('main select:visible').nth(i).evaluate(s => [...s.options].map(x => x.value))) {
          try { await p.locator('main select:visible').nth(i).selectOption(val, { timeout: 4000 }); pressed++; } catch (e) { bad.push(`${v}/list ${i}=${val}: ${e.message.split('\n')[0]}`); }
          if (BROKEN.test(await p.textContent('main'))) bad.push(`${v}/list ${i}=${val} shows broken text`);
          await back();
        }
      }
      await p.evaluate(() => { closeDialog(); S = window.__keep; save(); render(); });
    }
    ok(`every kind of button works, ${when}`, !bad.length && pressed > 60, `${pressed} presses ${bad.join('; ')}`);
  };
  await crawl('after the batch');

  await at('needs-you');
  const n0 = await p.evaluate(() => todo().length); await p.keyboard.press('Enter'); await p.waitForTimeout(100);
  const s1 = await p.evaluate(() => S.log.at(-1).text); await p.keyboard.press('u');
  ok('answer then undo', await p.evaluate(() => todo().length) === n0, s1.slice(0, 80));
  await p.keyboard.press('?'); ok('shortcuts open', await p.evaluate(() => document.querySelector('#dlg').open)); await shot(p, String(n++) + '-shortcuts'); await p.keyboard.press('Escape');
  ok('the test covers every screen in the menu', await p.evaluate(() => NAV.map(x => x[0]).join()) === SCREENS.slice(0, -1).join());
  for (const [i, v] of SCREENS.slice(0, 10).entries()) { await p.keyboard.press(String((i + 1) % 10)); await p.waitForTimeout(40); if (await p.evaluate(() => route().view) !== v) ok('key ' + (i + 1) % 10, false, v); }
  await p.keyboard.press('l'); await p.waitForTimeout(60); ok('l opens Learning', await p.evaluate(() => route().view) === 'learning');
  await p.keyboard.press('v'); await p.waitForTimeout(60); ok('number keys and v', await p.evaluate(() => route().view) === 'whats-new');
  await at('today'); await p.fill('#find', first); await p.keyboard.press('Enter'); await p.waitForTimeout(100);
  ok('search opens a trip', await p.evaluate(() => location.hash) === '#trip-' + first);

  let g = 0; while (g++ < 80) { const more = await p.evaluate(() => { const x = todo().filter(y => !y.t.wait); if (!x.length) return false; const i = x[0].answers.findIndex(a => a.act !== 'wait' && a.act !== 'still'); act(x[0].answers[i].says, s => answer(s, x[0].key, i)); return true; }); if (!more) break; }
  ok('every item can be answered', await p.evaluate(() => todo().length) === 0, `${g - 1} answers`);
  await at('today'); await shot(p, String(n++) + '-all-answered');
  const len = await p.evaluate(() => S.log.length); await p.reload(); await p.waitForFunction(() => S);
  ok('progress kept after reopening', await p.evaluate(() => S.log.length) === len);
  await p.click('[data-do=reset]'); await p.click('[data-do=resetNow]'); ok('start over', /48 trips came in/.test(await h1()));
  await crawl('before the batch');
  ok('all trips open', await p.evaluate(() => S.trips.every(t => !/undefined|NaN/.test(VIEWS.trip(t.id)))), await p.evaluate(() => S.trips.length) + ' trips');
  const [a, b] = await p.evaluate(() => [document.querySelector('#nav [data-to=whats-new]').textContent, JSON.parse(document.querySelector('#releases').textContent)[0].version]);
  ok('version number in the menu', a.includes(b), a);
  ok('no outside requests from the page', !outside.length, outside.join()); ok('no script errors', !errs.length, errs.join());
  if (real) { await o.browser.close(); closeApp(real); } else await o.close();
  finish();
})().catch(e => { console.log('FAIL', e.message); if (process.env.APP) closeApp(process.env.APP); process.exit(1); });
