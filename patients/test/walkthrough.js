// Walks through the whole site at phone size, in both languages, against a
// fresh demo database. Needs Node, Playwright with Chromium, and:
//   DATABASE_URL  an empty database, owner login
//   node test/walkthrough.js
const { chromium } = require('playwright');
const { execFileSync, spawn } = require('child_process');
const crypto = require('crypto'), fs = require('fs'), path = require('path');

const dir = path.join(__dirname, '..'), bin = path.join(require('os').tmpdir(), 'patientbilling-walk');
const PORT = 8391, SITE = `http://127.0.0.1:${PORT}`, shots = path.join(dir, 'shots');
const env = { ...process.env, LISTEN: `127.0.0.1:${PORT}`, SITE_URL: SITE };
const run = (...a) => execFileSync(bin, a, { env, encoding: 'utf8' });
let checks = 0;
const ok = (c, what) => { checks++; if (!c) throw new Error('FAILED: ' + what); };

function totp(secret, step) {
  let bits = ''; for (const c of secret) bits += 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0');
  const key = Buffer.from(bits.match(/.{8}/g).map(b => parseInt(b, 2)));
  const msg = Buffer.alloc(8); msg.writeBigInt64BE(BigInt(step));
  const h = crypto.createHmac('sha1', key).update(msg).digest(), o = h[19] & 15;
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1e6).padStart(6, '0');
}

