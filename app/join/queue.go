package join

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"loadedmile/app/parts"
	core "loadedmile/core/bridge"
	"loadedmile/demo/payments"
	patients "loadedmile/patients/bridge"
)

// Work is one thing a person must look at, whichever part asks. Three parts keep
// lists of their own: core, patient billing and these books. A person sees one.
type Work struct {
	WorkID      string          `json:"work_id"`
	From        string          `json:"from"` // core, patients or books
	AgencyID    string          `json:"agency_id"`
	TripID      string          `json:"trip_id"`
	Code        string          `json:"code"`
	Why         string          `json:"why"`
	AmountCents int64           `json:"amount_cents"`
	Actions     []string        `json:"actions"`
	Since       string          `json:"since"`
	Detail      json.RawMessage `json:"detail,omitempty"`
}

// Reply is a person's answer.
type Reply struct {
	Action string            `json:"action"`
	Words  string            `json:"words,omitempty"`
	Fields map[string]string `json:"fields,omitempty"`
	Fix    json.RawMessage   `json:"fix,omitempty"` // corrections to the claims trip, as JSON laid over it
}

var patientActions = map[string][]string{"insurance": {"answer"}, "help": {"answer", "write_off"}, "dispute": {"answer", "write_off"}, "needs_review": {"review"},
	"bankruptcy": {"write_off", "case_dismissed"}, "death": {"bill_estate", "write_off"}, "bad_address": {"new_address"}, "payer_pending": {}, "approval:write_off": {"approve", "reject"}, "approval:refund": {"approve", "reject"}, "approval:collections": {"approve", "reject"}}

// WorkList gathers what waits for a person at one agency, oldest first.
func (a *App) WorkList(ctx context.Context, agency string, limit int) ([]Work, error) {
	out := []Work{}
	tasks, err := a.Core.Tasks(ctx, agency, limit)
	if err != nil {
		return nil, err
	}
	argue := map[string]bool{} // trips on which we already wrote to the payer
	var said map[string]*stand // and what the payer said when the program asked
	plan := map[string]bool{}  // trips whose claim waits for a plan's terms, asked once for the plan
	added := map[string]bool{} // trips that the day Medicaid was given may still save
	never := map[string]bool{} // trips whose last claim a person gave up, so no payer decided anything
	today := ""
	if err := a.In(ctx, agency, func(t *Tx) (err error) {
		today = t.Today
		if said, err = t.stands(); err != nil {
			return err
		}
		waiting, err := rowsOf[string](t, "SELECT trip_id FROM trips WHERE agency_id=$1 AND stage='in_core' AND (record ? 'waits_for' OR coalesce(record->>'send_again','')<>'')", agency)
		if err != nil {
			return err
		}
		for _, id := range waiting {
			plan[id] = true
		}
		given, err := rowsOf[string](t, `SELECT trip_id FROM (SELECT DISTINCT ON (f.trip_id) f.trip_id, f.answer->>'message_id' AS said FROM filings f JOIN trips x USING (agency_id, trip_id)
			WHERE f.agency_id=$1 AND x.stage='in_core' AND f.answer IS NOT NULL ORDER BY f.trip_id, f.cover DESC, f.attempt DESC) z WHERE said LIKE $2`, agency, gaveUp+"%")
		if err != nil {
			return err
		}
		for _, id := range given {
			never[id] = true
		}
		ids, err := rowsOf[string](t, "SELECT trip_id FROM trips WHERE agency_id=$1 AND stage='in_core' AND record->>'letter_on' > $2", agency, addDays(t.Today, -daysForAppeal))
		for _, id := range ids {
			argue[id] = true
		}
		for _, k := range tasks {
			if k.Reason != "too_late_to_file" {
				continue
			}
			tr, err := t.trip(k.TripID)
			if err != nil {
				return err
			}
			added[k.TripID] = tr != nil && tr.wantsAddedDay()
		}
		return err
	}); err != nil {
		return nil, err
	}
	for _, k := range tasks {
		if k.Reason == "payer_silent" && argue[k.TripID] {
			continue // nobody has to do anything yet
		}
		if k.Reason == "claim_rejected" && plan[k.TripID] {
			continue
		}
		s := said[k.TripID]
		if k.Reason == "payer_silent" && s.quiet(today) {
			continue // the payer has it and is working on it
		}
		w := Work{WorkID: "core/" + k.ID, From: "core", AgencyID: agency, TripID: k.TripID, Code: k.Reason, Why: k.Detail, Actions: k.Actions, Since: k.Since.Format(time.DateOnly)}
		if k.Reason == "payer_silent" && s != nil && s.Why != "" {
			w.Why += " Asked on " + s.Day + ": " + s.Why + "."
			if s.ActBy != "" {
				w.Why += " The last day to file is " + s.ActBy + "."
			}
			w.Detail = mustJSON(s)
		}
		if k.Reason == "denied" && never[k.TripID] { // there is nothing to appeal
			w.Actions = slices.DeleteFunc(slices.Clone(w.Actions), func(x string) bool { return x == "appeal" })
		}
		if added[k.TripID] {
			w.Actions, w.Why = append([]string{"added_on"}, w.Actions...), w.Why+addedHow
		}
		if k.Reason == "claim_rejected" { // the claims rules may want a fact that core has no field for
			w.Actions = append([]string{"fix"}, w.Actions...)
		}
		out = append(out, w)
	}
	items, err := a.Patients.Work(ctx, agency)
	if err != nil {
		return nil, err
	}
	for _, i := range items {
		out = append(out, Work{WorkID: "patients/" + i.Kind + "/" + i.ID, From: "patients", AgencyID: agency, TripID: i.TripID, Code: i.Kind, Why: i.Text, AmountCents: i.Cents, Actions: patientActions[i.Kind], Since: i.Since.Format(time.DateOnly), Detail: i.Body})
	}
	err = a.In(ctx, agency, func(t *Tx) error {
		rows, err := t.Query(ctx, "SELECT ask_id, trip_id, code, why, amount_cents, actions, opened_at, body FROM asks WHERE agency_id=$1 AND closed_at IS NULL ORDER BY opened_at, ask_id LIMIT $2", agency, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			w := Work{From: "books", AgencyID: agency}
			var since time.Time
			var body []byte
			if err := rows.Scan(&w.WorkID, &w.TripID, &w.Code, &w.Why, &w.AmountCents, &w.Actions, &since, &body); err != nil {
				return err
			}
			w.WorkID, w.Since, w.Detail = "books/"+w.WorkID, since.Format(time.DateOnly), body
			out = append(out, w)
		}
		return rows.Err()
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Since < out[j].Since })
	return out, err
}

