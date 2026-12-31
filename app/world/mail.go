package world

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// post is one piece of mail as the patient holds it.
type post struct {
	ID, AgencyID, TripID, Channel, Kind, Code, BirthDate string
	SentAt                                               time.Time
	BalanceCents                                         int64
}

// mail lets every patient open what came since last time and act on it.
func (w *World) mail(ctx context.Context) error {
	var in struct{ Letters []post }
	if err := w.call(ctx, "GET", w.At.App+"/v1/test/letters?after="+url.QueryEscape(w.lastMail.Format(time.RFC3339Nano)), nil, nil, &in); err != nil {
		return err
	}
	for _, l := range in.Letters {
		if l.SentAt.After(w.lastMail) {
			w.lastMail = l.SentAt
		}
		if w.seen["mail "+l.ID] {
			continue
		}
		w.seen["mail "+l.ID] = true
		t := w.byTrip[l.TripID]
		if t == nil || t.Agency != l.AgencyID {
			w.Problems = append(w.Problems, "a letter came for trip "+l.TripID+", which never happened")
			continue
		}
		if t.Person.Birth != l.BirthDate {
			w.Problems = append(w.Problems, "trip "+l.TripID+" was mailed to the wrong person")
			continue
		}
		if l.Kind == "answer" {
			continue
		}
		t.Letters++
		if err := w.open(ctx, t, l); err != nil {
			return fmt.Errorf("trip %s, %s letter: %w", t.TripID, l.Kind, err)
		}
	}
	return nil
}

// medicaid lets patients tell the office on its website that the state has taken
// them on. The yes counts for the trip, and the filing days start on that day.
func (w *World) medicaid(ctx context.Context) error {
	for _, t := range w.Trips {
		if t.Added == "" || t.told || t.letter.Code == "" || w.today() < at(t.Added).AddDate(0, 0, 5+t.N%40).Format(time.DateOnly) {
			continue
		}
		t.told, t.toldOn = true, w.today()
		jar, err := w.signIn(ctx, t.letter)
		if err != nil {
			return err
		}
		code, err := w.form(ctx, jar, "insurance", url.Values{"kind": {"medicaid"}, "payer": {"Texas Medicaid"}, "member": {t.Hidden.Number}, "who": {"self"}})
		if err != nil {
			return err
		}
		if code != "" {
			w.Surprises["patient site refused insurance: "+code]++
		}
	}
	return nil
}

// open is one patient with one letter.
func (w *World) open(ctx context.Context, t *Truth, l post) error {
	if t.protected() && l.BalanceCents > 0 {
		w.Problems = append(w.Problems, fmt.Sprintf("trip %s: a patient Medicaid protects was sent a bill for %d cents", t.TripID, l.BalanceCents))
	}
	if len(t.Covers) > 1 && t.Second != "silent" && t.Second != "itself_silent" && t.decided[t.Covers[1].OA] == 0 && l.BalanceCents > 0 {
		w.Problems = append(w.Problems, fmt.Sprintf("trip %s: the patient was billed before the second insurance had decided", t.TripID))
	}
	if t.Added != "" {
		if t.letter = l; t.told || t.N%2 == 0 { // half of them pay what they can not know they do not owe
			return nil
		}
	}
	if t.Patient == "never" && t.Hidden == nil {
		return nil
	}
	jar, err := w.signIn(ctx, l)
	if err != nil {
		return err
	}
	form := func(page string, v url.Values) (string, error) { return w.form(ctx, jar, page, v) }
	pay := func(cents int64, card string) error {
		if cents <= 0 {
			return nil
		}
		code, err := form("pay", url.Values{"amount": {fmt.Sprintf("%d.%02d", cents/100, cents%100)}, "card": {card}, "once": {fmt.Sprintf("%s-%s-%d", l.ID, card, cents)}})
		if err != nil {
			return err
		}
		if card == "test_ok" {
			if code != "" {
				return fmt.Errorf("the card was good and the payment was refused: %s", code)
			}
			t.PatientPaid += cents
		} else if code == "" {
			return errors.New("a declined card was taken")
		}
		return nil
	}
	want := func(page string, v url.Values) error {
		code, err := form(page, v)
		if err == nil && code != "" {
			w.Surprises["patient site refused "+page+": "+code]++
		}
		return err
	}
	if t.Hidden != nil && !t.told && t.Added == "" {
		t.told = true
		return want("insurance", url.Values{"kind": {"commercial"}, "payer": {"Harbor Union Plan"}, "member": {t.Hidden.Number}, "who": {"self"}})
	}
	switch way := t.Patient; {
	case way == "second" && t.Letters < 2, way == "third" && t.Letters < 3:
		return nil
	case way == "help" && !t.helped:
		t.helped = true
		return want("help", url.Values{"people": {"3"}, "income": {"24000"}, "story": {"Made up: hours were cut at work."}})
	case way == "dispute" && !t.disputed:
		t.disputed = true
		return want("dispute", url.Values{"reason": {"wrong_amount"}, "more": {"Made up: I thought it would be less."}})
	case way == "declined_first" && t.Letters == 1:
		if err := pay(l.BalanceCents, "test_declined"); err != nil {
			return err
		}
	case way == "part" && t.Letters == 1:
		return pay(l.BalanceCents/2, "test_ok")
	case way == "plan" && t.plan == 0:
		for _, months := range []int64{3, 2} {
			code, err := form("plan", url.Values{"months": {fmt.Sprint(months)}})
			if err != nil {
				return err
			}
			if code == "" {
				t.plan, t.each = int(months), (l.BalanceCents+months-1)/months
				return nil
			}
		}
	case way == "plan" && l.Kind == "plan_due":
		return pay(min(t.each, l.BalanceCents), "test_ok")
	}
	return pay(l.BalanceCents, "test_ok")
}

