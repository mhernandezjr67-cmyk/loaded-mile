// Package fake fills an empty database with a made-up company, so that the screen has something on it. Every name,
// number and event is invented.
package fake

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"loadedmile/safeguards/rule"
	"loadedmile/safeguards/store"
	"loadedmile/safeguards/work"
)

// People of the made-up company. They are those of the part access.
func People(now time.Time) []work.Person {
	ago := func(days int) time.Time { return now.AddDate(0, 0, -days) }
	at := func(days int) *time.Time { t := ago(days); return &t }
	p := func(id, name, state string, added int, seen *time.Time, keys int, grants ...work.Grant) work.Person {
		return work.Person{UserID: id, Name: name, State: state, Grants: grants, AddedAt: ago(added), SeenAt: seen, Passkeys: keys}
	}
	left := p("obaker", "O. Baker", "removed", 400, at(41), 0)
	left.RemovedAt = at(40)
	return []work.Person{
		p("msalinas", "M. Salinas", "active", 700, at(0), 1, work.Grant{Role: "owner", AgencyID: "*"}), p("dreyes", "D. Reyes", "active", 500, at(1), 1, work.Grant{Role: "biller", AgencyID: "*"}),
		p("kpham", "K. Pham", "active", 300, at(0), 0, work.Grant{Role: "biller", AgencyID: "BAY"}, work.Grant{Role: "biller", AgencyID: "CFA"}), p("jwhitcomb", "J. Whitcomb", "active", 380, at(120), 0, work.Grant{Role: "auditor", AgencyID: "*"}),
		p("tnguyen", "T. Nguyen", "active", 12, at(0), 0, work.Grant{Role: "dispatcher", AgencyID: "AGY-CEDAR"}), left,
	}
}

