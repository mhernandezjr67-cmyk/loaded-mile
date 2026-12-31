// Every screen in a real browser. All data is made up.
//
//   DATABASE_URL=postgres://... node test/e2e.mjs
//   BROWSER=webkit node test/e2e.mjs
//
// Needs Playwright, an empty database, and the program built: FLEET says where.
import { spawn } from "node:child_process";
import { mkdirSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
const pw = createRequire(import.meta.url)(process.env.PLAYWRIGHT || "playwright");
const here = (p) => new URL(p, import.meta.url).pathname;
const kind = process.env.BROWSER || "chromium", OUT = here("./out/");
mkdirSync(OUT, { recursive: true });
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const URL_ = "http://127.0.0.1:8395", A = "AGY-CEDAR";
let kid;
const start = async () => { kid = spawn(process.env.FLEET || here("../fleet"), ["serve", "-sample", "-addr", "127.0.0.1:8395"], { stdio: ["ignore", "ignore", process.env.LOUD ? "inherit" : "ignore"] }); for (let i = 0; i < 900; i++) { try { if ((await fetch(URL_ + "/healthz")).ok) return; } catch { /* not yet */ } await wait(100); } throw new Error("the program did not start"); };
process.on("exit", () => kid?.kill());
await start();

let passed = 0, failed = 0;
const ok = (yes, what) => { if (yes) passed++; else { failed++; console.log(`FAILED: ${what}`); } };
const until = async (what, f, ms = 8000) => { const end = Date.now() + ms; let last; while (Date.now() < end) { try { if (last = await f()) { ok(true, what); return last; } } catch (e) { last = e; } await wait(60); } ok(false, `${what} ${last instanceof Error ? last.message : ""}`); return null; };
const api = async (path, body) => { const r = await fetch(`${URL_}/api/agencies/${A}${path}`, body ? { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) } : {}); return r.json(); };

const b = await pw[kind].launch({ executablePath: kind === "chromium" ? process.env.CHROME : undefined });
const errors = [];
async function page(size = { width: 1360, height: 950 }, dark = false) {
  const c = await b.newContext({ viewport: size, colorScheme: dark ? "dark" : "light", acceptDownloads: true }), p = await c.newPage();
  p.setDefaultTimeout(8000);
  p.on("pageerror", (e) => errors.push(e.message));
  p.on("console", (m) => { if (m.type() === "error" && !/Failed to load resource|Refused to apply a stylesheet because its hash/.test(m.text())) errors.push(m.text().slice(0, 300)); });
  await p.goto(URL_); await p.locator("main h1").first().waitFor();
  return p;
}
const goto = async (p, to) => { await p.goto(`${URL_}/#/${A}/${to}`); await p.locator("main h1").first().waitFor(); await wait(150); };
const shot = (p, name) => p.screenshot({ path: `${OUT}${name}.png`, fullPage: true });
async function fair(p, name) { // no accessibility faults that axe can find
  if (!process.env.AXE) return;
  await p.evaluate(readFileSync(process.env.AXE, "utf8") + ";0");
  const r = await p.evaluate(() => axe.run(document, { runOnly: ["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa", "best-practice"] }));
  ok(!r.violations.length, `${name}: ${r.violations.map((v) => `${v.id} ${v.nodes.slice(0, 2).map((n) => n.html.slice(0, 160)).join(" | ")}`).join("; ")}`);
}
const sideways = async (p, name) => ok(await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), `${name}: nothing sticks out sideways`);
const press = (p, name) => p.getByRole("button", { name, exact: true }).first().click();
const main = (p) => p.locator("main").innerText();
const alert = (p) => p.locator("[role=alert]").innerText();

// ---- today ----
const p = await page();
await until("the page says how many are on the road", async () => /of 5 vehicles are on the road|All 5 vehicles/.test(await p.locator("h1").innerText()));
ok((await p.locator(".fleet tbody tr").count()) === 5, "five vehicles");
ok((await p.locator(".mark").count()) > 5, "the twelve weeks have marks");
ok((await p.locator(".mark").evaluateAll((l) => l.filter((e) => !e.style.left).length)) === 0, "every mark has its place");
await fair(p, "today"); await shot(p, "today");

