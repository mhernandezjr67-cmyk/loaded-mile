// Every screen in a real browser. All data is made up.
//
//   DATABASE_URL=postgres://... node test/e2e.mjs
//   BROWSER=webkit node test/e2e.mjs
//
// Needs Playwright, an empty database, and the program built: SAFETY says where.
import { spawn } from "node:child_process";
import { mkdirSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
const pw = createRequire(import.meta.url)(process.env.PLAYWRIGHT || "playwright");
const here = (p) => new URL(p, import.meta.url).pathname;
const kind = process.env.BROWSER || "chromium", OUT = here("./out/");
mkdirSync(OUT, { recursive: true });
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const URL_ = "http://127.0.0.1:8396", A = "AGY-CEDAR";
let kid;
const start = async () => { kid = spawn(process.env.SAFETY || here("../safety"), ["serve", "-sample", "-addr", "127.0.0.1:8396"], { stdio: ["ignore", "ignore", process.env.LOUD ? "inherit" : "ignore"] }); for (let i = 0; i < 900; i++) { try { if ((await fetch(URL_ + "/healthz")).ok) return; } catch { /* not yet */ } await wait(100); } throw new Error("the program did not start"); };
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


const field = (x, label) => x.locator(`xpath=.//label[text()[normalize-space()=${JSON.stringify(label)}]]//*[self::input or self::select]`).first();
const form = (x) => x.locator("form.sheet").first();
const area = (x, label) => x.locator(`xpath=.//label[text()[normalize-space()=${JSON.stringify(label)}]]//textarea`).first();
const today = (await (await fetch(URL_ + "/api/agencies")).json()).agencies[0].today;

const D = (n) => new Date(Date.parse(today + "T12:00:00Z") + n * 864e5).toISOString().slice(0, 10);
const mark = (p, name) => p.getByRole("button", { name: `Mark: ${name}` }).first();

// ---- the clock ----
const p = await page();
await until("the page says how much time is left", async () => /^\d+ minutes until the next deadline$/.test(await p.locator("h1").innerText()));
ok(await p.locator(".clock > li").count() === 6, "six steps hang on the clock");
ok(/Get them to a doctor now/.test(await p.locator(".clock > li").first().innerText()), "the doctor comes first");
await fair(p, "today"); await shot(p, "today");

// ---- a report by somebody of the crew ----
await goto(p, "report");
await field(p, "Who").selectOption({ label: "Harper Trial" });
await p.getByLabel("Blood or a body fluid got into the eyes, the mouth or broken skin").check();
await area(p, "What happened?").fill("<b>Vomit</b> with blood in one eye");
ok(await area(p, "What happened?").inputValue() === "<b>Vomit</b> with blood in one eye", "the words stay when the page changes");
await field(p, "What was hurt, and how").fill("Left eye");
await fair(p, "report"); await shot(p, "report");
// The program is away for a moment: nothing typed is lost, and it is not kept twice.
let lost = 1;
await p.route("**/reports", async (r) => { if (lost-- > 0) { await r.fetch(); await r.abort(); } else await r.continue(); });
await press(p, "Send the report");
await until("it says that it did not get through", async () => /does not answer/.test(await alert(p)));
ok(/Vomit/.test(await area(p, "What happened?").inputValue()), "nothing typed is lost");
await press(p, "Send the report");
await until("the steps come at once", async () => (await p.locator("h1").innerText()) === "The report is in. Now do this");
ok(/Cedar Sample Hospital/.test(await main(p)) && /Morgan Fakewell/.test(await main(p)), "where to go and whom to call");
ok((await api(`/cases?year=${today.slice(0, 4)}`)).cases.filter((c) => /Vomit/.test(c.form.happened)).length === 1, "one case from two tries");
await fair(p, "sent"); await shot(p, "sent");

// ---- the case ----
await p.getByRole("link", { name: "Open the case" }).click();
await until("the case opens", async () => (await p.locator("h1").innerText()) === "Harper Trial: splash");
ok(await p.locator("main b:has-text('Vomit')").count() === 0, "words are only words");
ok(/Not on the log|Not decided yet/.test(await main(p)), "it says where it stands");
await press(p, "Change what decides this");
await fair(p, "facts"); await shot(p, "facts");
const g = (x, legend, what) => x.locator("fieldset", { has: p.locator("legend", { hasText: legend }) }).getByLabel(what, { exact: true });
await g(p, "Did work cause it", "Yes").check(); await g(p, "Is it a new case", "Yes").check(); await g(p, "What care did it take", "More than first aid").check();
await press(p, "Save");
await until("medical care puts it on the log", async () => /On the log as number \d+: other recorded case/.test(await main(p)));
await press(p, "Change the days");
await press(p, "Add a stretch");
const stretch = p.locator("form[data-do=days] .fields");
ok(await stretch.count() === 2, "a second stretch");
await stretch.nth(0).locator("input").nth(0).fill(D(1)); await stretch.nth(0).locator("input").nth(1).fill(D(2));
await stretch.nth(1).locator("select").selectOption("limited"); await stretch.nth(1).locator("input").nth(0).fill(D(3));
await fair(p, "days");
await press(p, "Save the days");
await until("the days decide the column", async () => /days away from work/.test(await p.locator("h2").first().innerText()));
await until("and one goes on", async () => /and still going on/.test(await main(p)));
await press(p, "Close the case");
await until("it cannot be closed yet", async () => /Something is still to do/.test(await alert(p)));
await press(p, "Fill it in");
await field(p, "Home address").fill("12 Sample Street"); await field(p, "Birth date").fill("1991-02-03"); await field(p, "Sex").selectOption("female"); await field(p, "Cause").selectOption("blood");
await fair(p, "form"); await shot(p, "form");
await press(p, "Save the report");
await until("the report has it", async () => /12 Sample Street/.test(await main(p)) && !/birth date/.test(await main(p)));
await mark(p, "Get them to a doctor now").click();
await fair(p, "a step");
await press(p, "Keep it");
await until("the step is done", async () => await p.locator(".clock > .done").count() === 1);
await p.getByRole("button", { name: "Take back: Get them to a doctor now" }).click();
await until("and taken back", async () => await p.locator(".clock > .done").count() === 0);
await mark(p, "Ask the hospital to test the patient").click();
await p.getByLabel("It was not needed", { exact: true }).check(); await press(p, "Keep it");
await until("not needed wants a reason", async () => /Say why/.test(await alert(p)));
await field(p, "Note, or why it was not needed").fill("The patient said no"); await press(p, "Keep it");
await until("then it is kept", async () => /The patient said no/.test(await main(p)) && await p.locator(".clock > .done").count() === 1);
await press(p, "Add a scan");
await p.locator("input[type=file]").setInputFiles({ name: "opinion.pdf", mimeType: "application/pdf", buffer: Buffer.from("%PDF-1.4\nmade up\n") });
await press(p, "Keep it");
await until("the scan is there", async () => await p.getByRole("link", { name: "opinion.pdf" }).count() === 1);
await p.locator("summary", { hasText: /^Changed/ }).click();
ok(/Care: from nothing to medical|care: from nothing to medical/i.test(await main(p)), "what it was before");
await fair(p, "case"); await shot(p, "case");
await p.emulateMedia({ media: "print" });
ok(!(await p.locator(".clock").first().isVisible()) && await p.locator(".report").first().isVisible(), "on paper there is only the report");
await p.emulateMedia({ media: null });

// ---- two people at the same time ----
const q = await page();
await q.goto(p.url()); await until("the same case twice", async () => /Harper Trial/.test(await q.locator("h1").innerText()));
for (const x of [p, q]) { await press(x, "Fill it in"); await field(x, "Job").fill(x === p ? "PARAMEDIC 1" : "PARAMEDIC 2"); }
await press(p, "Save the report"); await until("the first is kept", async () => /PARAMEDIC 1/.test(await main(p)));
await press(q, "Save the report"); await until("the second is told", async () => /Somebody else changed this case/.test(await alert(q)));
ok(await field(q, "Job").inputValue() === "PARAMEDIC 2", "and loses nothing typed");
await q.context().close();

// ---- cases, the log, causes ----
await goto(p, "cases"); ok(/cases in \d{4}/.test(await p.locator("h1").innerText()), "the cases of the year"); await fair(p, "cases"); await shot(p, "cases");
await p.getByRole("link", { name: String(+today.slice(0, 4) - 1), exact: true }).click();
await until("the year before", async () => (await p.locator("h1").innerText()).endsWith(String(+today.slice(0, 4) - 1)));
await p.locator("tbody a").first().click(); await until("an old case is closed", async () => /Closed\./.test(await main(p)));
await press(p, "Open it again"); await until("and can be opened", async () => await p.getByRole("button", { name: "Close the case" }).count() === 1); await press(p, "Close the case");
await goto(p, "log"); await fair(p, "log"); await shot(p, "log");
ok(/Privacy case/.test(await main(p)) && !/Devon Mockup/.test(await p.locator(".ruled").innerText()), "a needle has no name on the log");
const n = (await p.locator(".ruled tfoot").innerText()).split(/\s+/).slice(1, 5).map(Number).reduce((a, b) => a + b);
ok((await p.locator("h1").innerText()).startsWith(`${n} recorded`), "the columns add up");
const [down] = await Promise.all([p.waitForEvent("download"), p.getByRole("link", { name: "Download as a table" }).click()]);
const table = readFileSync(await down.path(), "utf8"); ok(table.trim().split("\n").length === n + 1 && !table.includes("Devon Mockup"), "the table has the same lines");
await press(p, "Change these numbers"); await field(p, "Hours worked by all of them").fill("50,000"); await press(p, "Save");
await until("the rate follows", async () => (await main(p)).includes(`${(n * 4).toFixed(1)} recorded cases for every 100`));
await p.evaluate(() => { window.print = () => { window.printed = [getComputedStyle(document.querySelector(".p-log")).display, document.body.className]; }; });
await press(p, "Print the summary to hang up"); ok((await p.evaluate(() => window.printed))[1] === "p-sum" && await p.evaluate(() => document.body.className) === "", "the summary prints alone");
await goto(p, "causes"); ok(await p.locator(".bars i").count() > 3, "bars for the causes"); await fair(p, "causes"); await shot(p, "causes");
await field(p, "From").fill("2020-01-01"); await field(p, "To").fill("2020-02-01"); await press(p, "Show");
await until("a quiet time", async () => /Nothing was reported/.test(await main(p)));

// ---- setup and the record ----
await goto(p, "setup"); await fair(p, "setup"); await shot(p, "setup");
await p.getByLabel(/It belongs to a city/).check(); await press(p, "Save");
await until("kept", async () => (await api("/settings")).settings.public === true);
await goto(p, "log"); ok(/do not ask a city/.test(await main(p)), "a county is told that the log is its own choice");
await goto(p, "setup"); await p.getByLabel(/It belongs to a city/).uncheck(); await press(p, "Save"); await until("and back", async () => (await api("/settings")).settings.public === false);
await press(p, "Add a person"); await field(p, "Name").fill("Office Person"); await press(p, "Add"); await until("a new person", async () => /Office Person/.test(await main(p)));
await goto(p, "record"); ok(/Changed the setup/.test(await main(p)) && /Reported a case: Harper Trial/.test(await main(p)), "the record of use"); await fair(p, "record");

// ---- phone, dark, words, somebody who may only report ----
const f = await page({ width: 390, height: 844 }, true), CASE = (await api("/today")).open[0].case_id;
for (const x of ["today", "report", "cases", "case/" + CASE, "log", "causes", "setup", "record"]) { await goto(f, x); await sideways(f, x); await fair(f, `${x} on a dark phone`); await shot(f, `phone-${x.split("/")[0]}`); }
await f.context().close();
const c2 = await b.newContext({ viewport: { width: 1000, height: 800 } }), w = await c2.newPage(); w.on("pageerror", (e) => errors.push(e.message));
await w.route("**/api/agencies", async (r) => { const a = await r.fetch(), j = await a.json(); for (const x of j.agencies) x.may_manage = false; j.user_id = "crw-cedar-03"; await r.fulfill({ json: j }); });
await w.goto(`${URL_}/#/${A}/cases`); await w.locator("main h1").first().waitFor();
ok(/Report an injury/.test(await w.locator("h1").innerText()) && await w.locator("nav a").count() === 1, "others see only the report");
ok(await field(w, "Who").evaluate((e) => e.selectedOptions[0].text) === "Jules Exampleton", "and are chosen already");

ok(!errors.length, `no errors in the pages: ${errors.slice(0, 5).join(" | ")}`);
await b.close();
console.log(`${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
