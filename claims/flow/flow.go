package flow

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/oa"
	"loadedmile/claims/x12"
)

// Mailbox is the connection to the clearinghouse. oa.Box is the real one.
type Mailbox interface {
	Put(name string, body []byte) error
	List() ([]oa.Remote, error)
	Get(oa.Remote) ([]byte, error)
}

// Runner ties the engine, the state and the connection together.
type Runner struct {
	Store  *Store
	Box    Mailbox
	Sender x12.Sender
	Test   bool
	Now    func() time.Time
}

// MaxAttempts is how many times one claim may ever be sent without a person.
const MaxAttempts = 3

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// check runs the engine with what we already sent added to the history.
func (r *Runner) check(b *engine.Batch, except string) *engine.Report {
	c := *b
	c.History = append([]engine.PriorClaim(nil), b.History...)
	for _, h := range r.Store.History() {
		if h.ClaimID != except {
			c.History = append(c.History, h)
		}
	}
	return c.Check()
}

// SendResult is what Send reports.
type SendResult struct {
	Report *engine.Report `json:"report"`
	Files  []*x12.Output  `json:"files"`
}

// Send checks a batch and sends every claim that is ready. Claims that were
// already sent are left alone, so running it twice does no harm.
func (r *Runner) Send(b *engine.Batch) (*SendResult, error) {
	rep := r.check(b, "")
	res := &SendResult{Report: rep, Files: []*x12.Output{}}
	ready := []outgoing{}
	for i := range rep.Results {
		if c := rep.Results[i].Claim; c != nil {
			ready = append(ready, outgoing{claim: c})
		}
	}
	err := r.dispatch(ready, res)
	return res, err
}

type outgoing struct {
	claim   *engine.Claim
	changes []Change
	why     string
}

func (r *Runner) dispatch(all []outgoing, res *SendResult) error {
	sort.SliceStable(all, func(i, j int) bool { return all[i].claim.ClaimID < all[j].claim.ClaimID })
	good := all[:0:0]
	for _, o := range all {
		// Try each claim alone first, so one that cannot be written stops only itself.
		env := x12.Envelope{Sender: r.Sender, Control: 1, Time: r.now(), Test: r.Test}
		if _, err := x12.Write(env, []*engine.Claim{o.claim}); err != nil {
			rec := r.record(o.claim)
			rec.Attempts = append(rec.Attempts, &Attempt{Claim: o.claim, Answers: []Answer{}, SentAt: "never"})
			rec.stop("The claim file could not be written: "+err.Error()+".", "edits")
			r.Store.note(r.now(), o.claim.ClaimID, "could not be written")
			continue
		}
		good = append(good, o)
	}
	for len(good) > 0 {
		n := min(len(good), x12.MaxClaims)
		if err := r.sendFile(good[:n], res); err != nil {
			return err
		}
		good = good[n:]
	}
	return r.Store.Save()
}

func (r *Runner) record(c *engine.Claim) *Record {
	rec := r.Store.Claims[c.ClaimID]
	if rec == nil {
		rec = &Record{ClaimID: c.ClaimID, AgencyID: c.AgencyID, TripID: c.TripID}
		r.Store.Claims[c.ClaimID] = rec
	}
	return rec
}

