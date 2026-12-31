package payments_test

import (
	"fmt"
	"strings"
	"testing"

	"loadedmile/demo/payments"
)

func tripOf(in *payments.Input, claim string) *payments.Trip {
	for i := range in.Trips {
		if in.Trips[i].TripID == claimOf(in, claim).Lines[0].TripID {
			return &in.Trips[i]
		}
	}
	return nil
}

// recode turns the sample CO-50 denial into another reason.
func recode(in *payments.Input, to string) {
	in.PaymentFiles[0].Content = strings.ReplaceAll(in.PaymentFiles[0].Content, "CAS*PR*50*", "CAS*CO*"+to+"*")
}

func TestCorrectionsFollowTheRecords(t *testing.T) {
	cases := []struct {
		name, code, field, to string
		change                func(*payments.Input, *payments.Claim, *payments.Trip)
	}{
		{"modifiers", "4", "modifiers", "RJ", func(_ *payments.Input, _ *payments.Claim, t *payments.Trip) { t.DestinationType = "J" }},
		{"zip", "16", "pickup_zip", "77511", func(_ *payments.Input, _ *payments.Claim, t *payments.Trip) { t.PickupZip = "77511" }},
		{"miles", "16", "miles_tenths", "52", func(_ *payments.Input, _ *payments.Claim, t *payments.Trip) { t.LoadedMilesTenth = 52 }},
		{"level", "150", "level_code", "A0429", func(_ *payments.Input, _ *payments.Claim, t *payments.Trip) { t.Documents[0].LevelCode = "A0429" }},
		{"member", "31", "member_id", "NEW1", func(_ *payments.Input, _ *payments.Claim, t *payments.Trip) {
			t.Documents = append(t.Documents, payments.Document{DocumentID: "E1", Kind: "eligibility", Date: "2026-12-01", PayerID: "MCR", MemberID: "NEW1", From: "2026-01-01"})
		}},
		{"other plan first", "22", "first_payer", "COM", func(_ *payments.Input, _ *payments.Claim, t *payments.Trip) {
			t.Documents = append(t.Documents, payments.Document{DocumentID: "E1", Kind: "eligibility", Date: "2026-12-01", PayerID: "COM", MemberID: "C1", From: "2026-01-01", Primary: true})
		}},
	}
	for _, c := range cases {
		in, id := scene(t, "necessity-patient-named")
		recode(in, c.code)
		o := run(t, in)
		if len(o.CorrectedClaims) != 0 {
			t.Errorf("%s: corrected a claim with nothing on file to support it: %+v", c.name, o.CorrectedClaims[0].Changes)
		}
		c.change(in, claimOf(in, id[0]), tripOf(in, id[0]))
		o = run(t, in)
		if len(o.CorrectedClaims) != 1 || o.Denials[0].Action != "correct_claim" {
			t.Errorf("%s: no corrected claim: %+v", c.name, o.Denials)
			continue
		}
		x := o.CorrectedClaims[0]
		if x.Changes[0].Field != c.field || x.Changes[0].To != c.to {
			t.Errorf("%s: %+v", c.name, x.Changes)
		}
		if x.Submission != "new_claim" { // this Medicare payer takes no replacement claims
			t.Errorf("%s: %s", c.name, x.Submission)
		}
		if c.name == "miles" && (x.Claim.Lines[1].ChargeCents != 11440 || claimOf(in, id[0]).Lines[1].ChargeCents == 11440) {
			t.Errorf("mileage charge is %d", x.Claim.Lines[1].ChargeCents)
		}
		if c.name == "other plan first" && (len(x.Claim.Coverages) != 2 || x.Claim.Coverages[1].PayerID != "MCR" || x.PayerID != "COM") {
			t.Errorf("%+v", x.Claim.Coverages)
		}
	}
}

func TestTooLate(t *testing.T) {
	in, _ := scene(t, "necessity-appeal")
	in.AsOf = "2027-12-30"
	o := run(t, in)
	if o.Denials[0].Action != "write_off_review" || len(o.Appeals) != 0 {
		t.Errorf("%+v", o.Denials[0])
	}
}

