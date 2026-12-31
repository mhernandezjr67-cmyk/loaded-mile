// Package sample makes a made-up agency with a made-up book of protocols. Nothing in it is
// medical advice: it gives no doses on purpose.
package sample

import (
	"context"
	_ "embed"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"loadedmile/protocols/book"
	"loadedmile/protocols/server"
)

// Agency is the made-up agency's ID.
const Agency = "AGY-CEDAR"

// Me is who this computer is while there is no sign-in. In the sample they are its medical
// director, so that everything can be tried.
const Me = "this computer"

//go:embed protocols.txt
var protocols string

//go:embed policies.txt
var policies string

var people = []server.Member{
	{StaffID: "CRW-CEDAR-01", Name: "Emery Testwood", Kind: "PARAMEDIC"}, {StaffID: "CRW-CEDAR-02", Name: "Casey Placeholder", Kind: "EMT"}, {StaffID: "CRW-CEDAR-03", Name: "Jules Exampleton", Kind: "PARAMEDIC"},
	{StaffID: "CRW-CEDAR-04", Name: "Finley Draft", Kind: "EMT"}, {StaffID: "CRW-CEDAR-05", Name: "Harper Trial", Kind: "PARAMEDIC"}, {StaffID: "CRW-CEDAR-06", Name: "Kai Pattern", Kind: "AEMT"},
	{StaffID: "CRW-CEDAR-07", Name: "Devon Mockup", Kind: "PARAMEDIC"}, {StaffID: "CRW-CEDAR-08", Name: "Gray Demo", Kind: "EMT"}, {StaffID: "CRW-CEDAR-09", Name: "Indigo Specimen", Kind: "PARAMEDIC"},
	{StaffID: "CRW-CEDAR-10", Name: "Lane Model", Kind: "EMT"}, {StaffID: "CRW-CEDAR-11", Name: "Blair Example", Kind: "EMT"}, {StaffID: "CRW-CEDAR-12", Name: "Avery Sample", Kind: "PARAMEDIC"}, {StaffID: "DSP-CEDAR-1", Name: "Noel Deskwell", Kind: "dispatcher"},
}

var subject = map[string]string{"Chest pain": "adult", "Children: how to begin": "child", "Newborns": "newborn", "Where to take patients": "transport", "What each level may do": "levels", "Help by bystanders and other services": "helpers",
	"Equipment, supplies and drugs": "equipment", "Protective equipment": "ppe", "Infection control": "infection", "After an exposure": "exposure", "Driving": "driving", "New staff": "new", "Charting": "charts", "Vehicle checks": "checks", "Security of drugs": "drugs", "Patients who refuse": "refusal", "Many patients at once": "mass"}

// Count says what was made.
type Count struct{ Documents, Reads int }

