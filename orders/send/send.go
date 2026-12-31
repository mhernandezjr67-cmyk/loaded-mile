// Package send carries orders to dispatch and brings back how the rides stand.
package send

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"loadedmile/orders/desk"
	"loadedmile/orders/need"
)

// Dispatch is the part that plans and drives.
type Dispatch struct {
	S      *desk.Service
	URL    string
	Key    string
	places map[string]time.Time // when the places of an agency were read
}

var client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// No is dispatch refusing something in its own words.
type No struct {
	Status        int
	Code, Message string
}

func (n *No) Error() string { return n.Message }

// good says that the same thing sent again would be refused again. A key or a dispatcher can be put right, so those are not.
func good(err error) bool {
	var n *No
	return errors.As(err, &n) && n.Status >= 400 && n.Status < 500 && n.Status != 401 && n.Status != 403 && n.Status != 404 && n.Status != 408 && n.Status != 429
}

func (d *Dispatch) call(ctx context.Context, a *desk.Agency, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	q, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(d.URL, "/")+"/api/agencies/"+url.PathEscape(a.DispatchID)+path, body)
	if err != nil {
		return err
	}
	q.Header.Set("X-User-Id", a.Dispatcher)
	if in != nil {
		q.Header.Set("Content-Type", "application/json")
	}
	if d.Key != "" {
		q.SetBasicAuth("orders", d.Key)
	}
	r, err := client.Do(q)
	if err != nil {
		return errors.New("dispatch does not answer")
	}
	defer r.Body.Close() //nolint:errcheck // it was only read
	b, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	if err != nil {
		return errors.New("dispatch does not answer")
	}
	if r.StatusCode/100 != 2 {
		var e struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		json.Unmarshal(b, &e) //nolint:errcheck // without words there is the number
		if e.Error.Message == "" {
			e.Error.Message = fmt.Sprintf("Dispatch answered %d.", r.StatusCode)
		}
		return &No{r.StatusCode, e.Error.Code, e.Error.Message}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

// Round does everything once, for every agency.
func (d *Dispatch) Round(ctx context.Context) error {
	began := d.S.Clock()
	l, err := d.S.Agencies(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range l {
		if d.URL != "" && a.Dispatcher != "" {
			err := d.agency(ctx, a)
			say := ""
			if err != nil {
				say = err.Error()
				errs = append(errs, fmt.Errorf("%s: %w", a.ID, err))
			}
			errs = append(errs, d.S.SetTrouble(ctx, a.ID, say))
		}
		if _, err := d.S.Chase(ctx, a.ID); err != nil {
			errs = append(errs, err)
		}
	}
	err = errors.Join(errs...)
	if err == nil {
		d.S.Rounded.Store(&began)
	}
	return err
}

func (d *Dispatch) agency(ctx context.Context, a *desk.Agency) error {
	if d.places == nil {
		d.places = map[string]time.Time{}
	}
	if now := time.Now(); now.Sub(d.places[a.ID]) > 10*time.Minute {
		if err := d.setup(ctx, a); err != nil {
			return err
		}
		d.places[a.ID] = now
	}
	due, err := d.S.Due(ctx, a.ID)
	if err != nil {
		return err
	}
	for _, b := range due {
		do := d.book
		if b.Order.State == "cancelling" {
			do = d.cancel
		}
		if err := do(ctx, a, &b); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var p *desk.Problem
			if errors.As(err, &p) {
				continue // it changed in the meantime
			}
			if err := d.S.Failed(ctx, a.ID, b.Order.ID, err.Error(), good(err)); err != nil {
				return err
			}
			if !good(err) {
				return err // the others would only wait for the same. This one stands back in the next round.
			}
		}
	}
	if err := d.watch(ctx, a); err != nil {
		return err
	}
	return d.file(ctx, a)
}

type choice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func (d *Dispatch) setup(ctx context.Context, a *desk.Agency) error {
	var in struct {
		Places []choice `json:"places"`
		Payers []choice `json:"payers"`
	}
	if err := d.call(ctx, a, "GET", "/setup?patients=no", nil, &in); err != nil {
		return err
	}
	var pl []desk.Place
	var py []desk.Payer
	for _, x := range in.Places {
		pl = append(pl, desk.Place(x))
	}
	for _, x := range in.Payers {
		py = append(py, desk.Payer(x))
	}
	return d.S.SetPlaces(ctx, a.ID, pl, py)
}

type trip struct {
	ID        string     `json:"trip_id"`
	Repeat    *string    `json:"repeat_id"`
	Round     *string    `json:"round_id"`
	Leg       string     `json:"leg"`
	Day       string     `json:"service_date"`
	Patient   *string    `json:"patient_id"`
	Caller    string     `json:"caller_name"`
	Pickup    time.Time  `json:"pickup_at"`
	Projected *time.Time `json:"projected_pickup_at"`
	Status    string     `json:"status"`
	Vehicle   *string    `json:"vehicle_name"`
	Done      *time.Time `json:"completed_at"`
}

func (x *trip) ours() desk.Trip {
	s := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	return desk.Trip{ID: x.ID, Leg: x.Leg, Status: x.Status, Vehicle: s(x.Vehicle), Day: x.Day, Pickup: x.Pickup, ETA: x.Projected, Done: x.Done, Patient: s(x.Patient), Repeat: s(x.Repeat), Caller: x.Caller}
}

func (d *Dispatch) billing(ctx context.Context, a *desk.Agency, from, to string) ([]trip, error) {
	var in struct {
		Trips []trip `json:"trips"`
	}
	err := d.call(ctx, a, "GET", "/billing?from="+from+"&to="+to, nil, &in)
	return in.Trips, err
}

func mine(l []trip, number int64) (out []desk.Trip) {
	for _, x := range l {
		if strings.HasPrefix(x.Caller, desk.Marker(number)) {
			out = append(out, x.ours())
		}
	}
	return out
}

// book gives dispatch an order. When an earlier try may have arrived, it looks for that first.
func (d *Dispatch) book(ctx context.Context, a *desk.Agency, b *desk.Booking) error {
	o := &b.Order
	first, known, err := d.S.Sending(ctx, a.ID, o.ID)
	if err != nil {
		return err
	}
	var trips []desk.Trip
	if !first {
		from, to := o.Pickup.AddDate(0, 0, -1).Format(time.DateOnly), o.Pickup.AddDate(0, 0, 2).Format(time.DateOnly)
		l, err := d.billing(ctx, a, from, to)
		if err != nil {
			return err
		}
		trips = mine(l, o.Number)
	}
	if len(trips) == 0 {
		if o.Pickup.Before(d.S.Clock()) {
			return &No{409, "too_late", "The time of the pickup was over before dispatch could be reached."}
		}
		in := map[string]any{"priority": "scheduled", "level": o.Advice.Level, "caller_name": b.Caller, "caller_phone": b.Phone, "origin_id": o.Origin, "destination_id": o.Destination, "pickup_at": o.Pickup, "reason": o.Reason, "why_ambulance": b.Why, "allow_duplicate": false}
		if o.Advice.Vehicle == need.Van {
			in["why_ambulance"] = ""
		}
		if known != "" {
			in["patient_id"] = known
		} else {
			p := map[string]any{"name": b.Patient, "birth_date": b.Born}
			if o.Answers.Weight > 0 {
				p["weight_lb"] = o.Answers.Weight
			}
			in["new_patient"] = p
		}
		if b.Payer != "" {
			in["payer_id"], in["member_id"] = b.Payer, b.Member
		}
		if o.Appointment != nil {
			in["appointment_at"] = o.Appointment
		}
		if o.Return != nil || o.WillCall {
			back := o.Pickup.Add(3 * time.Hour)
			if o.Return != nil {
				back = *o.Return
			}
			in["return"] = map[string]any{"pickup_at": back, "will_call": o.WillCall}
		}
		var out struct {
			Trips []trip `json:"trips"`
		}
		if err := d.call(ctx, a, "POST", "/trips", in, &out); err != nil {
			return err
		}
		for _, x := range out.Trips {
			trips = append(trips, x.ours())
		}
	}
	repeat := ""
	if days := o.Days(); len(days) > 1 {
		i := slices.IndexFunc(trips, func(x desk.Trip) bool { return x.Patient != "" })
		if i < 0 {
			return errors.New("dispatch did not say which patient this is")
		}
		if repeat, err = d.repeat(ctx, a, o, trips[i].Patient, days[1], b.Why); err != nil {
			return err
		}
	}
	return d.S.Booked(ctx, a.ID, o.ID, repeat, trips)
}

// repeat books the second ride and all after it. The first one went by itself, because dispatch
// learns to know a patient only with a ride.
func (d *Dispatch) repeat(ctx context.Context, a *desk.Agency, o *desk.Order, patient, from, why string) (string, error) {
	mark := fmt.Sprintf(" (online order %d)", o.Number)
	var have struct {
		Repeats []struct {
			ID     string `json:"repeat_id"`
			Reason string `json:"reason"`
		} `json:"repeats"`
	}
	if err := d.call(ctx, a, "GET", "/repeats", nil, &have); err != nil {
		return "", err
	}
	for _, r := range have.Repeats {
		if strings.HasSuffix(r.Reason, mark) {
			return r.ID, nil
		}
	}
	in := map[string]any{"patient_id": patient, "origin_id": o.Origin, "destination_id": o.Destination, "level": o.Advice.Level, "weekdays": o.Weekdays, "pickup_local": o.Pickup.Format("15:04"), "appointment_local": o.Appointment.Format("15:04"),
		"reason": o.Reason + mark, "why_ambulance": why, "start_date": from, "end_date": *o.Until}
	if o.Return != nil {
		in["return_local"] = o.Return.Format("15:04")
	}
	var out struct {
		ID string `json:"repeat_id"`
	}
	err := d.call(ctx, a, "POST", "/repeats", in, &out)
	return out.ID, err
}

// cancel takes back what has not begun. A ride that is under way is driven to its end.
func (d *Dispatch) cancel(ctx context.Context, a *desk.Agency, b *desk.Booking) error {
	o := &b.Order
	ids, note := b.Open, ""
	if len(ids) == 0 && o.SentAt != nil { // it may have arrived, and we never heard
		l, err := d.billing(ctx, a, o.Pickup.AddDate(0, 0, -1).Format(time.DateOnly), o.Pickup.AddDate(0, 0, 2).Format(time.DateOnly))
		if err != nil {
			return err
		}
		found := mine(l, o.Number)
		if err := d.S.Booked(ctx, a.ID, o.ID, "", found); err != nil {
			return err
		}
		for _, x := range found {
			if x.Status == "booked" || x.Status == "assigned" {
				ids = append(ids, x.ID)
			}
		}
	}
	repeat := o.RepeatID
	if repeat == "" && len(o.Weekdays) > 0 && o.SentAt != nil {
		var have struct {
			Repeats []struct {
				ID     string `json:"repeat_id"`
				Reason string `json:"reason"`
			} `json:"repeats"`
		}
		if err := d.call(ctx, a, "GET", "/repeats", nil, &have); err != nil {
			return err
		}
		for _, r := range have.Repeats {
			if strings.HasSuffix(r.Reason, fmt.Sprintf(" (online order %d)", o.Number)) {
				repeat = r.ID
			}
		}
		if repeat != "" {
			if err := d.S.Booked(ctx, a.ID, o.ID, repeat, nil); err != nil {
				return err
			}
		}
	}
	if repeat != "" {
		yesterday := d.S.Clock().In(o.Pickup.Location()).AddDate(0, 0, -1).Format(time.DateOnly)
		if err := d.call(ctx, a, "POST", "/repeats/"+url.PathEscape(repeat)+"/end", map[string]any{"date": yesterday, "reason": "Cancelled online by the facility"}, nil); err != nil && !good(err) {
			return err
		}
	}
	for _, id := range ids {
		err := d.call(ctx, a, "POST", "/trips/"+url.PathEscape(id)+"/cancel", map[string]any{"reason": "Cancelled online by the facility", "handed_to": ""}, nil)
		var n *No
		switch {
		case err == nil:
		case errors.As(err, &n) && n.Code == "trip_closed": // the way back goes with the way out, or a repeat ended
		case good(err):
			note = err.Error()
		default:
			return err
		}
	}
	return d.S.Called(ctx, a.ID, o.ID, note)
}

// watch reads how the rides stand. The board of today knows when the ambulance will be there.
func (d *Dispatch) watch(ctx context.Context, a *desk.Agency) error {
	from, to, err := d.S.Range(ctx, a.ID)
	if err != nil || from == "" {
		return err
	}
	l, err := d.billing(ctx, a, from, to)
	if err != nil {
		return err
	}
	var board struct {
		Trips []trip `json:"trips"`
	}
	if err := d.call(ctx, a, "GET", "/board", nil, &board); err != nil {
		return err
	}
	eta := map[string]*time.Time{}
	for _, x := range board.Trips {
		eta[x.ID] = x.Projected
	}
	out := make([]desk.Trip, 0, len(l))
	for _, x := range l {
		if x.Status == "booked" || x.Status == "assigned" || x.Status == "enroute" {
			x.Projected = eta[x.ID]
		} else {
			x.Projected = nil
		}
		out = append(out, x.ours())
	}
	return d.S.Seen(ctx, a.ID, out)
}

// file gives dispatch the signed certifications, so that it stops asking for them.
func (d *Dispatch) file(ctx context.Context, a *desk.Agency) error {
	l, err := d.S.Unfiled(ctx, a.ID)
	if err != nil {
		return err
	}
	var errs []error
	for _, x := range l {
		var out struct {
			ID string `json:"pcs_id"`
		}
		if err := d.call(ctx, a, "POST", "/pcs", map[string]any{"patient_id": x.Patient, "signer_name": x.Name, "signer_role": x.Credential, "signed_date": x.Signed, "expires_date": max(x.Good, x.Signed), "repeat_use": x.Repeat}, &out); err != nil {
			errs = append(errs, fmt.Errorf("a signed certification was not taken: %w", err)) // the next one may be
			continue
		}
		if err := d.S.Filed(ctx, a.ID, x.Statement, out.ID); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}