// ---- a fault, off the road, repair, and back ----
const van = "VEH-205", job0 = (await api(`/vehicles/${van}`)).work.find((w) => w.status === "open");
if (job0) await api(`/work/${job0.work_id}/cancel`, { note: "for the test" });
for (const f of (await api(`/vehicles/${van}`)).faults.filter((x) => x.status === "open")) await api(`/faults/${f.fault_id}/none`, { note: "for the test" });
await goto(p, `vehicle/${van}`);
await press(p, "Something is wrong");
await p.getByLabel("What is wrong?").fill("<b>Door</b> does not latch");
await p.getByLabel("It is not safe to drive").check(); await press(p, "Write it down");
await until("the fault is there, as it was typed", async () => (await main(p)).includes("<b>Door</b> does not latch"));
await goto(p, "today");
await until("today opens with the unsafe vehicle", async () => /Van 5 is on the road and is not safe|Van 5 and|and Van 5/.test(await p.locator("h1").innerText()));
await goto(p, `vehicle/${van}`);
await press(p, "Take it off the road");
ok((await p.getByLabel("Why is it off the road?").inputValue()).includes("Door"), "the reason is ready");
await fair(p, "a vehicle with a form open");
await p.locator('form[data-do="takeoff"] .main').click();
await until("it is off the road", async () => /Off the road since/.test(await main(p)));
await press(p, "Put it back on the road");
await until("it cannot go back yet, and why", async () => /Still open: .*latch/.test(await alert(p)));
await p.getByLabel("Who repairs it").fill("Sample Diesel"); await press(p, "Send the ticked ones to repair");
await until("the job is open", async () => /In repair: .*latch/.test(await main(p)));
await press(p, "It is done");
await p.getByLabel("Parts, in dollars").fill("12.5.0"); await p.getByLabel("Name of the mechanic").fill("Pat Example"); await press(p, "Close the job");
await until("money that is not a number is refused in words", async () => /Type the parts as dollars/.test(await alert(p)));
ok((await p.getByLabel("Name of the mechanic").inputValue()) === "Pat Example", "what was typed is still there after a refusal");
await p.getByLabel("Parts, in dollars").fill("112.50"); await p.getByLabel("Labor, in dollars").fill("80"); await shot(p, "finish"); await fair(p, "closing a job"); await press(p, "Close the job");
if (process.env.DBG) { await wait(800); await shot(p, "dbg"); console.log(JSON.stringify(await p.evaluate(() => [S.busy, S.error, S.open]))); }
await until("it is back on the road", async () => /On the road since/.test(await main(p)));
await p.getByText("What was before").click();
ok(/signed by Pat Example, \$192\.50/.test(await main(p)), "the job is in the past, with its cost");
await shot(p, "vehicle"); await fair(p, "a vehicle");

// ---- the odometer ----
await press(p, "Write down the miles"); await p.getByLabel("Miles on it now").fill("9,999,999"); await press(p, "Save");
await until("a number that cannot be right is asked about", async () => /does not look right/.test(await alert(p)) && (await p.getByText("Is the number right all the same?").isVisible()));
await press(p, "Cancel");
const odo = (await api(`/vehicles/${van}`)).vehicle.odometer_tenths;
await press(p, "Write down the miles"); await p.getByLabel("Miles on it now").fill(String(Math.floor(odo / 10) + 5)); await press(p, "Save");
await until("a right one is kept", async () => (await api(`/vehicles/${van}`)).vehicle.odometer_tenths > odo);

// ---- service, about ----
await press(p, "A service was done"); await p.locator('form[data-do="done"] select').selectOption({ label: "Engine oil and filter" }); await press(p, "Write it down");
await until("the oil is due 5,000 miles from now", async () => /Engine oil and filter\s+in 5,000 miles/.test((await main(p)).replace(/\t/g, " ")));
await press(p, "Change"); await p.getByLabel("VIN").fill("12345678901234567"); await press(p, "Save");
await until("a wrong VIN is refused in words", async () => /VIN is not right/.test(await alert(p)));
await p.getByLabel("VIN").fill("1M8GDM9AXKP042788"); await press(p, "Save");
await until("a right VIN is kept", async () => (await api(`/vehicles/${van}`)).vehicle.vin === "1M8GDM9AXKP042788");

// ---- repairs ----
await goto(p, "repairs"); await until("repairs", async () => /Not sent to repair yet/.test(await main(p))); await fair(p, "repairs"); await shot(p, "repairs");

