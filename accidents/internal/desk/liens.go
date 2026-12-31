package desk

import (
	"context"
	"strings"

	"loadedmile/accidents/internal/pays"
)

// Notice is what our lien paper says. The law names each of these.
type Notice struct {
	Patient        string `json:"patient"`
	PatientAddress string `json:"patient_address"`
	AccidentDate   string `json:"accident_date"`
	Provider       string `json:"provider"`
	Address        string `json:"provider_address"`
	Liable         string `json:"liable"` // only if known
	County         string `json:"county"`
}

// Lien is one lien and how far it got.
type Lien struct {
	ID, CaseID    string
	Notice        []byte
	County        string
	SignedName    string
	SignedOn      string
	FiledOn       string
	Instrument    string
	ClerkToldUs   string
	PatientTold   string
	ToldHow       string
	EndWhy        string
	EndSignedName string
	EndSignedOn   string
	EndedOn       string
	Dropped       string
	DroppedWhy    string
}

const lienColumns = `lien_id, case_id, notice, county, signed_name, coalesce(signed_on::text,''), coalesce(filed_on::text,''), instrument, coalesce(clerk_told_us::text,''),
	coalesce(patient_told::text,''), told_how, end_why, end_signed_name, coalesce(end_signed_on::text,''), coalesce(ended_on::text,''), coalesce(dropped_at::text,''), dropped_why`

func (t *Tx) liveLien(cid string) (*Lien, error) {
	l, err := rowsOf[Lien](t, "SELECT "+lienColumns+" FROM liens WHERE agency_id=$1 AND case_id=$2 AND ended_on IS NULL AND dropped_at IS NULL", t.Agency.ID, cid)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return &l[0], nil
}

// PatientBy is the last day to tell the patient about a lien the clerk has recorded.
func (l *Lien) PatientBy() string {
	if l.ClerkToldUs == "" || l.PatientTold != "" {
		return ""
	}
	return pays.BusinessDays(l.ClerkToldUs, 5)
}

// syncLien drafts a lien when the law gives one, drops a draft when it no longer does, and says why one that stands has to end.
func (t *Tx) syncLien(c *caseRow, l *Lien, v *pays.LienView, a *pays.Accident, rides []*ride, open int64) (endWhy string, err error) {
	id := t.Agency.ID
	if !v.Allowed && len(v.Ask) == 0 && (a.SettledOn == "" || open == 0) {
		if endWhy = join(v.Why); endWhy == "" || open == 0 && len(rides) > 0 && a.Fault == "other" {
			endWhy = "Nothing is owed any more."
		}
	}
	if v.Allowed && (l == nil || l.SignedOn == "") {
		n := Notice{AccidentDate: a.Date, Provider: t.Agency.Name, Address: t.Agency.Address, Liable: a.OtherName, County: v.County}
		for _, r := range rides {
			if r.Patient != "" {
				n.Patient = r.Patient
			}
			if r.Address != "" {
				n.PatientAddress = r.Address
			}
		}
		if l == nil {
			var no bool
			if _, err := t.one("SELECT EXISTS (SELECT 1 FROM liens WHERE agency_id=$1 AND case_id=$2 AND dropped_by<>'')", []any{id, c.CaseID}, &no); err != nil || no {
				return "", err // a person did not want one
			}
			return "", t.exec("INSERT INTO liens (agency_id, lien_id, case_id, notice, county, made_at) VALUES ($1,$2,$3,$4,$5,$6)", id, newID("lien"), c.CaseID, mustJSON(n), v.County, t.Now)
		}
		return "", t.exec("UPDATE liens SET notice=$3, county=$4 WHERE agency_id=$1 AND lien_id=$2 AND notice IS DISTINCT FROM $3::jsonb", id, l.ID, mustJSON(n), v.County)
	}
	if l == nil {
		return "", nil
	}
	if l.SignedOn == "" {
		if endWhy == "" { // something is missing again, such as the time of the accident
			endWhy = "Something we need to know is missing."
		}
		return "", t.exec("UPDATE liens SET dropped_at=$3, dropped_why=$4 WHERE agency_id=$1 AND lien_id=$2", id, l.ID, t.Now, endWhy)
	}
	// The clerk's answer starts the clock for the patient's notice.
	if l.ClerkToldUs != "" && l.PatientTold == "" {
		if t.Agency.LienOnForm {
			for _, r := range rides {
				if r.SignedForm {
					l.PatientTold = l.ClerkToldUs
					return endWhy, t.exec("UPDATE liens SET patient_told=clerk_told_us, told_how='signed form' WHERE agency_id=$1 AND lien_id=$2", id, l.ID)
				}
			}
		}
		var n Notice
		if err := unjson(l.Notice, &n); err != nil {
			return "", err
		}
		if n.PatientAddress != "" {
			return endWhy, t.letter("lienpatient-"+l.ID, c.CaseID, "lien_patient "+l.ID, 1, n.Patient, n.PatientAddress, map[string]any{"notice": n, "recorded_on": l.FiledOn, "instrument": l.Instrument, "mail_by": l.PatientBy()})
		}
	}
	return endWhy, nil
}

