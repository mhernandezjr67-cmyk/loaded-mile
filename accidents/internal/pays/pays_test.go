package pays

import (
	"slices"
	"strings"
	"testing"
)

func trip(health string, bills ...Bill) *Trip {
	return &Trip{ServiceDate: "2026-03-10", ServiceTime: "14:00", State: "TX", County: "Smith", ChargeCents: 180000, OpenCents: 180000, Health: Health{Kind: health, Name: "Own plan", Assigned: health == "commercial"}, Bills: bills}
}

var crash = Accident{Happened: "yes", Date: "2026-03-10", Kind: "vehicle", AtWork: "no", Auto: Cover{Has: "no"}, Fault: "other", Liable: Cover{Has: "yes", Name: "Other Auto"}}

// poor has Medicaid as well.
func poor(t *Trip) *Trip { t.Health.Medicaid = true; return t }

func with(f func(*Accident)) *Accident { a := crash; f(&a); return &a }

func TestDecide(t *testing.T) {
	late := Bill{Kind: "auto_no_fault", Status: "sent", On: "2026-03-20"}
	for _, x := range []struct {
		name  string
		a     *Accident
		t     *Trip
		c     Case
		today string
		state string
		next  string // kinds of bills to send now
		held  string // a payer that must be held
		ask   string // a question that must be there
	}{
		{"nothing known", &Accident{}, trip("none"), Case{}, "2026-03-12", "ask", "", "health", "happened"},
		{"nobody answered", &Accident{}, trip("none"), Case{AskedOn: "2026-03-12"}, "2026-04-27", "none", "", "", "happened"},
		{"an illness", &Accident{Happened: "no"}, trip("medicare"), Case{}, "2026-03-12", "none", "", "", ""},
		{"work not known", with(func(a *Accident) { a.AtWork = "" }), trip("commercial"), Case{}, "2026-03-12", "ask", "", "health", "at_work"},
		{"at work, insurer known", with(func(a *Accident) { a.AtWork = "yes"; a.Comp = Cover{Has: "yes", Name: "Comp Co"} }), trip("medicare"), Case{}, "2026-03-12", "comp", "workers_comp", "patient", ""},
		{"at work, insurer not known", with(func(a *Accident) { a.AtWork = "yes" }), trip("none"), Case{}, "2026-03-12", "ask", "", "patient", "comp"},
		{"at work, nobody says who insures", with(func(a *Accident) { a.AtWork = "yes" }), trip("none"), Case{AskedOn: "2026-03-12"}, "2026-05-12", "person", "", "patient", "comp"},
		{"employer without insurance", with(func(a *Accident) { a.AtWork = "yes"; a.Comp.Has = "no" }), trip("none"), Case{}, "2026-03-12", "liability", "liability", "", ""},
		{"comp paid", with(func(a *Accident) { a.AtWork = "yes"; a.Comp.Has = "yes" }), trip("commercial", Bill{Kind: "workers_comp", Status: "paid", On: "2026-03-20"}), Case{}, "2026-05-12", "done", "", "patient", ""},
		{"comp says it was not work", with(func(a *Accident) { a.AtWork = "yes"; a.Comp.Has = "yes" }), trip("commercial", Bill{Kind: "workers_comp", Status: "denied", Reason: "not_work", On: "2026-03-20"}), Case{}, "2026-05-12", "health", "health", "liability", ""},
		{"comp refuses for another reason", with(func(a *Accident) { a.AtWork = "yes"; a.Comp.Has = "yes" }), trip("commercial", Bill{Kind: "workers_comp", Status: "denied", Reason: "other", On: "2026-03-20"}), Case{}, "2026-05-12", "person", "", "patient", ""},
		{"comp silent, Medicare", with(func(a *Accident) { a.AtWork = "yes"; a.Comp.Has = "yes" }), trip("medicare", Bill{Kind: "workers_comp", Status: "sent", On: "2026-03-20"}), Case{}, "2026-07-19", "health", "health", "patient", ""},
		{"comp silent one day less", with(func(a *Accident) { a.AtWork = "yes"; a.Comp.Has = "yes" }), trip("medicare", Bill{Kind: "workers_comp", Status: "sent", On: "2026-03-20"}), Case{}, "2026-07-18", "comp", "", "health", ""},
		{"car's insurance not known", with(func(a *Accident) { a.Auto = Cover{} }), trip("medicare"), Case{}, "2026-03-12", "ask", "", "health", "auto"},
		{"car's insurance not known, health plan", with(func(a *Accident) { a.Auto = Cover{} }), trip("commercial"), Case{}, "2026-03-12", "health", "health", "liability", "auto"},
		{"car insured", with(func(a *Accident) { a.Auto = Cover{Has: "yes", Name: "Own Auto"} }), trip("medicare"), Case{}, "2026-03-12", "no_fault", "auto_no_fault", "health", ""},
		{"coverage refused in writing", with(func(a *Accident) { a.Auto = Cover{Has: "yes", PIP: "no"} }), trip("none"), Case{}, "2026-03-12", "liability", "liability", "", ""},
		{"medical payments instead", with(func(a *Accident) { a.Auto = Cover{Has: "yes", PIP: "no", MedPay: "yes"} }), trip("none"), Case{}, "2026-03-12", "no_fault", "auto_no_fault", "", ""},
		{"auto insurer has the bill", with(func(a *Accident) { a.Auto.Has = "yes" }), trip("medicare", late), Case{}, "2026-04-19", "no_fault", "", "health", ""},
		{"auto insurer silent, Medicare, last day", with(func(a *Accident) { a.Auto.Has = "yes"; a.Fault = "nobody" }), trip("medicare", late), Case{}, "2026-07-18", "no_fault", "", "health", ""},
		{"auto insurer silent, Medicare", with(func(a *Accident) { a.Auto.Has = "yes"; a.Fault = "nobody" }), trip("medicare", late), Case{}, "2026-07-19", "health", "health", "patient", ""},
		{"Medicare within 120 days", &crash, trip("medicare"), Case{}, "2026-07-08", "liability", "liability", "health", ""},
		{"Medicare after 120 days", &crash, trip("medicare"), Case{}, "2026-07-09", "choice", "", "patient", "choice"},
		{"Medicare chosen", &crash, trip("medicare", Bill{Kind: "liability", Status: "sent", On: "2026-03-20"}), Case{Choice: "medicare"}, "2026-07-09", "health", "health", "liability", ""},
		{"claim kept", &crash, trip("medicare", Bill{Kind: "liability", Status: "sent", On: "2026-03-20"}), Case{Choice: "keep_claim"}, "2026-07-09", "liability", "", "health", ""},
		{"Medicare's year is over, claim stays", &crash, trip("medicare", Bill{Kind: "liability", Status: "sent", On: "2026-03-20"}), Case{}, "2027-03-11", "liability", "", "patient", ""},
		{"Medicare's year is over, nobody else", with(func(a *Accident) { a.Fault = "nobody" }), trip("medicare"), Case{}, "2027-03-11", "person", "", "patient", ""},
		{"nobody at fault", with(func(a *Accident) { a.Fault = "self" }), trip("medicare"), Case{}, "2026-03-12", "health", "health", "patient", ""},
		{"Medicare has it", &crash, trip("medicare", Bill{Kind: "health", Status: "sent", On: "2026-07-10"}), Case{}, "2026-07-12", "health", "", "liability", ""},
		{"Medicaid, the other side only claimed", &crash, trip("medicaid"), Case{}, "2026-03-12", "health", "health", "patient", ""},
		{"Medicaid, the other side agreed", with(func(a *Accident) { a.Liable.Accepted = true }), trip("medicaid"), Case{}, "2026-03-12", "liability", "liability", "health", ""},
		{"Medicaid, agreed and silent", with(func(a *Accident) { a.Liable.Accepted = true }), trip("medicaid", Bill{Kind: "liability", Status: "sent", On: "2026-03-20"}), Case{}, "2026-07-09", "health", "health", "patient", ""},
		{"Medicaid paid", &crash, trip("medicaid", Bill{Kind: "health", Status: "paid", On: "2026-03-20"}), Case{}, "2026-07-09", "done", "", "patient", ""},
		{"Medicaid too late", &crash, trip("medicaid"), Case{}, "2026-06-14", "person", "", "patient", ""},
		{"Medicare and Medicaid, paid", &crash, trip("medicare_and_medicaid", Bill{Kind: "health", Status: "paid", On: "2026-07-20"}), Case{}, "2026-08-09", "done", "", "patient", ""},
		{"Medicare and Medicaid, refused", with(func(a *Accident) { a.Fault = "nobody" }), trip("medicare_and_medicaid", Bill{Kind: "health", Status: "denied", On: "2026-07-20"}), Case{}, "2026-08-09", "person", "", "patient", ""},
		{"Medicare and Medicaid, the wait for the other side", &crash, trip("medicare_and_medicaid", Bill{Kind: "liability", Status: "sent", On: "2026-03-20"}), Case{Choice: "keep_claim"}, "2026-12-18", "liability", "", "patient", ""},
		{"a plan and Medicaid, paid", &crash, poor(trip("medicare_advantage", Bill{Kind: "health", Status: "paid", On: "2026-07-20"})), Case{}, "2026-08-09", "done", "", "patient", ""},
		{"a plan and Medicaid, the patient has a bill", &crash, poor(trip("commercial", Bill{Kind: "health", Status: "paid", On: "2026-07-20"}, Bill{Kind: "patient", Status: "sent", On: "2026-08-01"})), Case{}, "2026-08-09", "person", "", "patient", ""},
		{"health plan", &crash, trip("commercial"), Case{}, "2026-03-12", "health", "health", "liability", ""},
		{"health plan paid its part", &crash, trip("commercial", Bill{Kind: "health", Status: "paid", On: "2026-03-20"}), Case{}, "2026-05-12", "patient", "patient", "liability", ""},
		{"no insurance, somebody at fault", &crash, trip("none"), Case{}, "2026-03-12", "liability", "liability", "", ""},
		{"no insurance, who insures them", with(func(a *Accident) { a.Liable = Cover{} }), trip("none"), Case{}, "2026-03-12", "ask", "", "", "liable"},
		{"no insurance at all", with(func(a *Accident) { a.Fault = "nobody" }), trip("none"), Case{}, "2026-03-12", "patient", "patient", "", ""},
		{"the patient's bill comes due", &crash, trip("none", Bill{Kind: "liability", Status: "sent", On: "2026-03-20"}), Case{}, "2026-12-18", "liability", "patient", "", ""},
		{"too late for the patient", with(func(a *Accident) { a.Fault = "nobody" }), trip("none"), Case{}, "2027-02-02", "person", "", "", ""},
		{"two years over", &crash, trip("none", Bill{Kind: "liability", Status: "sent", On: "2026-03-20"}, Bill{Kind: "patient", Status: "sent", On: "2026-12-20"}), Case{}, "2028-03-11", "liability", "", "", "suit"},
		{"a child has longer", &crash, trip("none", Bill{Kind: "liability", Status: "sent", On: "2026-03-20"}, Bill{Kind: "patient", Status: "sent", On: "2026-12-20"}), Case{Turns18On: "2030-01-01"}, "2028-03-11", "liability", "", "", ""},
		{"settled over our lien", with(func(a *Accident) { a.SettledOn = "2026-06-01" }), trip("none"), Case{LienFiledOn: "2026-04-01"}, "2026-06-10", "person", "", "", ""},
		{"settled without a lien", with(func(a *Accident) { a.SettledOn = "2026-06-01" }), trip("none"), Case{}, "2026-06-10", "patient", "patient", "", ""},
		{"on purpose", with(func(a *Accident) { a.Kind = "assault" }), trip("none"), Case{}, "2026-06-10", "patient", "patient", "", ""},
	} {
		p := Decide(x.a, x.t, &x.c, x.today)
		var next []string
		for _, n := range p.Next {
			next = append(next, n.Kind)
		}
		held := x.held == "" || slices.ContainsFunc(p.Hold, func(h Hold) bool { return h.Kind == x.held })
		asks := x.ask == "" || slices.ContainsFunc(p.Questions, func(q Question) bool { return q.Field == x.ask })
		if p.State != x.state || strings.Join(next, " ") != x.next || !held || !asks {
			t.Errorf("%s: %s next %v hold %v ask %v\n   %s", x.name, p.State, next, p.Hold, p.Questions, p.Say)
		}
	}
}

