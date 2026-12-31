/* Put on every part's pages by the gate. It shows who is signed in, tells the server
   when the person is really using the page, and covers the page after a sign-out. */
(() => {
  'use strict';
  let used = true, last = 0, left = Infinity, dead = false, warned = false, home = '/';
  const say = (tag, text, style = {}) => { const e = document.createElement(tag); e.textContent = text; Object.assign(e.style, style); return e; };
  /* Its own little corner, so its looks and the page's never mix. */
  const host = document.createElement('div'), root = host.attachShadow({ mode: 'open' });
  Object.assign(host.style, { position: 'fixed', left: '10px', bottom: '8px', zIndex: '2147483000', colorScheme: 'light dark' });
  host.setAttribute('role', 'region'); host.setAttribute('aria-label', 'Your sign-in');
  const font = '600 13px/1.4 "Atkinson Hyperlegible Next","Segoe UI",system-ui,sans-serif';
  const pill = say('div', '', { display: 'flex', gap: '10px', alignItems: 'center', font, background: 'light-dark(#fff,#101317)', color: 'light-dark(#14181d,#eceef0)', border: '1px solid light-dark(#7c838a,#7a838d)', borderRadius: '8px', padding: '5px 10px' });
  const name = say('span', ''), link = { font, border: '0', background: 'none', padding: '4px 0', color: 'light-dark(#0b48a0,#8bb8ff)', textDecoration: 'underline', cursor: 'pointer' };
  const front = say('a', 'First page', link), out = say('button', 'Sign out', link);
  out.type = 'button'; pill.append(name, front, out); root.append(pill);
  const live = say('div', '', { position: 'absolute', width: '1px', height: '1px', overflow: 'hidden', clipPath: 'inset(50%)' });
  live.setAttribute('role', 'alert'); root.append(live);

  const cover = text => {
    if (dead) return;
    dead = true;
    /* Patient details must not stay on an empty desk's screen. */
    document.title = 'Signed out, Loaded Mile';
    const box = say('div', '', { font: '400 18px/1.5 "Atkinson Hyperlegible Next","Segoe UI",system-ui,sans-serif', padding: '18vh 24px', textAlign: 'center', display: 'grid', gap: '14px', justifyItems: 'center' });
    const h = say('h1', text, { fontSize: '26px', margin: '0' }), b = say('button', 'Sign in again', { font: 'inherit', fontWeight: '600', padding: '8px 18px', cursor: 'pointer' });
    h.tabIndex = -1; b.type = 'button'; b.onclick = () => location.reload();
    box.append(h, say('p', 'You come back to this page after that.', { margin: '0' }), b);
    for (const d of document.querySelectorAll('dialog[open]')) d.close();
    document.body.replaceChildren(box); h.focus();
    window.stop();
  };

  const ping = async () => {
    if (dead) return;
    const was = used; used = false; last = Date.now();
    try {
      const r = await fetch('/_access/ping', { method: was ? 'POST' : 'GET', cache: 'no-store' });
      if (r.status === 401) { cover('You are signed out'); return; }
      if (!r.ok) { used = was || used; return; }
      const d = await r.json();
      name.textContent = d.name; front.href = d.home; home = d.home; left = Date.now() + d.left_seconds * 1000;
      if (d.left_seconds > 75) { warned = false; live.textContent = ''; bar.remove(); }
    } catch { used = was || used; /* the network is away. The server still counts the time */ }
  };

  const bar = say('div', '', { font, display: 'flex', gap: '12px', alignItems: 'center', background: '#a83406', color: '#fff', borderRadius: '8px', padding: '8px 12px', marginBottom: '6px' });
  const barText = say('span', ''), stay = say('button', 'Stay signed in', { ...link, color: '#fff' });
  stay.type = 'button'; bar.append(barText, stay);
  stay.onclick = () => { used = true; ping(); };
  setInterval(() => {
    if (dead) return;
    const s = Math.round((left - Date.now()) / 1000);
    if (s <= 60) {
      barText.textContent = s > 0 ? `You will be signed out in ${s} seconds.` : 'Signing out.';
      if (!warned) { warned = true; root.prepend(bar); live.textContent = 'You will be signed out in one minute. Press a key or move the mouse to stay.'; }
      if (used || s <= 0) ping();
    } else if (Date.now() - last > (used ? 45000 : 60000)) ping();
  }, 1000);

  for (const e of ['keydown', 'pointerdown', 'pointermove', 'wheel', 'touchstart']) addEventListener(e, ev => { if (ev.isTrusted) used = true; }, { passive: true, capture: true });
  addEventListener('visibilitychange', () => { if (!document.hidden) ping(); });
  addEventListener('pageshow', e => { if (e.persisted) ping(); });
  out.onclick = async () => { try { const r = await fetch('/_access/out', { method: 'POST' }); if (r.ok || r.status === 401) cover('You are signed out'); } catch { live.textContent = 'The server did not answer. You are still signed in.'; } };
  const start = () => {
    const spot = document.querySelector('[data-keeper]'); /* the sign-in's own pages have room for it at the top */
    if (spot) { host.style.position = 'static'; pill.style.border = pill.style.padding = '0'; front.remove(); }
    (spot || document.body).append(host); ping();
  };
  document.body ? start() : addEventListener('DOMContentLoaded', start);
})();