func (t *Tx) lien(lid string) (*Lien, string, error) {
	var patient string
	if ok, err := t.one("SELECT c.patient_id FROM liens l JOIN cases c USING (agency_id, case_id) WHERE l.agency_id=$1 AND l.lien_id=$2", []any{t.Agency.ID, lid}, &patient); err != nil || !ok {
		if err == nil {
			err = ErrNotFound
		}
		return nil, "", err
	}
	if err := t.lock(patient); err != nil {
		return nil, "", err
	}
	l, err := rowsOf[Lien](t, "SELECT "+lienColumns+" FROM liens WHERE agency_id=$1 AND lien_id=$2", t.Agency.ID, lid)
	if err != nil {
		return nil, "", err
	}
	return &l[0], patient, nil
}

// onLien runs one step of a lien and then works the case out again.
func (s *Service) onLien(ctx context.Context, w *Who, agency, need, lid, what string, f func(*Tx, *Lien) (any, error)) error {
	if err := w.can(agency, need); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		l, patient, err := t.lien(lid)
		if err != nil {
			return err
		}
		if l.EndedOn != "" || l.Dropped != "" {
			return clash("lien_closed", "This lien is closed already.")
		}
		detail, err := f(t, l)
		if err != nil {
			return err
		}
		if err := t.log(w.Name, what, lid, detail); err != nil {
			return err
		}
		return t.settle(patient)
	})
}

// SignLien signs our notice to the county clerk. From here on the words cannot change.
func (s *Service) SignLien(ctx context.Context, w *Who, agency, lid string) error {
	return s.onLien(ctx, w, agency, Approve, lid, "signed a lien notice", func(t *Tx, l *Lien) (any, error) {
		if l.SignedOn != "" {
			return nil, clash("signed_already", "%s signed it on %s.", l.SignedName, l.SignedOn)
		}
		var n Notice
		if err := unjson(l.Notice, &n); err != nil {
			return nil, err
		}
		if n.Patient == "" || n.PatientAddress == "" {
			return nil, clash("notice_incomplete", "The law wants the patient's name and address on the notice, and one is missing.")
		}
		return n, t.exec("UPDATE liens SET signed_by=$3, signed_name=$4, signed_on=$5 WHERE agency_id=$1 AND lien_id=$2", agency, lid, w.ID, w.Name, t.Today)
	})
}

// DropLien stops a lien that was never sent to the clerk.
func (s *Service) DropLien(ctx context.Context, w *Who, agency, lid, why string) error {
	if err := reason(why); err != nil {
		return err
	}
	return s.onLien(ctx, w, agency, Work, lid, "dropped a lien", func(t *Tx, l *Lien) (any, error) {
		if l.FiledOn != "" {
			return nil, clash("lien_filed", "The clerk has recorded it. End it instead.")
		}
		return map[string]string{"why": why}, t.exec("UPDATE liens SET dropped_at=$3, dropped_why=$4, dropped_by=$5 WHERE agency_id=$1 AND lien_id=$2", agency, lid, t.Now, why, w.Name)
	})
}

