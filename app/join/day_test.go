package join

import (
	"strings"
	"testing"

	"loadedmile/demo/payments/edi835"
)

const oneDay = "ISA*00*          *00*          *ZZ*TX             *ZZ*LM             *260320*0900*^*00501*000000001*0*T*:~GS*HP*TX*LM*20260320*0900*1*X*005010X221A1~ST*835*0001~BPR*I*300*C*ACH~TRN*1*T1*1~LX*1~" +
	"%s" +
	"CLP*OTHER*1*50*50*0*MC*P9~NM1*QC*1*ELSE*WHO****MI*M9~SVC*HC:A0428:RH*50*50**1~SE*%d*0001~GE*1*1~IEA*1*000000001~"

var day1 = map[string][]dayLine{"DAY": {{"C1", 1, "A0428", "RJ", 20000}, {"C1", 2, "A0425", "RJ", 5000}, {"C2", 1, "A0428", "JR", 20000}, {"C2", 2, "A0425", "JR", 6000}}}

func apart(claim string) (string, []*edi835.Claim) {
	body := string(splitDays([]byte(strings.Replace(strings.Replace(oneDay, "%s", claim, 1), "%d", "99", 1)), day1))
	p := edi835.Parse(body)
	return body, p.Transactions[0].Claims
}

func TestADayTakenApart(t *testing.T) {
	head := "NM1*QC*1*SAMPLE*PAT****MI*M1~REF*EA*7~"
	lines := "SVC*HC:A0428:RJ*200*120**1~DTM*472*20260301~CAS*CO*45*80~REF*6R*DAY-1~SVC*HC:A0425:RJ*50*30**5~CAS*CO*45*20~REF*6R*DAY-2~" +
		"SVC*HC:A0428:JR*200*0**1~CAS*CO*50*200~REF*6R*DAY-3~SVC*HC:A0425:JR*60*40**6~CAS*CO*45*15~CAS*PR*2*5~REF*6R*DAY-4~"
	body, got := apart("CLP*DAY*1*510*190*5*MC*P1~" + head + lines)
	if len(got) != 3 || got[0].ID != "C1" || got[1].ID != "C2" || got[2].ID != "OTHER" {
		t.Fatalf("%s", body)
	}
	if got[0].Paid != 15000 || got[1].Paid != 4000 || got[0].PayerControl != "P1" || got[1].PayerControl != "P1" || got[1].MemberID != "M1" {
		t.Errorf("%s", body)
	}
	if !strings.Contains(body, "CLP*C1*1*250*150*0*MC*P1~") || !strings.Contains(body, "CLP*C2*1*260*40*5*MC*P1~") || !strings.Contains(body, "REF*6R*C2-2~") {
		t.Errorf("%s", body)
	}
	if n := strings.Count(body[strings.Index(body, "ST*"):strings.Index(body, "~SE*")], "~") + 2; !strings.Contains(body, "SE*"+plain(int64(n)*100)+"*0001~") {
		t.Errorf("the count of segments is not %d: %s", n, body)
	}

	// The payer left our line numbers out, and the lines say enough by themselves.
	bare := strings.NewReplacer("REF*6R*DAY-1~", "", "REF*6R*DAY-2~", "", "REF*6R*DAY-3~", "", "REF*6R*DAY-4~", "").Replace(lines)
	if _, got = apart("CLP*DAY*1*510*190*5*MC*P1~" + head + bare); len(got) != 3 || got[0].Paid != 15000 || got[1].Paid != 4000 {
		t.Errorf("without line numbers: %+v", got)
	}

	// Taken back: every amount is below zero.
	back := "SVC*HC:A0428:RJ*-200*-120**1~CAS*CO*45*-80~REF*6R*DAY-1~SVC*HC:A0425:JR*-60*-40**6~CAS*CO*45*-20~REF*6R*DAY-4~"
	if body, got = apart("CLP*DAY*22*-260*-160**MC*P1~" + head + back); len(got) != 3 || got[0].Paid != -12000 || got[1].Paid != -4000 || !strings.Contains(body, "CLP*C2*22*-60*-40**MC*P1~") {
		t.Errorf("%s", body)
	}

	// Denied as a whole for one reason: each ride was denied its own charge.
	if body, got = apart("CLP*DAY*4*510*0*0*MC*P1~CAS*CO*50*510~" + head); len(got) != 3 || !strings.Contains(body, "CAS*CO*50*250~") || !strings.Contains(body, "CAS*CO*50*260~") {
		t.Errorf("%s", body)
	}
}

// What cannot be taken apart without guessing stays whole, so a person gets it.
func TestADayThatStaysWhole(t *testing.T) {
	head := "NM1*QC*1*SAMPLE*PAT****MI*M1~"
	for name, x := range map[string]string{
		"money for the whole claim and no lines": "CLP*DAY*1*510*190*0*MC*P1~" + head,
		"two reasons for the whole claim":        "CLP*DAY*4*510*0*0*MC*P1~CAS*CO*50*400*1*45*110~" + head,
		"the lines do not add up to the claim":   "CLP*DAY*1*510*190*0*MC*P1~" + head + "SVC*HC:A0428:RJ*200*120**1~REF*6R*DAY-1~",
		"a line we never sent":                   "CLP*DAY*1*510*190*0*MC*P1~" + head + "SVC*HC:A0433:RJ*200*190**1~",
		"an amount nobody can read":              "CLP*DAY*1*510*1x0*0*MC*P1~" + head + "SVC*HC:A0428:RJ*200*1x0**1~REF*6R*DAY-1~",
	} {
		if _, got := apart(x); len(got) != 2 || got[0].ID != "DAY" {
			t.Errorf("%s: %d claims, the first is %s", name, len(got), got[0].ID)
		}
	}
	for _, s := range []string{"", "ISA", "not a payment file at all", strings.Repeat("ISA*", 40)} {
		splitDays([]byte(s), day1) // must not break
	}
}
