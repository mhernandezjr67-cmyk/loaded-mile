#!/usr/bin/env python3
"""Works made-up cases out a second way and compares.

The days, the interest and the projections here are written from the rules again,
in another language, with scipy for the statistics. Nothing is shared with the
program. Run `audits serve` and then: python3 tools/crosscheck.py [cases] [seed]
"""
import json, math, random, sys, urllib.request
from datetime import date, timedelta
from scipy import stats

URL = "http://127.0.0.1:8340/v1/look"
N = int(sys.argv[1]) if len(sys.argv) > 1 else 2000
R = random.Random(int(sys.argv[2]) if len(sys.argv) > 2 else 1)
RATES = [("2024-04-17", 12.5), ("2024-07-17", 11.875), ("2024-10-18", 12.375), ("2025-04-22", 11.625), ("2025-10-22", 11.125), ("2026-01-20", 11.625), ("2026-04-20", 11.375), ("2026-07-21", 11.875)]
D = timedelta


def ask(case, today):
    q = urllib.request.Request(URL, json.dumps({"today": str(today), "case": case}).encode(), {"Content-Type": "application/json"})
    try:
        return json.load(urllib.request.urlopen(q))
    except urllib.error.HTTPError as e:
        raise SystemExit("refused: %s\n%s" % (e.read().decode(), json.dumps(case)[:1500]))


def half_up(x):
    return math.floor(x + .5)


def lower(parts, conf=.90, normal=False, ratio=False, fpc=True, over=lambda u: u["over"]):
    """(middle, lower limit) in cents, by the textbook."""
    total, var, bits = 0.0, 0.0, []
    for p in parts:
        n, big = len(p["units"]), p["units_in_frame"]
        y = [over(u) for u in p["units"]]
        x = [u["paid"] for u in p["units"]]
        if ratio:
            r = sum(y) / sum(x)
            total += r * p["paid"]
            s2 = sum((b - r * a) ** 2 for a, b in zip(x, y)) / (n - 1)
            v = (p["paid"] / (sum(x) / n)) ** 2 * s2 / n
        else:
            mean = sum(y) / n
            total += big * mean
            v = big ** 2 * sum((b - mean) ** 2 for b in y) / (n - 1) / n
        if fpc:
            v *= (big - n) / big
        var += v
        bits.append((v, n - 1))
    if var == 0:
        return total, total
    df = var ** 2 / sum(v * v / d for v, d in bits)
    q = stats.norm.ppf(conf) if normal else stats.t.ppf(conf, df)
    return total, total - q * math.sqrt(var)


bad, seen = [], {}


def same(what, got, want, near=0):
    seen[what] = seen.get(what, 0) + 1
    ok = abs(got - want) <= near if isinstance(want, (int, float)) and isinstance(got, (int, float)) and not isinstance(want, bool) else got == want
    if not ok:
        bad.append((what, got, want, n))


def due(v, code):
    return next((d["on"] for d in v["due"] if d["code"] == code), None)


def codes(v):
    return {r["code"] for r in v["remarks"]}


def owe(principal, start, rate, moves, today):
    """Interest and balance, going through every day one by one."""
    p, i, all_i, day, k = float(principal), 0, 0, start, 0
    p = int(principal)
    while day <= today:
        k = (day - start).days
        if k and k % 30 == 0:
            add = half_up(max(p, 0) * rate / 1200)
            i += add
            all_i += add
        for on, c in moves:
            if on == day:
                if c > 0:
                    x = min(c, i)
                    i -= x
                    p -= c - x
                else:
                    p -= c
        day += D(1)
    return all_i, p + i


