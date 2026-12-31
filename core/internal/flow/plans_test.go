package flow_test

import (
	"strings"
	"testing"

	. "loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
)

func TestContractsOnFile(t *testing.T) {
	w := setup(t, pretend.Faults{})
	seen := func() string {
		t.Helper()
		s, err := w.Settings(w.ctx, w.agency, w.manager)
		w.ok(err)
		return s.Seen
	}
	save := func(id string, f Form) error { return w.SavePlan(w.ctx, w.agency, w.manager, seen(), id, f) }
	plans := func() []Plan { s, _ := w.Settings(w.ctx, w.agency, w.manager); return s.Plans }

	for code, f := range map[string]Form{
		"bad_name": {"kind": "commercial", "names": " \n--\n", "source": "x", "filing": "90"}, "need_source": {"kind": "commercial", "names": "Acme", "filing": "90"},
		"says_nothing": {"kind": "commercial", "names": "Acme", "source": "x"}, "bad_value": {"kind": "medicare", "names": "Acme", "source": "x", "filing": "90"},
	} {
		w.wants(save("", f), code)
	}
	for _, days := range []string{"9", "x", "-90", "90.5", "9000"} {
		w.wants(save("", Form{"kind": "commercial", "names": "Acme", "source": "x", "filing": days}), "bad_value")
	}

	planned := func(id, name, payerID string, contract obj) {
		w.take(id, "", func(o obj) {
			o["call"] = obj{"immediate_response": false, "repetitive": false}
			o["patient"].(obj)["last_name"] = "Terms" + id
			p := obj{"kind": "commercial", "name": name, "member_id": "TEST-SLOWAUTH-" + id, "office_ally_payer_id": payerID}
			if contract != nil {
				p["contract"] = contract
			}
			o["payers"] = []any{p}
		})
	}
	w.ok(save("", Form{"kind": "commercial", "names": "Acme Health\r\nACME, Inc.", "payer_id": "AC123", "source": "2026 contract", "authorization": "no", "filing": "180", "appeal": "60"}))
	planned("NAME", "acme inc", "", nil)
	planned("NUMBER", "A. H.", "ac123", nil)
	planned("OTHER", "Other Health", "", nil)
	planned("CHART", "Acme Health", "", obj{"source": "a newer one", "authorization_for_non_emergency": true}) // the chart comes first
	planned("NOWHERE", "Acme Health", "", obj{"source": "", "authorization_for_non_emergency": true})          // it does not say where it was read
	planned("TERM", "Acme Health", "", obj{"source": "", "authorization_for_non_emergency": true, "term_sources": obj{"authorization_for_non_emergency": "page 3"}})
	w.idle()
	for id, want := range map[string]string{"NAME": "awaiting_payment", "NUMBER": "awaiting_payment", "OTHER": "authorization", "CHART": "authorization", "NOWHERE": "awaiting_payment", "TERM": "authorization"} {
		if got := w.see(id).Stage; got != want {
			t.Errorf("%s is at %s, want %s", id, got, want)
		}
	}
	w.wants(save("", Form{"kind": "commercial", "names": "Other name\nacme-health", "source": "x", "filing": "90"}), "listed_twice")
	w.ok(save("", Form{"kind": "medicare_advantage", "names": "Acme Health", "source": "x", "filing": "90"})) // another kind is another contract

	// The last day to file and to appeal, now and after the contract changes.
	late := func(o obj) {
		o["payers"] = []any{obj{"kind": "commercial", "name": "Acme Health", "member_id": "TEST-DENY"}}
	}
	w.take("DENY", "", late)
	w.days(25)
	w.at("DENY", "appeal/denied")
	k := w.see("DENY").Waiting
	c := w.count("SELECT 60 - (act_by - answered_on) FROM tasks k JOIN claims c USING (agency_id, trip_id) WHERE agency_id=$1 AND trip_id='DENY' AND closed_at IS NULL")
	if c != 0 || !strings.Contains(k.Detail, "By the contract, appeals are taken until "+k.ActBy) {
		t.Fatalf("%+v %d", k, c)
	}
	acme := plans()[0]
	w.ok(save(acme.ID, Form{"kind": "commercial", "names": "Acme Health", "source": "2027 contract", "appeal": "90", "filing": "60"}))
	if n := w.count("SELECT act_by - answered_on FROM tasks k JOIN claims c USING (agency_id, trip_id) WHERE agency_id=$1 AND trip_id='DENY' AND closed_at IS NULL"); n != 90 {
		t.Error("a trip that waits kept the old last day:", n)
	}

	// Too late by the ordinary rule. Then somebody writes down what the contract says.
	w.take("LATE", "", func(o obj) {
		o["date_of_service"] = w.now.AddDate(0, 0, -110).Format("2006-01-02")
		o["payers"] = []any{obj{"kind": "commercial", "name": "Slow Plan", "member_id": "TEST-SILENT"}}
	})
	w.idle()
	w.at("LATE", "filing/too_late_to_file")
	w.ok(save("", Form{"kind": "commercial", "names": "Slow Plan", "source": "letter", "filing": "180"}))
	w.ok(w.act("LATE", w.biller, "retry", nil))
	w.idle()
	w.at("LATE", "awaiting_payment")

	w.wants(w.EndPlan(w.ctx, w.agency, w.manager, seen(), "nothing"), "not_found")
	w.wants(w.EndPlan(w.ctx, w.agency, w.biller, seen(), acme.ID), "role")
	w.ok(w.EndPlan(w.ctx, w.agency, w.manager, seen(), acme.ID))
	if n := w.count("SELECT count(*) FROM tasks WHERE agency_id=$1 AND trip_id='DENY' AND closed_at IS NULL AND act_by IS NOT NULL"); n != 0 || len(plans()) != 2 {
		t.Error("the contract is gone, but its last day stayed")
	}
}
