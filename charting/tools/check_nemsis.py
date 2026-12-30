#!/usr/bin/env python3
"""Checks EMSDataSet files against the public NEMSIS files.

    python3 -I check_nemsis.py [--nemsis DIR] [--rules EXTRA.sch] [--json] FILE...
    python3 -I check_nemsis.py [--nemsis DIR] --self-test

Two checks, both with the official files at the version in fetch_nemsis.sh:
  1. structure: the XML schemas (XSD)
  2. business rules: the national Schematron file, run the way the NEMSIS
     development kit runs it, plus any extra rule files (a state's, say)

--self-test proves the checker can tell good from bad: the official
pre-testing files that should pass must pass, and the two that should fail
must fail for the right reason.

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


class Checker:
    def __init__(self, root, extra=()):
        self.root = Path(root).resolve()
        if not (self.root / "XSDs/NEMSIS_XSDs/EMSDataSet_v3.xsd").is_file():
            print(f"No NEMSIS files in {self.root}. Run tools/fetch_nemsis.sh first.", file=sys.stderr)
            sys.exit(2)
        self.parser = etree.XMLParser(resolve_entities=False, no_network=True)
        self.xsd = etree.XMLSchema(etree.parse(str(self.root / "XSDs/NEMSIS_XSDs/EMSDataSet_v3.xsd"), self.parser))
        self.temp = tempfile.TemporaryDirectory(prefix="nemsis-rules-")
        self.proc = PySaxonProcessor(license=False)
        self.xslt = self.proc.new_xslt30_processor()
        self.rules = [("national", self._compile(self.root / "Schematron/rules/EMSDataSet.sch"))]
        for path in extra:
            self.rules.append((Path(path).name, self._compile(Path(path).resolve())))

    def _compile(self, sch):
        """Turns a rule file into a stylesheet with the three official steps."""
        steps = ["iso_dsdl_include.xsl", "iso_abstract_expand.xsl", "iso_svrl_for_xslt2.xsl"]
        kit = self.root / KIT
        work = Path(tempfile.mkdtemp(dir=self.temp.name))
        src = sch
        for n, step in enumerate(steps):
            exe = self.xslt.compile_stylesheet(stylesheet_file=str(kit / step))
            if step.startswith("iso_svrl"):
                exe.set_parameter("allow-foreign", self.proc.make_string_value("true"))
            out = work / f"step{n}.xml"
            exe.transform_to_file(source_file=str(src), output_file=str(out))
            src = out
        return self.xslt.compile_stylesheet(stylesheet_file=str(src))

    def check(self, path):
        path = Path(path).resolve()
        report = {"file": path.name, "passed": False, "structure_errors": [], "rule_errors": [], "rule_warnings": [], "rules_applied": {}}
        try:
            doc = etree.parse(str(path), self.parser)
        except etree.XMLSyntaxError as e:
            report["structure_errors"].append({"line": e.lineno, "message": str(e)})
            return report
        if not self.xsd.validate(doc):
            for e in self.xsd.error_log:
                report["structure_errors"].append({"line": e.line, "message": e.message.replace("{http://www.nemsis.org}", "")})
        for name, exe in self.rules:
            text = exe.transform_to_string(source_file=str(path))
            if text is None:
                print(f"The {name} rules did not run on {path.name}: {exe.error_message}", file=sys.stderr)
                sys.exit(2)
            result = etree.fromstring(text.encode("utf-8"), self.parser)
            fired = len(result.findall(f"{SVRL}fired-rule"))
            report["rules_applied"][name] = fired
            # Every report has facts the national rules look at. None applied means the check is broken.
            if not fired and name == "national":
                print(f"The {name} rules ran on {path.name} but none applied.", file=sys.stderr)
                sys.exit(2)
            for tag in ("failed-assert", "successful-report"):
                for f in result.iter(SVRL + tag):
                    role = (f.get("role") or "[ERROR]").strip("[]").upper()
                    item = {"rules": name, "rule_id": f.get("id"), "message": " ".join("".join(f.find(SVRL + "text").itertext()).split())}
                    report["rule_warnings" if role == "WARNING" else "rule_errors"].append(item)
        report["passed"] = not report["structure_errors"] and not report["rule_errors"]
        return report


def show(r):
    print(f"{'pass' if r['passed'] else 'FAIL'}  {r['file']}  ({len(r['structure_errors'])} structure errors, {len(r['rule_errors'])} rule errors, {len(r['rule_warnings'])} rule warnings; rules applied: {', '.join(f'{k} {v}' for k, v in r['rules_applied'].items()) or 'none'})")
    for e in r["structure_errors"]:
        print(f"      structure, line {e['line']}: {e['message']}")
    for kind in ("rule_errors", "rule_warnings"):
        for e in r[kind]:
            print(f"      {kind[5:-1]}, {e['rules']}: {e['message']}")


def self_test(c):
    pre = c.root / "Compliance/Pre-Testing/xml"
    ok = True
    good = sorted((pre / "national").glob("*EMS*.xml")) + sorted((pre / "full").glob("*EMS*.xml"))
    for f in good:
        r = c.check(f)
        ok &= r["passed"]
        print(("ok    " if r["passed"] else "WRONG ") + f"official file that should pass: {f.parent.name}/{f.name}")
        if not r["passed"]:
            show(r)
    r = c.check(pre / "fail/2026-EMS-FailXsd.xml")
    right = bool(r["structure_errors"])
    print(("ok    " if right else "WRONG ") + "official file with a structure error is caught")
    ok &= right
    r = c.check(pre / "fail/2026-EMS-FailSchematron_v351.xml")
    right = not r["structure_errors"] and bool(r["rule_errors"])
    print(("ok    " if right else "WRONG ") + "official file with a rule error is caught")
    ok &= right
    return ok and len(good) == 10


def main():
    a = argparse.ArgumentParser()
    a.add_argument("--nemsis", default=str(HERE / "nemsis-files"))
    a.add_argument("--rules", action="append", default=[])
    a.add_argument("--json", action="store_true")
    a.add_argument("--self-test", action="store_true")
    a.add_argument("files", nargs="*")
    o = a.parse_args()
    if not o.files and not o.self_test:
        a.error("name at least one file")
    c = Checker(o.nemsis, o.rules)
    if o.self_test:
        sys.exit(0 if self_test(c) else 1)
    reports = [c.check(f) for f in o.files]
    if o.json:
        print(json.dumps(reports, indent=2))
    else:
        for r in reports:
            show(r)
    sys.exit(0 if all(r["passed"] for r in reports) else 1)


if __name__ == "__main__":
    main()