// protected says whether the law forbids billing this patient for covered care.
func (t *Truth) protected() bool {
	if t.Added != "" {
		return t.decided[t.Hidden.OA] > 0
	}
	if len(t.Covers) == 0 || t.Payer == "ended" {
		return false
	}
	return t.Covers[0].OA == oaMedicare && t.Person.QMB || t.Covers[0].OA == oaMedicaid || len(t.Covers) > 1 && t.Covers[1].OA == oaMedicaid
}

func (w *World) signIn(ctx context.Context, l post) (string, error) {
	resp, _, err := w.web(ctx, "", "/", url.Values{"code": {l.Code}, "birth": {l.BirthDate}})
	if err != nil {
		return "", err
	}
	for _, c := range resp.Cookies() {
		if c.Name == "bill" && c.Value != "" {
			return c.Value, nil
		}
	}
	return "", fmt.Errorf("the code on the letter does not open the bill (%d)", resp.StatusCode)
}

// form fills in one page. The answer is empty when the site took it.
func (w *World) form(ctx context.Context, jar, page string, v url.Values) (string, error) {
	resp, body, err := w.web(ctx, jar, "/bill/"+page, v)
	if err != nil {
		return "", err
	}
	if resp.StatusCode == http.StatusSeeOther {
		if strings.HasPrefix(resp.Header.Get("Location"), "/bill?done=") {
			return "", nil
		}
		return "signed out", nil
	}
	if i := strings.Index(body, `role="alert"`); i >= 0 {
		body = body[i:]
	}
	return fmt.Sprintf("%d %s", resp.StatusCode, strings.Join(strings.Fields(body[:min(120, len(body))]), " ")), nil
}

