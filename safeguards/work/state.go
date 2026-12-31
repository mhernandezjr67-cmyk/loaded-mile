package work

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/safeguards/rule"
)

// Grant is one job at one agency.
type Grant struct {
	Role     string `json:"role"`
	AgencyID string `json:"agency_id"`
}

// Agency is one agency we bill for.
type Agency struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
}

// Person is somebody who may sign in, or who could until lately.
type Person struct {
	UserID    string     `json:"user_id"`
	Name      string     `json:"name"`
	State     string     `json:"state"` // invited, active or removed
	Grants    []Grant    `json:"grants"`
	AddedAt   time.Time  `json:"added_at"`
	SeenAt    *time.Time `json:"seen_at"`
	RemovedAt *time.Time `json:"removed_at"`
	Passkeys  int        `json:"passkeys"`
}

// Access is what the sign-in shows (access, GET /v1/proof).
type Access struct {
	At          time.Time `json:"at"`
	People      []Person  `json:"people"`
	Agencies    []Agency  `json:"agencies"`
	IdleMinutes int       `json:"idle_minutes"`
	LongestHour int       `json:"longest_hours"`
	LeftOpen    int       `json:"left_open"`
	Failed30    int       `json:"failed_30_days"`
	Refused30   int       `json:"refused_30_days"`
	Alerts      struct {
		Open     int        `json:"open"`
		Oldest   *time.Time `json:"oldest_open_at"`
		Closed30 int        `json:"closed_30_days"`
	} `json:"alerts"`
	Emergencies []struct {
		UserID   string    `json:"user_id"`
		AgencyID string    `json:"agency_id"`
		At       time.Time `json:"at"`
		Reason   string    `json:"reason"`
	} `json:"emergencies_90_days"`
	Log struct {
		Lines    int64      `json:"lines"`
		SealedAt *time.Time `json:"sealed_at"`
		Checked  bool       `json:"checked"`
		Trouble  string     `json:"trouble"`
	} `json:"log"`
}

// Attempt is one try to make a copy.
type Attempt struct {
	OK    bool      `json:"ok"`
	Good  time.Time `json:"lastGood"`
	Error string    `json:"error"`
}

// Ops is what the program that runs everything shows (ops, GET /status.json).
type Ops struct {
	At      time.Time `json:"at"`
	Testing bool      `json:"testing"`
	Backup  *Attempt  `json:"backup"`
	Second  *Attempt  `json:"backupCopy"`
	Test    *struct {
		At     time.Time `json:"at"`
		OK     bool      `json:"ok"`
		Rows   int64     `json:"rows"`
		Tables int       `json:"tables"`
		Error  string    `json:"error"`
	} `json:"restoreTest"`
	Sites []struct {
		URL string `json:"url"`
	} `json:"sites"`
	AlertsTo []string `json:"alertsTo"`
	AlertsNo string   `json:"alertTrouble"`
}

// Breaches is what the part privacy shows, counted.
type Breaches struct {
	At   time.Time `json:"at"`
	Open int       `json:"open"`
	Late int       `json:"late"` // with a day that was missed
}

// Input is everything there is.
type Input struct {
	Today, Zone string
	Settings    Settings
	Contracts   []Contract
	Taught      []Taught
	Risks       []Risk
	Devices     []Device
	Policies    []Policy
	Incidents   []Incident
	Rounds      []Round
	Decisions   []Decision
	Access      *Access
	Ops         *Ops
	Breaches    *Breaches
	Trouble     map[string]string // why a part could not be read
	First       string            // the day of the first entry
}

// States a thing can be in.
const (
	Good    = "good"
	Bad     = "bad"
	Unknown = "unknown"
	Decided = "decided"
)

// Check is one thing the program looked at by itself.
type Check struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	State string `json:"state"`
	Says  string `json:"says"`
	From  string `json:"from"` // access, ops, privacy, or here
}

