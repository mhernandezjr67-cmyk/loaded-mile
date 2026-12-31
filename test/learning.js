// The Learning screen with the real Go engine behind it. In a browser: node test/learning.js. In the real app: APP="Loaded Mile Test.exe" node test/learning.js
const { openApp, openPage, closeApp, ok, finish, shot } = require('./open'), { execFileSync, spawnSync } = require('child_process'), path = require('path'), os = require('os');
(async () => {
  const real = process.env.APP, errs = [];
  let o, p;
  if (real) { o = await openApp(real); p = o.page; }
  else { // stand in for the Windows side by calling the same Go code from here
    const root = path.join(__dirname, '../learning'), exe = path.join(os.tmpdir(), 'desk-test' + (process.platform === 'win32' ? '.exe' : ''));
    execFileSync('go', ['build', '-o', exe, './cmd/desk'], { cwd: root });
    o = await openPage({ init: () => { const go = q => window.desk(q).then(r => { if (r.err) throw r.err; return r.out; }); window.go = { main: { Learning: { Look: (book, rules) => go({ do: 'look', book, rules }), Approve: (rules, id, by, on) => go({ do: 'approve', rules, id, by, on }), Close: (rules, id, by, on, why) => go({ do: 'close', rules, id, by, on, why }) } } }; } });
    p = o.page; await p.exposeFunction('desk', q => { const r = spawnSync(exe, { input: JSON.stringify(q), maxBuffer: 1 << 28 }); return { out: String(r.stdout), err: r.status ? String(r.stderr).trim() : '' }; });
    await p.goto(o.url);
  }
  p.setDefaultTimeout(20000); p.on('pageerror', e => errs.push(e.message));
  const at = async (v, tab) => { await p.evaluate(([v, t]) => { closeDialog(); if (t) L.tab = t; location.hash = v; render(); }, [v, tab]); await p.waitForTimeout(150); }, main = () => p.textContent('main'), idle = () => p.waitForFunction(() => L.out && !L.busy, null, { timeout: 60000 });
  const again = async () => { await at('today'); await p.click('[data-do=reset]'); await p.click('[data-do=resetNow]'); await idle(); };

  await idle(); await again(); /* the app keeps its last day, so begin on a fresh morning */
  ok('the engine answers', await p.evaluate(() => !!ENGINE && !L.err && L.out.predictions.claims.length === 45), await p.evaluate(() => L.err));
  ok('no name, birth date or member number is handed over', await p.evaluate(() => { const b = JSON.stringify(learnBook()); return !S.trips.some(t => b.includes(t.patient.name) || b.includes(t.patient.dob) || (t.member && b.includes(t.member)) || b.includes(t.patient.address)); }));
  ok('nothing is on before a person approves', await p.evaluate(() => S.rules.rules.every(r => r.status !== 'on') && !L.out.answers.answers.length));
  ok('banned topics never show up as rules', await p.evaluate(() => S.rules.rules.every(r => ['authorization', 'coverage', 'document', 'pickup_address'].includes(r.topic))));
  ok('the saved web results match the engine', await p.evaluate(() => { const w = JSON.parse(document.querySelector('#learned').textContent), key = x => JSON.stringify([x.predictions, x.accuracy, x.months, x.briefs.map(b => [b.agency_id, b.do_first])]); return key(w) === key(L.out); }));

  /* Its own trips: what it calls lost has to agree with what the app itself says about them. */
  const own = await p.evaluate(() => L.out.lost.agencies.flatMap(a => a.items).filter(i => byId(i.trip_id)).map(i => [i.kind, i.trip_id, stateOf(byId(i.trip_id))[1], byId(i.trip_id).deny?.state || '', byId(i.trip_id).var?.kind || '']));
  ok('lost money agrees with the app', own.every(([k, , s, d, v]) => (k === 'unworked_denial' || k === 'missed_deadline') ? d === 'open' && s === 'Denied' : k === 'underpayment' && v === 'short'), JSON.stringify(own));

  /* A person can ask to see likely denials first. */
  await p.evaluate(() => { S.limits.risk = 'ask'; for (const k of Object.keys(S.limits)) if (k !== 'risk' && k !== 'cap') S.limits[k] = 'auto'; const t = batch().find(t => scrubless(t)); function scrubless(t) { return !selfBill(t) && !openStops(t).length && !t.reject; } L.guess[t.id].flagged = true; window.__t = t.id; });
  await p.click('#run'); await p.waitForFunction(() => S.ran, null, { timeout: 60000 });
  ok('a likely denial waits when you ask it to', await p.evaluate(() => { const t = byId(__t); return t.held === 'review' && !t.sent && work().some(x => x.t === t && /chance:/.test(x.why)); }), await p.evaluate(() => work().find(x => x.t.id === __t).why));
  await again();

  /* When warnings cannot be trusted it says so. It never reads as all clear. */
  await at('learning', 'claims'); const calm = await p.evaluate(() => { const o = L.out, was = o.predictions; o.predictions = { ...was, no_warnings_because: 'No claim is flagged. <b>Luck</b>. This does not mean the claims are safe.', claims: was.claims.map(c => ({ ...c, flagged: false })) }; render(); const m = document.querySelector('main'), out = [m.textContent, document.querySelectorAll('#risklist tbody tr').length]; o.predictions = was; render(); return out; });
  ok('no warnings is not shown as all clear', /No warnings it can stand behind/.test(calm[0]) && calm[0].includes('<b>Luck</b>') && !/0 of \d+ claims look likely/.test(calm[0]) && calm[1] === 5);

  /* Approve, use, undo. */
  await at('learning', 'rules'); await shot(p, 'learning-rules');
  const id = await p.evaluate(() => S.rules.rules.find(r => r.agency_id === 'BAY' && r.topic === 'authorization').rule_id), btn = `[data-do=ruleAsk][data-id="${id}"][data-ok="1"]`;
  await p.click(btn); await p.click('[data-do=ruleNow]'); await p.waitForTimeout(400); ok('no name, no approval', /name/.test(await p.textContent('#ruleerr')) && await p.evaluate(() => S.rules.rules.every(r => r.status !== 'on')));
  await p.fill('#ruleby', 'autopilot'); await p.click('[data-do=ruleNow]'); await p.waitForFunction(() => /person/.test(document.querySelector('#ruleerr').textContent)); ok('software cannot approve', await p.evaluate(() => S.rules.rules.every(r => r.status !== 'on')), await p.textContent('#ruleerr'));
  await p.fill('#ruleby', 'Pat <b>Sample</b>'); await p.click('[data-do=ruleNow]'); await p.waitForFunction(i => S.rules.rules.find(r => r.rule_id === i).status === 'on', id); await idle();
  ok('approved by name, and shown as plain text', (await main()).includes('Approved by Pat <b>Sample</b>'));
  await at('today'); await p.click('#run'); await p.waitForFunction(() => S.ran && (S.decisions || []).some(d => d.rule_id), null, { timeout: 60000 }); await idle();
  const hit = await p.evaluate(() => { const d = S.decisions.find(d => d.rule_id), t = byId(d.trip_id); return [t.id, t.patient.name, !!t.wait, !t.sent, S.log.findLast(l => l.trip === t.id).text, t.agency]; });
  ok('the rule answers its question, holds the claim and says so', hit[2] && hit[3] && /Your rule/.test(hit[4]) && hit[5] === 'BAY', hit[1] + ': ' + hit[4]);
  await at('learning', 'rules'); await idle(); await p.waitForFunction(() => S.rules.rules.some(r => r.uses_since_on === 1)); ok('its use is counted', /Used 1 time /.test(await main()));
  await p.evaluate(() => undo()); await p.waitForTimeout(300); await p.evaluate(() => learnLook()); await p.waitForFunction(() => S.rules.rules.some(r => r.undone_since_on === 1), null, { timeout: 30000 }); await p.waitForTimeout(300);
  ok('undone once, never given again', await p.evaluate(i => !byId(i).wait && byId(i).held === 'auth' && S.decisions.filter(d => d.rule_id).length === 1, hit[0]));
  await p.click(`[data-do=ruleAsk][data-id="${id}"]`); await p.fill('#ruleby', 'Pat Sample'); await p.fill('#rulewhy', 'Testing'); await p.click('[data-do=ruleNow]'); await p.waitForFunction(i => S.rules.rules.find(r => r.rule_id === i).status === 'off', id); ok('a person can switch it off', true);

  /* What a person answers goes back in, under its own topic. */
  const n = await p.evaluate(() => { let k = 0; for (let g = 0; g < 80; g++) { const x = todo().filter(y => y.kind !== 'paper' && !y.t.wait)[0]; if (!x) break; act(x.answers[0].says, s => answer(s, x.key, 0)); k++; } return [k, (S.decisions || []).filter(d => d.made_by === 'person').map(d => d.topic)]; });
  await p.evaluate(() => learnLook()); await idle(); ok('answers are recorded and accepted', n[1].length >= 3 && await p.evaluate(() => !L.err), `${n[0]} answers, topics: ${[...new Set(n[1])].join(', ')}`);
  await at('learning', 'payers'); await p.evaluate(() => { L.ag = 'BAY'; render(); });
  ok('a payer that changed its rules is shown, with the fix', /Gulfstar Advantage denies more since about Aug/.test(await p.textContent('#payerwatch')) && /Attach the run report/.test(await p.textContent('#payerwatch')), (await p.textContent('#payerwatch')).slice(0, 160));
  ok('the four weeks add up', await p.evaluate(() => L.out.briefs.every(b => { const f = b.money_on_the_way; return f.weeks.length === 4 && Math.abs(f.weeks.reduce((x, w) => x + w.cents, 0) - f.total_cents) < 5 && f.low_cents < f.total_cents && f.total_cents < f.high_cents; })));
  for (const tab of ['claims', 'money', 'rules', 'payers', 'reports']) { await at('learning', tab); for (const a of ['BAY', 'CFA', 'NLM']) { await p.evaluate(a => { L.ag = a; render(); }, a); ok(`${tab} ${a}`, !/undefined|NaN|\[object|null/.test(await main())); } await shot(p, 'learning-' + tab); }
  await p.reload(); await p.waitForFunction(() => S && L.out && !L.busy, null, { timeout: 60000 }); ok('rules survive closing the app', await p.evaluate(i => S.rules.rules.find(r => r.rule_id === i).status === 'off', id));
  /* A rule book changed outside the app is refused, and the rest keeps working. */
  await p.evaluate(() => { const r = S.rules.rules.find(r => r.status === 'proposed'); r.status = 'on'; return learnLook(); }); await at('learning', 'rules'); await p.waitForFunction(() => L.err); ok('a rule turned on by tampering is refused', /no person approved/.test(await main()), await p.evaluate(() => L.err));
  await again(); ok('starting over clears the rules', await p.evaluate(() => !L.err && S.rules.rules.every(r => r.status === 'proposed' || r.status === 'withheld')));
  ok('no script errors', !errs.length, errs.join());
  if (real) { await o.browser.close(); closeApp(real); } else await o.close();
  finish();
})().catch(e => { console.log('FAIL', e.message); if (process.env.APP) closeApp(process.env.APP); process.exit(1); });
