// Package desk is what the Loaded Mile app calls. It joins the app's own trips
// to a made-up year of history for the same agencies, and runs everything in one go.
package desk

import (
	"encoding/json"
	"strings"
	"sync"

	"loadedmile/learning"
	"loadedmile/learning/sample"
)

// Result is everything the app's Learning screen shows.
type Result struct {
	HistoryTrips int                  `json:"history_trips"`
	Predictions  learning.Predictions `json:"predictions"` // the app's own claims only
	Lost         learning.LostMoney   `json:"lost"`
	Rules        *learning.RuleBook   `json:"rules"`
	Answers      learning.Answers     `json:"answers"`
	Briefs       []learning.Brief     `json:"briefs"`
	Months       [][]learning.Monthly `json:"months"` // newest month first, one entry for each agency
	Accuracy     *learning.Accuracy   `json:"accuracy"`
}

// The history never changes, so it is made, learned from and tested once.
var past = sync.OnceValues(func() (h struct {
	book      *learning.Book
	model     *learning.Model
	accuracy  *learning.Accuracy
	forecasts map[string]*learning.Forecast
}, err error) {
	h.book = history()
	if err = h.book.Prepare(); err != nil {
		return
	}
	if h.model, err = learning.Train(h.book); err != nil {
		return
	}
	h.forecasts = map[string]*learning.Forecast{}
	for _, a := range h.book.Agencies {
		h.forecasts[a.AgencyID] = learning.ForecastCash(h.book, a.AgencyID)
	}
	h.accuracy, err = learning.Measure(h.book, learning.AddDays(h.book.AsOf, -140))
	return
})

// history drops the last two weeks' unsent claims and open questions: the app brings its own.
func history() *learning.Book {
	b, _ := sample.Make(1, 9000)
	b.Questions = nil
	made, sent, drop := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, c := range b.Claims {
		made[c.TripID] = true
		sent[c.TripID] = sent[c.TripID] || c.SentOn != nil
	}
	trips := b.Trips[:0:0]
	for _, t := range b.Trips {
		if made[t.TripID] && !sent[t.TripID] && t.ServiceDate > learning.AddDays(b.AsOf, -14) {
			drop[t.TripID] = true
			continue
		}
		trips = append(trips, t)
	}
	claims, decisions := b.Claims[:0:0], b.Decisions[:0:0]
	for _, c := range b.Claims {
		if !drop[c.TripID] {
			claims = append(claims, c)
		}
	}
	for _, d := range b.Decisions {
		if !drop[d.TripID] {
			decisions = append(decisions, d)
		}
	}
	b.Trips, b.Claims, b.Decisions = trips, claims, decisions
	return b
}

// join puts the app's trips after the history. The app's own payers and limits win.
func join(h, app *learning.Book) *learning.Book {
	b := &learning.Book{MadeUp: h.MadeUp && app.MadeUp, AsOf: app.AsOf, Agencies: app.Agencies, Questions: app.Questions}
	have := map[string]bool{}
	for _, p := range app.Payers {
		have[p.PayerID] = true
		b.Payers = append(b.Payers, p)
	}
	for _, p := range h.Payers {
		if !have[p.PayerID] {
			b.Payers = append(b.Payers, p)
		}
	}
	b.Trips = append(append(b.Trips, h.Trips...), app.Trips...)
	b.Claims = append(append(b.Claims, h.Claims...), app.Claims...)
	b.Denials = append(append(b.Denials, h.Denials...), app.Denials...)
	b.Payments = append(append(b.Payments, h.Payments...), app.Payments...)
	b.Decisions = append(append(b.Decisions, h.Decisions...), app.Decisions...)
	return b
}

// Look studies the app's trips (JSON, as in learning/README.md) with its rule book, which may be empty.
func Look(book, rules string) (*Result, error) {
	app, err := learning.Read(strings.NewReader(book))
	if err != nil {
		return nil, err
	}
	rb := &learning.RuleBook{Rules: []learning.Rule{}}
	if rules != "" {
		if rb, err = learning.ParseRules([]byte(rules)); err != nil {
			return nil, err
		}
	}
	h, err := past()
	if err != nil {
		return nil, err
	}
	all := join(h.book, app)
	if err := all.Prepare(); err != nil {
		return nil, err
	}
	if err := learning.UpdateRules(all, rb); err != nil {
		return nil, err
	}
	r := &Result{HistoryTrips: len(h.book.Trips), Rules: rb, Lost: learning.FindLost(all), Answers: learning.AnswerQuestions(all, rb), Accuracy: h.accuracy}
	mine := map[string]bool{}
	for _, t := range app.Trips {
		mine[t.TripID] = true
	}
	r.Predictions = h.model.Predict(all)
	claims := []learning.Prediction{}
	for _, p := range r.Predictions.Claims {
		if mine[p.TripID] {
			claims = append(claims, p)
		}
	}
	r.Predictions.Claims = claims
	r.Briefs = learning.DailyBriefs(all, r.Lost, &r.Predictions, rb)
	for i := range r.Briefs { // the forecast looks back over many days, so it is made once, from the history alone
		r.Briefs[i].Forecast = h.forecasts[r.Briefs[i].AgencyID]
	}
	for m := 0; m < 2; m++ {
		month := all.AsOf[:7]
		if m == 1 {
			month = learning.AddDays(all.AsOf[:8]+"01", -1)[:7]
		}
		l, err := learning.MonthlyReports(all, month, rb)
		if err != nil {
			return nil, err
		}
		r.Months = append(r.Months, l)
	}
	return r, nil
}

// Change approves a rule, or rejects it or switches it off, and returns the new rule book.
func Change(rules, id, by, on, why string, approve bool) (*learning.RuleBook, error) {
	rb, err := learning.ParseRules([]byte(rules))
	if err != nil {
		return nil, err
	}
	if approve {
		err = rb.Approve(id, by, on)
	} else {
		err = rb.Close(id, by, on, why)
	}
	if err != nil {
		return nil, err
	}
	return rb, nil
}

// Text turns any answer into JSON for the page.
func Text(v any, err error) (string, error) {
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(v)
	return string(raw), err
}