func (r *Runner) sendFile(batch []outgoing, res *SendResult) error {
	claims := make([]*engine.Claim, len(batch))
	for i, o := range batch {
		claims[i] = o.claim
	}
	control := r.Store.NextControl
	r.Store.NextControl++ // never used twice, even when the upload fails
	out, err := x12.Write(x12.Envelope{Sender: r.Sender, Control: control, Time: r.now(), Test: r.Test}, claims)
	if err != nil {
		return err
	}
	out.Name = oa.ClaimFileName(r.Sender.ID, out.Control, r.Test)
	at := r.now().UTC().Format(time.RFC3339)
	sheet := &Sheet{Control: out.Control}
	r.Store.Files[out.Name] = sheet
	for i, o := range batch {
		rec := r.record(o.claim)
		rec.Attempts = append(rec.Attempts, &Attempt{FileName: out.Name, SetControl: out.Claims[i].SetControl, BatchRef: out.Claims[i].BatchRef, SentAt: at, Changes: o.changes, Why: o.why, Answers: []Answer{}, Claim: o.claim})
		rec.Status, rec.Reason, rec.Sources = Sending, "", nil
		sheet.ClaimIDs = append(sheet.ClaimIDs, o.claim.ClaimID)
	}
	if err := r.Store.Save(); err != nil { // write it down before the first byte leaves
		return err
	}
	err = r.Box.Put(out.Name, out.Body)
	for _, id := range sheet.ClaimIDs {
		rec := r.Store.Claims[id]
		switch {
		case err == nil:
			rec.Status = Sent
			r.Store.note(r.now(), id, "sent in "+out.Name)
		case errors.Is(err, oa.ErrUnsure):
			rec.stop("The connection failed during the upload, so this claim may or may not have arrived. Ask Office Ally whether it has file "+out.Name+".", "office-ally")
			r.Store.note(r.now(), id, "upload of "+out.Name+" ended without an answer")
		default:
			rec.Attempts = rec.Attempts[:len(rec.Attempts)-1]
			if len(rec.Attempts) == 0 {
				delete(r.Store.Claims, id) // nothing arrived, so the next Send starts fresh
			} else {
				rec.Status, rec.Reason = WasRejected, "The corrected claim could not be uploaded. The next poll tries again."
			}
			r.Store.note(r.now(), id, "upload of "+out.Name+" failed: "+err.Error())
		}
	}
	if e := r.Store.Save(); e != nil {
		return e
	}
	if err == nil {
		res.Files = append(res.Files, out)
	}
	return err
}

// PollResult is what Poll reports.
type PollResult struct {
	Replies  []*x12.Reply  `json:"replies"`
	Problems []string      `json:"problems"`
	Resent   []*x12.Output `json:"resent"`
	Summary  *Summary      `json:"summary"`
}

// Poll reads every new reply, then corrects and resends what it safely can. The
// batch holds today's records; a newer eligibility answer in it is what makes a
// correction provable.
func (r *Runner) Poll(b *engine.Batch) (*PollResult, error) {
	res := &PollResult{Replies: []*x12.Reply{}, Problems: []string{}, Resent: []*x12.Output{}}
	files, err := r.Box.List()
	if err != nil {
		return res, err
	}
	// 999 files first: their names tie Office Ally's file number to our own file.
	sort.SliceStable(files, func(i, j int) bool {
		return strings.HasSuffix(files[i].Name, ".999") && !strings.HasSuffix(files[j].Name, ".999")
	})
	for _, f := range files {
		if _, done := r.Store.Replies[f.Name]; done {
			continue
		}
		body, err := r.Box.Get(f)
		if err != nil {
			res.Problems = append(res.Problems, fmt.Sprintf("%s could not be downloaded: %v", f.Name, err))
			continue
		}
		rep, err := x12.Read(f.Name, body)
		if err != nil {
			res.Problems = append(res.Problems, err.Error())
			r.Store.Replies[f.Name] = "unreadable: " + err.Error()
			r.Store.note(r.now(), "", "could not read "+f.Name)
			continue
		}
		r.apply(rep, res)
		r.Store.Replies[f.Name] = "read as " + rep.Kind
		res.Replies = append(res.Replies, rep)
		if err := r.Store.Save(); err != nil {
			return res, err
		}
	}
	r.settle()
	sent := &SendResult{}
	err = r.dispatch(r.corrections(b), sent)
	res.Resent = append(res.Resent, sent.Files...)
	res.Summary = r.Summary()
	return res, err
}

