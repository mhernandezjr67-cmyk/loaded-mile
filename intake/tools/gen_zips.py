#!/usr/bin/env python3
"""Writes the ZIP list intake uses to name a city, from the npm package "zipcodes"
(8.0.0, BSD license, see ../care/ZIPS-LICENSE).

  npm pack zipcodes@8.0.0 && tar xzf zipcodes-8.0.0.tgz
  python3 -I gen_zips.py package/lib/codes.js ../care/zips.txt.gz
"""
import gzip, json, re, sys

text = open(sys.argv[1], encoding="utf-8").read()
table, _ = json.JSONDecoder().raw_decode(text[text.index("{"):])
lines = [f"{z} {v['state']} {v['city']}\n" for z, v in sorted(table.items()) if re.fullmatch(r"\d{5}", z) and v.get("city") and v.get("state")]
with open(sys.argv[2], "wb") as raw, gzip.GzipFile(fileobj=raw, mode="wb", compresslevel=9, mtime=0, filename="") as f:
    f.write("".join(lines).encode())
print(len(lines), "ZIP codes", file=sys.stderr)
