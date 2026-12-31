package flow

import (
	"errors"
	"fmt"
	"slices"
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

	// FirstClaims is how many claims of an agency go to a payer before it has accepted
	// one. Zero sends everything at once.
	FirstClaims int

	index *sendings
}

// sendings finds attempts by what replies call them, so that reading a reply
// does not look through every claim ever sent.
type sendings struct {
	of               *Store
	byFile, byBatch  map[string][]*Attempt
	byMember, byTrip map[string][]*Record // as each claim stands now
}

func (r *Runner) sent() *sendings {
	if r.index == nil || r.index.of != r.Store {
		r.index = &sendings{r.Store, map[string][]*Attempt{}, map[string][]*Attempt{}, map[string][]*Record{}, map[string][]*Record{}}
		for _, rec := range r.Store.Claims {
			if len(rec.Attempts) > 0 {
				c := rec.last().Claim
				key := engine.MemberKey(c.Payer.MemberID)
				r.index.byMember[key] = append(r.index.byMember[key], rec)
				for _, id := range c.TripIDs() {
					r.index.byTrip[rec.AgencyID+"\x00"+id] = append(r.index.byTrip[rec.AgencyID+"\x00"+id], rec)
				}
			}
			for _, a := range rec.Attempts {
				r.index.byFile[a.FileName] = append(r.index.byFile[a.FileName], a)
				if a.BatchRef != "" {
					r.index.byBatch[a.BatchRef] = append(r.index.byBatch[a.BatchRef], a)
				}
			}
		}
	}
	return r.index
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
	var sent []engine.PriorClaim
	if len(b.Trips) <= 10 { // the usual case when correcting: no need to list every claim
		sent = history(r.about(b.Trips))
	} else {
		sent = r.Store.History()
	}
	for _, h := range sent {
		if h.ClaimID != except {
			c.History = append(c.History, h)
		}
	}
	return c.Check()
}

// about finds the claims that the rules look at for a few trips: everything under the
// patient's numbers, and the trips' own claims, whose number may have changed since.
func (r *Runner) about(trips []engine.Trip) []*Record {
	index, seen, out := r.sent(), map[*Record]bool{}, []*Record{}
	add := func(list []*Record) {
		for _, rec := range list {
			if !seen[rec] {
				seen[rec] = true
				out = append(out, rec)
			}
		}
	}
	for i := range trips {
		t := &trips[i]
		add(index.byTrip[t.AgencyID+"\x00"+t.TripID])
		for _, p := range t.Payers {
			add(index.byMember[engine.MemberKey(p.MemberID)])
			if p.Eligibility != nil {
				add(index.byMember[engine.MemberKey(p.Eligibility.MemberID)])
			}
		}
	}
	return out
}

// SendResult is what Send reports.
type SendResult struct {
	Report *engine.Report `json:"report"`
	Files  []*x12.Output  `json:"files"`

	HeldBack []HeldBack `json:"held_back,omitempty"` // ready, and waiting for the first claims to a payer
}

// Send checks a batch and sends every claim that is ready. Claims that were
// already sent are left alone, so running it twice does no harm.
func (r *Runner) Send(b *engine.Batch) (*SendResult, error) {
	r.index = nil
	rep := r.check(b, "")
	res := &SendResult{Report: rep, Files: []*x12.Output{}}
	ready := []outgoing{}
	for i := range rep.Results {
		if c := rep.Results[i].Claim; c != nil {
			ready = append(ready, outgoing{claim: c})
		}
	}
	ready, res.HeldBack = r.firstOnes(ready)
	err := r.dispatch(ready, res)
	return res, err
}

type outgoing struct {
	claim   *engine.Claim
	changes []Change
	why     string

	correction, approvedBy string
	was                    string // the claim it takes over from, when the payer changed
}