// web sends a form until the site answers, as someone does whose page hangs.
func (w *World) web(ctx context.Context, jar, path string, v url.Values) (*http.Response, string, error) {
	c := &http.Client{Timeout: 30 * time.Second, Transport: w.client.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var last error
	for try := range 400 {
		if try > 0 {
			select {
			case <-ctx.Done():
				return nil, "", ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
		req, err := http.NewRequestWithContext(ctx, "POST", w.At.Patients+path, strings.NewReader(v.Encode()))
		if err != nil {
			return nil, "", err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if jar != "" {
			req.AddCookie(&http.Cookie{Name: "bill", Value: jar})
		}
		resp, err := c.Do(req)
		if err != nil {
			last = err
			continue
		}
		body, err := readAll(resp)
		if err != nil || resp.StatusCode >= 500 {
			last = fmt.Errorf("%d %w", resp.StatusCode, err)
			continue
		}
		return resp, body, nil
	}
	return nil, "", fmt.Errorf("the patient site never answered: %w", last)
}

// ---- the billing office ----

// mistake is what a made-up reviewer finds was paid too much on a sampled claim.
const mistake = 1100

type work struct {
	WorkID      string          `json:"work_id"`
	From        string          `json:"from"`
	AgencyID    string          `json:"agency_id"`
	TripID      string          `json:"trip_id"`
	Code        string          `json:"code"`
	Why         string          `json:"why"`
	AmountCents int64           `json:"amount_cents"`
	Actions     []string        `json:"actions"`
	Since       string          `json:"since"`
	Detail      json.RawMessage `json:"detail"`
}

type reply struct {
	Action string            `json:"action"`
	Words  string            `json:"words,omitempty"`
	Fields map[string]string `json:"fields,omitempty"`
	Fix    map[string]any    `json:"fix,omitempty"`
}

// Office is two people at each agency going through the work list once.
func (w *World) Office(ctx context.Context) (answered int, err error) {
	for _, a := range w.Set.Agencies {
		var in struct{ Work []work }
		if err := w.call(ctx, "GET", w.At.App+"/v1/agencies/"+a.AgencyID+"/work?limit=5000", w.as(a.AgencyID, "biller"), nil, &in); err != nil {
			return answered, err
		}
		for _, k := range in.Work {
			if k.AgencyID != a.AgencyID {
				w.Problems = append(w.Problems, "agency "+a.AgencyID+" was shown work of "+k.AgencyID)
				continue
			}
			who, r, err := w.think(ctx, k)
			if err != nil {
				return answered, err
			}
			if r == nil {
				continue
			}
			err = w.call(ctx, "POST", w.At.App+"/v1/agencies/"+a.AgencyID+"/work/"+k.WorkID, w.as(a.AgencyID, who), r, nil)
			var no *refusal
			if errors.As(err, &no) {
				if no.code != "nothing_waiting" { // the first try got through before a crash
					w.Surprises[fmt.Sprintf("%s %s -> %s: %s", k.From, k.Code, r.Action, no.code)]++
					if w.seen["shown "+k.Code+no.code] == false {
						w.seen["shown "+k.Code+no.code] = true
						w.Surprises["example: "+k.TripID+" "+no.text]++
					}
					continue
				}
				err = nil
			}
			if err != nil {
				return answered, err
			}
			answered++
			w.Handled[k.From+" "+k.Code+" -> "+r.Action]++
		}
	}
	return answered, nil
}

func (w *World) as(agency, who string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + Key(agency, who)}
}

func (w *World) owed(ctx context.Context, k work) (int64, error) {
	var in struct {
		Books map[string]int64 `json:"books_cents"`
	}
	err := w.call(ctx, "GET", w.At.App+"/v1/agencies/"+k.AgencyID+"/trips/"+url.PathEscape(k.TripID), w.as(k.AgencyID, "biller"), nil, &in)
	return in.Books["owed"], err
}

// think is what a careful person would do with one question.
func (w *World) think(ctx context.Context, k work) (who string, r *reply, err error) {
	t := w.byTrip[k.TripID]
	if t == nil && k.TripID != "" {
		return "", nil, fmt.Errorf("a question about trip %s, which never happened", k.TripID)
	}
	asked := 0
	if t != nil && k.Code == "claim_stopped" && len(t.Covers) > 0 && t.Covers[0].LateUntil != "" {
		return "", nil, nil // the payer has not loaded the member yet; look again tomorrow
	}
	if t != nil && (k.Code == "compliance_question" || !strings.HasPrefix(k.Code, "compliance_")) { // reading finished claims is not a question about the trip
		t.Asked[k.From+" "+k.Code]++
		asked = t.Asked[k.From+" "+k.Code]
	}
	say := func(who, action, words string) (string, *reply, error) {
		return who, &reply{Action: action, Words: words}, nil
	}
	mile := func() string { return fmt.Sprintf("%d.%d", t.Miles/10, t.Miles%10) }
	if t != nil && t.Clash > 0 && (k.Code == "claim_stopped" || k.Code == "claim_rejected") { // the crew cannot say which chart is true
		if k.From == "core" {
			return say("approver", "close", "Two charts show the same crew at the same time. We cannot bill this.")
		}
		return say("approver", "give_up", "Two charts show the same crew at the same time. We cannot bill this.")
	}
	switch k.From + " " + k.Code {
	case "core denied":
		if strings.Contains(k.Why, "A letter is ready") && (t.appeals == 0 || t.appeals == 1 && t.Second == "itself_deny") {
			t.appeals++
			return say("biller", "appeal", "The records support this trip. Please look again.")
		}
		if t.Payer == "ended" || t.Payer == "not_covered" && !(len(t.Covers) > 0 && t.Covers[0].OA == oaMedicaid) {
			return say("biller", "to_patient", "The plan did not cover this trip.")
		}
		return say("approver", "close", "The payer upheld its answer. We are not billing the patient.")
	case "core payer_silent":
		if asked < 3 && !(t.Payer == "very_late" && asked > 0 && t.decided[t.first()] == 0) {
			return say("biller", "wait", "")
		}
		return say("approver", "close", "The payer never answered.")
	case "core check_outcome": // the basic rate, whatever the crew did
		return "biller", &reply{Action: "level", Fields: map[string]string{"level": map[bool]string{true: "A0429", false: "A0428"}[t.Emergency]}}, nil
	case "core missing_facts", "core miles_disagree":
		action := "facts"
		if k.Code == "miles_disagree" {
			action = "miles"
		}
		return "biller", &reply{Action: action, Fields: map[string]string{"miles": mile()}}, nil
	case "core missing_paper", "core no_price", "core service_refused", "core kept_failing", "core authorization_slow":
		if asked < 4 {
			return say("biller", "retry", "")
		}
		return say("approver", "close", "We could not get what the claim needs.")
	case "core too_late_to_file", "books medicaid_added":
		if t.Added != "" && asked < 2 && slices.Contains(k.Actions, "added_on") {
			return "biller", &reply{Action: "added_on", Words: "TexMedConnect shows it.", Fields: map[string]string{"added_on": t.Added}}, nil
		}
		w.Surprises["late: "+t.TripID+": "+k.Why]++
		return say("approver", "close", "The days to file are over.")
	case "core possible_duplicate":
		return say("biller", "separate", "")
	case "core claim_rejected":
		if strings.Contains(k.Why, "The claims rules hold it") && slices.Contains(k.Actions, "fix") {
			return w.fixClaim(t, k, asked)
		}
		if asked < 3 {
			return say("biller", "resend", "The payer paid nothing on the first claim.")
		}
		return say("approver", "close", "The claim was refused each time.")
	case "core unexpected_answer", "core chart_changed":
		return say("biller", "dismiss", "Looked at it. Nothing to change.")
	case "patients help":
		if asked > 1 {
			return "", nil, nil // it waits for the approver
		}
		owed, err := w.owed(ctx, k)
		if err != nil || owed <= 0 {
			return "biller", &reply{Action: "answer", Words: "There is nothing left to pay."}, err
		}
		return "biller", &reply{Action: "write_off", Words: "Forgiving half under the agency's help policy.", Fields: map[string]string{"cents": fmt.Sprint((owed + 1) / 2)}}, nil
	case "patients dispute":
		return say("biller", "answer", "We checked the bill against the chart. The amount is right.")
	case "patients death":
		if t.N%2 == 0 {
			return "biller", &reply{Action: "bill_estate", Words: "Her son handles the estate.", Fields: map[string]string{"name": "Lee " + t.Person.Last, "street": "77 Example Way", "city": "Houston", "state": "tx", "zip": "77002"}}, nil
		}
		return say("biller", "write_off", "Nobody handles an estate, and nothing was left.")
	case "patients insurance":
		if asked < 60 {
			return "", nil, nil // the claim is being worked
		}
		return say("biller", "answer", "That insurance did not cover the trip.")
	case "patients needs_review":
		owed, err := w.owed(ctx, k)
		if t.protected() {
			owed = 0
		}
		return "biller", &reply{Action: "review", Words: "Checked with the chart and the payer's answer.", Fields: map[string]string{"cents": fmt.Sprint(max(0, owed))}}, err
	case "patients approval:write_off", "patients approval:refund", "patients approval:collections":
		return say("approver", "approve", "Agreed.")
	case "patients payer_pending":
		return "", nil, nil
	case "books compliance_question":
		return say("biller", "let_it_go", "The payer paid nothing on the first claim.")
	case "books compliance_sample":
		if t.N%12 == 5 && k.AmountCents >= mistake { // the reader finds a mile too many
			return "approver", &reply{Action: "claim_is_wrong", Words: "The odometer photo shows fewer miles than we billed.", Fields: map[string]string{"error": "mileage", "overpaid_cents": fmt.Sprint(mistake)}}, nil
		}
		return say("approver", "claim_is_right", "Read the claim beside its chart. They agree.")
	case "books compliance_refund":
		return say("approver", "return_it", "Our mistake. Please take this money back.")
	case "books compliance_pattern":
		return say("approver", "explained", "Read the claims behind it. The calls really were like this.")
	case "books compliance_exclusion":
		return say("approver", "different_person", "Searched online with the full number. It is someone else with the same name.")
	case "books mail_claim":
		if err := w.postForm(ctx, k); err != nil {
			return "", nil, err
		}
		return say("biller", "mailed", "Signed it, added Medicare's notice, and mailed it.")
	case "books plan_term":
		var d struct {
			What string `json:"what"`
			Name string `json:"payer_name"`
		}
		if err := json.Unmarshal(k.Detail, &d); err != nil {
			return "", nil, err
		}
		if w.seen["term "+k.AgencyID+d.Name+d.What] && asked == 0 {
			w.Problems = append(w.Problems, fmt.Sprintf("%s was asked twice what %s wants (%s)", k.AgencyID, d.Name, d.What))
		}
		w.seen["term "+k.AgencyID+d.Name+d.What] = true
		value := map[string]string{"authorization_for_non_emergency": "no", "pcs_for_non_emergency": "no", "filing_limit_days": "365", "claim_filing_code": "CI"}[d.What]
		if value == "" {
			return "", nil, fmt.Errorf("nobody at the office knows %s of %s", d.What, d.Name)
		}
		return "biller", &reply{Action: "plan_says", Words: "Page 12 of the contract.", Fields: map[string]string{"value": value}}, nil
	case "books second_insurance":
		if !t.Unnamed || asked > 1 {
			return "", nil, fmt.Errorf("asked %d times who got the claim of trip %s from Medicare", asked, t.TripID)
		}
		if t.N%2 == 0 {
			return say("biller", "done", "The patient says there is no such insurance.")
		}
		return "biller", &reply{Action: "new_card", Words: "The patient read the card out.", Fields: map[string]string{"payer_name": w.secondName(t), "member_id": t.Covers[1].Number}}, nil
	case "books service_lacked":
		if t.Lacked == "" || asked > 1 {
			return "", nil, fmt.Errorf("asked %d times what the first hospital of trip %s lacked, which was %q", asked, t.TripID, t.Lacked)
		}
		return "biller", &reply{Action: "lacked", Words: "The transfer papers of the first hospital say so.", Fields: map[string]string{"lacked": t.Lacked}}, nil
	case "books insurance_unknown":
		if len(t.Covers) == 0 {
			return say("biller", "done", "The patient has no insurance.")
		}
		return "biller", &reply{Action: "new_card", Words: "The hospital's face sheet has it.", Fields: map[string]string{"payer_name": w.payerName(t), "member_id": t.Covers[0].Number}}, nil
	case "books coverage_refused":
		if t.CardWay == "no_number" {
			_, r, err := say("biller", "new_card", "Called the patient and read the card together.")
			r.Fields = map[string]string{"payer_name": "", "member_id": t.Covers[0].Number}
			return "biller", r, err
		}
		return say("biller", "no_such_insurance", "The patient never signed up for Medicare.")
	case "books payment_held":
		var d struct {
			Number string `json:"payer_claim_number"`
		}
		if err := json.Unmarshal(k.Detail, &d); err != nil {
			return "", nil, err
		}
		if x := w.byICN[d.Number]; x != nil { // rang the payer and read out its own claim number
			return "biller", &reply{Action: "belongs_to", Words: "The payer looked it up and named the trip.", Fields: map[string]string{"trip_id": x.TripID}}, nil
		}
	case "books payer_out_of_date":
		return say("biller", "told_the_payer", "Called with the new numbers. They noted them.")
	case "books refund_gone":
		return say("approver", "nothing_to_return", "The payer has put its own payment right.")
	case "books claim_stopped":
		return w.fixClaim(t, k, asked)
	case "books paper_to_confirm":
		if t.Paper == "pcs_late" {
			return say("biller", "attending_physician_signed", "Read the page. Dr. Oyelaran signed it and it says other transport was unsafe.")
		}
		if t.N%2 == 0 {
			return say("biller", "someone_signed_for_patient", "Read the page. Her daughter signed it.")
		}
		return say("biller", "patient_signature_form", "Read the page. It is our signature form.")
	case "books all_taken_back":
		if t.N%4 > 0 {
			return say("biller", "appeal_it", "The chart shows the patient could not stand or walk. Please pay the claim again.")
		}
		return say("approver", "accept_it", "We checked the chart. The payer is right.")
	case "books balance_left":
		if slices.Contains(k.Actions, "ask_it_back") {
			if t.N%3 == 0 { // the bank had never paid the check
				t.Refunded, t.Stopped = t.Refunded-k.AmountCents, k.AmountCents
				return say("approver", "refund_never_left", "The bank says that check was never cashed. We stopped it.")
			}
			return say("biller", "ask_it_back", "You cashed our refund check and kept the same money back from a later payment. Please return one of them.")
		}
		if k.AmountCents > 0 {
			return say("approver", "write_off", "The payer will not pay and the patient may not be billed.")
		}
	case "books paid_too_much":
		return say("biller", "done", "")
	}
	if k.Code == "no_answer" && asked > 2 {
		return say("approver", "stop_waiting", "They say their first answer stands.")
	}
	has := func(a string) bool {
		for _, x := range k.Actions {
			if x == a {
				return true
			}
		}
		return false
	}
	if k.From == "books" {
		switch {
		case strings.HasPrefix(k.Code, "approve_"):
			return say("approver", "approve", "Agreed.")
		case has("fix"):
			return w.fixClaim(t, k, asked)
		case has("these_checks"):
			var d struct {
				Trace string `json:"trace"`
			}
			if err := json.Unmarshal(k.Detail, &d); err != nil {
				return "", nil, err
			}
			if checks := w.stubs[d.Trace]; checks != nil { // the stubs are still in the drawer
				return "biller", &reply{Action: "these_checks", Fields: map[string]string{"checks": strings.Join(checks, ", ")}}, nil
			}
			return say("biller", "asked_the_bank", "Please look for this deposit.")
		case has("asked_the_bank"):
			return say("biller", "asked_the_bank", "Please look for this deposit.")
		case has("asked_the_payer"):
			return say("biller", "asked_the_payer", "Please tell us how you decided this claim.")
		case has("asked_the_crew"):
			return say("biller", "asked_the_crew", "")
		case has("it_arrived"):
			return say("biller", "it_did_not", "The clearinghouse says it never came.")
		case has("done"):
			return say("biller", "done", "")
		}
	}
	w.Surprises[k.From+" "+k.Code+": "+k.Why]++
	if has("close") && asked > 2 {
		return say("approver", "close", "Nothing more can be done.")
	}
	return "", nil, nil
}

func (w *World) payerName(t *Truth) string { return w.nameOf(t, t.Covers[0].OA) }

func (w *World) secondName(t *Truth) string { return w.nameOf(t, t.Covers[1].OA) }

func (w *World) nameOf(t *Truth, oa string) string {
	for _, x := range w.agency(t.Agency).Payers {
		if x.OfficeAllyID == oa {
			return x.Name
		}
	}
	return ""
}

// fixClaim corrects what the chart left out, from what the crew says when asked.
func (w *World) fixClaim(t *Truth, k work, asked int) (string, *reply, error) {
	if asked > 4 {
		for _, a := range k.Actions {
			if a == "close" || a == "give_up" {
				return "approver", &reply{Action: a, Words: "We could not make this claim right."}, nil
			}
		}
	}
	fix := map[string]any{}
	if strings.Contains(k.Why, "only a heading in the code book") {
		fix["diagnoses"] = []string{"S79.912A"} // the crew remembers that it was the left one
	}
	if strings.Contains(k.Why, "miles_to_pickup") {
		fix["mileage"] = map[string]any{"miles_to_pickup": json.Number("4.2")}
	}
	if strings.Contains(k.Why, "death_time") {
		fix["patient"] = map[string]any{"death_date": t.Day, "death_time": "14:05"}
	}
	if strings.Contains(k.Why, "emergency condition code") {
		fix["emergency_condition_code"] = "R07.9"
	}
	if t.NoMiles {
		fix["mileage"] = map[string]any{"charted_miles": json.Number(fmt.Sprintf("%d.%d", t.Miles/10, t.Miles%10))}
	}
	if t.Payer == "door_name" && len(t.Covers) > 0 { // the patient married and the chart has the old name
		fix["patient"] = map[string]any{"last_name": t.Covers[0].Name}
	}
	return "biller", &reply{Action: "fix", Words: "Asked the crew and the patient.", Fix: fix}, nil
}

// Stages counts one agency's trips by stage, as its own page shows them.
func (w *World) Stages(ctx context.Context, agency string) (map[string]int, error) {
	var in struct {
		Stages map[string]int `json:"trips_by_stage"`
	}
	return in.Stages, w.call(ctx, "GET", w.At.App+"/v1/agencies/"+agency+"/totals", w.as(agency, "biller"), nil, &in)
}
