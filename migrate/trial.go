package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"loadedmile/migrate/internal/books"
	"loadedmile/migrate/internal/columns"
	"loadedmile/migrate/internal/fake"
	"loadedmile/migrate/internal/office"
	"loadedmile/migrate/internal/score"
)

func samples(out string, trips int, seed int64, style, today string) error {
	if out == "" {
		return errors.New("-out must be a new folder")
	}
	if err := fake.Make(out, trips, seed, style, today); err != nil {
		return err
	}
	return say(map[string]string{"export": filepath.Join(out, "export"), "answer_key": filepath.Join(out, "truth.json")})
}

func scored(truth, work string) error {
	k, err := score.ReadKey(truth)
	if err != nil {
		return err
	}
	d, err := books.Read(filepath.Join(work, "practice"))
	if err != nil {
		return err
	}
	return say(score.Records(d, k))
}

// Trial is a whole move of made-up data, with the answer key playing the person.
type Trial struct {
	Style    string             `json:"style"`
	Trips    int                `json:"trips"`
	Columns  *score.Columns     `json:"columns"`
	Practice *office.Report     `json:"practice"`
	Score    *score.Result      `json:"score"`
	Seconds  map[string]float64 `json:"seconds"`
	Live     int                `json:"live_version"`
	OK       bool               `json:"ok"`
}

// trial makes an export, moves it and scores it. Everything lands in out.
func trial(out string, trips int, seed int64, style, today string) (*Trial, error) {
	if out == "" {
		return nil, errors.New("-out must be a new folder")
	}
	t := &Trial{Style: style, Trips: trips, Seconds: map[string]float64{}}
	clock := time.Now()
	lap := func(n string) {
		t.Seconds[n] = float64(time.Since(clock).Milliseconds()) / 1000
		clock = time.Now()
	}
	if err := fake.Make(out, trips, seed, style, today); err != nil {
		return nil, err
	}
	lap("make")
	k, err := score.ReadKey(filepath.Join(out, "truth.json"))
	if err != nil {
		return nil, err
	}
	o, err := office.Open(filepath.Join(out, "export"), filepath.Join(out, "work"), today, stamp)
	if err != nil {
		return nil, err
	}
	defer o.Close()
	s := office.Settings{Agencies: []columns.Agency{{AgencyID: "BAY", Name: "Bayline EMS"}}, CutoverOn: today, CleanNeeded: 5, NPI: map[string]string{}}
	if style == "c" {
		s.Agencies = append(s.Agencies, columns.Agency{AgencyID: "CFA", Name: "Coastal First Ambulance"})
	}
	if err := o.SaveSettings(s); err != nil {
		return nil, err
	}
	clock = time.Now()
	p, err := o.Plan()
	if err != nil {
		return nil, err
	}
	lap("plan")
	t.Columns = score.Mapping(p.Mappings, k)
	for _, a := range score.Answers(p.Mappings, k, today) {
		if a.Holds == "" { // a sheet that holds no records
			a.Holds, a.Columns = "nothing", nil
		}
		if _, err := o.Approve(a); err != nil {
			return nil, fmt.Errorf("%s: %w", a.Layout, err)
		}
	}
	clock = time.Now()
	if t.Practice, err = o.Practice(); err != nil {
		return nil, err
	}
	lap("practice")
	d, err := books.Read(filepath.Join(out, "work", "practice"))
	if err != nil {
		return nil, err
	}
	t.Score = score.Records(d, k)
	if k.Fix != nil {
		// One amount can not be read, so the totals can not match and going live has
		// to be refused. The old office corrects it and exports again.
		if t.Practice.Proof.OK {
			return t, errors.New("a payment is missing and the proof did not notice")
		}
		if _, err := o.GoLive("Pat Example", "too early"); !errors.Is(err, office.ErrInput) {
			return t, fmt.Errorf("going live was not refused: %v", err)
		}
		p := filepath.Join(out, "export", k.Fix.File)
		b, err := os.ReadFile(p)
		if err != nil {
			return t, err
		}
		if err := os.WriteFile(p, []byte(strings.Replace(string(b), k.Fix.Bad, k.Fix.Good, 1)), 0o644); err != nil {
			return t, err
		}
		if t.Practice, err = o.Practice(); err != nil {
			return t, err
		}
	}
	bs, err := o.Blockers()
	if err != nil {
		return nil, err
	}
	for _, b := range bs {
		if b.Accept {
			if err := o.Accept(office.Accept{Kind: b.What, Count: b.Count, Amount: b.Amount, Person: "Pat Example", Date: today, Note: "Planted on purpose"}); err != nil {
				return nil, err
			}
		}
	}
	clock = time.Now()
	if t.Live, err = o.GoLive("Pat Example", "trial"); err != nil {
		return t, err
	}
	lap("live")
	t.OK = t.Score.OK && t.Practice.Proof.OK
	return t, nil
}

func trialCommand(out string, trips int, seed int64, style, today string) error {
	t, err := trial(out, trips, seed, style, today)
	if t != nil {
		if e := say(t); e != nil {
			return e
		}
	}
	if err == nil && !t.OK {
		err = errors.New("the move is not right, see score and proof")
	}
	return err
}

func serve(*office.Office, string) error { _ = os.Stdout; return errors.New("not built yet") }
