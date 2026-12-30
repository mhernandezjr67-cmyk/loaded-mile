// The whole update, with real Windows programs: offline, tampered, good, and a release that will not start.
// Windows only. Needs Go. Usage: node test/update-app.js
const { openApp, attach, closeApp, freePort, sleep, ok, finish, shot } = require('./open');
const { execFileSync } = require('child_process'), http = require('http'), fs = require('fs'), path = require('path');
const root = path.join(__dirname, '..'), work = path.join(process.env.RUNNER_TEMP || root, 'lm-update-test'), exe = path.join(work, 'app', 'Loaded Mile Test.exe');
const run = (cmd, args, env = {}) => execFileSync(cmd, args, { cwd: root, env: { ...process.env, ...env }, encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] }).trim();
const store = path.join(process.env.LOCALAPPDATA || '', 'Loaded Mile Demo');
const fresh = () => { closeApp(exe); for (let i = 0; ; i++) try { fs.rmSync(store, { recursive: true, force: true }); return; } catch (e) { if (i > 20) throw e; Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 500); } };
const same = (a, b) => fs.readFileSync(a).equals(fs.readFileSync(b));

(async () => {
  if (process.platform !== 'win32') throw new Error('This test runs on Windows only.');
  if (!process.env.CI) throw new Error('This test clears the demo\'s saved work on this computer. Set CI=1 to run it anyway.');
  fs.rmSync(work, { recursive: true, force: true }); fs.mkdirSync(path.dirname(exe), { recursive: true });
  const web = await freePort(), url = `http://127.0.0.1:${web}/`;
  const secret = path.join(work, 'key'), pub = run('go', ['run', './tools/release', 'keygen', '-private', secret]), sign = { UPDATE_SIGNING_KEY: fs.readFileSync(secret, 'utf8').trim() };
  const bash = process.env.LM_BASH || 'C:\\Program Files\\Git\\bin\\bash.exe', build = (out, ...v) => run(bash, ['test/build-test-app.sh', out.replace(/\\/g, '/'), url, pub, ...v]);
  const now = path.join(work, 'now.exe'), next = path.join(work, 'next.exe'), broken = path.join(work, 'broken.exe');
  build(now); build(next, '9.0.0');
  fs.writeFileSync(path.join(work, 'broken.go'), 'package main\nimport "os"\nfunc main() { os.Exit(1) }\n'); run('go', ['build', '-ldflags', '-H windowsgui', '-o', broken, path.join(work, 'broken.go')]);
  const page = path.join(work, 'next.html'); fs.writeFileSync(page, fs.readFileSync(path.join(root, 'dist/index.html'), 'utf8').replace('{"version": "', '{"version": "9.0.0", "date": "2027-01-02", "notes": ["A pretend release for testing."]},\n  {"version": "'));
  const pack = (from, to) => { run('go', ['run', './tools/release', 'pack', '-exe', from, '-out', path.join(work, to), '-page', page, '-key', pub], sign); return path.join(work, to); };
  const good = pack(next, 'good'), bad = pack(broken, 'bad'), evil = path.join(work, 'evil'); fs.cpSync(good, evil, { recursive: true });
  const ef = path.join(evil, 'Loaded-Mile-Demo-9.0.0.exe'), eb = fs.readFileSync(ef); eb[eb.length >> 1] ^= 1; fs.writeFileSync(ef, eb);
  let serve = null; const asked = [];
  const srv = http.createServer((q, r) => { asked.push(q.url); const f = serve && path.join(serve, path.basename(q.url)); if (!f || !fs.existsSync(f)) { r.statusCode = 404; return r.end(); } fs.createReadStream(f).pipe(r); });
  const until = (p, want) => p.waitForFunction(w => w.includes(up.state), want, { timeout: 60000 }).then(() => p.evaluate(() => up));
  const begin = async () => { fresh(); fs.copyFileSync(now, exe); return openApp(exe); };

  /* Offline: nothing is listening at the update address at all. */
  let a = await begin(), t = Date.now(); let u = await until(a.page, ['offline']);
  ok('offline: the app opens and works', /48 trips came in/.test(await a.page.textContent('h1')) && await a.page.evaluate(() => document.querySelector('#note').hidden), `${u.state} after ${Date.now() - t} ms`);
  await a.page.click('#run'); await a.page.waitForFunction(() => S.ran, null, { timeout: 60000 }); ok('offline: the batch runs', true); await shot(a.page, 'app-offline');
  await new Promise(r => srv.listen(web, '127.0.0.1', r));

  /* Tampered: one byte differs from what was signed. */
  serve = evil; a = await begin(); u = await until(a.page, ['blocked', 'ready']);
  ok('tampered: refused', u.state === 'blocked', u.message); ok('tampered: the app file is untouched', same(exe, now)); ok('tampered: nothing kept', !fs.readdirSync(path.join(store, 'updates')).some(f => /\.exe/.test(f)));

  /* Good: answer one item first, so there is work to keep. */
  serve = good; a = await begin(); await a.page.evaluate(() => { location.hash = 'needs-you'; }); await a.page.waitForTimeout(300); await a.page.keyboard.press('Enter');
  const kept = await a.page.evaluate(() => S.log.length); u = await until(a.page, ['ready', 'blocked']); ok('good: ready to install', u.state === 'ready', u.version); await shot(a.page, 'app-update-ready');
  ok('good: nothing changes before the click', same(exe, now)); await a.page.click('#note [data-do=upInstall]'); await a.browser.close().catch(() => {});
  let b; for (let i = 0; i < 90; i++) { if (same(exe, next)) break; await sleep(500); } b = await attach(a.port, 90000);
  ok('good: the new version is open', await b.page.evaluate(() => VERSION) === '9.0.0'); ok('good: the app file is the signed one', same(exe, next)); ok('good: work is kept', await b.page.evaluate(() => S.log.length) === kept);
  ok('good: it says so', /You now have version 9\.0\.0/.test(await b.page.innerText('#note'))); await shot(b.page, 'app-updated');
  u = await until(b.page, ['current']); await sleep(6000); ok('good: it does not offer itself again', u.state === 'current'); await b.browser.close();

  /* A release that will not start: the old version must come back and say why. */
  serve = bad; a = await begin(); u = await until(a.page, ['ready', 'blocked']); await a.page.click('#note [data-do=upInstall]'); await a.browser.close().catch(() => {}); await sleep(3000);
  b = await attach(a.port, 90000); ok('will not start: the old version is back', await b.page.evaluate(() => VERSION) !== '9.0.0' && same(exe, now));
  u = await until(b.page, ['failed']); ok('will not start: it says why', /did not start/.test(await b.page.innerText('#note')), u.message); await shot(b.page, 'app-put-back'); await b.browser.close(); closeApp(exe); await sleep(1500);
  const again = await openApp(exe); u = await until(again.page, ['current', 'ready', 'failed']); ok('will not start: it is not offered again by itself', u.state === 'current', u.state); await again.browser.close();
  ok('only two files are ever asked for', asked.every(x => /^\/(latest\.json|Loaded-Mile-Demo-9\.0\.0\.exe)$/.test(x)), [...new Set(asked)].join(' '));
  fresh(); srv.close(); finish();
})().catch(e => { console.log('FAIL', e.message); closeApp(exe); process.exit(1); });
