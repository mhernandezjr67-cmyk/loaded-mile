// Every screen in a real browser. All data is made up.
//
//   DATABASE_URL=postgres://... node test/e2e.mjs
//   BROWSER=webkit node test/e2e.mjs
//
// Needs Playwright, an empty database, and the program built: HOURS says where.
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
const start = async () => { kid = spawn(process.env.HOURS || here("../hours"), ["serve", "-sample", "-addr", "127.0.0.1:8395"], { stdio: ["ignore", "ignore", process.env.LOUD ? "inherit" : "ignore"] }); for (let i = 0; i < 900; i++) { try { if ((await fetch(URL_ + "/healthz")).ok) return; } catch { /* not yet */ } await wait(100); } throw new Error("the program did not start"); };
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


const field = (x, label) => x.locator(`xpath=.//label[text()[normalize-space()="${label}"]]//*[self::input or self::select]`).first();
const form = (x) => x.locator("form.sheet").first();
const today = (await (await fetch(URL_ + "/api/agencies")).json()).agencies[0].today;

// ---- this week ----
const p = await page();
await until("the page says who goes over 40 hours", async () => /goes? over 40 hours|will go over 40 hours/.test(await p.locator("h1").innerText()));
ok((await p.locator(".week li:not(.head)").count()) === 14, "fourteen people");
ok((await p.locator(".week i").evaluateAll((l) => l.filter((e) => !e.style.left || !e.style.width).length)) === 0, "every piece of a bar has its place");
await fair(p, "this week"); await shot(p, "week");
await p.getByRole("link", { name: "Week before" }).click();
await until("the week before is over", async () => /went over 40 hours|Nobody went/.test(await p.locator("h1").innerText()) && !(await p.locator(".bar .plan").count()));
await p.getByRole("link", { name: "This week", exact: true }).last().click();
await until("and back", async () => /goes? over|will go over/.test(await p.locator("h1").innerText()));

// ---- to settle ----
await goto(p, "fix"); await wait(300);
const issues = (await api("/fix")).issues.filter((i) => i.blocking);
ok(issues.length > 0 && Number(await p.locator("nav b").innerText()) === issues.length, `the tab counts them (${issues.length})`);
await shot(p, "fix");
for (const i of issues) {
  const li = p.locator(`li[data-k="${i.code}:${i.duty_id || i.shift_id}:${i.staff_id}"]`), left = Number(await p.locator("nav b").innerText());
  if (i.code === "open") {
    await li.getByRole("button", { name: "Give the time it ended" }).click();
    ok((await field(li, "To").inputValue()).length === 16, "the planned end is ready");
    await fair(p, "giving a time");
    await li.getByRole("button", { name: "Save" }).click();
    ok(await field(li, "How do you know?").evaluate((e) => !e.validity.valid), "a reason is needed");
    await field(li, "How do you know?").fill("The next crew saw them leave"); await li.getByRole("button", { name: "Save" }).click();
  } else if (i.code === "missed") {
    await li.getByRole("button", { name: "They worked" }).click();
    await field(li, "To").fill((await field(li, "From").inputValue()).slice(0, 11) + "05:00"); await field(li, "How do you know?").fill("On the chart"); await li.getByRole("button", { name: "Save" }).click();
    await until("an end before the start is refused", async () => (await p.locator("[role=alert]").count()) === 1);
    ok((await field(li, "How do you know?").inputValue()) === "On the chart", "and what was typed stays");
    await li.getByRole("button", { name: "Cancel" }).click(); await li.getByRole("button", { name: "They did not come" }).click();
  } else if (i.code === "class" && i.staff_id.startsWith("OFF")) {
    await li.getByRole("button", { name: "It was not work" }).click(); await fair(p, "why a class was not work"); await field(li, "Why was it not work?").fill("On their own, not about the job"); await li.getByRole("button", { name: "Keep it" }).click();
  } else if (i.code === "class") {
    await li.getByRole("button", { name: "Count it as work" }).click(); ok((await field(li, "Work").inputValue()) === "training" && (await field(li, "From").inputValue()).endsWith("T20:00"), "the class's own time is ready"); await field(li, "How do you know?").fill("Sign-in sheet"); await li.getByRole("button", { name: "Save" }).click();
  } else await li.getByRole("button", { name: "Yes, it is right" }).click();
  await until(`${i.code} is settled`, async () => (await li.count()) === 0 && (left === 1 ? /Nothing to settle/.test(await main(p)) : Number(await p.locator("nav b").innerText()) === left - 1));
}
await fair(p, "nothing to settle");

