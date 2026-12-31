// Every screen in a real browser. All data is made up.
//
//   DATABASE_URL=postgres://... node test/e2e.mjs
//   BROWSER=webkit node test/e2e.mjs
//
// Needs Playwright, an empty database, and the program built: TRAINING says where.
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
const start = async () => { kid = spawn(process.env.TRAINING || here("../training"), ["serve", "-sample", "-addr", "127.0.0.1:8395"], { stdio: ["ignore", "ignore", process.env.LOUD ? "inherit" : "ignore"] }); for (let i = 0; i < 900; i++) { try { if ((await fetch(URL_ + "/healthz")).ok) return; } catch { /* not yet */ } await wait(100); } throw new Error("the program did not start"); };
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
const today = (await (await fetch(URL_ + "/api/agencies")).json()).agencies[0].today;

const D = (n) => new Date(Date.parse(today + "T12:00:00Z") + n * 864e5).toISOString().slice(0, 10);
const person = async (id) => (await api(`/people/${id}`));

// ---- today ----
const p = await page();
await until("the page says who may not work", async () => (await p.locator("h1").innerText()) === "Finley Draft may not work");
ok(/State EMS certificate ended/.test(await main(p)) && /shifts? to give to somebody else/.test(await main(p)), "why, and which shifts that touches");
ok(/Time to renew with the state/.test(await main(p)) && /CPR for health care ends in 11 days/.test(await main(p)), "what ends soon");
await fair(p, "today"); await shot(p, "today");

// ---- everyone ----
await goto(p, "everyone"); await p.locator(".chart tbody tr").first().waitFor();
ok((await p.locator(".chart tbody tr").count()) === 14 && (await p.locator(".chart .s-ended").count()) >= 1, "the wall chart"); await fair(p, "everyone"); await shot(p, "everyone");
await press(p, "Add a person"); await field(form(p), "Name").fill("Sasha <Newcomer>"); await fair(p, "adding a person"); await press(p, "Add");
await until("the new person has a page", async () => (await p.locator("h1").innerText()) === "Sasha <Newcomer>");
ok(/May not work today/.test(await main(p)), "and may not work yet");
for (const [k, d] of [["Cleared by the medical director", 100], ["Driver's license", 400], ["CPR for health care", 300], ["State EMS certificate", 900]]) {
  await press(p, "Add a paper"); await field(form(p), "Paper").selectOption({ label: k }); await field(form(p), "Last day on it").fill(D(d));
  if (k.startsWith("State")) { ok((await field(form(p), "For the level").inputValue()) === "emt", "the certificate is for their level"); await fair(p, "adding the state's certificate"); await shot(p, "paper"); }
  await press(p, "Put it on file"); await until(`${k} is on file`, async () => (await p.locator("form.sheet").count()) === 0 && !(await p.locator("[role=alert]").count()));
}
await until("now they may work", async () => /May work today/.test(await main(p)));
await press(p, "I looked it up"); await until("the certificate was looked up", async () => (await p.getByRole("button", { name: "I looked it up" }).count()) === 1);
await press(p, "I looked it up"); await until("and the license", async () => (await p.getByRole("button", { name: "I looked it up" }).count()) === 0);
await press(p, "Add a paper"); await field(form(p), "Paper").selectOption({ label: "Hepatitis B vaccine offered" }); await field(form(p), "Day").fill(today); await field(form(p), "They said no, and signed that").check(); await press(p, "Put it on file");
await until("a no to the vaccine", async () => /Hepatitis B vaccine offered, declined/.test(await main(p)));
await press(p, "Add a paper"); await field(form(p), "Paper").selectOption({ label: "CPR for health care" }); await field(form(p), "Issued on").fill(D(-10)); await field(form(p), "Last day on it").fill(D(-20)); await press(p, "Put it on file");
await until("a last day before the first is refused", async () => /last day is before the first/.test(await alert(p))); ok((await field(form(p), "Issued on").inputValue()) === D(-10), "and what was typed stays"); await press(p, "Cancel");

