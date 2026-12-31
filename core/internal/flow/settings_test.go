package flow_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	. "loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
)

func TestSettings(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.ok(w.grant(w.manager.ID, w.agency, "manager"))
	seen := func() string {
		t.Helper()
		s, err := w.Settings(w.ctx, w.agency, w.manager)
		w.ok(err)
		return s.Seen
	}
	_, err := w.Settings(w.ctx, w.agency, w.biller)
	w.wants(err, "role")
	w.wants(w.SavePrices(w.ctx, w.agency, w.biller, seen(), map[string]string{"A0429": "1"}), "role")

	// Prices. What the page did not send stays.
	w.ok(w.SavePrices(w.ctx, w.agency, w.manager, seen(), map[string]string{"A0429": "1,250.50", "A0425": "$ 23", "A0434": ""}))
	s, _ := w.Settings(w.ctx, w.agency, w.manager)
	if s.Prices["A0429"] != 125050 || s.Prices["A0425"] != 2300 || s.Prices["A0434"] != 0 || s.Prices["A0427"] != 165000 {
		t.Fatal(s.Prices)
	}
	for _, x := range []map[string]string{{"A0429": "25,50"}, {"A0429": "-3"}, {"A0429": "0"}, {"A0429": "60000"}, {"A0425": "1150"}, {"A0429": "1e3"}} {
		w.wants(w.SavePrices(w.ctx, w.agency, w.manager, seen(), x), "bad_amount")
	}
	w.take("A", "TEST-PAID", nil)
	w.idle()
	if got := w.see("A").Claims[0].ChargeCents; got != 125050+(94*2300+5)/10 {
		t.Error("the new prices were not used:", got)
	}

	// Two managers with the same page open: the second is told.
	old := seen()
	w.ok(w.SaveAgency(w.ctx, w.agency, w.manager, old, "New Name", "America/Denver", "1234567893"))
	w.wants(w.SavePrices(w.ctx, w.agency, w.manager, old, map[string]string{"A0429": "1"}), "changed_since")
	w.wants(w.SaveAgency(w.ctx, w.agency, w.manager, seen(), "New Name", "America/Denver", "1234567890"), "bad_npi")
	w.wants(w.SaveAgency(w.ctx, w.agency, w.manager, seen(), "New Name", "Mars/Base", "1234567893"), "bad_zone")
	w.wants(w.SaveAgency(w.ctx, w.agency, w.manager, seen(), " ", "America/Denver", "1234567893"), "bad_name")

	w.ok(w.SaveSkills(w.ctx, w.agency, w.manager, seen(), "IV access\n\n Cardiac monitor \r\n", "Splint"))
	w.wants(w.SaveSkills(w.ctx, w.agency, w.manager, seen(), "IV access", "iv-access"), "listed_twice")
	w.wants(w.SaveSkills(w.ctx, w.agency, w.manager, seen(), "---", ""), "bad_value")
	s, _ = w.Settings(w.ctx, w.agency, w.manager)
	if strings.Join(s.ALS, "|") != "IV access|Cardiac monitor" || strings.Join(s.BLS, "|") != "Splint" || s.Name != "New Name" || s.Timezone != "America/Denver" {
		t.Fatalf("%+v", s)
	}
	// Saving the same again writes nothing.
	n := w.count("SELECT count(*) FROM audit_log WHERE agency_id=$1 AND action LIKE 'settings.%'")
	w.ok(w.SaveSkills(w.ctx, w.agency, w.manager, seen(), "IV access\nCardiac monitor", "Splint"))
	if m := w.count("SELECT count(*) FROM audit_log WHERE agency_id=$1 AND action LIKE 'settings.%'"); n != 3 || m != n {
		t.Error("audit entries:", n, m)
	}
}

func (w *world) grant(user, agency, role string) error {
	_, err := w.DB.Exec(w.ctx, "INSERT INTO user_roles (user_id, agency_id, role) VALUES ($1,$2,$3)", user, agency, role)
	return err
}

