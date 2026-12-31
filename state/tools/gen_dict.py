#!/usr/bin/env python3
"""Turns the public NEMSIS schemas and code lists into the files in nemsis/data.

    python3 -I tools/gen_dict.py NEMSIS_DIR CENSUS_DIR

NEMSIS_DIR is the public package at the version below (see tools/fetch_nemsis.sh).
CENSUS_DIR holds national_county2020.txt and national_place2020.txt from
https://www2.census.gov/geo/docs/reference/codes2020/ (public domain).
"""
import gzip
import json
import re
import sys
import xml.etree.ElementTree as T
from pathlib import Path

VERSION = "3.5.1.251001CP2"
X = "{http://www.w3.org/2001/XMLSchema}"
root, census = Path(sys.argv[1]), Path(sys.argv[2])
xsds = root / "XSDs/NEMSIS_XSDs"
out = Path(__file__).resolve().parent.parent / "nemsis/data"
out.mkdir(parents=True, exist_ok=True)

simple, complex_ = {}, {}
for f in sorted(xsds.glob("*.xsd")):
    r = T.parse(f).getroot()
    for s in r.findall(X + "simpleType"):
        simple[s.get("name")] = s
    for c in r.findall(X + "complexType"):
        complex_[c.get("name")] = c

used = {}


def words(e, tag):
    x = e.find(f"./{X}annotation/{X}documentation/{{*}}nemsisTacDoc/{{*}}{tag}")
    if x is None or not x.text:
        return ""
    t = re.sub(r"<[^>]+>", " ", x.text)
    return re.sub(r"\s+", " ", t).strip()


def said(e):
    x = e.find(f"./{X}annotation/{X}documentation")
    return re.sub(r"\s+", " ", (x.text or "")).strip() if x is not None else ""


def rules(r):
    """The limits of one restriction, in the few kinds these schemas use."""
    t = {"base": r.get("base")}
    for c in r:
        k, v = c.tag.replace(X, ""), c.get("value")
        if k == "annotation":
            continue
        if k == "enumeration":
            t.setdefault("codes", []).append([v, said(c)])
        elif k == "pattern":
            t.setdefault("patterns", []).append(v)
        elif k in ("length", "minLength", "maxLength", "totalDigits", "fractionDigits"):
            t[k] = int(v)
        elif k in ("minInclusive", "maxInclusive"):
            t[k] = v
        else:
            raise SystemExit(f"a limit this program does not know: {k}")
    return t


def codes_of(name):
    s = simple[name]
    u = s.find(X + "union")
    if u is not None:
        return [c for m in u.get("memberTypes").split() for c in codes_of(m)]
    r = rules(s.find(X + "restriction"))
    if "codes" not in r:
        raise SystemExit(f"{name} is not a list of codes")
    return r["codes"]


def need(name):
    """Notes a type that is used and gives its name."""
    if name.startswith("xs:"):
        return name
    if name not in used:
        s = simple[name]
        r = s.find(X + "restriction")
        if r is None:
            used[name] = {"base": "xs:string", "codes": codes_of(name)}
        else:
            used[name] = rules(r)
            if not used[name]["base"].startswith("xs:"):
                raise SystemExit(f"{name} is built on another type")
    return name


def attribute(a):
    name, d = a.get("name"), {"name": a.get("name")}
    if a.get("use") == "required":
        d["required"] = True
    if a.get("type"):
        d["type"] = need(a.get("type"))
    else:
        d["codes"] = [c for u in a.iter(X + "union") for m in u.get("memberTypes").split() for c in codes_of(m)]
        if not d["codes"]:
            raise SystemExit(f"attribute {name} has no type")
    return d


def element(e):
    d = {"name": e.get("name"), "min": int(e.get("minOccurs", 1)), "max": -1 if e.get("maxOccurs") == "unbounded" else int(e.get("maxOccurs", 1))}
    for k, tag in (("title", "name"), ("means", "definition"), ("note", "comment"), ("usage", "usage")):
        v = words(e, tag)
        if v:
            d[k] = v
    if words(e, "national") == "Yes":
        d["national"] = True
    if words(e, "state") == "Yes":
        d["state"] = True
    if words(e, "deprecated") == "Yes":
        d["deprecated"] = True
    if e.get("nillable") == "true":
        d["nillable"] = True
    t = e.get("type")
    if t and t in complex_:
        body(complex_[t], d)
    elif t:
        d["type"] = need(t)
    else:
        body(e.find(X + "complexType"), d)
    return d


