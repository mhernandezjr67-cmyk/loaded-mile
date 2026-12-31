#!/usr/bin/env python3
"""Writes chart/codes.json: the official choices for every coded field.

Usage: python3 -I gen_codes.py nemsis-files ../chart/codes.json

Choices come from the NEMSIS schemas; symptoms, impressions, places, causes of
injury, medications and procedures come from the NEMSIS defined lists.
"""
import json
import sys
from pathlib import Path

from lxml import etree

XS = "{http://www.w3.org/2001/XMLSchema}"
ENUMS = """
eResponse.05 eResponse.07 eResponse.08 eResponse.09 eResponse.10 eResponse.11
eResponse.12 eResponse.23 eResponse.24 eDispatch.01 eDispatch.02 eCrew.02 eCrew.03
ePatient.14 ePatient.16 ePatient.25 ePayment.01 ePayment.02 ePayment.05
ePayment.22 eScene.01 eScene.06 eScene.08 eSituation.02 eSituation.07
eSituation.08 eSituation.13 eSituation.20 eInjury.03 eInjury.04 eArrest.01
eArrest.02 eArrest.03 eArrest.04 eArrest.07 eArrest.09 eArrest.11 eArrest.12
eArrest.16 eArrest.17 eArrest.18 eArrest.20 eArrest.21 eArrest.22 eHistory.01
eHistory.17 eVitals.04 eVitals.05 eVitals.19 eVitals.20 eVitals.21
eVitals.22 eVitals.26 eVitals.29 eVitals.30 eVitals.31 eExam.04 eExam.19
eExam.20 eExam.22 eExam.23 eProtocols.01 eMedications.04 eMedications.06
eMedications.07 eMedications.08 eMedications.10 eProcedures.07 eDisposition.13
eDisposition.14 eDisposition.15 eDisposition.16 eDisposition.17 eDisposition.18
eDisposition.19 eDisposition.20 eDisposition.21 eDisposition.22 eDisposition.23
eDisposition.24 eDisposition.27 eDisposition.28 eDisposition.29 eDisposition.30
eDisposition.32 eOther.12 eOther.13 eOther.14 eOther.15
""".split()
DEFINED = {
    "eSituation.09": "Symptom", "eSituation.11": "Impression", "eScene.09": "IncidentLocationType",
    "eInjury.01": "CauseOfInjury", "eMedications.03": "Medication", "eProcedures.03": "Procedure",
}


def main(root, out):
    root = Path(root)
    parser = etree.XMLParser(resolve_entities=False, no_network=True)
    types, elements = {}, {}
    for path in sorted((root / "XSDs/NEMSIS_XSDs").glob("*.xsd")):
        tree = etree.parse(str(path), parser)
        for t in tree.iter(XS + "simpleType"):
            if not t.get("name"):
                continue
            rows = []
            for e in t.iter(XS + "enumeration"):
                doc = e.find(f"{XS}annotation/{XS}documentation")
                rows.append([e.get("value"), " ".join("".join(doc.itertext()).split()) if doc is not None else e.get("value")])
            types[t.get("name")] = rows
        for e in tree.iter(XS + "element"):
            name = e.get("name") or ""
            if "." not in name:
                continue
            kind = e.get("type")
            if not kind:
                ext = e.find(f".//{XS}extension")
                kind = ext.get("base") if ext is not None else None
            elements[name] = kind
    lists = {}
    for name in ENUMS:
        rows = types.get(elements.get(name), [])
        if not rows:
            sys.exit(f"no choices found for {name} ({elements.get(name)})")
        lists[name] = rows
    for name, folder in DEFINED.items():
        data = json.loads((root / f"DefinedLists/{folder}/{folder}.json").read_text("utf-8"))["DefinedList"]
        rows = []
        for c in data["Codes"]["Code"]:
            row = [c["Value"]["Value"], c.get("SuggestedLabel") or c["SourceLabel"]]
            if c.get("Category"):
                row.append(c["Category"])
            rows.append(row)
        lists[name] = rows
    lists["yes_no"] = types["YesNoValues"]
    lists["cardiac_rhythm"] = types[elements["eVitals.03"]]
    # Not a NEMSIS list: what the crew saw the patient do, offered in the same order every time.
    lists["ability"] = [["yes_alone", "Yes, without help"], ["yes_helped", "Yes, with help"], ["no", "No"], ["not_observed", "Not observed"]]
    lists["signer_employer"] = [["attending_physician", "The attending physician"], ["treating_facility", "The facility treating the patient"], ["ambulance_company", "The ambulance company"], ["other", "Someone else"]]
    body = ",\n".join(f"{json.dumps(k)}:[\n" + ",\n".join(json.dumps(r, ensure_ascii=False) for r in v) + "\n]" for k, v in sorted(lists.items()))
    Path(out).write_text("{\n" + body + "\n}\n", "utf-8")
    print(f"{len(lists)} lists, {sum(map(len, lists.values()))} choices")


if __name__ == "__main__":
    main(*sys.argv[1:3])