// ---- times ----
const who = "CRW-CEDAR-03";
await goto(p, `time/${who}`); await p.locator("tbody tr").first().waitFor();
await fair(p, "a person's times"); await shot(p, "time");
ok((await p.locator(".strip i").count()) > 0, "sleep is cut out of the duty");
const before = (await api(`/time?from=${today}&to=${today}&staff_id=${who}`)).names[who];
ok((await p.locator("h1").innerText()) === before, "with the person's name");
await press(p, "Add time");
const day = (n) => new Date(Date.parse(today + "T12:00:00Z") + n * 864e5).toISOString().slice(0, 10);
const busy = (await api(`/time?from=${day(-13)}&to=${today}&staff_id=${who}`)).duties.map((d) => [d.from.slice(0, 10), (d.to || d.from).slice(0, 10)]).flat();
const free = [...Array(12)].map((_, i) => day(-12 + i)).find((d) => !busy.includes(d));
await field(form(p), "From").fill(`${free}T08:00`); await field(form(p), "To").fill(`${free}T12:30`); await field(p, "Work").selectOption({ label: "Training" });
await field(p, "Fully off duty from").fill(`${free}T10:00`); await field(p, "How do you know?").fill("Sign-in <sheet>");
await p.locator('form[data-do="change"] .main').click(); await until("both ends of the time off are needed", async () => /both ends/.test(await alert(p)));
ok((await field(p, "Work").inputValue()) === "training", "the choice stays");
await field(p, "Until").fill(`${free}T10:20`); await p.locator('form[data-do="change"] .main').click();
await until("the class is there", async () => /Training/.test(await p.locator("tbody").innerText()));
const added = (await api(`/time?from=${free}&to=${free}&staff_id=${who}`)).duties[0];
ok(added.work_minutes === 270 && added.notes.some((n) => n.code === "short_meal"), "a meal of 20 minutes counts as work, and it says so");
const row = p.locator(`tr[data-k="${added.duty_id}"]`);
await row.getByRole("button").click(); await field(p, "Until").fill(`${free}T10:45`); await field(p, "How do you know?").fill("It was 45 minutes"); await p.locator('form[data-do="change"] .main').click();
await until("45 minutes do not count", async () => /3:45/.test(await row.innerText()));
await row.getByRole("button").click(); await press(p, "What was changed before");
await until("what was changed, by whom and why", async () => /Sign-in <sheet>/.test(await main(p)) && /It was 45 minutes/.test(await main(p)));
await fair(p, "a change with its past"); await shot(p, "time-change");
await press(p, "It should not count at all"); await field(p, "Why does it not count?").fill("Wrong person"); await press(p, "Take it out");
await until("and it is gone", async () => (await row.count()) === 0);