// Who finds the person behind a key.
func (a *App) Who(agency, key string) *parts.Person {
	ag := a.agency(agency)
	if ag == nil || key == "" {
		return nil
	}
	h := sha256.Sum256([]byte(key))
	for i := range ag.People {
		if ag.People[i].KeyHash == hex.EncodeToString(h[:]) {
			return &ag.People[i]
		}
	}
	return nil
}

func no(code, text string, a ...any) error {
	return &parts.Refused{Status: 409, Code: code, Text: fmt.Sprintf(text, a...)}
}

// Answer carries out what a person decided.
func (a *App) Answer(ctx context.Context, agency, workID string, who *parts.Person, r Reply) error {
	from, id, _ := strings.Cut(workID, "/")
	switch from {
	case "core":
		return a.answerCore(ctx, agency, id, who, r)
	case "patients":
		kind, id, _ := strings.Cut(id, "/")
		return a.answerPatients(ctx, agency, kind, id, who, r)
	case "books":
		return a.answerBooks(ctx, agency, id, who, r)
	}
	return no("bad_id", "There is no work item %q.", workID)
}

func (a *App) answerCore(ctx context.Context, agency, id string, who *parts.Person, r Reply) error {
	tasks, err := a.Core.Tasks(ctx, agency, 100000)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(tasks, func(k core.Task) bool { return k.ID == id })
	if i < 0 {
		return no("nothing_waiting", "Someone already took care of this.")
	}
	role := "biller"
	if who.Can("write_off") { // closing a trip in core gives up money
		role = "manager"
	}
	form := map[string]string{"task": id, "words": r.Words}
	for k, v := range r.Fields {
		form[k] = v
	}
	user, err := a.coreUser(ctx, agency, who, role)
	if err != nil {
		return err
	}
	if tasks[i].Reason == "payer_silent" && r.Action == "wait" { // waiting works better with a letter
		if err := a.In(ctx, agency, func(t *Tx) error { return t.askPayers(tasks[i].TripID, id, r.Words) }); err != nil {
			return err
		}
	}
	if tasks[i].Reason == "claim_rejected" && r.Action == "fix" {
		again := false
		if err := a.In(ctx, agency, func(t *Tx) (err error) {
			tr, err := t.trip(tasks[i].TripID)
			if err != nil || tr == nil {
				return joinErr(err, no("not_found", "No such trip."))
			}
			again, err = tr.fixForCore(who.Name, r)
			return err
		}); err != nil || !again {
			return err // core starts over by itself when the new facts change what it bills
		}
		r.Action = "resend"
	}
	if tasks[i].Reason == "too_late_to_file" && r.Action == "added_on" {
		if err := a.In(ctx, agency, func(t *Tx) error {
			tr, err := t.trip(tasks[i].TripID)
			if err != nil || tr == nil {
				return joinErr(err, no("not_found", "No such trip."))
			}
			return joinErr(tr.addedOn(who.Name, r), tr.keepFromCore(), tr.save())
		}); err != nil {
			return err
		}
		r.Action, form["words"] = "file_anyway", "The state gave Medicaid on "+strings.TrimSpace(r.Fields["added_on"])+", and the 95 days start there. "+r.Words
	}
	if tasks[i].Reason == "possible_duplicate" && r.Action == "separate" { // the claims rules ask the same later
		if err := a.In(ctx, agency, func(t *Tx) error {
			tr, err := t.trip(tasks[i].TripID)
			if err != nil || tr == nil {
				return err
			}
			return joinErr(tr.separate(who.Name, r.Words), tr.save())
		}); err != nil {
			return err
		}
	}
	if tasks[i].Reason == "claim_rejected" && r.Action == "resend" { // sending it again lets go what compliance asked about
		if err := a.In(ctx, agency, func(t *Tx) error {
			tr, err := t.trip(tasks[i].TripID)
			if err != nil || tr == nil || len(tr.Rec.Held) == 0 {
				return err
			}
			return joinErr(tr.letGo(who.Name, r.Words), tr.save())
		}); err != nil {
			return err
		}
	}
	err = a.Core.Act(ctx, agency, tasks[i].TripID, user, who.Name, role, r.Action, form)
	if status, code, text, ok := core.Refused(err); ok {
		return &parts.Refused{Status: status, Code: code, Text: text}
	}
	return err
}

