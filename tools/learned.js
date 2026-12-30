// Refreshes the learning results saved in dist/index.html, which the web page shows because it cannot run Go.
// node tools/learned.js          write them again
// node tools/learned.js --check  fail if they are out of date
const { execFileSync } = require('child_process'), fs = require('fs'), path = require('path'), { openPage } = require('../test/open');
const root = path.join(__dirname, '..'), file = path.join(root, 'dist/index.html');
(async () => {
  const o = await openPage(); await o.page.goto(o.url); await o.page.waitForFunction(() => S);
  const book = await o.page.evaluate(() => JSON.stringify(learnBook(freshState()))); await o.close();
  const out = JSON.parse(execFileSync('go', ['run', './cmd/desk'], { cwd: path.join(root, 'learning'), input: JSON.stringify({ do: 'look', book }), maxBuffer: 1 << 28 }));
  for (const a of out.lost.agencies) a.items = a.items.filter(i => i.still_collectible).slice(0, 12); // the page shows no more than this
  for (const r of out.rules.rules) r.replay.changed_trips = r.replay.changed_trips.slice(0, 10);
  const html = fs.readFileSync(file, 'utf8'), next = html.replace(/(<script type="application\/json" id="learned">)[\s\S]*?(<\/script>)/, (_, a, b) => a + JSON.stringify(out).replace(/</g, '\\u003c') + b);
  if (process.argv.includes('--check')) { console.log(next === html ? 'ok   saved learning results are up to date' : 'FAIL saved learning results are out of date: run node tools/learned.js'); process.exit(next === html ? 0 : 1); }
  fs.writeFileSync(file, next); console.log('Saved', out.predictions.claims.length, 'predictions and', out.rules.rules.length, 'rules');
})().catch(e => { console.error(e.message); process.exit(1); });
