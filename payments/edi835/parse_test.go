package edi835

import "testing"

func TestMoney(t *testing.T) {
	good := map[string]int64{"0": 0, "12": 1200, "12.3": 1230, "12.34": 1234, ".5": 50, "-0.01": -1, "12.340": 1234, "100.": 10000}
	for in, want := range good {
		if got, err := Money(in); err != nil || got != want {
			t.Errorf("Money(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "-", ".", "1.234", "1,000", "1e3", "--1", "+1", "abc", "99999999999999999999", "1.2.3"} {
		if got, err := Money(in); err == nil {
			t.Errorf("Money(%q) = %d; want an error", in, got)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add("ISA*00*          *00*          *ZZ*A              *ZZ*B              *261201*1200*^*00501*000000001*0*T*:~GS*HP*A*B*20261201*1200*1*X*005010X221A1~ST*835*1~BPR*I*1*C*ACH************20261201~TRN*1*T*1~CLP*C*1*1*1**MB*X~SVC*HC:A0429:RH*1*1~CAS*CO*45*0~PLB*1*20261231*WO:X*1~SE*8*1~GE*1*1~IEA*1*1~")
	f.Add("ISA")
	f.Fuzz(func(t *testing.T, s string) {
		if Parse(s) == nil {
			t.Fatal("nil file")
		}
	})
}

// Medicare names the insurer it passed a claim on to. Only the claim it stands
// under may get the name.
func TestPassedOn(t *testing.T) {
	f := Parse("ISA*00*          *00*          *ZZ*A              *ZZ*B              *261201*1200*^*00501*000000001*0*T*:~GS*HP*A*B*20261201*1200*1*X*005010X221A1~ST*835*1~BPR*I*2*C*ACH************20261201~TRN*1*T*1~" +
		"CLP*C1*19*1*1**MB*X1~NM1*QC*1*SAMPLE*ANN****MI*M1~NM1*TT*2*PELICAN MEDICARE SUPPLEMENT*****PI*30001~SVC*HC:A0429:RH*1*1~CLP*C2*1*1*1**MB*X2~NM1*QC*1*OTHER*BO****MI*M2~SVC*HC:A0429:RH*1*1~SE*11*1~GE*1*1~IEA*1*1~")
	if len(f.Transactions) != 1 || len(f.Transactions[0].Claims) != 2 {
		t.Fatalf("read %+v", f)
	}
	a, b := f.Transactions[0].Claims[0], f.Transactions[0].Claims[1]
	if a.PassedTo != "PELICAN MEDICARE SUPPLEMENT" || a.PassedToID != "30001" || a.MemberID != "M1" || a.Last != "SAMPLE" {
		t.Errorf("the first claim: %+v", a)
	}
	if b.PassedTo != "" || b.PassedToID != "" {
		t.Errorf("the second claim was passed on too: %+v", b)
	}
}
