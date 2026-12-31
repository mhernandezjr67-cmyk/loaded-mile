package main

import (
	"context"
	"encoding/json"
	"time"

	"loadedmile/coverage/check"
	"loadedmile/coverage/status"
	"loadedmile/world"
)

// statusLine carries questions about claims to this world's payers.
type statusLine struct{ o *office }

func (l statusLine) ExchangeStatus(_ context.Context, _ *check.Payer, q []byte) ([]byte, error) {
	a, err := l.o.h.Status(string(q))
	return []byte(a), err
}

// openStatus sets up the coverage part's questions about silent claims (276, 277).
func (o *office) openStatus() error {
	m := memberSetup(o.w, "")
	delete(m, "connector")
	for _, x := range m["payers"].([]world.M) {
		id := x["payer_id"].(string)
		x["claim_status"] = world.M{"status_payer_id": x["eligibility_payer_id"], "receiver_id": x["receiver_id"], "wait_days": 14, "again_days": 14, "slow_days": o.w.Payer(id).Lag[1] + 45, "past_days": 900}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c := &check.Config{}
	if err := json.Unmarshal(raw, c); err != nil {
		return err
	}
	serial := 0
	o.asker = &status.Asker{Config: c, Carrier: statusLine{o}, Now: func() time.Time { t, _ := time.Parse(time.DateOnly, o.day); return t },
		Trace: func() (string, int) { serial++; return "ST" + digits(serial), serial }}
	return nil
}

func digits(n int) string {
	b := []byte("000000000")
	for i := len(b) - 1; n > 0; i, n = i-1, n/10 {
		b[i] += byte(n % 10)
	}
	return string(b)
}

// askStatus asks the payer about a silent claim. nil means it cannot be asked this way.
func (o *office) askStatus(f *file, claim, payer string) (*status.Result, error) {
	place := -1
	for i, c := range f.t.Covers {
		if c.Payer.PayerID == payer {
			place = i
		}
	}
	if place < 0 || o.w.Payer(payer).Kind == "auto_no_fault" || o.w.Payer(payer).Kind == "workers_comp" {
		return nil, nil
	}
	c, who := f.t.Covers[place], f.t.Holder(place)
	total := int64(0)
	if k := o.claim(f.claimID); k != nil {
		for _, l := range k.Lines {
			total += l.ChargeCents
		}
	}
	sent := f.sentOn
	if place == 0 {
		sent = f.firstSent
	}
	return o.asker.Ask(context.Background(), status.Question{AgencyID: o.id, TripID: f.t.TripID, ClaimID: claim, PayerID: payer, LastName: who.Last, FirstName: who.First, BirthDate: who.Birth, Sex: who.Sex, MemberID: c.Member, ServiceDate: f.t.Date, ChargeCents: total, SentOn: sent})
}
