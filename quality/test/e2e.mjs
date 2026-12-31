// Every screen in a real browser, against this program and the real charting part. All
// data is made up.
//
//   DATABASE_URL=postgres://... node test/e2e.mjs
//   BROWSER=webkit node test/e2e.mjs
//
// Needs Playwright, an empty database, and both programs built: QUALITY and CHARTING say where.
import { spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
const pw = createRequire(import.meta.url)(process.env.PLAYWRIGHT || "playwright");
const here = (p) => new URL(p, import.meta.url).pathname;
const kind = process.env.BROWSER || "chromium", OUT = here("./out/"), tmp = mkdtempSync(tmpdir() + "/quality-e2e-");
mkdirSync(OUT, { recursive: true });
const kids = [];
process.on("exit", () => kids.forEach((k) => k.kill()));
const run = (cmd, args, env, cwd) => { const k = spawn(cmd, args, { cwd, env: { ...process.env, ...env }, stdio: ["ignore", "ignore", process.env.LOUD ? "inherit" : "ignore"] }); kids.push(k); return k; };
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const up = async (url) => { for (let i = 0; i < 900; i++) { try { if ((await fetch(url)).status < 500) return; } catch { /* not yet */ } await wait(100); } throw new Error(url + " did not start"); };
run(process.env.CHARTING || here("../../charting/charting"), ["-addr", "127.0.0.1:8391", "-data", tmp + "/charting", "-sample-charts"], {}, here("../../charting"));
await up("http://127.0.0.1:8391/");
const start = () => run(process.env.QUALITY || here("../quality"), ["serve", "-sample", "-every", "1s", "-addr", "127.0.0.1:8398", "-charting", "http://127.0.0.1:8391"], { CHARTING_PIN: "135791" }, tmp);
let program = start();
const URL_ = "http://127.0.0.1:8398";
await up(URL_ + "/healthz");

let passed = 0, failed = 0;
const ok = (yes, what) => { if (yes) passed++; else { failed++; console.log(`FAILED: ${what}`); } };
const until = async (what, f, ms = 10000) => { const end = Date.now() + ms; let last; while (Date.now() < end) { try { if (last = await f()) { ok(true, what); return last; } } catch (e) { last = e; } await wait(80); } ok(false, `${what} ${last instanceof Error ? last.message : ""}`); return null; };

const b = await pw[kind].launch({ executablePath: kind === "chromium" ? process.env.CHROME : undefined });
const errors = [];
async function person(user, size = { width: 1360, height: 950 }, dark = false) {
  const c = await b.newContext({ viewport: size, colorScheme: dark ? "dark" : "light", acceptDownloads: true });
  const p = await c.newPage();
  p.setDefaultTimeout(10000);
  p.on("pageerror", (e) => errors.push(`${user}: ${e.message}`));
  p.on("console", (m) => { if (m.type() === "error" && !/Failed to load resource|Refused to apply a stylesheet because its hash/.test(m.text())) errors.push(`${user}: ${m.text()}`); });
  await p.goto(URL_);
  await p.locator("#user").waitFor();
  if (user) await signIn(p, user);
  return p;
}
async function signIn(p, user, pin = "246810") {
  if (await p.locator("#ag").count()) await p.selectOption("#ag", "BAY");
  await p.fill("#user", user); await p.fill("#pin", pin);
  await p.getByRole("button", { name: "Sign in" }).click();
}
const goto = async (p, page) => { await p.goto(`${URL_}/#/BAY/${page}`); await p.locator("main h1").first().waitFor(); };
const shot = async (p, name) => p.screenshot({ path: `${OUT}${name}.png` });
const AXE = process.env.AXE;
async function fair(p, name) { // no accessibility faults that axe can find
  if (!AXE) return;
  await p.evaluate(readFileSync(AXE, "utf8") + ";0");
  const r = await p.evaluate(() => axe.run(document, { runOnly: ["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"] }));
  ok(!r.violations.length, `${name}: ${r.violations.map((v) => `${v.id} ${v.nodes.slice(0, 2).map((n) => n.html.slice(0, 140)).join(" | ")}`).join("; ")}`);
}
const sideways = async (p, name) => ok(await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), `${name}: nothing sticks out sideways`);
const press = (p, name, at = p) => at.getByRole("button", { name, exact: true }).first().click();

// ---- the door ----
const door = await person("");
await fair(door, "the sign-in");
await signIn(door, "md-1", "wrong-pin");
await until("a wrong PIN is refused in words", async () => /do not match/.test(await door.locator("[role=alert]").innerText()));
await shot(door, "door");