func (a *App) coreUser(ctx context.Context, agency string, who *parts.Person, role string) (string, error) {
	k := "core/" + agency + "/" + who.Email
	if v, ok := a.users.Load(k); ok {
		return v.(string), nil
	}
	id, err := a.Core.Person(ctx, agency, who.Email, who.Name, newID("no-password-login"), role)
	if err == nil {
		a.users.Store(k, id)
	}
	return id, err
}

func (a *App) answerPatients(ctx context.Context, agency, kind, id string, who *parts.Person, r Reply) error {
	items, err := a.Patients.Work(ctx, agency)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(items, func(x patients.Item) bool { return x.Kind == kind && x.ID == id })
	if i < 0 {
		return no("nothing_waiting", "Someone already took care of this.")
	}
	role := "biller"
	if strings.HasPrefix(kind, "approval:") {
		if role = "approver"; !who.Can("write_off") {
			return &parts.Refused{Status: 403, Code: "not_approver", Text: "Only an approver can decide this."}
		}
	}
	k := "patients/" + agency + "/" + who.Email
	staff, ok := a.users.Load(k)
	if !ok {
		s, err := a.Patients.Person(ctx, agency, who.Email, who.Name, newID("no-password-login"), role)
		if err != nil {
			return err
		}
		a.users.Store(k, s)
		staff = s
	}
	trip, sid := items[i].TripID, staff.(string)
	cents, _ := strconv.ParseInt(r.Fields["cents"], 10, 64)
	switch {
	case strings.HasPrefix(kind, "approval:") && (r.Action == "approve" || r.Action == "reject"):
		err = a.Patients.Decide(ctx, agency, id, sid, who.Name, r.Action == "approve", r.Words)
	case r.Action == "answer":
		err = a.Patients.Answer(ctx, agency, trip, sid, who.Name, kind, r.Words)
	case r.Action == "bill_estate" && kind == "death":
		err = a.Patients.BillEstate(ctx, agency, trip, sid, who.Name, strings.TrimSpace(r.Fields["name"]), mailTo(r.Fields))
	case r.Action == "case_dismissed" && kind == "bankruptcy":
		err = a.Patients.Dismissed(ctx, agency, trip, sid, who.Name, r.Words)
	case r.Action == "new_address" && kind == "bad_address":
		err = a.Patients.SetAddress(ctx, agency, trip, mailTo(r.Fields))
	case r.Action == "write_off":
		if kind == "death" || kind == "bankruptcy" { // all of it or nothing: part of such a bill cannot be collected
			if cents, err = a.Patients.Balance(ctx, agency, trip); err != nil {
				return err
			}
		}
		err = a.Patients.AskWriteOff(ctx, agency, trip, sid, who.Name, kind, cents, r.Words)
	case r.Action == "review" && kind == "needs_review":
		err = a.Patients.Review(ctx, agency, trip, sid, who.Name, cents, r.Fields["guardian"], r.Words)
	default:
		return no("wrong_action", "That does not fit this item.")
	}
	if patients.Settled(err) {
		return no("nothing_waiting", "%s", err)
	}
	if status, code, text, ok := patients.Refused(err); ok {
		return &parts.Refused{Status: status, Code: code, Text: text}
	}
	return err
}

