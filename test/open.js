// Opens the demo for a test: the real Windows app when APP names a test build, otherwise the page in a browser.
const { chromium } = require('playwright'), http = require('http'), fs = require('fs'), path = require('path'), net = require('net');
const { spawn, execFileSync } = require('child_process');
const sleep = ms => new Promise(r => setTimeout(r, ms));
const freePort = () => new Promise(r => { const s = net.createServer().listen(0, '127.0.0.1', () => { const p = s.address().port; s.close(() => r(p)); }); });

/* Connects to whichever copy of the app is listening on the port, and waits for its first screen. */
async function attach(port, ms = 60000) {
  const end = Date.now() + ms; let last;
  while (Date.now() < end) {
    try {
      const b = await chromium.connectOverCDP(`http://127.0.0.1:${port}`, { timeout: 5000 });
      const page = b.contexts()[0].pages().find(p => /wails\.localhost/.test(p.url()));
      if (page) { await page.waitForFunction(() => typeof S !== 'undefined' && S && document.querySelector('h1'), null, { timeout: 10000 }); return { browser: b, page }; }
      await b.close();
    } catch (e) { last = e; }
    await sleep(500);
  }
  throw new Error('The app did not open within ' + ms / 1000 + ' seconds. ' + (last ? last.message.split('\n')[0] : ''));
}

async function openApp(exe, port) {
  port ||= await freePort();
  const child = spawn(path.resolve(exe), [], { env: { ...process.env, LM_TEST_BROWSER_ARGS: `--remote-debugging-port=${port}` }, stdio: 'ignore' });
  child.on('error', e => { console.log('FAIL the app could not start:', e.message); process.exit(1); });
  return { ...(await attach(port)), child, port };
}
/* Closes every copy started from this path, with its browser processes. Only for test copies. */
function closeApp(exe) { try { execFileSync('taskkill', ['/F', '/T', '/IM', path.basename(exe)], { stdio: 'ignore' }); } catch { /* already closed */ } }

async function openPage({ init, ...ctx } = {}) {
  const html = fs.readFileSync(path.join(__dirname, '../dist/index.html'));
  const srv = http.createServer((q, r) => { r.setHeader('content-type', 'text/html'); r.end(q.url === '/' ? html : ''); }).listen(0, '127.0.0.1');
  await new Promise(r => srv.on('listening', r));
  const browser = await chromium.launch(process.env.CHANNEL ? { channel: process.env.CHANNEL } : {});
  const c = await browser.newContext({ viewport: { width: 1366, height: 728 }, ...ctx }), page = await c.newPage();
  if (init) await page.addInitScript(init);
  return { browser, page, url: `http://127.0.0.1:${srv.address().port}/`, close: async () => { await browser.close(); srv.close(); } };
}

let failed = 0;
const ok = (name, good, more = '') => { if (!good) failed++; console.log(good ? 'ok  ' : 'FAIL', name, more); };
const finish = () => { console.log(failed ? `\n${failed} FAILED` : '\nEverything passed'); process.exit(failed ? 1 : 0); };
const shots = path.join(__dirname, 'shots');
const shot = (page, name) => { fs.mkdirSync(shots, { recursive: true }); return page.screenshot({ path: path.join(shots, name + '.png') }); };
module.exports = { openApp, openPage, attach, closeApp, freePort, sleep, ok, finish, shot };
