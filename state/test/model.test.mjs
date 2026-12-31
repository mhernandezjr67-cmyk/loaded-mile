// The parts of the screens that do not touch the page. Run: node --test test/
import test from "node:test";
import assert from "node:assert/strict";
import { get, headline, prune, put, strip, title, under, val, withAttr, withVal, words } from "../web/model.js";

test("values with extras", () => {
  assert.equal(withVal("", "x"), "x");
  assert.deepEqual(withAttr("817-555-0142", "PhoneNumberType", "9913005"), { value: "817-555-0142", "@PhoneNumberType": "9913005" });
  assert.equal(withAttr({ value: "a", "@T": "1" }, "T", ""), "a");
  assert.deepEqual(withAttr("a", "NV", "7701003"), { "@NV": "7701003" });
  assert.equal(withVal({ "@NV": "7701003" }, "b"), "b");
  assert.equal(val({ "@NV": "7701003" }), "");
});

test("paths are written as the checks write them", () => {
  const p = ["dVehicle", "dVehicle.VehicleGroup", 1, "dVehicle.01"], r = {};
  put(r, p, "9");
  assert.equal(words(p), "dVehicle/dVehicle.VehicleGroup[2]/dVehicle.01");
  assert.equal(get(r, p), "9");
  assert.equal(r.dVehicle["dVehicle.VehicleGroup"].length, 2);
  const list = [{ path: "dVehicle/dVehicle.VehicleGroup[2]/dVehicle.01" }, { path: "dVehicle/dVehicle.VehicleGroup[12]/dVehicle.01" }];
  assert.equal(under(list, ["dVehicle", "dVehicle.VehicleGroup", 1]).length, 1);
  assert.equal(under(list, ["dVehicle", "dVehicle.VehicleGroup"]).length, 2);
});

test("empty rows are not saved, and a UUID alone is empty", () => {
  assert.deepEqual(prune({ a: " x ", b: "", c: [{ "@UUID": "1" }, { "@UUID": "2", d: "y" }], e: { f: "" } }), { a: "x", c: [{ "@UUID": "2", d: "y" }] });
});

test("the strip has one column for each day a state allows", () => {
  const s = strip({ days_allowed: 90, days: [{ date: "2026-12-30", there: 2, going: 1, stuck: 0 }, { date: "2026-10-01", there: 0, going: 0, stuck: 1 }, { date: "2026-09-30", there: 5, going: 1, stuck: 1 }] }, "2026-12-30");
  assert.equal(s.cols.length, 91);
  assert.deepEqual([s.cols[90].date, s.cols[90].left], ["2026-12-30", 90]);
  assert.deepEqual([s.cols[0].date, s.cols[0].left, s.cols[0].stuck], ["2026-10-01", 0, 1]); // due today
  assert.equal(s.late, 2);
  assert.equal(strip({ days_allowed: 90, days: [] }, "2027-03-14").cols[0].date, "2026-12-14"); // over a year's end
});

test("the headline names the worst thing first", () => {
  const o = { places: [{ name: "Texas", active: true, stopped: "", trouble: "", counts: {} }], agency_data: { version: 1, errors: 0 }, due: [], attention: [], charting: { connected: true, error: "" } };
  assert.equal(headline(o)[0], "The state has everything");
  assert.equal(headline({ ...o, attention: [1] })[0], "1 file needs a person");
  assert.equal(headline({ ...o, attention: [1], due: [{ days_left: -1, status: "waiting" }] })[0], "1 chart is past the deadline");
  assert.equal(headline({ ...o, places: [{ ...o.places[0], stopped: "The password is wrong." }], attention: [1] })[1], "The password is wrong.");
  assert.equal(headline({ ...o, places: [] })[0], "Nothing is being sent yet");
});

test("field names are plain", () => {
  assert.equal(title({ name: "dPersonnel.02", title: "EMS Personnel's First Name" }), "First name");
  assert.equal(title({ name: "dPersonnel.28", title: "EMS Personnel's National Registry Number" }), "National Registry number");
});
