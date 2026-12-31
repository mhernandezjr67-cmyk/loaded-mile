package work

import (
	"encoding/json"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/safeguards/rule"
)

const today = "2027-03-01"

var now = time.Date(2027, 3, 1, 18, 0, 0, 0, time.UTC)

func ago(n int) string { return Add(today, -n) }

func clauses() (out []string) {
	for _, c := range rule.Clauses {
		out = append(out, c.ID)
	}
	return
}

// fine is a company where everything is in order.
func fine() Input {
	at := func(days int) *time.Time { t := now.AddDate(0, 0, -days); return &t }
	a := &Access{At: now, People: []Person{{UserID: "own", Name: "Own Er", State: "active", Grants: []Grant{{"owner", "*"}}, AddedAt: *at(400), SeenAt: at(1), Passkeys: 1}, {UserID: "bil", Name: "Bill Er", State: "active", Grants: []Grant{{"biller", "BAY"}}, AddedAt: *at(300), SeenAt: at(2)}, {UserID: "gone", Name: "Go Ne", State: "removed", AddedAt: *at(500), RemovedAt: at(50)}}, Agencies: []Agency{{"BAY", "Bayline"}}, IdleMinutes: 15, LongestHour: 12}
	a.Log.Lines, a.Log.SealedAt, a.Log.Checked = 100, at(0), true
	o := &Ops{At: now, Backup: &Attempt{Good: now.Add(-time.Hour)}, Second: &Attempt{Good: now.Add(-time.Hour)}, AlertsTo: []string{"email"}}
	json.Unmarshal([]byte(`{"restoreTest":{"at":"2027-03-01T08:00:00Z","ok":true,"rows":5,"tables":2},"sites":[{"url":"https://a.example"}]}`), o) //nolint:errcheck // written above
	in := Input{Today: today, Zone: "America/Chicago", First: ago(400), Trouble: map[string]string{}, Access: a, Ops: o, Breaches: &Breaches{At: now}, Settings: Settings{Company: "C", Official: "Own Er", Since: ago(400), Courses: []string{"Privacy", "Safety"}, Again: 365, New: 30, Who: map[string]string{}},
		Contracts: []Contract{{ID: "C-1", Kind: "agency", AgencyID: "BAY", Party: "Bayline", SignedOn: ago(300), Clauses: clauses(), Paper: "x"}, {ID: "C-2", Kind: "helper", Party: "House", SignedOn: ago(300), Clauses: clauses(), Paper: "x"}},
		Risks:     []Risk{{ID: "R-1", What: "Fire", Likely: 1, Harm: 3, State: "reduced", Now: "x"}}, Devices: []Device{{ID: "D-1", Name: "Laptop", Kind: "laptop", Encrypted: true, UserID: "own", GotOn: ago(100)}},
		Decisions: []Decision{{ID: "164.308(a)(4)(ii)(A)", Choice: "not_us", Words: "x"}}}
	for _, t := range Topics {
		in.Policies = append(in.Policies, Policy{ID: "P-" + t[0], Title: t[1], Covers: []string{t[0]}, ApprovedOn: ago(100)})
	}
	for _, id := range []string{"own", "bil"} {
		in.Taught = append(in.Taught, Taught{UserID: id, What: "course", Course: "Privacy", On: ago(100)}, Taught{UserID: id, What: "course", Course: "Safety", On: ago(100)}, Taught{UserID: id, What: "agreement", On: ago(900)}, Taught{UserID: id, What: "clearance", On: ago(900)})
	}
	for _, d := range duties {
		in.Rounds = append(in.Rounds, Round{Duty: d.ID, On: ago(10), Note: "x"})
	}
	return in
}

func state(v *View, ref string) string {
	for _, p := range v.Points {
		if p.Ref == ref {
			return p.State
		}
	}
	return "no such point"
}

func TestWhenAllIsWell(t *testing.T) {
	v := Look(fine(), now)
	if v.Counts[Good] != 61 || v.Counts[Decided] != 1 || len(v.Todo) != 0 {
		for _, p := range v.Points {
			if p.State != Good {
				t.Error(p.Ref, p.State, p.Shown)
			}
		}
		t.Fatal(v.Counts, v.Todo)
	}
}

