// Every screen in a real browser. All data is made up.
//
//   DATABASE_URL=postgres://... node test/e2e.mjs
//   BROWSER=webkit node test/e2e.mjs
//
// Needs Playwright, an empty database, and the program built: HIRING says where.
import { spawn } from "node:child_process";
import { mkdirSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
const pw = createRequire(import.meta.url)(process.env.PLAYWRIGHT || "playwright");
const here = (p) => new URL(p, import.meta.url).pathname;
const kind = process.env.BROWSER || "chromium", OUT = here("./out/");
mkdirSync(OUT, { recursive: true });
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const URL_ = "http://127.0.0.1:8399", A = "AGY-CEDAR";
let kid;
const start = async () => { kid = spawn(process.env.HIRING || here("../hiring"), ["serve", "-sample", "-addr", "127.0.0.1:8399"], { stdio: ["ignore", "ignore", process.env.LOUD ? "inherit" : "ignore"] }); for (let i = 0; i < 900; i++) { try { if ((await fetch(URL_ + "/healthz")).ok) return; } catch { /* not yet */ } await wait(100); } throw new Error("the program did not start"); };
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
const mark = (x, name) => x.getByRole("button", { name: new RegExp(`^Done: ${name}`) }).first();
const step = (x, name) => x.locator(".steps > li", { hasText: name }).first();
const idle = (x) => x.waitForFunction(() => !window.S.busy);

// ---- this week ----
const p = await page();
await until("what is due", async () => /^\d+ things to do this week, \d+ of them late$/.test(await p.locator("h1").innerText()));
ok(/The first day has begun, and this is still open: Test that their mask fits/.test(await p.locator(".one").first().innerText()), "who should not be working yet comes first");
await fair(p, "now"); await shot(p, "now");
await mark(p, "Test that their mask fits").click(); await fair(p, "a step"); await press(p, "Keep it");
await until("then nothing is wrong", async () => !/The first day has begun/.test(await main(p)));

// ---- from an application to the first day ----
await p.getByRole("link", { name: "Somebody new" }).click();
await fair(p, "new"); await shot(p, "new");
await field(p, "Name").fill("Robin <b>New</b>");
await press(p, "Add them"); await until("a job is needed", async () => /Choose the job/.test(await alert(p)));
ok(await field(p, "Name").inputValue() === "Robin <b>New</b>", "nothing typed is lost");
await field(p, "Job").selectOption({ label: "Paramedic" }); await field(p, "Phone").fill("555-0177"); await field(p, "Applied on").fill(D(-6));
await press(p, "Add them");
await until("the page opens", async () => (await p.locator("h1").innerText()) === "Robin <b>New</b>");
ok(await p.locator("main h1 b").count() === 0, "words are only words");
ok(await p.locator(".road li").count() === 4 && await p.locator(".road .past").count() === 1, "the road begins");
await press(p, "We talked"); await field(p, "On").fill(D(-2)); await press(p, "Keep it");
await until("they talked", async () => await p.locator(".road .past").count() === 2 && await step(p, "Tell them yes or no").count() === 1);
await press(p, "We made an offer"); ok(/only come after an offer/.test(await main(p)), "no questions about health before the offer"); await fair(p, "offer");
await field(p, "On").fill(D(-1)); await field(p, "Pay, hours and place").fill("Full time, nights"); await press(p, "Keep it");
await until("an offer shows what has to be looked up", async () => await step(p, "exclusion list").count() === 1 && /When the day is set/.test(await step(p, "exclusion list").innerText()));
await press(p, "They begin"); await field(p, "First day of work for pay").fill(D(0)); await field(p, "Who trains them").fill("Emery Testwood"); await press(p, "Keep it");
await until("they began, and too much is open", async () => /The first day has begun, and this is still open: .*exclusion list/.test(await p.locator(".alert").first().innerText()));
await fair(p, "person"); await shot(p, "person");
await mark(p, "Look them up in the government's exclusion list").click(); await field(p, "Note, or why it was not needed").fill("Nobody of this name"); await press(p, "Keep it");
await until("a step is done", async () => await p.locator(".did").count() === 1);
await p.locator(".did summary").click(); ok(/Nobody of this name/.test(await p.locator(".did").innerText()), "with its note");
await p.getByRole("button", { name: /^Take back: Look them up/ }).click(); await until("and taken back", async () => await p.locator(".did").count() === 0);
await mark(p, "Get their form W-4").click(); await p.getByLabel("It was not needed", { exact: true }).check(); await press(p, "Keep it");
await until("not needed wants a reason", async () => /Say why/.test(await alert(p))); await press(p, "Cancel");
await press(p, "Write a note"); await area(p, "Note").fill("Speaks Spanish with patients"); await press(p, "Keep the note");
await until("the note is there", async () => /Speaks Spanish/.test(await p.locator(".notes").first().innerText()));
await press(p, "Add a scan"); await p.locator("input[type=file]").setInputFiles({ name: "license.pdf", mimeType: "application/pdf", buffer: Buffer.from("%PDF-1.4\nmade up\n") }); await press(p, "Keep it");
await until("the scan is there", async () => await p.getByRole("link", { name: "license.pdf" }).count() === 1);
await press(p, "Change what is known"); await fair(p, "known"); await field(p, "That first notice went out on").fill(D(0)); await field(p, "Staff ID in dispatch").fill("CRW-1"); await press(p, "Save");
await until("a first notice asks for some days", async () => await step(p, "Decide about the background report").count() === 1);
await p.locator("summary", { hasText: /^Changed/ }).click(); ok(/First day: from nothing to/.test(await main(p)), "what it was before");
await p.emulateMedia({ media: "print" }); ok(!(await p.locator("header").isVisible()) && await p.locator(".road").isVisible() && !(await p.locator(".steps button").first().isVisible()), "it prints without buttons"); await p.emulateMedia({ media: null });

// ---- two people at the same time ----
const q = await page();
await q.goto(p.url()); await until("the same page twice", async () => /Robin/.test(await q.locator("h1").innerText()));
for (const x of [p, q]) { await press(x, "Change what is known"); await field(x, "Phone").fill(x === p ? "555-0111" : "555-0122"); }
await press(p, "Save"); await until("the first is kept", async () => /555-0111/.test(await main(p)));
await press(q, "Save"); await until("the second is told", async () => /Somebody else changed this/.test(await alert(q)));
ok(await field(q, "Phone").inputValue() === "555-0122", "and loses nothing typed");
await q.context().close();

// ---- the last day ----
await press(p, "They leave"); await field(p, "Last day of work").fill(D(3)); await press(p, "Keep it");
await until("how they leave decides the pay", async () => /let go/.test(await alert(p)));
await p.getByLabel("They are let go", { exact: true }).check(); await p.getByLabel("Child support is taken from their pay").check(); await fair(p, "leaving"); await press(p, "Keep it");
await until("what the last day asks for", async () => await step(p, "Pay everything they are owed").count() === 1 && await step(p, "child support").count() === 1 && await p.locator(".road li", { hasText: "Last day" }).count() === 1);
ok(/Keep the papers until/.test(await main(p)) && await p.getByRole("button", { name: "Erase this page" }).count() === 0, "the papers are kept for now");

// ---- people, and papers that may go ----
await goto(p, "people"); await until("the board", async () => await p.locator(".board section").count() === 5); await fair(p, "people"); await shot(p, "people");
await field(p, "Find somebody by name, staff ID or phone").fill("robin 0111"); await until("found", async () => await p.locator(".rows li").count() === 1);
await field(p, "Find somebody by name, staff ID or phone").fill(""); await until("all again", async () => await p.locator(".board").count() === 1);
const old = p.locator("section", { has: p.locator("h2", { hasText: "Papers that may go" }) }), n = await old.locator("li").count();
ok(n > 0, "some papers may go");
await old.locator("a").first().click(); await until("somebody who is gone", async () => await p.getByRole("button", { name: "Erase this page" }).count() === 1);
const name = await p.locator("h1").innerText();
await press(p, "Erase this page"); await fair(p, "erase"); await press(p, "Erase it for good"); await until("the page is empty", async () => (await p.locator("h1").innerText()) === "This page was erased");
ok(!(await main(p)).includes(name), "and has no name"); await fair(p, "erased");
await goto(p, "people"); await until("one less", async () => await p.locator("section", { has: p.locator("h2", { hasText: "Papers that may go" }) }).locator("li").count() === n - 1);

await goto(p, "person/new"); await field(p, "Name").fill("Long Here"); await field(p, "Job").selectOption({ label: "EMT" }); await p.locator("summary").click(); await field(p, "First day of work here").fill("2021-03-01"); await press(p, "Add them");
await until("somebody from before the program", async () => (await p.locator("h1").innerText()) === "Long Here" && await p.locator(".steps").count() === 0 && await p.locator(".road li").count() === 1);

// ---- openings, numbers ----
await goto(p, "openings"); await fair(p, "openings"); await shot(p, "openings");
await press(p, "New opening"); await field(p, "Title").fill("Van drivers"); await field(p, "Job").selectOption({ label: "Wheelchair van driver" }); await field(p, "How many people").fill("two"); await press(p, "Save");
await until("a number is a number", async () => /whole number/.test(await alert(p))); await field(p, "How many people").fill("2"); await press(p, "Save");
await until("a new opening", async () => (await p.locator("h1").innerText()) === "4 openings");
await p.getByRole("button", { name: "Change: Van drivers" }).click(); await field(p, "Closed on").fill(today); await press(p, "Save"); await until("closed", async () => (await p.locator("h1").innerText()) === "3 openings");
await goto(p, "numbers"); await until("how long it takes", async () => /It takes \d+ days/.test(await p.locator("h1").innerText())); await fair(p, "numbers"); await shot(p, "numbers");
await field(p, "From").fill("2015-01-01"); await field(p, "To").fill("2015-02-01"); await press(p, "Show"); await until("a quiet time", async () => /Nobody applied/.test(await main(p)));

// ---- setup and the record ----
await goto(p, "setup"); await fair(p, "setup"); await shot(p, "setup");
await press(p, "Add a step"); await p.locator("input[name=title-2]").fill("Lunch with the director"); await field(p, "Days until somebody works alone").fill("45"); await press(p, "Save");
await until("kept", async () => { const s = (await api("/settings")).settings; return s.alone_days === 45 && s.own.length === 3 && s.own[2].title === "Lunch with the director"; });
ok(!(await api("/due")).due.some((x) => /Lunch/.test(x.title) && x.due_on < today), "a new step is not late for those who are here already");
await goto(p, "record"); ok(/Changed the setup/.test(await main(p)) && /Erased a page: Erased/.test(await main(p)) && !(await main(p)).includes(name), "the record of use has no erased name"); await fair(p, "record");

// ---- phone, dark, somebody without the right ----
const f = await page({ width: 390, height: 844 }, true), one = (await api("/due")).due[0].person_id;
for (const x of ["now", "people", "person/" + one, "person/new", "openings", "numbers", "setup", "record"]) { await goto(f, x); await wait(150); await sideways(f, x); await fair(f, `${x} on a dark phone`); await shot(f, `phone-${x.replace(/\/PER.*/, "").replace("/", "-")}`); }
await f.context().close();
const c2 = await b.newContext(), w = await c2.newPage(); w.on("pageerror", (e) => errors.push(e.message));
await w.route("**/api/agencies", (r) => r.fulfill({ json: { agencies: [], gated: true, user_id: "E1" } }));
await w.goto(URL_); await until("others are told whom to ask", async () => /for those who manage people/.test(await w.locator("main").innerText()));

ok(!errors.length, `no errors in the pages: ${errors.slice(0, 5).join(" | ")}`);
await b.close();
console.log(`${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
