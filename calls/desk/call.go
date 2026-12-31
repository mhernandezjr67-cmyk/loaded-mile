package desk

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Choice is one answer to pick from.
type Choice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func has(list []Choice, id string) bool {
	return slices.ContainsFunc(list, func(x Choice) bool { return x.ID == id })
}

// Reasons why people call. The page counts them, so that the most common one can be put right at its root.
var Reasons = []Choice{
	{"why", "Why this bill"}, {"amount", "Amount is wrong"}, {"insurance", "Gives an insurance"}, {"paid", "Paid already"},
	{"plan", "Pay in parts"}, {"help", "Cannot pay"}, {"not_me", "Not their ride"}, {"address", "New address or phone"}, {"copy", "Copy or receipt"},
	{"records", "Medical record"}, {"claim", "State of a claim"}, {"died", "Patient died"}, {"complaint", "Complaint"}, {"other", "Something else"},
}

// Outcomes of a call.
var Outcomes = []Choice{
	{"done", "Settled on this call"}, {"back", "We call back"}, {"handed", "Handed to somebody else here"}, {"they", "They send or do something first"}, {"voicemail", "Left a message"}, {"nobody", "Nobody answered"}, {"ended", "The call broke off"},
}

// Message is all that may be left on a machine. Anybody in the house can hear it.
const Message = "This is %s, calling for %s. Please call us back at %s. Thank you."

// Ending is how a call ended.
type Ending struct {
	Reasons []string `json:"reasons"`
	Note    string   `json:"note"`
	Outcome string   `json:"outcome"`
	Back    *Back    `json:"back"`
}

// Back is a call that was promised.
type Back struct {
	On    string `json:"on"`    // the day
	Until string `json:"until"` // the latest hour, such as 15:30, or empty for any time that day
	Phone string `json:"phone"`
	Name  string `json:"name"`
	About string `json:"about"`
}

// Tidy checks the end of a call. today is the day at the billing office.
func (e *Ending) Tidy(caller Caller, out bool, today string) error {
	e.Note = strings.TrimSpace(e.Note)
	if len([]rune(e.Note)) > 4000 {
		return no("note", "This note is too long. Write what somebody has to know tomorrow.")
	}
	if !has(Outcomes, e.Outcome) {
		return no("outcome", "Say how the call ended.")
	}
	if !out && (e.Outcome == "voicemail" || e.Outcome == "nobody") {
		return no("outcome", "They called us, so this cannot be how it ended.")
	}
	for _, r := range e.Reasons {
		if !has(Reasons, r) {
			return no("reasons", "There is no reason called %s.", r)
		}
	}
	reached := e.Outcome != "voicemail" && e.Outcome != "nobody" && e.Outcome != "ended"
	if reached && len(e.Reasons) == 0 {
		return no("reasons", "Tick what the call was about.")
	}
	if (e.Outcome == "handed" || e.Outcome == "they") && e.Note == "" {
		return no("note", "Write who has it now, and what comes next.")
	}
	if e.Outcome == "back" && e.Back == nil {
		return no("back", "Say when you call back, and at which number.")
	}
	if e.Outcome != "back" && e.Back != nil {
		return no("back", "A call back goes with \"We call back\".")
	}
	if e.Back != nil {
		if e.Back.Phone == "" {
			e.Back.Phone = caller.Phone
		}
		if e.Back.Name == "" {
			e.Back.Name = caller.Name
		}
		return e.Back.Tidy(today)
	}
	return nil
}

// Tidy checks a promise.
func (b *Back) Tidy(today string) error {
	b.Name, b.About, b.Phone = short(b.Name), short(b.About), strings.TrimSpace(b.Phone)
	c := Caller{Kind: "patient", Phone: b.Phone}
	if b.Phone == "" {
		return no("phone", "Write the number to call back.")
	}
	if err := c.Tidy(); err != nil {
		return err
	}
	b.Phone = c.Phone
	on, err := time.Parse(time.DateOnly, b.On)
	now, err2 := time.Parse(time.DateOnly, today)
	switch {
	case err != nil || err2 != nil:
		return no("on", "Choose the day of the call back.")
	case on.Before(now):
		return no("on", "That day is over.")
	case on.After(now.AddDate(0, 3, 0)):
		return no("on", "That is more than three months away. Nobody waits that long for a call.")
	}
	if b.Until != "" {
		if _, err := time.Parse("15:04", b.Until); err != nil {
			return no("until", "Write the time like 15:30.")
		}
	}
	return nil
}

// Late says whether a promise is broken by now. now is the time at the billing office.
func (b *Back) Late(now time.Time) bool {
	until := b.Until
	if until == "" {
		until = "17:00"
	}
	t, err := time.ParseInLocation("2006-01-02 15:04", b.On+" "+until, now.Location())
	return err == nil && now.After(t)
}

// LeaveWord is the message for a machine.
func LeaveWord(you, agency, phone string) string {
	d := phone
	if len(d) == 10 {
		d = d[:3] + "-" + d[3:6] + "-" + d[6:]
	}
	return fmt.Sprintf(Message, you, agency, d)
}
