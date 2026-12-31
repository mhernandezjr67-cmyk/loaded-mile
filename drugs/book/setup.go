// Package book keeps the log of controlled drugs: every record as it came, what it says about each container, and what a
// person must look at.
package book

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"loadedmile/drugs/vial"
)

// Setup is what a person enters once.
type Setup struct {
	MadeUp   bool     `json:"made_up_data"`
	Charting string   `json:"charting_url"` // charts, to hold every dose against. May stay empty
	Agencies []Agency `json:"agencies"`

	User, PIN string // charting's billing sign-in, from the environment
}

type Agency struct {
	AgencyID   string   `json:"agency_id"`
	ChartingID string   `json:"charting_id"` // empty: the same
	Name       string   `json:"name"`
	TimeZone   string   `json:"time_zone"`
	CountEvery int      `json:"count_every_hours"`
	Places     []Place  `json:"places"`
	People     []Person `json:"people"`
	Items      []Item   `json:"items"`
	Orders     []Order  `json:"standing_orders"`

	zone *time.Location
}

// Place is where drugs may lie.
type Place struct {
	PlaceID   string `json:"place_id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"` // registered, station or vehicle
	Base      string `json:"base"` // station: its registered place. vehicle: where it is parked
	Address   string `json:"address"`
	DEA       string `json:"dea_number"`         // registered places
	DEAUntil  string `json:"registration_until"` //
	DEATold   string `json:"dea_told_on"`        // stations: the day the DEA was told about it
	Suspended bool   `json:"closed"`             // nothing goes there any more
}

type Person struct {
	PersonID string `json:"person_id"` // the user_id in charting
	AccessID string `json:"access_user_id"`
	Name     string `json:"name"`
	Title    string `json:"title"`
	Gives    bool   `json:"may_give"`
	Until    string `json:"until"` // the last day here
}

type Item struct {
	ItemID   string `json:"item_id"`
	Name     string `json:"name"`
	Form     string `json:"form"` // such as 50 mcg/mL, 2 mL vial
	Schedule string `json:"schedule"`
	Holds    string `json:"holds"`
	Unit     string `json:"unit"`   // mcg or mg
	RxNorm   string `json:"rxnorm"` // the code of the drug in a chart

	holds int64
}

// Order lets the crew give a drug without asking a doctor first.
type Order struct {
	ItemID string `json:"item_id"`
	By     string `json:"by"`
	From   string `json:"from"`
	Until  string `json:"until"`
}