// ---- a reviewer does one chart ----
const rev = await person("QA-1");
await until("the queue opens", async () => /\d+ charts? to review/.test(await rev.locator("h1").innerText()));
await fair(rev, "the queue"); await shot(rev, "queue");
await until("charts from charting come in by themselves", async () => { await goto(rev, "charts"); await rev.locator("input[type=search]").fill("SMPL"); await wait(500); return (await rev.locator("tbody tr").count()) >= 1; }, 30000);
await goto(rev, "reviews");
const n0 = parseInt(await rev.locator("h1").innerText(), 10);
await press(rev, "Take the next chart");
await until("a chart opens with its questions", async () => (await rev.locator(".qs fieldset").count()) === 6);
const trip = decodeURIComponent(rev.url().split("/").pop());
ok(await rev.locator(".strip svg").isVisible(), "the strip is drawn");
ok(!/Testwood,|Samplesen|Mockington|Exampler|Placehold,|Demoson|Fakenham|Trialby/.test(await rev.locator("article").innerText()), "the patient's name is not on the screen");
ok(await rev.getByRole("button", { name: "Good care" }).isDisabled(), "it cannot be finished before the questions are answered");
await fair(rev, "a review"); await shot(rev, "review");
for (const f of await rev.locator(".qs fieldset").all()) await f.getByText("Yes", { exact: true }).click();
await until("the answers save by themselves", async () => (await rev.locator("aside [role=status]").innerText()) === "Saved");
await rev.locator(".qs fieldset").nth(1).getByText("No", { exact: true }).click();
ok(await rev.getByRole("button", { name: "Good care" }).isDisabled(), "a No without words keeps it open");
await rev.locator(".qs textarea").fill("The dose was given after 9 minutes");
await until("the words save", async () => (await rev.locator("aside [role=status]").innerText()) === "Saved" && !(await rev.getByRole("button", { name: "Good care" }).isDisabled()));
await rev.reload();
await until("everything is there after a reload", async () => (await rev.locator(".qs textarea").inputValue()) === "The dose was given after 9 minutes" && (await rev.locator('.qs input[value="yes"]:checked').count()) === 5);
ok(await rev.getByRole("button", { name: "Something to learn" }).isDisabled(), "what was learned has to reach somebody first");

// ---- the program stops while somebody types ----
program.kill(); await wait(400);
await rev.locator(".qs textarea").fill("The dose was given after 9 minutes, by the monitor");
await until("the screen says that it is not saved", async () => /Not saved/.test(await rev.locator("aside [role=status]").innerText()));
program = start(); await up(URL_ + "/healthz");
await until("and saves when the program is back", async () => (await rev.locator("aside [role=status]").innerText()) === "Saved", 20000);

await rev.locator("#nb").fill("Please draw up the medication on the way next time.");
await press(rev, "Send to the crew");
await until("the message is kept", async () => (await rev.locator(".notes li.crew").count()) === 1);
ok((await rev.locator('.qs input:checked').count()) === 6, "the answers stay after sending a message");
await rev.getByText("Add a follow-up task").click();
await rev.locator("#tw").fill("Practice the arrest steps");
await press(rev, "Add the task");
await until("the task is there", async () => (await rev.locator("aside .rows li").count()) === 1);
await press(rev, "Something to learn");
await until("the queue is one shorter", async () => parseInt(await rev.locator("h1").innerText(), 10) === n0 - 1);

// ---- send one up ----
await press(rev, "Take the next chart");
await rev.locator(".qs fieldset").first().waitFor();
const up2 = decodeURIComponent(rev.url().split("/").pop());
await rev.locator("#su").fill("Was this the right hospital?");
await press(rev, "Send to the medical director");
await until("it leaves the reviewer", async () => rev.url().endsWith("/reviews"));
await goto(rev, `reviews/${encodeURIComponent(up2)}`);
await until("a reviewer no longer decides about it", async () => /with the medical director/.test(await rev.locator("aside").innerText()));

const doc = await person("MD-1");
await until("the director's queue", async () => /to review/.test(await doc.locator("h1").innerText()));
await press(doc, "Take the next chart");
await until("the director gets it first", async () => decodeURIComponent(doc.url().split("/").pop()) === up2);
await until("with the reviewer's words", async () => /right hospital/.test(await doc.locator("aside").innerText()));
await doc.getByText("No review needed, or not now").click();
await press(doc, "Put it back for somebody else");
await until("put back", async () => doc.url().endsWith("/reviews"));