// ---- pay ----
await goto(p, "pay"); await p.locator("tbody tr").first().waitFor();
await fair(p, "pay"); await shot(p, "pay");
const first = await p.locator('[data-do="period"]').inputValue(), sheet = await api(`/periods/${first}`);
const usd = (c) => `$${(c / 100).toLocaleString("en-US", { minimumFractionDigits: 2 })}`;
ok((await p.locator("h1").innerText()).startsWith(usd(sheet.cents)), "the whole sum is in front");
ok(sheet.slips.reduce((n, s) => n + s.cents, 0) === sheet.cents && sheet.slips.every((s) => s.lines.reduce((n, l) => n + l.cents, 0) === s.cents), "slips add up to the sheet, and lines to slips");
const ot = sheet.slips.find((s) => s.overtime_minutes > 0);
await p.locator(`tr[data-k="${ot.staff_id}"]`).getByRole("button").click();
await until("how it gets there", async () => /Overtime premium/.test(await main(p)) && /regular rate \$/.test(await main(p)) && (await main(p)).includes(usd(ot.cents)));
await fair(p, "how a slip adds up"); await shot(p, "pay-how");
await press(p, "Add other pay"); await field(form(p), "Who").selectOption({ index: 2 }); await field(p, "What").selectOption("bonus");
await until("a bonus asks for its time", async () => (await p.getByLabel("Earned from").count()) === 1);
ok((await field(form(p), "Who").inputValue()) !== "", "the person stays chosen");
await field(p, "Dollars").fill("120.50"); await p.getByLabel("Earned from").fill(sheet.start_date); await field(form(p), "to").fill(sheet.end_date); await fair(p, "other pay"); await press(p, "Add it");
await until("the bonus is part of the pay", async () => { const s = await api(`/periods/${first}`); return s.cents >= sheet.cents + 12050 && (await p.locator("h1").innerText()).startsWith(usd(s.cents)); });
await p.getByRole("button", { name: /Take back .*onus/ }).first().click();
await until("and is taken back", async () => (await p.locator("h1").innerText()).startsWith(usd(sheet.cents)));
await p.evaluate(() => { window.print = () => { window.printed = document.querySelectorAll(".slip").length; }; });
await press(p, "Print the slips"); ok((await p.evaluate(() => window.printed)) === sheet.slips.length, "a slip for each person is ready to print");
if (kind === "chromium") await p.pdf({ path: `${OUT}slips.pdf` });
await p.reload(); await p.locator("tbody tr").first().waitFor();
// Something changes while the page is open: what a person saw is what they approve.
await api("/others", { staff_id: "CRW-CEDAR-02", kind: "gift", on_date: sheet.end_date, cents: 100, minutes: 0, note: "", from_date: "", to_date: "" });
await p.getByRole("button", { name: /^Approve/ }).click();
await until("a sum that has changed is not approved", async () => (await p.locator("[role=alert]").count()) === 1);
await goto(p, "week"); await goto(p, "pay"); await p.locator("tbody tr").first().waitFor();
await p.getByRole("button", { name: /^Approve/ }).click(); await until("the period is approved", async () => /Approved by/.test(await main(p)));
await until("the address keeps the period", async () => p.url().endsWith(first));
const [file] = await Promise.all([p.waitForEvent("download"), p.getByRole("link", { name: "Save for the payroll company" }).click()]);
const csv = readFileSync(await file.path(), "utf8"); ok(csv.split("\n").length > 14 && /Emery Testwood/.test(csv), "the file for the payroll company");
await fair(p, "an approved period"); await shot(p, "pay-approved");
// A late change to an approved period goes on the next pay.
const paid = (await api(`/time?from=${first}&to=${sheet.end_date}&staff_id=${ot.staff_id}`)).duties.find((d) => d.to);
const later = new Date(Date.parse(paid.to) + 36e5).toISOString();
await fetch(`${URL_}/api/agencies/${A}/duties/${paid.duty_id}`, { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ from: paid.from, to: later, kind: paid.kind, long: paid.long, off: paid.off, why: "One hour was missing" }) });
await goto(p, "week"); await goto(p, "pay"); await wait(400); const now = await p.locator('[data-do="period"]').inputValue(); ok(now !== first, "the next period is open");
await p.locator(`tr[data-k="${ot.staff_id}"]`).getByRole("button").click(); await until("the correction is on the next slip", async () => /Correction for/.test(await main(p)));

// ---- people ----
await goto(p, "people"); await p.locator("tbody tr").first().waitFor(); await fair(p, "people"); await shot(p, "people");
await p.getByRole("link", { name: "Add a person" }).click(); await field(p, "Name").fill("Quinn Standin"); await field(p, "Usual work").selectOption({ label: "Office" }); await press(p, "Save");
await until("the new person has a page", async () => (await p.locator("h1").innerText()) === "Quinn Standin");
await field(p, "Dollars an hour").fill("abc"); await press(p, "Set the rate"); await until("a rate has to be dollars", async () => /such as 24\.50/.test(await alert(p)));
await field(p, "Dollars an hour").fill("19.75"); await press(p, "Set the rate"); await until("the rate is there", async () => /\$19\.75/.test(await main(p)));
await fair(p, "a person"); await shot(p, "person");

