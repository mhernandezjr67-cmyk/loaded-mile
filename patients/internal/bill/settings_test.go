package bill

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func (w *world) grant(who, agency, role string) error {
	_, err := w.DB.Exec(w.ctx, "INSERT INTO staff_agencies (staff_id, agency_id, role) VALUES ($1,$2,$3)", who, agency, role)
	return err
}

func (w *world) seen() string {
	w.t.Helper()
	s, err := w.Settings(w.ctx, w.agency, w.approver)
	w.ok(err)
	return s.Seen
}

func TestPeople(t *testing.T) {
	w := setup(t)
	other := "t-" + randomLetters(10)
	w.addAgency(other)
	w.ok(w.grant(w.approver.ID, w.agency, "approver"))
	boss := Staff{ID: NewID("stf"), Role: "approver"} // approves only at the other agency
	_, err := w.DB.Exec(w.ctx, "INSERT INTO staff (staff_id, email, name, password_hash, totp_secret) VALUES ($1,$1,'Boss','x','x')", boss.ID)
	w.ok(err)
	w.ok(w.grant(boss.ID, other, "approver"))
	mail := "Ann." + w.agency + "@example.com"
	const pw = "long enough words"

	_, err = w.Invite(w.ctx, w.agency, w.biller, mail, "Ann", "approver")
	w.wants(err, "role")
	for _, x := range []string{"ann", "Ann <ann@example.com>", ""} {
		_, err = w.Invite(w.ctx, w.agency, w.approver, x, "Ann", "biller")
		w.wants(err, "bad_email")
	}
	_, err = w.Invite(w.ctx, w.agency, w.approver, mail, "Ann", "owner")
	w.wants(err, "bad_value")
	first, err := w.Invite(w.ctx, w.agency, w.approver, mail, "Ann", "biller")
	w.ok(err)
	_, err = w.Invite(w.ctx, w.agency, w.approver, strings.ToUpper(mail), "Ann", "biller")
	w.wants(err, "already_here")
	// A link from the other agency would open this one too.
	_, err = w.Invite(w.ctx, other, boss, mail, "Ann", "biller")
	w.wants(err, "not_joined_yet")

	s, err := w.Settings(w.ctx, w.agency, w.approver)
	w.ok(err)
	var ann Member
	for _, m := range s.People {
		if m.Name == "Ann" {
			ann = m
		}
	}
	if !ann.Waiting || ann.Elsewhere || ann.Email != strings.ToLower(mail) {
		t.Fatalf("%+v", ann)
	}
	_, err = w.StaffSignIn(w.ctx, mail, "", "")
	w.wants(err, "sign_in")

	// A newer link ends the older one. A link works once, and only for three days.
	link, err := w.NewLink(w.ctx, w.agency, w.approver, ann.ID)
	w.ok(err)
	_, err = w.Joining(w.ctx, first)
	w.wants(err, "link_over")
	j, err := w.Joining(w.ctx, link)
	w.ok(err)
	code := func(secret string) string { return TOTP(secret, w.now.Unix()/30) }
	w.wants(w.Join(w.ctx, link, "short", code(j.Secret)), "short_password")
	w.wants(w.Join(w.ctx, link, pw, "000000"), "bad_code")
	w.ok(w.Join(w.ctx, link, pw, code(j.Secret)))
	w.wants(w.Join(w.ctx, link, pw, code(j.Secret)), "link_over")
	token, err := w.StaffSignIn(w.ctx, mail, pw, code(j.Secret))
	w.ok(err)

	// Now the other agency adds her: same sign-in, no link. Neither approver can take it over.
	if link, err := w.Invite(w.ctx, other, boss, mail, "Ann", "biller"); err != nil || link != "" {
		t.Fatal(link, err)
	}
	_, err = w.NewLink(w.ctx, w.agency, w.approver, ann.ID)
	w.wants(err, "works_elsewhere")
	if _, places, err := w.StaffSession(w.ctx, token); err != nil || len(places) != 2 {
		t.Fatal(places, err)
	}
	// Ending access here leaves the other agency.
	w.wants(w.SetRole(w.ctx, w.agency, w.biller, ann.ID, ""), "role")
	w.wants(w.SetRole(w.ctx, w.agency, boss, ann.ID, ""), "not_found") // approves elsewhere
	w.wants(w.SetRole(w.ctx, w.agency, w.approver, w.approver.ID, "biller"), "yourself")
	w.ok(w.SetRole(w.ctx, w.agency, w.approver, ann.ID, ""))
	if _, places, err := w.StaffSession(w.ctx, token); err != nil || len(places) != 1 || places[0].ID != other {
		t.Fatal(places, err)
	}

	// An old link.
	link, err = w.Invite(w.ctx, w.agency, w.approver, "bo."+mail, "Bo", "biller")
	w.ok(err)
	w.now = w.now.Add(73 * time.Hour)
	_, err = w.Joining(w.ctx, link)
	w.wants(err, "link_over")
	w.wants(w.Join(w.ctx, link, pw, "000000"), "link_over")
}

