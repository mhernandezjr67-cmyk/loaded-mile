// Drives the real screen in a browser. Needs a freshly seeded server and Node with Playwright.
// node screentest/screen.js http://127.0.0.1:8090 [folder for screenshots]
const { chromium } = require('playwright');
const [url = 'http://127.0.0.1:8090', shots] = process.argv.slice(2);
const assert = (ok, msg) => { if (!ok) throw new Error('FAILED: ' + msg); console.log('ok  ' + msg); };
(async () => {
  const browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, timezoneId: 'Asia/Tokyo' }); // wrong zone on purpose
  const errors = [];
  page.on('pageerror', e => errors.push(e.message));
  page.on('console', m => m.type() === 'error' && !/status of (4\d\d)/.test(m.text()) && errors.push(m.text()));
  const shot = async n => shots && page.screenshot({ path: `${shots}/${n}.png` });
  const wide = async () => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth);
  await page.goto(url);
  await page.waitForSelector('.lanes');
  await page.waitForTimeout(600);
  await shot('board');
  const board = () => page.evaluate(async () => (await fetch('/api/agencies/AGY-CEDAR/board')).json());
  await page.selectOption('#agency', 'AGY-CEDAR');
  await page.waitForTimeout(500);
  const b = await board();
  const local = new Intl.DateTimeFormat('en-US', { timeZone: b.agency.timezone, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(new Date(b.now));
  const shown = await page.textContent('#clock');
  assert(Math.abs(parseInt(shown.replace(':', '')) - parseInt(local.replace(':', ''))) <= 1, `clock shows agency time (${shown}) from a browser in Tokyo`);

  // emergency call from an unlisted address, patient unknown
  await page.click('#call');
  await page.selectOption('[name=priority]', 'emergency');
  assert(!(await page.isVisible('[name=time]')), 'an emergency does not ask for a pickup time');
  await page.selectOption('[name=level]', 'BLS');
  await page.selectOption('[name=from]', 'new');
  await page.fill('[name=address]', '12 Sample Lane');
  await page.selectOption('[name=near]', { label: 'Willow Bend Care Home' });
  await page.selectOption('[name=to]', { label: 'Sample General Hospital' });
  await page.fill('[name=reason]', 'Fall with hip pain');
  await shot('call-emergency');
  await page.click('dialog button.go');
  await page.waitForSelector('#drawer:not([hidden]) .unit');
  let t = (await board()).trips.find(x => x.reason === 'Fall with hip pain');
  assert(t.status === 'booked' && !t.shift_id, 'autopilot leaves the emergency for a person');
  assert((await page.textContent('.needs li')).includes('Emergency waiting for you'), 'the emergency is at the top of Needs you');
  await shot('emergency');
  await page.click('#drawer .unit button.go');
  await page.waitForSelector('#drawer >> text=Crew is driving');
  t = (await board()).trips.find(x => x.trip_id === t.trip_id);
  assert(t.status === 'assigned' && t.confirmed_by.startsWith('DSP-'), 'the dispatcher confirmed it by name');
  await page.click('#drawer >> text=Crew is driving');
  await page.click('#drawer >> text=Crew has arrived');
  await page.click('#drawer >> text=Patient loaded');
  await page.fill('dialog [name=odo]', '1000.0'); await page.click('dialog button.go');
  await page.click('#drawer >> text=Arrived at drop-off');
  await page.fill('dialog [name=odo]', '1007.4'); await page.click('dialog button.go');
  await page.click('#drawer >> text=Crew is clear');
  await page.waitForSelector('#drawer >> text=by odometer');
  t = (await board()).trips.find(x => x.trip_id === t.trip_id);
  assert(t.status === 'completed' && t.miles_loaded_tenths === 74, 'trip finished with 7.4 loaded miles from the odometer');
  assert(t.billing_gaps.some(g => g.code === 'patient_missing'), 'billing still sees the unknown patient as missing');

  // a booked ride with a return, checked against open times
  await page.click('#drawer >> text=Close');
  await page.click('#next');
  await page.waitForTimeout(500);
  const day = await page.inputValue('#date');
  await page.click('#call');
  const someone = await page.evaluate(async () => (await (await fetch('/api/agencies/AGY-CEDAR/setup')).json()).patients.at(-1));
  assert(!(await page.locator(`[name=patient] option[value="${someone.id}"]`).count()), 'the list holds only some of the patients');
  await page.fill('dialog input[type=search]', `${someone.name} ${someone.kind}`);
  await page.waitForFunction(id => document.querySelector('[name=patient]').value === id, someone.id);
  assert((await page.inputValue('[name=payer]')) === someone.payer_id, 'typing the name and birth date finds the one patient, with the insurance');
  await page.selectOption('[name=from]', { label: 'Stone Creek Nursing' });
  await page.selectOption('[name=to]', { label: 'Westside Wound Clinic' });
  await page.fill('[name=time]', '13:30'); await page.fill('[name=appointment]', '14:30');
  await page.check('[name=back]'); await page.fill('[name=back_time]', '16:00');
  await page.fill('[name=reason]', 'Wound care that cannot be done at the home'); await page.fill('[name=why]', 'Cannot sit up, stage 4 wound');
  await page.click('dialog >> text=Check the time');
  await page.waitForFunction(() => /crew is free/i.test(document.querySelector('dialog p[role=status]').textContent));
  await shot('call');
  await page.click('dialog button.go');
  await page.waitForSelector('#drawer:not([hidden]) h2');
  const next = await page.evaluate(async d => (await fetch('/api/agencies/AGY-CEDAR/board?date=' + d)).json(), day);
  const pair = next.trips.filter(x => x.reason.startsWith('Wound care that'));
  const hhmm = x => new Intl.DateTimeFormat('en-US', { timeZone: b.agency.timezone, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(new Date(x));
  assert(pair.length === 2 && hhmm(pair[0].pickup_at) === '13:30' && pair[0].service_date === day, 'both legs booked, 13:30 agency time on the right date');
  assert(pair[1].will_call && pair[1].leg === 'return', 'the ride back waits for a ready call');
  await shot('trip');
  await page.click('#drawer >> text=Close');

  // a vehicle breaks down
  await page.click('[data-view=crews]');
  await shot('crews');
  await page.locator('tr', { hasText: 'Basic-1' }).last().getByText('Take out of service').click();
  await page.fill('dialog [name=note]', 'Flat tire'); await page.click('dialog button.go');
  await page.waitForFunction(() => /is out\./.test(document.querySelector('#toast').textContent));
  const after = await board();
  const out = new Set(after.units.filter(u => u.vehicle_out).map(u => u.shift_id));
  assert(!after.trips.some(x => x.status === 'assigned' && out.has(x.shift_id)), 'no waiting trip is left on the broken vehicle');
  await page.locator('tr', { hasText: 'Basic-1' }).last().getByText('Put back in service').click();
  await page.waitForTimeout(400);
  await page.click('[data-view=repeats]');
  await page.waitForSelector('text=Riverbend Kidney Center');
  await shot('repeats');
  assert(await wide(), 'nothing spills past the page on a desktop');

  await page.click('[data-view=board]');
  await page.setViewportSize({ width: 390, height: 844 });
  await page.waitForTimeout(300);
  assert(await wide(), 'nothing spills past the page on a phone');
  await shot('phone');
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.emulateMedia({ colorScheme: 'dark' });
  await shot('dark');
  assert(errors.length === 0, 'no errors in the browser: ' + errors.join(' | '));
  await browser.close();
})().catch(e => { console.error(e.message); process.exit(1); });
