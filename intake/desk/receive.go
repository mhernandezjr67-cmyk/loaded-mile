package desk

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"loadedmile/claims/engine"
	"loadedmile/intake/care"
	"loadedmile/intake/nemsis"
)

// MaxFile is the largest file taken in, and the most one zip may unpack to.
const MaxFile = 64 << 20

// Incoming is one file as it came.
type Incoming struct {
	Channel string // web_service, upload or folder
	Sender  string
	Name    string
	Agency  string   // the agency it is said to be for, or ""
	Allowed []string // the agencies this sender may send for; nil is every one
	Body    []byte
}

// Receipt says what became of a file, report by report.
type Receipt struct {
	FileID   string          `json:"file_id"`
	Handle   int64           `json:"handle,omitempty"`
	AgencyID string          `json:"agency_id,omitempty"`
	Name     string          `json:"name"`
	Kind     string          `json:"kind,omitempty"`
	Software string          `json:"software,omitempty"`
	Taken    bool            `json:"taken"` // something in it was new
	Reason   string          `json:"reason,omitempty"`
	Code     string          `json:"code"` // ok, repeated, broken, refused, no_agency, not_allowed
	Faults   []nemsis.Fault  `json:"faults"`
	Reports  []ReportReceipt `json:"reports"`
	People   int             `json:"people,omitempty"`
	Places   int             `json:"places,omitempty"`
}

// ReportReceipt is what became of one report.
type ReportReceipt struct {
	Number    string         `json:"report_number"`
	UUID      string         `json:"uuid,omitempty"`
	Result    string         `json:"result"` // new, corrected, repeated or refused
	Version   int            `json:"version,omitempty"`
	TripID    string         `json:"trip_id,omitempty"`
	Status    string         `json:"status,omitempty"`
	Questions int            `json:"questions,omitempty"`
	Faults    []nemsis.Fault `json:"faults,omitempty"`
}

// Files opens a zip into its files. Anything else is one file.
func Files(name string, body []byte) (map[string][]byte, error) {
	if !bytes.HasPrefix(body, []byte("PK\x03\x04")) {
		return map[string][]byte{name: body}, nil
	}
	z, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, bad("bad_zip", "The zip file is broken.")
	}
	out, total := map[string][]byte{}, int64(0)
	for _, f := range z.File {
		if f.FileInfo().IsDir() || strings.HasPrefix(path.Base(f.Name), ".") || strings.HasPrefix(f.Name, "__MACOSX/") {
			continue
		}
		if len(out) == 10_000 {
			return nil, bad("bad_zip", "The zip file holds more than 10,000 files.")
		}
		r, err := f.Open()
		if err != nil {
			return nil, bad("bad_zip", "%s in the zip file can not be opened.", f.Name)
		}
		b, err := io.ReadAll(io.LimitReader(r, MaxFile-total+1))
		r.Close() //nolint:errcheck // only read
		if err != nil {
			return nil, bad("bad_zip", "%s in the zip file is broken.", f.Name)
		}
		if total += int64(len(b)); total > MaxFile {
			return nil, Problem{413, "too_large", "The zip file unpacks to more than 64 MB."}
		}
		out[f.Name] = b
	}
	return out, nil
}