func TestDuplicateDenial(t *testing.T) {
	in, c := scene(t, "necessity-patient-named")
	recode(in, "18")
	if o := run(t, in); o.Denials[0].Action != "person_review" {
		t.Errorf("one trip only: %+v", o.Denials[0])
	}
	twin := *tripOf(in, c[0])
	twin.TripID, twin.Documents = "TWIN", nil
	in.Trips = append(in.Trips, twin)
	if o := run(t, in); o.Denials[0].Action != "appeal" {
		t.Errorf("two real trips: %+v", o.Denials[0])
	}
}

// Both ways payers write a reduction on the claim instead of its lines.
func TestClaimLevelReductions(t *testing.T) {
	for _, form := range []string{"lines paid gross", "lines left short"} {
		in, c := scene(t, "patient-share")
		before := account(run(t, in), c[0])
		cl := claimOf(in, c[0])
		s := in.PaymentFiles[0].Content
		segs := strings.Split(s, "~")
		var out []string
		for _, x := range segs {
			if strings.HasPrefix(strings.TrimSpace(x), "CAS*") {
				continue
			}
			out = append(out, x)
		}
		s = strings.Join(out, "~")
		cut := cl.Lines[0].ChargeCents + cl.Lines[1].ChargeCents - before.PayerPaidCents - before.OpenPatientCents
		cas := "~CAS*CO*45*" + dollar(cut) + "~CAS*PR*2*" + dollar(before.OpenPatientCents) + "~NM1*QC"
		s = strings.Replace(strings.ReplaceAll(s, "\n", ""), "~NM1*QC", cas, 1)
		if form == "lines paid gross" {
			for _, x := range out {
				x = strings.TrimSpace(x)
				if e := strings.Split(x, "*"); e[0] == "SVC" {
					p := e[3]
					e[3] = e[2]
					_ = p
					s = strings.Replace(s, x, strings.Join(e, "*"), 1)
				}
			}
		}
		in.PaymentFiles[0].Content = s
		if after := account(run(t, in), c[0]); after != before {
			t.Errorf("%s\nbefore %+v\nafter  %+v", form, before, after)
		}
	}
}

func dollar(n int64) string {
	const d = "0123456789"
	s := []byte{d[n/10%10], d[n%10]}
	w := ""
	for n /= 100; ; n /= 10 {
		w = string(d[n%10]) + w
		if n < 10 {
			break
		}
	}
	return w + "." + string(s)
}

// A payer that says another insurance comes first often names it in the same file.
// The person who gets the denial reads the name in it.
func TestPayerNamesTheOneToBillFirst(t *testing.T) {
	in, _ := scene(t, "necessity-patient-named")
	recode(in, "22")
	plain := run(t, in)
	if len(plain.Denials) == 0 || plain.Denials[0].BillFirst != "" || strings.Contains(plain.Denials[0].Why, "says to bill") {
		t.Fatalf("without a name: %+v", plain.Denials)
	}
	f := in.PaymentFiles[0].Content
	at := strings.Index(f, "NM1*QC*")
	n := strings.Index(f, "\nSE*")
	var count int
	if _, err := fmt.Sscanf(f[n+1:], "SE*%d*", &count); err != nil {
		t.Fatal(err)
	}
	f = f[:n] + strings.Replace(f[n:], fmt.Sprintf("SE*%d*", count), fmt.Sprintf("SE*%d*", count+1), 1)
	in.PaymentFiles[0].Content = f[:at] + "NM1*PR*2*GULF PRAIRIE HEALTH*****PI*T0004~\n" + f[at:]
	o := run(t, in)
	d := o.Denials[0]
	if d.BillFirst != "GULF PRAIRIE HEALTH (number T0004)" || !strings.HasSuffix(d.Why, "the payer says to bill GULF PRAIRIE HEALTH (number T0004) first") {
		t.Errorf("%+v", d)
	}
}