// RecordLien writes down what the clerk told us: the day it was recorded, its number, and when we heard.
func (s *Service) RecordLien(ctx context.Context, w *Who, agency, lid, filed, instrument, heard string) error {
	if !goodDay(filed) || !goodDay(heard) || heard < filed || strings.TrimSpace(instrument) == "" || !short(100, instrument) {
		return bad("bad_record", "Give the day the clerk recorded it, the clerk's number, and the day you heard, which cannot be earlier.")
	}
	return s.onLien(ctx, w, agency, Work, lid, "wrote down the clerk's record of a lien", func(t *Tx, l *Lien) (any, error) {
		switch {
		case l.SignedOn == "":
			return nil, clash("not_signed", "Nobody has signed this notice.")
		case l.FiledOn != "":
			return nil, clash("filed_already", "The clerk's number %s is already here.", l.Instrument)
		case filed < l.SignedOn || heard > t.Today:
			return nil, bad("bad_record", "The clerk cannot have recorded it before it was signed on %s, and you cannot hear of it later than today.", l.SignedOn)
		}
		return map[string]string{"recorded_on": filed, "instrument": instrument}, t.exec("UPDATE liens SET filed_on=$3, instrument=$4, clerk_told_us=$5 WHERE agency_id=$1 AND lien_id=$2", agency, lid, filed, strings.TrimSpace(instrument), heard)
	})
}

// ToldPatient writes down the day the patient's notice was mailed.
func (s *Service) ToldPatient(ctx context.Context, w *Who, agency, lid, on string) error {
	if !goodDay(on) {
		return bad("bad_date", "Give the day it was mailed.")
	}
	return s.onLien(ctx, w, agency, Work, lid, "mailed the patient's notice of a lien", func(t *Tx, l *Lien) (any, error) {
		if l.FiledOn == "" || on < l.FiledOn || on > t.Today {
			return nil, bad("bad_date", "The notice goes out after the clerk recorded the lien, and not later than today.")
		}
		if l.PatientTold != "" {
			return nil, clash("told_already", "The patient was told on %s.", l.PatientTold)
		}
		return map[string]string{"on": on}, t.exec("UPDATE liens SET patient_told=$3, told_how='letter' WHERE agency_id=$1 AND lien_id=$2", agency, lid, on)
	})
}

// EndLien signs the paper that ends a lien. Without a reason of the program's own, the person gives one.
func (s *Service) EndLien(ctx context.Context, w *Who, agency, lid, why string) error {
	return s.onLien(ctx, w, agency, Approve, lid, "signed the end of a lien", func(t *Tx, l *Lien) (any, error) {
		if l.FiledOn == "" {
			return nil, clash("not_filed", "The clerk has not recorded this lien, so there is nothing to end.")
		}
		if l.EndSignedOn != "" {
			return nil, clash("end_signed", "%s signed its end on %s.", l.EndSignedName, l.EndSignedOn)
		}
		var now []byte
		if _, err := t.one("SELECT lien FROM cases WHERE agency_id=$1 AND case_id=$2", []any{agency, l.CaseID}, &now); err != nil {
			return nil, err
		}
		n := LienNow{}
		if err := unjson(now, &n); err != nil {
			return nil, err
		}
		if n.EndWhy == "" {
			if err := reason(why); err != nil {
				return nil, err
			}
			n.EndWhy = why
		}
		return map[string]string{"why": n.EndWhy}, t.exec("UPDATE liens SET end_why=$3, end_signed_by=$4, end_signed_name=$5, end_signed_on=$6 WHERE agency_id=$1 AND lien_id=$2", agency, lid, n.EndWhy, w.ID, w.Name, t.Today)
	})
}

// LienEnded writes down the day the clerk recorded the end.
func (s *Service) LienEnded(ctx context.Context, w *Who, agency, lid, on string) error {
	return s.onLien(ctx, w, agency, Work, lid, "wrote down that a lien ended", func(t *Tx, l *Lien) (any, error) {
		if l.EndSignedOn == "" || !goodDay(on) || on < l.EndSignedOn || on > t.Today {
			return nil, bad("bad_date", "The end is signed first and recorded after that, not later than today.")
		}
		return map[string]string{"on": on}, t.exec("UPDATE liens SET ended_on=$3 WHERE agency_id=$1 AND lien_id=$2", agency, lid, on)
	})
}

func reason(why string) error {
	if n := len(strings.TrimSpace(why)); n < 5 || n > 500 || strings.Contains(why, "\x00") {
		return bad("no_reason", "Say why, in 5 to 500 letters.")
	}
	return nil
}