// ---- a reviewer who was on the call ----
const own = await person("BAY-105");
await until("open", async () => /review/.test(await own.locator("h1").innerText()));
await press(own, "Finished"); await own.locator(".rows li").first().waitFor();
await own.locator('select[data-f="crew"]').selectOption("BAY-105");
await until("the list is only this person's calls", async () => { const l = await own.locator(".rows > li").allInnerTexts(); return l.length > 3 && l.every((t) => /Emery Testwood/.test(t)); });
await own.locator(".rows a").first().click();
await until("they cannot review their own call", async () => /You were on this call/.test(await own.locator("aside").innerText()));

// ---- the crew ----
const crew1 = (await (await rev.request.get(`${URL_}/api/agencies/BAY/reviews/${encodeURIComponent(trip)}`)).json()).crew[0];
await goto(doc, "people");
await fair(doc, "the people"); await shot(doc, "people");
let phone;
if (["BAY-101", "BAY-109"].includes(crew1)) phone = await person(crew1, { width: 390, height: 844 }, true);
else {
  if (crew1 === "BAY-105") { await press(doc, "Change Emery Testwood"); } else { await press(doc, "Add a person"); }
  await doc.locator("#pn").fill("A Crew Member"); await doc.locator("#pu").fill("NEW-1"); await doc.selectOption("#pr", "crew"); await doc.locator("#pc").fill(crew1); await doc.locator("#pp").fill("246810");
  await fair(doc, "adding a person");
  await press(doc, "Save");
  await until("the person is on the list", async () => /NEW-1/.test(await doc.locator("main table").innerText()));
  phone = await person("NEW-1", { width: 390, height: 844 }, true);
}
await until("the crew member sees the message", async () => /draw up the medication/.test(await phone.locator("main").innerText()));
ok(!/Sam Placeholder/.test(await phone.locator("main").innerText()), "without the reviewer's name");
await fair(phone, "my calls on a phone, dark"); await sideways(phone, "my calls"); await shot(phone, "phone-mine");
await phone.locator(".rows a").first().click();
await phone.locator("#rb").waitFor();
await fair(phone, "one call on a phone"); await sideways(phone, "one call"); await shot(phone, "phone-call");
ok(!/9 minutes|Was the treatment/.test(await phone.locator("main").innerText()), "the crew does not see the answers");
await phone.locator("#rb").fill("The line failed twice.");
await press(phone, "Send");
await until("the answer is sent", async () => /line failed/.test(await phone.locator(".notes").innerText()));
await phone.goto(`${URL_}/#/BAY/people`);
await until("a crew member cannot open the people page", async () => /do(es)? not include this/.test(await phone.locator("[role=alert]").innerText()));
await goto(rev, "reviews");
await rev.getByRole("button", { name: /Crew answered/ }).click();
await until("the reviewer sees that the crew answered", async () => (await rev.locator(".rows").innerText()).includes("The crew answered."));

// ---- the report ----
await goto(doc, "report");
await until("the report opens on the newest month", async () => (await doc.locator(".report tbody tr").count()) === 21);
await fair(doc, "the report"); await shot(doc, "report");
const [file] = await Promise.all([doc.waitForEvent("download"), doc.getByRole("link", { name: "Save as a table" }).click()]);
ok(readFileSync(await file.path(), "utf8").split("\n").length === 2 + 21 * 13, "the table has a line for each measure and month");
await doc.locator('select[data-do="month"]').selectOption({ index: 2 });
await until("another month", async () => (await doc.locator(".report tbody tr").count()) === 21 && (await doc.locator("h1").innerText()) !== "");
await doc.getByRole("link", { name: "Children's weight written down before medication" }).click();
await until("one measure, with the crew table for the director", async () => (await doc.locator("main table").last().locator("tbody tr").count()) >= 10);
await fair(doc, "one measure"); await shot(doc, "measure");
await goto(rev, doc.url().split("#/BAY/")[1]);
await until("a reviewer sees no crew table", async () => (await rev.locator("main h2").allInnerTexts()).join() === "Charts that did not meet it");
if (kind === "chromium") { await goto(doc, "report"); await doc.locator(".report").waitFor(); writeFileSync(`${OUT}report.pdf`, await doc.pdf({ format: "Letter" })); }

