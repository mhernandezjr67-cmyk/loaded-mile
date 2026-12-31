/* The checks. Each runs in the page and returns a list of { rule, what, where, how }.
   Rule names are from WCAG 2.1, levels A and AA. */
const fs = require('fs');

/* How a finding names an element, so that somebody can find it in the code. */
const names = () => {
  window.__name = e => {
    if (!e || e === document.body) return 'the page';
    const t = e.tagName.toLowerCase(), id = e.id ? '#' + e.id : '', c = [...e.classList].slice(0, 2).map(x => '.' + x).join('');
    const w = (e.getAttribute('aria-label') || e.innerText || e.value || e.placeholder || '').trim().replace(/\s+/g, ' ').slice(0, 40);
    return t + id + c + (w ? ` "${w}"` : '');
  };
  /* While a dialog is open, only the dialog counts: the rest is covered and out of reach. */
  window.__top = [...document.querySelectorAll('dialog:modal,[aria-modal=true]')].filter(e => e.getBoundingClientRect().width > 0).pop() || null;
  window.__seen = e => { if (window.__top && !window.__top.contains(e)) return false; const r = e.getBoundingClientRect(), s = getComputedStyle(e); return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none' && !e.closest('[inert],[aria-hidden=true]') && (!e.checkVisibility || e.checkVisibility()); };
};

const outside = async (p, axe) => {
  if (!axe) return [];
  await p.evaluate(axe);
  const l = await p.evaluate(() => window.axe.run(document, { resultTypes: ['violations'], runOnly: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] }).then(r => r.violations.map(v => ({ id: v.id, help: v.help, tags: v.tags, nodes: v.nodes.slice(0, 3).map(n => n.html.slice(0, 160) + (n.any[0]?.data?.contrastRatio ? ` (contrast ${n.any[0].data.contrastRatio}, needs ${n.any[0].data.expectedContrastRatio})` : '')), count: v.nodes.length }))));
  return l.map(v => ({ rule: (v.tags.find(t => /^wcag\d{3,}$/.test(t)) || '').replace(/^wcag(\d)(\d)(\d+)$/, '$1.$2.$3') || v.id, what: v.help, where: v.nodes[0], how: v.id, count: v.count }));
};

/* Everything a mouse can use must be reachable with Tab, show where it is, and let go again. */
const keyboard = async (p, most = 90) => {
  const out = [], total = await p.evaluate(() => {
    const l = [...document.querySelectorAll('a[href],button,input,select,textarea,summary,[tabindex]:not([tabindex="-1"]),[onclick],[role=button],[role=link],[role=tab],[role=checkbox]')].filter(e => window.__seen(e) && !e.disabled && e.type !== 'hidden' && !e.closest('dialog:not([open])'));
    l.forEach((e, i) => { e.dataset.screensKey = i; }); document.activeElement?.blur?.(); window.scrollTo(0, 0); return l.length;
  });
  const got = new Set(), faint = []; let stuck = 0, last = null;
  for (let i = 0; i < Math.min(total * 2 + 10, most); i++) {
    await p.keyboard.press('Tab');
    const x = await p.evaluate(() => {
      let e = document.activeElement; while (e?.shadowRoot?.activeElement) e = e.shadowRoot.activeElement;
      if (!e || e === document.body) return null;
      const s = getComputedStyle(e), r = e.getBoundingClientRect(), ring = (s.outlineStyle !== 'none' && parseFloat(s.outlineWidth) >= 1) || s.boxShadow !== 'none';
      const now = [s.outline, s.boxShadow, s.backgroundColor, s.borderColor, s.textDecorationLine, s.color].join('|');
      const box = e.closest('label') || e.parentElement, near = box ? getComputedStyle(box) : null, about = near ? [near.outline, near.boxShadow, near.backgroundColor, near.borderColor].join('|') : '';
      return { k: e.dataset?.screensKey, name: window.__name(e), ring, now, about, parts: e.tagName === 'INPUT' && /date|time|month|week/.test(e.type), off: r.bottom < 0 || r.top > innerHeight || r.right < 0 || r.left > innerWidth, tiny: r.width < 2 || r.height < 2 };
    });
    if (!x) { if (got.size) break; continue; }
    if (x.k != null && got.has(x.k)) { if (x.k === last && ++stuck > (x.parts ? 8 : 2)) { out.push({ rule: '2.1.2', what: 'The Tab key cannot leave it', where: x.name }); break; } if (x.k !== last) break; } else if (x.k != null) got.add(x.k);
    if (!x.ring && x.k != null && x.k !== last) faint.push(x); /* inside a date box the browser draws its own mark */
    if (x.k !== last) stuck = 0;
    last = x.k;
    if (x.off && !x.tiny) out.push({ rule: '2.4.7', what: 'It has the focus but is outside the window', where: x.name });
  }
  /* No outline: maybe it shows some other way. Compare with how it looks at rest. */
  await p.evaluate(() => document.activeElement?.blur?.()); await p.waitForTimeout(250);
  for (const f of faint.slice(0, 40)) {
    const rest = await p.evaluate(k => { const e = document.querySelector(`[data-screens-key="${k}"]`); if (!e) return null; const s = getComputedStyle(e), b = e.closest('label') || e.parentElement, n = getComputedStyle(b); return [[s.outline, s.boxShadow, s.backgroundColor, s.borderColor, s.textDecorationLine, s.color].join('|'), [n.outline, n.boxShadow, n.backgroundColor, n.borderColor].join('|')]; }, f.k);
    if (rest && rest[0] === f.now && rest[1] === f.about) out.push({ rule: '2.4.7', what: 'Nothing shows that it has the focus', where: f.name });
  }
  if (total * 2 + 10 <= most) {
    const missed = await p.evaluate(g => [...document.querySelectorAll('[data-screens-key]')].filter(e => !g.includes(e.dataset.screensKey) && window.__seen(e) && e.tabIndex >= 0 === false && !e.closest('[role=tablist],[role=radiogroup],[role=listbox],[role=grid],[role=menu],[role=toolbar],[role=tree]') && !(e.type === 'radio') && !e.querySelector('a[href],button,input,select,textarea') && !e.closest('a[href],button,label')).map(window.__name), [...got]);
    for (const m of missed.slice(0, 5)) out.push({ rule: '2.1.1', what: 'A mouse can use it and the keyboard cannot reach it', where: m, count: missed.length });
  }
  return out;
};

