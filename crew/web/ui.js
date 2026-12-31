// Small building blocks for the screens.
export const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);
export const $ = (q, el = document) => el.querySelector(q);

// morph updates the page in place, so the box someone is typing in, the
// keyboard and the scroll position survive a redraw.
export function morph(el, html) {
  const t = document.createElement("template");
  t.innerHTML = html;
  children(el, t.content);
}

function children(old, next) {
  const keyed = new Map();
  for (const c of old.children) if (c.dataset?.k) keyed.set(c.dataset.k, c);
  let at = old.firstChild;
  for (const n of [...next.childNodes]) {
    let o = n.dataset?.k ? keyed.get(n.dataset.k) : at;
    if (o && !n.dataset?.k && o.dataset?.k) o = null;
    if (o && o.nodeName === n.nodeName) {
      if (o !== at) old.insertBefore(o, at); else at = at.nextSibling;
      patch(o, n);
    } else {
      old.insertBefore(n, at);
    }
  }
  while (at) { const x = at.nextSibling; at.remove(); at = x; }
}

function patch(o, n) {
  if (o.nodeType !== 1) { if (o.nodeValue !== n.nodeValue) o.nodeValue = n.nodeValue; return; }
  const busy = o === document.activeElement;
  for (const a of [...o.attributes]) if (!n.hasAttribute(a.name) && !(a.name === "open" && o.nodeName === "DETAILS")) o.removeAttribute(a.name);
  for (const a of n.attributes) if (o.getAttribute(a.name) !== a.value) o.setAttribute(a.name, a.value);
  if (o.nodeName === "INPUT") { if (!busy && n.hasAttribute("value") && o.value !== n.value) o.value = n.value; return; } // a box with no stored value belongs to the person typing
  if (o.nodeName === "TEXTAREA") { if (!busy && n.value && o.value !== n.value) { o.textContent = n.textContent; o.value = n.value; } return; }
  children(o, n);
  if (o.nodeName === "SELECT" && !busy) o.value = n.value;
}

export function toast(text, action, run) {
  const t = document.createElement("div");
  t.className = "toast";
  t.append(text);
  if (action) {
    const b = document.createElement("button");
    b.textContent = action;
    b.onclick = () => { t.remove(); run(); };
    const x = document.createElement("button"); // it may cover something
    x.textContent = "Not now";
    x.onclick = () => t.remove();
    t.append(b, x);
  }
  $("#toasts").append(t);
  if (!action) setTimeout(() => t.remove(), 5000);
}

// sheet opens the one dialog and returns what was chosen, or undefined.
export function sheet(html, setup) {
  const d = $("#dialog");
  if (d.open) d.close();
  d.innerHTML = html;
  const h = $("h2", d); // its heading is its name
  if (h) { h.id ||= "dialog-name"; d.setAttribute("aria-labelledby", h.id); } else d.removeAttribute("aria-labelledby");
  d.showModal();
  return new Promise((ok) => {
    const done = (v) => { d.onclose = null; if (d.open) d.close(); d.replaceChildren(); ok(v); };
    d.onclose = () => done(undefined);
    d.onclick = (e) => { if (e.target === d || e.target.closest("[data-cancel]")) done(undefined); };
    setup?.(d, done);
  });
}