// One thing is broken at a time. It has to show at its point, and somebody has to be told.
func TestOneThingBroken(t *testing.T) {
	at := func(days int) *time.Time { x := now.AddDate(0, 0, -days); return &x }
	for name, x := range map[string]struct {
		do    func(*Input)
		ref   string
		state string
		todo  string // part of what somebody is told. "-" for nothing
	}{
		"backup 26 hours old":        {func(i *Input) { i.Ops.Backup.Good = now.Add(-26 * time.Hour) }, "164.308(a)(7)(ii)(A)", Bad, "copied every day"},
		"backup 24 hours old":        {func(i *Input) { i.Ops.Backup.Good = now.Add(-24 * time.Hour) }, "164.308(a)(7)(ii)(A)", Good, "-"},
		"no backup ever":             {func(i *Input) { i.Ops.Backup = nil }, "164.310(d)(2)(iv)", Bad, "copied every day"},
		"no second copy":             {func(i *Input) { i.Ops.Second = nil }, "164.308(a)(7)(ii)(A)", Bad, "second copy"},
		"a second copy 50 hours old": {func(i *Input) { i.Ops.Second.Good = now.Add(-50 * time.Hour) }, "164.308(a)(7)(ii)(A)", Bad, "second copy"},
		"another round does not help": {func(i *Input) {
			json.Unmarshal([]byte(`[{"at":"2027-02-21T15:00:00Z"}]`), &i.Access.Emergencies) //nolint:errcheck // written here
			i.Rounds = append(i.Rounds, Round{Duty: "walk", On: today, Note: "x"})
		}, "164.312(a)(2)(ii)", Bad, "emergency"},
		"a new person, day 30": {func(i *Input) {
			i.Access.People = append(i.Access.People, Person{UserID: "new", Name: "New", State: "active", Grants: []Grant{{"crew", "BAY"}}, AddedAt: *at(30), SeenAt: at(1)})
		}, "164.308(a)(3)(ii)(B)", Unknown, "was not checked"},
		"a copy that did not come back": {func(i *Input) { i.Ops.Test.OK = false; i.Ops.Test.Error = "row 7 differs" }, "164.308(a)(7)(ii)(B)", Bad, "tried on an empty server"},
		"no try for four days":          {func(i *Input) { i.Ops.Test.At = now.AddDate(0, 0, -4) }, "164.312(c)(2)", Bad, "tried on an empty server"},
		"alarms to nobody":              {func(i *Input) { i.Ops.AlertsTo = nil }, "164.308(a)(6)(ii)", Bad, "Alarms"},
		"alarms that do not go out":     {func(i *Input) { i.Ops.AlertsNo = "refused" }, "164.308(a)(6)(ii)", Bad, "Alarms"},
		"a page without https":          {func(i *Input) { i.Ops.Sites[0].URL = "http://a.example" }, "164.312(e)(1)", Bad, "HTTPS"},
		"no pages, on a server":         {func(i *Input) { i.Ops.Sites = nil }, "164.312(e)(2)(i)", Bad, "HTTPS"},
		"no pages, on trial":            {func(i *Input) { i.Ops.Sites, i.Ops.Testing = nil, true }, "164.312(e)(1)", Unknown, "-"},
		"plain pages, on trial":         {func(i *Input) { i.Ops.Sites[0].URL, i.Ops.Testing = "http://127.0.0.1:8100", true }, "164.312(e)(1)", Unknown, "-"},
		"ops silent for 49 hours":       {func(i *Input) { i.Ops.At = now.Add(-49 * time.Hour) }, "164.308(a)(7)(ii)(B)", Unknown, "makes the copies"},
		"ops never connected":           {func(i *Input) { i.Ops = nil }, "164.308(a)(7)(ii)(A)", Unknown, "makes the copies"},
		"access silent":                 {func(i *Input) { i.Access.At = now.Add(-49 * time.Hour) }, "164.312(a)(1)", Unknown, "Connect the sign-in"},
		"access never connected":        {func(i *Input) { i.Access = nil }, "164.312(b)", Unknown, "Connect the sign-in"},
		"access that refused us":        {func(i *Input) { i.Trouble["access"] = "It did not take our key." }, "164.312(d)", Unknown, "Connect the sign-in"},
		"a changed log":                 {func(i *Input) { i.Access.Log.Trouble = "line 7 is missing" }, "164.312(b)", Bad, "who changed the log"},
		"a log nobody sealed":           {func(i *Input) { i.Access.Log.SealedAt = at(1) }, "164.312(c)(1)", Bad, ""},
		"a log that was not read":       {func(i *Input) { i.Access.Log.Checked = false }, "164.312(b)", Unknown, "-"},
		"a screen of somebody who left": {func(i *Input) { i.Access.LeftOpen = 1 }, "164.308(a)(3)(ii)(C)", Bad, "people who left"},
		"an unused access":              {func(i *Input) { i.Access.People[1].SeenAt = at(91) }, "164.308(a)(4)(ii)(C)", Bad, "does not need access"},
		"used 89 days ago":              {func(i *Input) { i.Access.People[1].SeenAt = at(89) }, "164.308(a)(4)(ii)(C)", Good, "-"},
		"never used, old":               {func(i *Input) { i.Access.People[1].SeenAt = nil }, "164.308(a)(3)(ii)(C)", Bad, "does not need access"},
		"active without a job":          {func(i *Input) { i.Access.People[1].Grants = nil }, "164.312(a)(1)", Bad, ""},
		"no owner":                      {func(i *Input) { i.Access.People[0].Grants[0].Role = "biller" }, "164.308(a)(4)(ii)(B)", Bad, ""},
		"a screen open for an hour":     {func(i *Input) { i.Access.IdleMinutes = 60 }, "164.312(a)(2)(iii)", Bad, ""},
		"an alert eight days old":       {func(i *Input) { i.Access.Alerts.Open, i.Access.Alerts.Oldest = 1, at(8) }, "164.308(a)(5)(ii)(C)", Bad, "alerts"},
		"an alert six days old":         {func(i *Input) { i.Access.Alerts.Open, i.Access.Alerts.Oldest = 1, at(6) }, "164.308(a)(5)(ii)(C)", Good, "-"},
		"emergency nobody looked at":    {func(i *Input) { json.Unmarshal([]byte(`[{"at":"2027-02-21T15:00:00Z"}]`), &i.Access.Emergencies) }, "164.312(a)(2)(ii)", Bad, "emergency"}, //nolint:errcheck // written here
		"emergency looked at since":     {func(i *Input) { json.Unmarshal([]byte(`[{"at":"2027-02-18T15:00:00Z"}]`), &i.Access.Emergencies) }, "164.312(a)(2)(ii)", Good, "-"},        //nolint:errcheck // written here
		"a breach with a missed day":    {func(i *Input) { i.Breaches.Open, i.Breaches.Late = 1, 1 }, "164.308(a)(6)(ii)", Bad, "breach"},
		"nobody responsible":            {func(i *Input) { i.Settings.Official = "" }, "164.308(a)(2)", Bad, "security official"},
		"an agency without a contract":  {func(i *Input) { i.Access.Agencies = append(i.Access.Agencies, Agency{"NEW", "Newline"}) }, "164.308(b)(1)", Bad, "Newline"},
		"a contract not signed":         {func(i *Input) { i.Contracts[0].SignedOn = "" }, "164.308(b)(3)", Bad, "not signed"},
		"a contract without a clause":   {func(i *Input) { i.Contracts[1].Clauses = clauses()[1:] }, "164.314(a)(2)(iii)", Bad, "clause"},
		"a contract that ran out":       {func(i *Input) { i.Contracts[0].EndsOn = ago(1) }, "164.314(a)(1)", Bad, "ran out"},
		"a contract on its last day":    {func(i *Input) { i.Contracts[0].EndsOn = today }, "164.314(a)(1)", Good, "runs out"},
		"records kept after the end": {func(i *Input) {
			i.Contracts = append(i.Contracts, Contract{Party: "Old", Kind: "helper", SignedOn: ago(200), EndedOn: ago(9)})
		}, "164.314(a)(2)(i)", Bad, "became of the records"},
		"records gone back": {func(i *Input) {
			i.Contracts = append(i.Contracts, Contract{Party: "Old", Kind: "helper", SignedOn: ago(200), EndedOn: ago(9), Records: "returned", RecordsOn: ago(8)})
		}, "164.314(a)(2)(i)", Good, "-"},
		"no helper named":               {func(i *Input) { i.Contracts = i.Contracts[:1] }, "164.308(b)(3)", Unknown, "who works for us"},
		"a course a year and a day old": {func(i *Input) { i.Taught[0].On = ago(366) }, "164.308(a)(5)(i)", Bad, "Own Er: Privacy"},
		"a course a year old":           {func(i *Input) { i.Taught[0].On = ago(365) }, "164.308(a)(5)(i)", Good, "Own Er: Privacy"},
		"a new person, day 29": {func(i *Input) {
			i.Access.People = append(i.Access.People, Person{UserID: "new", Name: "New", State: "active", Grants: []Grant{{"crew", "BAY"}}, AddedAt: *at(29)})
		}, "164.308(a)(5)(i)", Unknown, "New: Privacy"},
		"a new person, day 31": {func(i *Input) {
			i.Access.People = append(i.Access.People, Person{UserID: "new", Name: "New", State: "active", Grants: []Grant{{"crew", "BAY"}}, AddedAt: *at(31), SeenAt: at(1)})
		}, "164.308(a)(3)(ii)(B)", Bad, "was not checked"},
		"an invited person is not here": {func(i *Input) {
			i.Access.People = append(i.Access.People, Person{UserID: "new", Name: "New", State: "invited", AddedAt: *at(99)})
		}, "164.308(a)(5)(i)", Good, "-"},
		"rules not signed": {func(i *Input) {
			i.Taught = slices.DeleteFunc(i.Taught, func(t Taught) bool { return t.What == "agreement" && t.UserID == "bil" })
		}, "164.308(a)(1)(ii)(C)", Bad, "not signed the rules"},
		"a disk that is not encrypted": {func(i *Input) { i.Devices[0].Encrypted = false }, "164.312(a)(2)(iv)", Bad, "not encrypted"},
		"a laptop with who left":       {func(i *Input) { i.Devices[0].UserID = "gone" }, "164.310(d)(2)(iii)", Bad, "Go Ne"},
		"no devices":                   {func(i *Input) { i.Devices = nil }, "164.310(c)", Unknown, "Write down the devices"},
		"lost, and not encrypted": {func(i *Input) {
			i.Devices = append(i.Devices, Device{ID: "D-2", Name: "Phone", GotOn: ago(9), GoneOn: ago(2), Gone: "lost", Proof: "taxi"})
		}, "164.310(d)(1)", Bad, "incident"},
		"lost, with its incident": {func(i *Input) {
			i.Devices = append(i.Devices, Device{ID: "D-2", Name: "Phone", GotOn: ago(9), GoneOn: ago(2), Gone: "lost", Proof: "Incident I-7"})
			i.Incidents = []Incident{{ID: "I-7", FoundOn: ago(2), Records: "no", ClosedOn: ago(1)}}
		}, "164.310(d)(1)", Good, "-"},
		"a topic without a policy":       {func(i *Input) { i.Policies = i.Policies[:6] }, "164.312(e)(2)(ii)", Bad, "policy is missing"},
		"only that topic is hurt":        {func(i *Input) { i.Policies = i.Policies[:6] }, "164.310(b)", Good, "policy is missing"},
		"a policy nobody read":           {func(i *Input) { i.Policies[4].ApprovedOn = ago(366) }, "164.310(b)", Bad, "Read the policy again"},
		"a policy read since":            {func(i *Input) { i.Policies[4].ApprovedOn, i.Policies[4].ReadOn = ago(900), ago(5) }, "164.310(b)", Good, "-"},
		"a replaced policy does nothing": {func(i *Input) { i.Policies[4].ReplacedOn = ago(5) }, "164.310(b)", Bad, "policy is missing"},
		"no risks":                       {func(i *Input) { i.Risks = nil }, "164.308(a)(1)(ii)(A)", Bad, "list of risks"},
		"a plan that is late":            {func(i *Input) { i.Risks[0].State, i.Risks[0].DueOn = "open", ago(1) }, "164.308(a)(1)(ii)(B)", Bad, "Fire"},
		"a plan due today":               {func(i *Input) { i.Risks[0].State, i.Risks[0].DueOn = "open", today }, "164.308(a)(1)(ii)(B)", Good, "Fire"},
		"records got out":                {func(i *Input) { i.Incidents = []Incident{{ID: "I-1", What: "Fax", FoundOn: today, Records: "yes"}} }, "164.308(a)(6)(ii)", Bad, "in the part privacy"},
		"nobody knows for four days": {func(i *Input) {
			i.Incidents = []Incident{{ID: "I-1", What: "Fax", FoundOn: ago(4), Records: "unknown"}}
		}, "164.308(a)(6)(i)", Bad, "whether records got out"},
		"an incident of today":  {func(i *Input) { i.Incidents = []Incident{{ID: "I-1", What: "Fax", FoundOn: today, Records: "unknown"}} }, "164.308(a)(6)(i)", Good, "whether records got out"},
		"open for 31 days":      {func(i *Input) { i.Incidents = []Incident{{ID: "I-1", What: "Fax", FoundOn: ago(31), Records: "no"}} }, "164.308(a)(6)(i)", Bad, "to an end"},
		"undecided":             {func(i *Input) { i.Decisions = nil }, "164.308(a)(4)(ii)(A)", Unknown, "whether this is for us"},
		"a decision taken back": {func(i *Input) { i.Decisions[0].Choice = "open" }, "164.308(a)(4)(ii)(A)", Unknown, "whether this is for us"},
		"decided against the proof": {func(i *Input) {
			i.Rounds = nil
			i.Decisions = append(i.Decisions, Decision{ID: "164.310(a)(2)(iv)", Choice: "instead", Words: "x"})
		}, "164.310(a)(2)(iv)", Decided, "Walk"},
		"saying done proves nothing": {func(i *Input) {
			i.Ops.Backup = nil
			i.Decisions = append(i.Decisions, Decision{ID: "164.310(d)(2)(iv)", Choice: "done", Words: "x"})
		}, "164.310(d)(2)(iv)", Bad, "copied"},
	} {
		in := fine()
		x.do(&in)
		v := Look(in, now)
		if got := state(v, x.ref); got != x.state {
			t.Errorf("%s: %s is %q, want %q", name, x.ref, got, x.state)
		}
		words := ""
		for _, d := range v.Todo {
			words += d.What + " (" + d.About + "). "
		}
		if x.todo == "-" && words != "" || x.todo != "-" && !strings.Contains(words, x.todo) {
			t.Errorf("%s: somebody is told %q, and it should hold %q", name, words, x.todo)
		}
	}
}

