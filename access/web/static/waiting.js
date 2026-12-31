/* Puts what waits for a person on each card of the first page. Without an answer a card shows no number. */
const cards = document.querySelectorAll('a.card[data-part]');
if (cards.length) fetch('/waiting', { headers: { Accept: 'application/json' } }).then(r => r.ok ? r.json() : {}).then(({ waiting = {} }) => {
  for (const c of cards) {
    const n = waiting[c.dataset.part];
    if (n === undefined) continue;
    const s = document.createElement('span');
    s.className = n ? 'waits' : 'waits none';
    s.textContent = n ? `${n.toLocaleString('en-US')} waiting` : 'Nothing waiting';
    c.append(s);
  }
}).catch(() => {});
