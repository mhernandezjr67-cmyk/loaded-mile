/* Walks one part's pages and checks each kind of page once.
   A kind is the address with numbers and long IDs taken out, so 500 trips are one page. */
const { all } = require('./checks');
const kind = u => { const x = new URL(u), hash = x.hash; return (x.pathname + hash).replace(/[A-Z]{2,4}-[\w-]*\d[\w-]*/g, '*').replace(/%[0-9A-F]{2}/g, '~').replace(/~[\w~-]+/g, '~*').replace(/[A-Za-z_-]*\d[\w-]{5,}/g, '*').replace(/\d+/g, '*').replace(/\/(BAY|CFA|NLM)(?=\/|$)/g, '/AGENCY') + [...x.searchParams.keys()].sort().map(k => '?' + k).join(''); };
const never = /sign ?out|log ?out|delete|remove|erase|stop everything|reset|start over|close the month|download|export|print/i;

const settle = async p => { await p.waitForLoadState('load').catch(() => {}); await p.waitForLoadState('networkidle', { timeout: 2500 }).catch(() => {}); await p.waitForTimeout(250); };

/* A dialog must take the focus, close with Escape and give the focus back. */
const dialogs = async (p, axe, within, most = 4) => {
  const out = [], open = () => p.evaluate(() => { const d = [...document.querySelectorAll('dialog[open],[role=dialog],[role=alertdialog],[aria-modal=true]')].filter(window.__seen).pop(); return d ? { name: window.__name(d), inside: d.contains(document.activeElement), label: !!(d.getAttribute('aria-label') || d.getAttribute('aria-labelledby')) } : null; });
  if (await open()) return out;
  const n = await p.evaluate(([no, css]) => { const re = new RegExp(no, 'i'), l = [...document.querySelectorAll(css)].filter((e, i, a) => a.indexOf(e) === i && window.__seen(e) && !e.disabled && !(e.type === 'submit' && e.form) && !re.test(e.innerText + (e.getAttribute('aria-label') || '')) && !e.closest('nav,[role=tablist]')); l.forEach((e, i) => { e.dataset.screensButton = i; }); return l.length; }, [never.source, within || 'main button, header button, button']);
  let found = 0; const at = p.url();
  for (let i = 0; i < Math.min(n, 14) && found < most; i++) {
    const b = p.locator(`[data-screens-button="${i}"]`).first(); if (!await b.isVisible().catch(() => false)) continue;
    const name = await b.evaluate(e => window.__name(e)).catch(() => ''); await b.focus().catch(() => {}); await p.keyboard.press('Enter'); await p.waitForTimeout(300);
    if (p.url() !== at) { await p.goto(at); await settle(p); return out; }
    const d = await open().catch(() => null); if (!d) continue; found++;
    if (!d.inside) out.push({ check: 'dialogs', rule: '2.4.3', what: 'A dialog opens and the focus stays behind it', where: `${d.name}, opened by ${name}` });
    if (!d.label) out.push({ check: 'dialogs', rule: '4.1.2', what: 'A dialog has no name', where: d.name });
    out.push(...(await all(p, axe)).map(x => ({ ...x, dialog: d.name })));
    await p.evaluate(() => { window.__top = null; });
    await p.evaluate(() => { const d = [...document.querySelectorAll('dialog[open],[role=dialog]')].filter(window.__seen).pop(); (d?.querySelector('button,input,a[href],select,textarea') || d)?.focus(); }); await p.keyboard.press('Escape'); await p.waitForTimeout(250);
    if (await open().catch(() => null)) { out.push({ check: 'dialogs', rule: '2.1.2', what: 'Escape does not close the dialog', where: d.name }); await p.goto('about:blank'); await p.goto(at); await settle(p); return out; }
    const back = await b.evaluate(e => e === document.activeElement || e.contains(document.activeElement)).catch(() => true);
    if (!back && await b.isVisible().catch(() => false)) out.push({ check: 'dialogs', rule: '2.4.3', what: 'After the dialog closes the focus is lost', where: `opened by ${name}` });
  }
  return out;
};