// ---- class hours, a scan, and a mistake ----
await press(p, "Add class hours"); await field(form(p), "What it was about").fill("Stroke <scale>"); await field(form(p), "How long").fill("abc"); await field(form(p), "Counts for").selectOption({ label: "Medical" }); await press(p, "Add the hours");
await until("a length has to be a length", async () => /2 or 1:30/.test(await alert(p))); ok((await field(form(p), "Counts for").inputValue()) === "medical", "the choice stays");
await field(form(p), "How long").fill("1:40"); await press(p, "Add the hours");
await until("100 minutes are 2 contact hours", async () => /2 of 72 hours of continuing education/.test(await main(p)) && /2 of 18/.test(await main(p)));
await p.locator("summary").click(); await p.getByRole("button", { name: "Add a scan to Stroke <scale>" }).click();
await p.locator('input[type="file"]').setInputFiles({ name: "card.html", mimeType: "text/html", buffer: Buffer.from("<html>") }); await press(p, "Keep it"); await until("only a picture or a PDF", async () => /Only a PDF or a picture/.test(await alert(p)));
await p.locator('input[type="file"]').setInputFiles({ name: "card.pdf", mimeType: "application/pdf", buffer: Buffer.from("%PDF-1.4 made up") }); await press(p, "Keep it");
await until("the scan is there", async () => (await p.getByRole("link", { name: "card.pdf" }).count()) === 1);
await p.getByRole("button", { name: "Typed wrong: Stroke <scale>" }).click(); await field(form(p), "What was wrong with it?").fill("Not theirs"); await press(p, "Take it back");
await until("it does not count any more", async () => /0 of 72 hours/.test(await main(p))); await fair(p, "a person"); await shot(p, "person-new");
await goto(p, "person/CRW-CEDAR-05"); await p.locator(".areas li").first().waitFor(); ok((await p.locator(".areas i").evaluateAll((l) => l.filter((e) => !e.style.width).length)) === 0, "every bar has its length"); await fair(p, "a person who has to renew"); await shot(p, "person");
await press(p, "Change the person"); await field(form(p), "Renews with the state by").selectOption({ label: "National Registry exam" }); await field(form(p), "Course or exam passed on").fill(D(-5)); await press(p, "Save");
await until("another way to renew", async () => /Ready to send in/.test(await main(p)));

// ---- a class ----
await goto(p, "classes"); await p.locator(".rows li").first().waitFor(); await fair(p, "classes"); await shot(p, "classes");
await p.getByRole("link", { name: "Plan a class" }).click(); await field(p, "Title").fill("Yearly class"); await field(p, "Day").fill(today); await field(p, "Begins at").fill("18:30"); await field(p, "Bloodborne pathogens class").check(); await field(p, "Hazardous materials awareness").check(); await field(p, "Preparatory").fill("1:40");
await press(p, "Those who need what it gives"); const invited = await p.locator('input[name="invited"]:checked').count(); ok(invited >= 3 && invited < 14, `those who need it are ticked (${invited})`);
await fair(p, "planning a class"); await shot(p, "class-plan"); await press(p, "Plan it");
await until("today's class asks who came", async () => /Who came\?/.test(await main(p)) && /6:30/.test(await main(p)));
await field(p, "Casey Placeholder").check(); await field(p, "Finley Draft").check(); await fair(p, "who came"); await shot(p, "class-came"); await press(p, "Keep it");
await until("two came", async () => /2 people came/.test(await main(p)));
ok((await person("CRW-CEDAR-02")).row.states.find((s) => s.kind_id === "hazmat").state === "ok", "their cards are new");
await press(p, "Somebody was forgotten"); await field(p, "Finley Draft").uncheck(); await field(p, "Rowan Standby").check(); await press(p, "Keep it");
await until("put right", async () => (await person("CRW-CEDAR-14")).row.states.find((s) => s.kind_id === "bloodborne").state === "ok" && (await person("CRW-CEDAR-04")).row.states.find((s) => s.kind_id === "bloodborne").state === "ended");
if (kind === "chromium") await p.pdf({ path: `${OUT}sign-in.pdf` });

// ---- shifts to look at ----
await goto(p, "gaps"); await until("shifts that somebody should not have worked", async () => /\d+ shifts? with somebody who should not have worked/.test(await p.locator("h1").innerText())); await fair(p, "shifts to look at"); await shot(p, "gaps");
await p.locator('input[name="to"]').fill(D(-5)); await press(p, "Show"); await until("none before that", async () => /Nobody worked who should not have/.test(await p.locator("h1").innerText()));