func TestLien(t *testing.T) {
	two := []*Trip{trip("none"), trip("none")}
	two[0].OpenCents, two[0].ChargeCents, two[1].OpenCents, two[1].ChargeCents = 70000, 70000, 60000, 60000
	at := func(f func(*Trip)) []*Trip { x := trip("none"); f(x); return []*Trip{x} }
	for _, x := range []struct {
		name  string
		a     *Accident
		t     []*Trip
		cents int64 // 0 is no lien
		why   string
	}{
		{"never over $1,000", &crash, []*Trip{trip("none")}, 100000, ""},
		{"two rides share the limit", &crash, two, 100000, ""},
		{"the open balance", &crash, at(func(x *Trip) { x.OpenCents = 40000 }), 40000, ""},
		{"a big county", &crash, at(func(x *Trip) { x.County = "Fort Bend County" }), 0, "800,000"},
		{"the third day, earlier in the day", with(func(a *Accident) { a.Time = "15:00" }), at(func(x *Trip) { x.ServiceDate = "2026-03-13" }), 100000, ""},
		{"the third day, too late in the day", with(func(a *Accident) { a.Time = "13:59" }), at(func(x *Trip) { x.ServiceDate = "2026-03-13" }), 0, "72 hours"},
		{"the third day, no time", &crash, at(func(x *Trip) { x.ServiceDate = "2026-03-13" }), 0, "ask time"},
		{"the fourth day", &crash, at(func(x *Trip) { x.ServiceDate = "2026-03-14" }), 0, "72 hours"},
		{"no county", &crash, at(func(x *Trip) { x.County = "" }), 0, "ask county"},
		{"Oklahoma", &crash, at(func(x *Trip) { x.State = "OK" }), 0, "outside Texas"},
		{"nobody at fault", with(func(a *Accident) { a.Fault = "nobody" }), []*Trip{trip("none")}, 0, "at fault"},
		{"on purpose", with(func(a *Accident) { a.Kind = "assault" }), []*Trip{trip("none")}, 0, "on purpose"},
		{"a health plan pays us", &crash, []*Trip{trip("commercial")}, 0, "health plan"},
		{"the plan refused", &crash, []*Trip{trip("commercial", Bill{Kind: "health", Status: "denied"})}, 100000, ""},
		{"Medicare has the bill", &crash, []*Trip{trip("medicare", Bill{Kind: "health", Status: "sent"})}, 0, "has the bill"},
		{"Medicare waits", &crash, []*Trip{trip("medicare")}, 100000, ""},
		{"hurt at work", with(func(a *Accident) { a.AtWork = "yes" }), []*Trip{trip("none")}, 0, "Workers"},
		{"hurt at work without insurance", with(func(a *Accident) { a.AtWork = "yes"; a.Comp.Has = "no" }), []*Trip{trip("none")}, 100000, ""},
		{"already paid out", with(func(a *Accident) { a.SettledOn = "2026-05-01" }), []*Trip{trip("none")}, 0, "before that"},
		{"already paid to us", &crash, at(func(x *Trip) { x.OpenCents = 0 }), 0, ""},
	} {
		v := Lien(x.a, x.t, &Case{}, "2026-03-20")
		got := strings.Join(v.Why, " ")
		if len(v.Ask) > 0 {
			got += " ask " + strings.Join(v.Ask, " ")
		}
		if v.Allowed != (x.cents > 0) || v.Allowed && v.Cents != x.cents || !strings.Contains(got, x.why) {
			t.Errorf("%s: %+v", x.name, v)
		}
	}
}

