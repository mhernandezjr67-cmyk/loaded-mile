import test from "node:test";
import assert from "node:assert/strict";
import { due, has, may, next, now, road, where } from "../web/model.js";

const T = "2026-12-30", F = { job: "emt", applied_on: "2026-12-01", talked_on: "", offered_on: "", start_on: "", end: "", ended_on: "", left_on: "" };
const person = (name, stage, facts = {}, steps = [], more = {}) => ({ person_id: name, name, stage, facts: { ...F, ...facts }, form: { staff_id: "", phone: "555-0101", email: "" }, steps, wrong: [], keep_until: "", erased_at: null, ...more });
const step = (id, due_on, done_on = "") => ({ step: id, due_on, done_on });

test("when something is due", () => {
  assert.deepEqual(["2026-12-29", "2026-12-25", T, "2026-12-31", "2027-01-04", "2027-01-20", ""].map((d) => due(d, T).text), ["1 day late", "5 days late", "today", "tomorrow", "by Monday", "by Jan 20, 2027", "when the day is set"]);
  assert.equal(due("2026-12-29", T).late, true);
});

test("what this week asks for", () => {
  const l = now([person("Zoe", "applied", {}, [step("a", "2026-12-31")]), person("Ann", "here", {}, [step("a", "2026-12-20", "2026-12-20"), step("b", "2027-02-01"), step("c", "")]), person("Bob", "here", {}, [step("b", "2026-12-28"), step("c", "2027-01-06"), step("d", "2027-01-07")]), person("Cy", "left", {}, [], { wrong: ["x"] })], T);
  assert.deepEqual(l.map((x) => [x.p.name, x.steps.map((s) => s.step).join("")]), [["Cy", ""], ["Bob", "bc"], ["Zoe", "a"]]);
});

test("the road", () => {
  const names = (p) => road(p, T, 60).map((s) => `${s.name}${s.past ? "+" : ""}`).join(" ");
  assert.equal(names(person("A", "applied")), "Applied+ Talked Offer First day Works alone".replace(" Works alone", " Works alone"));
  assert.equal(names(person("A", "starting", { offered_on: "2026-12-05", start_on: "2027-01-05" }, [step("alone", "2027-03-06")])), "Applied+ Offer+ First day Works alone");
  assert.equal(names(person("A", "here", { talked_on: "2026-12-03", offered_on: "2026-12-05", start_on: "2026-12-10", left_on: "2027-01-09" }, [step("alone", "2026-12-20")])), "Applied+ Talked+ Offer+ First day+ Works alone Last day");
  assert.equal(names(person("A", "ended", { end: "declined", ended_on: "2026-12-10" })), "Applied+ Talked Offer They said no+");
});

test("where somebody is, and what can come next", () => {
  assert.equal(where(person("A", "starting", { start_on: "2026-12-31" }), T), "Begins tomorrow");
  assert.equal(where(person("A", "here", { start_on: T }), T), "First day today");
  assert.equal(where(person("A", "here", { start_on: "2025-02-03" }), T), "Here since Feb 3, 2025");
  assert.deepEqual(next({ stage: "left" }), []);
  assert.ok(next({ stage: "applied" }).includes("offer") && !next({ stage: "here" }).includes("no"));
  assert.equal(may(person("A", "ended", {}, [], { keep_until: "2026-12-29" }), T), true);
  assert.equal(may(person("A", "ended", {}, [], { keep_until: T }), T), false);
  assert.equal(may(person("A", "here", {}, [], { keep_until: "2020-01-01" }), T), false);
  assert.ok(has(person("Ann Example", "here"), "exam 0101") && !has(person("Ann", "here"), "bob"));
});