func TestPeople(t *testing.T) {
	w := setup(t, pretend.Faults{})
	other := strings.ToLower(NewID("t"))
	w.ok(w.AddAgency(w.ctx, other, "Other", "", ExamplePrices, nil))
	w.ok(w.grant(w.manager.ID, w.agency, "manager"))
	boss := User{ID: NewID("usr"), Role: "manager"} // manages only the other agency
	_, err := w.DB.Exec(w.ctx, "INSERT INTO users (user_id, email, name, password_hash, totp_secret) VALUES ($1,$1,'Boss','x','x')", boss.ID)
	w.ok(err)
	w.ok(w.grant(boss.ID, other, "manager"))
	mail := "Ann." + w.agency + "@example.com"
	const pw = "long enough words"

	_, err = w.Invite(w.ctx, w.agency, w.biller, mail, "Ann", "manager")
	w.wants(err, "role")
	for _, x := range []string{"ann", "Ann <ann@example.com>", ""} {
		_, err = w.Invite(w.ctx, w.agency, w.manager, x, "Ann", "biller")
		w.wants(err, "bad_email")
	}
	_, err = w.Invite(w.ctx, w.agency, w.manager, mail, "Ann", "owner")
	w.wants(err, "bad_value")
	first, err := w.Invite(w.ctx, w.agency, w.manager, mail, "Ann", "biller")
	w.ok(err)
	_, err = w.Invite(w.ctx, w.agency, w.manager, strings.ToUpper(mail), "Ann", "biller")
	w.wants(err, "already_here")
	// A link from the other agency would open this one too.
	_, err = w.Invite(w.ctx, other, boss, mail, "Ann", "biller")
	w.wants(err, "not_joined_yet")

	s, err := w.Settings(w.ctx, w.agency, w.manager)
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
	_, err = w.SignIn(w.ctx, mail, "", "")
	w.wants(err, "sign_in")

	// A newer link ends the older one. A link works once, and only for three days.
	link, err := w.NewLink(w.ctx, w.agency, w.manager, ann.ID)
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
	token, err := w.SignIn(w.ctx, mail, pw, code(j.Secret))
	w.ok(err)

	// Now the other agency adds her: same sign-in, no link. Neither manager can take it over.
	if link, err := w.Invite(w.ctx, other, boss, mail, "Ann", "viewer"); err != nil || link != "" {
		t.Fatal(link, err)
	}
	_, err = w.NewLink(w.ctx, w.agency, w.manager, ann.ID)
	w.wants(err, "works_elsewhere")
	if _, places, err := w.Session(w.ctx, token); err != nil || len(places) != 2 {
		t.Fatal(places, err)
	}
	// Ending access here takes her name off her work, and leaves the other agency.
	w.take("A", "", func(o obj) { o["necessity"] = obj{} })
	w.idle()
	w.ok(w.Take(w.ctx, w.agency, "A", User{ID: ann.ID, Role: "biller"}, true))
	w.wants(w.SetRole(w.ctx, w.agency, w.biller, ann.ID, ""), "role")
	w.wants(w.SetRole(w.ctx, w.agency, boss, ann.ID, ""), "not_found") // manages elsewhere
	w.wants(w.SetRole(w.ctx, w.agency, w.manager, w.manager.ID, "viewer"), "yourself")
	w.ok(w.SetRole(w.ctx, w.agency, w.manager, ann.ID, ""))
	if _, places, err := w.Session(w.ctx, token); err != nil || len(places) != 1 || places[0].ID != other {
		t.Fatal(places, err)
	}
	if n := w.count("SELECT count(*) FROM tasks WHERE agency_id=$1 AND taken_by IS NOT NULL"); n != 0 {
		t.Error("her work still has her name on it")
	}

	// An old link.
	link, err = w.Invite(w.ctx, w.agency, w.manager, "bo."+mail, "Bo", "biller")
	w.ok(err)
	w.now = w.now.Add(73 * time.Hour)
	_, err = w.Joining(w.ctx, link)
	w.wants(err, "link_over")
	w.wants(w.Join(w.ctx, link, pw, "000000"), "link_over")
}

