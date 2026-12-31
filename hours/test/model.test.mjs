import test from "node:test";
import assert from "node:assert/strict";
import { addDays, bars, dollars, hm, long, minutesOf, money, strip, unwall, wall } from "../web/model.js";

const Z = "America/Chicago";

test("lengths of time and money, as people type them", () => {
  for (const [t, m] of [["8", 480], ["7.5", 450], ["7:30", 450], ["7.25", 435], ["0:45", 45], ["7:60", null], ["", null], ["a", null]]) assert.equal(minutesOf(t), m, t);
  for (const [t, c] of [["24.5", 2450], ["$1,200", 120000], ["1.234", null], ["", null]]) assert.equal(money(t), c, t);
  assert.equal(hm(2490), "41:30");
  assert.equal(long(61), "1 h 1 min");
  assert.equal(long(60), "1 hour");
  assert.equal(dollars(-1205), "-$12.05");
});

test("times are the agency's own, wherever the screen is", () => {
  assert.equal(wall("2026-06-01T12:00:00Z", Z), "2026-06-01T07:00");
  assert.equal(unwall("2026-06-01T07:00", Z), "2026-06-01T12:00:00.000Z");
  assert.equal(unwall("2026-12-01T07:00", Z), "2026-12-01T13:00:00.000Z");
  assert.equal(unwall("2026-11-01T01:30", Z), "2026-11-01T06:30:00.000Z", "an hour that comes twice is the first");
  assert.equal(wall(unwall("2026-03-08T02:30", Z), Z), "2026-03-08T03:30", "an hour that is skipped moves on");
  assert.equal(unwall("", Z), null);
  for (let t = Date.parse("2026-01-01T00:00:00Z"); t < Date.parse("2027-01-01T00:00:00Z"); t += 37 * 60000) {
    const iso = new Date(t).toISOString(), back = unwall(wall(iso, Z), Z);
    if (back !== iso) assert.equal(wall(back, Z), wall(iso, Z), iso); // only the hour that comes twice
  }
  assert.equal(addDays("2026-10-31", 2), "2026-11-02");
});

test("a week as bars, with the line at 40 hours", () => {
  const p = (done, plan, exempt = false) => ({ done_minutes: done, planned_minutes: plan, exempt });
  const b = bars([p(2700, 300), p(1200, 1800), p(600, 0), p(2700, 0, true)]);
  assert.equal(b.line, 80);
  assert.deepEqual(b.rows[0].pieces, [{ kind: "done", left: 0, wide: 80 }, { kind: "done over", left: 80, wide: 10 }, { kind: "plan over", left: 90, wide: 10 }]);
  assert.deepEqual(b.rows[1].pieces, [{ kind: "done", left: 0, wide: 40 }, { kind: "plan", left: 40, wide: 40 }, { kind: "plan over", left: 80, wide: 20 }]);
  assert.equal(b.rows[2].room, 1800);
  assert.deepEqual(b.rows[3].pieces, [{ kind: "done", left: 0, wide: 90 }]);
});

test("a duty as a strip, with its sleep cut out", () => {
  assert.deepEqual(strip({ from: "2026-06-01T12:00:00Z", to: "2026-06-02T12:00:00Z", not_counted: [{ from: "2026-06-02T03:00:00Z", to: "2026-06-02T11:00:00Z" }] }, 0), [{ left: 62.5, wide: 33.3 }]);
  assert.deepEqual(strip({ from: "2026-06-01T12:00:00Z", to: "2026-06-01T12:00:00Z", not_counted: [] }, 0), []);
});