func TestRoundsComeRound(t *testing.T) {
	for _, d := range duties {
		for days, want := range map[int]string{d.Usual - 1: Good, d.Usual: Good, d.Usual + 1: Bad} {
			in := fine()
			in.Rounds = slices.DeleteFunc(in.Rounds, func(r Round) bool { return r.Duty == d.ID })
			in.Rounds = append(in.Rounds, Round{Duty: d.ID, On: ago(days)}, Round{Duty: d.ID, On: ago(days + 50)})
			v := Look(in, now)
			for _, got := range v.Duties {
				if got.ID == d.ID && (got.State != want || got.LastOn != ago(days) || got.DueOn != Add(ago(days), d.Usual)) {
					t.Errorf("%s after %d days: %+v", d.ID, days, got)
				}
			}
		}
	}
	in := fine()
	in.Rounds, in.Settings.Since = nil, ago(30)
	if v := Look(in, now); v.Duties[0].State != Unknown || v.Duties[0].DueOn != today {
		t.Error("the first month:", v.Duties[0])
	}
	in.Settings.Since = ago(31)
	if v := Look(in, now); v.Duties[0].State != Bad {
		t.Error("after the first month:", v.Duties[0])
	}
	in = fine()
	in.Settings.Every = map[string]int{"walk": 5}
	if v := Look(in, now); state(v, "164.310(a)(1)") != Bad {
		t.Error("a shorter time does not count")
	}
}

