package engine_test

import (
	"testing"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

func TestWhoMayBeOnTheList(t *testing.T) {
	b := empty(t)
	one := func(id, name, pass string, may ...string) engine.PeopleSetIn {
		return engine.PeopleSetIn{People: []engine.PersonIn{{PersonID: id, Name: name, May: may, Passphrase: pass}}}
	}
	for want, in := range map[string]engine.PeopleSetIn{
		"looks like a program":  one("auto", "Automated Approver", "a long passphrase", "manage"),
		"first and last name":   one("bob", "Bob", "a long passphrase", "manage"),
		"not a permission":      one("bob", "Bob Tran", "a long passphrase", "everything"),
		"at least 12":           one("bob", "Bob Tran", "short", "manage"),
		"at least one active":   one("bob", "Bob Tran", "a long passphrase", "claims"),
		"cannot be a person_id": one("bob tran", "Bob Tran", "a long passphrase", "manage"),
	} {
		_, err := b.PeopleSet(in)
		refused(t, err, want)
	}
	must[engine.PeopleOut](t)(b.PeopleSet(sample.People()))

	// From now on only a manager may change the list.
	_, err := b.PeopleSet(one("eve", "Eve Moss", "a long passphrase", "refunds"))
	refused(t, err, "a person must do this")
	in := one("eve", "Eve Moss", "a long passphrase", "refunds")
	in.Signer = sample.Sign("sam")
	_, err = b.PeopleSet(in)
	refused(t, err, `"manage" permission`)

	// A person who left can no longer sign.
	in = engine.PeopleSetIn{Signer: sample.Sign("maria"), People: []engine.PersonIn{{PersonID: "sam", Name: "Sam Whitlock", May: []string{"refunds"}, Active: sample.No()}}}
	must[engine.PeopleOut](t)(b.PeopleSet(in))
	_, err = b.PassphraseChange(engine.PassphraseIn{Signer: sample.Sign("sam"), New: "another long one"})
	refused(t, err, "not on the people list")

	// Refused tries stay in the log.
	if n := len(must[engine.LogOut](t)(b.Log(engine.LogIn{Action: "signature_refused"})).Entries); n != 2 {
		t.Errorf("two signatures were refused, and the log has %d", n)
	}
}

func TestPassphraseChange(t *testing.T) {
	b := empty(t)
	must[engine.PeopleOut](t)(b.PeopleSet(sample.People()))
	must[engine.PersonView](t)(b.PassphraseChange(engine.PassphraseIn{Signer: sample.Sign("ines"), New: "only I know this"}))
	_, err := b.PassphraseChange(engine.PassphraseIn{Signer: sample.Sign("ines"), New: "something else"})
	refused(t, err, "is wrong")
	must[engine.PersonView](t)(b.PassphraseChange(engine.PassphraseIn{Signer: engine.Signer{By: "ines", Passphrase: "only I know this"}, New: "something else"}))
}

func TestSettings(t *testing.T) {
	b := staffed(t)
	s := must[engine.Settings](t)(b.Settings(engine.SettingsIn{}))
	s.SampleSize = 5
	_, err := b.Settings(engine.SettingsIn{Signer: sample.Sign("sam"), Settings: &s})
	refused(t, err, `"manage" permission`)
	must[engine.Settings](t)(b.Settings(engine.SettingsIn{Signer: sample.Sign("maria"), Settings: &s}))
	if got := must[engine.Settings](t)(b.Settings(engine.SettingsIn{})); got.SampleSize != 5 {
		t.Errorf("the sample size is %d", got.SampleSize)
	}
	s.SampleSize = 0
	_, err = b.Settings(engine.SettingsIn{Signer: sample.Sign("maria"), Settings: &s})
	refused(t, err, "every setting")
}