// Fill makes it. The same seed makes the same one.
func Fill(ctx context.Context, s *server.Server, seed uint64) (c Count, err error) {
	r := rand.New(rand.NewPCG(seed, 6))
	clock := s.Now
	defer func() { s.Now = clock }()
	now := clock().In(s.Zone).Truncate(time.Minute)
	set := func(t time.Time) { s.Now = func() time.Time { return t } }
	day := func(n int) string { return now.AddDate(0, 0, n).Format(time.DateOnly) }
	set(now.AddDate(0, 0, -420))
	if err := s.AddAgency(ctx, Agency, "Cedar Fork EMS (sample)", s.Zone.String()); err != nil {
		return c, err
	}
	if err := s.SaveSettings(ctx, Agency, "HR-1", 0, server.Settings{Directors: []server.Director{{UserID: "MD-1", Name: "Dr. Robin Fakewell", Title: "Medical director"}, {UserID: Me, Name: "Dr. Sam Tryout", Title: "Medical director, for trying this"}}, Days: 14, Months: 12}); err != nil {
		return c, err
	}
	if err := s.TakeStaff(ctx, Agency, people); err != nil {
		return c, err
	}
	// The first book, 400 days ago.
	set(now.AddDate(0, 0, -410))
	for kind, text := range map[string]string{"protocol": protocols, "policy": policies} {
		if _, err := s.Import(ctx, Agency, "MD-1", kind, text, true); err != nil {
			return c, err
		}
	}
	docs, err := s.Docs(ctx, Agency)
	if err != nil {
		return c, err
	}
	id := map[string]server.Doc{}
	for _, d := range docs {
		id[d.Title] = d
		c.Documents++
		d.Subject = subject[d.Title]
		if d.Subject == "equipment" {
			d.Kind = "list"
		}
		if d.Kind == "protocol" && d.Subject != "levels" && d.Subject != "transport" {
			d.Levels = []string{"eca", "emt", "aemt", "paramedic"}
		}
		if _, err := s.SaveDoc(ctx, Agency, "MD-1", d.DocID, d); err != nil {
			return c, err
		}
		if err := s.Sign(ctx, Agency, "MD-1", d.DocID, 1, "", "", false); err != nil {
			return c, err
		}
	}
	reads := func(d server.Doc, share float64, from, spread int) error {
		l, err := s.Docs(ctx, Agency)
		if err != nil {
			return err
		}
		x := l[slices.IndexFunc(l, func(y server.Doc) bool { return y.DocID == d.DocID })]
		v := x.Versions[0]
		right := []int{}
		for _, q := range v.Questions {
			right = append(right, q.Right)
		}
		for _, p := range people {
			if r.Float64() > share || !book.For(x.Levels, levelOf(p.Kind)) {
				continue
			}
			t := now.AddDate(0, 0, -from+r.IntN(spread)).Add(-time.Duration(r.IntN(600)) * time.Minute)
			set(t)
			if err := s.Read(ctx, Agency, p.StaffID, v.VersionID, p.StaffID, right, t, false); err != nil {
				return err
			}
			c.Reads++
		}
		return nil
	}
	for _, d := range docs {
		if err := reads(d, 1, 405, 12); err != nil {
			return c, err
		}
	}
	// Looked at again since, but for a few.
	set(now.AddDate(0, 0, -60))
	docs, err = s.Docs(ctx, Agency)
	if err != nil {
		return c, err
	}
	for i, d := range docs {
		if i%9 == 4 {
			continue
		}
		if err := s.Reviewed(ctx, Agency, "MD-1", d.Versions[0].VersionID, "Still right", true); err != nil {
			return c, err
		}
	}
	change := func(title, old, new, words, from string, at time.Time, qs []server.Question, sign bool) error {
		set(at)
		d := id[title]
		text := strings.Replace(d.Versions[0].Text, old, new, 1)
		if _, err := s.Draft(ctx, Agency, "MD-1", d.DocID, server.Version{Text: text, From: from, Change: words, MustRead: true, Questions: qs}); err != nil || !sign {
			return err
		}
		return s.Sign(ctx, Agency, "MD-1", d.DocID, 1, "", "", false)
	}
	ask := []server.Question{{Ask: "When do you call the hospital about a possible heart attack?", Options: []string{"After the second ECG", "From the scene, as soon as the first ECG shows it", "On arrival"}, Right: 1}}
	if err := change("Chest pain", "- Call the hospital before you leave the scene.", "- Call the hospital from the scene, as soon as the first ECG shows a heart attack. Do not wait for a second one.", "The hospital is called earlier: after the first ECG, not before leaving.", day(-20), now.AddDate(0, 0, -24), ask, true); err != nil {
		return c, err
	}
	if err := reads(id["Chest pain"], .7, 20, 12); err != nil {
		return c, err
	}
	if err := change("Stroke", "- Write down when the patient was last seen well.", "- Write down when the patient was last seen well, and by whom. Bring that person's phone number.", "Bring the phone number of whoever saw the patient well.", day(6), now.AddDate(0, 0, -2), nil, true); err != nil {
		return c, err
	}
	if err := reads(id["Stroke"], .3, 2, 2); err != nil {
		return c, err
	}
	return c, change("Driving", "- Everybody wears a belt.", "- Everybody wears a belt, also in the back whenever care allows it.", "Belts in the back too.", day(14), now.AddDate(0, 0, -1), nil, false)
}

func levelOf(kind string) string {
	if kind == "dispatcher" {
		return "office"
	}
	return strings.ToLower(kind)
}