func (r *Runner) dispatch(all []outgoing, res *SendResult) error {
	defer func() { r.index = nil }() // what was sent is not what it was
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
	// A hospital's claims are another kind of file.
	sort.SliceStable(good, func(i, j int) bool { return good[i].claim.Institutional == nil && good[j].claim.Institutional != nil })
	for len(good) > 0 {
		n := min(len(good), x12.MaxClaims)
		for i := range n {
			if (good[i].claim.Institutional == nil) != (good[0].claim.Institutional == nil) {
				n = i
				break
			}
		}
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
		if len(c.Trips) > 0 {
			rec.TripIDs = c.TripIDs()
		}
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
	out.Name = oa.ClaimFileName(r.Sender.ID, out.Control, r.Test, out.Institutional)
	at := r.now().UTC().Format(time.RFC3339)
	sheet := &Sheet{Control: out.Control}
	r.Store.Files[out.Name] = sheet
	for i, o := range batch {
		rec := r.record(o.claim)
		rec.Attempts = append(rec.Attempts, &Attempt{FileName: out.Name, SetControl: out.Claims[i].SetControl, BatchRef: out.Claims[i].BatchRef, SentAt: at, Changes: o.changes, Why: o.why, Correction: o.correction, ApprovedBy: o.approvedBy, Answers: []Answer{}, Claim: o.claim})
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
			undone := rec.last()
			rec.Attempts = rec.Attempts[:len(rec.Attempts)-1]
			if len(rec.Attempts) == 0 {
				delete(r.Store.Claims, id) // nothing arrived, so the next Send starts fresh
			} else if status, _, _ := judge(rec.last()); undone.Correction != "" || undone.Why == neverCame {
				// The claim stands where it stood. A person asks again.
				if len(rec.last().Answers) == 0 {
					status = Sent
				}
				rec.Status, rec.Reason, rec.Sources = status, "", nil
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
//
// The state is saved once after all the replies are read, not after each one.
// Replies stay in the mailbox, so a run that dies before the save reads the same
// files again and ends in the same place. dispatch always saves, and does so
// before the first byte of a correction leaves.
func (r *Runner) Poll(b *engine.Batch) (*PollResult, error) {
	r.index = nil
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
		if r.finished(f) {
			continue
		}
		_, again := r.Store.Replies[f.Name]
		body, err := r.Box.Get(f)
		if err != nil {
			res.Problems = append(res.Problems, fmt.Sprintf("%s could not be downloaded: %v", f.Name, err))
			continue
		}
		rep, err := x12.Read(f.Name, body)
		if err != nil {
			res.Problems = append(res.Problems, err.Error()+". It is read again if it changes")
			r.Store.Replies[f.Name] = "unreadable: " + err.Error()
			r.mayGrow(f)
			r.Store.note(r.now(), "", "could not read "+f.Name)
			continue
		}
		if r.early(rep) {
			age := r.waited(rep.FileName)
			if age < earlyFor || r.told(rep) && age < earlyLimit {
				continue // it stays in the box, and the next poll looks again
			}
			if !r.told(rep) {
				r.apply(rep, res) // a person hears of it, and it may still be explained later
				res.Replies = append(res.Replies, rep)
				continue
			}
			delete(r.Store.Early, f.Name)
			r.Store.Replies[f.Name] = "never explained"
			continue
		}
		if again {
			r.forget(rep)
		}
		if delete(r.Store.Sizes, f.Name); !whole(rep) {
			r.mayGrow(f)
		}
		if _, waited := r.Store.Early[f.Name]; waited {
			delete(r.Store.Early, f.Name)
			r.forget(rep)
		}
		r.apply(rep, res)
		r.Store.Replies[f.Name] = "read as " + rep.Kind
		res.Replies = append(res.Replies, rep)
	}
	r.settle()
	sent := &SendResult{}
	err = r.dispatch(r.corrections(b), sent)
	res.Resent = append(res.Resent, sent.Files...)
	res.Summary = r.Summary()
	return res, err
}

// whole says whether a reply shows by itself that nothing of it is missing. An X12
// file counts its own parts. A text report has no end mark, and what came while the
// clearinghouse was still writing it looks like a shorter report.
func whole(rep *x12.Reply) bool {
	return rep.Kind != "unknown" && rep.Kind != "file_summary" && rep.Kind != "edi_status"
}

func (r *Runner) mayGrow(f oa.Remote) {
	if r.Store.Sizes == nil {
		r.Store.Sizes = map[string]int64{}
	}
	r.Store.Sizes[f.Name] = f.Size
}

// finished says whether a reply needs no more reading. One that may have been cut
// short is read again when it has another size.
func (r *Runner) finished(f oa.Remote) bool {
	did, done := r.Store.Replies[f.Name]
	if size, kept := r.Store.Sizes[f.Name]; kept {
		return size == f.Size
	}
	return done && !strings.HasPrefix(did, "unreadable") // an older state did not keep sizes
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
				rec.last().Answers = append(rec.last().Answers, Answer{Reply: rep.FileName, Kind: "unmatched", From: rep.From, Status: x12.Unclear, Codes: o.Codes, Errors: o.Errors, Message: "This reply could belong to more than one sending of the claim."})
			}
			continue
		}
		for _, a := range found {
			a.Answers = append(a.Answers, answer(rep, o))
		}
	}
}

