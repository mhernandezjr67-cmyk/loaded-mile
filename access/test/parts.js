/* Starts every part that has a screen of its own, behind the real gate, and opens each
   first page as an owner. It fails when a page asks for something the gate does not
   know, when a script breaks, or when the part answers someone who goes around the gate.
     ADMIN_URL=postgres://superuser@127.0.0.1:5432/postgres node test/parts.js
   It makes and drops databases named gate_..._test. SHOTS=1 saves pictures. */
const { chromium } = (() => { for (const p of ['playwright', '/opt/npm-tools/node_modules/playwright']) try { return require(p); } catch { /* try the next */ } throw new Error('Install playwright first.'); })();
const { spawn, execFileSync, spawnSync } = require('child_process'), fs = require('fs'), os = require('os'), path = require('path');
const root = path.join(__dirname, '..', '..'), tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'parts-')), shots = path.join(__dirname, '..', 'shots');
const admin = process.env.ADMIN_URL; if (!admin) throw new Error('Set ADMIN_URL to a throwaway PostgreSQL with a user who may make databases.');
/* what to build, what to run first, and how to start it. {a} is the address, {d} its folder. */
const parts = {
  audits: ['.', [['demo']], ['serve', '-addr', '{a}']],
  collections: ['.', [], ['serve', '-addr', '{a}', '-data', '{d}']],
  packets: ['.', [], ['serve', '-addr', '{a}', '-data', '{d}']],
  intake: ['.', [], ['serve', '-addr', '{a}']],
  facilities: ['./cmd/facilities', [['migrate'], ['demo']], ['serve', '-addr', '{a}']],
  clients: ['./cmd/clients', [['migrate'], ['demo']], ['serve', '-addr', '{a}']],
  gateway: ['.', [['migrate']], ['serve', '-addr', '{a}', '-data', '{d}']],
  quality: ['.', [], ['serve', '-addr', '{a}', '-sample']],
  privacy: ['.', [['demo']], ['serve', '-addr', '{a}']],
  migrate: ['.', [['samples', '-out', 'try', '-style', 'a']], ['serve', '-addr', '{a}', '-in', '{d}/try/export', '-work', '{d}/books']],
  members: ['.', [['demo']], ['serve', '-addr', '{a}']],
  enroll: ['./cmd/enroll', [], ['serve', '-addr', '{a}', '-data', '{d}']],
  series: ['./cmd/series', [], ['serve', '-addr', '{a}', '-data', '{d}']],
  drugs: ['.', [], ['serve', '-addr', '{a}', '-data', '{d}']],
  fleet: ['.', [], ['serve', '-addr', '{a}', '-sample']],
  approvals: ['.', [], ['serve', '-addr', '{a}', '-data', '{d}', '-config', '{root}/approvals/approvals.example.json']],
  agencies: ['./cmd/agencies', [['migrate'], ['demo']], ['serve', '-addr', '{a}']],
  accidents: ['./cmd/accidents', [['migrate'], ['demo']], ['serve', '-addr', '{a}']],
  salestax: ['.', [['demo']], ['serve', '-addr', '{a}']],
  hospital: ['.', [['demo']], ['serve', '-addr', '{a}']],
  response: ['.', [], ['serve', '-addr', '{a}', '-data', '{d}']],
  safeguards: ['.', [['demo']], ['serve', '-addr', '{a}']],
  estates: ['.', [['demo']], ['serve', '-addr', '{a}']],
  calls: ['.', [['demo']], ['serve', '-addr', '{a}', '-sample']],
  golive: ['.', [], ['serve', '-addr', '{a}', '-root', root]],
  veterans: ['.', [['demo']], ['serve', '-addr', '{a}']],
  hours: ['.', [], ['serve', '-addr', '{a}', '-sample']],
  safety: ['.', [], ['serve', '-addr', '{a}', '-sample']],
  training: ['.', [], ['serve', '-addr', '{a}', '-sample']],
  state: ['.', [], ['serve', '-addr', '{a}', '-data', '{d}', '-sample']],
};
let bad = 0, count = 0; const running = [];
const ok = (name, good, more = '') => { count++; if (!good) bad++; console.log(`${good ? 'ok  ' : 'FAIL'} ${name}${good ? '' : '  ' + String(typeof more === 'string' ? more : JSON.stringify(more)).slice(0, 500)}`); };
const sql = q => execFileSync('psql', [admin, '-qc', q], { stdio: ['ignore', 'ignore', 'pipe'] });
const db = name => { sql(`DROP DATABASE IF EXISTS gate_${name}_test WITH (FORCE)`); sql(`CREATE DATABASE gate_${name}_test`); const u = new URL(admin); u.pathname = `/gate_${name}_test`; return String(u); };
const log = name => path.join(tmp, name + '.log');
const start = (name, args, env) => { const out = fs.openSync(log(name), 'a'), p = spawn(path.join(tmp, name + '.bin'), args, { cwd: tmp, env: { ...process.env, ...env }, stdio: ['ignore', out, out] }); running.push(p); return p; };
const up = async (name, u) => { for (let i = 0; i < 300; i++) { try { if ((await fetch(u)).status < 500) return true; } catch { /* not yet */ } await new Promise(r => setTimeout(r, 100)); } console.log(name + ' did not start:\n' + fs.readFileSync(log(name), 'utf8').slice(-900)); return false; };

