package payments

import (
	"fmt"
	"strings"
	"testing"
)

// A payer corrects one claim twice in one file: takes A back, pays B, takes B back
// and pays C. Only C stands, also when the file comes a second time.
func TestCorrectedTwiceInOneFile(t *testing.T) {
	clp := func(status, number string, paid int) string {
		s := ""
		if status == "22" {
			s = "-"
		}
		return fmt.Sprintf("CLP*LM1*%s*%s100*%s%d**MB*%s*41*1~NM1*QC*1*SAMPLE*PAT****MI*M1~SVC*HC:A0429:RH*%s100*%s%d**1~DTM*472*20260501~CAS*CO*45*%s%d~", status, s, s, paid, number, s, s, paid, s, 100-paid)
	}
	file := func(trace string, total int, body ...string) string {
		b := "ST*835*0001~" + fmt.Sprintf("BPR*I*%d*C*CHK************20260601~TRN*1*%s*R5~N1*PR*UNION*XV*R5~N1*PE*BAY*XX*1999999901~LX*1~", total, trace) + strings.Join(body, "")
		return "ISA*00*          *00*          *ZZ*A              *ZZ*B              *260601*0900*^*00501*000000001*0*T*:~GS*HP*A*B*20260601*0900*1*X*005010X221A1~" + b + fmt.Sprintf("SE*%d*0001~GE*1*1~IEA*1*000000001~", strings.Count(b, "~")+1)
	}
	for _, same := range []bool{true, false} { // the three answers pay the same, or not
		b, c := 60, 60
		if !same {
			b, c = 50, 70
		}
		in := &Input{AsOf: "2026-06-30", Agencies: []Agency{{AgencyID: "BAY", Name: "BAY", PayeeIDs: []string{"1999999901"}}},
			Payers:   []Payer{{PayerID: "UNI", Name: "Union", Kind: "commercial", RemitIDs: []string{"R5"}, PayDays: 45, AppealDays: 180, FilingDays: 180, CorrectionDays: 180, TakebackDisputeDays: 30}},
			Patients: []Patient{{PatientID: "P1", LastName: "Sample", FirstName: "Pat", BirthDate: "1970-01-01", CoverageCheckedOn: "2026-05-02"}},
			Trips:    []Trip{{TripID: "T1", AgencyID: "BAY", PatientID: "P1", ServiceDate: "2026-05-01", OriginType: "R", DestinationType: "H", PickupZip: "77034", Emergency: true}},
			Claims: []Claim{{ClaimID: "LM1", AgencyID: "BAY", PatientID: "P1", PickupZip: "77034", Coverages: []Coverage{{PayerID: "UNI", MemberID: "M1", SubmittedOn: "2026-05-02"}},
				Lines: []ClaimLine{{LineID: "1", TripID: "T1", Code: "A0429", Modifiers: []string{"RH"}, UnitsTenths: 10, UnitChargeCents: 10000, ChargeCents: 10000}}}},
			PaymentFiles: []PaymentFile{{FileName: "1", Content: file("T100", 60, clp("1", "A", 60))},
				{FileName: "2", Content: file("T200", c-60, clp("22", "A", 60), clp("1", "B", b), clp("22", "B", b), clp("1", "C", c))}}}
		for round := range 3 {
			out, err := Run(in)
			if err != nil {
				t.Fatal(err)
			}
			stands := map[string]int64{}
			for _, p := range out.State.Postings {
				stands[p.PayerClaimNo] += p.PaidCents
			}
			for _, p := range out.Payments {
				for _, h := range p.Held {
					t.Errorf("same amounts %v, round %d: held: %+v", same, round, h)
				}
			}
			if stands["A"] != 0 || stands["B"] != 0 || stands["C"] != int64(c)*100 {
				t.Errorf("same amounts %v, round %d: %v", same, round, stands)
			}
			in.State = out.State
			in.PaymentFiles = in.PaymentFiles[len(in.PaymentFiles)-1:] // the second file once more
			in.PaymentFiles[0].FileName = fmt.Sprint("copy", round)
		}
	}
}