func (r *Runner) apply(rep *x12.Reply, res *PollResult) {
	switch rep.Kind {
	case "835":
		res.Problems = append(res.Problems, rep.FileName+" is a payment file. This engine does not read payments.")
		return
	case "unknown":
		res.Problems = append(res.Problems, rep.FileName+" is not a kind of reply this engine knows.")
		return
	}
	if id, ours, ok := x12.SubmittedName(rep.FileName); ok && r.Store.Files[ours] != nil {
		r.Store.Files[ours].FileID = id
	}
	if len(rep.Outcomes) == 0 {
		res.Problems = append(res.Problems, rep.FileName+" says nothing about any claim.")
	}
	for _, o := range rep.Outcomes {
		found := r.find(rep, o)
		if len(found) == 0 {
			if o.ClaimID == "" && o.Status != x12.Rejected {
				continue
			}
			who := o.ClaimID
			if who == "" {
				who = "a whole file"
			}
			res.Problems = append(res.Problems, fmt.Sprintf("%s answers about %s, which does not match anything we sent.", rep.FileName, who))
			if rec := r.Store.Claims[o.ClaimID]; rec != nil {
				rec.last().Answers = append(rec.last().Answers, Answer{rep.FileName, "unmatched", rep.From, x12.Unclear, o.Codes, o.Errors, "This reply could belong to more than one sending of the claim."})
			}
			continue
		}
		for _, a := range found {
			a.Answers = append(a.Answers, Answer{rep.FileName, rep.Kind, rep.From, o.Status, o.Codes, o.Errors, o.Message})
		}
	}
}

// find works out which sending a reply is about. It never guesses between two.
func (r *Runner) find(rep *x12.Reply, o x12.Outcome) []*Attempt {
	each := func(match func(*Sheet, *Attempt) bool) (out []*Attempt) {
		for _, rec := range r.Store.Claims {
			for _, a := range rec.Attempts {
				if s := r.Store.Files[a.FileName]; s != nil && match(s, a) {
					out = append(out, a)
				}
			}
		}
		return
	}
	trim := func(s string) string { return strings.TrimLeft(s, "0") }
	switch {
	case o.InterchangeControl != "":
		return each(func(s *Sheet, _ *Attempt) bool { return s.Control == o.InterchangeControl })
	case o.GroupControl != "":
		return each(func(s *Sheet, a *Attempt) bool {
			return trim(s.Control) == trim(o.GroupControl) && (o.SetControl == "" || a.SetControl == o.SetControl)
		})
	case o.ClaimID == "":
		return each(func(_ *Sheet, a *Attempt) bool { return o.BatchRef != "" && a.BatchRef == o.BatchRef })
	}
	rec := r.Store.Claims[o.ClaimID]
	if rec == nil {
		return nil
	}
	known := false
	for _, a := range rec.Attempts {
		if o.BatchRef != "" && a.BatchRef == o.BatchRef {
			return []*Attempt{a}
		}
	}
	for name, s := range r.Store.Files {
		if rep.FileID != "" && s.FileID == rep.FileID {
			known = true
			for _, a := range rec.Attempts {
				if a.FileName == name {
					return []*Attempt{a}
				}
			}
		}
	}
	if known || len(rec.Attempts) != 1 {
		return nil
	}
	return rec.Attempts
}

// settle turns the answers on each claim into one status. It gives the same
// result whatever order the files arrived in.
func (r *Runner) settle() {
	for _, rec := range r.Store.Claims {
		if len(rec.Attempts) == 0 || len(rec.last().Answers) == 0 && len(rec.Attempts) == 1 {
			continue
		}
		before := rec.Status
		for _, old := range rec.Attempts[:len(rec.Attempts)-1] {
			for _, a := range old.Answers {
				if a.Status == x12.Accepted && (a.From == x12.FromPayer) {
					rec.stop("The payer accepted an earlier sending of this claim after we corrected and sent it again. Check that it is not paid twice.", "duplicates")
				}
			}
		}
		if rec.Status == NeedsPerson && before != NeedsPerson {
			continue
		}
		if len(rec.last().Answers) == 0 {
			continue
		}
		status, why, src := judge(rec.last())
		if status == NeedsPerson {
			rec.stop(why, src)
		} else {
			rec.Status, rec.Reason, rec.Sources = status, "", nil
			if status == WasRejected {
				rec.Reason, rec.Sources = why, engine.Src(src)
			}
		}
		if rec.Status != before && !(before == NeedsPerson && status == WasRejected) {
			r.Store.note(r.now(), rec.ClaimID, "now "+rec.Status)
		}
	}
}

