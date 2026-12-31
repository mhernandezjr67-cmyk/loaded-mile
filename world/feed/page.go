package main

import (
	"fmt"
	"slices"
	"strings"
)

func group(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func cash(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	return fmt.Sprintf("%s$%s.%02d", sign, group(c/100), c%100)
}

func share(a, b int64) string {
	if b == 0 {
		return "none"
	}
	return fmt.Sprintf("%d.%d%%", a*1000/b/10, a*1000/b%10)
}

type page struct{ strings.Builder }

func (p *page) f(format string, a ...any) { fmt.Fprintf(p, format+"\n", a...) }

func (p *page) table(head string, rows ...[]string) {
	cols := strings.Split(head, "|")
	p.f("| %s |", strings.Join(cols, " | "))
	line := "| ---"
	for _, c := range cols[1:] {
		if slices.Contains([]string{"State", "Result", "Example", "Examples", "SHA-256"}, c) {
			line += " | ---"
		} else {
			line += " | ---:"
		}
	}
	p.f("%s |", line)
	for _, r := range rows {
		for i := range r {
			r[i] = strings.ReplaceAll(r[i], "|", "/")
		}
		p.f("| %s |", strings.Join(r, " | "))
	}
	p.f("")
}

func (p *page) counts(head string, list []Count, most int) {
	rows := [][]string{}
	for i, x := range list {
		if i == most {
			break
		}
		rows = append(rows, []string{x.What, group(int64(x.Count)), x.Example})
	}
	if !slices.ContainsFunc(rows, func(r []string) bool { return r[2] != "" }) {
		head = strings.TrimSuffix(head, "|Example")
		for i := range rows {
			rows[i] = rows[i][:2]
		}
	}
	if len(rows) > 0 {
		p.table(head, rows...)
	}
}

func n(x int) string { return group(int64(x)) }

func got[T any](c *Card, name string) *T {
	if p := c.Parts[name]; p != nil && p.Status == "scored" {
		if v, ok := p.Score.(*T); ok {
			return v
		}
	}
	return nil
}

// markdown is the scorecard for people.
func (c *Card) markdown() string {
	p := &page{}
	p.f("# Scorecard\n")
	p.f("%s made-up trips, %d agencies, the year %d, played until %s. Seed %d, code at commit `%s`. All data is made up.\n", n(c.Trips), c.Agencies, c.Year, c.Until, c.Seed, c.Commit)
	m := got[MoneyScore](c, "claims_and_payments")
	if m != nil {
		t := m.Total
		p.table("The headline|",
			[]string{"Money that was due", cash(t.Due + t.PatientDue)},
			[]string{"Money collected", cash(t.Got+t.PatientGot) + " (" + fmt.Sprintf("%d.%02d%%", t.CollectedBps/100, t.CollectedBps%100) + ")"},
			[]string{"Of that, on claims a person had to file by hand", cash(m.People.HandCents) + " on " + n(m.People.HandTrips) + " trips"},
			[]string{"Trips with money missing", n(t.MissedTrips)},
			[]string{"Trips billed that nobody owes for", n(mistakes(m, "billed a trip nobody owes for"))},
			[]string{"Filing deadlines missed", n(m.Deadlines.Missed)},
			[]string{"Times a person was needed", n(m.People.Touches) + fmt.Sprintf(" (%.1f per 100 trips)", m.People.Per100)},
			[]string{"Trips where better software could have avoided it", n(m.People.Avoidable)})
		p.f("The collected share assumes an office that does everything the software asks, never makes a mistake, and files by hand whatever the software cannot send. A real office will collect less. The count of times a person was needed shows how much rests on that.\n")
	}
	p.f("## Every part\n")
	rows := [][]string{}
	for _, name := range allParts {
		x := c.Parts[name]
		says := x.Why
		if x.Status == "scored" {
			says = c.line(name)
			if x.From != "" {
				says += ". (Run by itself: " + x.From + ")"
			}
		}
		rows = append(rows, []string{strings.ReplaceAll(name, "_", " "), strings.ReplaceAll(x.Status, "_", " "), says})
	}
	p.table("Part|State|Result", rows...)

	if m != nil {
		p.f("## Money\n")
		row := func(r Row) []string {
			return []string{r.Name, n(r.Trips), cash(r.Due + r.PatientDue), cash(r.Got + r.PatientGot), fmt.Sprintf("%d.%02d%%", r.CollectedBps/100, r.CollectedBps%100), n(r.Touches)}
		}
		rows = nil
		for _, r := range m.Agencies {
			rows = append(rows, row(r))
		}
		p.table("Agency|Trips|Due|Collected|Share|Times a person was needed", rows...)
		rows = nil
		for _, r := range m.Payers {
			rows = append(rows, []string{r.Name, n(r.Trips), cash(r.Due), cash(r.Got), cash(r.Short)})
		}
		p.table("Payer|Trips|Should have paid|Paid|Missing", rows...)
		rows = nil
		for _, g := range m.Missing {
			rows = append(rows, []string{g.Why, n(g.Trips), cash(g.Cents), g.Example})
		}
		p.f("### Why money is missing\n")
		p.table("Reason|Trips|Money|Example", rows...)
		p.f("### Mistakes\n")
		rows = nil
		for _, x := range m.Mistakes {
			rows = append(rows, []string{x.What, n(x.Count), strings.Join(x.Trips[:min(2, len(x.Trips))], ", ")})
		}
		if len(rows) == 0 {
			p.f("None.\n")
		} else {
			p.table("Mistake|Count|Examples", rows...)
		}
		p.f("The books and the payers agree on %s claims and differ on %s, by %s in all. %s sat unposted on the last day.\n", n(m.Books.Agree), n(m.Books.Differ), cash(m.Books.Cents), cash(m.Books.Held))
		p.f("### Deadlines\n")
		p.f("%s claims that should have been paid missed the last day to file, worth %s. On %s of them the record was ready less than 14 days before that day. %s more were not counted, because the crew finished the chart after the last day.\n", n(m.Deadlines.Missed), cash(m.Deadlines.Cents), n(m.Deadlines.Tight), n(m.Deadlines.CrewLate))
		p.f("### People\n")
		p.f("%s trips needed a person. For %s no software could have avoided it, because a fact was missing or two records disagreed.\n", n(m.People.Trips), n(m.People.Fair))
		p.counts("Why a person was needed|Times|Example", m.People.ByReason, 15)
		p.f("Claims the software could not send, so a person filed or closed them:\n")
		p.counts("What it said|Claims|Example", m.People.HandFiled, 12)
		p.f("### What the outside world did\n")
		rows = nil
		for _, k := range sortedKeys(m.World) {
			rows = append(rows, []string{strings.ReplaceAll(k, "_", " "), n(m.World[k])})
		}
		p.table("Event|Times", rows...)
	}
	if h := got[heartScore](c, "core"); h != nil {
		p.f("## Core, with nobody at the desk\n")
		p.counts("Why it stopped for a person|Trips|Example", h.Reasons, 12)
		p.counts("Claims that were wrong|Claims|Example", h.Wrong, 8)
	}
	if h := got[mailScore](c, "mailroom"); h != nil && len(h.HeldWhy) > 0 {
		p.f("## Mailroom\n")
		held := map[string]string{}
		for k := range h.HeldWhy {
			held[k] = h.Examples["held: "+k]
		}
		p.counts("Held for a person without need|Papers|Example", counts(h.HeldWhy, held), 8)
	}
	if h := got[auditScore](c, "compliance"); h != nil {
		p.f("## Compliance\n")
		rows = nil
		for _, k := range h.Kinds {
			rows = append(rows, []string{k.What, n(k.Tried), n(k.Stopped + k.Asked), n(k.Missed)})
		}
		p.table("False claim|Tried|Held|Let through", rows...)
		p.counts("Why true claims were held|Claims|Example", h.Why, 8)
	}
	if m := got[memberScore](c, "coverage"); m != nil {
		p.f("## Coverage\n")
		p.counts("Why a person was needed|Patients|Example", m.Why, 12)
	}
	if b := got[bankScore](c, "gateway"); b != nil {
		p.f("## Bank files\n")
		p.counts("Why a person was asked|Times|Example", b.Why, 12)
	}
	if x := got[codeScore](c, "coding"); x != nil {
		p.f("## Coding\n")
		p.counts("Wrong|Charts|Example", x.Wrong, 12)
		p.counts("Question on a chart with nothing wrong|Times|Example", x.Asked, 12)
	}
	if x := got[payScore](c, "facilities"); x != nil {
		p.f("## Who owes, the insurance or a facility\n")
		p.counts("Mistake|Rides|Example", x.Mistakes, 8)
		p.counts("Left to a person, by rule|Rides|Example", x.Why, 8)
	}
	if x := got[moveScore](c, "migrate"); x != nil {
		p.f("## Moving from an old billing program\n")
		p.counts("Wrong after the move|Records|Example", x.Wrong, 12)
		p.counts("The move stopped for|Times|Example", append(x.Stops, x.Refused...), 8)
		p.counts("Lost without a word when a person only answers what is asked|Records in one agency|Example", x.Unnoticed, 8)
	}
	if x := got[approveScore](c, "approvals"); x != nil {
		p.f("## Approval of planned rides\n")
		p.counts("Wrong|Requests|Example", x.Wrong, 8)
		p.counts("Why a person was needed|Requests|Example", x.Why, 12)
	}
	if x := got[crashScore](c, "accidents"); x != nil && len(x.Wrong) > 0 {
		p.f("## After an accident\n")
		p.counts("Wrong|Trips|Example", x.Wrong, 8)
	}
	if x := got[owedScore](c, "owed"); x != nil {
		p.f("## What private plans still owe\n")
		p.counts("Judged another way than by our count|Trips|Example", x.Mistakes, 8)
	}
	if x := got[seriesScore](c, "series"); x != nil && len(x.Wrong) > 0 {
		p.f("## Standing rides\n")
		p.counts("Judged wrong|Rides|Example", x.Wrong, 8)
	}
	if j := got[joinedScore](c, "joined"); j != nil {
		p.f("## The joined program\n")
		p.f("Crews' charts go in at one end and money comes out at the other. %s trips of %s, from %s, played for %s days. A careful made-up office answers every question.\n", n(j.Trips), strings.Join(j.Agencies, " and "), j.From, n(j.Played))
		if l, r := j.Ledger, j.Reports; l != nil && r != nil {
			p.f("`ledger` closed %d months while it ran: %s of %s in the bank and %s of %s in card payments are in the journals. %d of %d numbers in `reports` are what payers and patients really paid, and %d of %d numbers of a past day were still the same when asked again at the end.\n", l.Months, cash(l.Booked), cash(l.Banked), cash(l.CardsIn), cash(l.Cards), r.Right, r.Numbers, r.Past-howMany(r.Changed), r.Past)
			p.counts("Journals that differ from the bank|Times|Example", append(l.Differ, l.Refused...), 8)
			p.counts("Reports that differ|Times|Example", append(append(r.Wrong, r.Changed...), r.Check...), 12)
		}
		p.table("The joined program|",
			[]string{"Money that was due", cash(j.Due + j.PatientDue)},
			[]string{"Money collected", fmt.Sprintf("%s (%d.%02d%%)", cash(j.Got-j.Extra+j.PatientGot), j.Bps/100, j.Bps%100)},
			[]string{"Trips with money missing", n(j.Short)},
			[]string{"Trips not closed at the end", n(j.Open)},
			[]string{"Questions people answered", fmt.Sprintf("%s (%.1f per 100 trips)", n(j.Questions), j.Per100)},
			[]string{"Trips where its books match the payers, and where not", n(j.Agree) + ", " + n(j.Differ)})
		if x := j.Trouble; x != nil && x.Disputes+x.Bankrupt+x.Died > 0 {
			p.f("%s bills were disputed. %s patients went bankrupt, %s of them only for a while, and %s died, %s of them with an estate. %s of their bills were written off and %s went on.\n", n(x.Disputes), n(x.Bankrupt), n(x.Dismissed), n(x.Died), n(x.Estates), n(x.Forgiven), n(x.Resumed))
		}
		if x := j.Handed; x != nil && x.Packages > 0 {
			p.f("`handback` gave each agency all of its data back: %s files, and %s of %s facts in them are right.\n", n(x.Files), n(x.Right), n(x.Compared))
			p.counts("Wrong in the data given back|Times|Example", x.Wrong, 8)
		}
		if x := j.Free; x != nil && x.Asked > 0 {
			p.f("%s patients asked for help with a bill. %s got free care, worth %s, and %s paid month by month.\n", n(x.Asked), n(x.Given), cash(x.Cents), n(x.Plans))
		}
		rows = nil
		for _, g := range j.WhyShort {
			rows = append(rows, []string{g.Why, n(g.Trips), cash(g.Cents), g.Example})
		}
		p.table("Why money is missing|Trips|Money|Example", rows...)
		p.counts("Refused or closed because|Trips|Example", j.Stuck, 12)
		p.counts("What it asked people|Times|Example", j.Reasons, 12)
		if len(j.Mistakes) > 0 {
			p.counts("Mistake|Trips|Example", j.Mistakes, 8)
		}
		if len(j.Surprises) > 0 {
			p.counts("Question that could not be answered as asked|Times|Example", j.Surprises, 8)
		}
	}
	p.f("## To check a run\n")
	p.table("What|SHA-256", []string{"Answer key", "`" + c.WorldSHA + "`"}, []string{"Every file sent and received", "`" + c.FilesSHA + "`"}, []string{"This result", "`" + c.ResultSHA + "`"})
	p.f("The result leaves out %s, which run against a real clock or real programs.", strings.Join(loose, ", "))
	return p.String()
}

func mistakes(m *MoneyScore, what string) int {
	for _, x := range m.Mistakes {
		if x.What == what {
			return x.Count
		}
	}
	return 0
}

// line is one part's score in a sentence.
func (c *Card) line(name string) string {
	switch name {
	case "claims_and_payments":
		m := got[MoneyScore](c, name)
		return fmt.Sprintf("%s of %s collected", cash(m.Total.Got+m.Total.PatientGot), cash(m.Total.Due+m.Total.PatientDue))
	case "learning":
		l := got[learnScore](c, name)
		return l.line()
	case "charting":
		s := got[chartScore](c, name)
		return fmt.Sprintf("%s charts, %s entries, %d refused. Asked about %s of %s planted gaps. %s of %s good charts got a question they did not need", n(s.Charts), n(s.Entries), s.Refused, n(s.Noticed), n(s.Gaps), n(s.Needless), n(s.Clean))
	case "coding":
		s := got[codeScore](c, name)
		return fmt.Sprintf("%s charts. Diagnosis right on %s, %d wrong. Level right on %s, %d wrong. Miles right on %s, %d wrong. Places right on %s, %d wrong. The rest left to a person. %s questions on charts with nothing wrong", n(s.Charts), n(s.Diagnosis.Right), s.Diagnosis.Wrong, n(s.Level.Right), s.Level.Wrong, n(s.Miles.Right), s.Miles.Wrong, n(s.Places.Right), s.Places.Wrong, n(s.Needless))
	case "rulebook":
		s := got[ruleScore](c, name)
		return fmt.Sprintf("Level right on %s of %s, deadline on %s of %s. Priced %s of %s, %d wrong, the rest left to a person", n(s.Level.Right), n(s.Level.Asked), n(s.Deadline.Right), n(s.Deadline.Asked), n(s.Price.Right), n(s.Price.Asked), s.Price.Wrong)
	case "patients":
		s := got[billScore](c, name)
		return fmt.Sprintf("%s balances, %s billed right, %d too much, %d too little. %d of %s protected patients billed", n(s.Asked), n(s.Right), s.TooMuch, s.TooLittle, s.Harmed, n(s.Protected))
	case "dispatch":
		s := got[callScore](c, name)
		return fmt.Sprintf("%d calls in %d days, %d missing from the billing list, %d with wrong miles. Listed %d of %d missing papers", s.Calls, s.Days, s.Lost, s.WrongMiles, s.Caught, s.Missing)
	case "mailroom":
		s := got[mailScore](c, name)
		return fmt.Sprintf("%d papers, %d kinds right, %d of %d trips right, %d tied to a wrong trip. %d of %d sent on alone had a mistake", s.Papers, s.Kind, s.Trip, s.Trips, s.WrongTrip, s.SentWrong, s.SentOn)
	case "core":
		s := got[heartScore](c, name)
		return fmt.Sprintf("%d trips, %d finished alone, %d stopped for a person (%d without need). %d claims, %d wrong, %d sent twice", s.Trips, s.Finished, s.Waiting, s.Needless, s.Claims, s.WrongClaim, s.Twice)
	case "workspace":
		s := got[deskScore](c, name)
		return fmt.Sprintf("Opened %s trips and %s items. %d of %d searches, %d of %d changes and %d of %d questions right", n(s.Shown), n(s.ItemsShown), s.Found, s.Searches, s.ChangesOK, s.Changes, s.Right, s.Questions)
	case "compliance":
		s := got[auditScore](c, name)
		return fmt.Sprintf("Held %s of %s false claims. Let %s of %s true claims through", n(s.Caught), n(s.False), n(s.Passed), n(s.True))
	case "coverage":
		s := got[memberScore](c, name)
		return fmt.Sprintf("Asked real 270 questions about %s patients. Never finished %s, said \"nobody\" wrongly %s times, missed a payer %s times, named a wrong one %s times. %s needed a person, %s of them with a good card", n(s.Checks), n(s.Unfinished), n(s.Nobody), n(s.Missed), n(s.Extra), n(s.Person), n(s.Needless))
	case "gateway":
		s := got[bankScore](c, name)
		return fmt.Sprintf("Read %s bank files. %s of %s payments right to the cent, day and payment number. %d missing, %d passed on that no payer sent, %d of %d take-backs overlooked, %d of %d damaged files used. %s questions, %s needless", n(s.Files), n(s.Right), n(s.Payments), s.Missing, s.Extra, s.NotTakenBack, s.Reversals, s.Swallowed, s.Damaged, n(s.Questions), n(s.Needless))
	case "series":
		s := got[seriesScore](c, name)
		return fmt.Sprintf("%s dialysis patients of Medicare, %s rides. %s judged right, %d wrong, %d on the day the statement was signed. %d of %d patients reminded of a statement that runs out", n(s.Patients), n(s.Rides), n(s.Right), s.Rides-s.Right-s.Edge, s.Edge, s.Reminded, s.Uncovered)
	case "facilities":
		s := got[payScore](c, name)
		return fmt.Sprintf("Asked who owes for %s rides. Found %d of %d that a nursing home owes for, and named a facility wrongly %d times. %s left to a person", n(s.Asked), s.Found, s.Owed, s.False, n(s.Person))
	case "migrate":
		s := got[moveScore](c, name)
		all, right := 0, 0
		for k, v := range s.Records {
			all, right = all+v, right+s.Right[k]
		}
		return fmt.Sprintf("Moved %s records of an old billing program, %s right. Owed before %s, after %s. %d of %d people typed in twice joined, %d asked about, %d mixed up. %d of %d columns understood, %d left out without a word", n(all), n(right), cash(s.OldOwed), cash(s.Owed), s.Joined, s.Alike, s.Asked, s.Mixed, s.Columns.Right, s.Columns.All, len(s.Columns.Silent))
	case "approvals":
		s := got[approveScore](c, name)
		return fmt.Sprintf("Asked private plans to approve %s rides in %s requests. %s settled without a person. %d went wrong, %d rides asked about twice", n(s.Rides), n(s.Asked), n(s.AtOnce), howMany(s.Wrong), s.Twice)
	case "accidents":
		s := got[crashScore](c, name)
		return fmt.Sprintf("%s trips, %s of people who were hurt. %s of those held until the facts were known, %d other trips held. The right payers in the right order for %s", n(s.Trips), n(s.Hurt), n(s.Held), s.Needless, n(s.Right))
	case "checkup":
		s := got[lookScore](c, name)
		return fmt.Sprintf("%d careless agency-years, %s rides in their files. Insurers still owed %s on %s; it named rides worth %s of that, and says %s. %d rides named that lack nothing. %d of %d paid twice found", s.Agencies, n(s.Rides), cash(s.LostCents), n(s.Lost), cash(s.FoundOwed), cash(s.Says), s.False, s.TwiceHit, s.Twice)
	case "recheck":
		s := got[bookedScore](c, name)
		return fmt.Sprintf("%s patients with booked rides. %s bookings no longer right: %s named, %s left to a person because no payer could know, %d not noticed. %d of %s right bookings complained about", n(s.Riders), n(s.Changed), n(s.Named), n(s.Sent), s.Missed, s.Needless, n(s.Riders-s.Changed))
	case "owed":
		s := got[owedScore](c, name)
		return fmt.Sprintf("Judged %s trips of private plans. Found %d of %d paid too little, %d named wrongly. The right penalty for %s of %s paid late (%s more go to a lawyer, with the right sum), and one for %d paid in time", n(s.Asked), s.Found, s.Short, s.False, n(s.LateHit), n(s.Late), n(s.Lawyer), s.LateNot)
	case "joined":
		s := got[joinedScore](c, name)
		return fmt.Sprintf("%s trips from chart to closed, %s of %s collected. %s questions for people. Books match the payers on %s trips, differ on %s", n(s.Trips), cash(s.Got-s.Extra+s.PatientGot), cash(s.Due+s.PatientDue), n(s.Questions), n(s.Agree), n(s.Differ))
	case "storms":
		s := got[joinedScore](c, name)
		w := s.Storm
		return fmt.Sprintf("The same trips, with the program killed %d times, the database fallen over %d times, %d days without the clearinghouse, %d without the payers' website and %d connections cut in the middle: %s of %s collected, books match on %s trips, differ on %s", w.Kills, w.Falls, w.DeadDays, w.DeadWeb, w.Cuts, cash(s.Got-s.Extra+s.PatientGot), cash(s.Due+s.PatientDue), n(s.Agree), n(s.Differ))
	case "ops":
		s := got[opsScore](c, name)
		if !s.UpOK || !s.ScanOK {
			return "Failed: " + s.Problems["everything together"] + " " + s.Scan
		}
		return fmt.Sprintf("Started %d services, backed up, restored and stopped. Scan passed", len(s.Working))
	}
	return ""
}

func howMany(list []Count) (n int) {
	for _, c := range list {
		n += c.Count
	}
	return
}
