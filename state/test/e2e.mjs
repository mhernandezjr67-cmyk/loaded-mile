// Every screen in a real browser, against this program, the real charting part and the
// made-up state. All data is made up.
//
//   DATABASE_URL=postgres://... node test/e2e.mjs
//   BROWSER=webkit node test/e2e.mjs
//
// Needs Playwright, an empty database, and both programs built: STATE and CHARTING say where.
import { spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync, existsSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
const pw = createRequire(import.meta.url)(process.env.PLAYWRIGHT || "playwright");
const here = (p) => new URL(p, import.meta.url).pathname;
const kind = process.env.BROWSER || "chromium", OUT = here("./out/"), tmp = mkdtempSync(tmpdir() + "/state-e2e-");
mkdirSync(OUT, { recursive: true });

const kids = [];
process.on("exit", () => kids.forEach((k) => k.kill()));
const run = (cmd, args, env, cwd) => { const k = spawn(cmd, args, { cwd, env: { ...process.env, ...env }, stdio: ["ignore", "ignore", process.env.LOUD ? "inherit" : "ignore"] }); kids.push(k); return k; };
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const up = async (url) => { for (let i = 0; i < 100; i++) { try { if ((await fetch(url)).status < 500) return; } catch { /* not yet */ } await wait(100); } throw new Error(url + " did not start"); };
run(process.env.CHARTING || here("../../charting/charting"), ["-addr", "127.0.0.1:8291", "-data", tmp + "/charting", "-sample-charts"], {}, here("../../charting"));
await up("http://127.0.0.1:8291/");
const start = () => run(process.env.STATE || here("../state"), ["serve", "-sample", "-settle", "0s", "-every", "1s", "-addr", "127.0.0.1:8298", "-charting", "http://127.0.0.1:8291", "-data", tmp + "/state"], { CHARTING_PIN: "135791", LM_PRETEND_ADDR: "127.0.0.1:8299", LM_NEMSIS_TOOLS: here("../tools") }, tmp);
start();
const URL_ = "http://127.0.0.1:8298";
await up(URL_ + "/healthz");
const api = async (path, method = "GET", body) => { const r = await fetch(URL_ + "/api" + path, { method, body: body && JSON.stringify(body) }); return { status: r.status, ...(await r.json()) }; };

let passed = 0, failed = 0;
const ok = (yes, what) => { if (yes) passed++; else { failed++; console.log(`FAILED: ${what}`); } };
const until = async (what, f, ms = 15000) => { const end = Date.now() + ms; let last; while (Date.now() < end) { try { if (last = await f()) { ok(true, what); return last; } } catch (e) { last = e; } await wait(100); } ok(false, `${what} ${last instanceof Error ? last.message : ""}`); return null; };

const b = await pw[kind].launch({ executablePath: kind === "chromium" ? process.env.CHROME : undefined });
const errors = [];
async function open(size = { width: 1360, height: 950 }, dark = false) {
  const c = await b.newContext({ viewport: size, colorScheme: dark ? "dark" : "light" });
  const p = await c.newPage();
  p.answer = true; // to a question whether to leave
  p.on("dialog", (d) => { p.asked = (p.asked || 0) + 1; (p.answer ? d.accept() : d.dismiss()).catch(() => {}); });
  p.on("pageerror", (e) => errors.push(e.message));
  p.on("console", (m) => { if (m.type() === "error" && !/Failed to load resource|Refused to apply a stylesheet because its hash/.test(m.text())) errors.push(m.text()); });
  return p;
}
const p = await open();
const goto = async (page, q = p) => { await q.goto(`${URL_}/#/BAY/${page}`); await q.locator("main h1").first().waitFor(); };
const shot = async (name, q = p) => q.screenshot({ path: `${OUT}${name}.png` });
const AXE = process.env.AXE;
async function fair(name, q = p) { // no accessibility faults that axe can find
  if (!AXE) return;
  await q.evaluate(readFileSync(AXE, "utf8") + ";0");
  const r = await q.evaluate(() => axe.run(document, { runOnly: ["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"] }));
  ok(!r.violations.length, `${name}: ${r.violations.map((v) => `${v.id} ${v.nodes.slice(0, 2).map((n) => n.html.slice(0, 120)).join(" | ")}`).join("; ")}`);
}
const field = (name, q = p) => q.locator(`.field[id$="${name.replace(".", "-")}"]`).first();
const save = async (q = p) => { await q.getByRole("button", { name: "Save", exact: true }).click(); await q.locator(".save").waitFor({ state: "detached" }); };

// ---- it sends by itself ----
await goto("sending");
await until("the charts and the agency's data reach the state by themselves", async () => (await api("/agencies/BAY/overview")).places[0].counts.accepted >= 2, 240000);
await p.reload();
await until("the first page says all is well", async () => /The state has everything|on the way/.test(await p.locator("h1").innerText()));
ok(await p.locator(".strip .cols i").count() === 91, "the strip has a column for each day");
ok(/with the state/.test(await p.locator(".strip").getAttribute("aria-label")), "the strip is told in words");
await shot("sending"); await fair("sending");

// ---- everything sent ----
await goto("files");
await until("sent files are listed", async () => (await p.locator("tbody tr").count()) >= 3);
await p.getByRole("button", { name: "Need a person" }).click();
await until("the filter works", async () => /Nothing here/.test(await p.locator("main").innerText()));
await p.getByRole("button", { name: "All", exact: true }).click();
await p.locator("tbody a").first().click();
await until("one file shows its requests", async () => (await p.locator("table tbody tr").count()) >= 1 && /Checked before sending/.test(await p.locator("main").innerText()));
await shot("file"); await fair("file");

// ---- every field is on a page ----
await goto("data");
await shot("data"); await fair("data");
const dict = await api("/dictionary"), names = [];
const walk = (d) => (d.kids ? d.kids.forEach(walk) : names.push(d.name));
dict.sections.filter((s) => !["dRecord", "dCustomConfiguration", "dCustomResults"].includes(s.name)).forEach(walk);
const seen = new Set();
for (const s of ["dAgency", "dContact", "dConfiguration", "dLocation", "dVehicle", "dPersonnel", "dDevice", "dFacility"]) {
  await goto("data/" + s);
  if (!(await p.locator('[data-do="all"]').isChecked())) await p.locator('[data-do="all"]').check();
  // Add one of everything that repeats, so its fields show.
  for (let i = 0; i < 12; i++) {
    const closed = p.locator(".entry:not([open]) > summary");
    if (!(await closed.count())) break;
    await closed.last().click(); await wait(60);
  }
  for (const add of ["Add a usual crew", "Add yearly use", "Add an immunization", "Add a practice level", "Add a state license", "Add yearly numbers"]) { const a = p.getByRole("button", { name: add, exact: true }); if (await a.count()) await a.first().click(); }
  for (const id of await p.evaluate(() => [...document.querySelectorAll(".field")].map((e) => e.id))) for (const n of names) if (id.endsWith("-" + n.replace(".", "-"))) seen.add(n);
  if (["dContact", "dPersonnel"].includes(s)) { await p.evaluate(() => scrollTo(0, 0)); await shot("section-" + s); await fair(s); }
  await p.reload(); await p.locator("main h1").waitFor();
}
const never = names.filter((n) => !seen.has(n));
ok(!never.length, `fields with no place on any page: ${never.join(", ")}`);
console.log(`${seen.size} of ${names.length} fields that a person fills in have a place on a page`);

// ---- a mistake is told where it is, and stops the file ----
await goto("data/dAgency");
await field("dAgency.02").locator("input").fill("");
await until("a blank is told beside the field", async () => /It is blank and must be given/.test(await field("dAgency.02").innerText()));
ok(await p.locator('nav a[aria-current] .tag.bad').innerText() === "1", "the page's name shows one error");
await save();
await until("a file with an error is not sent", async () => { const o = await api("/agencies/BAY/overview"); return o.attention.some((x) => x.kind === "agency" && x.status === "held"); });
await goto("sending"); await p.reload();
await until("the first page says so", async () => /agency's data has 1 error/.test(await p.locator("h1").innerText()));
await goto("data");
await p.locator(".said.list a").first().click();
await until("a click goes to the field", async () => p.evaluate(() => document.activeElement?.closest(".field")?.id === "f-dAgency-dAgency-02"));
await field("dAgency.02").locator("input").fill("000101");
await until("the error goes away", async () => !(await p.locator("nav .tag.bad").count()));

// ---- lists, counties, cities, choices ----
await p.locator('[data-do="county"]').first().fill("brazoria county");
await p.keyboard.press("Enter");
ok(/Brazoria County/.test(await p.locator(".chips").first().innerText()), "a county is added by its name");
await p.locator('[data-do="county"]').first().fill("nowhere");
await p.keyboard.press("Enter");
await until("a county that is not there is told", async () => /There is no nowhere in TX/.test(await p.locator("#toasts").innerText()));
await p.locator('[data-do="county"]').first().fill("");
await field("dAgency.08").locator("input").last().fill("77059, 77598");
await p.keyboard.press("Enter");
ok(/77598/.test(await field("dAgency.08").innerText()), "ZIP codes can be typed with commas");
await save();
ok((await api("/agencies/BAY/record")).record.dAgency["dAgency.AgencyServiceGroup"][0]["dAgency.06"].includes("48039"), "the county is kept by its number");

await goto("data/dContact");
await p.locator(".entry summary").nth(1).click();
const city = p.locator('.entry[open] [data-do="city"]');
await city.pressSequentially("galves", { delay: 30 });
const found = await until("cities are offered", async () => p.evaluate(() => [...document.querySelectorAll("#cities option")].map((o) => o.value).find((v) => /^Galveston, TX/.test(v))));
await city.fill(found);
await save();
const num = (await api("/agencies/BAY/record")).record.dContact["dContact.ContactInfoGroup"][1]["dContact.06"];
ok(/^\d+$/.test(num) && (await api("/cities?codes=" + num)).cities[0]?.name === "Galveston", `the city is kept by its number, ${num}`);

await goto("data/dConfiguration");
await p.locator(".entry summary").nth(0).click();
await p.locator(".entry[open] .pick summary").first().click();
await p.locator('.entry[open] input[type="search"]').fill("defib");
const hits = await p.locator(".entry[open] .check:visible").count();
ok(hits > 0 && hits < 20, `the find box narrows the list to ${hits}`);
const was = await p.locator(".entry[open] .check input:checked").count();
await p.locator(".entry[open] .check:visible input").first().check();
ok(await p.locator(".entry[open] .check input:checked").count() === was + 1, "a procedure is ticked");
ok(await p.locator(".entry[open] .check:visible").count() === hits, "and the list stays narrow");
await shot("procedures"); await fair("procedures");
await save();

// ---- people come and go ----
await goto("data/dPersonnel");
await p.getByRole("button", { name: "Add a person" }).click();
const person = p.locator(".entry[open]").last();
await person.locator('input[data-do="type"]').nth(0).fill("Testwood");
await person.locator('input[data-do="type"]').nth(1).fill("Avery");
await until("the new person has a name in the list", async () => { await p.locator("h1").click(); return /Avery Testwood/.test(await p.locator(".entry").last().innerText()); });
await save();
const five = (await api("/agencies/BAY/record")).record.dPersonnel["dPersonnel.PersonnelGroup"];
ok(five.length === 5 && five[4]["@UUID"], "the person is saved with a UUID");
await p.locator(".entry summary").nth(1).click();
await p.locator(".entry").nth(1).getByRole("button", { name: "Remove this person" }).click();
ok(await p.locator(".form > .part > .entry").count() === 4, "a person is removed");
await p.locator("#toasts").getByRole("button", { name: "Undo" }).click();
ok(await p.locator(".form > .part > .entry").count() === 5, "and comes back with Undo");
await p.locator(".entry").last().locator("summary").first().click().catch(() => {});

// ---- two people at once ----
const p2 = await open();
await p2.goto(`${URL_}/#/BAY/data/dVehicle`); await p2.locator("main h1").waitFor();
await p2.locator(".entry summary").first().click();
await p2.locator(".entry[open] .field").filter({ hasText: "Model year" }).locator("input").fill("2022");
await goto("data/dAgency");
await field("dAgency.03").locator("input").fill("Bayline EMS and Transport");
await save();
await p2.getByRole("button", { name: "Save", exact: true }).click();
await until("the second person is told, and keeps what they typed", async () => /saved a newer version/.test(await p2.locator(".save").innerText()) && (await p2.locator(".entry[open] .field").filter({ hasText: "Model year" }).locator("input").inputValue()) === "2022");
await shot("two-people", p2);
await p2.getByRole("button", { name: "Put it back" }).click();
await p2.locator(".save").waitFor({ state: "detached" });
await p2.context().close();

// ---- leaving with unsaved changes ----
await field("dAgency.03").locator("input").fill("Something else");
p.answer = false; p.asked = 0;
await p.locator('[data-do="agency"]').selectOption("CFA");
ok(p.asked === 1 && await p.locator('[data-do="agency"]').inputValue() === "BAY", "it asks before leaving unsaved changes");
p.answer = true;
await p.getByRole("button", { name: "Put it back" }).click();
await until("Put it back does so", async () => (await field("dAgency.03").locator("input").inputValue()) === "Bayline EMS and Transport");

// ---- a file from another program ----
const official = here("../tools/nemsis-files/Compliance/Pre-Testing/xml/full/");
await goto("data");
await p.locator('[data-do="import"]').setInputFiles({ name: "x.xml", mimeType: "text/xml", buffer: Buffer.from("not xml") });
await until("a file that is not XML is told", async () => /not a readable XML file/.test(await p.locator("#toasts").innerText()));
if (existsSync(official)) {
  await p.locator('[data-do="import"]').setInputFiles(official + "2026-DEM-1_v351.xml");
  await p.getByRole("button", { name: /^Use / }).first().click();
  await until("the official agency file fills the form", async () => p.evaluate(() => Object.keys(S.rec).length >= 8 && S.rec.dPersonnel["dPersonnel.PersonnelGroup"].length > 0));
  await goto("data/dPersonnel"); await shot("imported");
  await p.getByRole("button", { name: "Put it back" }).click();
  await p.locator(".save").waitFor({ state: "detached" });
}
await goto("data");
await p.getByRole("button", { name: "Add what dispatch and charting know" }).click();
await until("what charting knows is already there", async () => /already here/.test(await p.locator("#toasts").innerText()));
const [dl] = await Promise.all([p.waitForEvent("download"), p.getByRole("link", { name: "Download the file" }).click()]);
ok(/BAY-agency-data-v\d+\.xml/.test(dl.suggestedFilename()) && /<DEMDataSet/.test(readFileSync(await dl.path(), "utf8")), "the file can be downloaded");

// ---- the state's setup file ----
if (existsSync(official)) {
  const f = tmp + "/state.xml";
  writeFileSync(f, readFileSync(official + "2026-STATE-1_v351.xml", "utf8").replace("<sState.01>10<", "<sState.01>48<"));
  await goto("places");
  await p.locator('[data-do="setup"]').setInputFiles(f);
  await until("the state's setup is loaded", async () => /TX's setup file is loaded/.test(await p.locator("main").innerText()));
  await shot("setup"); await fair("setup");
  await goto("data/dCustomResults");
  ok(await p.locator(".field").count() > 0, "the state's own questions are asked");
  const q = p.locator('.field [data-do="answer"]').first(), tag = await q.evaluate((e) => e.tagName + e.type);
  if (tag.startsWith("SELECT")) await q.selectOption({ index: 1 }); else if (tag === "INPUTcheckbox") await q.check(); else await q.fill("Sample answer");
  await until("an answer can be saved", async () => p.locator(".save").isVisible());
  await save(); await shot("questions"); await fair("questions");
  const r = (await api("/agencies/BAY/record")).record.dCustomResults["dCustomResults.ResultsGroup"];
  ok(r.length === 1 && r[0]["dCustomResults.02"], "the answer is kept with its question");
  await until("the state takes the file with its own questions in it", async () => { const s = await api("/agencies/BAY/sends?kind=agency"); return ["accepted", "already"].includes(s.sends[0].status); }, 200000);
}

// ---- where to send ----
await goto("places/new");
await p.locator("#p-url").fill("http://state.example.gov/ws");
await p.getByRole("button", { name: "Save", exact: true }).click();
await until("an address without HTTPS is refused beside the box", async () => /must start with https/.test(await p.locator(".field.wrong").innerText()));
ok(await p.evaluate(() => document.activeElement.id) === "p-url", "and the box is in focus");
await shot("place-wrong"); await fair("place");
await p.locator("#p-url").fill("http://127.0.0.1:8299/ws");
await p.locator("#p-name").fill("Second made-up state");
await p.locator("#p-username").fill("WS_SAMPLE");
await p.locator("#p-password").fill("wrong");
await p.locator("#p-organization").fill("000101");
await p.getByRole("button", { name: "Save", exact: true }).click();
await p.getByRole("button", { name: "Try the sign-in" }).waitFor();
await p.getByRole("button", { name: "Try the sign-in" }).click();
await until("a wrong password is told", async () => /user name or password is wrong/.test(await p.locator("main").innerText()));
await until("sending there stops by itself", async () => { await goto("sending"); return /has stopped/.test(await p.locator("h1").innerText()); });
await shot("stopped"); await fair("stopped");
await p.getByRole("link", { name: "Where to send" }).last().click();
await p.locator("#p-password").fill("made-up-password");
await p.getByRole("button", { name: "Save", exact: true }).click();
await wait(300);
await p.getByRole("button", { name: "Try the sign-in" }).click();
await until("the right one works", async () => /It works/.test(await p.locator("main").innerText()));
ok(await p.locator("#p-password").inputValue() === "", "the password is not kept on the page");

// ---- changes ----
await goto("history");
await until("changes are listed with who and what", async () => /Agency Name: Bayline EMS and Transport, was Bayline EMS/.test(await p.locator("main").innerText()) && /Added where to send/.test(await p.locator("main").innerText()));
await shot("history"); await fair("history");

// ---- small and dark ----
const m = await open({ width: 390, height: 844 }, true);
for (const page of ["sending", "data", "data/dAgency", "data/dConfiguration", "files", "places/new", "history"]) {
  await goto(page, m); await wait(200);
  const over = await m.evaluate(() => document.documentElement.scrollWidth - innerWidth);
  ok(over <= 0, `${page} is ${over}px too wide on a phone`);
  await shot("phone-" + page.replace("/", "-"), m); await fair("phone " + page, m);
}

// ---- the program goes away and comes back ----
kids[1].kill(); await wait(400);
await goto("data/dAgency").catch(() => {});
await p.evaluate(() => { location.hash = "#/BAY/history"; }); await wait(600);
ok(/does not answer/.test(await p.locator("#toasts").innerText()), "it says when the program is away");
start(); await up(URL_ + "/healthz");

ok(!errors.length, `errors in the page: ${[...new Set(errors)].slice(0, 5).join(" | ")}`);
await b.close();
console.log(`${kind}: ${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