// ---- supplies: a delivery with a scanner ----
const setup = await api("/setup"), shelf = setup.places.find((x) => !x.vehicle_id).place_id, saline = setup.items.find((i) => /saline/i.test(i.name)), on = "PLC-201";
await goto(p, `place/${shelf}`);
await press(p, "A delivery came");
const scan = async (text) => { await p.getByLabel("Scan the package").fill(text); await p.getByLabel("Scan the package").press("Enter"); };
await scan("garbage"); await until("a code that is none is said to be none", async () => /can be read/.test(await main(p)));
await scan("0100614141007349172812311" + "0SCAN1");
await until("a new package asks for its item once", async () => /Choose the item once/.test(await main(p)));
ok((await p.getByLabel("Lot number").inputValue()) === "SCAN1" && (await p.getByLabel("Expires", { exact: true }).inputValue()) === "2028-12-31", "lot and date come from the code");
await p.locator('select[name="item_id"]').selectOption(saline.item_id); await p.getByLabel("How many", { exact: true }).fill("12"); await fair(p, "a delivery"); await shot(p, "delivery"); await press(p, "Put it in the books");
await until("it is in the books", async () => (await api(`/places/${shelf}`)).lines.some((l) => l.lots.some((h) => h.lot === "SCAN1" && h.n === 12)));
await scan("0100614141007349172812311" + "0SCAN2");
await until("the second package is known", async () => (await p.locator('select[name="item_id"]').inputValue()) === saline.item_id && /saline.*How many\?/i.test(await main(p)));
ok(await p.evaluate(() => document.activeElement.name === "n"), "and only the number is left to type");
await p.keyboard.type("3"); await p.keyboard.press("Enter");
await until("in the books too", async () => (await api(`/places/${shelf}`)).lines.some((l) => l.lots.some((h) => h.lot === "SCAN2" && h.n === 3)));

// ---- count ----
await goto(p, `place/${on}`); await press(p, "Count");
await press(p, "Save the count"); await until("an empty count is refused", async () => /Nothing was counted/.test(await alert(p)));
const strips = (await api(`/places/${on}`)).lines.find((l) => l.lots.length === 1), box = p.locator(`[data-count="${strips.lots[0].lot_id}"]`);
await box.fill("77"); await p.reload(); await p.locator("main h1").waitFor(); await wait(400); await press(p, "Count");
ok((await box.inputValue()) === "77", "a count that was cut off is still there");
await fair(p, "counting"); await press(p, "Save the count");
await until("the count is in the books", async () => (await api(`/places/${on}`)).lines.find((l) => l.item_id === strips.item_id).lots[0].n === 77);
await until("the page is back to the list", async () => !(await box.count())); await press(p, "Count"); ok((await box.inputValue()) === "", "and the next count starts empty"); await press(p, "Stop counting");
const two = (await api(`/places/${shelf}`)).lines.find((l) => l.lots.length > 1);
await goto(p, `place/${shelf}`); await press(p, "Count"); await p.locator(`[data-count="${two.lots[0].lot_id}"]`).fill("1"); await press(p, "Save the count");
await until("half an item is not sent", async () => /every lot of/.test(await alert(p))); await press(p, "Stop counting");

// ---- fill up, waste, order, find ----
await api(`/places/${on}/move`, { lot_id: strips.lots[0].lot_id, n: 77, to_place: "", why: "damaged", note: "" });
await goto(p, "supplies"); await until("a vehicle needs something", async () => (await p.locator('form[data-do="fill"]').count()) > 0); await fair(p, "fill up"); await shot(p, "fill");
const form = p.locator(`form[data-do="fill"][data-id="${on}"]`), many = async () => (await api("/supplies")).need.find((n) => n.place_id === on)?.items || 0, before = await many();
await form.getByRole("button", { name: "I put these on" }).click();
await until("it was filled up", async () => (await many()) < before);
for (const [t, h] of [["expiring", "What expires"], ["order", "What to order"], ["find", "Where is a lot?"], ["places", "All places"]]) { await goto(p, `supplies/${t}`); await until(h, async () => (await p.locator("h1").innerText()) === h); await fair(p, h); await shot(p, "supplies-" + t); }
await goto(p, "supplies/find"); await p.getByLabel("Lot number").fill("scan1"); await press(p, "Find"); await until("the lot is found", async () => /lot SCAN1/.test(await main(p)) && /Supply room/.test(await main(p)));
await goto(p, "setup/items"); const mask = setup.items.find((i) => i.name.startsWith("CPAP"));
await p.locator(`tr[data-k="${mask.item_id}"]`).getByRole("button", { name: "Change" }).click(); await p.getByLabel("On the shelf").fill("500"); await p.getByLabel("Order at this many").fill("400"); await fair(p, "changing an item"); await press(p, "Save");
await until("the item is changed", async () => (await api("/setup")).items.find((i) => i.item_id === mask.item_id).want_shelf === 500);
await goto(p, "supplies/order"); await until("it has to be ordered now", async () => /CPAP mask/.test(await main(p)));
const [file] = await Promise.all([p.waitForEvent("download"), p.getByText("Save as a spreadsheet").click()]); ok(/^order-.*\.csv$/.test(file.suggestedFilename()) && /CPAP mask/.test(readFileSync(await file.path(), "utf8")), "the order as a spreadsheet");
await press(p, "I ordered these"); await until("it is on the way", async () => /On the way/.test(await main(p)) && /Nothing has to be ordered/.test(await main(p))); await shot(p, "ordered"); await fair(p, "on the way");