def body(c, d):
    for x in c:
        k = x.tag.replace(X, "")
        if k == "sequence":
            if x.get("minOccurs", "1") != "1" or x.get("maxOccurs", "1") != "1":
                raise SystemExit(f"{d['name']}: a sequence that repeats")
            for e in x:
                if e.tag == X + "annotation":
                    continue
                if e.tag != X + "element":
                    raise SystemExit(f"{d['name']}: {e.tag} in a sequence")
                d.setdefault("kids", []).append(element(e))
        elif k == "attribute":
            d.setdefault("attributes", []).append(attribute(x))
        elif k == "simpleContent":
            ext = x.find(X + "extension")
            d["type"] = need(ext.get("base"))
            for a in ext.findall(X + "attribute"):
                d.setdefault("attributes", []).append(attribute(a))
        elif k != "annotation":
            raise SystemExit(f"{d['name']}: {k}")


def dataset(name):
    r = T.parse(xsds / f"{name}_v3.xsd").getroot()
    return element(next(e for e in r.findall(X + "element") if e.get("name") == name))


def save(name, what, zipped=False):
    b = json.dumps(what, ensure_ascii=False, separators=(",", ":") if zipped else (",", ":"), sort_keys=False).encode()
    if zipped:
        with open(out / name, "wb") as f, gzip.GzipFile(fileobj=f, mode="wb", mtime=0, filename="") as z:
            z.write(b)
    else:
        (out / name).write_bytes(b + b"\n")
    print(name, len(b))


dem, ems, state = dataset("DEMDataSet"), dataset("EMSDataSet"), dataset("StateDataSet")
need("NV"), need("PN")
types = dict(sorted(used.items()))
# Names of every field in a care report too, so a state's messages can be read.
names = {}


def walk(n):
    if "title" in n:
        names[n["name"]] = n["title"]
    for k in n.get("kids", []):
        walk(k)


for n in (ems, dem, state):
    walk(n)


def bare(n):
    """A care report's fields are only checked here, never shown, so their help texts stay out."""
    for k in ("title", "means", "note"):
        n.pop(k, None)
    for k in n.get("kids", []):
        bare(k)


bare(ems)

lists = {}
for f in sorted((root / "DefinedLists").glob("*/*.json")):
    d = json.loads(f.read_text(encoding="utf-8-sig"))["DefinedList"]
    t = d["Header"]["NemsisTypes"]["NemsisType"]
    if f.stem in ("Medication", "Procedure"):
        lists[f.stem] = {"date": d["date"], "codes": [[c["Value"]["Value"], c.get("SuggestedLabel") or c["SourceLabel"], c.get("Category", ""), c["Value"].get("CodeType", "")] for c in d["Codes"]["Code"]]}

save("nemsis.json.gz", {"version": VERSION, "dem": dem, "ems": ems, "state": state, "types": types, "names": dict(sorted(names.items())), "lists": lists}, True)

states, counties, cities = {}, {}, []
for line in (census / "national_county2020.txt").read_text(encoding="utf-8").splitlines()[1:]:
    p = line.split("|")
    states[p[1]] = p[0]
    counties[p[1] + p[2]] = p[4]
for line in (census / "national_place2020.txt").read_text(encoding="utf-8").splitlines()[1:]:
    p = line.split("|")
    cities.append([str(int(p[3])), re.sub(r" (CDP|city|town|village|borough|municipality|zona urbana|comunidad)$", "", p[4]), p[1], p[8]])
save("places.json.gz", {"states": states, "counties": counties, "cities": cities}, True)

count = lambda n: (0 if "kids" in n else 1) + sum(count(k) for k in n.get("kids", []))
print("DEM fields", count(dem), "EMS fields", count(ems), "state fields", count(state), "types", len(types), {k: len(v["codes"]) for k, v in lists.items()}, "names", len(names), "counties", len(counties), "cities", len(cities))
