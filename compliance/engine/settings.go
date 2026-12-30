package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Settings are the house choices a manager may change. Every one stands in for
// something no official page settles, so each is on the unverified list.
type Settings struct {
	SampleSize        int `json:"sample_size"`          // claims to review each month for each agency
	SampleErrorPct    int `json:"sample_error_percent"` // share of money in error that needs a wider look
	PatternSD         int `json:"pattern_standard_deviations"`
	PatternPoints     int `json:"pattern_smallest_change_percent"`
	PatternMinTrips   int `json:"pattern_least_trips"`
	PatternMinMonths  int `json:"pattern_least_months"`
	RemindDays        int `json:"remind_days"`              // how long before a deadline "today" lists it as near
	InvestigationDays int `json:"investigation_quiet_days"` // warn when an investigation has had no step for this long
}

func defaultSettings() Settings {
	return Settings{SampleSize: 30, SampleErrorPct: 5, PatternSD: 3, PatternPoints: 10, PatternMinTrips: 20, PatternMinMonths: 3, RemindDays: 14, InvestigationDays: 30}
}

type SettingsIn struct {
	Signer
	Settings *Settings `json:"settings,omitempty"` // leave out to read them
}

// Settings reads the house choices, or lets a manager change all of them.
func (b *Book) Settings(in SettingsIn) (Settings, error) {
	return do(b, func() (Settings, error) {
		if in.Settings == nil {
			return b.s.settings, nil
		}
		s := *in.Settings
		if min(s.SampleSize, s.SampleErrorPct, s.PatternSD, s.PatternPoints, s.PatternMinTrips, s.PatternMinMonths, s.RemindDays, s.InvestigationDays) < 1 || s.PatternMinMonths < 2 || s.SampleErrorPct > 100 {
			return Settings{}, errors.New("give every setting, each 1 or more, with at least 2 months for patterns and no percent over 100")
		}
		who, err := b.sign(in.Signer, mayManage)
		if err != nil {
			return Settings{}, err
		}
		b.write(who, "settings_changed", ids{}, s)
		return s, nil
	})
}

// Staff is one person or company the agency pays. The full record is kept in a
// stored file; the log names only the file.
type Staff struct {
	AgencyID     string        `json:"agency_id"`
	StaffID      string        `json:"staff_id"`
	LastName     string        `json:"last_name,omitempty"`
	FirstName    string        `json:"first_name,omitempty"`
	ChartName    string        `json:"chart_name,omitempty"` // how charts write the name, such as "J. Okafor"
	OtherNames   []OtherName   `json:"other_names,omitempty"`
	BusinessName string        `json:"business_name,omitempty"`
	BirthDate    Date          `json:"birth_date,omitempty"`
	NPI          string        `json:"npi,omitempty"`
	Certificates []Certificate `json:"certificates,omitempty"`
}

// samePerson says whether a search done for one record still answers for the other.
func (s *Staff) samePerson(t *Staff) bool {
	return s.LastName == t.LastName && s.FirstName == t.FirstName && s.BirthDate == t.BirthDate && s.NPI == t.NPI && s.BusinessName == t.BusinessName && slices.Equal(s.OtherNames, t.OtherNames)
}

type OtherName struct {
	LastName  string `json:"last_name"`
	FirstName string `json:"first_name"`
}

type Certificate struct {
	Level  string `json:"level"` // emt, aemt or paramedic
	Number string `json:"number"`
	State  string `json:"state"`
	From   Date   `json:"valid_from,omitempty"`
	To     Date   `json:"valid_to,omitempty"`
}

type StaffIn struct {
	AgencyID string  `json:"agency_id"`
	Staff    []Staff `json:"staff"`
}

type StaffOut struct {
	AgencyID string `json:"agency_id"`
	Staff    int    `json:"staff"`
}

type staffLoaded struct {
	File  string `json:"file"`
	Count int    `json:"count"`
}

func init() {
	readers["settings_changed"] = reads(func(b *Book, _ Entry, s *Settings) { b.s.settings = *s })
	readers["person_set"] = reads(func(b *Book, _ Entry, p *Person) { b.s.people[p.PersonID] = p })
	for _, a := range []string{"approval_asked", "approval_replaced", "approval_given", "approval_rejected"} {
		readers[a] = reads(func(b *Book, _ Entry, a *Approval) {
			if b.s.approvals[a.ApprovalID] == nil {
				b.s.count["AP"]++
			}
			b.s.approvals[a.ApprovalID] = a
		})
	}
	readers["staff_loaded"] = func(b *Book, e Entry) error {
		var in staffLoaded
		var list []Staff
		if err := jsonInto(e.Data, &in); err != nil {
			return err
		}
		if err := b.fetch(in.File, &list); err != nil {
			return fmt.Errorf("the staff list it names: %w", err)
		}
		before := map[string]*Staff{}
		for k, s := range b.s.staff {
			if k.agency == e.AgencyID {
				before[k.claim] = s
				delete(b.s.staff, k)
			}
		}
		names := map[string]*Staff{}
		for i := range list {
			s := &list[i]
			if old := before[s.StaffID]; old != nil && !old.samePerson(s) {
				delete(b.s.screens, claimKey{e.AgencyID, s.StaffID}) // the old search was for someone else
			}
			b.s.staff[claimKey{e.AgencyID, s.StaffID}] = s
			for _, n := range []string{s.ChartName, s.FirstName + " " + s.LastName, s.LastName + ", " + s.FirstName} {
				if plain(n) != "" {
					names[key(n)] = s
				}
			}
		}
		b.s.staffLoaded[e.AgencyID], b.s.staffByName[e.AgencyID] = true, names
		return nil
	}
}

// StaffLoad replaces an agency's whole staff and vendor list.
func (b *Book) StaffLoad(in StaffIn) (StaffOut, error) {
	return do(b, func() (StaffOut, error) {
		if blank(in.AgencyID) || len(in.Staff) == 0 {
			return StaffOut{}, errors.New("give an agency_id and at least one staff member")
		}
		seen, names := map[string]bool{}, map[string]string{}
		for i := range in.Staff {
			s := &in.Staff[i]
			s.AgencyID = in.AgencyID
			switch {
			case blank(s.StaffID) || seen[s.StaffID]:
				return StaffOut{}, fmt.Errorf("staff_id %q is missing or given twice", s.StaffID)
			case blank(s.BusinessName) && (blank(s.LastName) || blank(s.FirstName)):
				return StaffOut{}, fmt.Errorf("staff %s needs a first and last name, or a business_name", s.StaffID)
			}
			for _, n := range []string{s.ChartName, s.FirstName + " " + s.LastName} {
				k := plain(n)
				if other, taken := names[k]; taken && k != "" && other != s.StaffID {
					return StaffOut{}, fmt.Errorf("%s and %s would both be written %q in a chart. Give each a different chart_name", other, s.StaffID, n)
				}
				names[k] = s.StaffID
			}
			for _, c := range s.Certificates {
				if crewRank[c.Level] == 0 {
					return StaffOut{}, fmt.Errorf("staff %s has certificate level %q. Use emt, aemt or paramedic", s.StaffID, c.Level)
				}
			}
			seen[s.StaffID] = true
		}
		slices.SortFunc(in.Staff, func(a, c Staff) int { return strings.Compare(a.StaffID, c.StaffID) })
		file, err := b.store(in.Staff)
		if err != nil {
			return StaffOut{}, err
		}
		b.write(software, "staff_loaded", ids{agency: in.AgencyID}, staffLoaded{file, len(in.Staff)})
		return StaffOut{in.AgencyID, len(in.Staff)}, nil
	})
}
