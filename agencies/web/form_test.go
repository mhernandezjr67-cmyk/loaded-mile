package web

import (
	"encoding/json"
	"math/rand/v2"
	"testing"

	"loadedmile/agencies/profile"
)

func js(v any) string { b, _ := json.Marshal(v); return string(b) }

// What the page shows reads back as the same profile, for any profile.
func TestFormRoundTrip(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	yes, no := true, false
	for n := range 3000 {
		p := profile.Sample("NEW", n)
		if n%10 == 9 {
			p = profile.Blank()
			p.PricesCents["A0425"] = 1
		}
		for i := range p.Payers {
			x := &p.Payers[i]
			x.PercentBps, x.MedicareBps, x.RatesCents = 0, 0, nil
			switch r.IntN(4) {
			case 0:
				x.PercentBps = 1 + r.Int64N(10000)
			case 1:
				x.MedicareBps = 1 + r.Int64N(20000)
			case 2:
				x.RatesCents = map[string]int64{"A0425": 1 + r.Int64N(3000), "A0428": 1 + r.Int64N(300000)}
			}
			x.InNetwork = []*bool{nil, &yes, &no}[r.IntN(3)]
			x.FilingDays = r.IntN(400)
		}
		if r.IntN(3) == 0 {
			p.MailTo = profile.Address{Street: "PO Box 9", City: "Tyler", State: "TX", Zip: "75710"}
		}
		p.Fee = profile.Fee{PercentBps: r.Int64N(3000), PerTripCents: r.Int64N(2000), MinimumCents: r.Int64N(100000)}
		got, bad := fromForm(toForm(p))
		if len(bad) > 0 || js(got) != js(p) {
			t.Fatalf("%v\n%s\n%s", bad, js(p), js(got))
		}
	}
}

func TestFormFaults(t *testing.T) {
	for k, v := range map[string]string{"price_A0428": "12,50.555", "fee_percent": "seven", "p0_filing": "-5", "p1_share": "x", "crew": "1;2;3;4;5;6;7;8", "price_A0425": "22.0.1", "p2_filing": "99999999999999999999"} {
		f := toForm(profile.Sample("NEW", 1))
		f.Set(k, v)
		if _, bad := fromForm(f); len(bad) == 0 {
			t.Errorf("%s=%q went through", k, v)
		}
	}
	f := toForm(profile.Sample("NEW", 1))
	f.Set("p2_way", "rates")
	f.Set("p2_rates", "A0428 three")
	if _, bad := fromForm(f); len(bad) == 0 {
		t.Error("a price list that cannot be read went through")
	}
	f.Set("p1_remove", "yes")
	f.Set("payers", "999999")
	if p, _ := fromForm(f); len(p.Payers) != 2 {
		t.Errorf("%d payers", len(p.Payers))
	}
}