for n in range(N):
    kind = R.choice(["medicare"] * 6 + ["own", "own", "texas"])
    m = R.choice([1, 1, 1, 2, 3]) if kind == "medicare" else 1
    parts, claims, finds = [], [], []
    for g in range(m):
        k = R.randint(12, 60)
        units = []
        for j in range(k):
            paid = R.randint(15000, 90000)
            z = R.random()
            o = paid if z < .35 else paid // 4 if z < .45 else -R.randint(100, 3000) if z > .95 else 0
            units.append({"id": "C%d-%d" % (g, j), "paid": paid, "over": o, "why": R.choice(["no signature", "no need", "miles"]) if o > 0 else ""})
        frame = R.randint(k + 5, 4000)
        parts.append({"name": "part %d" % g if m > 1 else "", "units": units, "units_in_frame": frame, "paid": int(sum(u["paid"] for u in units) / k * frame)})
        for u in units:
            claims.append({"claim_id": u["id"], "paid_cents": u["paid"], "stratum": parts[-1]["name"], "received_on": str(date(2026, 1, 1) + D(R.randint(-2400, 100)))})
            finds.append({"claim_id": u["id"], "outcome": "denied" if u["over"] == u["paid"] else "reduced" if u["over"] > 0 else "allowed", "over_cents": u["over"], "reason": u["why"]})
    start = date(2024, 6, 1) + D(R.randint(0, 900))
    case = {"name": "x", "kind": "outside", "reviewer": "rac", "payer": "medicare", "claims": claims}

    if kind == "own":
        case.update(kind="own", reviewer="")
        ev = [{"type": "found", "on": str(start)}]
        look = R.random() < .7
        s = start + D(R.randint(0, 80))
        e = s + D(R.randint(1, 230))
        done = R.random() < .7
        today = e + D(3) if done else s + D(R.randint(0, 200))
        if look:
            ev.append({"type": "look_started", "on": str(s)})
            if done:
                ev.append({"type": "look_ended", "on": str(e)})
        ev.append({"type": "results", "on": str(min(today, e)), "findings": finds})
        case["events"] = sorted(ev, key=lambda x: x["on"])
        v = ask(case, today)
        cap = start + D(180)
        if look and s < start + D(60):
            end = min(e, cap) if done else cap
            want = max(start + D(60), end + D(60) - (s - start)) if end > s else start + D(60)
        else:
            want = start + D(60)
        same("day to give money back", v["own"]["return_by"], str(want))
        try:
            old = start.replace(year=start.year - 6)
        except ValueError:
            old = date(start.year - 6, 3, 1)
        same("money within six years", v["own"]["over_cents"], sum(u["over"] for u, c in zip(parts[0]["units"], claims) if c["received_on"] >= str(old)))
        continue

    if kind == "texas":
        case.update(reviewer="tx_oig_audit", payer="texas_medicaid")
        got = start + D(R.randint(0, 9))
        amount = max(100, sum(max(0, u["over"]) for u in parts[0]["units"]))
        case["events"] = [{"type": "results", "on": str(start - D(60)), "findings": finds}, {"type": "demanded", "on": str(start), "received_on": str(got), "cents": amount}]
        v = ask(case, got)
        same("Texas appeal day", due(v, "appeal_first"), str(got + D(15)))
        same("Texas day to pay", due(v, "pay"), str(got + D(60)))
        same("no interest in Texas", v["money"]["interest_cents"], 0)
        continue

    # A demand, projected in one of several ways, right or wrong.
    way = R.choice(["right", "right", "middle", "two-sided", "normal", "ratio", "no-fpc", "no-under", "nothing"])
    mid, low = lower(parts)
    under = any(u["over"] < 0 for p in parts for u in p["units"])
    stated = {"right": low, "middle": mid, "two-sided": lower(parts, .95)[1], "normal": lower(parts, normal=True)[1], "ratio": lower(parts, ratio=True)[1], "no-fpc": lower(parts, fpc=False)[1],
              "no-under": lower(parts, over=lambda u: max(0, u["over"]))[1], "nothing": mid * 1.37 + 1234}[way]
    stated = half_up(stated)
    if stated < 5000 or low < 5000:
        continue
    total_paid = sum(p["paid"] for p in parts)
    sm = {"strata": [{"name": p["name"], "units": p["units_in_frame"], "paid_cents": p["paid"]} for p in parts], "given": ["frame", "random_numbers", "method", "worksheet", "findings"]}
    ev = [{"type": "results", "on": str(start - D(10)), "findings": finds}, {"type": "demanded", "on": str(start), "cents": stated, "sample": sm}]
    rate = [r for d, r in RATES if d <= str(start)][-1]
    moves, principal = [], stated
    t = start
    a1 = d1 = a2 = d2 = None
    if R.random() < .6:
        a1 = start + D(R.randint(3, 115))
        ev.append({"type": "appealed", "on": str(a1), "level": "redetermination"})
        if R.random() < .7:
            d1 = a1 + D(R.randint(20, 90))
            out = R.choice(["upheld", "partly", "reversed", "dismissed"])
            x = {"type": "decided", "on": str(d1), "level": "redetermination", "outcome": out}
            rev = d1
            if out == "partly":
                principal = R.randint(1000, stated)
                rev = d1 + D(R.randint(0, 20))
                x.update(cents=principal, revised_on=str(rev))
            if out == "reversed":
                principal = 0
            ev.append(x)
            if out in ("upheld", "partly") and R.random() < .6:
                a2 = d1 + D(R.randint(1, 170))
                ev.append({"type": "appealed", "on": str(a2), "level": "reconsideration"})
                if R.random() < .6:
                    d2 = a2 + D(R.randint(20, 90))
                    ev.append({"type": "decided", "on": str(d2), "level": "reconsideration", "outcome": "upheld"})
    for _ in range(R.randint(0, 3)):
        on = start + D(R.randint(1, 200))
        c = R.randint(500, max(501, stated // 2))
        ev.append({"type": R.choice(["paid", "recouped"]), "on": str(on), "cents": c})
        moves.append((on, c))
    last = max(date.fromisoformat(x["on"]) for x in ev)
    today = last + D(R.randint(0, 60))
    order = {"results": 0, "demanded": 1}
    ev.sort(key=lambda x: (x["on"], order.get(x["type"], 2)))
    case["events"] = ev
    v = ask(case, today)
    k = v["check"]
    same("middle estimate", k["first"]["point_cents"], half_up(mid), 1)
    same("lower limit", k["first"]["lower_cents"], half_up(low), 1)
    s = codes(v)
    near = max(100, stated // 10000)
    if way == "nothing":
        same("an amount from nowhere is pointed out", "can_not_repeat" in s, True)
    elif way == "middle":
        same("the middle estimate is pointed out", "middle_estimate" in s, True)
    elif way == "right" or abs(stated - low) <= near:
        same("a right demand is left alone", "arithmetic_holds" in s, True)
    elif way == "no-under":
        same("underpaid claims left out are pointed out", bool(s & {"underpaid_left_out", "other_method"}), True)
    else:
        same("another way of working is named", bool(s & {"other_method", "other_method_lower"}), True)
    same("above all that was paid", "above_all_paid" in s, stated > total_paid)
    same("papers are not asked for twice", "ask_for_papers" in s, False)

    # What winning one claim, and one reason, takes off, for a demand by the usual method.
    if way == "right" and k["claims"] and not (d1 and out == "reversed"):
        w = R.choice(k["claims"])
        less = lower(parts, over=lambda u: 0 if u["id"] == w["claim_id"] else u["over"])[1]
        same("what a won claim takes off", w["off_cents"], half_up(max(0, low)) - half_up(max(0, less)), 2)
        w = R.choice(k["reasons"])
        less = lower(parts, over=lambda u: 0 if u["over"] > 0 and u["why"] == w["reason"] else u["over"])[1]
        same("what a reason won takes off", w["off_cents"], half_up(max(0, low)) - half_up(max(0, less)), 2)

    i, bal = owe(principal, start, rate, moves, today)
    same("interest", v["money"]["interest_cents"], i)
    same("balance", v["money"]["balance_cents"], bal)
    same("last day for the first appeal", due(v, "redetermination"), str(start + D(125)))
    same("day that stops the taking", due(v, "stop_first"), str(start + D(29)))
    if d1 and out in ("upheld", "partly"):
        same("last day for the second appeal", due(v, "reconsideration"), str(d1 + D(185)))
        same("second day that stops the taking", due(v, "stop_second"), str(rev + D(59)))
    if d2:
        same("last day for a judge", due(v, "alj_hearing"), str(d2 + D(65)))

    # May they take money today? Walk the days.
    if bal <= 0:
        want = "nothing"
    else:
        free = start + D(40)
        stop = False
        if a1 and today >= a1:
            stop = True
        if d1 and today >= d1:
            stop, free = False, {"dismissed": d1}.get(out, rev + D(60))
        if a2 and today >= a2:
            stop = True
        if d2 and today >= d2:
            stop, free = False, d2
        want = "stopped" if stop else "may" if today >= free else "not_yet"
    same("whether money may be taken", v["taking"]["state"], want)

for what in sorted(seen):
    print("%6d  %s" % (seen[what], what))
print("%d answers compared, %d differ" % (sum(seen.values()), len(bad)))
for b in bad[:20]:
    print("  ", b)
sys.exit(bool(bad))
