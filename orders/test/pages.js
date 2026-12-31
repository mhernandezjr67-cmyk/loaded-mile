// Opens every page as people of a facility, as the office and as a physician with a link, at desktop
// and phone width, and fails on a page that errors, is wider than the screen or has a field without a label.
//   orders demo > logins.txt; LM_ORDERS_KEY=a-made-up-key-for-this-test orders serve -demo &
//   LM_ORDERS_KEY=a-made-up-key-for-this-test node test/pages.js http://127.0.0.1:8200 logins.txt [folder for pictures]
const { chromium } = require('playwright'), { createHmac } = require('crypto'), fs = require('fs');
const [site, logins, shots] = process.argv.slice(2);
const code = secret => {
  let bits = ''; for (const c of secret) bits += 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0');
  const key = Buffer.from(bits.match(/.{8}/g).map(b => parseInt(b, 2))), t = Buffer.alloc(8);
  t.writeBigInt64BE(BigInt(Math.floor(Date.now() / 30000)));
  const h = createHmac('sha1', key).update(t).digest();
  return String((h.readUInt32BE(h[19] & 15) & 0x7fffffff) % 1e6).padStart(6, '0');
};
(async () => {
  const browser = await chromium.launch(), bad = [];
  let pages = 0;
  const look = async (p, who, u, name) => {
    let body = '';
    for (const [size, width] of [['desk', 1280], ['phone', 320]]) {
      await p.setViewportSize({ width, height: 850 });
      if (u) { const r = await p.goto(u); if (r.status() !== 200) bad.push(`${who} ${u}: status ${r.status()}`); }
      pages++;
      if (shots) await p.screenshot({ path: `${shots}/${who}-${name}-${size}.png`, fullPage: true });
      await p.$$eval('details', l => l.forEach(d => d.open = true));
      const over = await p.evaluate(() => document.documentElement.scrollWidth - innerWidth);
      if (over > 1) bad.push(`${who} ${p.url()} at ${width}: ${over} px too wide`);
      const mute = await p.evaluate(() => [...document.querySelectorAll('input:not([type=hidden]),select,textarea')].filter(e => !e.labels?.length && !e.getAttribute('aria-label')).map(e => e.name));
      if (mute.length) bad.push(`${who} ${p.url()}: no label on ${mute}`);
      if (shots && size === 'desk' && name.includes('print')) await p.pdf({ path: `${shots}/${who}-${name}.pdf`, format: 'Letter', margin: { top: '15mm', bottom: '15mm', left: '15mm', right: '15mm' } });
    }
    await p.setViewportSize({ width: 1280, height: 850 });
    return body;
  };
  const crawl = async (p, who, from) => {
    const seen = new Set(), todo = [from], kinds = {};
    while (todo.length) {
      const u = todo.shift(), kind = new URL(u).pathname.replace(/(ORD|FAC)-\w+/, '$1').replace(/\W+/g, '-');
      if (seen.has(u) || (kinds[kind] = (kinds[kind] || 0) + 1) > 8) continue;
      seen.add(u);
      await look(p, who, u, `${kind}-${kinds[kind]}`);
      for (const h of await p.$$eval('a[href]', a => a.map(x => x.href))) if (h.startsWith(site)) todo.push(h.split('#')[0]);
    }
  };
  const open = async who => { const p = await (await browser.newContext()).newPage(); p.on('console', m => m.type() === 'error' && !m.text().includes('status of 400') && bad.push(`${who} ${p.url()}: ${m.text()}`)); return p; };
  for (const [email, , password, secret] of fs.readFileSync(logins, 'utf8').split('\n').filter(l => /@/.test(l)).map(l => l.split(/ {2,}/).length > 3 ? l.split(/ {2,}/) : [l.slice(0, 28).trim(), l.slice(29, 55).trim(), l.slice(56, 74).trim(), l.slice(75).trim()])) {
    const who = email.split('@')[0], p = await open(who);
    await p.goto(site); if (who === 'nora') await look(p, who, site, 'signin');
    await p.goto(site); await p.fill('#e', email); await p.fill('#p', password); await p.fill('#c', code(secret)); await p.click('main button');
    await p.waitForSelector('text=Sign out');
    await crawl(p, who, site + '/');
    if (who === 'nora') { // an order from the empty form to the physician's link, with the keyboard's help only where a person would
      await p.goto(site + '/new');
      await p.fill('[name=name]', 'Gail Sample'); await p.fill('[name=born]', '1939-04-05'); await p.selectOption('[name=place]', { label: 'Mercy Sample Hospital' });
      await p.fill('[name=day]', new Date(Date.now() + 5 * 864e5).toISOString().slice(0, 10)); await p.fill('[name=pickup]', '10:30'); await p.fill('[name=reason]', 'X-ray');
      for (const n of ['sit', 'up', 'walk']) await p.check(`[name=${n}][value=no]`);
      await p.fill('[name=why]', 'Left hip'); await p.click('text=Next: check it');
      await p.waitForSelector('[role=alert]'); await look(p, who, null, 'form-with-a-mistake');
      await p.fill('[name=why]', 'Left hip broken two weeks ago, cannot bear any weight on it'); await p.click('text=Next: check it');
      await p.waitForSelector('text=Order this ride'); await look(p, who, null, 'draft'); await p.click('text=Order this ride');
      await p.waitForSelector('text=Ordered.'); await look(p, who, null, 'ordered');
      await p.click('summary:has-text("Add a physician")').catch(() => {});
      const f = p.locator('form[action$="/physician"]'); if (!await f.locator('[name=name]').isVisible()) await p.click('summary:has-text("Add a physician")');
      await f.locator('[name=name]').fill('Mel Sample'); await f.locator('[name=npi]').fill('1003000126'); await f.locator('[name=email]').fill('mel@clinic.example'); await f.locator('button').click();
      await p.waitForSelector('text=The link is on its way');
      const l = await (await fetch(site + '/v1/events?limit=1000', { headers: { Authorization: 'Bearer ' + process.env.LM_ORDERS_KEY } })).json();
      const link = JSON.stringify(l).match(/\/sign\/[\w-]{43}(?!.*\/sign\/)/)[0], q = await open('physician');
      await look(q, 'physician', site + link, 'link');
      await q.check('[name=agree]'); await q.fill('[name=typed]', 'Mel Sample'); await q.click('button[value=sign]'); await q.waitForSelector('text=It is signed'); await look(q, 'physician', null, 'thanks');
    }
  }
  for (const who of ['demo-morgan', 'demo-billie', 'demo-robin']) {
    const p = await open(who);
    await p.goto(site + '/office'); if (who === 'demo-morgan') await look(p, who, null, 'who');
    await p.click(`form:has([value="${who}"]) button`);
    await crawl(p, who, site + '/office');
  }
  await browser.close();
  console.log(`${pages} page views`); [...new Set(bad)].slice(0, 40).forEach(b => console.log('  ' + b)); process.exit(bad.length ? 1 : 0);
})();