(async () => {
  const names = process.argv.length > 2 ? process.argv.slice(2) : Object.keys(parts), data = path.join(tmp, 'access'), hub = 'http://127.0.0.1:8600', keys = { LM_ACCESS_KEYS: path.join(data, 'keys', 'public.txt') };
  const build = (name, dir, pkg) => execFileSync('go', ['build', '-o', path.join(tmp, name + '.bin'), pkg], { cwd: path.join(root, dir) });
  build('access', 'access', '.');
  const args = ['serve', '-addr', '127.0.0.1:8600', '-data', data, '-sample'], port = {};
  let n = 8800; // the gate itself takes one door after 8600 for each part
  for (const name of names) { port[name] = n++; args.push('-part', `${name}=http://127.0.0.1:${port[name]}`); }
  start('access', args, { DATABASE_URL: db('access') }); if (!await up('access', hub + '/healthz')) process.exit(1);
  for (const name of names) {
    const [pkg, first, serve] = parts[name], folder = path.join(tmp, name); fs.mkdirSync(folder);
    const env = { ...keys, DATABASE_URL: db(name), DATA_DIR: folder }, fill = a => a.replace('{a}', '127.0.0.1:' + port[name]).replace('{d}', folder).replace('{root}', root);
    try { build(name, name, pkg); } catch (e) { ok(name + ' builds', false, String(e.stderr)); port[name] = 0; continue; }
    for (const f of first) { const r = spawnSync(path.join(tmp, name + '.bin'), f, { cwd: folder, env: { ...process.env, ...env }, encoding: 'utf8' }); if (r.status) console.log(`${name} ${f}: ${r.stderr.slice(-400)}`); }
    start(name, serve.map(fill), env);
    if (!await up(name, `http://127.0.0.1:${port[name]}/healthz`)) { ok(name + ' starts behind the gate', false); port[name] = 0; }
  }
  const browser = await chromium.launch(), p = await (await browser.newContext({ viewport: { width: 1366, height: 768 } })).newPage(), trouble = [];
  p.on('pageerror', e => trouble.push(String(e))); p.on('console', m => m.type() === 'error' && trouble.push(m.text())); p.on('response', r => { if (r.status() >= 400) trouble.push(`${r.status()} ${r.request().method()} ${r.url()}`); });
  const password = fs.readFileSync(path.join(data, 'sample-password.txt'), 'utf8').trim(), code = (await (await fetch(hub + '/letters')).text()).match(/msalinas@sample\.example<\/span><\/td><td>[^<]*<\/td><td class="mono">(\d{6})</)[1];
  await p.goto(hub + '/'); await p.getByLabel('Email').fill('msalinas@sample.example'); await p.getByLabel('Password').fill(password); await p.getByLabel(/^Code from/).fill(code); await p.keyboard.press('Enter'); await p.waitForSelector('.cards');
  const cards = await p.evaluate(() => Object.fromEntries([...document.querySelectorAll('a.card')].map(a => [a.querySelector('b').textContent, a.href])));
  if (names.length > 6) { const heads = await p.locator('h2.group').allInnerTexts(); ok('many parts stand in groups', heads.length > 3 && await p.locator('.cards').count() === heads.length, heads); if (process.env.SHOTS) { fs.mkdirSync(shots, { recursive: true }); await p.screenshot({ path: path.join(shots, 'home-many.png'), fullPage: true }); } }
  const said = await p.evaluate(async () => (await (await fetch('/waiting')).json()).waiting); console.log('waiting: ' + JSON.stringify(said));
  if (process.env.LOGS) console.log(fs.readFileSync(log('access'), 'utf8').split('\n').filter(l => /what waits/.test(l)).slice(0, 40).join('\n'));
  const list = JSON.parse(fs.readFileSync(path.join(__dirname, '..', 'gate', 'parts.json')));
  for (const name of names.filter(n => port[n] && list[n].waits)) ok(name + ' says how much waits', Number.isInteger(said[name]), said);
  for (const name of names.filter(n => port[n])) {
    const at = cards[list[name].name]; if (!at) { ok(name + ' is on the first page', false, Object.keys(cards)); continue; }
    trouble.length = 0; await p.goto(at); await p.waitForTimeout(1500);
    const words = (await p.innerText('body')).trim();
    ok(name + ' opens, and the gate knows everything its page asks for', !trouble.length && words.length > 60 && !/nothing at this address/i.test(words), [trouble, words.slice(0, 200)]);
    if (process.env.SHOTS) { fs.mkdirSync(shots, { recursive: true }); await p.screenshot({ path: path.join(shots, 'part-' + name + '.png') }); }
    const ask = list[name].routes.find(r => r.act === 'look' && r.on.startsWith('GET ')).on.slice(4).replace(/\{[^}]*\}/g, 'BAY').replace('{$}', ''), r = await fetch(`http://127.0.0.1:${port[name]}${ask}?agency_id=BAY`);
    ok(name + ' answers nobody who goes around the gate', r.status === 401 || r.status === 403, r.status + ' ' + ask);
  }
  /* The same for a biller of two agencies. gateway's made-up agencies are others, so it asks with no agency and is refused. A page may ask for more than their job includes only if it copes with a no. */
  const q = await (await browser.newContext()).newPage(); let no = [];
  q.on('pageerror', e => no.push(String(e))); q.on('response', r => { if ((r.status() === 403 || r.status() >= 500) && !/agency_id=$/.test(r.url())) no.push(`${r.status()} ${r.request().method()} ${r.url()}`); });
  const code2 = (await (await fetch(hub + '/letters')).text()).match(/kpham@sample\.example<\/span><\/td><td>[^<]*<\/td><td class="mono">(\d{6})</)[1];
  await q.goto(hub + '/'); await q.getByLabel('Email').fill('kpham@sample.example'); await q.getByLabel('Password').fill(password); await q.getByLabel(/^Code from/).fill(code2); await q.keyboard.press('Enter'); await q.waitForSelector('.cards');
  for (const [part, at] of await q.evaluate(() => [...document.querySelectorAll('a.card')].map(a => [a.dataset.part, a.href]))) { no = []; await q.goto(at); await q.waitForTimeout(900); ok(`${part} opens for a biller of two agencies, and is refused nothing`, !no.length, no); }
  await browser.close(); for (const r of running) r.kill('SIGKILL');
  for (const n of ['access', ...names]) try { sql(`DROP DATABASE IF EXISTS gate_${n}_test WITH (FORCE)`); } catch { /* left for the next run */ }
  console.log(`\n${count - bad} of ${count} passed`); process.exit(bad ? 1 : 0);
})().catch(e => { console.error(e); for (const r of running) r.kill('SIGKILL'); process.exit(1); });
