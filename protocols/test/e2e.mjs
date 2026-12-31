// Every screen in a real browser. All data is made up.
//
//   DATABASE_URL=postgres://... node test/e2e.mjs
//   BROWSER=webkit node test/e2e.mjs
//
// Needs Playwright, an empty database, and the program built: PROTOCOLS says where.
import { spawn } from "node:child_process";
import { mkdirSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
const pw = createRequire(import.meta.url)(process.env.PLAYWRIGHT || "playwright");
const here = (p) => new URL(p, import.meta.url).pathname;
const kind = process.env.BROWSER || "chromium", OUT = here("./out/");
mkdirSync(OUT, { recursive: true });
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const URL_ = "http://127.0.0.1:8397", A = "AGY-CEDAR";
let kid;
const start = async () => { kid = spawn(process.env.PROTOCOLS || here("../protocols"), ["serve", "-sample", "-addr", "127.0.0.1:8397"], { stdio: ["ignore", "ignore", process.env.LOUD ? "inherit" : "ignore"] }); for (let i = 0; i < 900; i++) { try { if ((await fetch(URL_ + "/healthz")).ok) return; } catch { /* not yet */ } await wait(100); } throw new Error("the program did not start"); };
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

const docs = async () => Object.fromEntries((await api("/book")).documents.map((x) => [x.title, x]));
const as = async (p, name) => { await p.getByLabel("Try it as").selectOption({ label: name }); await wait(400); };

// ---- the book ----
const p = await page();
await until("the book says how many pages count", async () => (await p.locator("h1").innerText()) === "25 pages that count today");
await fair(p, "book"); await shot(p, "book");
await p.getByLabel("Find").fill("hospital ECG");
await until("a page is found by any word in it", async () => (await p.locator(".index li").count()) <= 3 && (await p.locator(".index li").first().innerText()).includes("Chest pain"));
await p.locator(".index a", { hasText: "Chest pain" }).click();
await until("it opens beside the index", async () => (await p.locator("h1").innerText()) === "Chest pain");
ok(/Signed by Dr\. Robin Fakewell/.test(await main(p)) && await p.locator(".text .lv").count() === 4, "who signed it, and from which level on a step holds");
await fair(p, "a page"); await shot(p, "page");
await p.getByLabel("Find").fill("");
await field(p, "The book as it was on").fill(D(-200)); await press(p, "Show");
await until("the page as it was then", async () => /Version 1, counts from/.test(await main(p)) && /before you leave the scene/.test(await main(p)));
await press(p, "Back to today"); await until("and as it is", async () => /Version 2, counts from/.test(await main(p)));
await p.locator(".index a", { hasText: "Stroke" }).click();
await press(p, "See what will be different");
await until("what changes next week", async () => (await p.locator(".diff .new").count()) === 1 && (await p.locator(".diff .gone").count()) === 1);
await p.getByRole("link", { name: "Every version" }).click();
await until("every version", async () => /Stroke: every version/.test(await p.locator("h1").innerText()));
await fair(p, "history"); await shot(p, "history");

// ---- somebody of the crew reads ----
const late = await api("/readers"), chest = late.documents.find((x) => x.title === "Chest pain"), who = late.people.find((x) => x.staff_id === late.cells.find((c) => c.version_id === chest.version_id && c.late).staff_id);
await goto(p, "book"); await as(p, `As ${who.name}`);
await until("a person sees what they still have to read", async () => /pages? for you to read/.test(await p.locator("h1").innerText()));
await fair(p, "to read"); await shot(p, "to-read");
await p.locator("main .page a", { hasText: "Chest pain" }).first().click();
await until("what is new stands on top", async () => /New since version 1/.test(await main(p)));
if (who.level === "emt") ok(await p.locator(".text .up").count() === 2, "steps for paramedics are paler for an EMT");
await p.getByLabel("After the second ECG").check(); await press(p, "I have read and understood it");
await until("a wrong answer is not enough", async () => /One answer is not right/.test(await alert(p)));
await p.getByLabel("From the scene, as soon as the first ECG shows it").check(); await press(p, "I have read and understood it");
await until("then it is kept", async () => /You read this on/.test(await main(p)));
await as(p, "This computer");

// ---- writing and signing ----
await goto(p, "edit/" + (await docs()).Driving.doc_id);
await fair(p, "edit"); await shot(p, "edit");
await p.locator("textarea[name=text]").fill("## On the road\n- <b>Belts</b> for everybody.\n> Never drive tired.");
await until("the page draws itself while somebody writes", async () => /Never drive tired/.test(await p.locator(".writer .warn").innerText()) && await p.locator(".writer .text b").count() === 0);
await p.getByLabel("I have read it as it stands above, and approve it").check(); await press(p, "Sign it");
await until("what is not saved cannot be signed", async () => /Save the draft first/.test(await alert(p)));
await press(p, "Add a question");
await p.locator("input[name=ask-0]").fill("Tired?"); await p.locator("textarea[name=opts-0]").fill("Drive\nStop"); await press(p, "Save the draft");
await until("a question needs a right answer", async () => /Put a \*/.test(await alert(p)));
await p.locator("textarea[name=opts-0]").fill("Drive\n* Stop"); await press(p, "Save the draft");
await until("saved", async () => /Draft of version 2, last saved by this computer/.test(await main(p)) && !(await p.locator("[role=alert]").count()));
ok(await p.locator("textarea[name=text]").inputValue() === "## On the road\n- <b>Belts</b> for everybody.\n> Never drive tired.", "the words are as typed");
await p.locator("input[type=file]").setInputFiles({ name: "map.pdf", mimeType: "application/pdf", buffer: Buffer.from("%PDF-1.4\nmade up\n") }); await press(p, "Add it");
await until("a PDF goes with it", async () => await p.getByRole("link", { name: "map.pdf" }).count() === 1);
// Somebody else saves in between.
await api(`/documents/${(await docs()).Driving.doc_id}/draft`, { saves: 3, text: "Other words", from_date: today, change: "Other", must_read: true, questions: [] });
await p.getByLabel("I have read it as it stands above, and approve it").check(); await press(p, "Sign it");
await until("nobody signs what they did not read", async () => /changed since you read it/.test(await alert(p)));
await p.reload(); await until("the other words", async () => (await p.locator("textarea[name=text]").inputValue()) === "Other words");
await p.getByLabel("I have read it as it stands above, and approve it").check(); await press(p, "Sign it");
await until("signed, and in the book", async () => (await p.locator("h1").innerText()) === "Driving" && /Version 2, counts from/.test(await main(p)) && /Other words/.test(await main(p)));

// ---- a new page, and a pasted book ----
await goto(p, "desk"); ok((await p.locator("h1").innerText()) === "Nothing waits for a signature", "nothing waits"); await fair(p, "desk"); await shot(p, "desk");
await p.getByRole("link", { name: "Write a page" }).click(); await until("a cover first", async () => (await p.locator("h1").innerText()) === "A new page");
await field(p, "Title").fill("Upkeep"); await field(p, "Kind").selectOption("policy"); await field(p, "What the state wants written down").selectOption("repair"); await fair(p, "cover"); await press(p, "Go on to the text");
await until("then the text", async () => /Nothing is written yet/.test(await main(p)));
await p.locator("textarea[name=text]").fill("Once a month."); await press(p, "Save the draft"); await until("a draft", async () => /Draft of version 1/.test(await main(p)));
await goto(p, "desk"); await press(p, "Paste a whole book");
await p.locator("textarea[name=text]").fill("# 7.1 Burns\nCool it.\n# 3.1 Chest pain\nx\n# 7.2 Cold\nWarm slowly."); await press(p, "Look at it");
await until("it says what would happen", async () => /2 new pages/.test(await main(p)) && /is here already, and stays/.test(await main(p)));
await fair(p, "paste"); await press(p, "Make 2 drafts");
await until("three drafts", async () => (await p.locator("h1").innerText()) === "3 drafts wait for a signature");
await p.getByRole("button", { name: /^Still right: 5?\.?1? ?/ }).first().click(); await until("a page was looked at again", async () => (await api("/work")).reviews.length === 2);
p.on("dialog", (d) => d.accept());
await p.getByRole("link", { name: "7.2 Cold" }).click(); await press(p, "Throw the draft away"); await until("a draft is gone", async () => /Nothing is written yet/.test(await main(p)));

// ---- who has read it, the state's list, setup, the record, paper ----
await goto(p, "readers"); await fair(p, "readers"); await shot(p, "readers");
const before = (await api("/readers")).cells.filter((c) => c.read_at).length;
await p.getByRole("button", { name: /signed .* on paper$/ }).first().click(); await until("a signature on paper", async () => (await api("/readers")).cells.filter((c) => c.read_at).length === before + 1);
await goto(p, "subjects"); ok(/6 of 23 subjects are missing/.test(await p.locator("h1").innerText()), "what the state wants: " + await p.locator("h1").innerText()); await fair(p, "subjects"); await shot(p, "subjects");
await goto(p, "setup"); await fair(p, "setup"); await shot(p, "setup");
await field(p, "Days to read something new").fill("21"); await press(p, "Save"); await until("the setup is kept", async () => (await api("/settings")).settings.sign_days === 21);
await p.getByRole("button", { name: "Change Gray Demo" }).click(); await p.locator("form[data-do=person] select").selectOption("paramedic"); await fair(p, "a person"); await p.locator("form[data-do=person] .main").click();
await until("a new level", async () => (await api("/people")).people.find((x) => x.name === "Gray Demo").level === "paramedic");
await goto(p, "record"); ok(/Signed a version/.test(await main(p)), "the record of use"); await fair(p, "record");
await goto(p, "print"); await p.emulateMedia({ media: "print" }); ok(await p.locator("article").count() === 25 && !(await p.locator("header").isVisible()), "the whole book on paper"); await p.emulateMedia({ media: null }); await fair(p, "print");

// ---- phone, dark, and a member of the crew behind the sign-in ----
const f = await page({ width: 390, height: 844 }, true), id = (await docs())["Chest pain"].doc_id;
for (const x of ["book", "book/" + id, "history/" + id, "desk", "edit/" + id, "readers", "subjects", "setup", "record", "print"]) { await goto(f, x); await sideways(f, x); await fair(f, `${x.split("/")[0]} on a dark phone`); await shot(f, `phone-${x.includes(id) && x.startsWith("book") ? "page" : x.split("/")[0]}`); }
await goto(f, "book/" + id); ok(!(await f.locator(".index").isVisible()), "on a phone one page fills the screen"); await f.getByRole("link", { name: "All pages" }).click(); await until("and the index is one step back", async () => await f.locator(".index").isVisible());
await f.context().close();
const c2 = await b.newContext({ viewport: { width: 1000, height: 800 } }), w = await c2.newPage(); w.on("pageerror", (e) => errors.push(e.message));
await w.route("**/api/agencies", async (r) => { const a = await r.fetch(), j = await a.json(); for (const x of j.agencies) x.may_manage = x.may_write = x.director = false; j.gated = true; await r.fulfill({ json: j }); });
await w.goto(`${URL_}/#/${A}/desk`); await w.locator("main h1").first().waitFor();
ok(await w.locator("header nav a").count() === 1 && await w.locator("header select").count() === 0, "others see only the book");

ok(!errors.length, `no errors in the pages: ${errors.slice(0, 5).join(" | ")}`);
await b.close();
console.log(`${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