// ---- follow-up, a chart by hand, a file from other software ----
await goto(doc, "tasks");
await until("the task is in the list", async () => /Practice the arrest steps/.test(await doc.locator("main").innerText()));
await fair(doc, "follow-up");
const task = doc.locator(".rows li", { hasText: "Practice the arrest steps" });
await task.locator("input").fill("Done together"); await press(doc, "Mark as done", task);
await until("it is done", async () => /Done together/.test(await doc.locator("main").innerText()));
await goto(doc, "charts");
await doc.locator("main tbody tr").first().waitFor();
await doc.getByRole("button", { name: "Review it" }).first().click();
await doc.locator('input[name="why"]').fill("A hospital called about it");
await press(doc, "Add to reviews");
await until("it is a review now", async () => /Picked by a person/.test(await doc.locator("aside").innerText()));
await goto(doc, "charts");
const theirs = here("../../state/tools/nemsis-files/Compliance/Pre-Testing/xml/full/2026-EMS-1-RespiratoryTransfer_v351.xml");
try { readFileSync(theirs); await doc.locator('input[type="file"]').setInputFiles(theirs); await until("a file from other software is read", async () => /1 new chart/.test(await doc.locator("#toasts").innerText())); } catch (e) { if (e.code !== "ENOENT") throw e; }
writeFileSync(tmp + "/bad.xml", "<not a chart");
await doc.locator('input[type="file"]').setInputFiles(tmp + "/bad.xml");
await until("a bad file is refused in words", async () => /not a NEMSIS file/.test(await doc.locator("[role=alert]").innerText()));
await fair(doc, "finding a chart"); await shot(doc, "charts");

// ---- the setup ----
await goto(doc, "setup");
await doc.locator('[name="goal-Trauma-03"]').fill("60"); await doc.locator('[name="on-opioid"]').uncheck();
await press(doc, "Add a question"); await doc.locator(".edit li input").last().fill("Was the family kept informed?");
await fair(doc, "the setup"); await shot(doc, "setup");
await press(doc, "Save the setup");
await until("the setup is kept", async () => /Saved/.test(await doc.locator("#toasts").innerText()));
await doc.reload(); await doc.locator(".edit li").first().waitFor();
ok(await doc.locator('[name="goal-Trauma-03"]').inputValue() === "60" && !(await doc.locator('[name="on-opioid"]').isChecked()) && (await doc.locator(".edit li").count()) === 7, "and there after a reload");
await doc.locator('[name="random"]').evaluate((e) => { e.removeAttribute("max"); e.value = "300"; });
await press(doc, "Save the setup");
await until("a wrong number is refused in words", async () => /0 to 100 percent/.test(await doc.locator("[role=alert]").innerText()));
await goto(doc, "log");
await until("every look is written down", async () => /Looked at the chart/.test(await doc.locator("main").innerText()));
await fair(doc, "the record of use"); await shot(doc, "log");

// ---- small and large, light and dark ----
const small = await person("MD-1", { width: 390, height: 844 }, false);
for (const page of ["reviews", "report", "tasks", "charts", "setup", "people", "log", `reviews/${encodeURIComponent(trip)}`]) {
  await goto(small, page); await wait(400);
  await sideways(small, `${page} on a phone`); await fair(small, `${page} on a phone`); await shot(small, "phone-" + page.replace(/\W+/g, "-"));
}
const dark = await person("MD-1", { width: 1360, height: 950 }, true);
for (const page of ["reviews", "report", `reviews/${encodeURIComponent(trip)}`, "setup"]) { await goto(dark, page); await wait(500); await fair(dark, `${page} in the dark`); await shot(dark, "dark-" + page.replace(/\W+/g, "-")); }

// ---- by keyboard ----
await goto(rev, "reviews"); await rev.reload(); await rev.locator("nav").waitFor(); await wait(300); await rev.keyboard.press("Tab");
ok(/Skip to the page/.test(await rev.evaluate(() => document.activeElement.textContent)), "the first Tab offers to skip to the page");

// ---- out ----
await press(rev, "Sign out");
await until("signed out", async () => rev.locator("#user").isVisible());
await rev.goto(`${URL_}/#/BAY/reviews`); await wait(400);
ok(await rev.locator("#user").isVisible(), "nothing opens after signing out");

ok(!errors.length, `the pages report no errors: ${[...new Set(errors)].slice(0, 5).join(" | ")}`);
console.log(`${passed} passed, ${failed} failed (${kind})`);
await b.close();
process.exit(failed ? 1 : 0);
