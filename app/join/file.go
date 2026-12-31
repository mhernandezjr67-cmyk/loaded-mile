package join

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/flow"
	"loadedmile/claims/oa"
	"loadedmile/claims/x12"
)

// This file sends claims and reads what comes back. The claims part's own flow
// writes every file and judges every reply. It keeps its memory in one JSON file
// for one user; here that memory lives in the database, one record for each
// filing, and is handed to the flow a few claims at a time.

// capture is the flow's mailbox. What the flow sends is caught here and saved
// with everything else in one transaction. The real upload comes after.
type capture struct {
	replies map[string][]byte
	put     map[string][]byte
}

func (c *capture) Put(name string, body []byte) error { c.put[name] = body; return nil }
func (c *capture) List() (out []oa.Remote, err error) {
	for n, b := range c.replies {
		out = append(out, oa.Remote{Name: n, Size: int64(len(b))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return
}
func (c *capture) Get(r oa.Remote) ([]byte, error) { return c.replies[r.Name], nil }

// runner builds the claims flow around a few records.
func (t *Tx) runner(box *capture) (*flow.Runner, func(), error) {
	var control int
	if err := t.QueryRow(t.ctx, "SELECT nextval('file_control')").Scan(&control); err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp("", "lm-flow-")
	if err != nil {
		return nil, nil, err
	}
	s := &flow.Store{Path: filepath.Join(dir, "state.json"), State: &flow.State{NextControl: control, Claims: map[string]*flow.Record{}, Files: map[string]*flow.Sheet{}, Replies: map[string]string{}}}
	r := &flow.Runner{Store: s, Box: box, Test: true, Now: func() time.Time { return t.Now }, Sender: x12.Sender{ID: t.a.Setup.Sender.ID, Name: t.a.Setup.Sender.Name, ContactName: t.a.Setup.Sender.ContactName, ContactPhone: t.a.Setup.Sender.ContactPhone}}
	return r, func() { os.RemoveAll(dir) }, nil
}

type filing struct {
	ID, Trip, Core, Payer      string
	Cover, Attempt             int
	Frequency, PayerNo, Status string
	Engine                     string
	Refusals                   []string
	Rec                        *flow.Record
	Heard                      int
	SentOn                     string
	Answer                     []byte
	Joined                     string // the filing whose number the payer knows, when that one carries several rides
}

const filingColumns = `filing_id, trip_id, core_claim, payer_id, cover, attempt, frequency, replaces_payer_no, status, engine_id, refusals, flow, heard, coalesce(sent_on::text,''), answer, joined`

func (t *Tx) filings(where string, args ...any) ([]*filing, error) {
	rows, err := t.Query(t.ctx, "SELECT "+filingColumns+" FROM filings WHERE agency_id=$1 AND "+where+" ORDER BY trip_id, cover, attempt", append([]any{t.Agency.AgencyID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*filing{}
	for rows.Next() {
		f := &filing{}
		var raw []byte
		if err := rows.Scan(&f.ID, &f.Trip, &f.Core, &f.Payer, &f.Cover, &f.Attempt, &f.Frequency, &f.PayerNo, &f.Status, &f.Engine, &f.Refusals, &raw, &f.Heard, &f.SentOn, &f.Answer, &f.Joined); err != nil {
			return nil, err
		}
		if len(raw) > 0 {
			f.Rec = &flow.Record{}
			if err := json.Unmarshal(raw, f.Rec); err != nil {
				return nil, err
			}
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (t *Tx) saveFiling(f *filing) error {
	var raw, sent any
	if f.Rec != nil {
		raw = mustJSON(f.Rec)
	}
	if f.SentOn != "" {
		sent = f.SentOn
	}
	return t.exec(`UPDATE filings SET status=$3, flow=$4, refusals=$5, sent_on=$6, engine_id=$7, joined=$9, accepted_on = CASE WHEN $3='accepted' THEN coalesce(accepted_on, $8::date) ELSE accepted_on END WHERE agency_id=$1 AND filing_id=$2`,
		t.Agency.AgencyID, f.ID, f.Status, raw, f.Refusals, sent, f.Engine, t.Today, f.Joined)
}

// lockTrips loads trips in one order, so two workers never wait for each other in a ring.
func (t *Tx) lockTrips(ids []string) (map[string]*Trip, error) {
	ids = slices.Clone(ids)
	sort.Strings(ids)
	out := map[string]*Trip{}
	for _, id := range slices.Compact(ids) {
		tr, err := t.trip(id)
		if err != nil {
			return nil, err
		}
		if tr != nil {
			out[id] = tr
		}
	}
	return out, nil
}

const claimsInFile = 400

// ready is a claim in line that compliance has passed at its last gate. That
// answer comes after the claim is saved, so a claim waits here until it is in.
const ready = "status='queued' AND NOT EXISTS (SELECT 1 FROM outbox o WHERE o.agency_id=filings.agency_id AND o.trip_id=filings.trip_id AND o.kind='compliance_sent' AND o.done_at IS NULL)"

// file writes the next claim file for one agency from everything in line. The
// file, its number and the claims in it are saved in one step, before a byte leaves.
func (a *App) file(ctx context.Context, agency string) (did int, err error) {
	err = a.In(ctx, agency, func(t *Tx) error {
		did = 0
		last, err := t.cursor("last_file")
		if err != nil {
			return err
		}
		if at, e := time.Parse(time.RFC3339, last); e == nil && t.Now.Sub(at) < a.FileEvery {
			return nil
		}
		waiting := 0
		if err := t.QueryRow(ctx, "SELECT count(*) FROM filings WHERE agency_id=$1 AND "+ready, agency).Scan(&waiting); err != nil || waiting == 0 {
			return err
		}
		list, err := t.filings(fmt.Sprintf("status='queued' AND filing_id IN (SELECT filing_id FROM filings WHERE agency_id=$1 AND "+ready+" ORDER BY queued_at, filing_id LIMIT %d)", claimsInFile))
		if err != nil {
			return err
		}
		ids := []string{}
		for _, f := range list {
			ids = append(ids, f.Trip)
		}
		trips, err := t.lockTrips(ids)
		if err != nil {
			return err
		}
		if list, err = t.wholeDays(list, trips); err != nil || len(list) == 0 {
			return err // nothing goes yet, or something was put in line again and goes next time
		}
		if list, err = t.byMail(list, trips); err != nil || len(list) == 0 {
			return err
		}
		ids = ids[:0]
		for _, f := range list {
			ids = append(ids, f.Trip)
		}
		if err := t.setCursor("last_file", t.Now.Format(time.RFC3339)); err != nil {
			return err
		}
		box := &capture{put: map[string][]byte{}}
		r, done, err := t.runner(box)
		if err != nil {
			return err
		}
		defer done()
		people, in := []string{}, []engine.Trip{}
		byEngine := map[string]*filing{}
		for _, f := range list {
			tr := trips[f.Trip]
			x, err := tr.facts()
			if err != nil {
				return err
			}
			if err := tr.adjudicate(&x.Trip, f.Cover); err != nil {
				return err
			}
			people, in = append(people, tr.Person), append(in, x.Trip)
			byEngine[f.Engine] = f
		}
		past, err := t.history(people, ids)
		if err != nil {
			return err
		}
		b := t.batch(in, past)
		b.JoinTexasDays = true
		res, err := r.Send(b)
		if err != nil {
			return err
		}
		riders := []*filing{}
		for _, x := range res.Report.Results {
			if i := slices.IndexFunc(list, func(f *filing) bool { return f.Trip == x.TripID }); x.BilledWith != "" && i >= 0 && byEngine[x.ClaimID] != nil {
				list[i].Joined = byEngine[x.ClaimID].ID
				riders = append(riders, list[i])
			}
		}
		for _, f := range list {
			if f.Joined != "" {
				continue
			}
			tr := trips[f.Trip]
			rec := r.Store.Claims[f.Engine]
			if rec == nil || len(rec.Attempts) == 0 || rec.Status == flow.NeedsPerson {
				why := "The claims rules no longer pass it."
				for _, x := range res.Report.Results {
					if x.TripID == f.Trip && len(x.Holds) > 0 {
						why = x.Holds[0].Reason
					}
				}
				if rec != nil && rec.Reason != "" {
					why = rec.Reason
				}
				if c, _, err := tr.claimNow(f.Cover); err != nil {
					return err
				} else if c != nil && tr.onPaper[c.ClaimID] != "" { // nothing is wrong with it; this payer takes it only in the mail
					if err := joinErr(tr.toMail(f, c, tr.onPaper[c.ClaimID]), tr.save()); err != nil {
						return err
					}
					continue
				}
				f.Status = "needs_person"
				if err := joinErr(t.saveFiling(f), tr.filingAsk(f, why), tr.step("claims", "claim.held", map[string]any{"claim_id": f.ID, "why": why}), tr.save()); err != nil {
					return err
				}
				continue
			}
			f.Rec, f.Status = rec, "in_file"
			if err := joinErr(t.saveFiling(f), tr.step("claims", "claim.in_file", map[string]any{"claim_id": f.ID, "file": rec.Attempts[0].FileName}), tr.save()); err != nil {
				return err
			}
			did++
		}
		on := map[string][]string{}
		for _, f := range riders {
			lead := list[slices.IndexFunc(list, func(x *filing) bool { return x.ID == f.Joined })]
			if lead.Status != "in_file" { // its question is about the whole claim, so this ride waits with it
				f.Status = "needs_person"
				if err := t.saveFiling(f); err != nil {
					return err
				}
				continue
			}
			on[lead.ID] = append(on[lead.ID], f.ID)
			if err := t.ride(f, lead, trips[f.Trip]); err != nil {
				return err
			}
			did++
		}
		return t.keepFiles(r, box, byEngine, on)
	})
	return
}

// keepFiles saves the files the flow wrote, with the numbers payers will see.
// The claims part numbers a claim by trip and payer, core gives each claim a new
// number, and payments keeps one number for the whole trip. Payers see core's.
func (t *Tx) keepFiles(r *flow.Runner, box *capture, byEngine map[string]*filing, riders map[string][]string) error {
	for name, body := range box.put {
		sheet := r.Store.Files[name]
		if sheet == nil {
			return fmt.Errorf("the claims flow sent %s without a record of it", name)
		}
		swap, claims := []string{}, []string{}
		for _, id := range sheet.ClaimIDs {
			f := byEngine[id]
			swap = append(swap, id, f.ID)
			claims = append(claims, f.ID)
		}
		body = []byte(strings.NewReplacer(swap...).Replace(string(body)))
		for _, id := range sheet.ClaimIDs {
			if f := byEngine[id]; f.Frequency == "7" {
				var err error
				if body, err = replacement(body, f.ID, f.PayerNo); err != nil {
					return err
				}
			}
		}
		parsed, err := x12.Parse(body)
		if err != nil {
			return fmt.Errorf("the finished file does not read back: %w", err)
		}
		for i, set := range parsed.Transactions() {
			// The claims part knows only first-time claims, so its check does not know the mark of a replacement.
			bad := slices.DeleteFunc(x12.CheckSet(parsed, set), func(e x12.FieldError) bool {
				return e.Segment == "CLM" && e.Element == "5" && byEngine[sheet.ClaimIDs[i]].Frequency == "7" && strings.HasSuffix(e.Value, ":7")
			})
			if len(bad) > 0 {
				return fmt.Errorf("claim %s would be refused: %+v", claims[i], bad[0])
			}
		}
		for _, id := range slices.Clone(claims) {
			claims = append(claims, riders[id]...)
		}
		var control int64
		if _, err := fmt.Sscan(strings.TrimLeft(sheet.Control, "0"), &control); err != nil {
			return err
		}
		if err := joinErr(t.route("file", name), t.exec(`INSERT INTO files (agency_id, name, control, body, claims, status, changed_at) VALUES ($1,$2,$3,$4,$5,'ready',$6)`,
			t.Agency.AgencyID, name, control, body, claims, t.Now)); err != nil {
			return err
		}
	}
	return nil
}

// replacement marks one claim in a file as a replacement (frequency 7) and names
// the payer's own number for the claim it replaces. The claims part writes only
// original claims.
func replacement(body []byte, claim, payerNo string) ([]byte, error) {
	segs := strings.SplitAfter(string(body), "~")
	start := -1
	for i, s := range segs {
		if strings.HasPrefix(s, "CLM*"+claim+"*") {
			start = i
		}
	}
	if start < 0 || payerNo == "" {
		return nil, fmt.Errorf("claim %s cannot be marked as a replacement", claim)
	}
	segs[start] = strings.Replace(segs[start], "*41:B:1*", "*41:B:7*", 1)
	at := start + 1
	for strings.HasPrefix(segs[at], "DTP*") || strings.HasPrefix(segs[at], "REF*G1*") {
		at++
	}
	segs = slices.Insert(segs, at, "REF*F8*"+payerNo+"~")
	for i := at; i < len(segs); i++ {
		if n, rest, ok := strings.Cut(strings.TrimPrefix(segs[i], "SE*"), "*"); ok && strings.HasPrefix(segs[i], "SE*") {
			count := 0
			if _, err := fmt.Sscan(n, &count); err != nil {
				return nil, err
			}
			segs[i] = fmt.Sprintf("SE*%d*%s", count+1, rest)
			break
		}
	}
	return []byte(strings.Join(segs, "")), nil
}

func (tr *Trip) filingAsk(f *filing, why string) error {
	if point := "duplicate: This claim replaces " + f.ID + ". Confirm the payer will treat it as a correction, not a second bill."; f.SentOn != "" && !slices.Contains(tr.Rec.Held, point) {
		// Compliance asks this about every claim that goes again. Ask it now, so the person answers once.
		tr.Rec.Held = append(tr.Rec.Held, point)
		why += " Sending it again needs your word on this: " + point
	}
	return tr.t.ask(tr.ID, ask{Code: "claim_stopped", Subject: "filing:" + f.ID, Why: why, Actions: []string{"fix", "resend", "give_up"}, Body: map[string]any{"claim_id": f.ID, "payer_id": f.Payer}})
}

// ---- the upload ----

// waitForReply is how long a file may stay unanswered before we look again.
const waitForReply = 20 * time.Hour

// upload sends every saved file that has not left yet. A file whose upload
// ended without an answer is never simply sent again. See unsure.
func (a *App) upload(ctx context.Context, agency string) (did int, err error) {
	type job struct {
		name string
		body []byte
	}
	var jobs []job
	if err = a.In(ctx, agency, func(t *Tx) error {
		jobs = nil
		// A program that died while uploading left the file marked "sending".
		if err := t.exec("UPDATE files SET status='unsure', note='the program stopped during the upload', changed_at=$2 WHERE agency_id=$1 AND status='sending'", agency, t.Now); err != nil {
			return err
		}
		if err := t.unsure(); err != nil {
			return err
		}
		rows, err := t.Query(ctx, `SELECT name, body FROM files WHERE agency_id=$1 AND status='ready' AND NOT EXISTS (SELECT 1 FROM outbox o JOIN filings x ON x.agency_id=o.agency_id AND x.trip_id=o.trip_id
			WHERE o.agency_id=files.agency_id AND o.kind='compliance_sent' AND o.done_at IS NULL AND x.filing_id=ANY(files.claims)) ORDER BY control`, agency)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var j job
			if err := rows.Scan(&j.name, &j.body); err != nil {
				return err
			}
			jobs = append(jobs, j)
		}
		return rows.Err()
	}); err != nil || len(jobs) == 0 {
		return 0, err
	}
	box, err := a.Dial()
	if err != nil {
		return 0, err
	}
	defer box.Close()
	for _, j := range jobs {
		if err := a.In(ctx, agency, func(t *Tx) error {
			return t.exec("UPDATE files SET status='sending', tries=tries+1, changed_at=$3 WHERE agency_id=$1 AND name=$2 AND status='ready'", agency, j.name, t.Now)
		}); err != nil {
			return did, err
		}
		a.crash("before the upload")
		err := box.Put(j.name, j.body)
		a.crash("after the upload")
		if e := a.In(ctx, agency, func(t *Tx) error { return t.uploaded(j.name, err) }); e != nil {
			return did, e
		}
		did++
	}
	return did, nil
}

func (t *Tx) uploaded(name string, why error) error {
	status, note := "sent", ""
	switch {
	case errors.Is(why, oa.ErrUnsure):
		status, note = "unsure", why.Error()
	case why != nil:
		status, note = "ready", why.Error() // nothing arrived, so the same file goes again
	}
	if err := t.exec("UPDATE files SET status=$3, note=$4, changed_at=$5 WHERE agency_id=$1 AND name=$2 AND status='sending'", t.Agency.AgencyID, name, status, note, t.Now); err != nil {
		return err
	}
	if status != "sent" {
		return nil
	}
	return t.markSent(name)
}

// markSent notes on every claim in a file that the file has left.
func (t *Tx) markSent(name string) error {
	var ids []string
	if ok, err := t.one("SELECT claims FROM files WHERE agency_id=$1 AND name=$2", []any{t.Agency.AgencyID, name}, &ids); err != nil || !ok {
		return err
	}
	list, err := t.filings("filing_id = ANY($2) AND status='in_file'", ids)
	if err != nil {
		return err
	}
	for _, f := range list {
		tr, err := t.trip(f.Trip)
		if err != nil {
			return err
		}
		f.Status = "sent"
		if f.SentOn == "" {
			f.SentOn = t.Today
		}
		if err := joinErr(t.saveFiling(f), tr.step("claims", "claim.sent", map[string]any{"claim_id": f.ID, "file": name}), tr.save()); err != nil {
			return err
		}
	}
	return nil
}

// unsure settles uploads that ended without an answer. A reply proves the file
// arrived. With no reply for a day, the very same bytes go again under the very
// same file number: a clearinghouse that has the number already refuses the copy,
// so the claims in it can never be taken twice. That is only done where the
// clearinghouse is known to refuse a repeated number. Otherwise a person asks.
func (t *Tx) unsure() error {
	// Three days of silence about a file that did leave is just as doubtful.
	if err := t.exec("UPDATE files SET status='unsure', note='no reply for three days' WHERE agency_id=$1 AND status='sent' AND changed_at <= $2", t.Agency.AgencyID, t.Now.AddDate(0, 0, -3)); err != nil {
		return err
	}
	names, err := rowsOf[string](t, "SELECT name FROM files WHERE agency_id=$1 AND status='unsure' AND changed_at <= $2 ORDER BY control", t.Agency.AgencyID, t.Now.Add(-waitForReply))
	if err != nil {
		return err
	}
	for _, n := range names {
		var tries int
		if _, err := t.one("SELECT tries FROM files WHERE agency_id=$1 AND name=$2", []any{t.Agency.AgencyID, n}, &tries); err != nil {
			return err
		}
		if t.a.RepeatsRefused && tries < 5 {
			if err := t.exec("UPDATE files SET status='ready', changed_at=$3, note='no reply for a day; the same file goes again under the same number' WHERE agency_id=$1 AND name=$2", t.Agency.AgencyID, n, t.Now); err != nil {
				return err
			}
			continue
		}
		if err := joinErr(t.exec("UPDATE files SET status='stuck', changed_at=$3 WHERE agency_id=$1 AND name=$2", t.Agency.AgencyID, n, t.Now),
			t.ask("", ask{Code: "file_unsure", Subject: "file:" + n, Why: "The upload of " + n + " got no answer. Ask the clearinghouse whether it has the file.", Actions: []string{"it_arrived", "it_did_not"}, Body: map[string]string{"file": n}})); err != nil {
			return err
		}
	}
	return nil
}

// ---- replies ----

// collect downloads new files from the clearinghouse and saves each with the
// agency it belongs to. Nothing is acted on until it is saved.
func (a *App) collect(ctx context.Context) (did int, err error) {
	box, err := a.Dial()
	if err != nil {
		return 0, err
	}
	defer box.Close()
	list, err := box.List()
	if err != nil {
		return 0, err
	}
	names := make([]string, len(list))
	for i, r := range list {
		names[i] = r.Name
	}
	rows, err := a.DB.Query(ctx, "SELECT name FROM seen WHERE name = ANY($1)", names)
	if err != nil {
		return 0, err
	}
	had := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return 0, err
		}
		had[n] = true
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, r := range list {
		if had[r.Name] {
			continue
		}
		body, err := box.Get(r)
		if err != nil {
			return did, fmt.Errorf("%s: %w", r.Name, err)
		}
		if err := a.sortIn(ctx, r.Name, body); err != nil {
			return did, err
		}
		did++
	}
	return did, nil
}

// sortIn finds whose file it is. A file that names two agencies, or none we
// know, is put aside for a person. It is never shown to either agency.
func (a *App) sortIn(ctx context.Context, name string, body []byte) error {
	agencies := map[string]bool{}
	look := func(kind, key string) error {
		if key == "" {
			return nil
		}
		var id string
		err := a.DB.QueryRow(ctx, "SELECT agency_id FROM routes WHERE kind=$1 AND key=$2", kind, key).Scan(&id)
		if err == nil {
			agencies[id] = true
		} else if !noRows(err) {
			return err
		}
		return nil
	}
	if _, ours, ok := x12.SubmittedName(name); ok {
		if err := look("file", ours); err != nil {
			return err
		}
	}
	if isPayment(body) {
		for _, f := range segments(body) {
			if len(f) > 4 && f[0] == "N1" && f[1] == "PE" {
				if err := look("npi", f[4]); err != nil {
					return err
				}
			}
		}
	} else if rep, err := x12.Read(name, body); err == nil {
		for _, o := range rep.Outcomes {
			if err := look("claim", o.ClaimID); err != nil {
				return err
			}
		}
	}
	now := a.Clock.Now()
	if len(agencies) != 1 {
		why := "It names no agency we know."
		if len(agencies) > 1 {
			why = "It names more than one agency."
		}
		_, err := a.DB.Exec(ctx, "WITH u AS (INSERT INTO unsorted (name, body, why, received_at) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING) INSERT INTO seen (name, at) VALUES ($1,$4) ON CONFLICT DO NOTHING", name, body, why, now)
		return err
	}
	for id := range agencies {
		return a.In(ctx, id, func(t *Tx) error {
			return joinErr(t.exec("INSERT INTO inbox (agency_id, name, body, received_at) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING", id, name, body, t.Now),
				t.exec("INSERT INTO seen (name, at) VALUES ($1,$2) ON CONFLICT DO NOTHING", name, t.Now))
		})
	}
	return nil
}

// segments cuts an X12 file by the separators its own first line names. Many
// payers put a line break after each segment, and a few use other separators.
func segments(body []byte) [][]string {
	s := strings.TrimLeft(strings.TrimPrefix(string(body), "\ufeff"), " \r\n\t")
	if len(s) < 107 || !strings.HasPrefix(s, "ISA") {
		return nil
	}
	out := [][]string{}
	for _, x := range strings.Split(s, s[105:106]) {
		if x = strings.Trim(x, " \r\n\t"); x != "" {
			out = append(out, strings.Split(x, s[3:4]))
		}
	}
	return out
}

func isPayment(body []byte) bool {
	for i, f := range segments(body[:min(len(body), 2000)]) {
		if f[0] == "ST" {
			return len(f) > 1 && f[1] == "835"
		}
		if i > 8 {
			break
		}
	}
	return false
}

// readInbox works every saved file once. The work and the note that it is done
// are one transaction, so a crash can neither skip a file nor use it twice.
func (a *App) readInbox(ctx context.Context, agency string) (did int, err error) {
	for {
		found, name := false, ""
		err := a.In(ctx, agency, func(t *Tx) error {
			found = false
			var body []byte
			// Receipts first: their names tie the clearinghouse's file number to ours.
			ok, err := t.one(`SELECT name, body FROM inbox WHERE agency_id=$1 AND done_at IS NULL AND (wait_until IS NULL OR wait_until <= $2)
				ORDER BY (name NOT LIKE '%.999'), received_at, name LIMIT 1 FOR UPDATE SKIP LOCKED`, []any{agency, t.Now}, &name, &body)
			if err != nil || !ok {
				return err
			}
			found = true
			note := ""
			if isPayment(body) {
				note, err = t.post(name, body, nil)
			} else {
				note, err = t.reply(name, body)
			}
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			return joinErr(t.exec("UPDATE inbox SET done_at=$3, note=$4 WHERE agency_id=$1 AND name=$2", agency, name, t.Now, note),
				t.exec("UPDATE asks SET closed_at=$3, closed_by='the program', action='settled itself' WHERE agency_id=$1 AND trip_id='' AND code='file_kept_failing' AND subject=$2 AND closed_at IS NULL", agency, "file:"+name, t.Now))
		})
		if err = a.setAside(ctx, agency, name, err); err != nil || !found {
			return did, err
		}
		a.crash("after reading a reply")
		did++
	}
}

// setAside gives a file that keeps failing an hour's rest and tells a person, so
// that one bad file never holds up everything behind it.
func (a *App) setAside(ctx context.Context, agency, name string, err error) error {
	k := agency + "/file/" + name
	if err == nil {
		a.failing.Delete(k)
		return nil
	}
	if ctx.Err() != nil || name == "" || WorthWaiting(err) {
		return err
	}
	n, _ := a.failing.LoadOrStore(k, new(atomic.Int32))
	if n.(*atomic.Int32).Add(1) < 6 {
		return err
	}
	slog.Error("a file is set aside", "file", k, "error", err)
	return a.In(ctx, agency, func(t *Tx) error {
		return joinErr(t.exec("UPDATE inbox SET wait_until=$3 WHERE agency_id=$1 AND name=$2", agency, name, t.Now.Add(time.Hour)),
			t.ask("", ask{Code: "file_kept_failing", Subject: "file:" + name, Why: "This file keeps failing: " + err.Error() + " The program tries again every hour, and everything else goes on."}))
	})
}

// reply works one answer from the clearinghouse or a payer.
func (t *Tx) reply(name string, body []byte) (string, error) {
	agency := t.Agency.AgencyID
	rep, err := x12.Read(name, body)
	if err != nil {
		return "unreadable", t.ask("", ask{Code: "reply_unreadable", Subject: "reply:" + name, Why: name + " could not be read: " + err.Error()})
	}
	// Which of our files is it about?
	files := map[string]bool{}
	add := func(sql string, args ...any) error {
		list, err := rowsOf[string](t, sql, args...)
		for _, n := range list {
			files[n] = true
		}
		return err
	}
	if id, ours, ok := x12.SubmittedName(name); ok {
		files[ours] = true
		if err := t.exec("UPDATE files SET office_ally_file_id=$3 WHERE agency_id=$1 AND name=$2 AND office_ally_file_id=''", agency, ours, id); err != nil {
			return "", err
		}
	}
	no := map[string]bool{} // claims this reply refuses
	for _, o := range rep.Outcomes {
		if o.ClaimID != "" {
			if err := add("SELECT name FROM files WHERE agency_id=$1 AND $2 = ANY(claims)", agency, o.ClaimID); err != nil {
				return "", err
			}
			if o.Status == x12.Rejected {
				no[o.ClaimID] = true
			}
		}
	}
	list := []string{}
	for n := range files {
		list = append(list, n)
	}
	sort.Strings(list)
	// The envelope itself. A copy we sent again after an unsure upload is refused
	// because the first copy arrived, which is what we hoped to learn.
	for _, o := range rep.Outcomes {
		if rep.Kind != "TA1" || o.Status != x12.Rejected || len(o.Codes) == 0 || len(list) != 1 {
			continue
		}
		var tries int
		var status string
		if _, err := t.one("SELECT tries, status FROM files WHERE agency_id=$1 AND name=$2", []any{agency, list[0]}, &tries, &status); err != nil {
			return "", err
		}
		switch {
		case o.Codes[0].Code == "025" && tries > 1:
			return "the first copy had arrived", joinErr(t.exec("UPDATE files SET status='answered', note='the first copy had arrived', changed_at=$3 WHERE agency_id=$1 AND name=$2", agency, list[0], t.Now), t.markSent(list[0]))
		case o.Codes[0].Code == "024" && tries < 6:
			// The clearinghouse got only part of it. Nothing in it was used, so the same file goes again.
			return "arrived damaged; the same file goes again", t.exec("UPDATE files SET status='ready', note='arrived damaged', changed_at=$3 WHERE agency_id=$1 AND name=$2", agency, list[0], t.Now)
		}
	}
	for _, n := range list { // any other answer proves the file arrived
		if err := t.exec("UPDATE files SET status='answered', changed_at=$3 WHERE agency_id=$1 AND name=$2 AND status IN ('ready','sending','unsure','sent')", agency, n, t.Now); err != nil {
			return "", err
		}
		if err := t.markSent(n); err != nil {
			return "", err
		}
	}
	all, err := t.filings("filing_id IN (SELECT unnest(claims) FROM files WHERE agency_id=$1 AND name = ANY($2)) AND flow IS NOT NULL", list)
	if err != nil {
		return "", err
	}
	if len(all) == 0 {
		return "about nothing we sent", nil
	}
	ids := []string{}
	for _, f := range all {
		ids = append(ids, f.Trip)
	}
	trips, err := t.lockTrips(ids)
	if err != nil {
		return "", err
	}
	// Claims that were refused wait for a fresh coverage answer, which may prove
	// a correction. Everyone else in the file is judged now.
	easy := []*filing{}
	for _, f := range all {
		if f.Joined != "" {
			continue // it follows the claim it rides on
		}
		if !no[f.ID] || !slices.Contains([]string{"sent", "received", "at_payer", "in_file"}, f.Status) {
			if f.Status == "refused" && no[f.ID] {
				f.Refusals = append(f.Refusals, name)
				if err := t.saveFiling(f); err != nil {
					return "", err
				}
				continue
			}
			easy = append(easy, f)
			continue
		}
		f.Status, f.Refusals = "refused", append(f.Refusals, name)
		tr := trips[f.Trip]
		tr.wake(t.Now)
		if err := joinErr(t.saveFiling(f), tr.step("the payer's front door", "claim.refused", map[string]any{"claim_id": f.ID, "reply": name}), tr.save(), t.follow(f, trips)); err != nil {
			return "", err
		}
	}
	if _, err := t.judge(easy, trips, map[string][]byte{name: body}, nil); err != nil {
		return "", err
	}
	return "read as " + rep.Kind, nil
}

// judge runs the claims flow over some filings and a few replies, and saves what
// it decides. With a batch, it may correct a claim and write a new file.
func (t *Tx) judge(list []*filing, trips map[string]*Trip, replies map[string][]byte, b *engine.Batch) (*flow.Runner, error) {
	if len(list) == 0 {
		return nil, nil
	}
	box := &capture{put: map[string][]byte{}, replies: map[string][]byte{}}
	r, done, err := t.runner(box)
	if err != nil {
		return nil, err
	}
	defer done()
	byEngine, swap := map[string]*filing{}, []string{}
	names := []string{}
	latest := map[string]int{}
	for _, f := range list {
		latest[f.Engine] = max(latest[f.Engine], f.Attempt)
	}
	for _, f := range list {
		if f.Attempt < latest[f.Engine] {
			continue // an earlier try for the same payer; its story is over
		}
		byEngine[f.Engine] = f
		swap = append(swap, f.ID, f.Engine)
		r.Store.Claims[f.Engine] = f.Rec
		for _, at := range f.Rec.Attempts {
			names = append(names, at.FileName)
		}
	}
	rows, err := t.Query(t.ctx, "SELECT name, lpad(control::text, 9, '0'), office_ally_file_id FROM files WHERE agency_id=$1 AND name = ANY($2)", t.Agency.AgencyID, names)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var n string
		s := &flow.Sheet{}
		if err := rows.Scan(&n, &s.Control, &s.FileID); err != nil {
			rows.Close()
			return nil, err
		}
		r.Store.Files[n] = s
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	old := strings.NewReplacer(swap...)
	for n, body := range replies {
		box.replies[n] = []byte(old.Replace(string(body)))
	}
	before, riders := map[string]string{}, map[string][]string{}
	for id, f := range byEngine {
		before[id] = f.Status
		if riders[f.ID], err = rowsOf[string](t, "SELECT filing_id FROM filings WHERE agency_id=$1 AND joined=$2", t.Agency.AgencyID, f.ID); err != nil {
			return nil, err
		}
	}
	if _, err := r.Poll(b); err != nil {
		return nil, err
	}
	for id, f := range byEngine {
		f.Rec = r.Store.Claims[id]
		status := map[string]string{flow.Sending: "in_file", flow.Sent: "sent", flow.Received: "received", flow.ClearingTook: "at_payer", flow.PayerTook: "accepted", flow.WasRejected: "refused", flow.NeedsPerson: "needs_person"}[f.Rec.Status]
		tr := trips[f.Trip]
		if slices.Contains([]string{"answered", "replaced", "given_up"}, before[id]) || (before[id] == "refused" || before[id] == "needs_person") && b == nil {
			status = before[id] // its story is over, or another note about a claim already refused
		}
		last := f.Rec.Attempts[len(f.Rec.Attempts)-1]
		if box.put[last.FileName] != nil {
			status = "in_file"
			f.Refusals = []string{}
			if held, err := t.guardAll(f, tr, last.Claim, trips); err != nil {
				return nil, err
			} else if held != "" {
				// Nothing leaves. The claim is made again after a person fixed the record.
				delete(box.put, last.FileName)
				f.Status = "needs_person"
				if err := joinErr(t.saveFiling(f), tr.filingAsk(f, "The payer's record would correct the claim, and compliance objects: "+held), tr.save(), t.follow(f, trips)); err != nil {
					return nil, err
				}
				continue
			}
			if err := tr.step("claims", "claim.corrected", map[string]any{"claim_id": f.ID, "why": last.Why, "file": last.FileName}); err != nil {
				return nil, err
			}
		}
		if status == before[id] && b == nil {
			if err := joinErr(t.saveFiling(f), t.follow(f, trips)); err != nil {
				return nil, err
			}
			continue
		}
		f.Status = status
		if err := joinErr(t.saveFiling(f), t.follow(f, trips)); err != nil {
			return nil, err
		}
		if status == "needs_person" {
			if err := tr.filingAsk(f, f.Rec.Reason); err != nil {
				return nil, err
			}
		}
		if status == "accepted" {
			tr.wake(t.Now.AddDate(0, 0, t.Agency.Payer(f.Payer).PayDays+15))
		}
		if status != before[id] {
			if err := tr.step("claims", "claim."+status, map[string]any{"claim_id": f.ID, "why": f.Rec.Reason}); err != nil {
				return nil, err
			}
		}
		if err := tr.save(); err != nil {
			return nil, err
		}
	}
	return r, t.keepFiles(r, box, byEngine, riders)
}

// refile works one refused claim with fresh records: the claims flow either
// proves a correction and sends it, or says why a person must look.
func (tr *Trip) refile(f *filing) error {
	t := tr.t
	x, err := tr.facts()
	if err != nil {
		return err
	}
	if err := tr.adjudicate(&x.Trip, f.Cover); err != nil {
		return err
	}
	skip, err := tr.apartFrom(f.Payer)
	if err != nil {
		return err
	}
	past, err := t.history([]string{tr.Person}, skip)
	if err != nil {
		return err
	}
	trips, in := map[string]*Trip{tr.ID: tr}, []engine.Trip{x.Trip}
	riders, err := t.filings("joined=$2 AND status NOT IN ('answered','replaced','given_up')", f.ID)
	if err != nil {
		return err
	}
	for _, o := range riders { // the payer's record about the patient counts for every ride on the claim
		other, err := t.trip(o.Trip)
		if err != nil {
			return err
		}
		trips[o.Trip] = other
		other.Rec.Coverage = sameCard(tr.Rec.Coverage, other.Rec.Coverage)
		y, err := other.facts()
		if err != nil {
			return err
		}
		if err := joinErr(other.adjudicate(&y.Trip, o.Cover), other.save()); err != nil {
			return err
		}
		in = append(in, y.Trip)
	}
	replies := map[string][]byte{}
	for _, n := range f.Refusals {
		var body []byte
		if ok, err := t.one("SELECT body FROM inbox WHERE agency_id=$1 AND name=$2", []any{t.Agency.AgencyID, n}, &body); err != nil {
			return err
		} else if ok {
			replies[n] = body
		}
	}
	b := t.batch(in, past)
	b.JoinTexasDays = true
	_, err = t.judge([]*filing{f}, trips, replies, b)
	return err
}