// Demo adds a company with something in every state.
func Demo(ctx context.Context, s *store.Store) error {
	have, err := s.All(ctx)
	if err != nil {
		return err
	}
	if len(have) > 0 {
		return errors.New("this database has entries already. Use an empty one")
	}
	const by = "M. Salinas (made up)"
	now, today := s.Now(), s.Today()
	ago := func(n int) string { return work.Add(today, -n) }
	ids := map[string]string{}
	put := func(kind, as string, x any) {
		if err != nil {
			return
		}
		var b []byte
		if b, err = json.Marshal(x); err != nil {
			return
		}
		var got *store.Saved
		if got, err = s.Save(ctx, by, kind, 0, b); err == nil && as != "" {
			ids[as] = got.ID
		}
	}
	all := []string{}
	for _, c := range rule.Clauses {
		all = append(all, c.ID)
	}
	put("company", "", work.Settings{Company: "Sample Billing LLC (made up)", Official: "M. Salinas", Contact: "555-010-0100", Since: ago(700), Every: map[string]int{}, Who: map[string]string{"log_read": "M. Salinas", "people_review": "M. Salinas", "malware": "D. Reyes", "reminder": "D. Reyes", "risk_analysis": "M. Salinas"}, Courses: []string{"Patients' privacy", "Safe computers and passwords"}, Again: 365, New: 30})
	for _, c := range []work.Contract{
		{Kind: "agency", AgencyID: "BAY", Party: "Bayline EMS (made up)", What: "We bill for their ambulance trips.", SignedOn: ago(690), TellDays: 10, Clauses: all, Paper: "Contracts folder, 1"},
		{Kind: "agency", AgencyID: "CFA", Party: "Cedar Fork Fire & EMS (made up)", What: "We bill for their ambulance trips.", SignedOn: ago(420), EndsOn: work.Add(today, 35), TellDays: 5, Clauses: all, Paper: "Contracts folder, 2"},
		{Kind: "helper", Party: "Sample Clearinghouse (made up)", What: "Takes our claim files to the payers.", SignedOn: ago(680), TellDays: 30, Clauses: all[:6], Paper: "Contracts folder, 11"},
		{Kind: "helper", Party: "Sample Mail House (made up)", What: "Printed and mailed patient bills.", SignedOn: ago(600), Clauses: all, Paper: "Contracts folder, 12", EndedOn: ago(60)},
	} {
		put("contract", "", c)
	}
	for _, x := range []struct {
		id        string
		one, two  int
		sign, ref bool
	}{{"msalinas", 200, 190, true, true}, {"dreyes", 340, 345, true, true}, {"kpham", 380, 90, true, true}, {"jwhitcomb", 100, 100, true, false}, {"obaker", 390, 390, true, true}} {
		put("taught", "", work.Taught{UserID: x.id, What: "course", Course: "Patients' privacy", On: ago(x.one), Paper: "Certificate"})
		put("taught", "", work.Taught{UserID: x.id, What: "course", Course: "Safe computers and passwords", On: ago(x.two), Paper: "Certificate"})
		if x.sign {
			put("taught", "", work.Taught{UserID: x.id, What: "agreement", On: ago(x.one), Paper: "Personnel folder"})
		}
		if x.ref {
			put("taught", "", work.Taught{UserID: x.id, What: "clearance", On: ago(x.one), Paper: "Personnel folder"})
		}
	}
	for _, r := range []work.Risk{
		{What: "Somebody opens a false email and gives away a password", Where: "Everywhere", Likely: 3, Harm: 2, Now: "A second proof is always asked for.", Plan: "Passkeys for everyone, because they cannot be given away.", Who: "D. Reyes", DueOn: work.Add(today, 45), State: "open"},
		{What: "A laptop is stolen from a car", Where: "Home office", Likely: 2, Harm: 3, Now: "Disks are encrypted. Nothing is kept on the laptop.", State: "reduced"},
		{What: "The building burns down with the server and the copies", Where: "Office", Likely: 1, Harm: 3, Now: "Copies are made four times a day.", Plan: "A second copy in another town.", Who: "M. Salinas", DueOn: ago(8), State: "open"},
		{What: "Somebody looks up a neighbor's trip", Where: "Office", Likely: 2, Harm: 1, Now: "Every look is in the log, and a hundred looks in an hour raise an alert.", State: "reduced"},
		{What: "A visitor reads a screen", Where: "Office", Likely: 1, Harm: 1, State: "accepted", Reason: "Visitors come twice a year and are never alone."},
	} {
		put("risk", "", r)
	}
	put("incident", "lost", work.Incident{On: ago(75), FoundOn: ago(74), What: "A phone was left in a taxi.", Done: "It was locked and wiped from afar the same evening.", Records: "no", ClosedOn: ago(70), Learned: "Phones lock after one minute now."})
	put("incident", "", work.Incident{On: ago(6), FoundOn: ago(5), What: "D. Reyes opened an attachment in a false email.", Done: "The laptop was taken off the network.", Records: "unknown"})
	for _, d := range []work.Device{
		{Kind: "laptop", Name: "Laptop 1", Serial: "SMPL-001", UserID: "msalinas", Encrypted: true, CheckedOn: ago(80), GotOn: ago(600)}, {Kind: "laptop", Name: "Laptop 2", Serial: "SMPL-002", UserID: "dreyes", Encrypted: true, CheckedOn: ago(80), GotOn: ago(500)},
		{Kind: "desktop", Name: "Desk 3", Serial: "SMPL-003", UserID: "kpham", GotOn: ago(300)}, {Kind: "laptop", Name: "Laptop 4", Serial: "SMPL-004", UserID: "obaker", Encrypted: true, CheckedOn: ago(200), GotOn: ago(390)},
		{Kind: "phone", Name: "Phone 1", Serial: "SMPL-010", Encrypted: true, CheckedOn: ago(400), GotOn: ago(500), GoneOn: ago(75), Gone: "lost", Proof: "Incident " + ids["lost"]}, {Kind: "disk", Name: "Old backup disk", Serial: "SMPL-020", GotOn: ago(690), GoneOn: ago(210), Gone: "shredded", Proof: "Certificate 4471 (made up)"},
	} {
		put("device", "", d)
	}
	for _, p := range []work.Policy{
		{Title: "Who may see what", Covers: []string{"access", "sanctions"}, Version: "3", Paper: "Policies folder, 1", ApprovedBy: "M. Salinas", ApprovedOn: ago(650), ReadOn: ago(200)}, {Title: "When something goes wrong", Covers: []string{"incidents", "emergency"}, Version: "2", Paper: "Policies folder, 2", ApprovedBy: "M. Salinas", ApprovedOn: ago(345)},
		{Title: "At your desk, here and at home", Covers: []string{"workplace"}, Version: "1", Paper: "Policies folder, 3", ApprovedBy: "M. Salinas", ApprovedOn: ago(400)}, {Title: "Old machines and papers", Covers: []string{"disposal"}, Version: "1", Paper: "Policies folder, 4", ApprovedBy: "M. Salinas", ApprovedOn: ago(120)},
	} {
		put("policy", "", p)
	}
	for _, r := range []work.Round{
		{Duty: "risk_analysis", On: ago(300), Note: "Five risks. Two new ones since last year."}, {Duty: "evaluation", On: ago(290), Note: "Went through all points. The second copy is still missing."}, {Duty: "people_review", On: ago(180), Note: "All fit."}, {Duty: "people_review", On: ago(95), Note: "O. Baker's access was still open for a day after he left. It is closed now."},
		{Duty: "log_read", On: ago(52), Note: "Three alerts, all harmless."}, {Duty: "log_read", On: ago(21), Note: "One alert: K. Pham signed in from a hotel. Asked, and it was so."}, {Duty: "reminder", On: ago(70), Note: "False emails about unpaid tolls."}, {Duty: "malware", On: ago(80), Note: "All on. Laptop 2 needed an update."}, {Duty: "plan_tried", On: ago(280), Note: "Nobody knew where the paper forms lie. They are in the grey cabinet now."}, {Duty: "disk", On: ago(150), Note: "Looked: the server's disk is encrypted."},
	} {
		put("round", "", r)
	}
	put("decision", "", work.Decision{ID: "164.308(a)(4)(ii)(A)", Choice: "not_us", Words: "We have no clearinghouse of our own. Claims go through another company."})
	put("decision", "", work.Decision{ID: "164.310(a)(2)(iv)", Choice: "instead", Words: "We rent the office, and the landlord keeps the record of locks and doors. We ask for it once a year."})
	if err != nil {
		return err
	}
	return Prove(ctx, s, now)
}

// Prove puts in what the other parts would show.
func Prove(ctx context.Context, s *store.Store, now time.Time) error {
	a := work.Access{At: now, People: People(now), Agencies: []work.Agency{{AgencyID: "BAY", Name: "Bayline EMS (made up)"}, {AgencyID: "CFA", Name: "Cedar Fork Fire & EMS (made up)"}, {AgencyID: "NLM", Name: "Northline Medical Transport (made up)"}}, IdleMinutes: 15, LongestHour: 12, Failed30: 9, Refused30: 2}
	a.Alerts.Closed30, a.Log.Lines, a.Log.SealedAt, a.Log.Checked = 3, 81234, &now, true
	o := work.Ops{At: now, Testing: true, Backup: &work.Attempt{OK: true, Good: now.Add(-3 * time.Hour)}}
	if err := json.Unmarshal([]byte(`{"restoreTest":{"at":"`+now.Add(-9*time.Hour).UTC().Format(time.RFC3339)+`","ok":true,"rows":553310,"tables":328}}`), &o); err != nil {
		return err
	}
	return errors.Join(s.Proof(ctx, "access", a, ""), s.Proof(ctx, "ops", o, ""), s.Proof(ctx, "privacy", work.Breaches{At: now, Open: 1}, ""))
}
