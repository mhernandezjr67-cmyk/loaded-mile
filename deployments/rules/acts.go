package rules

import (
	"fmt"
	"slices"
	"strings"
)

// Did is one thing a person tapped on the phone. The same OpID counts once, so a phone that
// found a signal again may send everything it is not sure of.
type Did struct {
	OpID string `json:"op_id"`
	Do   string `json:"do"` // start, stop, note, check, sleep, meals, sign, unsign, fix, drop
	At   string `json:"at"` // the moment on the phone, local time
	Day  string `json:"day"`
	Unit string `json:"unit_id"`
	Text string `json:"text"`
	OK   bool   `json:"ok"`
	Room string `json:"room"`
	Of   string `json:"of"` // sign: what the person saw
	ID   string `json:"id"` // fix, drop: which one
	From string `json:"from"`
	To   string `json:"to"`
	Yes  bool   `json:"yes"`
}

// Do changes a diary. now is local time. It says false when this was already done.
func (d *Diary) Do(x Did, m *Mission, p *Person, by, now string) (bool, error) {
	if !ids.MatchString(x.OpID) {
		return false, Refused("op_id is missing")
	}
	if slices.Contains(d.Seen, x.OpID) {
		return false, nil
	}
	if err := words(2000, x.Text, x.Room, x.Unit, x.ID, x.Of); err != nil {
		return false, err
	}
	when := func(s string) error {
		if !isMoment(s) {
			return Refused("the time is missing")
		}
		if s > now[:14]+"59" { // a phone's clock may be a little ahead
			return Refused("that time has not come yet")
		}
		return nil
	}
	if x.Unit != "" && m.unit(x.Unit) == nil {
		return false, Refused("there is no vehicle " + x.Unit + " on this mission")
	}
	signed := func(day string) error {
		for _, s := range d.Signed {
			if s.Day == day {
				return Refused(Short(day) + " is signed. Take the signature back first")
			}
		}
		return nil
	}
	free := func(from, to, but string) error { // the times of one person never overlap
		for _, s := range d.Spans {
			if s.ID == but {
				continue
			}
			if (to == "" || s.From < to) && (s.To == "" || from < s.To) {
				return Refused(fmt.Sprintf("that is within the time from %s", strings.Replace(s.From, "T", " ", 1)))
			}
		}
		return nil
	}
	switch x.Do {
	case "start":
		if err := when(x.At); err != nil {
			return false, err
		}
		if n := len(d.Spans); n > 0 && slices.ContainsFunc(d.Spans, func(s Span) bool { return s.To == "" }) {
			// Another vehicle from now on.
			i := slices.IndexFunc(d.Spans, func(s Span) bool { return s.To == "" })
			if x.At < d.Spans[i].From {
				return false, Refused("that is before the time began")
			}
			if d.Spans[i].To = x.At; x.At == d.Spans[i].From { // the wrong vehicle, put right at once
				d.Spans = slices.Delete(d.Spans, i, i+1)
			}
		}
		if err := free(x.At, "", ""); err != nil {
			return false, err
		}
		d.Spans = append(d.Spans, Span{ID: x.OpID, From: x.At, Unit: x.Unit})
	case "stop":
		if err := when(x.At); err != nil {
			return false, err
		}
		i := slices.IndexFunc(d.Spans, func(s Span) bool { return s.To == "" })
		if i < 0 {
			return false, Refused("no time is running")
		}
		if x.At < d.Spans[i].From {
			return false, Refused("that is before the time began")
		}
		if d.Spans[i].To = x.At; x.At == d.Spans[i].From { // started by mistake
			d.Spans = slices.Delete(d.Spans, i, i+1)
		}
	case "fix": // a time that was forgotten or wrong, with both ends
		if err := when(x.From); err != nil {
			return false, err
		}
		if x.To != "" {
			if err := when(x.To); err != nil {
				return false, err
			}
			if x.To <= x.From {
				return false, Refused("it ends before it begins")
			}
		}
		if x.From < p.From[:10] {
			return false, Refused("that is before the call")
		}
		if err := free(x.From, x.To, x.ID); err != nil {
			return false, err
		}
		if x.ID == "" {
			d.Spans = append(d.Spans, Span{ID: x.OpID, From: x.From, To: x.To, Unit: x.Unit})
			break
		}
		i := slices.IndexFunc(d.Spans, func(s Span) bool { return s.ID == x.ID })
		if i < 0 {
			return false, Refused("that time is not there any more")
		}
		d.Spans[i] = Span{ID: x.ID, From: x.From, To: x.To, Unit: x.Unit}
	case "drop":
		n := len(d.Spans) + len(d.Acts)
		for _, a := range d.Acts {
			if a.ID == x.ID {
				if err := signed(day(a.At)); err != nil {
					return false, err
				}
			}
		}
		d.Spans = slices.DeleteFunc(d.Spans, func(s Span) bool { return s.ID == x.ID })
		d.Acts = slices.DeleteFunc(d.Acts, func(a Act) bool { return a.ID == x.ID })
		if len(d.Spans)+len(d.Acts) == n {
			return false, Refused("that is not there any more")
		}
	case "note":
		if err := when(x.At); err != nil {
			return false, err
		}
		if strings.TrimSpace(x.Text) == "" {
			return false, Refused("write what happened")
		}
		if err := signed(day(x.At)); err != nil {
			return false, err
		}
		d.Acts = append(d.Acts, Act{ID: x.OpID, At: x.At, What: strings.TrimSpace(x.Text)})
	case "check":
		if !isDay(x.Day) || x.Unit == "" {
			return false, Refused("say which vehicle, and the day")
		}
		if !x.OK && strings.TrimSpace(x.Text) == "" {
			return false, Refused("write what is wrong with the vehicle")
		}
		if err := signed(x.Day); err != nil {
			return false, err
		}
		d.Checks = slices.DeleteFunc(d.Checks, func(c Check) bool { return c.Day == x.Day && c.Unit == x.Unit })
		d.Checks = append(d.Checks, Check{Day: x.Day, Unit: x.Unit, OK: x.OK, Note: strings.TrimSpace(x.Text)})
	case "sleep":
		if !isDay(x.Day) {
			return false, Refused("say which night")
		}
		if err := signed(x.Day); err != nil {
			return false, err
		}
		d.Nights = slices.DeleteFunc(d.Nights, func(n Night) bool { return n.Day == x.Day })
		if x.Text != "" || x.Room != "" {
			d.Nights = append(d.Nights, Night{Day: x.Day, Hotel: strings.TrimSpace(x.Text), Room: strings.TrimSpace(x.Room)})
		}
	case "meals":
		if !isDay(x.Day) {
			return false, Refused("say which day")
		}
		if err := signed(x.Day); err != nil {
			return false, err
		}
		d.Meals = slices.DeleteFunc(d.Meals, func(n Meals) bool { return n.Day == x.Day })
		d.Meals = append(d.Meals, Meals{Day: x.Day, Given: x.Yes})
	case "sign":
		if !isDay(x.Day) || x.Of == "" {
			return false, Refused("say which day, and what it said")
		}
		if x.Day > now[:10] {
			return false, Refused("that day has not come yet")
		}
		if x.Day == now[:10] && (p.Until == "" || day(p.Until) != x.Day) {
			return false, Refused("the day is not over. Sign it tomorrow, or after the way home")
		}
		d.Signed = slices.DeleteFunc(d.Signed, func(s Sign) bool { return s.Day == x.Day })
		d.Signed = append(d.Signed, Sign{Day: x.Day, By: by, At: now, Of: x.Of})
	case "unsign":
		n := len(d.Signed)
		d.Signed = slices.DeleteFunc(d.Signed, func(s Sign) bool { return s.Day == x.Day })
		if len(d.Signed) == n {
			return false, Refused("that day is not signed")
		}
	default:
		return false, Refused("there is no such thing to do")
	}
	d.Seen = append(d.Seen, x.OpID)
	return true, nil
}
