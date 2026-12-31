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

// What a person typed or chose is theirs. A box takes a value from the page only when the
// page's own value for it has changed.
function patch(o, n) {
  if (o.nodeType !== 1) { if (o.nodeValue !== n.nodeValue) o.nodeValue = n.nodeValue; return; }
  const busy = o === document.activeElement, tag = o.nodeName, was = own(o), mine = o.value;
  for (const a of [...o.attributes]) if (!n.hasAttribute(a.name) && !(a.name === "open" && tag === "DETAILS")) o.removeAttribute(a.name);
  for (const a of n.attributes) if (o.getAttribute(a.name) !== a.value) o.setAttribute(a.name, a.value);
  const now = own(n), changed = was !== now;
  if (tag === "INPUT") {
    if (o.type === "checkbox" || o.type === "radio") { if (changed) o.checked = n.hasAttribute("checked"); } else if (changed && !busy && now !== null) o.value = now;
    return;
  }
  if (tag === "TEXTAREA") { if (changed) { o.textContent = n.textContent; if (!busy) o.value = n.value; } return; }
  children(o, n);
  if (tag === "SELECT") { o.value = changed && !busy ? n.value : mine; if (o.selectedIndex < 0) o.value = n.value; }
}

// own is what the page itself says a box holds, whatever a person did to it since.
function own(e) {
  if (e.nodeName === "INPUT") return e.type === "checkbox" || e.type === "radio" ? e.hasAttribute("checked") : e.getAttribute("value");
  if (e.nodeName === "TEXTAREA") return e.textContent;
  if (e.nodeName === "SELECT") return [...e.options].find((x) => x.hasAttribute("selected"))?.value ?? e.options[0]?.value;
  return undefined;
}

export function toast(text, action, run) {
  const t = document.createElement("div");
  t.className = "toast";
  t.append(text);
  if (action) {
    const b = document.createElement("button");
    b.textContent = action;
    b.onclick = () => { t.remove(); run(); };
    t.append(b);
  }
  $("#toasts").append(t);
  if (!action) setTimeout(() => t.remove(), 5000);
}

// sheet opens the one dialog and returns what was chosen, or undefined.
