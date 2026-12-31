package x12

import (
	"strings"
	"testing"
	"time"
)

func question() Question {
	return Question{Envelope: Envelope{Test: true, SenderID: "PRETENDBILL", ReceiverID: "CMS", Control: 7, Now: time.Date(2026, 12, 30, 9, 5, 0, 0, time.UTC), Separators: Separators{Component: "|"}}, PayerName: "Medicare", PayerNumber: "CMS", ProviderName: "Bayline EMS", NPI: "1999999918", Trace: "LMABC", LastName: "Peña~*|", FirstName: "José", MemberID: "0eg4-te5-mk71",
		BirthDate: "1944-07-15", ServiceDate: "2026-12-20", ServiceTypes: []string{"30", "45"}}
}

func TestWrite(t *testing.T) {
	b, err := question().Write()
	if err != nil {
		t.Fatal(err)
	}
	want := "ISA*00*          *00*          *ZZ*PRETENDBILL    *ZZ*CMS            *261230*0905*^*00501*000000007*0*T*|~GS*HS*PRETENDBILL*CMS*20261230*0905*7*X*005010X279A1~" +
		"ST*270*0001*005010X279A1~BHT*0022*13*LMABC*20261230*0905~HL*1**20*1~NM1*PR*2*MEDICARE*****PI*CMS~HL*2*1*21*1~NM1*1P*2*BAYLINE EMS*****XX*1999999918~HL*3*2*22*0~TRN*1*LMABC*9199999991~" +
		"NM1*IL*1*PENA*JOSE****MI*0EG4-TE5-MK71~DMG*D8*19440715~DTP*291*D8*20261220~EQ*30^45~SE*13*0001~GE*1*7~IEA*1*000000007~"
	if string(b) != want {
		t.Errorf("\n got %s\nwant %s", b, want)
	}
	if len(strings.SplitN(string(b), "~", 2)[0]) != 105 {
		t.Error("the ISA is not 105 characters")
	}
	for _, f := range []func(*Question){func(q *Question) { q.LastName = "**" }, func(q *Question) { q.ServiceDate = "20261220" }, func(q *Question) { q.NPI = "1" }, func(q *Question) { q.Control = 0 }, func(q *Question) { q.Separators.Element = "^" }, func(q *Question) { q.SenderID = "" }} {
		q := question()
		f(&q)
		if _, err := q.Write(); err == nil {
			t.Error("wrote a bad question")
		}
	}
}

// Lines as Medicare publishes them in its sample answer.
const medicare = "ISA*00*          *00*          *ZZ*CMS            *ZZ*SUBMITTERID    *261230*0734*^*00501*111111111*0*P*|~GS*HB*CMS*SUBMITTERID*20261230*07340000*1*X*005010X279A1~ST*271*0001*005010X279A1~BHT*0022*11*TRANSA*20261230*07342355~HL*1**20*1~NM1*PR*2*CMS*****PI*CMS~HL*2*1*21*1~NM1*1P*2*IRNAME*****XX*1234567893~HL*3*2*22*0~TRN*2*TRACKNUM*ABCDEFGHIJ~" +
	"NM1*IL*1*LNAME*FNAME*M***MI*MEMBERID~N3*ADDRESS LINE1*ADDRESS LINE2~N4*CITY*ST*ZIPCODE~DMG*D8*19400401*F~" +
	"EB*6**30~DTP*307*RD8*20230126-20230216~EB*R***QM*AZ QMB Plan~DTP*290*RD8*20230401-20230531~EB*1**30^42^45*MA~DTP*291*D8*20160901~MSG*0 - Beneficiary insured due to age OASI~EB*B**AG*MA**26*0~DTP*435*RD8*20240101-20241231~HSD***DA**29*20~" +
	"EB*U**30*IN~REF*18*H1234~REF*N6*001*PLANNAME~DTP*290*D8*20170101~MSG*MA Bill Option Code- C~LS*2120~NM1*PRP*2*ORGNAME~N3*ADDRESSLINE1*ADDRESSLINE2~N4*CITY*ST*ZIPCODE~PER*IC**TE*AAABBBCCCC*UR*www.website.com~LE*2120~" +
	"EB*R**30*13~REF*IG*GROUPCOVERAGEPLANPOLICYNUMBER~REF*6P*DOL 01072020~DTP*290*RD8*20170701-20230401~DTP*636*D8*20230401~MSG*ORM – Y~LS*2120~NM1*PRP*2*ORGNAME~LE*2120~SE*43*0001~GE*1*1~IEA*1*111111111~"

func TestReadMedicareSample(t *testing.T) {
	a, err := Read([]byte(medicare))
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Benefits) != 6 || a.Member.MemberID != "MEMBERID" || a.Member.BirthDate != "1940-04-01" || a.Traces[1] != "TRACKNUM" {
		t.Errorf("%+v", a)
	}
	ma, msp := a.Benefits[4], a.Benefits[5]
	if ma.Info != "U" || ma.Refs["18"] != "H1234" || !ma.Dates[0].Open || ma.Named[0].Name != "ORGNAME" || ma.Messages[0] != "MA Bill Option Code- C" {
		t.Errorf("%+v", ma)
	}
	if msp.Insurance != "13" || msp.Dates[0].To != "2023-04-01" || len(msp.Dates) != 2 {
		t.Errorf("%+v", msp)
	}
}

func FuzzRead(f *testing.F) {
	f.Add(medicare)
	f.Add("ISA")
	f.Fuzz(func(t *testing.T, s string) {
		if a, err := Read([]byte(s)); err == nil && a == nil {
			t.Fatal("no answer and no error")
		}
	})
}

func TestInquiryNeedsItsNumber(t *testing.T) {
	q := AuthInquiry{Envelope: question().Envelope, Purpose: "28", PayerName: "P", PayerNumber: "1", ProviderName: "A", NPI: "1999999919", Trace: "T1", LastName: "B", FirstName: "C", MemberID: "D", BirthDate: "1950-05-05", From: "2027-01-04", To: "2027-01-04"}
	if _, err := q.Write(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*AuthInquiry){func(q *AuthInquiry) { q.Purpose = "51" }, func(q *AuthInquiry) { q.Purpose = "13" }, func(q *AuthInquiry) { q.Number = "F1" }, func(q *AuthInquiry) { q.MemberID = "" }, func(q *AuthInquiry) { q.To = "" }, func(q *AuthInquiry) { q.NPI = "" }} {
		x := q
		change(&x)
		if _, err := x.Write(); err == nil {
			t.Errorf("%+v was written", x)
		}
	}
}