func TestScreen(t *testing.T) {
	for _, x := range []struct {
		codes, call                       string
		happened, kind, work, place, role string
		private, later                    bool
	}{
		{"S06.0X1A V43.52XA Y99.8 Y92.410", "traffic_accident", "yes", "vehicle", "no", "street", "driver", false, false},
		{"S72.001A W18.30XA Y92.009", "fall", "yes", "fall", "", "", "", false, false},
		{"S72.001A W18.30XA Y92.512", "", "yes", "fall", "", "business", "", false, false},
		{"S82.201A V03.10XA", "", "yes", "vehicle", "", "", "on_foot_or_bike", false, false},
		{"S61.411A W31.1XXA Y99.0", "industrial_accident", "yes", "other", "yes", "", "", false, false},
		{"S51.851A W54.0XXA", "animal_bite", "yes", "animal", "", "", "", false, false},
		{"S01.01XA Y04.0XXA", "", "yes", "assault", "", "", "", false, false},
		{"S72.001A", "sick_person", "", "", "", "", "", false, false},
		{"S72.001D W18.30XD", "transfer", "yes", "fall", "", "", "", false, true},
		{"S09.90XA", "traffic_accident", "yes", "vehicle", "", "", "", false, false},
		{"I21.3 R07.9", "sick_person", "no", "", "", "", "", false, false},
		{"T39.1X2A", "", "no", "", "", "", "", true, false},
		{"S61.512A X78.1XXA", "injury", "no", "", "", "", "", true, false},
		{"T14.91XA", "", "no", "", "", "", "", true, false},
		{"T69.012A", "", "", "", "", "", "", false, false},
		{"T39.1X1A", "", "no", "", "", "", "", false, false},
		{"", "traffic_accident", "yes", "vehicle", "", "", "", false, false},
		{"", "injury", "", "", "", "", "", false, false},
		{"R55", "fall", "", "", "", "", "", false, false},
		{"N18.6 Z99.2", "transfer", "no", "", "", "", "", false, false},
		{"S13.4XXA V23.49XA", "", "yes", "vehicle", "", "", "driver", false, false},
	} {
		h := Screen(Clues{Codes: strings.Fields(x.codes), Call: x.call})
		if h.Happened != x.happened || h.Kind != x.kind || h.AtWork != x.work || h.Place != x.place || h.Role != x.role || h.Private != x.private || h.Later != x.later {
			t.Errorf("%s %s: %+v", x.codes, x.call, h)
		}
	}
}

