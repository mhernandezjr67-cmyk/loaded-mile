/* Does the checker see what is wrong, and stay quiet when nothing is?
   node selftest.js      AXE=path/to/axe.min.js adds the outside checker */
const { browser } = require('./open'), { all, axeFrom } = require('./checks');
const page = (body, css = '') => `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>A test page</title><meta name="viewport" content="width=device-width"><style>body{margin:8px;font:16px sans-serif;color:#111;background:#fff}:focus-visible{outline:3px solid #06c}${css}</style></head><body><main><h1>Heading</h1>${body}</main></body></html>`;
const clean = page(`<p>Some words with a <a href="#x">link</a>.</p><label>Name <input name="n"></label> <button>Save</button>
  <div style="overflow-x:auto"><table style="width:900px"><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2</td></tr></table></div>
  <div role="tablist" aria-label="Views"><button role="tab" aria-selected="true">One</button><button role="tab" aria-selected="false" tabindex="-1">Two</button></div>
  <h2 tabindex="-1">The program may focus this</h2><label>Day <input type="date"></label><label>Time <input type="time"></label>
  <label class="card"><input type="checkbox" class="hid"> Pick me</label><div id="x">End</div>`, '.hid{outline:none}.card:focus-within{box-shadow:0 0 0 3px #06c}');
const planted = [
  ['no focus ring', '2.4.7', page('<button class="q">Quiet</button>', '.q:focus,.q:focus-visible{outline:none}')],
  ['focus shown by color only is allowed', '', page('<button class="q">Blue</button>', '.q:focus-visible{outline:none;background:#003;color:#fff}')],
  ['a mouse-only button', '2.1.1', page('<div onclick="1" style="cursor:pointer">Open</div><button>Other</button>')],
  ['a keyboard trap', '2.1.2', page('<button>Before</button><input aria-label="Trap" onkeydown="if(event.key===\'Tab\')event.preventDefault()"><button>After</button>')],
  ['a covered page is not counted', '', page('<div onclick="1">Behind</div><dialog aria-label="Front"><button>Close</button></dialog><script>document.querySelector("dialog").showModal()</script>')],
  ['too wide at 400%', '1.4.10', page('<div style="width:700px;background:#eee">Wide</div>')],
  ['words cut off', '1.4.12', page('<div style="height:20px;width:260px;overflow:hidden;line-height:20px">These words only just fit here, ok</div>')],
  ['no title', '2.4.2', page('<p>x</p>').replace(/<title>.*?<\/title>/, '')],
  ['no language', '3.1.1', page('<p>x</p>').replace(' lang="en"', '')],
  ['no heading', '2.4.6', page('<p>x</p>').replace(/<h1>.*?<\/h1>/, '')],
  ['no zoom on a phone', '1.4.4', page('<p>x</p>').replace('width=device-width', 'width=device-width,user-scalable=no')],
  ...(process.env.AXE ? [['pale words', '1.4.3', page('<p style="color:#bbb">Pale</p>')], ['a field without a name', '4.1.2', page('<input>')], ['a picture without words', '1.1.1', page('<img src="data:image/gif;base64,R0lGODlhAQABAAAAACw=">')]] : []),
];
(async () => {
  const b = await browser(), axe = axeFrom(process.env.AXE); let bad = 0, n = 0;
  const run = async html => { const c = await b.newContext({ viewport: { width: 1280, height: 800 }, bypassCSP: true }), p = await c.newPage(); await p.setContent(html); const r = await all(p, axe); await c.close(); return r; };
  const ok = (name, good, more) => { n++; if (!good) bad++; console.log(`${good ? 'ok  ' : 'FAIL'} ${name}${good ? '' : '  ' + JSON.stringify(more)}`); };
  const c = await run(clean); ok('nothing is said about a clean page', !c.length, c);
  for (const [name, rule, html] of planted) { const r = await run(html); ok(name, rule ? r.some(x => x.rule === rule) && r.every(x => x.rule === rule || x.check === 'outside') : !r.length, r); }
  await b.close(); console.log(bad ? `\n${bad} of ${n} failed` : `\nAll ${n} passed`); process.exit(bad ? 1 : 0);
})();
