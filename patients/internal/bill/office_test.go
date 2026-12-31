package bill

import (
	"fmt"
	"strings"
	"testing"
)

var newHome = Address{"9 New Road", "", "Pecan", "TX", "75001"}

func TestOfficeFind(t *testing.T) {
	w := setup(t)
	person := func(first, last, phone string) func(*Balance) {
		return func(b *Balance) { b.Patient.FirstName, b.Patient.LastName, b.Patient.Phone = first, last, phone }
	}
	w.take("T1", person("Ana María", "López", "(940) 555-0101"))
	w.take("T2", person("Ana", "Lopezo", "1-940-555-0102"))
	w.take("T3", person("Lope", "100%_real", ""))
	other := setup(t)
	other.take("T9", person("Ana", "López", "(940) 555-0101"))
	code := w.see("T2").Code
	for q, want := range map[string]string{
		"T1": "T1", "T9": "", "ana": "T1 T2", "ANA  maría": "T1", "lópez": "T1", "lopez": "T2", "lopez, ana": "", "Lopezo, A": "T2", "ana lopezo": "T2",
		"940-555-0101": "T1", "+1 (940) 555-0102": "T2", "555-0101": "", ShowCode(code): "T2", strings.ToLower(code): "T2", "100%": "T3", "%": "", "": "", "ope": "",
	} {
		got, err := w.Find(w.ctx, w.agency, q)
		w.ok(err)
		ids := ""
		for _, f := range got {
			ids += " " + f.TripID
		}
		if strings.TrimSpace(ids) != want {
			t.Errorf("%q found %q, want %q", q, strings.TrimSpace(ids), want)
		}
	}
	got, err := w.Find(w.ctx, w.agency, "T1")
	w.ok(err)
	if got[0].Cents != w.see("T1").Balance || got[0].Paused || got[0].Name != "Ana María López" {
		t.Errorf("%+v", got[0])
	}
}

