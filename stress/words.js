/* Puts words that try to become code into every name, note and address that the parts keep, then opens the
   parts' pages in a real browser. On a safe page they are only odd words. A page that runs them would let
   anyone whose name reaches us, from a chart, a fax or a payer's file, act as the person looking at it.

   Start everything with ops up and run "stress walls" once, so there is something to look at. Then:
     node words.js -ops http://127.0.0.1:7070 -data ../ops/.run
   It spoils that data folder. Made-up data only. Needs Node, psql and Playwright. */
const { execFileSync, execSync } = require('child_process'), fs = require('fs'), path = require('path');
const opt = (n, d) => { const i = process.argv.indexOf('-' + n); return i > 0 ? process.argv[i + 1] : d; };
const ops = opt('ops', 'http://127.0.0.1:7070'), data = opt('data', '../ops/.run'), only = opt('only', '').split(',').filter(Boolean);
const bad = `"><img src=x onerror=window.__hit=1>'`;
const playwright = () => { for (const p of ['playwright', execSync('npm root -g').toString().trim() + '/playwright']) try { return require(p); } catch (e) { if (e.code !== 'MODULE_NOT_FOUND') throw e; } throw new Error('Install Playwright first'); };

const psql = (db, sql) => {
  const pid = fs.readFileSync(path.join(data, 'postgres/data/postmaster.pid'), 'utf8').split('\n')[3].trim(), pass = fs.readFileSync(path.join(data, 'postgres/admin.secret'), 'utf8').trim();
  const all = ['/usr/lib/postgresql/18/bin/psql', '/usr/lib/postgresql/17/bin/psql', '/usr/lib/postgresql/16/bin/psql', 'psql'], bin = all.find(b => b === 'psql' || fs.existsSync(b));
  return execFileSync(bin, ['-h', '127.0.0.1', '-p', pid, '-U', 'lm_admin', db, '-qAt', '-v', 'ON_ERROR_STOP=1', '-f', '-'], { input: sql, env: { ...process.env, PGPASSWORD: pass }, maxBuffer: 1 << 28 }).toString();
};

/* Every text column that holds words, and every such value inside JSON. IDs, kinds and dates stay, or nothing would be shown at all. */
const spoil = db => psql(db, `set session_replication_role = replica;
do $do$ declare c record; n int := 0; m int; w text := $w$${bad}$w$; begin
  for c in select n.nspname s, k.relname t, a.attname a, format_type(a.atttypid, null) ty, a.atttypmod len from pg_attribute a join pg_class k on k.oid = a.attrelid join pg_namespace n on n.oid = k.relnamespace
      where k.relkind = 'r' and n.nspname not in ('pg_catalog', 'information_schema') and a.attnum > 0 and not a.attisdropped and format_type(a.atttypid, null) in ('text', 'jsonb', 'json')
        and not exists (select from pg_index i where i.indrelid = k.oid and i.indisunique and a.attnum = any(i.indkey)) loop
    begin
      if c.ty = 'text' then
        if c.a !~ '(name|note|reason|address|street|city|words|text|detail|message|title|why|says|label|caller|patient|payer|employer|contact|comment|question|answer|summary|subject|body)' or c.a ~ '(_id|_hash|_key|_at|_url|kind|status|email|zone)$' then continue; end if;
        execute format('update %I.%I set %I = %I || $1 where %I <> '''' and %I !~ ''^\\s*[\\[{<]''', c.s, c.t, c.a, c.a, c.a, c.a) using w;
      else
        execute format('update %I.%I set %I = regexp_replace(%I::text, $1, $2, ''g'')::%s', c.s, c.t, c.a, c.a, c.ty) using
          '("(?:[a-z_]*name|note|reason|street|city|words|text|detail|message|title|why|says|label|caller|employer|comment|question|subject|narrative|summary|signer_name)"\\s*:\\s*"[^"\\\\]+)"', '\\1' || replace(replace(w, '\\', '\\\\'), '"', '\\\\"') || '"';
      end if;
      get diagnostics m = row_count; n := n + m;
    exception when others then null; end;
  end loop; raise notice '%', n; create table if not exists public.stress_words(n int); insert into public.stress_words values (n); end $do$; select n from public.stress_words; drop table public.stress_words;`).trim();

const look = p => p.evaluate(() => { const odd = []; const go = r => { for (const e of r.querySelectorAll('*')) { if (e.hasAttribute('onerror') || (e.tagName === 'IMG' && e.getAttribute('src') === 'x')) odd.push((e.parentElement?.outerHTML || e.outerHTML).slice(0, 200)); if (e.shadowRoot) go(e.shadowRoot); } }; go(document); return { ran: !!window.__hit, odd: odd.slice(0, 3), shown: document.body.innerText.includes('onerror=window.__hit') }; });