// Whatever there is, no point is called in order without something good behind it, and trouble always reaches somebody.
func TestAnyMix(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for n := range 3000 {
		in := fine()
		flip := func() bool { return r.IntN(4) == 0 }
		if flip() {
			in.Access = nil
		} else if flip() {
			in.Access.People = in.Access.People[:r.IntN(3)]
			in.Access.LeftOpen = r.IntN(2)
		}
		if flip() {
			in.Ops = nil
		} else if flip() {
			in.Ops.Second, in.Ops.Test = nil, nil
		}
		if flip() {
			in.Breaches = nil
		}
		if flip() {
			in.Trouble[[]string{"access", "ops", "privacy"}[r.IntN(3)]] = "It did not answer."
		}
		in.Contracts, in.Policies, in.Rounds, in.Taught = in.Contracts[:r.IntN(3)], in.Policies[:r.IntN(8)], in.Rounds[:r.IntN(10)], in.Taught[:r.IntN(9)]
		if flip() {
			in.Risks, in.Devices, in.Decisions, in.Settings = nil, nil, nil, Usual(today)
		}
		if flip() {
			in = Input{Today: today, Settings: Usual(today)}
		}
		v := Look(in, now)
		sum := 0
		for _, k := range v.Counts {
			sum += k
		}
		if sum != len(rule.Points) || len(v.Points) != sum {
			t.Fatal(n, v.Counts)
		}
		for _, p := range v.Points {
			if len(p.Shown) == 0 && p.Decision == nil {
				t.Fatalf("%s has nothing behind it", p.Ref)
			}
			for _, s := range p.Shown {
				if s.ID == "" || s.Title == "" || s.Says == "" || s.State != Good && s.State != Bad && s.State != Unknown {
					t.Fatalf("%s is shown by %+v", p.Ref, s)
				}
				if p.State == Good && s.State != Good || s.State == Bad && p.State != Bad && p.State != Decided {
					t.Fatalf("%s is %s with %+v", p.Ref, p.State, s)
				}
			}
			if p.State == Bad && len(v.Todo) == 0 {
				t.Fatalf("%s is not in order, and nobody is told", p.Ref)
			}
		}
		if !slices.IsSortedFunc(v.Todo, func(a, b Todo) int {
			if a.Late != b.Late {
				return map[bool]int{true: -1, false: 1}[a.Late]
			}
			return strings.Compare(a.On, b.On)
		}) {
			t.Fatal("the list is not in order")
		}
	}
}