func TestReturnedMailAndNewAddress(t *testing.T) {
	w := setup(t)
	old := w.balance("X", nil).Patient.Address
	take := func(trip, msg string, change func(*Balance)) {
		t.Helper()
		w.take(trip, func(b *Balance) {
			b.Patient.FirstName, b.Patient.LastName = "Pat", "Mover"
			if msg != "" {
				b.MessageID, b.AsOf = msg, "2026-12-30"
			}
			if change != nil {
				change(b)
			}
		})
	}
	take("T1", "", nil)
	take("T2", "", nil) // the same person, the same address
	take("T3", "", func(b *Balance) { b.Patient.Address.Line1 = "77 Other Street" })
	take("T4", "", func(b *Balance) { b.Patient.LastName = "Somebody" }) // another person at that address
	take("T5", "", func(b *Balance) { b.Coverage.Type = "medicaid" })    // nothing owed
	w.work()
	w.ok(w.MailCameBack(w.ctx, w.agency, "T1", w.biller.ID, "No such number"))
	for trip, want := range map[string]bool{"T1": true, "T2": true, "T3": false, "T4": false, "T5": false} {
		if got := w.see(trip).PausedFor(PauseAddress); got != want {
			t.Errorf("%s waits for an address: %v, want %v", trip, got, want)
		}
	}
	items, err := w.WorkPart(w.ctx, w.agency, "bad_address", "", 10)
	w.ok(err)
	if len(items) != 2 || !strings.Contains(items[0].Text, "No such number") {
		t.Fatalf("%+v", items)
	}

	w.wants(w.SetAddress(w.ctx, w.agency, "T1", Address{"9 New Road", "", "Pecan", "Texas", "75001"}, true), "need_address")
	w.wants(w.SetAddress(w.ctx, w.agency, "T1", Address{"9 New Road", "", "Pecan", "tx", "7500"}, true), "need_address")
	w.wants(w.SetAddress(w.ctx, w.agency, "T1", Address{"9 New Road", "", "Pecan", "TE", "75001"}, true), "need_address")
	// The patient, on the website, moves the bills they see there: those that went to
	// the same address.
	w.ok(w.SetAddress(w.ctx, w.agency, "T1", Address{" 9  New Road ", "", "Pecan", "tx", "75001"}, false))
	if a, b := w.see("T1"), w.see("T2"); a.Address != newHome || a.Paused() || b.Address != newHome || b.Paused() || w.see("T3").Address == newHome {
		t.Fatalf("%+v %v, %+v %v", a.Address, a.Paused(), b.Address, b.Paused())
	}
	// Staff move them all.
	w.ok(w.SetAddress(As(w.ctx, w.biller), w.agency, "T1", newHome, true))
	if b := w.see("T2"); b.Address != newHome || b.Paused() || b.NextStatement == nil {
		t.Fatalf("%+v", b)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE agency_id=$1 AND action='address.changed' AND who='` + w.biller.ID + `'`); n != 1 {
		t.Errorf("the log names the staff member %d times, want 1", n) // T3; the patient moved the others
	}

	// The sender does not know yet, and sends the old address again.
	take("T1", "again-1", nil)
	if a := w.see("T1"); a.Address != newHome {
		t.Errorf("the old address came back: %+v", a.Address)
	}
	// Later the sender has a newer one.
	moved := Address{"5 Third Place", "", "Pecan", "TX", "75002"}
	take("T1", "again-2", func(b *Balance) { b.Patient.Address = moved })
	if a := w.see("T1"); a.Address != moved {
		t.Errorf("the sender's new address was not taken: %+v", a.Address)
	}
	// It also ends the wait after a returned letter.
	w.ok(w.MailCameBack(w.ctx, w.agency, "T1", "mailroom", ""))
	take("T1", "again-3", func(b *Balance) { b.Patient.Address = moved })
	if !w.see("T1").PausedFor(PauseAddress) {
		t.Error("the same bad address ended the wait")
	}
	take("T1", "again-4", func(b *Balance) { b.Patient.Address = old })
	if w.see("T1").Paused() {
		t.Error("a new address did not end the wait")
	}
}

func TestNoAddressAtAll(t *testing.T) {
	w := setup(t)
	w.take("T1", func(b *Balance) { b.Patient.Address, b.Patient.Email, b.Patient.Phone = Address{}, "", "" })
	if !w.see("T1").PausedFor(PauseReview) {
		t.Fatal("a bill nobody can get is not held")
	}
	w.wants(w.MailCameBack(w.ctx, w.agency, "T1", "mailroom", ""), "no_mail")
	w.ok(w.SetAddress(w.ctx, w.agency, "T1", newHome, true))
	w.work()
	if a := w.see("T1"); a.Paused() || a.Sent != 1 {
		t.Fatalf("the bill did not go out: %+v", a)
	}
}

func TestEstateMoves(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	w.ok(w.TakeNotice(w.ctx, w.agency, "patient", Notice{"T1", "death", "2026-12-15", ""}))
	w.ok(w.BillEstate(w.ctx, w.agency, "T1", w.biller, "Ex Ecutor", newHome))
	w.wants(w.SetAddress(w.ctx, w.agency, "T1", w.balance("X", nil).Patient.Address, false), "estate_address")
	w.ok(w.MailCameBack(w.ctx, w.agency, "T1", w.biller.ID, ""))
	next := Address{"1 Law Office", "", "Pecan", "TX", "75003"}
	w.ok(w.BillEstate(w.ctx, w.agency, "T1", w.biller, "Ex Ecutor", next))
	if a := w.see("T1"); a.Paused() || a.Address != next || a.BillTo != "estate" {
		t.Fatalf("%+v", a)
	}
}

func TestCopyOfTheBill(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	w.wants(w.Copy(w.ctx, w.agency, "T1", w.biller), "not_yet")
	w.work()
	before := w.see("T1")
	letters := func() int {
		return w.count(`SELECT count(*) FROM messages WHERE agency_id=$1 AND channel='mail' AND kind='statement'`)
	}
	w.ok(w.Copy(w.ctx, w.agency, "T1", w.biller))
	w.ok(w.Copy(w.ctx, w.agency, "T1", w.biller)) // pressed twice
	if n := letters(); n != 2 {
		t.Errorf("%d letters, want the bill and one copy", n)
	}
	if a := w.see("T1"); a.Sent != before.Sent || !a.DueOn.Equal(*before.DueOn) {
		t.Errorf("a copy moved the schedule: %+v", a)
	}
	w.ok(w.Dispute(w.ctx, w.agency, "T1", Dispute{"other", ""}))
	w.wants(w.Copy(w.ctx, w.agency, "T1", w.biller), "paused")
}

func TestOnThePhone(t *testing.T) {
	w := setup(t)
	for i := range 5 {
		w.take(fmt.Sprint("T", i), func(b *Balance) { b.Patient.LastName = fmt.Sprint("Caller", i) })
	}
	phone := As(w.ctx, w.biller)
	_, err := w.AddInsurance(phone, w.agency, "T0", Insurance{Kind: "medicaid", PayerName: "Texas Medicaid", MemberID: "TEST-1", Relationship: "self"})
	w.ok(err)
	w.ok(w.Dispute(phone, w.agency, "T1", Dispute{"already_paid", "Paid by check"}))
	w.ok(w.AskForHelp(phone, w.agency, "T2", Help{Household: 2, YearlyIncomeCents: 2000000}))
	w.ok(w.StartPlan(phone, w.agency, "T3", 2))
	w.ok(w.SetContact(phone, w.agency, "T4", "es", false, false))
	if n := w.count(`SELECT count(DISTINCT trip_id) FROM audit_log WHERE agency_id=$1 AND who='` + w.biller.ID + `'`); n != 5 {
		t.Errorf("the log names the staff member on %d of 5 bills", n)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE agency_id=$1 AND who='patient'`); n != 0 {
		t.Errorf("the log says the patient did %d things that staff did", n)
	}
	w.ok(w.Note(w.ctx, w.agency, "T0", w.biller, "Very friendly"))
	w.wants(w.Note(w.ctx, w.agency, "T0", w.biller, " "), "need_words")
	h, err := w.History(w.ctx, w.agency, "T0")
	w.ok(err)
	if len(h.Notes) != 1 || h.Notes[0].Words != "Very friendly" || h.Notes[0].Who == w.biller.ID {
		t.Errorf("%+v", h.Notes)
	}
}