func TestCounty(t *testing.T) {
	for in, want := range map[string]string{"Bell County": "Bell", " el paso ": "El Paso", "FORT BEND COUNTY": "Fort Bend", "County": "County", "": "", "Deaf  Smith": "Deaf Smith", "ñ": "Ñ", "élan county": "Élan"} {
		if got := County(in); got != want {
			t.Errorf("%q becomes %q", in, got)
		}
	}
}

func TestDates(t *testing.T) {
	for _, x := range [][2]string{{PatientBillBy("2026-03-31"), "2027-02-01"}, {PatientBillBy("2026-01-01"), "2026-12-01"}, {AddMonths("2024-02-29", 12), "2025-02-28"}, {AddMonths("2026-08-31", 18), "2028-02-29"},
		{BusinessDays("2026-03-13", 5), "2026-03-20"}, {BusinessDays("2026-03-14", 5), "2026-03-20"}, {BusinessDays("2026-03-11", 1), "2026-03-12"}} {
		if x[0] != x[1] {
			t.Errorf("%s should be %s", x[0], x[1])
		}
	}
}

// Every combination of facts keeps the rules that must never break.
func TestNever(t *testing.T) {
	n := 0
	covers := []Cover{{}, {Has: "yes", Name: "X"}, {Has: "no"}, {Has: "unknown"}}
	bills := func(kind string) [][]Bill {
		return [][]Bill{nil, {{Kind: kind, Status: "sent", On: "2026-03-20"}}, {{Kind: kind, Status: "paid", On: "2026-03-20", PaidCents: 5000}}, {{Kind: kind, Status: "denied", On: "2026-03-20", Reason: "other"}}, {{Kind: kind, Status: "denied", On: "2026-03-20", Reason: "not_work"}}}
	}
	for _, kind := range []string{"", "vehicle", "fall", "assault"} {
		for _, work := range []string{"", "yes", "no"} {
			for _, fault := range []string{"", "other", "nobody"} {
				for _, comp := range covers[:3] {
					for _, auto := range covers {
						for _, lia := range []Cover{{}, {Has: "yes", Name: "L"}, {Has: "yes", Name: "L", Accepted: true}, {Has: "no"}} {
							for _, health := range append([]string{"medicare_advantage+", "commercial+"}, HealthKinds...) {
								for bi, group := range [][][]Bill{bills("workers_comp"), bills("auto_no_fault")[:4], bills("liability")[:4], bills("health")[:4], bills("patient")[:2]} {
									for _, b := range group {
										if bi > 0 && b == nil {
											continue
										}
										for _, today := range []string{"2026-03-12", "2026-07-20", "2027-02-20", "2028-06-01"} {
											for _, c := range []Case{{AskedOn: "2026-03-11"}, {AskedOn: "2026-03-11", Unanswered: true, Choice: "medicare"}} {
												a := &Accident{Happened: "yes", Date: "2026-03-10", Kind: kind, AtWork: work, Fault: fault, Comp: comp, Auto: auto, Liable: lia, Place: "street"}
												tr := trip(strings.TrimSuffix(health, "+"), b...)
												tr.Health.Medicaid = strings.HasSuffix(health, "+")
												p := Decide(a, tr, &c, today)
												n++
												bad := func(why string) {
													t.Fatalf("%s\n%+v\n%+v\n%+v\n%s\n%+v", why, a, tr, c, today, p)
												}
												kinds := map[string]bool{}
												for _, x := range p.Next {
													if kinds[x.Kind] {
														bad("the same bill twice")
													}
													kinds[x.Kind] = true
												}
												for _, h := range p.Hold {
													if kinds[h.Kind] {
														bad("told to send a bill and to hold it")
													}
												}
												wc := tr.bill("workers_comp")
												atWork := work == "yes" && comp.Has != "no" && !(wc != nil && wc.Status == "denied" && wc.Reason == "not_work")
												v := Lien(a, []*Trip{tr}, &c, today)
												switch {
												case p.Say == "" || !slices.Contains(States, p.State):
													bad("no words or no state")
												case kinds["patient"] && (strings.Contains(health, "medicaid") || tr.Health.Medicaid):
													bad("a Medicaid patient gets a bill")
												case kinds["patient"] && atWork:
													bad("an injured worker gets a bill")
												case kinds["health"] && kinds["liability"]:
													bad("two payers are asked for the same money")
												case kinds["liability"] && fault != "other":
													bad("a claim against nobody")
												case p.State == "ask" && (len(p.Questions) == 0 || c.Unanswered || today > "2026-04-26"):
													bad("waits without end")
												case (p.State == "comp" || p.State == "no_fault") && len(p.Next) == 0 && len(p.Clock) == 0:
													bad("waits without a day to look again")
												case p.State == "choice" && !strings.Contains(health, "medicare"), p.State == "choice" && strings.HasPrefix(health, "medicare_advantage"):
													bad("a choice only Medicare gives")
												case health == "none" && kinds["health"]:
													bad("a bill to insurance the patient does not have")
												case v.Allowed && (fault != "other" || kind == "assault" || atWork || v.Cents > LienCap || v.Cents <= 0):
													bad("a lien that does not exist")
												case v.Allowed && health != "none" && b != nil && b[0].Kind == "health" && b[0].Status != "denied":
													bad("a lien beside a bill to the patient's own coverage")
												case v.Allowed && p.State == "health":
													bad("a lien beside a bill that goes to the patient's own coverage")
												case kinds["patient"] && today > "2027-02-01":
													bad("a first bill to the patient after the last day")
												}
											}
										}
									}
								}
							}
						}
					}
				}
			}
		}
	}
	t.Logf("%d combinations", n)
}
