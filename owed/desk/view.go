package desk

import (
	"fmt"
	"time"

	"loadedmile/owed"
)

// View is an item as it stands today.
type View struct {
	ItemID   string `json:"item_id"`
	AgencyID string `json:"agency_id"`
	ClaimID  string `json:"claim_id"`
	PayerID  string `json:"payer_id"`
	Payer    string `json:"payer_name"`
	About    string `json:"about"`  // money_owed or takeback
	Status   string `json:"status"` // decide, find_out, appeal, send, wait, answer_overdue, settled or closed
	Todo     string `json:"to_do"`
	DueDate  string `json:"due_date,omitempty"`
	Cents    int64  `json:"cents"` // what is at stake

	Letter   string               `json:"-"` // the draft as of today, or the approved letter
	Item     *Item                `json:"-"`
	Result   *owed.Result         `json:"-"`
	Takeback *owed.TakebackResult `json:"-"`
	Approved *Step                `json:"-"`
	Sent     *Step                `json:"-"`
	Answered *Step                `json:"-"`
	Seen     int                  `json:"-"`
}

// answerDays is how long a plan gets before the desk asks after its answer. The
// law sets no day for that; 30 is the time it has for a claim.
const answerDays = 30

func plus(day string, n int) string {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 0, n).Format(time.DateOnly)
}

func (s *Store) view(x *Item) *View {
	today := s.today()
	v := &View{ItemID: x.ItemID, Item: x, Seen: len(x.History), Approved: x.last("approved"), Sent: x.last("sent"), Answered: x.last("answered")}
	set := func(status, todo, due string) { v.Status, v.Todo, v.DueDate = status, todo, due }
	draft, open := "", false
	if t := x.Takeback; t != nil {
		v.About, v.AgencyID, v.ClaimID, v.PayerID, v.Payer, v.Cents = "takeback", t.AgencyID, t.ClaimID, t.PayerID, t.PayerName, t.Cents
		r, err := t.Judge(today)
		if err != nil {
			set("find_out", err.Error(), today)
			return v
		}
		v.Takeback, draft = r, r.Letter
		switch r.Result {
		case "person":
			set("find_out", r.Ask[0].Say, today)
		case "answer_due":
			set("appeal", "Decide: appeal in writing, or arrange how to pay it back. Then enter the day here.", r.AnswerBy)
		case "appeal_open":
			set("wait", "The plan decides on the appeal. Enter its decision here.", "")
		case "plan_may_take", "lawful", "law_does_not_apply":
			set("settled", "Nothing more can be asked for under this law. Close it.", "")
		default:
			open = r.Letter != ""
			if !open {
				set("settled", "Nothing is left to ask for. Close it.", "")
			}
		}
	} else {
		c := x.Case
		v.About, v.AgencyID, v.ClaimID, v.PayerID, v.Payer = "money_owed", c.AgencyID, c.ClaimID, c.PayerID, c.PayerName
		r, err := s.table.Judge(*c, today)
		if err != nil {
			set("find_out", err.Error(), today)
			return v
		}
		v.Result, draft = r, r.Demand
		v.Cents = r.ShortCents
		if r.Penalty != nil {
			v.Cents += r.Penalty.Cents
		}
		switch r.Result {
		case "owed":
			open = true
		case "person":
			set("find_out", r.Ask[0].Say, today)
		default:
			set("settled", "By the books the plan owes nothing on this any more. Close it.", "")
		}
	}
	v.Letter = draft
	less := v.Approved != nil && v.Sent == nil && open && v.Cents < v.Approved.Cents
	if less {
		v.Approved = nil // the plan paid some of it meanwhile, so that letter would ask for too much
	}
	switch {
	case x.last("closed") != nil:
		set("closed", "", "")
	case v.Answered != nil:
		if open {
			set("answer_overdue", "The plan answered, and the books still show money open. Close it, or take it to the Texas Department of Insurance or a lawyer.", v.Answered.Date)
		} else if v.Status != "settled" {
			set("settled", "The plan answered. Close it.", "")
		}
	case v.Sent != nil && open:
		if by := plus(v.Sent.Date, answerDays); today > by && x.Takeback != nil && x.Takeback.Taken == "" {
			set("settled", fmt.Sprintf("No answer for %d days, and nothing was taken. Close it. It opens again when the plan keeps money back.", between(v.Sent.Date, today)), by)
		} else if today > by {
			set("answer_overdue", fmt.Sprintf("No answer for %d days. Ask the plan, or complain to the Texas Department of Insurance.", between(v.Sent.Date, today)), by)
		} else {
			set("wait", "The letter is with the plan.", by)
		}
	case v.Approved != nil && open:
		set("send", "Send the approved letter, and enter how it went.", v.Approved.Date)
	case open:
		due := ""
		if v.Result != nil && v.Result.Penalty != nil {
			due = v.Result.Penalty.NoticeBy
		}
		if less {
			set("decide", "The plan owes less than when the letter was approved. Read the new one and approve it again.", due)
		} else {
			set("decide", "Read the letter. Approve it, or close it and say why.", due)
		}
	}
	if v.Approved != nil {
		v.Letter = v.Approved.Letter // what went out, not what one would write today
	}
	return v
}

func between(a, b string) int {
	x, _ := time.Parse(time.DateOnly, a)
	y, _ := time.Parse(time.DateOnly, b)
	return int(y.Sub(x).Hours() / 24)
}