func judge(a *Attempt) (status, why, source string) {
	type side struct{ yes, no, unclear, unclearText, coded bool }
	sides := map[string]*side{x12.FromClearinghouse: {}, x12.FromPayer: {}}
	received, refusal := false, ""
	for _, n := range a.Answers {
		s := sides[n.From]
		if s == nil {
			s = sides[x12.FromPayer]
		}
		text := n.Kind == "file_summary" || n.Kind == "edi_status"
		if !text && n.Kind != "999" && n.Kind != "TA1" {
			s.coded = true
		}
		switch n.Status {
		case x12.Accepted:
			s.yes = true
		case x12.Rejected:
			s.no = true
			if refusal == "" || !text {
				refusal = n.Message
			}
		case x12.Received:
			received = true
		default:
			if text {
				s.unclearText = true
			} else {
				s.unclear = true
			}
		}
	}
	c, p := sides[x12.FromClearinghouse], sides[x12.FromPayer]
	const src = "status-codes"
	switch {
	case c.unclear || p.unclear || (c.unclearText && !c.coded) || (p.unclearText && !p.coded):
		return NeedsPerson, "A reply about this claim could not be understood. Read the reply file.", src
	case (c.yes && c.no) || (p.yes && p.no) || (c.no && p.yes):
		return NeedsPerson, "Two replies disagree about whether this claim was accepted.", src
	case p.no:
		return WasRejected, "The payer refused the claim before processing it. " + refusal, src
	case c.no:
		return WasRejected, "The clearinghouse refused the claim. " + refusal, src
	case p.yes:
		return PayerTook, "", src
	case c.yes:
		return ClearingTook, "", src
	case received:
		return Received, "", src
	}
	return NeedsPerson, "The replies about this claim say nothing usable.", src
}

// OverdueAfter is how long to wait before pointing at a silent claim.
const OverdueAfter = 24 * time.Hour

// Summary is the short list a person reads first.
type Summary struct {
	Counts      map[string]int `json:"counts"`
	NeedsPerson []Waiting      `json:"needs_person"`
	NoAnswerYet []Waiting      `json:"no_answer_yet"`
}

// Waiting is one claim that needs somebody.
type Waiting struct {
	AgencyID string          `json:"agency_id"`
	TripID   string          `json:"trip_id"`
	ClaimID  string          `json:"claim_id"`
	Reason   string          `json:"reason"`
	Sources  []engine.Source `json:"sources"`
}

// Summary counts the claims and lists the ones that need a person.
func (r *Runner) Summary() *Summary {
	s := &Summary{Counts: map[string]int{}, NeedsPerson: []Waiting{}, NoAnswerYet: []Waiting{}}
	ids := []string{}
	for id := range r.Store.Claims {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		c := r.Store.Claims[id]
		s.Counts[c.Status]++
		if c.Status == NeedsPerson {
			s.NeedsPerson = append(s.NeedsPerson, Waiting{c.AgencyID, c.TripID, id, c.Reason, c.Sources})
		}
		if c.Status == Sent || c.Status == Received || c.Status == ClearingTook {
			if at, err := time.Parse(time.RFC3339, c.last().SentAt); err == nil && r.now().Sub(at) > OverdueAfter {
				why := map[string]string{Sent: "No reply at all since it was sent.", Received: "The format passed, but the clearinghouse has not said whether it took the claim.", ClearingTook: "The clearinghouse passed it on. The payer has not answered, and some payers never do."}[c.Status]
				s.NoAnswerYet = append(s.NoAnswerYet, Waiting{c.AgencyID, c.TripID, id, why, engine.Src("office-ally")})
			}
		}
	}
	return s
}