// Two approvers who end each other's access at the same moment must not both succeed.
func TestAnAgencyKeepsAnApprover(t *testing.T) {
	w := setup(t)
	w.ok(w.grant(w.approver.ID, w.agency, "approver"))
	w.ok(w.grant(w.biller.ID, w.agency, "approver"))
	second := Staff{ID: w.biller.ID, Role: "approver"}
	for range 20 {
		var both sync.WaitGroup
		both.Go(func() { w.SetRole(w.ctx, w.agency, w.approver, second.ID, "biller") })
		both.Go(func() { w.SetRole(w.ctx, w.agency, second, w.approver.ID, "biller") })
		both.Wait()
		if n := w.count("SELECT count(*) FROM staff_agencies WHERE agency_id=$1 AND role='approver'"); n != 1 {
			t.Fatalf("%d approvers left", n)
		}
		_, err := w.DB.Exec(w.ctx, "UPDATE staff_agencies SET role='approver' WHERE agency_id=$1", w.agency)
		w.ok(err)
	}
}

func TestKeys(t *testing.T) {
	w := setup(t)
	_, err := w.NewKey(w.ctx, w.agency, w.biller, "crew")
	w.wants(err, "role")
	key, err := w.NewKey(w.ctx, w.agency, w.approver, "crew")
	w.ok(err)
	if a, err := w.KeyAgency(w.ctx, key); err != nil || a != w.agency {
		t.Fatal(a, err)
	}
	s, _ := w.Settings(w.ctx, w.agency, w.approver)
	if len(s.Keys) != 1 || strings.Contains(key, s.Keys[0].ID) {
		t.Fatalf("%+v", s.Keys)
	}
	w.wants(w.EndKey(w.ctx, w.agency, w.approver, "nothing"), "not_found")
	w.ok(w.EndKey(w.ctx, w.agency, w.approver, s.Keys[0].ID))
	_, err = w.KeyAgency(w.ctx, key)
	w.wants(err, "bad_key")
}

