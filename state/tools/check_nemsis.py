#!/usr/bin/env python3
"""Checks NEMSIS 3.5.1 files with the official schemas and national rules.

    python3 -I check_nemsis.py [--nemsis DIR] [--rules EMSDataSet=EXTRA.sch] FILE...
    python3 -I check_nemsis.py [--nemsis DIR] --serve
    python3 -I check_nemsis.py [--nemsis DIR] --self-test

It takes agency files (DEMDataSet), care reports (EMSDataSet) and state files
(StateDataSet). Structure is checked with the XML schemas, business rules with the
Schematron files, compiled by the NEMSIS development kit.

--serve reads one request a line on standard input and answers one line:
    {"id": 1, "file": "/tmp/x.xml", "svrl": true}
    {"id": 1, "report": {...}}      or      {"id": 1, "error": "..."}
--self-test proves it can tell good from bad, with the official test files.

Needs: pip install lxml saxonche
Exit code: 0 all files passed, 1 a file has errors, 2 the check could not run.
"""
import argparse
import json
import sys
import tempfile
from pathlib import Path

try:
    from lxml import etree
    from saxonche import PySaxonProcessor
except ImportError as e:
    print(f"The checker needs lxml and saxonche: {e}", file=sys.stderr)
    sys.exit(2)

HERE = Path(__file__).resolve().parent
SVRL = "{http://purl.oclc.org/dsdl/svrl}"
KIT = "Schematron/DevelopmentKit/Schematron/utilities/iso-schematron-xslt2"
KINDS = ("DEMDataSet", "EMSDataSet", "StateDataSet")


class Broken(Exception):
    """The check itself did not work, so nothing is known about the file."""


class Checker:
    def __init__(self, root, extra=()):
        self.root = Path(root).resolve()
        if not (self.root / "XSDs/NEMSIS_XSDs/EMSDataSet_v3.xsd").is_file():
            raise Broken(f"No NEMSIS files in {self.root}. Run tools/fetch_nemsis.sh first.")
        self.parser = etree.XMLParser(resolve_entities=False, no_network=True, huge_tree=True)
        self.temp = tempfile.TemporaryDirectory(prefix="nemsis-rules-")
        self.proc = PySaxonProcessor(license=False)
        self.xslt = self.proc.new_xslt30_processor()
        self.extra = {}
        for e in extra:
            kind, _, path = e.partition("=")
            if kind not in KINDS or not Path(path).is_file():
                raise Broken(f"{e}: write a kind of file and a rule file, like EMSDataSet=state.sch")
            self.extra.setdefault(kind, []).append(Path(path).resolve())
        self.ready = {}

    def tools(self, kind):
        if kind not in self.ready:
            xsd = etree.XMLSchema(etree.parse(str(self.root / f"XSDs/NEMSIS_XSDs/{kind}_v3.xsd"), self.parser))
            rules = [("national", self._compile(self.root / f"Schematron/rules/{kind}.sch"))]
            rules += [(p.name, self._compile(p)) for p in self.extra.get(kind, [])]
            self.ready[kind] = (xsd, rules)
        return self.ready[kind]

    def _compile(self, sch):
        """Turns a rule file into a stylesheet with the three official steps."""
        work = Path(tempfile.mkdtemp(dir=self.temp.name))
        src = sch
        for n, step in enumerate(["iso_dsdl_include.xsl", "iso_abstract_expand.xsl", "iso_svrl_for_xslt2.xsl"]):
            exe = self.xslt.compile_stylesheet(stylesheet_file=str(self.root / KIT / step))
            if step.startswith("iso_svrl"):
                exe.set_parameter("allow-foreign", self.proc.make_string_value("true"))
            out = work / f"step{n}.xml"
            exe.transform_to_file(source_file=str(src), output_file=str(out))
            src = out
        return self.xslt.compile_stylesheet(stylesheet_file=str(src))

    def check(self, path, svrl=False):
        path = Path(path).resolve()
        report = {"file": path.name, "kind": "", "passed": False, "structure_errors": [], "rule_errors": [], "rule_warnings": [], "rules_applied": {}}
        try:
            doc = etree.parse(str(path), self.parser)
        except etree.XMLSyntaxError as e:
            report["structure_errors"].append({"line": e.lineno, "message": str(e)})
            return report
        kind = etree.QName(doc.getroot()).localname
        if kind not in KINDS:
            report["structure_errors"].append({"line": 1, "message": f"{kind} is not a NEMSIS 3 file"})
            return report
        report["kind"] = kind
        xsd, rules = self.tools(kind)
        if not xsd.validate(doc):
            for e in xsd.error_log:
                report["structure_errors"].append({"line": e.line, "message": e.message.replace("{http://www.nemsis.org}", "")})
            return report  # as the web service guide says, rules are for files with a good structure
        for name, exe in rules:
            text = exe.transform_to_string(source_file=str(path))
            if text is None:
                raise Broken(f"The {name} rules did not run on {path.name}: {exe.error_message}")
            result = etree.fromstring(text.encode("utf-8"), self.parser)
            fired = len(result.findall(f"{SVRL}fired-rule"))
            report["rules_applied"][name] = fired
            # Every file has facts the national rules look at. None applied means the check is broken.
            if not fired and name == "national" and kind != "StateDataSet":
                raise Broken(f"The {name} rules ran on {path.name} but none applied.")
            if svrl:
                report.setdefault("svrl", []).append(etree.tostring(result, encoding="unicode"))
            for tag in ("failed-assert", "successful-report"):
                for f in result.iter(SVRL + tag):
                    role = (f.get("role") or "[ERROR]").strip("[]").upper()
                    item = {"rules": name, "rule_id": f.get("id") or "", "level": role, "message": " ".join("".join(f.find(SVRL + "text").itertext()).split()), "location": f.get("location") or ""}
                    report["rule_warnings" if role == "WARNING" else "rule_errors"].append(item)
        report["passed"] = not report["rule_errors"]
        return report


