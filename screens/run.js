/* Checks every screen that "together show" opens, and any others named in sites.json.
     cd together && go run . show            (leave it running)
     AXE=path/to/axe.min.js node screens/run.js [part ...]
   Writes out/report.json and out/report.md. */
const fs = require('fs'), path = require('path');
const { browser } = require('./open'), { walk } = require('./walk'), { axeFrom } = require('./checks');
const hub = process.env.HUB || 'http://127.0.0.1:8090', out = path.join(__dirname, 'out'), only = process.argv.slice(2);
const words = s => s.replace(/<[^>]+>/g, ' ').replace(/&#39;/g, "'").replace(/&amp;/g, '&').replace(/\s+/g, ' ').trim();

/* The first page lists the screens with their sign-ins, and the codes change every half minute, so it is read again each time. */
const list = async () => { const h = await (await fetch(hub)).text(); return [...h.matchAll(/<li>([\s\S]*?)<\/li>/g)].map(m => ({ url: m[1].match(/href="([^"]+)"/)?.[1], text: words(m[1]) })).filter(x => x.url); };
const entry = async re => (await list()).find(x => re.test(x.text));

const fromHub = async () => {
  const at = async re => (await entry(re))?.url, l = [];
  const add = (part, name, url, more = {}) => url && l.push({ part, name, url, ...more });
  const agency = re => async p => {
    for (let i = 0; i < 3; i++) { /* a code works once, so a second try waits for the next */
      const m = (await entry(re)).text.match(/Sign in with (\S+) (\S+) and the code (\d{6})/);
      await p.getByLabel('Email').fill(m[1]); await p.getByLabel('Password').fill(m[2]); await p.getByLabel(/^Six-digit code/).fill(m[3]); await p.keyboard.press('Enter'); await p.waitForTimeout(800);
      if (!/signin/.test(p.url())) return; await p.waitForTimeout(20000);
    }
    throw new Error('could not sign in');
  };
  add('patients', "a patient's bill", await at(/^The patient/), { sign: async p => { const m = (await entry(/^The patient/)).text.match(/code is (\S+)\s*, and that patient was born on (\d\d)\/(\d\d)\/(\d{4})/); await p.fill('#code', m[1]); await p.fill('#birth', `${m[4]}-${m[2]}-${m[3]}`); await p.keyboard.press('Enter'); } });
  add('clients', 'an agency', await at(/^The agencies' pages, as BAY/), { sign: agency(/^The agencies' pages, as BAY/) });
  add('clients', 'the billing company', await at(/as our biller/), { sign: agency(/as our biller/) });
  const crew = async p => { const m = (await entry(/^Charting/)).text.match(/as (\S+) with the PIN (\d+)/); await p.getByLabel(/Crew ID/).fill(m[1]); await p.getByLabel(/PIN/).fill(m[2]); await p.keyboard.press('Enter'); await p.waitForTimeout(2000); };
  add('charting', 'a crew', await at(/^Charting/), { sign: crew, workers: 'allow' });
  add('charting', 'a crew, inside a chart', await at(/^Charting/), { workers: 'allow', stay: true, nav: 'nav button', within: 'main button.pick, main button.plain', max: 24, sign: async p => {
    await crew(p); await p.getByRole('button', { name: 'New chart' }).click(); await p.waitForTimeout(500);
    await p.locator('input[name=unit]').first().check({ force: true }); await p.locator('input[name=run]').fill('R-' + Date.now() % 1e6); await p.getByRole('button', { name: 'Start chart' }).click(); await p.waitForTimeout(1500);
    if (!await p.locator('nav button').count()) throw new Error('no chart was opened');
  } });
  add('app', 'the company', await at(/^The whole company/));
  add('workspace', 'a biller', await at(/^The biller/), { max: 16 });
  add('dispatch', 'a dispatcher', await at(/^Dispatch/), { nav: 'nav button', max: 14 });
  add('mailroom', 'the mail desk', await at(/^The mailroom/), { nav: 'nav button, [role=tab], main button', max: 12 });
  return l;
};

/* A made-up sign-in's second step: totp:SECRET is what an authenticator shows, letter:PAGE WHO is on the page of made-up letters. */
const secret = async v => {
  if (v.startsWith('totp:')) {
    const bits = [...v.slice(5)].map(c => 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0')).join(''), key = Buffer.from(bits.match(/.{8}/g).map(b => parseInt(b, 2)));
    const t = Buffer.alloc(8); t.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30000))); const h = require('crypto').createHmac('sha1', key).update(t).digest(), o = h[19] & 15; return String((h.readUInt32BE(o) & 0x7fffffff) % 1e6).padStart(6, '0');
  }
  if (v.startsWith('letter:')) { const [page, who] = v.slice(7).split(' '); for (let i = 0; i < 100; i++) { const m = (await (await fetch(page)).text()).match(new RegExp(who + '@[^]*?>(\\d{6})<')); if (m) return m[1]; await new Promise(r => setTimeout(r, 200)); } }
  return v;
};

/* Others: a list of { part, name, url, nav, max, start, fill: [[label, text], ...] }. fill signs in. */
const others = () => { const f = process.env.SITES || path.join(__dirname, 'sites.json'); return fs.existsSync(f) ? JSON.parse(fs.readFileSync(f)).map(s => ({ ...s, sign: (s.fill || s.press) && (async p => { if (s.press) { await p.getByRole('button', { name: new RegExp(s.press) }).first().click(); await p.waitForTimeout(1000); return; } for (const [k, v] of s.fill) await p.getByLabel(new RegExp(k, 'i')).first().fill(await secret(v)); await p.keyboard.press('Enter'); await p.waitForTimeout(1500); }) })) : []; };

/* The same fault on many pages is one line. */
const plain = s => String(s || '').replace(/"[^"]*"/g, '""').replace(/\d+/g, '*').slice(0, 90);
const group = l => { const m = new Map(); for (const f of l) { const k = [f.part, f.rule, f.what.replace(/\d+/g, '*'), f.check === 'outside' ? plain((f.where || '').match(/^<\w+[^>]*?class="[^"]*"|^<\w+/)?.[0]) + f.how : plain(f.where)].join('|'), g = m.get(k) || { ...f, pages: new Set() }; g.pages.add(f.page + (f.dialog ? ' (a dialog)' : '')); m.set(k, g); } return [...m.values()].map(g => ({ ...g, pages: [...g.pages] })); };
exports.group = group;

const markdown = (sites, l) => {
  const s = ['# What the screens check found', '', `Checked on ${new Date().toISOString().slice(0, 10)}. ${sites.reduce((n, x) => n + x.pages.length, 0)} kinds of page in ${new Set(sites.map(x => x.part)).size} parts.`, '', '| Part | Seen as | Kinds of page | Findings |', '|---|---|---:|---:|'];
  for (const x of sites) s.push(`| \`${x.part}\` | ${x.name} | ${x.pages.length} | ${l.filter(f => f.part === x.part && f.site === x.name).length} |`);
  for (const part of [...new Set(l.map(f => f.part))]) { s.push('', `## \`${part}\``, ''); for (const f of l.filter(f => f.part === part)) s.push(`- **${f.what}** (${f.rule}${f.how ? ', ' + f.how : ''}). On ${f.pages.slice(0, 3).map(p => '`' + p + '`').join(', ')}${f.pages.length > 3 ? ` and ${f.pages.length - 3} more` : ''}: \`${String(f.where || '').replace(/[`\n]/g, ' ').slice(0, 200)}\``); }
  return s.join('\n') + '\n';
};

if (require.main === module) (async () => {
  const axe = axeFrom(process.env.AXE); if (!axe) console.log('AXE is not set, so colors, names and roles are not checked.');
  let sites = [...await fromHub().catch(() => (console.log(hub + ' does not answer. Only sites.json is checked.'), [])), ...others()].filter(s => !only.length || only.includes(s.part));
  const b = await browser(), done = [], found = [];
  for (const s of sites) {
    console.log(`${s.part}, as ${s.name}`);
    try { const r = await walk(b, s, axe, console.log); found.push(...r.found); done.push({ part: s.part, name: s.name, pages: r.pages, errors: r.errors }); for (const e of r.errors) found.push({ part: s.part, site: s.name, page: '', check: 'walk', rule: 'none', what: 'A script error: ' + e, where: '' }); }
    catch (e) { console.log('  FAILED ' + e.message.split('\n')[0]); found.push({ part: s.part, site: s.name, page: '', check: 'walk', rule: 'none', what: 'Could not be opened: ' + e.message.split('\n')[0], where: '' }); done.push({ part: s.part, name: s.name, pages: [], errors: [] }); }
  }
  await b.close(); const l = group(found); fs.mkdirSync(out, { recursive: true });
  fs.writeFileSync(path.join(out, 'report.json'), JSON.stringify({ sites: done, findings: l }, null, 1)); fs.writeFileSync(path.join(out, 'report.md'), markdown(done, l));
  console.log(`\n${l.length} findings on ${done.reduce((n, x) => n + x.pages.length, 0)} kinds of page. See out/report.md`); process.exit(l.length ? 1 : 0);
})();
