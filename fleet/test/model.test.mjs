import test from "node:test";
import assert from "node:assert/strict";
import { ahead, addDays, counted, dollars, dueWords, gallons, goodGTIN, gs1, inDays, money, months, tenths } from "../web/model.js";

test("what people type becomes whole cents, tenths and thousandths", () => {
  for (const [t, c] of [["12", 1200], ["$1,234.5", 123450], [".07", 7], ["1234.56", 123456], ["1,23", null], ["12.345", null], ["-3", null], ["", null], ["$", null], ["abc", null]]) assert.equal(money(t), c, t);
  assert.equal(dollars(123407), "$1,234.07");
  assert.equal(dollars(-5), "-$0.05");
  for (const [t, m] of [["88,120", 881200], ["88120.4", 881204], ["88120.45", null], ["8,8", null], ["", null]]) assert.equal(tenths(t), m, t);
  for (const [t, g] of [["12.345", 12345], [".5", 500], ["9", 9000], [".", null], ["1.2345", null]]) assert.equal(gallons(t), g, t);
});

test("days are counted across the clock change", () => {
  assert.equal(addDays("2026-10-31", 2), "2026-11-02");
  assert.equal(inDays(0), "today");
  assert.equal(inDays(-3), "3 days ago");
  assert.equal(inDays(91), "in 3 months");
});

test("how a service stands", () => {
  const l = (left, days, state) => ({ left_tenths: left, days_left: days, state, due_on: "x", due_odometer_tenths: 1 });
  assert.equal(dueWords(l(30000, 80, "ok")), "in 3,000 miles or in 3 months");
  assert.equal(dueWords({ ...l(3000, 160, "soon"), expected_on: "2026-12-12", due_on: "2027-05-01" }), "in 300 miles");
  assert.equal(dueWords({ ...l(30000, 9, "soon"), expected_on: "2026-12-12", due_on: "2026-12-12" }), "in 9 days");
  assert.equal(dueWords(l(-1200, 20, "late")), "120 miles late");
  assert.equal(dueWords(l(1200, -2, "late")), "2 days late");
  assert.equal(dueWords(l(null, 1, "soon")), "tomorrow");
  assert.equal(dueWords(l(10, null, "soon")), "in 1 mile");
});

test("the weeks ahead: near things share a visit, late ones come first, far ones are left out", () => {
  const s = (name, state, on) => ({ vehicle_id: "V", service_id: name, name, state, expected_on: on });
  const [row] = ahead([{ vehicle_id: "V" }], [s("Oil", "soon", "2026-12-20"), s("Tires", "ok", "2026-12-23"), s("Brakes", "late", "2026-11-01"), s("Fluid", "ok", "2027-06-01"), { ...s("Other", "ok", "2026-12-20"), vehicle_id: "W" }], [{ vehicle_id: "V", paper_id: "P", what: "Permit", state: "ok", days_left: 40 }], "2026-12-10");
  assert.deepEqual(row.groups.map((g) => [g.day, g.marks.map((m) => m.name)]), [[-1, ["Brakes"]], [10, ["Oil", "Tires"]], [40, ["Permit"]]]);
  assert.deepEqual(months("2026-12-28").map((m) => m.name), ["January", "February", "March"]);
  assert.deepEqual(months("2026-12-10").map((m) => [m.day, m.name]), [[0, "December"], [22, "January"], [53, "February"], [81, "March"]]);
});

test("bar codes, as a scanner types them and as they are printed", () => {
  const want = { gtin: "00614141007349", lot: "AB12", expires: "2027-11-30" };
  assert.deepEqual(gs1("01006141410073491727113010ab12", 2026), want);
  assert.deepEqual(gs1("]d2010061414100734910AB12\x1d17271130", 2026), want);
  assert.deepEqual(gs1("(01)00614141007349(17)271100(10)AB12", 2026), want, "day 00 is the last of the month");
  assert.deepEqual(gs1("01006141410073491728020010X\x1d21SER9", 2026), { gtin: "00614141007349", lot: "X", expires: "2028-02-29" });
  for (const bad of ["0100614141007348", "hello", "", "010061414100734917271332", "17271130", "https://example.com", "01006141410073491727023010A"]) assert.equal(gs1(bad, 2026), null, bad);
  assert.equal(gs1("010061414100734917761130", 2026).expires, "2076-11-30");
  assert.ok(goodGTIN("00614141007349") && !goodGTIN("00614141007340"));
});

test("a count sends only what was counted, and stops at half an item", () => {
  const lines = [{ item_id: "A", lots: [{ lot_id: "1", lot: "L1", expires: "2027-01-01" }, { lot_id: "2", lot: "L2", expires: "2027-02-01" }] }, { item_id: "B", lots: [{ lot_id: "3", lot: "", expires: "" }] }, { item_id: "C", lots: [] }];
  assert.deepEqual(counted(lines, { 1: "0", 2: "4" }, []), { items: ["A"], lines: [{ item_id: "A", lot: "L2", expires: "2027-02-01", n: 4 }], half: [] });
  assert.deepEqual(counted(lines, { 1: "3", 3: "0" }, [{ item_id: "C", lot: "N", expires: "2028-01-01", n: 2 }, { item_id: "D", lot: "", expires: "", n: 1 }]), { items: ["B", "C", "D"], lines: [{ item_id: "C", lot: "N", expires: "2028-01-01", n: 2 }, { item_id: "D", lot: "", expires: "", n: 1 }], half: ["A"] });
});