func TestMoreThan500Waiting(t *testing.T) {
	w := setup(t)
	for i := range 520 {
		w.take(fmt.Sprintf("T%03d", i), func(b *Balance) {
			b.Patient.LastName = fmt.Sprint("Many", i)
			b.Coverage.ClaimStatus, b.Coverage.DenialReason = "denied", "provider_error"
		})
	}
	all, err := w.Work(w.ctx, w.agency)
	w.ok(err)
	if len(all) != 520 {
		t.Errorf("programs see %d of 520", len(all))
	}
	for _, trip := range []string{"T000", "T519"} {
		if one, err := w.WorkPart(w.ctx, w.agency, "", trip, 50); err != nil || len(one) != 1 {
			t.Errorf("%s: %+v %v", trip, one, err)
		}
	}
	if k, err := w.WorkKinds(w.ctx, w.agency); err != nil || len(k) != 1 || k[0] != (WorkKind{"needs_review", 520}) {
		t.Errorf("%+v %v", k, err)
	}
}

// A bill with no insurance on file asks about it before the amount.
func TestAskAboutInsuranceFirst(t *testing.T) {
	w := setup(t)
	letter := func(trip string) string {
		t.Helper()
		v, err := w.View(w.ctx, w.agency, trip)
		w.ok(err)
		if len(v.Letters) == 0 {
			t.Fatalf("%s got no letter: %+v", trip, v.A)
		}
		body, err := w.Letter(w.ctx, w.agency, trip, v.Letters[0].ID)
		w.ok(err)
		return body
	}
	w.take("NONE", func(b *Balance) {
		c, m := &b.Coverage, &b.Amounts
		c.Type, c.ClaimStatus = "none", "none"
		m.PatientResponsibility = m.Charge
		m.InsurancePaid, m.Adjustment, m.Deductible, m.Coinsurance, m.Copay = 0, 0, 0, 0, 0
		b.Patient.Language = "es"
	})
	w.take("PLAN", nil)
	w.work()
	none := letter("NONE")
	ask, owe := strings.Index(none, "¿Tenía seguro ese día?"), strings.Index(none, `class="owe"`)
	if ask < 0 || owe < 0 || ask > owe {
		t.Errorf("asked at %d, the amount is at %d", ask, owe)
	}
	if strings.Contains(letter("PLAN"), `class="ask"`) {
		t.Error("asked somebody whose plan has paid")
	}
}
