import test from "node:test";
import assert from "node:assert/strict";
import { addDays, dayName, hours, list, minutesOf, renewal, sentence, todo, words, worst } from "../web/model.js";

test("hours as people type them, and contact hours of 50 minutes", () => {
  for (const [t, m] of [["2", 120], ["1.5", 90], ["1:30", 90], ["0:50", 50], ["1:60", null], ["", null], ["x", null]]) assert.equal(minutesOf(t), m, t);
  for (const [m, h] of [[50, "1"], [75, "1.5"], [3600, "72"], [49, "0.9"], [0, "0"]]) assert.equal(hours(m), h);
});

test("days and lists", () => {
  assert.equal(addDays("2026-12-31", 1), "2027-01-01");
  assert.equal(dayName("2026-03-08", "2026-12-31"), "Mar 8");
  assert.equal(dayName("2027-03-08", "2026-12-31"), "Mar 8, 2027");
  assert.equal(list(["a", "b", "c"]), "a, b and c");
  assert.equal(list(["a"]), "a");
});

test("how a card stands, in a cell and in a sentence", () => {
  const s = (state, to_date = "", days_left = 0) => ({ state, to_date, days_left }), k = { name: "CPR" }, t = "2026-12-31";
  for (const [x, cell, full] of [[s("ended", "2026-12-28", -3), "Ended Dec 28", "CPR ended Dec 28."], [s("missing"), "Missing", "CPR is not on file."], [s("soon", "2026-12-31", 0), "Dec 31", "CPR ends today."], [s("soon", "2027-01-01", 1), "Jan 1, 2027", "CPR ends tomorrow."],
    [s("soon", "2027-01-11", 11), "Jan 11, 2027", "CPR ends in 11 days, on Jan 11, 2027."], [s("due", "2027-01-08", 8), "Due Jan 8, 2027", "CPR is due by Jan 8, 2027."], [s("ok"), "Yes", ""], [s("declined"), "Declined", ""]]) {
    assert.equal(words(x, t), cell);
    assert.equal(sentence(x, k, t), full);
  }
  assert.ok(worst([s("ok"), s("ended")]) < worst([s("soon"), s("ok")]));
  assert.ok(!todo(s("declined")) && todo(s("unchecked")));
});

test("what is left before a renewal", () => {
  assert.deepEqual(renewal({ missing: ["education", "law"] }, { left_minutes: 1950 }), ["39 more hours of continuing education", "The test on the state's EMS rules"]);
  assert.deepEqual(renewal({ missing: [] }), []);
});