// Receive takes in one NEMSIS file. Each report in it stands by itself: a bad one
// is refused and the others are taken.
func (d *Desk) Receive(ctx context.Context, in Incoming) (*Receipt, error) {
	r := &Receipt{FileID: newID("f-"), Name: in.Name, Faults: []nemsis.Fault{}, Reports: []ReportReceipt{}}
	if len(in.Body) > MaxFile {
		return nil, Problem{413, "too_large", "The file is larger than 64 MB."}
	}
	in.Body = nemsis.Blank(in.Body)
	f, faults, err := nemsis.Read(in.Body)
	if err != nil {
		r.Code, r.Reason = "broken", err.Error()
		return r, nil
	}
	if len(faults) > 0 {
		r.Code, r.Reason, r.Faults = "broken", "The file can not be used.", faults
		return r, nil
	}
	r.Kind, r.Software = f.Kind, f.Software
	agency, err := d.whose(ctx, in, f)
	if err != nil {
		var p Problem
		if errors.As(err, &p) {
			r.Code, r.Reason = p.Code, p.Text
			return r, nil
		}
		return nil, err
	}
	r.AgencyID = agency
	return r, d.change(ctx, agency, func(j *job) error {
		who := "file " + r.FileID
		if err := j.tx.QueryRow(ctx, `INSERT INTO intake.file (file_id, agency_id, at, channel, sender, name, kind, software, version, size, body, result)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'{}') RETURNING number`,
			r.FileID, agency, j.now, in.Channel, in.Sender, in.Name, f.Kind, f.Software, f.Version, len(in.Body), pack(in.Body)).Scan(&r.Handle); err != nil {
			return err
		}
		r.Code = "ok"
		if f.Kind == "DEMDataSet" {
			if err := j.lists(f, r, who); err != nil {
				return err
			}
		} else {
			good, news := 0, 0
			for _, rep := range f.Reports {
				one, err := j.report(rep, r.FileID, who)
				if err != nil {
					return fmt.Errorf("report %s: %w", rep.Number, err)
				}
				r.Reports = append(r.Reports, *one)
				if one.Result != "refused" {
					good++
				}
				if one.Result == "new" || one.Result == "corrected" {
					news++
				}
			}
			r.Taken = news > 0
			switch {
			case good == 0:
				r.Code, r.Reason = "refused", "No report in the file can be used."
			case news == 0:
				r.Code, r.Reason = "repeated", "Everything in the file is already here."
			}
			// Later reports of a run change what the earlier ones say.
			for i := range r.Reports {
				if o := &r.Reports[i]; o.TripID != "" {
					var asks []care.Question
					if err := j.tx.QueryRow(ctx, "SELECT status, chart->'questions' FROM intake.trip WHERE agency_id = $1 AND trip_id = $2", agency, o.TripID).Scan(&o.Status, &asks); err != nil {
						return err
					}
					o.Questions = len(asks)
				}
			}
		}
		if _, err := j.tx.Exec(ctx, "UPDATE intake.file SET result = $2 WHERE file_id = $1", r.FileID, r); err != nil {
			return err
		}
		return j.log("", in.Sender, "file", map[string]any{"file_id": r.FileID, "name": in.Name, "channel": in.Channel, "code": r.Code, "reports": len(r.Reports)})
	})
}

// whose finds the agency a file belongs to. The number inside the file has to be
// one of the agency's own, so that a file sent under the wrong name is refused.
func (d *Desk) whose(ctx context.Context, in Incoming, f *nemsis.File) (string, error) {
	no := func(code, format string, a ...any) error { return Problem{400, code, fmt.Sprintf(format, a...)} }
	if f.Agency == "" {
		return "", no("no_agency", "The file does not say which agency it is from (dAgency.02).")
	}
	all, err := d.Agencies(ctx)
	if err != nil {
		return "", err
	}
	found := ""
	for _, a := range all {
		if in.Agency != "" && a.AgencyID != in.Agency {
			continue
		}
		if slices.Contains(a.StateNumbers, f.Agency) {
			if found != "" {
				return "", no("no_agency", "Two agencies here have the number %s, in different states. Say which one the file is for.", f.Agency)
			}
			found = a.AgencyID
		}
	}
	if found == "" {
		if in.Agency != "" {
			return "", no("no_agency", "The file is from the agency with the number %s, which is not %s's number.", f.Agency, in.Agency)
		}
		return "", no("no_agency", "No agency here has the number %s.", f.Agency)
	}
	if in.Allowed != nil && !slices.Contains(in.Allowed, found) {
		return "", no("not_allowed", "This sender may not send for that agency.")
	}
	return found, nil
}

