import test from "node:test";
import assert from "node:assert/strict";
import { addDays, heat, left, list, missing, standing, tenths, unwall, wall } from "../web/model.js";

const Z = "America/Chicago", at = (s) => Date.parse(s);

test("the time that is left", () => {
  const now = at("2026-06-19T12:00:00Z");
  assert.equal(left("2026-06-19T12:46:30Z", now).text, "46 minutes left");
  assert.equal(left("2026-06-19T12:01:10Z", now).text, "1 minute left");
  assert.equal(left("2026-06-19T13:55:00Z", now).text, "115 minutes left");
  assert.equal(left("2026-06-19T14:10:00Z", now).text, "2 hours left");
  assert.equal(left("2026-06-21T11:00:00Z", now).text, "47 hours left");
  assert.equal(left("2026-06-22T11:00:00Z", now).text, "2 days left");
  assert.equal(left("2026-06-19T09:00:00Z", now).text, "3 hours late");
  assert.deepEqual(["2026-06-19T11:59:00Z", "2026-06-20T11:00:00Z", "2026-06-25T00:00:00Z", "2026-07-25T00:00:00Z"].map((d) => heat(d, now)), ["late", "now", "soon", "later"]);
});

test("the agency's own time of day", () => {
  assert.equal(wall("2026-06-19T05:30:00Z", Z), "2026-06-19T00:30");
  assert.equal(at(unwall("2026-06-19T00:30", Z)), at("2026-06-19T05:30:00Z"));
  for (let t = at("2026-01-01T00:00:00Z"); t < at("2027-01-01T00:00:00Z"); t += 7.25 * 36e5) assert.equal(wall(unwall(wall(new Date(t).toISOString(), Z), Z), Z), wall(new Date(t).toISOString(), Z));
  assert.equal(addDays("2026-02-28", 1), "2026-03-01");
});

test("what a report lacks, and where a case stands", () => {
  const c = { number: 3, facts: { care: "medical" }, form: { happened: "x", harm: "y", object: "z", doing: "d", sex: "male", birth_date: "1990-01-01", hired_on: "2020-01-01", home_address: "1 Road", began_work: "07:00" }, decision: { record: "yes", column: "away", days_away: 2, days_limited: 1 } };
  assert.deepEqual(missing(c), ["who treated them", "where they were treated"]);
  assert.equal(standing(c), "Days away from work, 3 days");
  assert.equal(standing({ ...c, decision: { record: "no" } }), "Crossed out");
  assert.equal(standing({ number: null, decision: { record: "no" } }), "Not on the log");
  assert.equal(standing({ decision: { record: "ask" } }), "Not decided");
  assert.equal(list(["a", "b", "c"]), "a, b and c");
  assert.equal(tenths(332), "33.2");
});