/* site: { part, name, url, sign: async p => {}, max, nav: css of buttons that change the view, start: [more addresses] } */
exports.walk = async (browser, site, axe, say) => {
  const c = await browser.newContext({ viewport: { width: 1280, height: 860 }, bypassCSP: true, serviceWorkers: site.workers || "block" }), p = await c.newPage(), found = [], pages = [], errors = [];
  p.on('pageerror', e => errors.push(e.message)); p.on('dialog', d => d.dismiss().catch(() => {})); p.setDefaultTimeout(8000);
  const look = async (label) => {
    const t = Date.now(), r = await all(p, axe); let d = []; try { d = await dialogs(p, axe, site.within); } catch (e) { d = [{ check: 'dialogs', rule: 'none', what: 'The check itself failed: ' + e.message.split('\n')[0], where: '' }]; }
    const said = new Set(r.map(x => x.rule + x.what + x.where)); /* what the page has, its dialogs need not repeat */
    for (const x of [...r, ...d.filter(x => !said.has(x.rule + x.what + x.where))]) found.push({ part: site.part, site: site.name, page: label, ...x });
    pages.push(label); say(`  ${label}  ${r.length + d.length} found, ${Date.now() - t} ms`);
  };
  await p.goto(site.url); await settle(p);
  if (site.sign) { await look('sign-in'); await p.goto(site.url); await settle(p); await site.sign(p); await settle(p); }
  const queue = [p.url(), ...(site.start || []).map(u => new URL(u, site.url).href)], seen = new Set(), host = new URL(p.url()).host;
  while (queue.length && pages.length < (site.max || 40)) {
    const u = queue.shift(), k = kind(u); if (seen.has(k)) continue; seen.add(k);
    try {
      if (p.url() !== u) { const r = await p.goto(u).catch(e => { if (/Download is starting/.test(e.message)) return 'file'; throw e; }); if (r === 'file') continue; /* a file, not a page */ if (r && !/html/.test(r.headers()['content-type'] || 'html')) continue; } await settle(p);
      if (new URL(p.url()).host !== host) continue;
      const real = kind(p.url()); if (real !== k) { if (seen.has(real)) continue; seen.add(real); }
      const links = await p.evaluate(no => { const re = new RegExp(no, 'i'); return [...document.querySelectorAll('a[href]')].filter(a => !a.hasAttribute('download') && !re.test(a.innerText)).map(a => a.hash.length > 1 && a.href.split('#')[0] === location.href.split('#')[0] && document.getElementById(a.hash.slice(1)) ? '' : a.href); }, never.source);
      for (const l of links) if (l.startsWith('http') && new URL(l).host === host && !seen.has(kind(l))) queue.push(l);
      await look(real);
      if (site.nav) {
        if (!site.stay) { await p.goto(p.url()); await settle(p); } /* some programs forget where they were */
        const n = await p.locator(site.nav).count();
        for (let i = 0; i < n && pages.length < (site.max || 40); i++) {
          const b = p.locator(site.nav).nth(i); if (!await b.isVisible().catch(() => false)) continue;
          const w = (await b.innerText().catch(() => '')).trim().replace(/\s+/g, ' ').replace(/\d+/g, '*').slice(0, 30), id = real + ' > ' + w; if (never.test(w) || seen.has(id)) continue; seen.add(id);
          await b.click().catch(() => {}); await settle(p); const now = kind(p.url()); if (now !== real) { if (seen.has(now)) continue; seen.add(now); }
          await look(id);
        }
      }
    } catch (e) { found.push({ part: site.part, site: site.name, page: k, check: 'walk', rule: 'none', what: 'The page could not be checked: ' + e.message.split('\n')[0], where: '' }); await p.goto('about:blank').catch(() => {}); }
  }
  await c.close(); return { found, pages, errors: [...new Set(errors)] };
};
