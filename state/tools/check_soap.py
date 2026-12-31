#!/usr/bin/env python3
"""Checks web service messages with the schema inside the official NEMSIS WSDL.

    python3 -I check_soap.py WSDL FILE...      each file is one whole SOAP message

Prints what is wrong. Exit code: 0 all fit, 1 one does not.
"""
import sys

from lxml import etree

SOAP = "{http://schemas.xmlsoap.org/soap/envelope/}"
parser = etree.XMLParser(resolve_entities=False, no_network=True, huge_tree=True)
wsdl = etree.parse(sys.argv[1], parser)
schema = etree.XMLSchema(etree.fromstring(etree.tostring(wsdl.find(".//{http://www.w3.org/2001/XMLSchema}schema"))))
bad = 0
for f in sys.argv[2:]:
    top = etree.parse(f, parser).getroot()
    body = top.find(SOAP + "Body")
    if top.tag != SOAP + "Envelope" or body is None or len(body) != 1:
        print(f"{f}: not one SOAP 1.1 message")
        bad += 1
        continue
    if not schema.validate(etree.ElementTree(etree.fromstring(etree.tostring(body[0])))):
        bad += 1
        for e in list(schema.error_log)[:5]:
            print(f"{f}: {e.message}")
sys.exit(1 if bad else 0)