// Two managers who end each other's access at the same moment must not both succeed.
func TestAnAgencyKeepsAManager(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.ok(w.grant(w.manager.ID, w.agency, "manager"))
	w.ok(w.grant(w.biller.ID, w.agency, "manager"))
	second := User{ID: w.biller.ID, Role: "manager"}
	for range 20 {
		var both sync.WaitGroup
		both.Go(func() { w.SetRole(w.ctx, w.agency, w.manager, second.ID, "viewer") })
		both.Go(func() { w.SetRole(w.ctx, w.agency, second, w.manager.ID, "viewer") })
		both.Wait()
		if n := w.count("SELECT count(*) FROM user_roles WHERE agency_id=$1 AND role='manager'"); n != 1 {
			t.Fatalf("%d managers left", n)
		}
		_, err := w.DB.Exec(w.ctx, "UPDATE user_roles SET role='manager' WHERE agency_id=$1", w.agency)
		w.ok(err)
	}
}

func TestKeys(t *testing.T) {
	w := setup(t, pretend.Faults{})
	_, err := w.NewKey(w.ctx, w.agency, w.biller, "crew")
	w.wants(err, "role")
	key, err := w.NewKey(w.ctx, w.agency, w.manager, "crew")
	w.ok(err)
	if a, err := w.KeyAgency(w.ctx, key); err != nil || a != w.agency {
		t.Fatal(a, err)
	}
	s, _ := w.Settings(w.ctx, w.agency, w.manager)
	if len(s.Keys) != 1 || strings.Contains(key, s.Keys[0].ID) {
		t.Fatalf("%+v", s.Keys)
	}
	w.wants(w.EndKey(w.ctx, w.agency, w.manager, "nothing"), "not_found")
	w.ok(w.EndKey(w.ctx, w.agency, w.manager, s.Keys[0].ID))
	_, err = w.KeyAgency(w.ctx, key)
	w.wants(err, "bad_key")
}

// A new agency has no prices, so its first trip waits for them and is not billed.
func TestStartAgency(t *testing.T) {
	w := setup(t, pretend.Faults{})
	id := "NEW-" + strings.ToUpper(NewID("t"))
	owner := User{ID: w.manager.ID, Role: "manager"}
	w.wants(w.StartAgency(w.ctx, owner, "BAY LINE", "Bay", "America/Chicago", "9000000015"), "bad_id")
	w.wants(w.StartAgency(w.ctx, owner, id, "Bay", "America/Chicago", "1"), "bad_npi")
	w.ok(w.StartAgency(w.ctx, owner, id, "Bay", "America/Chicago", "9000000015"))
	w.wants(w.StartAgency(w.ctx, owner, id, "Bay", "America/Chicago", "9000000015"), "already_here")
	w.agency = id
	w.take("A", "TEST-PAID", nil)
	w.idle()
	w.at("A", "coding/no_price")
	s, err := w.Settings(w.ctx, id, owner)
	w.ok(err)
	w.ok(w.SavePrices(w.ctx, id, owner, s.Seen, map[string]string{"A0429": "1150", "A0425": "22"}))
	w.ok(w.act("A", w.biller, "retry", nil))
	w.idle()
	if len(w.see("A").Claims) != 1 {
		t.Fatalf("%+v", w.see("A"))
	}
}

func TestNPI(t *testing.T) {
	for n, want := range map[string]bool{"1234567893": true, "1234567890": false, "9000000015": true, "123456789": false, "12345678933": false, "12345678a3": false, "": false} {
		if GoodNPI(n) != want {
			t.Error(n, !want)
		}
	}
}
