/* A list that can hold 100,000 rows. Only the rows in view are on the page, and
   each one tells a screen reader its place in the whole list. */
const PAGE = 100;

export class List {
  /* o: el, height, label, load(offset, limit) -> {total, rows}, id(row), html(row),
     move(row, index), open(row), multi, chosen(row) */
  constructor(o) {
    Object.assign(this, o);
    this.total = 0; this.at = 0; this.pages = new Map(); this.dom = new Map(); this.turn = 0;
    const e = this.el;
    e.className += ' vl'; e.tabIndex = 0; e.setAttribute('role', 'listbox'); e.setAttribute('aria-label', o.label);
    if (o.multi) e.setAttribute('aria-multiselectable', 'true');
    e.innerHTML = '<div class="pad" role="presentation"></div>';
    this.pad = e.firstChild;
    e.addEventListener('scroll', () => this.draw(), { passive: true });
    e.addEventListener('click', ev => {
      const d = ev.target.closest('.opt'); if (!d) return;
      const i = +d.dataset.i;
      this.go(i, ev.target.closest('.box') ? 'choose' : 'click', ev.shiftKey);
    });
    e.addEventListener('dblclick', ev => { if (ev.target.closest('.opt') && !ev.target.closest('.box')) this.open?.(this.row()); });
    e.addEventListener('keydown', ev => this.key(ev));
    this.watch = new ResizeObserver(() => this.draw()); this.watch.observe(e);
  }
  key(ev) {
    if (ev.ctrlKey || ev.metaKey || ev.altKey) return;
    const page = Math.max(1, Math.floor(this.el.clientHeight / this.height) - 1);
    const to = { ArrowDown: this.at + 1, ArrowUp: this.at - 1, PageDown: this.at + page, PageUp: this.at - page, Home: 0, End: this.total - 1 }[ev.key];
    if (to === undefined) return;
    ev.preventDefault();
    this.go(to, ev.shiftKey && this.multi && ev.key.startsWith('Arrow') ? 'stretch' : 'key');
  }
  row(i = this.at) { return this.pages.get(Math.floor(i / PAGE))?.[i % PAGE]; }
  async fetch(p) {
    if (this.pages.has(p)) return;
    this.pages.set(p, null);
    const turn = this.turn, r = await this.load(p * PAGE, PAGE);
    if (turn !== this.turn) return;
    this.pages.set(p, r.rows); this.size(r.total); this.draw();
  }
  size(n) { this.total = n; this.pad.style.height = n * this.height + 'px'; }
  /* Reads the list again and stays at the same place, or at index i. */
  async reload(i = this.at) {
    const turn = ++this.turn, want = Math.max(0, i), p = Math.floor(want / PAGE);
    const near = [p, ...(want % PAGE > 70 ? [p + 1] : []), ...(p && want % PAGE < 30 ? [p - 1] : [])];
    let got = await Promise.all(near.map(async q => [q, await this.load(q * PAGE, PAGE)]));
    if (turn !== this.turn) return false;
    const total = got[0][1].total, last = Math.max(0, total - 1);
    if (want > last && Math.floor(last / PAGE) !== p) return this.reload(last);
    this.pages = new Map(got.map(([q, r]) => [q, r.rows]));
    this.size(total); this.at = Math.min(want, last);
    this.show(); this.draw(true);
    return true;
  }
  async go(i, how = 'key', shift = false) {
    if (!this.total) return;
    const from = this.at;
    this.at = Math.min(this.total - 1, Math.max(0, i));
    this.show(); this.draw();
    const at = this.at;
    if (!this.row()) await this.fetch(Math.floor(at / PAGE));
    if (at === this.at && this.row()) this.move(this.row(), at, how, from, shift);
  }
  show() {
    const e = this.el, top = this.at * this.height, h = this.height;
    if (top < e.scrollTop) e.scrollTop = top;
    else if (top + h > e.scrollTop + e.clientHeight) e.scrollTop = top + h - e.clientHeight;
  }
  draw(fresh) {
    const e = this.el, h = this.height, a = Math.max(0, Math.floor(e.scrollTop / h) - 6), b = Math.min(this.total, Math.ceil((e.scrollTop + e.clientHeight) / h) + 6);
    const want = new Set(); for (let i = a; i < b; i++) want.add(i);
    if (this.total) want.add(this.at);
    for (const [i, d] of this.dom) if (!want.has(i)) { d.remove(); this.dom.delete(i); }
    for (const i of [...want].sort((x, y) => x - y)) {
      const row = this.row(i);
      if (!row) { this.fetch(Math.floor(i / PAGE)); }
      let d = this.dom.get(i);
      if (!d) {
        d = document.createElement('div');
        d.className = 'opt'; d.id = this.el.id + '-' + i; d.dataset.i = i; d.setAttribute('role', 'option');
        d.style.height = h + 'px'; d.style.transform = `translateY(${i * h}px)`;
        d.setAttribute('aria-posinset', i + 1);
        this.dom.set(i, d);
        const after = [...this.pad.children].find(x => +x.dataset.i > i);
        this.pad.insertBefore(d, after || null);
      }
      if (fresh || d.row !== row) {
        d.row = row; d.innerHTML = row ? this.html(row) : '';
        if (row) d.removeAttribute('aria-label'); else d.setAttribute('aria-label', 'Loading');
      }
      d.setAttribute('aria-setsize', this.total);
      d.classList.toggle('on', i === this.at);
      if (this.multi) d.setAttribute('aria-selected', !!row && this.chosen(row)); else d.setAttribute('aria-selected', i === this.at);
    }
    if (this.total) e.setAttribute('aria-activedescendant', e.id + '-' + this.at); else e.removeAttribute('aria-activedescendant');
  }
  stop() { this.watch.disconnect(); this.turn++; }
}