// lists reads the agency's own people and places out of a DEMDataSet.
func (j *job) lists(f *nemsis.File, r *Receipt, who string) error {
	var people []care.Person
	var places []care.Place
	for _, a := range f.Agencies {
		for _, g := range a.All("dPersonnel.PersonnelGroup") {
			p := care.Person{Name: strings.TrimSpace(g.Get("dPersonnel.02") + " " + g.Get("dPersonnel.01"))}
			p.Numbers = append(p.Numbers, g.Values("dPersonnel.23")...) // the state license, which is what reports use
			p.Numbers = append(p.Numbers, g.Values("dPersonnel.21")...)
			p.Level = g.Get("dPersonnel.24")
			if p.Level == "" {
				p.Level = g.Get("dPersonnel.38")
			}
			if len(p.Numbers) > 0 && p.Name != "" {
				people = append(people, p)
			}
		}
		for _, t := range a.All("dFacilityGroup") {
			kind := facilityKinds[t.Get("dFacility.01")]
			for _, g := range t.All("dFacility.FacilityGroup") {
				zip := g.Get("dFacility.10")
				city, state := care.CityOf(zip)
				if s := care.StateLetters(g.Get("dFacility.09")); s != "" {
					state = s
				}
				p := care.Place{Codes: g.Values("dFacility.03"), Name: g.Get("dFacility.02"), Kind: kind, Address: engine.Address{Street: g.Get("dFacility.07"), City: city, State: state, Zip: zip}}
				if p.Name != "" {
					places = append(places, p)
				}
			}
		}
	}
	r.People, r.Places, r.Taken = len(people), len(places), true
	if len(people) > 0 {
		if err := j.savePeople(people, who); err != nil {
			return err
		}
	}
	if len(places) > 0 {
		if err := j.savePlaces(places, who, false); err != nil {
			return err
		}
	}
	_, err := j.rejudge("", "status = 'waiting'")
	return err
}

// facilityKinds puts NEMSIS's sorts of places into claims' words. A sort that
// claims has no word for stays empty, and a person is asked when it matters.
var facilityKinds = map[string]string{"1701001": "custodial_facility", "1701003": "physician_office", "1701005": "hospital", "1701007": care.NursingHome, "1701011": "physician_office",
	"1701017": "dialysis_center", "1701019": "diagnostic_site", "1701021": "hospital", "1701035": "skilled_nursing"}

