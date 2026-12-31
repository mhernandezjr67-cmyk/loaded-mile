#!/usr/bin/env python3
"""Reads the official NEMSIS schemas and writes the code lists intake uses.

  git clone --depth 1 --branch 3.5.1.251001CP2 https://git.nemsis.org/scm/nep/nemsis_public.git n351
  git clone --depth 1 --branch 3.4.0.200910CP2 https://git.nemsis.org/scm/nep/nemsis_public.git n340
  python3 -I gen_codes.py n351 n340 > ../nemsis/codes.json
"""
import csv, glob, json, sys
import xml.etree.ElementTree as ET

X = "{http://www.w3.org/2001/XMLSchema}"
WANT = """dAgency.09 dPersonnel.24 dPersonnel.31 dPersonnel.38 dFacility.01 eCrew.02 eCrew.03 eDisposition.12 eDisposition.13 eDisposition.14
eDisposition.15 eDisposition.16 eDisposition.17 eDisposition.18 eDisposition.19 eDisposition.20 eDisposition.21 eDisposition.22 eDisposition.27
eDisposition.28 eDisposition.29 eDisposition.30 eDisposition.32 eMedications.02 eMedications.04 eMedications.06 eMedications.07 eOther.12
eOther.13 eOther.14 eOther.15 ePatient.08 ePatient.13 ePatient.16 ePatient.25 ePayment.01 ePayment.02 ePayment.04 ePayment.05 ePayment.08
ePayment.11 ePayment.22 ePayment.32 ePayment.40 ePayment.41 ePayment.42 ePayment.44 ePayment.45 ePayment.46 ePayment.47 ePayment.48
ePayment.50 ePayment.51 ePayment.52 ePayment.55 ePayment.57 eProcedures.02 eProcedures.06 eResponse.05 eResponse.07 eResponse.15 eResponse.23
eResponse.24 eScene.08 eSituation.02 eSituation.07 eSituation.08 eSituation.13 eVitals.26 eExam.19 eExam.20 eDispatch.01 eArrest.01 eArrest.03 eArrest.16 eArrest.18""".split()


def lists(root):
    types, elements = {}, {}
    for f in glob.glob(root + "/XSDs/NEMSIS_XSDs/*.xsd"):
        t = ET.parse(f).getroot()
        for s in t.iter(X + "simpleType"):
            if s.get("name"):
                types[s.get("name")] = s
        for e in t.iter(X + "element"):
            if e.get("name"):
                elements.setdefault(e.get("name"), []).append(e)

    def enum(s, seen):
        out = {}
        r = s.find(X + "restriction")
        if r is not None:
            for v in r.findall(X + "enumeration"):
                d = v.find(f"{X}annotation/{X}documentation")
                out[v.get("value")] = " ".join((d.text or "").split()) if d is not None else ""
            b = (r.get("base") or "").split(":")[-1]
            if not out and b in types and b not in seen:
                out = enum(types[b], seen | {b})
        u = s.find(X + "union")
        if u is not None:
            for m in (u.get("memberTypes") or "").split():
                m = m.split(":")[-1]
                if m in types and m not in seen:
                    out.update(enum(types[m], seen | {m}))
        return out

    got = {}
    for n in WANT:
        for e in elements.get(n, []):
            names = [e.get("type")] + [b.get("base") for b in e.iter(X + "extension")]
            for t in names:
                t = (t or "").split(":")[-1]
                if t in types:
                    got.setdefault(n, {}).update(enum(types[t], {t}))
    titles = {}
    for n, es in elements.items():
        if "." in n and n[0] in "ed":
            for e in es:
                d = e.find(f"{X}annotation/{X}documentation/nemsisTacDoc/name")
                if d is None:
                    d = next((x for x in e.iter() if x.tag.split('}')[-1] == "name" and x.text), None)
                if d is not None and d.text:
                    titles[n] = " ".join(d.text.split())
    return got, titles


codes, titles = {}, {}
for root in reversed(sys.argv[1:]):  # the newest version has the last word
    c, t = lists(root)
    for n, m in c.items():
        codes.setdefault(n, {}).update(m)
    titles.update(t)
# The names of procedures (SNOMED) and medicines (RxNorm) on the project's own short lists.
for element, name in (("eProcedures.03", "Procedure"), ("eMedications.03", "Medication")):
    with open(f"{sys.argv[1]}/DefinedLists/{name}/{name}.csv", newline="", encoding="utf-8-sig") as f:
        codes[element] = {r["Value"]: r["SuggestedLabel"] or r["SourceLabel"] for r in csv.DictReader(f)}
json.dump({"codes": codes, "titles": {k: titles[k] for k in sorted(titles) if k.split(".")[0] in ("eRecord", "eResponse", "eDispatch", "eCrew", "eTimes", "ePatient", "ePayment", "eScene", "eSituation", "eDisposition", "eOther", "eProcedures", "eMedications", "eVitals", "eExam", "eNarrative", "eArrest", "eInjury")}}, sys.stdout, indent=1, ensure_ascii=False, sort_keys=True)
