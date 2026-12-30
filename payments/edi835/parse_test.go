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
