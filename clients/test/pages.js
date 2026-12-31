// Opens every page as each role, at desktop and phone width, and fails on a page
// that errors, scrolls sideways or has a control nobody can name.
//   node test/pages.js http://127.0.0.1:8112 demo-output.txt [folder for pictures]
const { chromium } = require('playwright'), crypto = require('crypto'), fs = require('fs');
const [site, file, shots] = process.argv.slice(2);
const logins = fs.readFileSync(file, 'utf8').split('\n').map(l => l.match(/^\s+(\w+)\s+(\S+@\S+)\s+password (\S+)\s+authenticator secret (\S+)/)).filter(Boolean).map(m => ({ role: m[1], email: m[2], pw: m[3], secret: m[4] }));
const code = s => {
  let bits = ''; for (const c of s) bits += 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0');
  const key = Buffer.from(bits.match(/.{8}/g).map(b => parseInt(b, 2)));
  const m = Buffer.alloc(8); m.writeBigInt64BE(BigInt(Math.floor(Date.now() / 30000)));
  const h = crypto.createHmac('sha1', key).update(m).digest(), at = h[19] & 15;
  return String((h.readUInt32BE(at) & 0x7fffffff) % 1000000).padStart(6, '0');
};
(async () => {
  const browser = await chromium.launch(), bad = [];
  let pages = 0;
  for (const l of [logins[0], logins[2], logins[3], logins[4]]) {
    const ctx = await browser.newContext(), p = await ctx.newPage();
    p.on('console', m => m.type() === 'error' && bad.push(`${l.role} ${p.url()}: ${m.text()}`));
    await p.goto(site); await p.fill('[name=email]', l.email); await p.fill('[name=password]', l.pw); await p.fill('[name=code]', code(l.secret));
    await p.click('button[type=submit], form button');
    const seen = new Set(), todo = [p.url()], kinds = {};
    while (todo.length) {
      const u = todo.shift(), kind = new URL(u).pathname.replace(/^\/a\/\w+/, '/a').replace(/\/(trips|papers|statements|invoices)\/[^/]+$/, '/$1/one') + (u.includes('?') ? '?' : '');
      if (seen.has(u) || (kinds[kind] = (kinds[kind] || 0) + 1) > 2) continue;
      seen.add(u);
      for (const [name, width] of [['desk', 1280], ['phone', 380]]) {
        await p.setViewportSize({ width, height: 850 });
        const r = await p.goto(u); pages++;
        if (r.status() !== 200) bad.push(`${l.role} ${u}: status ${r.status()}`);
        const over = await p.evaluate(() => document.documentElement.scrollWidth - innerWidth);
        if (over > 1) bad.push(`${l.role} ${u} at ${width}: ${over} px too wide`);
        const mute = await p.evaluate(() => [...document.querySelectorAll('input:not([type=hidden]),select,textarea')].filter(e => !e.labels?.length && !e.getAttribute('aria-label')).map(e => e.name));
        if (mute.length) bad.push(`${l.role} ${u}: no label on ${mute}`);
        if (shots && name === 'desk' && /\/(statements|invoices)\/one$/.test(kind)) {
          const pdf = await p.pdf({ path: `${shots}/${l.role}${kind.replace(/\W+/g, '-')}-${kinds[kind]}.pdf`, format: 'Letter', margin: { top: '15mm', bottom: '15mm', left: '15mm', right: '15mm' } });
          const n = (pdf.toString('latin1').match(/\/Type\s*\/Page\b/g) || []).length;
          if (n > 2) bad.push(`${l.role} ${u}: prints on ${n} pages`);
        }
        if (shots && kinds[kind] === 1) await p.screenshot({ path: `${shots}/${l.role}${kind.replace(/\W+/g, '-')}-${name}.png`, fullPage: true });
      }
      for (const h of await p.$$eval('a[href]', a => a.map(x => x.href))) if (h.startsWith(site) && !/\/csv$|\/files\//.test(h)) todo.push(h.split('#')[0]);
    }
    await ctx.close();
  }
  await browser.close();
  console.log(`${pages} page views`); bad.forEach(b => console.log('  ' + b)); process.exit(bad.length ? 1 : 0);
})();