def show(r):
    print(f"{'pass' if r['passed'] else 'FAIL'}  {r['file']}  ({len(r['structure_errors'])} structure errors, {len(r['rule_errors'])} rule errors, {len(r['rule_warnings'])} rule warnings; rules applied: {', '.join(f'{k} {v}' for k, v in r['rules_applied'].items()) or 'none'})")
    for e in r["structure_errors"]:
        print(f"      structure, line {e['line']}: {e['message']}")
    for kind in ("rule_errors", "rule_warnings"):
        for e in r[kind]:
            print(f"      {kind[5:-1]}, {e['rules']} {e['rule_id']}: {e['message']}")


def self_test(c):
    pre = c.root / "Compliance/Pre-Testing/xml"
    good = sorted((pre / "national").glob("*.xml")) + sorted((pre / "full").glob("*.xml"))
    ok = len(good) == 13

    def say(right, what):
        nonlocal ok
        ok &= right
        print(("ok    " if right else "WRONG ") + what)

    for f in good:
        r = c.check(f)
        say(r["passed"], f"official file that should pass: {f.parent.name}/{f.name}")
        if not r["passed"]:
            show(r)
    for f in sorted((pre / "fail").glob("*.xml")):
        r = c.check(f)
        structure = "FailXsd" in f.name
        say(bool(r["structure_errors"]) if structure else not r["structure_errors"] and bool(r["rule_errors"]), f"official file that should fail its {'structure' if structure else 'rules'}: {f.name}")
    return ok


def serve(c):
    for line in sys.stdin:
        out = {"id": None}
        try:
            q = json.loads(line)
            out["id"] = q.get("id")
            out["report"] = c.check(q["file"], bool(q.get("svrl")))
        except Exception as e:  # one bad request must not end the checker
            out["error"] = f"{type(e).__name__}: {e}"
        sys.stdout.write(json.dumps(out) + "\n")
        sys.stdout.flush()


def main():
    a = argparse.ArgumentParser()
    a.add_argument("--nemsis", default=str(HERE / "nemsis-files"))
    a.add_argument("--rules", action="append", default=[])
    a.add_argument("--json", action="store_true")
    a.add_argument("--serve", action="store_true")
    a.add_argument("--self-test", action="store_true")
    a.add_argument("files", nargs="*")
    o = a.parse_args()
    if not o.files and not o.self_test and not o.serve:
        a.error("name at least one file")
    try:
        c = Checker(o.nemsis, o.rules)
        if o.serve:
            return serve(c)
        if o.self_test:
            sys.exit(0 if self_test(c) else 1)
        reports = [c.check(f) for f in o.files]
    except Broken as e:
        print(e, file=sys.stderr)
        sys.exit(2)
    if o.json:
        print(json.dumps(reports, indent=2))
    else:
        for r in reports:
            show(r)
    sys.exit(0 if all(r["passed"] for r in reports) else 1)


if __name__ == "__main__":
    main()