func TestWhatIsRefused(t *testing.T) {
	ok := []Entry{
		Settings{Company: "C", Official: "O", Since: today, Courses: []string{"a"}, Again: 365, New: 30, Every: map[string]int{"walk": 100}},
		Contract{Kind: "helper", Party: "P", What: "w", SignedOn: today, Paper: "p", TellDays: 60, EndsOn: "2030-01-01"}, Contract{Kind: "agency", AgencyID: "A", Party: "P", What: "w"},
		Taught{UserID: "u", What: "course", Course: "c", On: today}, Taught{UserID: "u", What: "agreement", On: today}, Risk{What: "w", Likely: 1, Harm: 3, State: "open", Plan: "p", Who: "w", DueOn: "2027-05-01"}, Risk{What: "w", Likely: 3, Harm: 3, State: "accepted", Reason: "r"},
		Device{Kind: "phone", Name: "n", GotOn: ago(3), GoneOn: today, Gone: "wiped", Proof: "p"}, Policy{Title: "t", Covers: []string{"access"}, Paper: "p", ApprovedBy: "a", ApprovedOn: today}, Incident{On: ago(1), FoundOn: today, What: "w", Records: "unknown"},
		Incident{On: ago(9), FoundOn: ago(8), What: "w", Records: "yes", BreachID: "B-1", Done: "d", ClosedOn: today}, Round{Duty: "walk", On: today, Note: "n"}, Decision{ID: "164.310(a)(2)(iv)", Choice: "instead", Words: "w"}, Decision{ID: "164.308(a)(2)", Choice: "open"},
	}
	for _, e := range ok {
		if err := e.Check(today); err != nil {
			t.Errorf("%+v: %v", e, err)
		}
	}
	s := func(f func(*Settings)) Settings { x := ok[0].(Settings); x.Every = map[string]int{}; f(&x); return x }
	for want, e := range map[string]Entry{
		"every": s(func(x *Settings) { x.Every["walk"] = 400 }), "every ": s(func(x *Settings) { x.Every["dance"] = 4 }), "courses": s(func(x *Settings) { x.Courses = nil }), "courses ": s(func(x *Settings) { x.Courses = []string{"a", "b", "a"} }), "official": s(func(x *Settings) { x.Official = " " }), "since": s(func(x *Settings) { x.Since = "2027-03-02" }), "again_days": s(func(x *Settings) { x.Again = 0 }), "new_days": s(func(x *Settings) { x.New = 91 }),
		"clauses": Contract{Kind: "helper", Party: "P", What: "w", Clauses: []string{"x"}}, "agency_id": Contract{Kind: "agency", Party: "P", What: "w"}, "ends_on": Contract{Kind: "helper", Party: "P", What: "w", SignedOn: today, Paper: "p", EndsOn: ago(1)}, "tell_within_days": Contract{Kind: "helper", Party: "P", What: "w", TellDays: 61}, "paper": Contract{Kind: "helper", Party: "P", What: "w", SignedOn: today}, "records": Contract{Kind: "helper", Party: "P", What: "w", Records: "returned", RecordsOn: today},
		"records_on": Contract{Kind: "helper", Party: "P", What: "w", EndedOn: today, Records: "returned"}, "records_on ": Contract{Kind: "helper", Party: "P", What: "w", EndedOn: ago(5), Records: "returned", RecordsOn: ago(6)}, "records ": Contract{Kind: "helper", Party: "P", What: "w", EndedOn: ago(5), Records: "sold", RecordsOn: ago(4)}, "signed_on": Contract{Kind: "helper", Party: "P", What: "w", Paper: "p", SignedOn: "2027-02-30"},
		"course": Taught{UserID: "u", What: "course", On: today}, "course ": Taught{UserID: "u", What: "agreement", Course: "x", On: today}, "what": Taught{UserID: "u", What: "dance", On: today}, "on": Taught{UserID: "u", What: "agreement", On: "2027-03-02"}, "user_id": Taught{What: "agreement", On: today},
		"likely": Risk{What: "w", Likely: 4, Harm: 1, State: "reduced", Now: "n"}, "likely ": Risk{What: "w", Harm: 1, State: "reduced", Now: "n"}, "plan": Risk{What: "w", Likely: 1, Harm: 1, State: "open", Who: "w", DueOn: today}, "due_on": Risk{What: "w", Likely: 1, Harm: 1, State: "open", Plan: "p", Who: "w"}, "reason": Risk{What: "w", Likely: 1, Harm: 1, State: "accepted"}, "now": Risk{What: "w", Likely: 1, Harm: 1, State: "reduced"}, "state": Risk{What: "w", Likely: 1, Harm: 1},
		"gone": Device{Kind: "phone", Name: "n", GotOn: today, GoneOn: today}, "gone ": Device{Kind: "phone", Name: "n", GotOn: today, GoneOn: today, Gone: "eaten", Proof: "p"}, "proof": Device{Kind: "phone", Name: "n", GotOn: today, GoneOn: today, Gone: "wiped"}, "gone_on": Device{Kind: "phone", Name: "n", GotOn: today, GoneOn: ago(1), Gone: "wiped", Proof: "p"}, "checked_on": Device{Kind: "phone", Name: "n", GotOn: today, Encrypted: true}, "kind": Device{Kind: "toaster", Name: "n", GotOn: today}, "got_on": Device{Kind: "phone", Name: "n"},
		"covers": Policy{Title: "t", Paper: "p", ApprovedBy: "a", ApprovedOn: today}, "covers ": Policy{Title: "t", Covers: []string{"fun"}, Paper: "p", ApprovedBy: "a", ApprovedOn: today}, "read_on": Policy{Title: "t", Covers: []string{"access"}, Paper: "p", ApprovedBy: "a", ApprovedOn: today, ReadOn: ago(1)}, "approved_by": Policy{Title: "t", Covers: []string{"access"}, Paper: "p", ApprovedOn: today},
		"found_on": Incident{On: today, FoundOn: ago(1), What: "w", Records: "no"}, "done": Incident{On: today, FoundOn: today, What: "w", Records: "no", ClosedOn: today}, "records  ": Incident{On: today, FoundOn: today, What: "w", Done: "d", Records: "unknown", ClosedOn: today}, "breach_id": Incident{On: today, FoundOn: today, What: "w", Done: "d", Records: "yes", ClosedOn: today}, "closed_on": Incident{On: ago(3), FoundOn: ago(2), What: "w", Done: "d", Records: "no", ClosedOn: ago(3)},
		"duty": Round{Duty: "sleep", On: today, Note: "n"}, "note": Round{Duty: "walk", On: today}, "on ": Round{Duty: "walk", On: "yesterday", Note: "n"}, "id": Decision{ID: "164.999", Choice: "done", Words: "w"}, "choice": Decision{ID: "164.308(a)(2)", Choice: "instead", Words: "w"}, "words": Decision{ID: "164.308(a)(2)", Choice: "not_us"},
	} {
		err := e.Check(today)
		x, _ := err.(Refusal)
		if x.Code != strings.TrimSpace(want) || x.Text == "" {
			t.Errorf("%T %q: %v", e, want, err)
		}
	}
}

func TestCount(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 81234: "81,234", 1234567: "1,234,567"} {
		if got := count(n); got != want {
			t.Error(n, got)
		}
	}
	if Add("2028-02-28", 1) != "2028-02-29" || Add("nonsense", 1) != "" {
		t.Error("days")
	}
}