// Duty is something a person does again and again.
type Duty struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	How    string `json:"how"`
	Every  int    `json:"every_days"`
	Usual  int    `json:"usual_days"`
	Who    string `json:"who"`
	LastOn string `json:"last_on"`
	Note   string `json:"note"`
	DueOn  string `json:"due_on"`
	State  string `json:"state"`
}

var duties = []Duty{
	{ID: "risk_analysis", Title: "Go through the risks", Usual: 365, How: "Read the list of risks with the people who do the work. What is new? What is still likely? What became of the plans?"},
	{ID: "evaluation", Title: "Go through this whole list", Usual: 365, How: "Read every point of the rule and what stands beside it. Do it again after a big change, such as a new office or a new server."},
	{ID: "people_review", Title: "Look over who may see what", Usual: 90, How: "Open People in the sign-in. Does each person still work here, and does the job still fit? Remove what is not needed."},
	{ID: "log_read", Title: "Read the alerts and the log", Usual: 30, How: "Open Alerts and Log in the sign-in. Close each alert with what you found. Look at each use of emergency access: was the reason a good one?"},
	{ID: "reminder", Title: "Remind everyone about safety", Usual: 90, How: "One short message to everyone, such as how to notice a false email. Write down what it was about."},
	{ID: "malware", Title: "See that each computer is protected", Usual: 90, How: "On each computer: the protection is on, updates are in, the disk is encrypted."},
	{ID: "plan_tried", Title: "Try the plan for an emergency", Usual: 365, How: "Work for an hour as if the program were gone. Who gets in where? What has to come back first? Write down what did not work."},
	{ID: "walk", Title: "Walk through the office", Usual: 365, How: "Doors, keys, visitors, papers left on desks, screens that can be read from outside, new locks."},
	{ID: "disk", Title: "See that the server's disk is encrypted", Usual: 365, How: "Ask whoever hosts the server, or look. The program's copies are encrypted, the disk under the program is not its own work."},
}

func duty(id string) *Duty {
	for i := range duties {
		if duties[i].ID == id {
			return &duties[i]
		}
	}
	return nil
}

// PointView is one point of the rule and where it stands.
type PointView struct {
	rule.Point
	URL      string    `json:"url"`
	State    string    `json:"state"`
	Shown    []Shown   `json:"shown_by"`
	Decision *Decision `json:"decision"`
}

// Shown is one thing that stands behind a point.
type Shown struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	State string `json:"state"`
	Says  string `json:"says"`
}

// Todo is one thing for a person.
type Todo struct {
	What  string `json:"what"`
	About string `json:"about"`
	On    string `json:"on"` // empty: no day was set, and it is late already
	Late  bool   `json:"late"`
	Page  string `json:"page"`
	ID    string `json:"id"`
}

// View is the answer to: where do we stand?
type View struct {
	Today  string         `json:"today"`
	Points []PointView    `json:"points"`
	Checks []Check        `json:"checks"`
	Duties []Duty         `json:"duties"`
	Todo   []Todo         `json:"to_do"`
	Counts map[string]int `json:"counts"`
}

func many(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return count(n) + " " + more
}

