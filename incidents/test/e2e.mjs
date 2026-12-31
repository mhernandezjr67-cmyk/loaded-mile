// Every screen in a real browser. All data is made up.
//
//   DATABASE_URL=postgres://... node test/e2e.mjs
//   BROWSER=webkit node test/e2e.mjs
//
// Needs Playwright, an empty database, and the program built: INCIDENTS says where.
import { spawn } from "node:child_process";
import { mkdirSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
const pw = createRequire(import.meta.url)(process.env.PLAYWRIGHT || "playwright");
const here = (p) => new URL(p, import.meta.url).pathname;
const kind = process.env.BROWSER || "chromium", OUT = here("./out/");
mkdirSync(OUT, { recursive: true });
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const URL_ = "http://127.0.0.1:8398", A = "AGY-CEDAR";
let kid;
const start = async () => { kid = spawn(process.env.INCIDENTS || here("../incidents"), ["serve", "-sample", "-addr", "127.0.0.1:8398"], { stdio: ["ignore", "ignore", process.env.LOUD ? "inherit" : "ignore"] }); for (let i = 0; i < 900; i++) { try { if ((await fetch(URL_ + "/healthz")).ok) return; } catch { /* not yet */ } await wait(100); } throw new Error("the program did not start"); };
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
  await p.goto(URL_); await p.locator(".inbox, main h1").first().waitFor();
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
const mark = (x, name) => x.getByRole("button", { name: `Done: ${name}` }).first();
const step = (x, name) => x.locator(".steps > li", { hasText: name }).first();

// ---- the open ones ----
const p = await page();
await p.locator(".inbox").waitFor();
ok(await p.locator(".inbox > li").count() === 4, "four are open");
ok(/suction/.test(await p.locator(".inbox > li").first().innerText()) && /suction/.test(await p.locator(".pane > .noprint > blockquote").innerText()), "the most urgent is on top and is shown");
await fair(p, "open"); await shot(p, "open");
await p.locator(".inbox a", { hasText: "bruises" }).click();
await until("another is shown", async () => /bruises/.test(await p.locator(".pane > .noprint > blockquote").innerText()));
ok(await p.locator('.steps a[href="tel:18002525400"]').count() === 1, "the hotline can be called");
ok(await p.locator(".inbox [aria-current]").innerText().then((t) => /bruises/.test(t)), "and is marked in the list");

// ---- a report ----
await goto(p, "report");
await p.getByLabel("A child, an older or a disabled person may be abused or neglected").check();
await until("it says who has to call", async () => /You call the state yourself/.test(await main(p)));
await fair(p, "report about abuse");
await p.getByLabel("Somebody complained", { exact: true }).check();
await area(p, "What happened?").fill("<b>The driver</b> played loud music");
await field(p, "Vehicle").selectOption({ label: "Cedar 3" });
await p.locator("select[name=addstaff]").selectOption({ label: "Harper Trial" });
await p.locator("select[name=addstaff]").selectOption({ label: "Kai Pattern" });
await until("two were there", async () => await p.locator(".chosen > span").count() === 2);
await p.getByRole("button", { name: "Take Kai Pattern away" }).click();
await until("only one was", async () => await p.locator(".chosen > span").count() === 1);
ok(await area(p, "What happened?").inputValue() === "<b>The driver</b> played loud music", "the words stay while the page changes");
await field(p, "Who said it?").selectOption({ label: "Family or a friend" });
await field(p, "Their name").fill("Jordan Newname"); await field(p, "How to reach them").fill("555-0142");
await fair(p, "report"); await shot(p, "report");
// The program is away for a moment: nothing typed is lost, and it is not kept twice.
let lost = 1;
await p.route("**/reports", async (r) => { if (lost-- > 0) { await r.fetch(); await r.abort(); } else await r.continue(); });
await press(p, "Send the report");
await until("it says that it did not get through", async () => /does not answer/.test(await alert(p)));
ok(/loud music/.test(await area(p, "What happened?").inputValue()), "nothing typed is lost");
await press(p, "Send the report");
await until("it is in", async () => (await p.locator("h1").innerText()) === "It is in");
ok((await api(`/cases?year=${today.slice(0, 4)}`)).cases.filter((c) => /loud music/.test(c.form.happened)).length === 1, "one incident from two tries");
await p.getByRole("link", { name: "Open it" }).click();
await until("it opens", async () => /loud music/.test(await p.locator(".pane > .noprint > blockquote").innerText()));
ok(await p.locator("main b:has-text('driver')").count() === 0, "words are only words");
ok(/Harper Trial/.test(await main(p)) && /Cedar 3/.test(await main(p)) && /Jordan Newname/.test(await main(p)), "with all that was said");
const CASE = p.url().split("/").at(-1);

// ---- the facts decide the steps ----
await press(p, "Change the facts");
await fair(p, "facts"); await shot(p, "facts");
await p.getByLabel("They asked where else they can complain", { exact: true }).check();
await p.getByLabel(/Serious: a danger/).check();
await field(p, "The state asks for the findings by").fill(D(12));
await press(p, "Save");
await until("more is to be done", async () => await step(p, "Tell the medical director").count() === 1 && await step(p, "Send the findings to the state").count() === 1);
ok(/Paste here the statement/.test(await main(p)), "the state's statement is there to print");
await press(p, "Change the facts");
await p.locator("form select[name=kind]").selectOption("vehicle");
await p.getByLabel("It hurt or killed somebody", { exact: true }).check();
await press(p, "Save");
await until("a crash has to be told", async () => /by law/.test(await step(p, "Tell the state's EMS office about the crash").innerText()));
await press(p, "Change the facts");
await p.locator("form select[name=kind]").selectOption("complaint"); await p.getByLabel("Some, and it passes", { exact: true }).check(); await p.getByLabel("They asked where else they can complain", { exact: true }).uncheck(); await field(p, "The state asks for the findings by").fill("");
await press(p, "Save");
await until("three are left", async () => await p.locator(".pane .steps > li").count() === 3);

// ---- what was found ----
await press(p, "Close");
await until("it cannot be closed yet", async () => /Something is still to do/.test(await alert(p)));
await press(p, "Write it down");
await area(p, "What happened, and how you know it").fill("The radio was on.\nBoth say so.");
await p.getByLabel("It happened as reported", { exact: true }).check(); await p.getByLabel("How somebody behaved", { exact: true }).check();
await press(p, "Add a change"); await field(p, "What").fill("No radio with a patient aboard"); await field(p, "Who does it").fill("Robin");
await press(p, "Add a change"); await until("two changes", async () => await p.locator(".act").count() === 2);
ok(await p.locator(".act input").first().inputValue() === "No radio with a patient aboard", "the first keeps its words");
await p.getByRole("button", { name: "Take change 2 away" }).click();
await fair(p, "review"); await shot(p, "review");
await press(p, "Save");
await until("the change is a step", async () => /Robin/.test(await step(p, "No radio with a patient aboard").innerText()));
ok(/How somebody behaved/.test(await main(p)), "and the cause is named");
await press(p, "Write the letter");
ok((await area(p, "The letter").inputValue()).startsWith("Dear Jordan Newname,"), "the letter begins with the name and nothing else");
await area(p, "The letter").fill("Dear Jordan Newname,\n\nYou were right.\n\nRobin");
await fair(p, "letter"); await press(p, "Keep the letter");
await until("the letter is kept", async () => /You were right/.test(await p.locator(".letter").innerText()));
await p.evaluate(() => { window.print = () => { const see = (q) => !!document.querySelector(q)?.checkVisibility(); window.printed = [document.body.className, see(".p-letter .letter"), see(".p-case dl"), see(".inbox")]; }; });
await p.emulateMedia({ media: "print" });
await p.evaluate(() => document.querySelector('[data-v="p-letter"]').click());
ok(JSON.stringify(await p.evaluate(() => window.printed)) === '["p-letter",true,false,false]', "the letter prints alone");
await p.evaluate(() => document.querySelector('[data-v="p-case"]').click());
ok(JSON.stringify(await p.evaluate(() => window.printed)) === '["p-case",false,true,false]', "and so does the case");
await p.emulateMedia({ media: null });

// ---- steps ----
await mark(p, "Say that the complaint has arrived").click(); await fair(p, "a step"); await press(p, "Keep it");
await until("the step is done", async () => await p.locator(".pane .steps > .done").count() === 1);
await p.getByRole("button", { name: /^Take back: Say that/ }).click();
await until("and taken back", async () => await p.locator(".pane .steps > .done").count() === 0);
await mark(p, "Say that the complaint has arrived").click(); await p.getByLabel("It was not needed", { exact: true }).check(); await press(p, "Keep it");
await until("not needed wants a reason", async () => /Say why/.test(await alert(p)));
await field(p, "Note, or why it was not needed").fill("Told them on the phone"); await press(p, "Keep it");
await until("then it is kept", async () => /Told them on the phone/.test(await main(p)));
for (const x of ["Find out what happened", "Answer whoever complained", "No radio with a patient aboard"]) { await mark(p, x).click(); await press(p, "Keep it"); await until(`${x} is done`, async () => await step(p, x).evaluate((e) => e.classList.contains("done"))); }
ok(/Everything is done/.test(await main(p)), "nothing is left");
await press(p, "Add one");
await p.locator("input[type=file]").setInputFiles({ name: "letter.pdf", mimeType: "application/pdf", buffer: Buffer.from("%PDF-1.4\nmade up\n") });
await press(p, "Keep it");
await until("the paper is there", async () => await p.getByRole("link", { name: "letter.pdf" }).count() === 1);
await p.locator("summary", { hasText: /^Changed/ }).click();
ok(/kind: from vehicle to complaint/i.test(await main(p)), "what it was before");
await fair(p, "case"); await shot(p, "case");

// ---- two people at the same time ----
const q = await page();
await q.goto(p.url()); await until("the same one twice", async () => /loud music/.test(await q.locator(".pane > .noprint > blockquote").innerText()));
for (const x of [p, q]) { await press(x, "Change the facts"); await field(x, "Where").fill(x === p ? "Main Street" : "Side Street"); }
await press(p, "Save"); await until("the first is kept", async () => /Main Street/.test(await main(p)));
await press(q, "Save"); await until("the second is told", async () => /Somebody else changed this/.test(await alert(q)));
ok(await field(q, "Where").inputValue() === "Side Street", "and loses nothing typed");
await q.context().close();
await press(p, "Close");
await until("it is closed", async () => /Closed\./.test(await main(p)) && await p.getByRole("button", { name: "Open it again" }).count() === 1);
ok(await p.locator(".inbox").count() === 0, "and stands alone, with a way back to its year");
await p.getByRole("link", { name: `All of ${today.slice(0, 4)}` }).click();

// ---- a year ----
await until("the year", async () => /reports in/.test(await p.locator("h1").innerText()));
const all = await p.locator(".book > li").count();
await field(p, "Find a word, a name or a number").fill("music harper");
await until("found by a word and a name", async () => await p.locator(".book > li").count() === 1);
await field(p, "Find a word, a name or a number").fill("zebra"); await until("nothing found", async () => /None of them/.test(await main(p)));
await field(p, "Find a word, a name or a number").fill(""); await until("all again", async () => await p.locator(".book > li").count() === all);
await fair(p, "all"); await shot(p, "all");
await p.getByRole("link", { name: String(+today.slice(0, 4) - 1), exact: true }).click();
await until("the year before", async () => (await p.locator("h1").innerText()).endsWith(String(+today.slice(0, 4) - 1)));

// ---- trends ----
await goto(p, "trends"); await until("columns for the months", async () => await p.locator(".months li").count() >= 12);
const sum = (await p.locator(".months .n").allInnerTexts()).reduce((a, x) => a + +x, 0), t = await api(`/trends?from=${await field(p, "From").inputValue()}&to=${await field(p, "To").inputValue()}`);
ok(sum === t.kinds.filter((k) => k.key !== "praise").reduce((a, k) => a + k.count, 0) && (await main(p)).includes(`${sum} incidents`), "the columns add up");
await fair(p, "trends"); await shot(p, "trends");
await field(p, "From").fill("2020-01-01"); await field(p, "To").fill("2020-02-01"); await press(p, "Show");
await until("a quiet time", async () => /Nothing was reported/.test(await main(p)));

// ---- setup and the record ----
await goto(p, "setup"); await fair(p, "setup"); await shot(p, "setup");
await press(p, "Add a person"); await p.locator("input[name=user-1]").fill("QA-7"); await p.locator("input[name=name-1]").fill("Sam Quality");
await field(p, "Days to answer a complaint").fill("21"); await press(p, "Save");
await until("kept", async () => { const s = (await api("/settings")).settings; return s.answer_days === 21 && s.reviewers.length === 2 && s.reviewers[1].user_id === "QA-7"; });
await p.waitForFunction(() => !window.S.busy); await field(p, "Days to answer a complaint").fill("0"); await press(p, "Save"); await until("no days is refused", async () => (await alert(p)).length > 10);
await goto(p, "setup"); await p.locator("section").getByRole("button", { name: "Add a person" }).click(); await field(form(p), "Name").fill("Office Person"); await press(p, "Add"); await until("a new person", async () => /Office Person/.test(await main(p)));
await goto(p, "record"); ok(/Changed the setup/.test(await main(p)) && /Reported an incident/.test(await main(p)), "the record of use"); await fair(p, "record");

// ---- phone, dark, somebody who may only report, somebody who was part of it ----
const f = await page({ width: 390, height: 844 }, true), one = (await api("/today")).open[0].case_id;
for (const x of ["open", "open/" + one, "report", "all", "trends", "setup", "record"]) { await f.goto(`${URL_}/#/${A}/${x}`); await f.locator(x === "open" ? ".inbox" : "main h1").first().waitFor(); await wait(200); await sideways(f, x); await fair(f, `${x} on a dark phone`); await shot(f, `phone-${x.replace(/\/.*/, "-one")}`); }
await f.goto(`${URL_}/#/${A}/open`); await f.locator(".inbox a").first().waitFor(); await wait(200);
ok(!(await f.locator(".pane > .noprint > blockquote").isVisible().catch(() => false)), "a phone shows the list alone");
await f.locator(".inbox a").first().click(); await until("then the one that was picked", async () => await f.locator(".pane > .noprint > blockquote").isVisible() && !(await f.locator(".inbox").isVisible()));
await f.getByRole("link", { name: "All open incidents" }).click(); await until("and back", async () => await f.locator(".inbox").isVisible());
await f.context().close();
const as = async (change, headers, to) => { const c = await b.newContext({ viewport: { width: 1100, height: 800 }, extraHTTPHeaders: headers }), w = await c.newPage(); w.on("pageerror", (e) => errors.push(e.message)); await w.route("**/api/agencies", async (r) => { const j = await (await r.fetch()).json(); for (const x of j.agencies) change(x); await r.fulfill({ json: j }); }); await w.goto(`${URL_}/#/${A}/${to}`); await w.locator("main").waitFor(); return w; };
const w = await as((x) => { x.may_manage = x.may_review = false; }, {}, "all");
await until("others see only the report", async () => /Tell us/.test(await w.locator("h1").innerText()) && await w.locator("nav a").count() === 1);
await w.getByLabel("Somebody said thank you").check(); await area(w, "What did they say?").fill("So kind"); await press(w, "Send the report"); await until("and send one", async () => (await w.locator("h1").innerText()) === "It is in"); ok(await w.getByRole("link", { name: "Open it" }).count() === 0, "but do not open it");
const there = (await api("/today")).open.find((c) => c.facts.kind === "device");
const v = await as(() => {}, { "X-User-Id": there.form.staff_ids[0] }, "open/" + there.case_id);
await until("who was part of it is told so", async () => /You were part of it/.test(await alert(v)));
ok(!/suction/.test(await main(v)), "and reads nothing of it");
await v.goto(`${URL_}/#/${A}/open`); await until("another is shown to them", async () => await v.locator(".pane > .noprint > blockquote").count() === 1 && !/suction|part of it/.test(await v.locator(".pane > .noprint > blockquote").innerText()));

ok(!errors.length, `no errors in the pages: ${errors.slice(0, 5).join(" | ")}`);
await b.close();
console.log(`${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