/* 320 pixels is a page at 400% zoom, or a small phone. It must not need sideways scrolling. */
const reflow = async p => {
  const was = p.viewportSize(); await p.setViewportSize({ width: 320, height: 640 }); await p.waitForTimeout(200);
  const l = await p.evaluate(() => {
    const root = document.scrollingElement, over = root.scrollWidth - root.clientWidth; if (over <= 10 || window.__top) return []; /* a few stray pixels hurt nobody */
    const inside = e => { for (let x = e.parentElement; x && x !== document.body; x = x.parentElement) if (/auto|scroll|hidden|clip/.test(getComputedStyle(x).overflowX)) return true; return false; };
    const wide = [...document.body.querySelectorAll('*')].filter(e => e.getBoundingClientRect().right > root.clientWidth + 1 && e.getBoundingClientRect().width > 0 && !inside(e)).sort((a, b) => b.getBoundingClientRect().right - a.getBoundingClientRect().right);
    return [{ rule: '1.4.10', what: `At 400% zoom the page is ${over} pixels too wide`, where: window.__name(wide.find(e => !wide.some(c => c !== e && e.contains(c))) || wide[0] || [...document.body.querySelectorAll('*')].filter(e => e.clientWidth && e.scrollWidth > e.clientWidth + 1 && getComputedStyle(e).overflowX === 'visible').pop()) }];
  });
  await p.setViewportSize(was); return l;
};

/* People may set wider letters and lines. No words may be cut off. */
const spacing = async p => {
  const cut = () => p.evaluate(() => [...document.body.querySelectorAll('*')].filter(e => window.__seen(e) && [...e.childNodes].some(n => n.nodeType === 3 && n.data.trim()) && /hidden|clip/.test(getComputedStyle(e).overflow) && getComputedStyle(e).textOverflow !== 'ellipsis' && e.clientHeight > 4 && (e.scrollHeight > e.clientHeight + 2 || e.scrollWidth > e.clientWidth + 2)).map(window.__name));
  const before = new Set(await cut()), s = await p.addStyleTag({ content: '*{line-height:1.5!important;letter-spacing:.12em!important;word-spacing:.16em!important}p{margin-bottom:2em!important}' });
  await p.waitForTimeout(100); const after = (await cut()).filter(x => !before.has(x)); await s.evaluate(e => e.remove());
  return after.length ? [{ rule: '1.4.12', what: 'With wider letters and lines its words are cut off', where: after[0], count: after.length }] : [];
};

const basics = p => p.evaluate(() => {
  const out = [], h = [...document.querySelectorAll('h1,h2,h3,h4,h5,h6,[role=heading]')].filter(window.__seen);
  if (!document.title.trim()) out.push({ rule: '2.4.2', what: 'The page has no title', where: 'title' });
  if (!document.documentElement.lang) out.push({ rule: '3.1.1', what: 'The page does not say its language', where: 'html' });
  if (!h.length && !window.__top) out.push({ rule: '2.4.6', what: 'The page has no heading', where: 'the page' });
  if (/user-scalable\s*=\s*(no|0)|maximum-scale\s*=\s*1(\.0)?\b/.test(document.querySelector('meta[name=viewport]')?.content || '')) out.push({ rule: '1.4.4', what: 'The page forbids zooming on a phone', where: 'meta viewport' });
  for (const e of document.querySelectorAll('input,select,textarea')) if (window.__seen(e) && /name|email|phone|address|zip|birth/i.test(e.name + e.id) && /patient|pay|contact|signin|login/i.test(location.pathname) && !e.autocomplete) { out.push({ rule: '1.3.5', what: 'A field about the person does not say what it is for (autocomplete)', where: window.__name(e) }); break; }
  return out;
});

/* Every check on the page as it stands. */
exports.all = async (p, axe) => {
  await p.evaluate(names); const out = [];
  for (const [name, f] of [['basics', basics], ['outside', x => outside(x, axe)], ['reflow', reflow], ['spacing', spacing], ['keyboard', keyboard]]) {
    try { out.push(...(await f(p)).map(x => ({ check: name, ...x }))); } catch (e) { out.push({ check: name, rule: 'none', what: 'The check itself failed: ' + String(e.message).split('\n')[0], where: '' }); }
  }
  return out;
};
exports.axeFrom = file => file && fs.existsSync(file) ? fs.readFileSync(file, 'utf8') : '';