func TestTerms(t *testing.T) {
	w := setup(t)
	good := Terms{EveryDays: 30, BeforeFinal: 4, CollectionsAfter: 120, PlanMinCents: 2500, PlanMaxMonths: 24}
	w.wants(w.SaveTerms(w.ctx, w.agency, w.biller, w.seen(), good), "role")
	for _, f := range []func(*Terms){func(x *Terms) { x.EveryDays = 13 }, func(x *Terms) { x.BeforeFinal = 2 }, func(x *Terms) { x.CollectionsAfter = 119 },
		func(x *Terms) { x.PlanMinCents = 0 }, func(x *Terms) { x.PlanMinCents = 50001 }, func(x *Terms) { x.PlanMaxMonths = 61 }} {
		x := good
		f(&x)
		if err := w.SaveTerms(w.ctx, w.agency, w.approver, w.seen(), x); err == nil {
			t.Errorf("took %+v", x)
		}
	}
	old := w.seen()
	w.ok(w.SaveAgency(w.ctx, w.agency, w.approver, old, "New Name", "555-010-0199", "9 Example Road, Pecan, TX 75000", "America/Denver"))
	w.wants(w.SaveTerms(w.ctx, w.agency, w.approver, old, good), "changed_since")
	w.wants(w.SaveAgency(w.ctx, w.agency, w.approver, w.seen(), "New Name", "010-0199", "9 Example Road, Pecan, TX 75000", "America/Denver"), "bad_phone")
	w.wants(w.SaveAgency(w.ctx, w.agency, w.approver, w.seen(), "New Name", "555-010-0199", "Pecan", "America/Denver"), "bad_address")
	// The lines of an address stay lines, and saving what the page shows changes nothing.
	w.ok(w.SaveAgency(w.ctx, w.agency, w.approver, w.seen(), "New Name", "555-010-0199", " 9 Example Road, \r\n\r\nPecan,  TX 75000\r\n", "America/Denver"))
	same := w.seen()
	w.ok(w.SaveAgency(w.ctx, w.agency, w.approver, same, "New Name", "555-010-0199", "9 Example Road,\r\nPecan, TX 75000", "America/Denver"))
	if w.seen() != same {
		t.Error("saving the same address changed it")
	}
	s, err := w.Settings(w.ctx, w.agency, w.approver)
	w.ok(err)
	if s.Address != "9 Example Road,\nPecan, TX 75000" {
		t.Errorf("%q", s.Address)
	}
	if s.Name != "New Name" || len(s.Changes) != 2 || s.Changes[0].Action != "settings.agency" {
		t.Fatalf("%+v", s)
	}
}

// Changing how many statements there are must not leave a bill hanging, and must not
// send one to collections that never had its last notice.
func TestChangingTheNumberOfStatements(t *testing.T) {
	for _, old := range []bool{false, true} { // old: the bill is from before last_notice was kept
		w := setup(t)
		set := func(n int) {
			t.Helper()
			w.ok(w.SaveTerms(w.ctx, w.agency, w.approver, w.seen(), Terms{EveryDays: 30, BeforeFinal: n, CollectionsAfter: 120, PlanMinCents: 2500, PlanMaxMonths: 24}))
		}
		finals := func(trip string) int {
			return w.count("SELECT count(*) FROM messages WHERE agency_id=$1 AND trip_id=$2 AND kind='statement' AND channel='mail' AND body LIKE '%class=\"final\"%'", trip)
		}
		asked := func(trip string) int {
			return w.count("SELECT count(*) FROM approvals WHERE agency_id=$1 AND trip_id=$2 AND kind='collections'", trip)
		}
		run := func(days int) {
			for range days {
				w.days(1)
				w.work()
			}
		}
		forget := func() {
			if old {
				w.ok(w.In(w.ctx, w.agency, func(t *Tx) error { return t.exec("UPDATE accounts SET last_notice=NULL WHERE agency_id=$1", w.agency) }))
			}
		}
		w.take("DONE", nil)
		w.work()
		run(100)
		if w.see("DONE").Sent != 4 || finals("DONE") != 1 {
			t.Fatalf("%+v, %d last notices", w.see("DONE"), finals("DONE"))
		}
		forget()
		set(6) // it has had its last notice, so it goes on to a person
		w.take("YOUNG", nil)
		w.work()
		run(40)
		if w.see("DONE").Sent != 4 || asked("DONE") != 1 {
			t.Errorf("old=%v: it hangs: %+v, asked %d", old, w.see("DONE"), asked("DONE"))
		}
		run(80) // four statements, and more to come
		if a := w.see("YOUNG"); a.Sent != 5 || a.LastNotice {
			t.Fatalf("%+v", a)
		}
		forget()
		set(3) // the next one is the last notice, and only then may collections be asked for
		run(25)
		if asked("YOUNG") != 0 && finals("YOUNG") == 0 {
			t.Errorf("old=%v: collections without a last notice", old)
		}
		run(60)
		if a := w.see("YOUNG"); a.Sent != 6 || finals("YOUNG") != 1 || asked("YOUNG") != 1 {
			t.Errorf("old=%v: %d sent, %d last notices, asked %d", old, a.Sent, finals("YOUNG"), asked("YOUNG"))
		}
	}
}