// ---- costs ----
await goto(p, "costs"); await until("cost a mile", async () => /\$\d\.\d\d a mile/.test(await p.locator("h1").innerText())); await fair(p, "costs"); await shot(p, "costs");
await press(p, "Write down a cost"); await p.locator('select[name="kind"]').selectOption("tires"); await p.getByLabel("Dollars", { exact: true }).fill("1,234.56"); await press(p, "Save");
await until("the cost is there", async () => /\$1,234\.56/.test(await main(p)));
await p.getByRole("button", { name: /Typed wrong: Tires/ }).click(); await until("and is crossed out", async () => (await p.locator("tr.undone").count()) === 1);

// ---- setup ----
for (const t of ["", "/papers", "/places", "/days"]) { await goto(p, "setup" + t); await wait(150); await fair(p, "setup" + t); await shot(p, "setup" + t.replace("/", "-")); }
await goto(p, "setup"); await press(p, "Add a service"); await p.getByLabel("Service", { exact: true }).fill("Wash"); await press(p, "Save"); await until("a service needs miles or days", async () => /how many miles, how many days/.test(await alert(p)));
await p.getByLabel("Every how many days").fill("30"); await p.getByLabel("Cedar 1").check(); await press(p, "Save"); await until("the service is there for one vehicle", async () => /Wash\s+30 days\s+Cedar 1/.test(await main(p)));
await goto(p, "setup/papers"); await press(p, "Add a paper"); await p.getByLabel("Paper", { exact: true }).fill("Tunnel permit"); await p.getByLabel("Ends on").fill("2030-01-31"); await press(p, "Save"); await until("the paper is there", async () => /Tunnel permit/.test(await main(p)) && /Jan 31, 2030/.test(await main(p)));
await goto(p, "setup/places"); await p.locator('[data-do="wantplace"]').selectOption("PLC-205"); const want = p.getByLabel("Gloves, medium"); await want.fill("7"); await want.blur(); await until("a place may differ", async () => (await api("/places/PLC-205/want")).want[setup.items.find((i) => i.name === "Gloves, medium").item_id] === 7);
await goto(p, "setup/days"); await p.getByLabel("Days for an order to come").fill("9"); await press(p, "Save"); await until("the warnings are kept", async () => (await api("/setup")).settings.lead_days === 9);

// ---- the program goes away and comes back ----
await goto(p, `vehicle/VEH-201`); await press(p, "Something is wrong"); await p.getByLabel("What is wrong?").fill("Cup holder"); kid.kill(); await wait(400); await press(p, "Write it down");
await until("no answer is said plainly", async () => /Nothing was saved/.test(await alert(p))); ok((await p.getByLabel("What is wrong?").inputValue()) === "Cup holder", "and the words are still there");
await start(); await press(p, "Write it down"); await until("the second try is kept", async () => /Cup holder/.test(await main(p)));

await goto(p, "log"); await until("the record of use", async () => /Wrote down the miles/.test(await main(p))); await fair(p, "the record of use"); await shot(p, "log");

// ---- small and large, light and dark, and the keyboard ----
const small = await page({ width: 390, height: 844 });
for (const t of ["today", "vehicle/VEH-204", "repairs", "supplies", "supplies/order", "supplies/expiring", `place/${on}`, "costs", "setup", "setup/items", "log"]) { await goto(small, t); await wait(250); await sideways(small, `${t} on a phone`); await fair(small, `${t} on a phone`); await shot(small, "phone-" + t.replace(/\W+/g, "-")); }
await goto(small, `place/${on}`); await press(small, "Count"); await sideways(small, "counting on a phone"); await shot(small, "phone-count");
const dark = await page({ width: 1360, height: 950 }, true);
for (const t of ["today", "vehicle/VEH-204", "supplies", "costs", "setup"]) { await goto(dark, t); await wait(250); await fair(dark, `${t} in the dark`); await shot(dark, "dark-" + t.replace(/\W+/g, "-")); }
await goto(p, "today"); await p.reload(); await p.locator("nav").waitFor(); await wait(200); await p.keyboard.press("Tab"); ok(/Skip to the page/.test(await p.evaluate(() => document.activeElement.textContent)), "the first Tab offers to skip to the page");

ok(!errors.length, `the pages report no errors: ${[...new Set(errors)].slice(0, 5).join(" | ")}`);
console.log(`${passed} passed, ${failed} failed (${kind})`);
await b.close();
process.exit(failed ? 1 : 0);