// ---- setup ----
await goto(p, "setup"); await field(p, "Rounding").waitFor(); await fair(p, "setup"); await shot(p, "setup");
await field(p, "Starts on").selectOption("1"); await press(p, "Add a kind"); await p.getByLabel("Kind of work 4").fill("Standing by at events"); await press(p, "Add one"); await p.locator('[name="x-name-1"]').fill("Weekends"); await p.locator('[name="x-days-1"]').selectOption("6,0");
ok((await field(p, "Starts on").inputValue()) === "1", "a choice made before stays"); await field(p, "Starts on").selectOption("0"); await field(p, "Rounding").selectOption("6"); await press(p, "Save the setup");
await until("the setup is kept", async () => { const s = (await api("/settings")).settings; return s.kinds.length === 4 && s.extras.length === 2 && s.extras[1].weekdays.join() === "6,0" && s.round === 6 && s.week_day === 0; });
ok((await api("/periods")).periods.filter((x) => !x.approved_by).length === 1, "one open period"); const open1 = await api(`/periods/${today}`); ok(open1.slips.every((s) => !s.issues.some((i) => i.code === "paid_too_much") && Object.keys(s.corrections || {}).every((k) => k === first)), "and a new setup changes nothing that is approved");

// ---- the program goes away and comes back ----
await goto(p, `time/${who}`); await p.locator("tbody tr").first().waitFor(); await press(p, "Add time"); await field(form(p), "From").fill(`${free}T08:00`); await field(form(p), "To").fill(`${free}T09:00`); await field(p, "How do you know?").fill("Vehicle washed"); kid.kill(); await wait(400);
await p.locator('form[data-do="change"] .main').click(); await until("no answer is said plainly", async () => /Nothing was saved/.test(await alert(p))); ok((await field(p, "How do you know?").inputValue()) === "Vehicle washed", "and the words are still there");
await start(); await p.locator('form[data-do="change"] .main').click(); await until("the second try is kept", async () => (await api(`/time?from=${free}&to=${free}&staff_id=${who}`)).duties.length === 1);
await goto(p, "log"); await until("the record of use", async () => /Approved the pay period/.test(await main(p)) && /Changed the setup/.test(await main(p))); await fair(p, "the record of use"); await shot(p, "log");

// ---- another time zone: the agency's own time is shown ----
const c2 = await b.newContext({ timezoneId: "Asia/Tokyo" }), far = await c2.newPage(); await far.goto(`${URL_}/#/${A}/time/${who}`); await far.locator("tbody tr").first().waitFor(); await goto(p, `time/${who}`); await p.locator("tbody tr").first().waitFor();
ok((await far.locator("tbody tr td").first().innerText()) === (await p.locator("tbody tr td").first().innerText()), "the same times from Tokyo");

// ---- small and large, light and dark, and the keyboard ----
const small = await page({ width: 390, height: 844 });
for (const t of ["week", "fix", "time", `time/${who}`, "pay", "people", `people/${who}`, "setup", "log"]) { await goto(small, t); await wait(300); await sideways(small, `${t} on a phone`); await fair(small, `${t} on a phone`); await shot(small, "phone-" + t.replace(/\W+/g, "-")); }
await goto(small, "pay"); await wait(300); await small.getByRole("button", { name: /^How/ }).first().click(); await sideways(small, "a slip on a phone"); await shot(small, "phone-slip");
await goto(small, `time/${who}`); await wait(300); await small.getByRole("button", { name: /^Change/ }).first().click(); await sideways(small, "a change on a phone"); await shot(small, "phone-change");
const dark = await page({ width: 1360, height: 950 }, true);
for (const t of ["week", `time/${who}`, "pay", "people", "setup"]) { await goto(dark, t); await wait(300); await fair(dark, `${t} in the dark`); await shot(dark, "dark-" + t.replace(/\W+/g, "-")); }
await goto(p, "week"); await p.reload(); await p.locator("nav").waitFor(); await wait(200); await p.keyboard.press("Tab"); ok(/Skip to the page/.test(await p.evaluate(() => document.activeElement.textContent)), "the first Tab offers to skip to the page");

ok(!errors.length, `the pages report no errors: ${[...new Set(errors)].slice(0, 5).join(" | ")}`);
console.log(`${passed} passed, ${failed} failed (${kind})`);
await b.close();
process.exit(failed ? 1 : 0);
