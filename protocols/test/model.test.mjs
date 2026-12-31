import test from "node:test";
import assert from "node:assert/strict";
import { above, compare, find, parse, waiting } from "../web/model.js";

test("the marks in a text", () => {
  const p = parse("## Steps\n1. Rest\n2. EMT: Oxygen\n\n- One\n- Paramedic: Two\n> Careful\n> now\n| A | B |\n|---|:-:|\n| 1 | 2 |\nplain words\nEMT: more\n#### Deep\n# not a mark here");
  assert.deepEqual(p.map((b) => b.kind), ["head", "steps", "list", "warn", "table", "text", "head", "text"]);
  assert.deepEqual(p[1].items, [{ words: "Rest" }, { level: "emt", words: "Oxygen" }]);
  assert.equal(p[2].items[1].level, "paramedic");
  assert.equal(p[3].items.length, 2);
  assert.deepEqual(p[4].items, [["A", "B"], ["1", "2"]]);
  assert.equal(p[5].items[1].level, "emt");
  assert.equal(p[6].deep, 3);
  assert.deepEqual(parse(""), []);
});

test("who may do a step", () => {
  assert.equal(above("paramedic", "emt"), true);
  assert.equal(above("emt", "paramedic"), false);
  assert.equal(above("emt", "emt"), false);
  assert.equal(above(undefined, "emt"), false);
  assert.equal(above("emt", ""), false); // nobody knows who reads
});

test("comparing two texts", () => {
  assert.deepEqual(compare("a\nb\nc", "a\nx\nc"), [["same", "a"], ["gone", "b"], ["new", "x"], ["same", "c"]]);
  let seed = 7;
  const rnd = (n) => (seed = (seed * 48271) % 2147483647) % n;
  for (let i = 0; i < 400; i++) { // both texts can be put together again from the comparison
    const mk = () => Array.from({ length: rnd(12) }, () => "abcd"[rnd(4)]).join("\n"), a = mk(), b = mk(), c = compare(a, b);
    assert.equal(c.filter((x) => x[0] !== "new").map((x) => x[1]).join("\n"), a);
    assert.equal(c.filter((x) => x[0] !== "gone").map((x) => x[1]).join("\n"), b);
    if (a === b) assert.ok(c.every((x) => x[0] === "same"));
  }
});

test("finding and waiting", () => {
  const d = [{ section: "3.1", title: "Chest pain", version: { text: "Call the hospital" } }, { section: "3.3", title: "Stroke", version: { text: "chest" } }, { section: "1", title: "Next", next: { text: "hospital" } }];
  assert.deepEqual(find(d, "chest").map((x) => x.title), ["Chest pain", "Stroke"]);
  assert.deepEqual(find([d[1], d[0]], "CHEST").map((x) => x.title), ["Chest pain", "Stroke"]);
  assert.deepEqual(find(d, "hospital chest").map((x) => x.title), ["Chest pain"]);
  assert.equal(find(d, " ").length, 3);
  assert.deepEqual(waiting([{ read_by: "2026-02-01" }, { read_by: "2026-01-01" }, { read_by: "2026-01-01", read_at: "x" }, { read_by: "" }]).map((x) => x.read_by), ["2026-01-01", "2026-02-01"]);
});