// answer is what is kept of a reply. The words themselves are kept only where they
// prove something, so that the state stays small.
func answer(rep *x12.Reply, o x12.Outcome) Answer {
	a := Answer{Reply: rep.FileName, Kind: rep.Kind, From: rep.From, Status: o.Status, Codes: o.Codes, Errors: o.Errors, Message: o.Message, PayerNumber: o.PayerClaimNumber}
	if rep.Kind == "277CA" || rep.Kind == "edi_status" {
		a.By, a.AsReceived = o.By, strings.ToValidUTF8(o.AsReceived, "?")
	}
	if d := engine.Date(o.On); d.Valid() { // a payer can write anything, and the state takes only real days
		a.On = d
	}
	return a
}

// earlyFor is how long a reply may wait for the one that ties its file number to a
// file of ours before a person hears of it. If the 999 comes after that, up to
// earlyLimit, the reply is still put where it belongs.
const (
	earlyFor   = 72 * time.Hour
	earlyLimit = 30 * 24 * time.Hour
)

const notUnderstood = "A reply about this claim could not be understood. Read the reply file."

// waited is how long a reply has been waiting. The first time starts the clock.
func (r *Runner) waited(name string) time.Duration {
	since, err := time.Parse(time.RFC3339, r.Store.Early[name])
	if err != nil {
		if r.Store.Early == nil {
			r.Store.Early = map[string]string{}
		}
		r.Store.Early[name] = r.now().UTC().Format(time.RFC3339)
		return 0
	}
	return r.now().Sub(since)
}

// told says whether a waiting reply is already on its claims as one nobody could place.
func (r *Runner) told(rep *x12.Reply) bool {
	for _, o := range rep.Outcomes {
		if rec := r.Store.Claims[o.ClaimID]; rec != nil {
			for _, a := range rec.Attempts {
				for _, n := range a.Answers {
					if n.Reply == rep.FileName {
						return true
					}
				}
			}
		}
	}
	return false
}

// forget takes a reply off its claims, so that it can be put where it belongs.
func (r *Runner) forget(rep *x12.Reply) {
	for _, o := range rep.Outcomes {
		rec := r.Store.Claims[o.ClaimID]
		if rec == nil {
			continue
		}
		for _, a := range rec.Attempts {
			a.Answers = slices.DeleteFunc(a.Answers, func(n Answer) bool { return n.Reply == rep.FileName })
		}
		if rec.Status == NeedsPerson && rec.Reason == notUnderstood && len(rec.last().Answers) == 0 {
			rec.Status, rec.Reason, rec.Sources = Sent, "", nil
		}
	}
}

// early says whether a reply came before the one that explains it. A claim that was
// sent more than once needs to know which sending is meant, and the 999 says it.
func (r *Runner) early(rep *x12.Reply) bool {
	if rep.FileID == "" {
		return false
	}
	for _, s := range r.Store.Files {
		if s != nil && s.FileID == rep.FileID {
			return false
		}
	}
	waits := false
	for _, o := range rep.Outcomes {
		rec := r.Store.Claims[o.ClaimID]
		if rec == nil || len(rec.Attempts) < 2 || len(r.find(rep, o)) > 0 {
			continue
		}
		for _, a := range rec.Attempts {
			waits = waits || r.Store.Files[a.FileName] != nil && r.Store.Files[a.FileName].FileID == ""
		}
	}
	return waits
}