// mailTo is an address as a person writes it into the fields of an answer.
func mailTo(f map[string]string) patients.Address {
	at := func(k string) string { return strings.TrimSpace(f[k]) }
	return patients.Address{Line1: at("street"), Line2: at("street_2"), City: at("city"), State: strings.ToUpper(at("state")), Zip: at("zip")}
}

func (a *App) answerBooks(ctx context.Context, agency, id string, who *parts.Person, r Reply) error {
	if r.Action == "belongs_to" {
		return a.belongsTo(ctx, agency, id, who, r)
	}
	return a.In(ctx, agency, func(t *Tx) error {
		var trip, code string
		var actions []string
		var raw []byte
		// Trip first, then the question: the same order everything else locks in.
		if ok, err := t.one("SELECT trip_id FROM asks WHERE agency_id=$1 AND ask_id=$2", []any{agency, id}, &trip); err != nil {
			return err
		} else if !ok {
			return no("nothing_waiting", "There is no such question.")
		}
		var tr *Trip
		var err error
		if trip != "" {
			if tr, err = t.trip(trip); err != nil {
				return err
			}
		}
		var closed *time.Time
		var subject string
		var cents int64
		if err := t.QueryRow(ctx, "SELECT code, subject, actions, body, closed_at, amount_cents FROM asks WHERE agency_id=$1 AND ask_id=$2 FOR UPDATE", agency, id).Scan(&code, &subject, &actions, &raw, &closed, &cents); err != nil {
			return err
		}
		if closed != nil {
			return no("nothing_waiting", "Someone already took care of this.")
		}
		if !slices.Contains(actions, r.Action) {
			return no("wrong_action", "Choose one of: %s.", strings.Join(actions, ", "))
		}
		var body struct {
			ApprovalID string               `json:"approval_id"`
			ClaimID    string               `json:"claim_id"`
			File       string               `json:"file"`
			Trace      string               `json:"trace"`
			DocID      string               `json:"doc_id"`
			PayerID    string               `json:"payer_id"`
			TakenBack  string               `json:"taken_back"`
			Payer      string               `json:"office_ally_payer_id"`
			Party      string               `json:"party"`
			Ref        string               `json:"ref"`
			What       string               `json:"what"`
			Problems   []parts.CoverProblem `json:"problems"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			return err
		}
		if err := t.exec("UPDATE asks SET closed_at=$3, closed_by=$4, action=$5, note=$6 WHERE agency_id=$1 AND ask_id=$2", agency, id, t.Now, who.Name, r.Action, r.Words); err != nil {
			return err
		}
		if kind, ok := trimDuty(code); ok {
			return t.answerDuty(tr, kind, body.Ref, body.ClaimID, cents, who, r)
		}
		switch r.Action {
		case "it_arrived":
			return joinErr(t.exec("UPDATE files SET status='sent', changed_at=$3, note='a person asked' WHERE agency_id=$1 AND name=$2", agency, body.File, t.Now), t.markSent(body.File))
		case "it_did_not":
			return t.exec("UPDATE files SET status='ready', changed_at=$3, note='a person asked' WHERE agency_id=$1 AND name=$2", agency, body.File, t.Now)
		}
		letter := parts.Letter{LetterID: "ask-" + id, AgencyID: agency, NPI: t.Agency.Billing.NPI, Text: r.Words, AmountCents: cents}
		switch r.Action {
		case "these_checks":
			return t.theseChecks(body.Trace, r)
		case "asked_the_bank":
			letter.Kind, letter.ClaimNumber = "bank_question", body.Trace
			return t.send("letter", letter.LetterID, trip, letter)
		case "asked_the_payer":
			letter.Kind, letter.ClaimNumber, letter.PayerID = "question", body.ClaimID, body.Payer
			if err := t.send("letter", letter.LetterID, trip, letter); err != nil {
				return err
			}
		}
		if tr == nil {
			return nil
		}
		if err := tr.step(who.Name, "person."+r.Action, map[string]any{"about": code, "words": r.Words}); err != nil {
			return err
		}
		tr.wake(t.Now)
		switch r.Action {
		case "approve", "reject":
			kind := strings.TrimPrefix(code, "approve_")
			if !who.Can(kind) {
				return &parts.Refused{Status: 403, Code: "not_approver", Text: "You may not decide this."}
			}
			if kind == "refund" && r.Action == "reject" {
				if len(strings.Fields(r.Words)) < 3 {
					return no("need_words", "Say in \"words\" why the payer is owed nothing. Compliance keeps the reason.")
				}
				if err := tr.extra(body.Party, body.ApprovalID, "", "kept", who.Name, r.Words, cents); err != nil {
					return err
				}
			}
			tr.Rec.Decide = append(tr.Rec.Decide, payments.Decision{ApprovalID: body.ApprovalID, Decision: r.Action, Person: who.Name, Date: t.Today, AmountCents: cents, Note: r.Words})
			tr.Rec.Money = true
		case "attending_physician_signed", "allowed_staff_signed", "patient_signature_form", "someone_signed_for_patient":
			if err := tr.confirmPaper(body.DocID, r.Action, r.Fields, who.Name); err != nil {
				return err
			}
		case "appeal_it", "accept_it":
			need := map[string]string{"appeal_it": "appeal", "accept_it": "write_off"}[r.Action]
			if !who.Can(need) {
				return &parts.Refused{Status: 403, Code: "not_approver", Text: "You may not decide this."}
			}
			tr.Rec.TakenBack, tr.Rec.Money = append(tr.Rec.TakenBack, or(body.TakenBack, body.PayerID)), true
			if r.Action == "appeal_it" {
				if len(strings.Fields(r.Words)) < 5 {
					return no("need_words", "Write the letter's reason in \"words\". It goes to the payer.")
				}
				if err := tr.mailAppeal(body.PayerID, "ask-"+id, r.Words, cents); err != nil {
					return err
				}
			}
		case "ask_it_back":
			if len(strings.Fields(r.Words)) < 5 {
				return no("need_words", "Write the letter in \"words\": the refund, its check number and day, and the payment the money was kept back from.")
			}
			if err := tr.mailAppeal(body.PayerID, "ask-"+id, r.Words, cents); err != nil {
				return err
			}
			tr.Rec.Money = true
		case "refund_never_left":
			if !who.Can("refund") {
				return &parts.Refused{Status: 403, Code: "not_approver", Text: "You may not decide this."}
			}
			if _, err := t.book("refund_stopped:"+id, tr.ID, "refund_to_payer", t.Today, body.PayerID, entry{"owed", -cents}, entry{"bank", cents}); err != nil {
				return err
			}
			tr.Rec.Money = true
		case "nothing_to_return":
			if !who.Can("refund") {
				return &parts.Refused{Status: 403, Code: "not_approver", Text: "You may not decide this."}
			}
			if err := tr.extra(body.PayerID, tr.Rec.Extra[body.PayerID], "", "kept", who.Name, r.Words, 0); err != nil {
				return err
			}
			tr.Rec.Money = true
		case "done":
			if code == "coverage_refused" && tr.Stage != Preparing { // go on with what we knew before
				tr.Rec.AskCover = false
			}
			if code == "second_insurance" && tr.Rec.Over != nil {
				tr.Rec.Over.Done, tr.Rec.Money = true, true
			}
			if code == "insurance_unknown" { // somebody asked, and there is none
				tr.Rec.Asked, tr.Rec.Changed = append(tr.Rec.Asked, "insurance"), true
			}
		case "lacked":
			w := strings.Join(strings.Fields(r.Fields["lacked"]), " ")
			if len(w) < 3 {
				return no("need_words", "Write in \"lacked\" which care the first hospital did not have, such as cardiac surgery.")
			}
			if room := t.batch(nil, nil).LackedRoom(); len(w) > room {
				return no("too_long", "Say it in at most %d letters. The claim has no room for more.", room)
			}
			if err := tr.layFix(who.Name, Reply{Words: or(strings.TrimSpace(r.Words), "Asked what the first hospital lacked"), Fix: mustJSON(map[string]any{"service_first_hospital_lacked": w})}); err != nil {
				return err
			}
			tr.Rec.Asked, tr.Rec.Changed = append(tr.Rec.Asked, "service_lacked"), true
		case "added_on":
			if err := tr.addedOn(who.Name, r); err != nil {
				return err
			}
			tr.Rec.Changed = true
		case "had_it": // then an approval is needed, and core asks for it
			tr.Rec.Asked, tr.Rec.Changed = append(tr.Rec.Asked, "service_lacked"), true
		case "plan_says":
			if err := tr.planSays(who.Name, body.What, body.Payer, r); err != nil {
				return err
			}
		case "new_card", "no_such_insurance":
			if code == "second_insurance" && r.Fields != nil { // beside the card we have
				r.Fields["another"] = "yes"
			}
			if err := tr.takeCard(who.Name, r, body.Problems); err != nil {
				return err
			}
		case "accept":
			tr.Rec.Asked, tr.Rec.Changed = append(tr.Rec.Asked, "chart accepted"), true
		case "fix", "resend":
			if err := tr.layFix(who.Name, r); err != nil {
				return err
			}
			tr.Rec.Changed = tr.Rec.Changed || tr.Stage == Preparing
			if body.ClaimID != "" { // the claim was never taken by a payer, so it may go again
				if err := tr.letGo(who.Name, r.Words); err != nil {
					return err
				}
				list, err := t.filings("filing_id=$2", body.ClaimID)
				if err != nil || len(list) == 0 {
					return joinErr(err, errors.New("no such claim"))
				}
				c, _, err := tr.claimNow(list[0].Cover)
				if err != nil {
					return err
				}
				if c != nil { // otherwise the claims rules say why, when the file is made
					x, err := tr.facts()
					if err != nil {
						return err
					}
					again := ""
					if list[0].SentOn != "" {
						again = body.ClaimID
					}
					if held, err := tr.guard(x, c, body.ClaimID, again); err != nil {
						return err
					} else if held != "" {
						// The correction stays, because compliance has seen the chart with it.
						return joinErr(tr.filingAsk(list[0], "Compliance holds it. "+held), tr.save())
					}
				}
				if c != nil && tr.onPaper[c.ClaimID] != "" {
					return joinErr(tr.toMail(list[0], c, tr.onPaper[c.ClaimID]), t.freeRiders(body.ClaimID, who.Name, r), tr.save())
				}
				tag, err := t.Exec(t.ctx, "UPDATE filings SET status='queued', flow=NULL, refusals='{}', sent_on=NULL WHERE agency_id=$1 AND filing_id=$2 AND status='needs_person'", agency, body.ClaimID)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 1 {
					return no("not_waiting", "Claim %s is not waiting for a person.", body.ClaimID)
				}
				if err := t.freeRiders(body.ClaimID, who.Name, r); err != nil {
					return err
				}
			}
		case "mailed":
			if err := tr.mailed(who.Name, body.ClaimID, r.Words); err != nil {
				return err
			}
		case "separate_trips":
			tr.Rec.Changed = true
			if err := tr.separate(who.Name, r.Words); err != nil {
				return err
			}
		case "let_it_go":
			tr.Rec.Money, tr.Rec.Waiting = true, ""
			if err := tr.letGo(who.Name, r.Words); err != nil {
				return err
			}
		case "do_not_send":
			tr.Rec.Money, tr.Rec.Waiting = true, "no "+body.ClaimID
			if body.PayerID != "" { // the person decided this payer needs no new claim, so nobody waits for its answer
				tr.told(body.PayerID)
			}
		case "stop_waiting":
			if !who.Can("write_off") {
				return &parts.Refused{Status: 403, Code: "not_approver", Text: "Giving up a claim takes an approver."}
			}
			tr.Rec.Money = true
			if err := t.exec("UPDATE filings SET status='given_up' WHERE agency_id=$1 AND filing_id=$2 AND status='accepted'", agency, body.ClaimID); err != nil {
				return err
			}
		case "told_the_payer":
			tr.Rec.Money = true
			tr.told(body.PayerID)
		case "give_up":
			if !who.Can("write_off") {
				return &parts.Refused{Status: 403, Code: "not_approver", Text: "Giving up a claim takes an approver."}
			}
			// Core hears it as a denial nobody will appeal, and asks how to go on.
			f, err := t.filings("filing_id=$2", body.ClaimID)
			if err != nil || len(f) == 0 {
				return joinErr(err, errors.New("no such claim"))
			}
			again, err := tr.earlierStands(f[0], who.Name, r.Words)
			if err != nil {
				return err
			}
			if again {
				break
			}
			if err := joinErr(t.neverTaken(f[0], r.Words), t.freeRiders(f[0].ID, who.Name, Reply{Words: "The ride it went with was given up, and this one goes alone"})); err != nil {
				return err
			}
		case "write_off":
			if !who.Can("write_off") {
				return &parts.Refused{Status: 403, Code: "not_approver", Text: "You may not write money off."}
			}
			if _, err := t.book("by_person:"+id, tr.ID, "write_off_by_person", t.Today, who.Name, entry{"written_off", cents}, entry{"owed", -cents}); err != nil {
				return err
			}
			tr.Rec.Money = true
		case "close":
			if tr.Stage == Preparing {
				if !who.Can("write_off") {
					return &parts.Refused{Status: 403, Code: "not_approver", Text: "Closing a trip without billing it takes an approver."}
				}
				return tr.close("not_billed", r.Words)
			}
		}
		return tr.save()
	})
}

// askPayers writes to every payer that has a claim of this trip and no answer.
func (t *Tx) askPayers(trip, mark, words string) error {
	list, err := t.filings("trip_id=$2 AND status IN ('accepted','crossed_over') AND answer IS NULL", trip)
	if err != nil {
		return err
	}
	for _, f := range list {
		p, id := t.Agency.Payer(f.Payer), "wait-"+mark+"-"+f.ID
		number, err := t.knownAs(trip, f.Payer)
		if err != nil {
			return err
		}
		if words == "" {
			words = "Please tell us how you decided this claim."
		}
		if err := t.send("letter", id, trip, parts.Letter{LetterID: id, Kind: "question", AgencyID: t.Agency.AgencyID, NPI: t.Agency.Billing.NPI, ClaimNumber: number, PayerID: p.OfficeAllyID, Text: words}); err != nil {
			return err
		}
	}
	return nil
}

// knownAs is the claim number a payer has seen. A claim the first payer passed
// on carries the first claim's number.
func (t *Tx) knownAs(trip, payer string) (id string, err error) {
	_, err = t.one(`SELECT coalesce((SELECT b.filing_id FROM filings b WHERE b.agency_id=f.agency_id AND b.trip_id=f.trip_id AND f.status='crossed_over' AND b.cover=f.cover-1 ORDER BY b.attempt DESC LIMIT 1), nullif(f.joined,''), f.filing_id)
		FROM filings f WHERE f.agency_id=$1 AND f.trip_id=$2 AND f.payer_id=$3 ORDER BY f.sent_on IS NULL, f.attempt DESC LIMIT 1`, []any{t.Agency.AgencyID, trip, payer}, &id)
	return
}

// layFix lays a person's corrections over the trip and keeps who made them and
// why, because an auditor will ask about every late change.
func (tr *Trip) layFix(who string, r Reply) error {
	if len(r.Fix) == 0 {
		return nil
	}
	var base, patch map[string]any
	if len(tr.Rec.Fixes) > 0 {
		if err := json.Unmarshal(tr.Rec.Fixes, &base); err != nil {
			return err
		}
	}
	if err := json.Unmarshal(r.Fix, &patch); err != nil {
		return no("bad_json", "The correction is not a JSON object.")
	}
	was, err := tr.facts()
	if err != nil {
		return err
	}
	tr.Rec.Fixes = mustJSON(merge(base, patch))
	is, err := tr.facts()
	if err != nil {
		return no("bad_fix", "%s", err)
	}
	if p, q := &was.Patient, &is.Patient; personKey(p) != personKey(q) || p.Sex != q.Sex {
		tr.newPerson()
	}
	words := strings.TrimSpace(r.Words)
	if words == "" {
		words = "Corrected from the record, no reason given"
	}
	var old, now map[string]any
	if err := joinErr(json.Unmarshal(mustJSON(was.Trip), &old), json.Unmarshal(mustJSON(is.Trip), &now)); err != nil {
		return err
	}
	for k := range patch {
		if !reflect.DeepEqual(old[k], now[k]) {
			tr.Rec.Late = append(tr.Rec.Late, parts.Late{Field: k, Author: who, Date: tr.t.Today, Reason: words})
		}
	}
	slices.SortStableFunc(tr.Rec.Late, func(a, b parts.Late) int { return strings.Compare(a.Date+a.Field, b.Date+b.Field) })
	return nil
}

// newPerson asks again who covers the patient, because the name, birth date or sex
// was wrong. Until the answer comes, the name on the old one must not count: the
// claims rules take the payer's spelling over ours, and would undo the correction.
func (tr *Trip) newPerson() {
	if tr.Stage == Preparing {
		tr.Rec.Coverage, tr.Rec.Changed = nil, true
		return
	}
	tr.Rec.AskCover = true
	if c := tr.Rec.Coverage; c != nil {
		for i := range c.Covers {
			x := &c.Covers[i]
			x.LastName, x.FirstName, x.BirthDate, x.Sex = "", "", "", ""
		}
	}
}

// fixForCore takes a correction to a claim that core made and the claims rules
// refused. It reports whether core should send the same claim again. When the new
// facts change the code, the miles, the price or the payers, core gets the trip
// anew instead and starts over.
func (tr *Trip) fixForCore(who string, r Reply) (again bool, err error) {
	if len(r.Fix) == 0 {
		return false, no("need_fix", "Say in \"fix\" which facts of the trip to correct.")
	}
	if err := tr.layFix(who, r); err != nil {
		return false, err
	}
	f, err := tr.facts()
	if err != nil {
		return false, err
	}
	was := tr.Rec.Order
	why, _, plans, err := tr.look(f)
	if err != nil {
		return false, err
	}
	if why = stillMissing(why, plans); why != "" {
		return false, no("still_missing", "The claims rules still hold it: %s", why)
	}
	if len(was) == 0 && len(tr.Rec.Added) > 0 { // the patient found insurance later, and it was core that asked about it
		now := tr.Rec.Order
		tr.Rec.Order = was
		old, err := tr.coreKey(f)
		if tr.Rec.Order = now; err != nil {
			return false, err
		}
		if old == tr.Rec.GivenKey {
			if tr.Rec.GivenKey, err = tr.coreKey(f); err != nil {
				return false, err
			}
		}
	}
	key, err := tr.coreKey(f)
	if err != nil {
		return false, err
	}
	if err := joinErr(tr.letGo(who, r.Words), tr.step(who, "person.fix", map[string]any{"about": "claim_rejected", "words": r.Words})); err != nil {
		return false, err
	}
	if again = key == tr.Rec.GivenKey; again {
		body, err := tr.forCore(f)
		if err != nil {
			return false, err
		}
		tr.Rec.GivenSum = sum(string(body)) // core would see nothing new, so it is not told
	} else {
		tr.Rec.Changed = true
		tr.wake(tr.t.Now)
	}
	return again, tr.save()
}

// stillMissing puts what is missing and the questions of their own into one text.
func stillMissing(why string, plans []ask) string {
	for _, q := range plans {
		why = strings.TrimSpace(why + " " + q.Why)
	}
	return why
}

// coreKey stands for everything in a trip that changes what core bills.
func (tr *Trip) coreKey(f *Facts) (string, error) {
	c, why := tr.t.probe(f)
	if c == nil {
		return "", no("not_coded", "%s", why)
	}
	return sum(append([]string{c.Lines[0].HCPCS, c.Ambulance.Miles.String(), strconv.FormatInt(c.TotalCents, 10), tr.Person}, tr.Rec.Order...)...), nil
}

// separate notes that a person looked at two trips of one day and says both ran.
func (tr *Trip) separate(who, words string) error {
	ids, err := tr.twins()
	if err != nil {
		return err
	}
	if strings.TrimSpace(words) == "" {
		words = "a person compared the run reports and says these were different trips"
	}
	tr.Rec.Separate = &Separate{Trips: ids, By: who, On: tr.t.Today, Words: words}
	return tr.step(who, "person.separate_trips", map[string]any{"trips": ids, "words": words})
}

// twins are the other trips we have of the same person on the same day.
func (tr *Trip) twins() ([]string, error) {
	if _, err := tr.facts(); err != nil { // it works out who the person is
		return nil, err
	}
	return rowsOf[string](tr.t, "SELECT trip_id FROM trips WHERE agency_id=$1 AND person=$2 AND service_date=$3 AND trip_id<>$4 AND outcome<>'duplicate' ORDER BY trip_id", tr.t.Agency.AgencyID, tr.Person, tr.ServiceDate, tr.ID)
}

func (tr *Trip) told(payer string) {
	if tr.Rec.Told == nil {
		tr.Rec.Told = map[string]string{}
	}
	tr.Rec.Told[payer] = tr.t.Today
}

// letGo notes that a person decided the points compliance held.
func (tr *Trip) letGo(who, words string) error {
	if len(tr.Rec.Held) == 0 {
		return nil
	}
	points := tr.Rec.Held
	tr.Rec.Released, tr.Rec.Held, tr.Rec.LetGoBy, tr.Rec.LetGoWords = append(tr.Rec.Released, points...), nil, who, words
	return tr.step(who, "compliance.let_go", map[string]any{"points": points, "words": words})
}
