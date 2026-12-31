package book

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// controlled are the controlled drugs on charting's list, by their code. Schedules: 21 CFR 1308.12 to 1308.14.
var controlled = map[string]string{"4337": "Fentanyl", "3423": "Hydromorphone", "7052": "Morphine", "6130": "Ketamine", "1819": "Buprenorphine", "3322": "Diazepam", "6470": "Lorazepam", "6960": "Midazolam"}

type charting struct{ token string }

var client = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (b *Book) call(ctx context.Context, method, path string, in any) ([]byte, int, error) {
	var body io.Reader
	if in != nil {
		raw, _ := json.Marshal(in)
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(b.Set.Charting, "/")+path, body)
	if err != nil {
		return nil, 0, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.charting.token != "" {
		req.Header.Set("Authorization", "Bearer "+b.charting.token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("charting does not answer")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	return raw, resp.StatusCode, err
}

func (b *Book) get(ctx context.Context, path string, out any) (int, error) {
	for try := 0; ; try++ {
		if b.charting.token == "" {
			raw, code, err := b.call(ctx, "POST", "/api/v1/sign-in", map[string]string{"user_id": b.Set.User, "pin": b.Set.PIN, "device_id": "drugs-part"})
			if err != nil {
				return 0, err
			}
			var in struct{ Token string }
			if code != 200 || json.Unmarshal(raw, &in) != nil || in.Token == "" {
				return 0, fmt.Errorf("charting refused the sign-in (%d)", code)
			}
			b.charting.token = in.Token
		}
		raw, code, err := b.call(ctx, "GET", path, nil)
		if err != nil {
			return 0, err
		}
		if code == 401 && try == 0 {
			b.charting.token = ""
			continue
		}
		if code != 200 {
			return code, fmt.Errorf("charting answered %d", code)
		}
		return code, json.Unmarshal(raw, out)
	}
}

// dose is one controlled drug that a chart says the crew gave.
type dose struct {
	RxNorm string `json:"rxnorm"`
	Amount string `json:"amount"` // as charted
	Unit   string `json:"unit"`   // the code of the unit
	Label  string `json:"unit_label"`
	By     string `json:"by"`
	Time   string `json:"time"`
}

type coded struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

// readCharts picks up new and corrected charts. It remembers how far it came by the charts it has kept.
func (b *Book) readCharts(ctx context.Context, a *Agency) error {
	if b.Set.Charting == "" {
		return nil
	}
	var after int64
	if err := b.DB.QueryRow(ctx, `SELECT coalesce(max(last_seq),0) FROM charts WHERE agency_id=$1`, a.AgencyID).Scan(&after); err != nil {
		return err
	}
	var in struct {
		Trips []struct {
			TripID  string   `json:"trip_id"`
			Date    string   `json:"service_date"`
			LastSeq int64    `json:"last_seq"`
			Review  []string `json:"needs_review"`
		} `json:"trips"`
	}
	base := "/api/v1/agencies/" + url.PathEscape(a.ChartingID) + "/trips"
	if _, err := b.get(ctx, fmt.Sprintf("%s?status=finished&after_seq=%d", base, after), &in); err != nil {
		return err
	}
	slices.SortFunc(in.Trips, func(x, y struct {
		TripID  string   `json:"trip_id"`
		Date    string   `json:"service_date"`
		LastSeq int64    `json:"last_seq"`
		Review  []string `json:"needs_review"`
	}) int {
		return cmp.Compare(x.LastSeq, y.LastSeq)
	}) // so that a stop in the middle loses nothing
	for _, trip := range in.Trips {
		var c struct {
			Medications []struct {
				Time       string       `json:"time"`
				Medication *coded       `json:"medication"`
				Dose       *json.Number `json:"dose"`
				Unit       *coded       `json:"dose_unit"`
				By         any          `json:"by"`
				Before     *coded       `json:"before_arrival"`
			} `json:"medications"`
		}
		if _, err := b.get(ctx, base+"/"+url.PathEscape(trip.TripID), &c); err != nil {
			return err
		}
		doses := []dose{}
		for _, m := range c.Medications {
			if m.Medication == nil || controlled[m.Medication.Code] == "" || m.Before != nil && strings.EqualFold(m.Before.Label, "yes") {
				continue
			}
			d := dose{RxNorm: m.Medication.Code, Time: m.Time}
			if m.Dose != nil {
				d.Amount = m.Dose.String()
			}
			if m.Unit != nil {
				d.Unit, d.Label = m.Unit.Code, m.Unit.Label
			}
			switch by := m.By.(type) {
			case string:
				d.By = by
			case map[string]any:
				d.By, _ = by["user_id"].(string)
			}
			doses = append(doses, d)
		}
		if err := b.do(ctx, a.AgencyID, func(t *tx) error {
			if err := t.exec(`INSERT INTO charts (agency_id, trip_id, last_seq, date, doses) VALUES ($1,$2,$3,$4,$5) ON CONFLICT (agency_id, trip_id) DO UPDATE SET last_seq=excluded.last_seq, date=excluded.date, doses=excluded.doses`, a.AgencyID, trip.TripID, trip.LastSeq, trip.Date, doses); err != nil {
				return err
			}
			return t.compare(trip.TripID)
		}); err != nil {
			return err
		}
		b.crash("a chart is read")
	}
	return nil
}

// micrograms turns a charted dose into thousandths of a microgram, exactly. ok is false for a rate or a dose by weight.
func micrograms(amount, unit string) (n int64, ok bool) {
	by := map[string]int64{"3706001": 1_000_000_000, "3706021": 1_000_000, "3706015": 1000, "mg": 1_000_000, "mcg": 1000}[unit]
	r, good := new(big.Rat).SetString(amount)
	if by == 0 || !good || r.Sign() <= 0 {
		return 0, false
	}
	r.Mul(r, new(big.Rat).SetInt64(by))
	if !r.IsInt() || !r.Num().IsInt64() {
		return 0, false
	}
	return r.Num().Int64(), true
}

func inMg(n int64) string { // thousandths of a microgram, as people write doses
	r := big.NewRat(n, 1000)
	unit := " mcg"
	if n >= 1_000_000 {
		r, unit = big.NewRat(n, 1_000_000), " mg"
	}
	s := strings.TrimRight(strings.TrimRight(r.FloatString(6), "0"), ".")
	return s + unit
}

// compare holds the chart of a trip against the log. Both must say the same amount of each drug, given by the same people.
func (t *tx) compare(trip string) error {
	var doses []dose
	var day string
	err := t.QueryRow(t.ctx, `SELECT doses, date::text FROM charts WHERE agency_id=$1 AND trip_id=$2`, t.a.AgencyID, trip).Scan(&doses, &day)
	charted := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	rows, err := t.Query(t.ctx, `SELECT coalesce(i.item_id,''), v.vial_id, v.amount, e.person_id FROM events e JOIN event_vials v USING (seq) LEFT JOIN vials i ON i.agency_id=v.agency_id AND i.vial_id=v.vial_id
		WHERE e.agency_id=$1 AND e.trip_id=$2 AND e.type='give' AND NOT EXISTS (SELECT 1 FROM voided x WHERE x.seq=e.seq) ORDER BY e.at, e.seq`, t.a.AgencyID, trip)
	if err != nil {
		return err
	}
	type given struct {
		Item, Vial string
		Amount     int64
		By         string
	}
	log, err := pgx.CollectRows(rows, pgx.RowToStructByPos[given])
	if err != nil {
		return err
	}
	type side struct {
		n     int64
		by    []string
		vials []string
		odd   string
	}
	type pair struct{ chart, log side }
	drugs := map[string]*pair{}
	at := func(code string) *pair {
		if drugs[code] == nil {
			drugs[code] = &pair{}
		}
		return drugs[code]
	}
	for _, d := range doses {
		s := &at(d.RxNorm).chart
		n, ok := micrograms(d.Amount, d.Unit)
		if !ok {
			s.odd = strings.TrimSpace(d.Amount + " " + d.Label)
			if d.Amount == "" {
				s.odd = "a dose without an amount"
			}
		}
		s.n += n
		if d.By != "" && !slices.Contains(s.by, d.By) {
			s.by = append(s.by, d.By)
		}
	}
	for _, g := range log {
		item := t.a.item(g.Item)
		if item == nil || item.RxNorm == "" {
			continue // the container itself is a question already
		}
		s := &at(item.RxNorm).log
		n := g.Amount
		if item.Unit == "mg" {
			n *= 1000
		}
		s.n += n
		s.vials = append(s.vials, g.Vial)
		if !slices.Contains(s.by, g.By) {
			s.by = append(s.by, g.By)
		}
	}
	now := map[string]Question{}
	if charted {
		for code, p := range drugs {
			name := controlled[code]
			if name == "" {
				name = code
			}
			slices.Sort(p.chart.by)
			slices.Sort(p.log.by)
			text, kind := "", ""
			switch {
			case len(p.log.vials) == 0:
				kind, text = "chart_only", fmt.Sprintf("The chart of trip %s says %s was given, and no container was written down for it.", trip, name)
			case len(p.chart.by) == 0 && p.chart.n == 0 && p.chart.odd == "":
				kind, text = "log_only", fmt.Sprintf("%s %s was written down as given on trip %s (%s), and the chart does not mention it.", inMg(p.log.n), name, trip, strings.Join(p.log.vials, ", "))
			case p.chart.odd != "":
				kind, text = "chart_unclear", fmt.Sprintf("The chart of trip %s says %s for %s, which cannot be held against the %s in the log.", trip, p.chart.odd, name, inMg(p.log.n))
			case p.chart.n != p.log.n:
				kind, text = "differs", fmt.Sprintf("Trip %s: the chart says %s %s and the log says %s (%s).", trip, inMg(p.chart.n), name, inMg(p.log.n), strings.Join(p.log.vials, ", "))
			case len(p.chart.by) > 0 && !slices.Equal(p.chart.by, p.log.by):
				kind, text = "other_person", fmt.Sprintf("Trip %s: the chart says %s gave the %s and the log says %s.", trip, t.names(p.chart.by), name, t.names(p.log.by))
			}
			if kind != "" {
				d := date(day)
				now["trip:"+trip+"|"+code+"|"+kind] = Question{Kind: kind, Subject: "trip:" + trip + "|" + code + "|" + kind, Text: text, HappenedAt: &d}
			}
		}
	}
	open, err := t.open(`AND subject LIKE $2 AND starts_with(subject, $3)`, "trip:%", "trip:"+trip+"|")
	if err != nil {
		return err
	}
	for _, q := range open {
		if _, still := now[q.Subject]; still || q.Kind == "no_chart" && !charted && len(log) > 0 {
			if n, ok := now[q.Subject]; ok && n.Text != q.Text {
				if err := t.exec(`UPDATE questions SET text=$2 WHERE question_id=$1`, q.QuestionID, n.Text); err != nil {
					return err
				}
			}
			delete(now, q.Subject)
			continue
		}
		if err := t.settle(q.Kind, q.Subject, "The chart and the log agree now."); err != nil {
			return err
		}
	}
	keys := make([]string, 0, len(now))
	for k := range now {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if err := t.ask(now[k]); err != nil {
			return err
		}
	}
	return nil
}

func (t *tx) names(ids []string) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = t.a.name(id)
	}
	return strings.Join(out, " and ")
}

// unchecked asks about doses whose trip has no finished chart after three days.
func (t *tx) unchecked() error {
	if t.b.Set.Charting == "" {
		return nil
	}
	rows, err := t.Query(t.ctx, `SELECT trip_id, min(at) FROM events e WHERE agency_id=$1 AND type='give' AND trip_id<>'' AND at < $2::timestamptz - interval '3 days' AND at > $2::timestamptz - interval '60 days'
		AND NOT EXISTS (SELECT 1 FROM voided x WHERE x.seq=e.seq) AND NOT EXISTS (SELECT 1 FROM charts c WHERE c.agency_id=$1 AND c.trip_id=e.trip_id) GROUP BY trip_id ORDER BY 2, 1`, t.a.AgencyID, t.now)
	if err != nil {
		return err
	}
	type open struct {
		Trip string
		At   time.Time
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[open])
	if err != nil {
		return err
	}
	for _, x := range list {
		if err := t.ask(Question{Kind: "no_chart", Subject: "trip:" + x.Trip + "|no_chart", HappenedAt: &x.At, Text: fmt.Sprintf("A controlled drug was given on trip %s on %s, and there is no finished chart of that trip. Is the trip number right?", x.Trip, t.day(x.At))}); err != nil {
			return err
		}
	}
	return nil
}