var clean = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,40}$`)

// report stores one report and makes or changes its trip.
func (j *job) report(rep *nemsis.Report, fileID, who string) (*ReportReceipt, error) {
	out := &ReportReceipt{Number: rep.Number, UUID: rep.UUID}
	if len(rep.Faults) > 0 {
		out.Result, out.Faults = "refused", rep.Faults
		return out, nil
	}
	key, version, hash, clash, err := j.known(rep)
	if err != nil {
		return nil, err
	}
	if key != "" && hash == rep.Hash {
		out.Result, out.Version = "repeated", version
		return out, j.tx.QueryRow(j.ctx, "SELECT trip_id FROM intake.trip WHERE agency_id = $1 AND report_key = $2", j.agency, key).Scan(&out.TripID)
	}
	out.Result, out.Version = "corrected", version+1
	if key == "" {
		out.Result, out.Version = "new", 1
		if key = rep.UUID; key == "" {
			key = "number " + rep.Number
		}
	}
	if _, err := j.tx.Exec(j.ctx, "INSERT INTO intake.report VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)", j.agency, key, out.Version, rep.UUID, rep.Number, rep.Hash, fileID, j.now, pack(toJSON(rep.Root))); err != nil {
		return nil, err
	}
	if out.Result == "new" {
		if out.TripID, err = j.tripID(rep, clash); err != nil {
			return nil, err
		}
		if _, err := j.tx.Exec(j.ctx, `INSERT INTO intake.trip (agency_id, trip_id, report_key, version, status, day, run, incident, report, unit, patient, billable, first_at, updated_at, chart)
			VALUES ($1,$2,$3,1,'waiting','','','',$5,'','',false,$4,$4,'{}')`, j.agency, out.TripID, key, j.now, rep.Number); err != nil {
			return nil, err
		}
	} else if err := j.tx.QueryRow(j.ctx, "UPDATE intake.trip SET version = $3, updated_at = $4 WHERE agency_id = $1 AND report_key = $2 RETURNING trip_id", j.agency, key, out.Version, j.now).Scan(&out.TripID); err != nil {
		return nil, err
	}
	if err := j.log(out.TripID, who, "report_"+out.Result, map[string]any{"report_number": rep.Number, "version": out.Version}); err != nil {
		return nil, err
	}
	return out, j.judgeRun(out.TripID)
}

// known finds the report this one is a new version of. The UUID says so. Some
// products make a new UUID for every export, so the same number for the same
// patient and day counts too. clash is true when the number belongs to somebody else.
func (j *job) known(rep *nemsis.Report) (key string, version int, hash string, clash bool, err error) {
	const last = "SELECT report_key, version, hash FROM intake.report WHERE agency_id = $1 AND report_key = $2 ORDER BY version DESC LIMIT 1"
	if rep.UUID != "" {
		err = j.tx.QueryRow(j.ctx, last, j.agency, rep.UUID).Scan(&key, &version, &hash)
		if err == nil || !errors.Is(err, pgx.ErrNoRows) {
			return
		}
		err = j.tx.QueryRow(j.ctx, "SELECT report_key FROM intake.report WHERE agency_id = $1 AND uuid = $2 LIMIT 1", j.agency, rep.UUID).Scan(&key)
		if err == nil {
			err = j.tx.QueryRow(j.ctx, last, j.agency, key).Scan(&key, &version, &hash)
			return
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return
		}
	}
	err = nil
	keys, err := list[string](j.ctx, j.tx, "SELECT DISTINCT report_key FROM intake.report WHERE agency_id = $1 AND number = $2 ORDER BY 1", j.agency, rep.Number)
	if err != nil {
		return "", 0, "", false, err
	}
	for _, k := range keys {
		var body []byte
		var uuid string
		if err = j.tx.QueryRow(j.ctx, "SELECT version, hash, uuid, body FROM intake.report WHERE agency_id = $1 AND report_key = $2 ORDER BY version DESC LIMIT 1", j.agency, k).Scan(&version, &hash, &uuid, &body); err != nil {
			return
		}
		old, e := readNode(body)
		if e != nil {
			return "", 0, "", false, e
		}
		if who(old) == who(rep.Root) || uuid == "" && rep.UUID == "" {
			return k, version, hash, false, nil
		}
		clash = true
	}
	return "", 0, "", clash, nil
}

// who is what makes two reports with one number the same report: the day, and the
// patient or, when neither has a name, nobody.
func who(n *nemsis.Node) string {
	day := ""
	for _, e := range []string{"eTimes.03", "eTimes.05", "eTimes.09", "eTimes.01"} {
		if day = n.Get(e); day != "" {
			break
		}
	}
	return strings.ToLower(day[:min(10, len(day))] + "|" + n.Get("ePatient.02") + "|" + n.Get("ePatient.17"))
}

// tripID gives a new report its trip_id: the one our dispatch gave the run, or one
// made from the report's own number. It never changes afterwards.
func (j *job) tripID(rep *nemsis.Report, clash bool) (string, error) {
	free := func(id string) (bool, error) {
		var n int
		err := j.tx.QueryRow(j.ctx, "SELECT count(*) FROM intake.trip WHERE agency_id = $1 AND trip_id = $2", j.agency, id).Scan(&n)
		return n == 0, err
	}
	s, err := j.settings()
	if err != nil {
		return "", err
	}
	var from []string
	if e := s.Custom["dispatch_trip_id"]; e != "" {
		for _, g := range rep.Root.All("eCustomResults.ResultsGroup") {
			if g.Get("eCustomResults.02") == e {
				from = append(from, g.Get("eCustomResults.01"))
			}
		}
	}
	unit := rep.Root.Get("eResponse.14")
	ids, err := list[string](j.ctx, j.tx, `SELECT trip_id FROM intake.run WHERE agency_id = $1 AND trip_id <> '' AND run = ANY($2) AND (unit = '' OR $3 = '' OR lower(unit) = lower($3)) ORDER BY run_key LIMIT 2`,
		j.agency, []string{rep.Root.Get("eResponse.04"), rep.Root.Get("eResponse.03")}, unit)
	if err != nil {
		return "", err
	}
	if len(ids) == 1 {
		from = append(from, ids[0])
	}
	own := j.agency + "-" + rep.Number
	if !clean.MatchString(rep.Number) {
		own = j.agency + "-" + short(rep.UUID, rep.Number)
	} else if clash {
		own += "-" + short(rep.UUID, rep.Number)
	}
	for _, id := range append(from, own, j.agency+"-"+short(rep.UUID, rep.Number)) {
		if idRE.MatchString(id) {
			if ok, err := free(id); err != nil || ok {
				return id, err
			}
		}
	}
	return newID(j.agency[:min(20, len(j.agency))] + "-"), nil
}
