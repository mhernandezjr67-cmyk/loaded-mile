import test from "node:test";
import assert from "node:assert/strict";
import { due, first, has, lacks, order, start, unwall, wall } from "../web/model.js";

const Z = "America/Chicago", now = Date.parse("2026-12-30T16:00:00-06:00"), T = "2026-12-30";
const say = (iso, exact) => due(iso, exact, now, Z, T).text;

test("when something is due", () => {
  assert.equal(say("2026-12-30T17:00:00-06:00", true), "60 minutes left");
  assert.equal(say("2026-12-30T16:01:00-06:00", true), "1 minute left");
  assert.equal(say("2026-12-30T13:00:00-06:00", true), "3 hours late");
  assert.equal(say("2026-12-31T15:00:00-06:00", true), "23 hours left");
  assert.equal(say("2026-12-30T23:59:00-06:00"), "today");
  assert.equal(say("2026-12-31T23:59:00-06:00"), "tomorrow");
  assert.equal(say("2027-01-04T23:59:00-06:00"), "by Monday");
  assert.equal(say("2027-01-08T23:59:00-06:00"), "by Jan 8, 2027");
  assert.equal(say("2026-12-28T23:59:00-06:00"), "2 days late");
  assert.equal(due("2026-12-28T23:59:00-06:00", false, now, Z, T).late, true);
  assert.equal(due("2027-01-04T23:59:00-06:00", false, now, Z, T).near, false);
});

test("which comes first", () => {
  const c = (n, ...days) => ({ number: n, steps: days.map((d) => ({ due_at: d.replace("*", "") + "T12:00:00Z", done_at: d.endsWith("*") ? "x" : null })) });
  const l = [c(1, "2026-12-05"), c(2), c(3, "2026-12-01*", "2026-12-04"), c(4, "2026-12-02*")];
  assert.deepEqual(order(l).map((x) => x.number), [3, 1, 4, 2]);
  assert.equal(first(l[2]).due_at.slice(8, 10), "04");
  assert.equal(first(l[3]), undefined);
});

test("what keeps a case open, and how to find it", () => {
  const c = { number: 12, facts: { kind: "complaint" }, form: { happened: "The driver was rude", where: "", trip_id: "TRP-9", patient_name: "", from: { name: "Jordan" } }, review: { findings: "", outcome: "" }, steps: [{ done_at: null }] };
  assert.deepEqual(lacks(c), ["1 step still to do", "what was found", "whether it happened as reported"]);
  assert.deepEqual(lacks({ ...c, facts: { kind: "praise" }, steps: [] }), []);
  const names = () => "Casey Placeholder Cedar 2";
  assert.ok(has(c, "RUDE casey", names) && has(c, "trp-9 jordan", names) && has(c, "12", names) && !has(c, "rude nobody", names));
  assert.equal(start(c, { signs: "Robin" }), "Dear Jordan,\n\n\n\nRobin");
});

test("the agency's own clock", () => {
  assert.equal(wall("2026-07-01T17:30:00Z", Z), "2026-07-01T12:30");
  for (const t of ["2026-03-07T12:00", "2026-03-08T12:00", "2026-11-01T12:00", "2026-11-01T01:30"]) assert.equal(wall(unwall(t, Z), Z), t);
});