// ---- what is needed ----
await goto(p, "needs"); await p.locator(".rows li").first().waitFor(); await fair(p, "what is needed"); await shot(p, "needs");
await p.getByRole("button", { name: "Change CPR for health care" }).click(); await field(form(p), "Without it they may not work").uncheck(); await fair(p, "changing a kind"); await form(p).getByRole("button", { name: "Save" }).click();
await until("CPR stops nobody any more", async () => (await api("/today")).kinds.find((k) => k.kind_id === "cpr").stops === false);
await press(p, "Add a kind"); await field(form(p), "Name").fill("Water rescue"); await field(form(p), "Counts for, in months").fill("36"); await form(p).getByRole("button", { name: "Save" }).click(); await until("a kind of our own", async () => /Water rescue/.test(await main(p)) && /36 months/.test(await main(p)));

// ---- a pasted list ----
await goto(p, "list"); await p.locator("textarea").waitFor(); await p.locator("textarea").fill(`Blair Example\tWater rescue\tW1\t${D(-30)}\t\nNobody Here\tCPR for health care\t\t1/1/2026\t\nCRW-CEDAR-12\tWater rescue\t\t\t${D(300)}`); await press(p, "See what would happen");
await until("two are good and one is left out", async () => /2 papers are good, 1 left out/.test(await main(p)) && /Nobody here has this name/.test(await main(p))); await fair(p, "a pasted list"); await shot(p, "list");
ok(!(await person("CRW-CEDAR-11")).papers.some((x) => x.number === "W1"), "looking keeps nothing");
await press(p, "Put 2 papers on file"); await until("then they are on file", async () => (await person("CRW-CEDAR-11")).papers.some((x) => x.number === "W1"));

// ---- the program goes away and comes back ----
await goto(p, "person/CRW-CEDAR-08"); await p.locator("h2").first().waitFor(); await press(p, "Add a paper"); await field(form(p), "Paper").selectOption({ label: "CPR for health care" }); await field(form(p), "Issued on").fill(today); kid.kill(); await wait(400); await press(p, "Put it on file");
await until("no answer is said plainly", async () => /Nothing was saved/.test(await alert(p))); ok((await field(form(p), "Issued on").inputValue()) === today, "and what was typed is still there");
await start(); await press(p, "Put it on file"); await until("the second try is kept", async () => (await person("CRW-CEDAR-08")).papers.filter((x) => x.kind_id === "cpr").length === 2);
await goto(p, "log"); await until("the record of use", async () => /Said who came to a class/.test(await main(p)) && /Not theirs/.test(await main(p))); await fair(p, "the record of use"); await shot(p, "log");

// ---- small and large, light and dark, and the keyboard ----
const small = await page({ width: 390, height: 844 });
const some = (await api("/classes")).classes[3].class_id;
for (const t of ["today", "everyone", "person/CRW-CEDAR-05", "classes", "classes/new", `classes/${some}`, "gaps", "needs", "list", "log"]) { await goto(small, t); await wait(300); await sideways(small, `${t} on a phone`); await fair(small, `${t} on a phone`); await shot(small, "phone-" + t.replace(some, "one").replace(/\W+/g, "-")); }
await goto(small, "person/CRW-CEDAR-05"); await wait(300); await press(small, "Add a paper"); await sideways(small, "a paper on a phone"); await shot(small, "phone-paper");
const dark = await page({ width: 1360, height: 950 }, true);
for (const t of ["today", "everyone", "person/CRW-CEDAR-05", "classes/new", "needs"]) { await goto(dark, t); await wait(300); await fair(dark, `${t} in the dark`); await shot(dark, "dark-" + t.replace(/\W+/g, "-")); }
await goto(p, "today"); await p.reload(); await p.locator("nav").waitFor(); await wait(200); await p.keyboard.press("Tab"); ok(/Skip to the page/.test(await p.evaluate(() => document.activeElement.textContent)), "the first Tab offers to skip to the page");

ok(!errors.length, `the pages report no errors: ${[...new Set(errors)].slice(0, 5).join(" | ")}`);
console.log(`${passed} passed, ${failed} failed (${kind})`);
await b.close();
process.exit(failed ? 1 : 0);
