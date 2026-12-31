// Opens every page as each made-up person, at desktop and phone width, and fails on a page
// that errors, is wider than the screen or has a field without a label. Prints invoices too.
//   facilities serve -demo &  node test/pages.js http://127.0.0.1:8130 [folder for pictures]
const { chromium } = require('playwright');
const [site, shots] = process.argv.slice(2);
(async () => {
  const browser = await chromium.launch(), bad = [];
  let pages = 0;
  for (const who of ['demo-morgan', 'demo-billie', 'demo-alex']) {
    const ctx = await browser.newContext(), p = await ctx.newPage();
    p.on('console', m => m.type() === 'error' && bad.push(`${who} ${p.url()}: ${m.text()}`));
    await p.goto(site); await p.click(`form:has([value="${who}"]) button`);
    const seen = new Set(), todo = [p.url()], kinds = {};
    while (todo.length) {
      const u = todo.shift(), kind = new URL(u).pathname.replace(/^\/a\/\w+/, '/a').replace(/\/(trips|facilities|invoices)\/[^/]+/, '/$1/one') + new URL(u).search.replace(/done=\w+/, '');
      if (seen.has(u) || (kinds[kind] = (kinds[kind] || 0) + 1) > (kind.includes('/one') ? 12 : 2)) continue;
      seen.add(u);
      for (const [name, width] of [['desk', 1280], ['phone', 380]]) {
        await p.setViewportSize({ width, height: 850 });
        const r = await p.goto(u); pages++;
        if (r.status() !== 200) bad.push(`${who} ${u}: status ${r.status()}`);
        await p.$$eval('details', l => l.forEach(d => d.open = true));
        const over = await p.evaluate(() => document.documentElement.scrollWidth - innerWidth);
        if (over > 1) bad.push(`${who} ${u} at ${width}: ${over} px too wide`);
        const mute = await p.evaluate(() => [...document.querySelectorAll('input:not([type=hidden]),select,textarea')].filter(e => !e.labels?.length && !e.getAttribute('aria-label')).map(e => e.name));
        if (mute.length) bad.push(`${who} ${u}: no label on ${mute}`);
        const n = `${shots}/${who}${kind.replace(/\W+/g, '-')}-${kinds[kind]}`;
        if (shots && name === 'desk' && kind.endsWith('/invoices/one')) await p.pdf({ path: n + '.pdf', format: 'Letter', margin: { top: '15mm', bottom: '15mm', left: '15mm', right: '15mm' } });
        if (shots) { if (!kind.includes('contract')) await p.$$eval('details', l => l.forEach(d => d.open = false)); await p.screenshot({ path: `${n}-${name}.png`, fullPage: true }); }
      }
      for (const h of await p.$$eval('a[href]', a => a.map(x => x.href))) if (h.startsWith(site) && !/\/csv$/.test(h)) todo.push(h.split('#')[0]);
    }
    await ctx.close();
  }
  await browser.close();
  console.log(`${pages} page views`); [...new Set(bad)].slice(0, 40).forEach(b => console.log('  ' + b)); process.exit(bad.length ? 1 : 0);
})();
