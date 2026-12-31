package pretend

import "strings"

// Claim is one claim a made-up payer holds, and what it says about it.
type Claim struct {
	Payer, Member, Number, Day string   // Number is our claim number; the payer may have lost it
	PayerNo, Charge            string   // Charge as X12 writes it
	States                     []string // STC segments without "STC*"
	Hide                       bool     // the answer does not show our number
}

func (h *House) status(q string) (string, string) {
	at := parts(q)
	payer, trace := at("NM1PR", 9), at("TRN", 2)
	member, number, day := at("NM1IL", 9), at("REFEJ", 2), at("DTP472", 3)
	body := []string{"ST*277*0001*005010X212", "BHT*0010*08*X" + trace + "*20261230*0900*DG", "HL*1**20*1", "NM1*PR*2*SAMPLE PAYER*****PI*" + payer, "HL*2*1*21*1", "NM1*41*2*" + at("NM141", 3) + "*****46*" + at("NM141", 9),
		"HL*3*2*19*1", "NM1*1P*2*" + at("NM11P", 3) + "*****XX*" + at("NM11P", 9), "HL*4*3*22*0", "NM1*IL*1*" + at("NM1IL", 3) + "*" + at("NM1IL", 4) + "****MI*" + member}
	found, lost := []Claim{}, true
	for _, c := range h.Claims {
		if c.Payer == payer && c.Member == member && strings.ReplaceAll(c.Day, "-", "") == day {
			found = append(found, c)
			lost = lost && c.Number != number
		}
	}
	if lost { // the X12 guide lets a payer say "not found" and then show what it found another way
		body = append(body, "TRN*2*"+trace, "STC*A4:35*20261230", "REF*EJ*"+number)
	}
	for _, c := range found {
		body = append(body, "TRN*2*"+trace)
		for _, s := range c.States {
			body = append(body, "STC*"+s)
		}
		body = append(body, "REF*1K*"+c.PayerNo)
		if !c.Hide {
			body = append(body, "REF*EJ*"+c.Number)
		}
		body = append(body, "DTP*472*D8*"+day, "SVC*HC:A0429:RH*1150*0****1", "STC*P1:20*20261220", "DTP*472*D8*"+day)
	}
	return seal(q, "HN", "005010X212", body), payer
}

// Claims are the made-up claims of the sample payers.
func Claims() []Claim {
	mk := func(n, payerNo string, states ...string) Claim {
		return Claim{Payer: "COM01", Member: "MH5510", Number: n, Day: "2026-10-20", PayerNo: payerNo, Charge: "1299.6", States: states}
	}
	return []Claim{
		mk("LM00001", "ICN1", "P1:20*20261220**1299.6"),
	}
}