var idText = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$`)

// Parse reads and checks a setup.
func Parse(raw []byte) (*Setup, error) {
	s := &Setup{}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(s); err != nil {
		return nil, fmt.Errorf("setup: %w", err)
	}
	if !s.MadeUp {
		return nil, fmt.Errorf(`setup: "made_up_data" must be true. This program has no live mode`)
	}
	if s.Charting != "" {
		if err := local(s.Charting); err != nil {
			return nil, fmt.Errorf("setup: charting_url: %w", err)
		}
	}
	seen := map[string]bool{}
	for i := range s.Agencies {
		a := &s.Agencies[i]
		bad := func(format string, v ...any) error {
			return fmt.Errorf("setup: agency %s: %s", a.AgencyID, fmt.Sprintf(format, v...))
		}
		if !idText.MatchString(a.AgencyID) || seen[a.AgencyID] {
			return nil, fmt.Errorf("setup: agency_id %q is empty, has odd letters or is there twice", a.AgencyID)
		}
		seen[a.AgencyID] = true
		if a.ChartingID == "" {
			a.ChartingID = a.AgencyID
		}
		if a.TimeZone == "" {
			a.TimeZone = "America/Chicago"
		}
		var err error
		if a.zone, err = time.LoadLocation(a.TimeZone); err != nil {
			return nil, bad("%s", err)
		}
		if a.CountEvery == 0 {
			a.CountEvery = 24
		}
		ids := map[string]string{}
		use := func(id, what string) error {
			if !idText.MatchString(id) || ids[what+strings.ToUpper(id)] != "" {
				return bad("the %s number %q is empty, has odd letters or is there twice", what, id)
			}
			ids[what+strings.ToUpper(id)] = id
			return nil
		}
		days := []string{}
		for _, p := range a.Places {
			if err := use(p.PlaceID, "place"); err != nil {
				return nil, err
			}
			days = append(days, p.DEAUntil, p.DEATold)
			base := a.place(p.Base)
			switch p.Kind {
			case "registered":
				if !DEANumber(p.DEA) {
					return nil, bad("%s has no right DEA number", p.PlaceID)
				}
				if p.Address == "" {
					return nil, bad("%s needs its address", p.PlaceID)
				}
			case "station":
				if base == nil || base.Kind != "registered" || p.Address == "" {
					return nil, bad("station %s needs an address and a registered place as its base", p.PlaceID)
				}
			case "vehicle":
				if base == nil || base.Kind == "vehicle" {
					return nil, bad("vehicle %s needs a registered place or a station as its base", p.PlaceID)
				}
			default:
				return nil, bad("the kind of %s is registered, station or vehicle", p.PlaceID)
			}
		}
		for _, p := range a.People {
			if err := use(p.PersonID, "person"); err != nil {
				return nil, err
			}
			if p.Name == "" || p.Title == "" {
				return nil, bad("%s needs a name and a title: the DEA's records ask for both", p.PersonID)
			}
			days = append(days, p.Until)
		}
		for j := range a.Items {
			x := &a.Items[j]
			if err := use(x.ItemID, "item"); err != nil {
				return nil, err
			}
			if x.holds, err = vial.ReadAmount(x.Holds); err != nil || x.holds == 0 {
				return nil, bad("%s: holds is the amount in one container, such as 100", x.ItemID)
			}
			if x.Unit != "mcg" && x.Unit != "mg" {
				return nil, bad("%s: the unit is mcg or mg", x.ItemID)
			}
			if x.Name == "" || x.Form == "" || !slices.Contains([]string{"II", "III", "IV", "V"}, x.Schedule) {
				return nil, bad("%s needs a name, a form such as 50 mcg/mL and a schedule from II to V", x.ItemID)
			}
		}
		for _, o := range a.Orders {
			if a.item(o.ItemID) == nil || o.By == "" || o.From == "" {
				return nil, bad("a standing order needs an item, the doctor's name and its first day")
			}
			days = append(days, o.From, o.Until)
		}
		for _, d := range days {
			if _, err := time.Parse(time.DateOnly, d); d != "" && err != nil {
				return nil, bad("%q is not a date", d)
			}
		}
	}
	return s, nil
}

// DEANumber says whether a DEA number can be right: two letters, or a letter and a 9, six digits and one that checks them.
func DEANumber(s string) bool {
	s = strings.ToUpper(s)
	if len(s) != 9 || s[0] < 'A' || s[0] > 'Z' || (s[1] < 'A' || s[1] > 'Z') && s[1] != '9' {
		return false
	}
	n := 0
	for i, c := range s[2:] {
		if c < '0' || c > '9' {
			return false
		}
		switch i {
		case 0, 2, 4:
			n += int(c - '0')
		case 1, 3, 5:
			n += 2 * int(c-'0')
		}
	}
	return n%10 == int(s[8]-'0')
}

func local(u string) error {
	p, err := url.Parse(u)
	if err != nil || p.Host == "" {
		return fmt.Errorf("that is not an address")
	}
	h := p.Hostname()
	if ip := net.ParseIP(h); h == "localhost" || ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("%s is not on this computer. Only test systems on this computer can be used", h)
}

func Load(path string) (*Setup, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

func find[T any](list []T, is func(*T) bool) *T {
	for i := range list {
		if is(&list[i]) {
			return &list[i]
		}
	}
	return nil
}

func (s *Setup) agency(id string) *Agency {
	return find(s.Agencies, func(a *Agency) bool { return a.AgencyID == id })
}
func (a *Agency) place(id string) *Place {
	return find(a.Places, func(p *Place) bool { return p.PlaceID == id })
}
func (a *Agency) person(id string) *Person {
	return find(a.People, func(p *Person) bool { return p.PersonID == id })
}
func (a *Agency) item(id string) *Item {
	return find(a.Items, func(x *Item) bool { return x.ItemID == id })
}

// station is the station a place belongs to: itself, or the one where the vehicle is parked.
func (a *Agency) station(p *Place) *Place {
	if p != nil && p.Kind == "vehicle" {
		p = a.place(p.Base)
	}
	if p != nil && p.Kind == "station" {
		return p
	}
	return nil
}

// registered is the registered place that answers for a place.
func (a *Agency) registered(p *Place) *Place {
	for range 3 {
		if p == nil || p.Kind == "registered" {
			return p
		}
		p = a.place(p.Base)
	}
	return nil
}

func (a *Agency) name(id string) string {
	if p := a.person(id); p != nil {
		return p.Name
	}
	return id
}

func (a *Agency) placeName(id string) string {
	if p := a.place(id); p != nil && p.Name != "" {
		return p.Name
	}
	return id
}

// ordered is the doctor whose standing order covers a drug on a day, or empty.
func (a *Agency) ordered(rxnorm, item, day string) string {
	for _, o := range a.Orders {
		x := a.item(o.ItemID)
		if (o.ItemID == item || rxnorm != "" && x.RxNorm == rxnorm) && o.From <= day && (o.Until == "" || day <= o.Until) {
			return o.By
		}
	}
	return ""
}
