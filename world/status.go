package world

import (
	"fmt"
	"strings"
)

// Status answers one 276 (what became of a claim?) with a 277, from the payer's
// own books. A payer looks for our claim number first, then its own.
func (h *House) Status(raw string) (string, error) {
	segs, _, err := segments(raw)
	if err != nil {
		return "", err
	}
	raw = strings.TrimSpace(raw)
	q := inquiry{sep: [4]string{raw[3:4], raw[104:105], raw[105:106], raw[82:83]}}
	kind, claim, theirs, payer := "", "", "", ""
	for _, s := range segs {
		switch s[0] {
		case "ISA":
			q.sender, q.receiver, q.control = strings.TrimSpace(at(s, 6)), strings.TrimSpace(at(s, 8)), at(s, 13)
		case "ST":
			kind = at(s, 1)
		case "NM1":
			switch at(s, 1) {
			case "PR":
				payer = at(s, 9)
			case "41":
				q.from = at(s, 9)
			case "1P":
				q.provider, q.npi = at(s, 3), at(s, 9)
			case "IL":
				q.last, q.first, q.member = at(s, 3), at(s, 4), at(s, 9)
			}
		case "TRN":
			q.trace = at(s, 2)
		case "REF":
			switch at(s, 1) {
			case "EJ":
				claim = at(s, 2)
			case "1K":
				theirs = at(s, 2)
			}
		case "DTP":
			if at(s, 1) == "472" {
				q.day = dash(at(s, 3)[:min(8, len(at(s, 3)))])
			}
		}
	}
	p := h.clearing(payer)
	if kind != "276" || q.trace == "" || claim == "" || p == nil {
		return "", fmt.Errorf("this is a %q for payer %q, and it asks about claim %q", kind, payer, claim)
	}
	h.Log["status_questions"]++
	today := compact(h.Day)
	body := []string{"BHT*0010*08*" + q.trace + "*" + today + "*0900*DG", "HL*1**20*1", "NM1*PR*2*" + upper(p.Name) + "*****PI*" + payer, "HL*2*1*21*1", "NM1*41*2*SENDER*****46*" + q.from,
		"HL*3*2*19*1", "NM1*1P*2*" + q.provider + "*****XX*" + q.npi, "HL*4*3*22*0", "NM1*IL*1*" + q.last + "*" + q.first + "****MI*" + q.member, "TRN*2*" + q.trace}
	ac := h.accounts[accountKey(claim, p)]
	if ac == nil && theirs != "" {
		for _, x := range h.order {
			if x.p == p && x.payerNo == theirs {
				ac = x
			}
		}
	}
	if ac == nil || ac.state == "lost" {
		body = append(body, "STC*A4:35*"+today, "REF*EJ*"+claim)
	} else {
		charge := dollars(ac.c.Total)
		switch {
		case ac.answer == nil:
			body = append(body, "STC*P1:20*"+today+"**"+charge+"*0")
		case ac.paidOn == "": // decided, and waiting for the payment run
			body = append(body, "STC*F0:3*"+today+"**"+charge+"*"+dollars(total(ac.answer.lines))+"*"+compact(ac.answered))
		case ac.denial != "":
			body = append(body, "STC*F2:107*"+today+"**"+charge+"*0*"+compact(ac.answered))
		case total(ac.answer.lines) == 0:
			body = append(body, "STC*F1:65*"+today+"**"+charge+"*0*"+compact(ac.answered))
		default:
			body = append(body, "STC*F1:65*"+today+"**"+charge+"*"+dollars(total(ac.answer.lines))+"*"+compact(ac.answered)+"*ACH*"+compact(ac.paidOn)+"*"+ac.trace)
		}
		body = append(body, "REF*1K*"+ac.payerNo, "REF*EJ*"+ac.c.ClaimID)
	}
	body = append(body, "DTP*472*D8*"+compact(q.day))
	return q.wrap("277", "HN", "005010X212", h.Day, body), nil
}
