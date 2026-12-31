import test from "node:test";
import assert from "node:assert/strict";
import { LANES, clock, dueWords, offset, ready, spark, strip, tickClock, verdict } from "../web/model.js";

const v = (min, o = {}) => ({ at: new Date(Date.UTC(2026, 5, 1, 12, min)).toISOString().replace("Z", "+00:00"), before: false, sbp: null, dbp: null, hr: null, rr: null, spo2: null, etco2: null, glucose: null, gcs: null, pain: null, ...o });

test("a time is shown as it is on the chart, whatever zone the reader is in", () => {
  assert.equal(clock("2026-12-27T07:11:00-06:00"), "7:11 AM");
  assert.equal(clock("2026-12-27T00:05:00.5-06:00"), "12:05 AM");
  assert.equal(clock("2026-12-27T12:30:00+05:30"), "12:30 PM");
  assert.equal(clock("nothing"), "");
  assert.equal(offset("2026-12-27T07:11:00-06:00"), -360);
  assert.equal(offset("2026-12-27T07:11:00+05:30"), 330);
  assert.equal(tickClock(Date.parse("2026-12-27T07:10:00-06:00"), -360), "7:10 AM");
});

test("the strip keeps everything inside, in order, and numbers never sit on each other", () => {
  let seed = 7;
  const rnd = () => (seed = (seed * 16807) % 2147483647) / 2147483647;
  for (let run = 0; run < 3000; run++) {
    const vitals = Array.from({ length: Math.floor(rnd() * 9) }, () => Math.floor(rnd() * 90)).sort((a, b) => a - b).map((m) => v(m, Object.fromEntries(LANES.filter(() => rnd() < 0.7).map((l) => [l.key, Math.round(rnd() * 320)]))));
    const events = Array.from({ length: Math.floor(rnd() * 12) }, () => Math.floor(rnd() * 90)).sort((a, b) => a - b).map((m) => ({ at: v(m).at, kind: "medication", text: "x" }));
    const s = strip({ age: "50 years", vitals, events, times: rnd() < 0.5 ? [{ at: v(0).at, text: "On the scene" }] : [] });
    if (!s) { assert.equal(vitals.length + events.length, 0); continue; }
    for (const l of s.lanes) {
      let end = -Infinity;
      for (const p of l.points) {
        assert.ok(p.x >= s.left && p.x <= s.right && p.y >= l.top && p.y <= l.top + l.high, "a point is outside its lane");
        if (p.show) { assert.ok(p.x >= end, "two numbers overlap"); end = p.x + p.text.length * 6; }
      }
      assert.ok(l.points.some((p) => p.show), "a lane shows no number at all");
    }
    for (let i = 1; i < s.events.length; i++) assert.ok(s.events[i].mark - s.events[i - 1].mark >= 20, "two marks overlap");
    assert.ok(s.ticks.length <= 9);
  }
});

test("a child's readings carry no mark, because a child's normal is different", () => {
  const story = { vitals: [v(1, { hr: 140 }), v(9, { hr: 40 })], events: [], times: [] };
  assert.deepEqual(strip({ ...story, age: "5 years" }).lanes[0].points.map((p) => p.odd), [false, false]);
  assert.deepEqual(strip({ ...story, age: "7 months" }).lanes[0].points.map((p) => p.odd), [false, false]);
  assert.deepEqual(strip({ ...story, age: "61 years" }).lanes[0].points.map((p) => p.odd), [true, true]);
  assert.equal(strip({ age: "", vitals: [], events: [], times: [] }), null);
});

test("the report does not say more than the numbers do", () => {
  const l = (o) => ({ met: 0, of: 0, low: 0, high: 1, signal: "", goal: 0, usual: { met: 0, of: 0 }, ...o });
  assert.match(verdict(l({})).text, /No charts/);
  assert.match(verdict(l({ met: 2, of: 4, goal: 95, high: 0.97 })).text, /Too few/);
  assert.match(verdict(l({ met: 20, of: 40, goal: 95, high: 0.65 })).text, /Under the goal/);
  assert.match(verdict(l({ met: 40, of: 40, goal: 95 })).text, /At the goal/);
  assert.match(verdict(l({ met: 4, of: 40, signal: "down", goal: 5 })).text, /Lower than usual/);
  assert.match(verdict(l({ met: 4, of: 5, usual: { met: 9, of: 10 } })).text, /Too few/);
  assert.match(verdict(l({ met: 4, of: 5, usual: { met: 90, of: 100 } })).text, /As usual/);
});

test("a month without charts is a gap in the line", () => {
  const s = spark([{ met: 1, of: 2 }, { met: 2, of: 2 }, { met: 0, of: 0 }, { met: 0, of: 3 }, { met: 3, of: 3 }], 90);
  assert.equal(s.lines.length, 2);
  assert.equal(s.dots.length, 4);
});

test("due dates and what is still open", () => {
  assert.equal(dueWords("2026-12-31", "2026-12-31"), "due today");
  assert.equal(dueWords("2027-01-01", "2026-12-31"), "due tomorrow");
  assert.equal(dueWords("2026-12-30", "2026-12-31"), "1 day late");
  assert.equal(dueWords("2026-11-05", "2026-10-29"), "due in 7 days");
  const q = [{ id: "a" }, { id: "b" }];
  assert.deepEqual(ready(q, { a: { answer: "yes" } }), { open: 1, bare: 0, ok: false });
  assert.deepEqual(ready(q, { a: { answer: "no", note: " " }, b: { answer: "na" } }), { open: 0, bare: 1, ok: false });
  assert.equal(ready(q, { a: { answer: "no", note: "late" }, b: { answer: "yes" } }).ok, true);
});
