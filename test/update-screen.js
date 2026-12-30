// What a person sees for every update result, with a stand-in for the Windows side. The real thing is tested by update-app.js.
const { openPage, ok, finish, shot } = require('./open');
const fake = () => {
  window.calls = []; const on = {}; window.runtime = { EventsOn: (n, f) => { on[n] = f; } };
  window.say = s => on.update({ state: 'current', current: '1.1.0', version: '', notes: null, message: '', percent: 0, ...s });
  window.go = { main: { Updater: { Status: async () => ({ state: 'checking' }), Ready: async () => calls.push('Ready'), Check: async () => calls.push('Check'), Install: async () => calls.push('Install') } } };
};
(async () => {
  const o = await openPage({ init: fake }), p = o.page, errs = []; p.on('pageerror', e => errs.push(e.message));
  await p.goto(o.url); await p.waitForFunction(() => calls.includes('Ready'));
  const say = s => p.evaluate(s => say(s), s), note = () => p.evaluate(() => document.querySelector('#note').hidden ? '' : document.querySelector('#note').innerText);
  ok('a first visit shows no note', await note() === '');
  for (const state of ['checking', 'current', 'offline', 'downloading', 'blocked']) { await say({ state, version: '1.2.0', percent: 40, message: state === 'blocked' ? 'It failed the safety check.' : '' }); ok(`${state} never interrupts`, await note() === ''); }
  await p.keyboard.press('v'); await p.waitForTimeout(60);
  for (const [state, want] of [['off', /does not look/], ['checking', /Looking/], ['current', /newest version/], ['offline', /Everything still works/], ['downloading', /1\.2\.0, 40%/], ['blocked', /failed the safety check/]]) {
    await say({ state, version: '1.2.0', percent: 40, message: 'It failed the safety check.' }); ok('screen says ' + state, want.test(await p.innerText('#updates')), (await p.innerText('#updates')).replace(/\s+/g, ' '));
  }
  await say({ state: 'offline' }); await shot(p, 'update-offline'); await p.click('[data-do=upCheck]'); ok('check now', await p.evaluate(() => calls.includes('Check')));
  await say({ state: 'ready', version: '1.2.0', notes: ['Work queues <b>arrive</b>'] });
  ok('notes are shown as plain text', (await p.innerText('#updates')).includes('<b>arrive</b>')); await shot(p, 'update-ready-screen');
  await p.click('#nav a'); await p.waitForTimeout(60); ok('ready shows a note', /1\.2\.0 is ready/.test(await note())); await shot(p, 'update-ready-note');
  await p.click('#run'); await p.click('#note [data-do=upInstall]'); ok('no restart in the middle of a batch', !(await p.evaluate(() => calls.includes('Install'))));
  await p.waitForFunction(() => S.ran, null, { timeout: 60000 }); await p.click('#note [data-do=upInstall]'); ok('restart and update', await p.evaluate(() => calls.includes('Install')));
  await p.click('[data-do=upLater]'); ok('later hides it', await note() === ''); await say({ state: 'ready', version: '1.2.0' }); ok('later stays hidden', await note() === '');
  await say({ state: 'failed', version: '1.2.0', message: 'Version 1.2.0 was not installed because the new version did not start.' }); ok('a failed update is explained', /did not start/.test(await note())); await shot(p, 'update-failed'); await p.click('[data-do=upLater]');
  await p.evaluate(() => localStorage.setItem('loaded-mile-seen-version', '1.0.0')); await p.reload(); await p.waitForTimeout(200);
  ok('after an update it says so', /You now have version/.test(await note())); await shot(p, 'update-done'); await p.click('#note [data-do=go]'); await p.waitForTimeout(80); await p.reload(); await p.waitForTimeout(150); ok('but only once', await note() === '');
  for (const w of [390, 800, 1366]) { await p.setViewportSize({ width: w, height: 728 }); await p.evaluate(() => { location.hash = 'today'; }); await say({ state: 'ready', version: '1.2.' + w }); const b = await p.evaluate(() => { const r = document.querySelector('#note').getBoundingClientRect(), m = document.querySelector('main').getBoundingClientRect(); return { wide: document.documentElement.scrollWidth <= innerWidth, under: m.top >= r.bottom - 1, room: m.height }; }); ok('note fits at ' + w, b.wide && b.under && b.room > 200, JSON.stringify(b)); if (w === 390) await shot(p, 'update-phone'); }
  ok('no script errors', !errs.length, errs.join()); await o.close(); finish();
})().catch(e => { console.log('FAIL', e.message); process.exit(1); });