// find works out which sending a reply is about. It never guesses between two.
func (r *Runner) find(rep *x12.Reply, o x12.Outcome) []*Attempt {
	trim := func(s string) string { return strings.TrimLeft(s, "0") }
	each := func(ours func(*Sheet) bool, match func(*Attempt) bool) (out []*Attempt) {
		for name, s := range r.Store.Files {
			if s == nil || !ours(s) {
				continue
			}
			for _, a := range r.sent().byFile[name] {
				if match(a) {
					out = append(out, a)
				}
			}
		}
		return
	}
	switch {
	case o.InterchangeControl != "":
		return each(func(s *Sheet) bool { return s.Control == o.InterchangeControl }, func(*Attempt) bool { return true })
	case o.GroupControl != "":
		return each(func(s *Sheet) bool { return trim(s.Control) == trim(o.GroupControl) }, func(a *Attempt) bool { return o.SetControl == "" || a.SetControl == o.SetControl })
	case o.ClaimID == "":
		out := []*Attempt{}
		for _, a := range r.sent().byBatch[o.BatchRef] {
			if o.BatchRef != "" && r.Store.Files[a.FileName] != nil {
				out = append(out, a)
			}
		}
		return out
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
	if known || len(rec.Attempts) != 1 || rec.Status == Mailed {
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
		now := rec.round()
		for _, old := range now[:len(now)-1] {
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
		return NeedsPerson, notUnderstood, src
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
	Alike       []Refusal      `json:"refused_alike,omitempty"` // of those that need a person, groups with one cause
}

// Waiting is one claim that needs somebody.
type Waiting struct {
	AgencyID string          `json:"agency_id"`
	TripID   string          `json:"trip_id"`
	TripIDs  []string        `json:"trip_ids,omitempty"`
	ClaimID  string          `json:"claim_id"`
	Reason   string          `json:"reason"`
	Sources  []engine.Source `json:"sources"`

	FileBy      engine.Date `json:"file_by,omitempty"`
	Hurry       bool        `json:"hurry,omitempty"` // no more than 14 days are left, and the day has not passed
	ChargeCents int64       `json:"charge_cents"`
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
			s.NeedsPerson = append(s.NeedsPerson, r.waiting(c, c.Reason, c.Sources))
		}
		if c.Status == Sent || c.Status == Received || c.Status == ClearingTook {
			if at, err := time.Parse(time.RFC3339, c.last().SentAt); err == nil && r.now().Sub(at) > OverdueAfter {
				why := map[string]string{Sent: "No reply at all since it was sent.", Received: "The format passed, but the clearinghouse has not said whether it took the claim.", ClearingTook: "The clearinghouse passed it on. The payer has not answered, and some payers never do."}[c.Status]
				s.NoAnswerYet = append(s.NoAnswerYet, r.waiting(c, why, engine.Src("office-ally")))
			}
		}
	}
	s.Alike = r.refusals(ids)
	// The least time first, and then the most money.
	for _, l := range [][]Waiting{s.NeedsPerson, s.NoAnswerYet} {
		sort.SliceStable(l, func(i, j int) bool {
			a, b := l[i], l[j]
			if a.Hurry != b.Hurry {
				return a.Hurry
			}
			if a.Hurry && a.FileBy != b.FileBy {
				return a.FileBy.Before(b.FileBy)
			}
			return a.ChargeCents > b.ChargeCents
		})
	}
	return s
}

// lastDays is how close to the filing deadline a waiting claim goes to the top, while
// one that got lost can still go again.
const lastDays = 14

func (r *Runner) hurry(c *Record) bool {
	last, today := c.last().Claim.FilingDeadline, engine.Date(r.now().Format("2006-01-02"))
	return last != "" && !last.Before(today) && engine.Days(today, last) <= lastDays
}

func (r *Runner) waiting(c *Record, why string, src []engine.Source) Waiting {
	claim := c.last().Claim
	return Waiting{c.AgencyID, c.TripID, c.TripIDs, c.ClaimID, why, src, claim.FilingDeadline, r.hurry(c), claim.TotalCents}
}