(async () => {
  execFileSync('go', ['build', '-o', bin, './cmd/patientbilling'], { cwd: dir, stdio: 'inherit' });
  run('migrate');
  const out = run('demo'), people = {}, staff = {};
  for (const m of out.matchAll(/^(PC-\d+) .*Sign in with (\S+) and (\S+)$/gm)) people[m[1]] = [m[2], m[3]];
  for (const m of out.matchAll(/^Staff login: (\S+)@.*password (\S+), authenticator secret (\S+)$/gm)) staff[m[1]] = [m[2], m[3]];
  const key = run('add-key', 'pecan-ems', 'walk').trim().split(' ').pop();
  const server = spawn(bin, ['serve'], { env, stdio: 'ignore' });
  fs.mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch(process.env.CHROME ? { executablePath: process.env.CHROME } : {});
  try {
    for (let i = 0; ; i++) { try { if ((await fetch(SITE + '/v1/health')).ok) break; } catch { } if (i > 50) throw new Error('no server'); await new Promise(r => setTimeout(r, 100)); }
    const api = async (m, p, body, k = key) => { const r = await fetch(SITE + p, { method: m, headers: { Authorization: 'Bearer ' + k }, body: body && JSON.stringify(body) }); return [r.status, await r.json()]; };

    const phone = async (scheme = 'light') => {
      const c = await browser.newContext({ viewport: { width: 360, height: 740 }, isMobile: true, hasTouch: true, colorScheme: scheme, locale: 'en-US' });
      const p = await c.newPage();
      p.on('pageerror', e => { throw e; });
      p.on('console', m => { if (m.type() === 'error' && !/status of 4/.test(m.text())) throw new Error(m.text()); });
      return p;
    };
    let n = 0;
    // Every screen: nothing runs off the side, no missing phrase, one heading,
    // every field has a label, and everything you tap is big enough.
    const look = async (p, name) => {
      const bad = await p.evaluate(() => {
        const out = [];
        if (document.documentElement.scrollWidth > innerWidth) out.push('runs off the side');
        if (/\[[a-z_.]+\]|%!|&lt;no value/.test(document.body.innerText)) out.push('missing phrase');
        if (document.querySelectorAll('h1').length !== 1) out.push('needs one h1');
        for (const f of document.querySelectorAll('input:not([type=hidden]),textarea')) if (!f.labels.length) out.push('no label: ' + f.name);
        for (const b of document.querySelectorAll('button,.button,.pick,.choices a')) { const r = b.getBoundingClientRect(); if (r.width && r.height < 44) out.push('too small: ' + b.innerText); }
        return out;
      });
      ok(!bad.length, name + ': ' + bad.join('; '));
      await p.screenshot({ path: path.join(shots, String(++n).padStart(2, '0') + '-' + name + '.png'), fullPage: true });
    };
    const signIn = async (p, trip, lang = 'en') => {
      await p.goto(`${SITE}/?code=${people[trip][0]}&lang=${lang}`);
      await p.fill('#birth', people[trip][1]);
      await p.click('main button'); await p.waitForURL('**/bill');
    };
    const text = p => p.innerText('body');

    // Spanish, start to finish: look, plan, pay, add insurance.
    let p = await phone();
    await p.goto(SITE + '/'); await look(p, 'signin-en');
    await p.click('.lang'); ok((await text(p)).includes('Vea su factura'), 'switches to Spanish'); await look(p, 'signin-es');
    await p.fill('#code', people['PC-1001'][0]); await p.fill('#birth', '1999-01-01'); await p.click('main button');
    ok((await text(p)).includes('No coincide'), 'wrong birth date in Spanish'); await look(p, 'signin-wrong');
    await signIn(p, 'PC-1001', 'es');
    ok((await text(p)).includes('$328.50') && (await text(p)).includes('Usted debe'), 'Spanish bill'); await look(p, 'bill-es');
    await p.click('main ul a'); ok((await text(p)).includes('Su código'), 'Spanish letter');
    ok(await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'letter fits'); await p.screenshot({ path: path.join(shots, 'letter-es.png'), fullPage: true });
    await p.goto(SITE + '/bill/plan'); await look(p, 'plan-es');
    await p.click('text=por 3 meses'); await p.click('main button'); await p.waitForURL('**/bill?done=plan'); await look(p, 'bill-with-plan-es');
    await p.goto(SITE + '/bill/pay'); ok(await p.inputValue('#amount') === '109.50', 'offers the next payment');
    await p.check('[value=test_declined]'); await p.click('main button'); ok((await text(p)).includes('rechazada'), 'declined card'); await look(p, 'pay-declined-es');
    await p.check('[value=test_ok]'); const once = await p.inputValue('[name=once]'); await p.click('main button'); await p.waitForURL('**/bill?done=pay'); ok((await text(p)).includes('$219.00'), 'balance went down');
    await p.request.post(SITE + '/bill/pay', { form: { once, amount: '109.50', card: 'test_ok' } }); await p.reload(); ok((await text(p)).includes('$219.00'), 'the same form sent twice pays once');
    await p.goto(SITE + '/bill/insurance'); await look(p, 'insurance-es');
    await p.check('[value=medicaid]'); await p.fill('#payer', 'Texas Medicaid'); await p.fill('#member', 'TEST 555'); await p.check('[value=self]');
    await p.click('main button'); await p.waitForURL('**/bill?done=insurance');
    ok((await text(p)).includes('en pausa') && !(await p.$('a[href="/bill/pay"]')), 'insurance pauses the bill'); await look(p, 'hold-insurance-es');
    let [, ev] = await api('GET', '/v1/events?limit=500');
    const refile = ev.events.find(e => e.type === 'claim.refile_requested');
    ok(refile && refile.trip_id === 'PC-1001' && refile.insurance.member_id === 'TEST 555', 'the claim went back for filing');
    ok((await api('POST', `/v1/events/${refile.event_id}/ack`))[0] === 200, 'event picked up');

    // English: help, dispute, rights, contact, bankruptcy, in dark mode too.
    p = await phone('dark'); await signIn(p, 'PC-1003'); await look(p, 'bill-en-dark');
    await p.goto(SITE + '/bill/help'); await p.fill('#people', '3'); await p.fill('#income', 'about 20k'); await p.click('main button');
    ok((await text(p)).includes('as a number') && await p.inputValue('#people') === '3', 'keeps what was typed'); await look(p, 'help-error-dark');
    await p.fill('#income', '24,000'); await p.fill('#story', "I lost my job <b>in May</b>"); await p.click('main button'); await p.waitForURL('**/bill?done=help'); await look(p, 'hold-help-dark');
    await p.goto(SITE + '/rights'); await look(p, 'rights-dark');
    await p.goto(SITE + '/bill/contact'); await look(p, 'contact-dark'); await p.uncheck('[name=text]'); await p.click('main button'); await p.waitForURL('**/bill?done=contact');
    p = await phone(); await signIn(p, 'PC-1004'); ok((await text(p)).includes('Milo Specimen'), 'child bill');
    await p.goto(SITE + '/bill/dispute'); await look(p, 'dispute'); await p.check('[value=wrong_amount]'); await p.fill('#more', 'We live closer than that.'); await p.click('main button'); await p.waitForURL('**/bill?done=dispute');
    p = await phone(); await signIn(p, 'PC-1002'); await p.goto(SITE + '/bill/tell'); await look(p, 'tell');
    await p.check('[value=death]'); await p.fill('#date', '2020-01-05'); await p.click('main button'); ok((await text(p)).includes('Check the date'), 'death before the trip is refused'); await p.fill('#date', new Date(Date.now() - 864e5).toISOString().slice(0, 10)); await p.click('main button'); await p.waitForURL('**/bill?done=tell');
    ok((await text(p)).includes('sorry for your loss') && !(await text(p)).includes('$103.04'), 'death page asks for nothing'); await look(p, 'hold-death');
    p = await phone(); await signIn(p, 'PC-1005'); ok((await text(p)).includes('You owe nothing'), 'Medicaid owes nothing'); await look(p, 'zero');
    p = await phone(); await signIn(p, 'PC-1006'); ok((await text(p)).includes('waiting for your insurance'), 'payer pending'); await look(p, 'hold-payer');
    await p.click('footer button'); ok((await text(p)).includes('signed out'), 'signs out');
    await p.goto(SITE + '/bill'); ok(p.url() === SITE + '/', 'signed out means out');

    // Staff: one asks, another approves.
    const staffIn = async who => {
      const c = await browser.newContext({ viewport: { width: 1200, height: 900 } }), q = await c.newPage();
      await q.goto(SITE + '/staff'); await q.fill('#email', who + '@example.com'); await q.fill('#password', staff[who][0]);
      await q.fill('#code', totp(staff[who][1], Math.floor(Date.now() / 30000))); await q.click('main button'); await q.waitForURL('**/staff/bayline');
      await q.goto(SITE + '/staff/pecan-ems'); return q;
    };
    const b = await staffIn('biller'); await b.screenshot({ path: path.join(shots, 'staff-work.png'), fullPage: true });
    await b.goto(SITE + '/staff/pecan-ems/trip/PC-1003'); const t = await text(b);
    ok(t.includes('<b>in May</b>') && t.includes('forgive 100%') && t.includes('$24,000.00'), 'help request shown safely'); await b.screenshot({ path: path.join(shots, 'staff-trip.png'), fullPage: true });
    await b.fill('form[action$=writeoff] textarea[name=words]', 'Your income is under our limit.'); await b.click('text=Ask an approver'); await b.waitForURL('**?done');
    await b.goto(SITE + '/staff/pecan-ems'); ok((await text(b)).includes('Waiting for an approver'), 'biller cannot approve');
    const a = await staffIn('approver'); await a.click('button[value=approve]'); await a.waitForURL('**?done');
    p = await phone(); await signIn(p, 'PC-1003'); ok((await text(p)).includes('You owe nothing') && (await text(p)).includes('We lowered your bill'), 'the patient sees it'); await look(p, 'forgiven');
    ok((await a.goto(SITE + '/staff/nowhere')).status() === 404, 'other agencies are closed');

    // The office: the phone rings, and a letter came back.
    await b.goto(SITE + '/staff/pecan-ems'); await b.click('nav >> text=Find a patient'); await b.fill('#q', 'specimen, m'); await b.click('main button');
    ok((await b.$$('main tr')).length === 2 && (await text(b)).includes('Milo Specimen'), 'found by name'); await b.setViewportSize({ width: 390, height: 800 }); await look(b, 'staff-find'); await b.setViewportSize({ width: 1200, height: 900 });
    await b.click('main td a'); const milo = b.url();
    await b.fill('form[action$=note] textarea', 'Kit phoned. Will call back Friday.'); await b.click('form[action$=note] button'); await b.waitForURL('**?done'); ok((await b.innerText('.written')).includes('Kit phoned'), 'a note');
    await b.click('summary:has-text("A letter came back")'); await b.fill('form[action$=returned] [name=words]', 'Moved, left no address'); await b.click('form[action$=returned] button'); await b.waitForURL('**?done');
    ok((await text(b)).includes('A letter came back') && (await text(b)).includes('Moved, left no address'), 'the bill waits for an address'); await look(b, 'staff-letter-back');
    await b.click('summary:has-text("Email, texts or language")'); await b.selectOption('form[action$=say_contact] select', 'es'); await b.click('form[action$=say_contact] button'); await b.waitForURL('**?done'); ok((await text(b)).includes('reads Spanish'), 'language by phone');
    await b.goto(SITE + '/staff/pecan-ems'); await b.click('.kinds a:has-text("A letter came back")'); ok((await b.$$('.work li')).length === 1, 'one kind of work'); await look(b, 'staff-one-kind');
    p = await phone(); await signIn(p, 'PC-1004', 'es'); ok((await text(p)).includes('fue devuelta'), 'the patient is asked for an address'); await p.click('a[href="/bill/address"]'); await look(p, 'address-es');
    await p.fill('#line1', '9 Calle Nueva'); await p.fill('#city', 'Pecan'); await p.fill('#state', 'tx'); await p.fill('#zip', '750'); await p.click('main button'); ok((await text(p)).includes('código postal') && await p.inputValue('#line1') === '9 Calle Nueva', 'a short ZIP is refused and nothing typed is lost');
    await p.fill('#zip', '75001'); await p.click('main button'); await p.waitForURL('**/bill?done=address'); ok(!(await text(p)).includes('fue devuelta'), 'the wait for an address is over');
    await b.goto(milo); ok((await text(b)).includes('9 Calle Nueva, Pecan, TX 75001'), 'staff see it');

    // A photo of the card, instead of typing it. The picture is made in the browser.
    p = await phone(); await signIn(p, 'PC-1002'); await p.goto(SITE + '/bill/insurance'); await p.click('text=Easier: send a photo'); await look(p, 'photo');
    const card = Buffer.from(await p.evaluate(async () => { const c = document.createElement('canvas'); c.width = 1600; c.height = 1000; const g = c.getContext('2d'); g.fillStyle = '#e8effa'; g.fillRect(0, 0, 1600, 1000); g.fillStyle = '#14181d'; g.font = '90px sans-serif'; g.fillText('EXAMPLE HEALTH PLAN', 100, 200); g.fillText('Member TEST-PAID-9', 100, 500); return c.toDataURL('image/jpeg').split(',')[1]; }), 'base64');
    await p.setInputFiles('#photo', { name: 'x.pdf', mimeType: 'application/pdf', buffer: Buffer.from('%PDF-1.7') }); await p.click('main button'); ok((await text(p)).includes('Send a photo as JPEG or PNG'), 'a file that is no photo is refused');
    await p.setInputFiles('#photo', [{ name: 'front.jpg', mimeType: 'image/jpeg', buffer: card }, { name: 'back.jpg', mimeType: 'image/jpeg', buffer: card }]); await p.click('main button'); await p.waitForURL('**/bill?done=photo'); ok((await text(p)).includes('A person will read it'), 'the bill waits while a person reads the card'); await look(p, 'photo-sent');
    await b.goto(SITE + '/staff/pecan-ems'); await b.click('.work li:has-text("Read an insurance card") a.button'); await b.waitForFunction(() => { const i = [...document.querySelectorAll('.photos img')]; return i.length === 2 && i.every(x => x.naturalWidth === 1600); }); ok(true, 'the office sees both photos'); await b.setViewportSize({ width: 390, height: 800 }); await look(b, 'staff-card'); await b.setViewportSize({ width: 1200, height: 900 });
    const cardForm = b.locator('.task form[action$=say_insurance]'); await cardForm.locator('select[name=kind]').selectOption('commercial'); await cardForm.locator('[name=payer]').fill('Example Health Plan'); await cardForm.locator('[name=member]').fill('TEST-PAID-9'); await cardForm.locator('button').click(); await b.waitForURL('**?done');
    ok((await text(b)).includes('Patient added insurance') && !(await text(b)).includes('Read the insurance card'), 'and sends the claim'); await p.goto(SITE + '/bill'); ok((await text(p)).includes('We are sending them the claim'), 'the patient sees that');
    ok((await p.goto(b.url().replace('?done', '') + '/photo/pho_x')).url().includes('/staff/signin'), 'a patient cannot open office pages');

    // An approver changes how patients are billed, and lets somebody in.
    ok(!(await b.$('nav a:has-text("Settings")')) && (await b.goto(SITE + '/staff/pecan-ems/settings')).status() === 404, 'a biller has no settings');
    await a.goto(SITE + '/staff/pecan-ems'); await a.click('nav a:has-text("Settings")'); await a.fill('#plan_min', '15'); await a.fill('#count', '5'); await a.click('text=Save how patients are billed'); await a.waitForURL('**saved=terms');
    ok(await a.inputValue('#plan_min') === '15.00' && /Now: smallest plan payment \$15\.00, statements 5/.test(await text(a)), 'the page says what changed');
    ok(await a.inputValue('#address') === '100 Example Road\nPecan, TX 75000', 'the address keeps its lines');
    await a.fill('#person', 'Nia New'); await a.fill('#email', 'nia@example.com'); await a.click('button:has-text("Add this person")'); await a.waitForSelector('#link'); const link = await a.innerText('#link');
    await a.setViewportSize({ width: 390, height: 800 }); await look(a, 'staff-settings'); await a.setViewportSize({ width: 1200, height: 900 });
    p = await phone(); await p.goto(link); const secret = (await p.innerText('#secret')).replace(/\s/g, ''); await look(p, 'staff-join');
    for (const f of ['#password', '#again']) await p.fill(f, 'nia has a long one'); await p.fill('#code', totp(secret, Math.floor(Date.now() / 30000))); await p.click('main button'); await p.waitForURL('**/staff/signin?joined');
    await p.fill('#email', 'nia@example.com'); await p.fill('#password', 'nia has a long one'); await p.fill('#code', totp(secret, Math.floor(Date.now() / 30000))); await p.click('main button'); await p.waitForURL('**/staff/pecan-ems'); ok(/Nia New, biller/.test(await text(p)), 'she is in with her own password');
    ok((await p.goto(link)).status() === 404, 'the link works once');
    await a.goto(SITE + '/staff/pecan-ems/settings'); const row = a.locator('.work li:has-text("nia@example.com")'); await row.locator('summary').click(); await row.locator('button:has-text("End their access here")').click(); await a.waitForURL('**saved=remove');
    await p.goto(SITE + '/staff/pecan-ems'); ok(/signin/.test(p.url()), 'and out at once');

    // Three rides in one week: one envelope, one list, one payment.
    p = await phone(); await signIn(p, 'PC-1008', 'es'); ok((await text(p)).includes('Con esta debe $247.20 en total') && (await p.$$('.others li')).length === 2, 'all the bills of one person'); await look(p, 'many-bills');
    await p.goto(SITE + '/bill/help'); ok(await p.isChecked('[name=all]') && (await text(p)).includes('mis otras facturas abiertas: 2'), 'help for all of them is offered'); await p.fill('#people', '2'); await p.fill('#income', '21000'); await look(p, 'help-all'); await p.click('main button'); await p.waitForURL('**/bill?done=help'); ok((await p.$$('.others li:has-text("En pausa")')).length === 2, 'all three are on hold');
    await b.goto(SITE + '/staff/pecan-ems/trip/PC-1007'); ok((await text(b)).includes('Asked for 3 bills together, $247.20 in all'), 'the office sees one request'); await b.setViewportSize({ width: 390, height: 800 }); await look(b, 'staff-help-all'); await b.setViewportSize({ width: 1200, height: 900 });
    await b.fill('form[action$=forgive] [name=percent]', '50'); await b.fill('form[action$=forgive] textarea', 'Sus ingresos son bajos.'); await b.click('text=Ask an approver for all 3'); await b.waitForURL('**?done');
    await a.goto(SITE + '/staff/pecan-ems'); await a.setViewportSize({ width: 390, height: 800 }); await look(a, 'approve-all'); await a.setViewportSize({ width: 1200, height: 900 }); await a.locator('button:has-text("Decline all 3")').first().click(); await a.waitForURL('**?done'); ok(!(await a.$('button:has-text("Decline all")')), 'one decision for all three');
    await b.goto(SITE + '/staff/pecan-ems/trip/PC-1008'); await b.click('summary:has-text("Say no")'); await b.fill('details form[action$=answer] textarea', 'Necesitamos una prueba de ingresos.'); await b.locator('details[open] form[action$=answer] button').click(); await b.waitForURL('**?done');
    await p.goto(SITE + '/bill'); ok((await text(p)).includes('Con esta debe $247.20 en total'), 'and one answer for all three');
    await p.locator('.others li:has-text("PC-1009") button').click(); await p.waitForURL('**/bill'); ok((await text(p)).includes('PC-1009'), 'another bill opens without signing in again');
    await p.goto(SITE + '/bill/insurance'); await p.goto(SITE + '/bill/payall'); await look(p, 'pay-all'); await p.click('main button'); await p.waitForURL('**/bill?done=payall'); ok(!(await text(p)).includes('Usted debe') && (await p.$$('.others li:has-text("Nada que pagar")')).length === 2, 'all paid at once');
    await b.goto(SITE + '/staff/pecan-ems/trip/PC-1007'); await b.click('text=its first page'); ok(/Este sobre tiene 3 cartas/.test(await text(b)) && /\$247\.20/.test(await text(b)), 'one envelope with a first page'); await b.setViewportSize({ width: 800, height: 1000 }); await b.screenshot({ path: path.join(shots, 'cover-es.png'), fullPage: true });

    // The answer from Medicaid comes back and ends the hold.
    const [st, trip] = await api('GET', '/v1/trips/PC-1001'); ok(st === 200 && trip.paused[0] === 'insurance_added', 'trip JSON');
    ok((await api('GET', '/v1/trips/PC-1001', null, 'nope'))[0] === 401, 'bad key refused');
    const cross = await fetch(SITE + '/', { method: 'POST', headers: { 'Sec-Fetch-Site': 'cross-site' }, body: new URLSearchParams({ code: 'x' }) });
    ok(cross.status === 403, 'forms from other sites are refused');
    console.log(`Walkthrough passed: ${checks} checks, ${n} phone screens. Pictures are in shots/.`);
  } finally { await browser.close(); server.kill(); }
})().catch(e => { console.error(e.message); process.exit(1); });