// count writes 81234 as 81,234.
func count[N int | int64](n N) string {
	s := strconv.FormatInt(int64(n), 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// none is many, with a word for nothing.
func none(n int, nothing, one, more string) string {
	if n == 0 {
		return nothing
	}
	return many(n, one, more)
}

type looker struct {
	Input
	now   time.Time
	zone  *time.Location
	out   *View
	shown map[string]Shown
}

func (l *looker) day(t time.Time) string { return t.In(l.zone).Format(time.DateOnly) }

func (l *looker) check(id, title, from, state, f string, a ...any) {
	c := Check{id, title, state, fmt.Sprintf(f, a...), from}
	l.out.Checks = append(l.out.Checks, c)
	l.shown[id] = Shown{id, title, state, c.Says}
}

func (l *looker) todo(page, id, on, what, about string) {
	l.out.Todo = append(l.out.Todo, Todo{what, about, on, on == "" || on < l.Today, page, id})
}

// Look works everything out.
func Look(in Input, now time.Time) *View {
	zone, err := time.LoadLocation(in.Zone)
	if err != nil {
		zone = time.UTC
	}
	l := &looker{Input: in, now: now, zone: zone, out: &View{Today: in.Today, Points: []PointView{}, Checks: []Check{}, Duties: []Duty{}, Todo: []Todo{}, Counts: map[string]int{}}, shown: map[string]Shown{}}
	l.access()
	l.ops()
	l.breaches()
	l.duties()
	l.company()
	l.contracts()
	l.people()
	l.devices()
	l.policies()
	l.risks()
	l.incidents()
	l.points()
	slices.SortStableFunc(l.out.Todo, func(a, b Todo) int {
		order := map[bool]int{true: 0, false: 1}
		return cmp.Or(order[a.Late]-order[b.Late], strings.Compare(a.On, b.On))
	})
	return l.out
}

// silent is for a part that was not heard from. Old proof is no proof.
func (l *looker) silent(at time.Time, there bool, part string) string {
	switch {
	case l.Trouble[part] != "":
		return l.Trouble[part]
	case !there:
		return "Not connected."
	case l.now.Sub(at) > 48*time.Hour:
		return "Nothing was heard from it since " + l.day(at) + "."
	}
	return ""
}

func (l *looker) access() {
	type row struct{ id, title string }
	rows := []row{{"two_steps", "Everybody signs in as themselves, with two proofs"}, {"jobs", "Everybody sees only what the job needs"}, {"logoff", "A screen nobody uses is signed out"}, {"left_open", "Nobody who left still has a screen open"}, {"idle_people", "Nobody keeps an access they do not use"}, {"alerts", "Alerts are looked at"}, {"emergencies", "Emergency access is looked at"}, {"log_whole", "The log says what it said when it was written"}}
	a := l.Access
	if a == nil {
		a = &Access{}
	}
	if why := l.silent(a.At, l.Access != nil, "access"); why != "" {
		for _, r := range rows {
			l.check(r.id, r.title, "access", Unknown, "%s", why)
		}
		l.todo("proof", "access", "", "Connect the sign-in", "Without it nobody can show who may see what. "+why)
		return
	}
	i := 0
	say := func(state, f string, v ...any) {
		l.check(rows[i].id, rows[i].title, "access", state, f, v...)
		i++
	}
	active, owners, keys, without, idle := 0, 0, 0, []string{}, []string{}
	for _, p := range a.People {
		if p.State != "active" {
			continue
		}
		active++
		if p.Passkeys > 0 {
			keys++
		}
		if len(p.Grants) == 0 {
			without = append(without, p.Name)
		}
		if slices.ContainsFunc(p.Grants, func(g Grant) bool { return g.Role == "owner" }) {
			owners++
		}
		if last := p.SeenAt; last == nil && l.now.Sub(p.AddedAt) > 30*24*time.Hour || last != nil && l.now.Sub(*last) > 90*24*time.Hour {
			idle = append(idle, p.Name)
		}
	}
	say(Good, "%s. A password and a code from the phone are always asked for, or a passkey. %s a passkey.", many(active, "person signs in", "people sign in"), many(keys, "has", "have"))
	switch {
	case owners == 0:
		say(Bad, "Nobody is an owner, so nobody can give or take a job.")
	case len(without) > 0:
		say(Bad, "Active, and without any job: %s.", strings.Join(without, ", "))
	default:
		say(Good, "%s. %s.", many(active, "person has a job", "people have jobs"), many(owners, "is an owner", "are owners"))
	}
	if a.IdleMinutes >= 1 && a.IdleMinutes <= 30 {
		say(Good, "After %d minutes without a key or a mouse, and after %d hours in any case.", a.IdleMinutes, a.LongestHour)
	} else {
		say(Bad, "A screen stays open for %d minutes.", a.IdleMinutes)
	}
	if a.LeftOpen == 0 {
		say(Good, "Removing a person ends every open screen of theirs at once. None is open.")
	} else {
		say(Bad, "%s open by people who were removed.", many(a.LeftOpen, "screen is", "screens are"))
		l.todo("proof", "left_open", "", "End the open screens of people who left", "In the sign-in, under People")
	}
	if len(idle) == 0 {
		say(Good, "Everybody with an access has used it in the last 90 days.")
	} else {
		say(Bad, "Not used for 90 days, or never in the first 30: %s.", strings.Join(idle, ", "))
		l.todo("proof", "idle_people", "", "Remove who does not need access any more", strings.Join(idle, ", "))
	}
	if a.Alerts.Oldest != nil && l.now.Sub(*a.Alerts.Oldest) > 7*24*time.Hour {
		say(Bad, "%s, the oldest since %s.", many(a.Alerts.Open, "alert is open", "alerts are open"), l.day(*a.Alerts.Oldest))
		l.todo("proof", "alerts", "", "Look at the alerts in the sign-in", many(a.Alerts.Open, "is open", "are open"))
	} else {
		say(Good, "%s. %s in the last 30 days, and %s in that time.", none(a.Alerts.Open, "None is open", "is open, for less than 7 days", "are open, none for more than 7 days"), none(a.Alerts.Closed30, "None was closed", "was closed", "were closed"), none(a.Failed30, "no wrong sign-in", "wrong sign-in", "wrong sign-ins"))
	}
	read, waiting := l.last("log_read"), 0
	for _, e := range a.Emergencies {
		if d := l.day(e.At); d > read && l.now.Sub(e.At) > 7*24*time.Hour {
			waiting++
		}
	}
	if waiting > 0 {
		say(Bad, "%s in the last 90 days, and nobody has looked at %d of them.", many(len(a.Emergencies), "use", "uses"), waiting)
		l.todo("duties", "log_read", "", "Look at the uses of emergency access", many(waiting, "is waiting", "are waiting"))
	} else {
		say(Good, "%s in the last 90 days. It opens one agency for an hour, with a written reason, and an owner is told.", none(len(a.Emergencies), "Nobody used it", "use", "uses"))
	}
	switch {
	case a.Log.Trouble != "":
		say(Bad, "Somebody changed the log: %s.", a.Log.Trouble)
		l.todo("proof", "log_whole", "", "Find out who changed the log", a.Log.Trouble+". Treat it as an incident")
	case !a.Log.Checked:
		say(Unknown, "%s. They were not read again.", many(int(a.Log.Lines), "line", "lines"))
	case a.Log.Lines > 0 && (a.Log.SealedAt == nil || a.At.Sub(*a.Log.SealedAt) > time.Hour):
		say(Bad, "The end of the log was not sealed in the last hour, so lines could be cut off unseen.")
	default:
		say(Good, "All %s lines were read again, and none was changed, added or taken out.", count(a.Log.Lines))
	}
}

func (l *looker) ops() {
	names := [][2]string{{"backup", "Everything is copied every day"}, {"second_copy", "A second copy lies somewhere else"}, {"restore", "A copy is tried on an empty server"}, {"alarms", "Alarms reach a person"}, {"https", "Every page is reached over HTTPS"}}
	o := l.Ops
	if o == nil {
		o = &Ops{}
	}
	if why := l.silent(o.At, l.Ops != nil, "ops"); why != "" {
		for _, n := range names {
			l.check(n[0], n[1], "ops", Unknown, "%s", why)
		}
		l.todo("proof", "ops", "", "Connect the program that makes the copies", why)
		return
	}
	i := 0
	say := func(state, f string, v ...any) {
		l.check(names[i][0], names[i][1], "ops", state, f, v...)
		if state == Bad {
			l.todo("proof", names[i][0], "", names[i][1]+": not so now", fmt.Sprintf(f, v...))
		}
		i++
	}
	copied := func(a *Attempt, hours float64, none string) {
		switch {
		case a == nil:
			say(Bad, "%s", none)
		case a.Good.IsZero() || o.At.Sub(a.Good).Hours() > hours:
			say(Bad, "The last good one is from %s. %s", map[bool]string{true: "no day at all", false: l.day(a.Good)}[a.Good.IsZero()], a.Error)
		default:
			say(Good, "The last one is from %s. It is encrypted.", a.Good.In(l.zone).Format("2006-01-02 15:04"))
		}
	}
	copied(o.Backup, 25, "No copy was made yet.")
	copied(o.Second, 49, "None is set up (LM_BACKUP_COPY_DIR in ops). A fire would take the only one.")
	switch t := o.Test; {
	case t == nil:
		say(Bad, "No copy was tried yet.")
	case !t.OK:
		say(Bad, "The last try failed on %s. %s", l.day(t.At), t.Error)
	case o.At.Sub(t.At) > 73*time.Hour:
		say(Bad, "The last try is from %s.", l.day(t.At))
	default:
		say(Good, "On %s, %s rows in %d tables came back the same.", l.day(t.At), count(t.Rows), t.Tables)
	}
	if len(o.AlertsTo) > 0 && o.AlertsNo == "" {
		say(Good, "By %s.", strings.Join(o.AlertsTo, " and "))
	} else if o.Testing {
		say(Unknown, "This is a trial on one computer. On a server, set LM_ALERTS=send in ops.")
	} else {
		say(Bad, "They are only written down. %s", o.AlertsNo)
	}
	plain := slices.ContainsFunc(o.Sites, func(s struct {
		URL string `json:"url"`
	}) bool {
		return !strings.HasPrefix(s.URL, "https://")
	})
	switch {
	case len(o.Sites) > 0 && !plain:
		say(Good, "%s, all with https.", many(len(o.Sites), "address", "addresses"))
	case o.Testing && len(o.Sites) == 0:
		say(Unknown, "This is a trial on one computer. No page crosses a network.")
	default:
		say(Bad, "Some pages have no address with https (LM_SITE in ops).")
	}
}

func (l *looker) breaches() {
	const id, title = "breaches", "Breaches are told in time"
	b := l.Breaches
	if b == nil {
		b = &Breaches{}
	}
	if why := l.silent(b.At, l.Breaches != nil, "privacy"); why != "" {
		l.check(id, title, "privacy", Unknown, "%s", why)
	} else if b.Late > 0 {
		l.check(id, title, "privacy", Bad, "%s open, and %d with a day that was missed.", many(b.Open, "is", "are"), b.Late)
		l.todo("proof", id, "", "A breach has a missed day", "In the part privacy, under Breaches")
	} else {
		l.check(id, title, "privacy", Good, "%s open, and no day was missed.", none(b.Open, "None is", "is", "are"))
	}
}

func (l *looker) last(id string) (on string) {
	for _, r := range l.Rounds {
		if r.Duty == id && r.On > on {
			on = r.On
		}
	}
	return on
}

func (l *looker) duties() {
	for _, d := range duties {
		d.Every, d.Who = cmp.Or(l.Settings.Every[d.ID], d.Usual), l.Settings.Who[d.ID]
		for _, r := range l.Rounds {
			if r.Duty == d.ID && r.On >= d.LastOn {
				d.LastOn, d.Note = r.On, r.Note
			}
		}
		if d.LastOn == "" { // a new company has a month for the first round of everything
			d.DueOn = Add(cmp.Or(l.Settings.Since, l.Today), 30)
		} else {
			d.DueOn = Add(d.LastOn, d.Every)
		}
		says := "Last on " + d.LastOn + ", again by " + d.DueOn + "."
		switch {
		case d.DueOn < l.Today:
			d.State = Bad
			if d.LastOn == "" {
				says = "Never done."
			}
		case d.LastOn == "":
			d.State, says = Unknown, "Not done yet. By "+d.DueOn+"."
		default:
			d.State = Good
		}
		if d.State != Good || d.DueOn <= Add(l.Today, 14) {
			l.todo("duties", d.ID, d.DueOn, d.Title, cmp.Or(d.Who, "Nobody is named for it"))
		}
		l.out.Duties = append(l.out.Duties, d)
		l.shown[d.ID] = Shown{d.ID, d.Title, d.State, says}
	}
}

func (l *looker) company() {
	s := Shown{"official", "The security official", Good, l.Settings.Official}
	if s.Says == "" {
		s.State, s.Says = Bad, "Nobody is named."
		l.todo("settings", "", "", "Name the security official", "One person has to be responsible")
	}
	l.shown["official"] = s
	l.shown["kept"] = Shown{"kept", "Nothing is ever deleted", Good, map[bool]string{true: "The first entry is from " + l.First + ".", false: "There is no entry yet."}[l.First != ""]}
}

// sum puts a list of troubles behind one name.
func (l *looker) sum(id, title string, bad, soon []string, fine string) {
	s := Shown{id, title, Good, fine}
	if len(bad) > 0 {
		s.State, s.Says = Bad, strings.Join(bad, " ")
	} else if len(soon) > 0 {
		s.State, s.Says = Unknown, strings.Join(soon, " ")
	}
	l.shown[id] = s
}

func (l *looker) contracts() {
	bad, soon, have, helpers := []string{}, []string{}, map[string]bool{}, 0
	trouble := func(c Contract, what string) {
		bad = append(bad, c.Party+": "+what)
		l.todo("contracts", c.ID, "", c.Party+": "+what, "Contract "+c.ID)
	}
	n := 0
	for _, c := range l.Contracts {
		over := c.EndedOn != "" || c.EndsOn != "" && c.EndsOn < l.Today
		if c.EndedOn != "" {
			if c.Records == "" {
				trouble(c, "The contract has ended, and nobody has said what became of the records.")
			}
			continue
		}
		if c.SignedOn == "" {
			trouble(c, "The contract is not signed.")
			continue
		}
		if over {
			trouble(c, "The contract ran out on "+c.EndsOn+".")
			continue
		}
		n++
		if c.Kind == "helper" {
			helpers++
		} else {
			have[c.AgencyID] = true
		}
		if lack := len(rule.Clauses) - len(c.Clauses); lack > 0 {
			trouble(c, many(lack, "clause is missing", "clauses are missing")+" in the contract.")
		}
		if c.EndsOn != "" && c.EndsOn <= Add(l.Today, 60) {
			l.todo("contracts", c.ID, c.EndsOn, c.Party+": the contract runs out", "Contract "+c.ID)
		}
	}
	if l.Access != nil {
		for _, a := range l.Access.Agencies {
			if !have[a.AgencyID] && !slices.ContainsFunc(l.Contracts, func(c Contract) bool { return c.Kind == "agency" && c.AgencyID == a.AgencyID }) {
				bad = append(bad, a.Name+": no contract is on the list.")
				l.todo("contracts", a.AgencyID, "", a.Name+": no contract is on the list", "Patients' records may not come in without one")
			}
		}
	}
	if helpers == 0 {
		soon = append(soon, "Nobody who works for us is on the list. The clearinghouse and whoever hosts the server see records too.")
		l.todo("contracts", "", "", "Write down who works for us and sees records", "The clearinghouse, the mail house, whoever hosts the server")
	}
	l.sum("contracts", "Contracts", bad, soon, many(n, "contract is", "contracts are")+" signed, with every clause.")
}

func (l *looker) people() {
	late, coming, never, later := []string{}, []string{}, map[string][]string{}, map[string][]string{}
	n := 0
	if l.Access == nil {
		for _, id := range []string{"training", "agreement", "clearance"} {
			l.shown[id] = Shown{id, map[string]string{"training": "Courses", "agreement": "Everybody has signed the rules", "clearance": "Everybody was checked before the start"}[id], Unknown, "Nobody can say who works here while the sign-in is not connected."}
		}
		return
	}
	for _, p := range l.Access.People {
		if p.State != "active" {
			continue
		}
		n++
		last := map[string]string{}
		for _, t := range l.Taught {
			if t.UserID == p.UserID {
				last[t.What+t.Course] = max(last[t.What+t.Course], t.On)
			}
		}
		began := max(l.day(p.AddedAt), l.Settings.Since)
		for _, c := range l.Settings.Courses {
			due := Add(began, l.Settings.New)
			if on := last["course"+c]; on != "" {
				due = Add(on, l.Settings.Again)
			}
			if due < l.Today {
				late = append(late, p.Name+": "+c+".")
			} else if last["course"+c] == "" {
				coming = append(coming, p.Name+": "+c+", by "+due+".")
			}
			if due <= Add(l.Today, 30) {
				l.todo("people", p.UserID, due, p.Name+": "+c, map[bool]string{true: "The first time", false: "Again"}[last["course"+c] == ""])
			}
		}
		for _, id := range []string{"agreement", "clearance"} {
			if last[id] == "" {
				if due := Add(began, l.Settings.New); due < l.Today {
					never[id] = append(never[id], p.Name)
				} else {
					later[id] = append(later[id], p.Name+" by "+due)
				}
				l.todo("people", p.UserID, Add(began, l.Settings.New), p.Name+": "+map[string]string{"agreement": "has not signed the rules", "clearance": "was not checked"}[id], map[string]string{"agreement": "The policies, and what happens to someone who breaks them", "clearance": "References or a background check"}[id])
			}
		}
	}
	l.sum("training", "Courses", late, coming, many(n, "person is", "people are")+" up to date in every course.")
	for id, title := range map[string]string{"agreement": "Everybody has signed the rules", "clearance": "Everybody was checked before the start"} {
		bad, soon := []string{}, []string{}
		if len(never[id]) > 0 {
			bad = append(bad, "Not done, and late: "+strings.Join(never[id], ", ")+".")
		}
		if len(later[id]) > 0 {
			soon = append(soon, "New here: "+strings.Join(later[id], ", ")+".")
		}
		l.sum(id, title, bad, soon, many(n, "person", "people")+", all of them.")
	}
}

func (l *looker) devices() {
	bad, n := []string{}, 0
	gone := map[string]string{}
	if l.Access != nil {
		for _, p := range l.Access.People {
			if p.State == "removed" {
				gone[p.UserID] = p.Name
			}
		}
	}
	trouble := func(d Device, what string) {
		bad = append(bad, d.Name+" "+what+".")
		l.todo("devices", d.ID, "", d.Name+" "+what, strings.TrimSpace("Device "+d.ID))
	}
	for _, d := range l.Devices {
		if d.GoneOn != "" {
			if d.Gone == "lost" && !d.Encrypted {
				if !slices.ContainsFunc(l.Incidents, func(i Incident) bool { return strings.Contains(d.Proof, i.ID) }) {
					trouble(d, "was lost and was not encrypted. Write it down as an incident, and put its number into the proof")
				}
			}
			continue
		}
		n++
		if !d.Encrypted {
			trouble(d, "is not encrypted")
		}
		if who := gone[d.UserID]; d.UserID != "" && who != "" {
			trouble(d, "is still with "+who+", who does not work here any more")
		}
	}
	soon := []string{}
	if n == 0 {
		soon = append(soon, "No device is on the list.")
		l.todo("devices", "", "", "Write down the devices", "Every computer and phone on which somebody signs in")
	}
	l.sum("devices", "Devices", bad, soon, many(n, "device is", "devices are")+" on the list, all encrypted.")
}

func (l *looker) policies() {
	bad, covered, old, n := []string{}, map[string][]string{}, map[string]string{}, 0
	for _, p := range l.Policies {
		if p.ReplacedOn != "" {
			continue
		}
		n++
		for _, c := range p.Covers {
			covered[c] = append(covered[c], p.Title)
		}
		again := Add(max(p.ApprovedOn, p.ReadOn), 365)
		if again < l.Today {
			for _, c := range p.Covers {
				old[c] = p.Title + " was not read for a year."
			}
			bad = append(bad, p.Title+" was not read for a year.")
		}
		if again <= Add(l.Today, 30) {
			l.todo("policies", p.ID, again, "Read the policy again: "+p.Title, "Is it still what we do?")
		}
	}
	for _, t := range Topics {
		one := Shown{"policy:" + t[0], "Policy: " + t[1], Good, strings.Join(covered[t[0]], ", ") + "."}
		if old[t[0]] != "" {
			one.State, one.Says = Bad, old[t[0]]
		}
		if len(covered[t[0]]) == 0 {
			one.State, one.Says = Bad, "None says it yet."
			bad = append(bad, "No policy says: "+t[1]+".")
			l.todo("policies", "", "", "A policy is missing", t[1])
		}
		l.shown[one.ID] = one
	}
	l.sum("policy", "Policies", bad, nil, many(n, "policy covers", "policies cover")+" everything, and each was read in the last year.")
}

func (l *looker) risks() {
	bad, n := []string{}, 0
	for _, r := range l.Risks {
		n++
		if r.State != "open" {
			continue
		}
		if r.DueOn < l.Today {
			bad = append(bad, r.What+": the plan was due on "+r.DueOn+".")
		}
		if r.DueOn <= Add(l.Today, 30) {
			l.todo("risks", r.ID, r.DueOn, r.What, r.Who+": "+r.Plan)
		}
	}
	if n == 0 {
		bad = append(bad, "The list is empty. Nobody has asked yet what could go wrong.")
		l.todo("risks", "", "", "Begin the list of risks", "It is the first thing anyone asks for after a breach")
	}
	l.sum("risks", "Plans against the risks", bad, nil, "No plan is late.")
	list := Shown{"risk_list", "The list of risks", Good, many(n, "risk is", "risks are") + " on it."}
	if n == 0 {
		list.State, list.Says = Bad, "It is empty."
	}
	l.shown["risk_list"] = list
}

func (l *looker) incidents() {
	bad, open := []string{}, 0
	for _, i := range l.Incidents {
		if i.ClosedOn != "" {
			continue
		}
		open++
		if i.Records == "yes" && i.BreachID == "" {
			bad = append(bad, i.ID+": records got out, and it is not in the part privacy yet.")
			l.todo("incidents", i.ID, "", "Open it as a breach in the part privacy", i.What)
			continue
		}
		due := Add(i.FoundOn, map[bool]int{true: 3, false: 30}[i.Records == "unknown"])
		if due < l.Today {
			bad = append(bad, i.ID+" has been open since "+i.FoundOn+".")
		}
		l.todo("incidents", i.ID, due, map[bool]string{true: "Find out whether records got out", false: "Bring an incident to an end"}[i.Records == "unknown"], i.What)
	}
	l.sum("incidents", "Incidents", bad, nil, map[bool]string{true: "None is open.", false: many(open, "is", "are") + " open, none for too long."}[open == 0]+" "+many(len(l.Incidents), "was", "were")+" written down in all.")
}

func (l *looker) points() {
	for _, p := range rule.Points {
		v := PointView{Point: p, URL: p.URL(), State: Good, Shown: []Shown{}}
		if i := slices.IndexFunc(l.Decisions, func(d Decision) bool { return d.ID == p.Ref && d.Choice != "open" }); i >= 0 {
			v.Decision = &l.Decisions[i]
		}
		for _, id := range p.By {
			if id == "decision" {
				if v.Decision == nil {
					v.Shown = append(v.Shown, Shown{id, "Decide", Unknown, "Somebody has to write down whether this is for us."})
				}
				continue
			}
			v.Shown = append(v.Shown, l.shown[id])
		}
		for _, s := range v.Shown {
			if s.State == Bad || s.State == Unknown && v.State == Good {
				v.State = s.State
			}
		}
		// A decision stands in for the proof when the point is done in another way, or is not for this company.
		if v.Decision != nil && v.Decision.Choice != "done" {
			v.State = Decided
		}
		if v.State == Unknown && len(p.By) == 1 && p.By[0] == "decision" {
			l.todo("rule", p.Ref, "", "Decide whether this is for us: "+p.Title, p.Ref)
		}
		l.out.Counts[v.State]++
		l.out.Points = append(l.out.Points, v)
	}
}