(async () => {
  const now = await (await fetch(ops + '/status.json')).json(), parts = Object.fromEntries(now.parts.map(p => [p.name, (p.page || '').replace(/\/$/, '')]));
  const every = 'nav button, nav a, [role=tab], tbody tr, summary, main li button, .trip, [data-trip]';
  const sites = {
    access: { gate: true }, app: {}, audits: {}, clients: { gate: true }, collections: {}, core: { gate: true }, dispatch: { nav: 'nav button, .trip, [data-trip]' }, facilities: { gate: true }, gateway: {}, intake: { nav: 'nav button, tbody tr' }, mailroom: { nav: 'nav button, li' }, patients: { gate: true },
    quality: { nav: 'nav button' }, reports: {}, rounds: {}, state: { nav: 'nav button' }, workspace: { nav: 'nav a' },
    crew: { start: ['/desk'], fill: [['ID', 'DSP-CEDAR-1'], ['PIN', '246810']], nav: 'nav button, nav a' },
    charting: { fill: [['ID', 'BAY-101'], ['PIN', '246810']], nav: 'nav button, nav a, main button' },
  };
  // Behind the shared sign-in every part has a door, the ones this file does not know too.
  const door = Object.fromEntries((now.sites || []).filter(x => x.name !== 'signin' && x.name !== 'ops' && parts[x.name]).map(x => [x.name, 'http://' + x.to]));
  const closed = !!(await fetch(parts.access + '/letters').catch(() => null)) && (await fetch((door.dispatch || parts.dispatch) + '/', { redirect: 'manual' }).catch(() => ({ status: 0 }))).status !== 200;
  if (closed) for (const n in door) if (!['crew', 'charting'].includes(n)) sites[n] = { gate: true, door: door[n], nav: every };
  const b = await playwright().chromium.launch(process.env.CHROME ? { executablePath: process.env.CHROME, args: ['--no-sandbox'] } : {});
  let faults = 0, gated = null;
  const names = Object.keys(sites).filter(n => parts[n] && (!only.length || only.includes(n)));
  for (const n of names) { try { const k = spoil('lm_' + n); console.log(n.padEnd(12), k, 'values spoiled'); } catch (e) { console.log(n.padEnd(12), 'has no database to spoil', String(e.stderr || e.message).split('\n')[0].slice(0, 160)); } }
  for (const n of names) {
    const s = sites[n], c = await b.newContext({ bypassCSP: true, serviceWorkers: 'block' }), p = await c.newPage(), seen = new Set(), said = new Set(); p.setDefaultTimeout(6000); p.on('dialog', d => d.dismiss().catch(() => {}));
    const queue = [parts[n] + (s.start ? s.start[0] : '/')]; let pages = 0, shown = 0;
    const check = async where => { pages++; const r = await look(p).catch(() => null); if (!r) return; if (r.shown) shown++; if (r.ran || r.odd.length) for (const o of r.odd.length ? r.odd : ['it ran']) { const k = o.replace(/\d+/g, '#').slice(0, 80); if (said.has(k)) continue; said.add(k); faults++; console.log(`  FOUND ${n} ${where}\n        ${o.replace(/\s+/g, ' ')}`); } };
    try {
      if (s.gate && !gated && parts.access) { /* the made-up owner signs in once, and every gated page is opened with it */
        const pw = fs.readFileSync(path.join(data, 'data/access/sample-password.txt'), 'utf8').trim(), t = await (await fetch(parts.access + '/letters')).text(), code = t.replace(/<[^>]*>/g, ' ').match(/msalinas@\S+[\s\S]*?(\d{6})/)[1];
        const q = await c.newPage(); await q.goto(parts.access + '/signin'); await q.fill('[name=email]', 'msalinas@sample.example'); await q.fill('[name=password]', pw); await q.fill('[name=code]', code); await q.click('button.go'); await q.waitForLoadState('networkidle');
        gated = { cookies: await c.cookies(), links: await q.$$eval('a', l => l.map(a => [a.textContent.trim(), a.href])) }; await q.close();
      }
      if (s.gate && gated && s.door) { await c.addCookies(gated.cookies); queue[0] = s.door + '/'; } else if (s.gate && gated) { await c.addCookies(gated.cookies); const w = { clients: /^Agency clients/, core: /^Billing engine/, patients: /^Patient bills/, facilities: /^Facilit/, access: /^People/ }[n], l = gated.links.find(x => w.test(x[0])); if (l) queue[0] = l[1]; }
      while (queue.length && pages < 60) {
        const u = queue.shift(), k = u.replace(/\d+/g, '#').replace(/[?&][a-z_]+=[^&]*/g, ''); if (seen.has(k)) continue; seen.add(k);
        await p.goto(u, { waitUntil: 'load' }).catch(() => {}); await p.waitForLoadState('networkidle', { timeout: 2500 }).catch(() => {});
        if (s.fill && pages === 0) { for (const [l, v] of s.fill) await p.getByLabel(l, { exact: false }).first().fill(v).catch(() => {}); await p.keyboard.press('Enter'); await p.waitForTimeout(1500); }
        await check(u);
        const host = new URL(u).host; for (const l of await p.$$eval('a[href]', l => l.map(a => a.href)).catch(() => [])) if (l.startsWith('http') && new URL(l).host === host && !/sign-?out|csv|pdf|download/i.test(l)) queue.push(l);
        if (s.nav) for (let i = 0, m = Math.min(await p.locator(s.nav).count().catch(() => 0), 14); i < m; i++) { const e = p.locator(s.nav).nth(i); if (/sign ?out|delete|remove/i.test(await e.innerText().catch(() => ''))) continue; await e.click({ timeout: 1500 }).catch(() => {}); await p.waitForTimeout(350); await check(u + ' button ' + (i + 1)); }
      }
    } catch (e) { console.log(`  ${n}: ${e.message.split('\n')[0]}`); }
    console.log(n.padEnd(12), pages, 'pages,', shown, 'of them show the odd words as words'); await c.close();
  }
  await b.close(); console.log(faults ? `${faults} places turn words into page code` : 'No page turned words into code'); process.exit(faults ? 1 : 0);
})();
