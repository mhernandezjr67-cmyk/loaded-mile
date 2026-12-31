package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"loadedmile/world"
)

// handScore is what an agency gets when it asks for all of its data (handback),
// held against what really happened: the files the clearinghouse saw and wrote,
// the money the payers, the patients and the bank moved.
type handScore struct {
	Packages int     `json:"packages"`
	Files    int     `json:"files_in_them"`
	Compared int     `json:"facts_compared"`
	Right    int     `json:"facts_right"`
	Wrong    []Count `json:"wrong"`
}

// seen notes a file that went over the clearinghouse line, so that it can be
// looked for afterwards.
func (j *joined) seen(way, agency, name string, body []byte) {
	if j.passed == nil {
		j.passed = map[string]string{}
	}
	j.passed[fmt.Sprintf("%s|%s|%x", way, agency, sha256.Sum256(body))] = name
}

func (j *joined) handOver(ctx context.Context, repo, dir string, env []string) error {
	j.r.Handed = &handScore{}
	s, wrong := j.r.Handed, newList()
	at := filepath.Join(dir, "handback")
	if err := os.MkdirAll(at, 0o700); err != nil {
		return err
	}
	bin := filepath.Join(at, "handback")
	if out, err := command(filepath.Join(repo, "handback"), nil, "go", "build", "-o", bin, "."); err != nil {
		return fmt.Errorf("the handback part does not build: %s", lastLines(out, 3))
	}
	is := func(what, about string, right bool) {
		if s.Compared++; right {
			s.Right++
		} else {
			wrong.add(what, about)
		}
	}
	for _, id := range j.r.Agencies {
		file := filepath.Join(at, id+".zip")
		if o, err := commandContext(ctx, at, env, bin, "make", "-agency", id, "-out", file); err != nil {
			wrong.add("no package: "+plainReason(lastLines(o, 1)), id)
			continue
		}
		s.Packages++
		z, err := zip.OpenReader(file)
		if err != nil {
			return err
		}
		lists, sums := map[string][]map[string]string{}, map[string]string{}
		codes := map[string]string{} // what opens a patient's bill has no business in a package
		for _, t := range j.trips {
			if c := j.codes[t.TripID][0]; c != "" && t.Agency.AgencyID == id {
				codes[c] = t.TripID
			}
		}
		strange := ""
		for _, f := range z.File {
			if f.FileInfo().IsDir() {
				continue
			}
			r, err := f.Open()
			if err != nil {
				return err
			}
			b, err := io.ReadAll(r)
			if r.Close(); err != nil {
				return err
			}
			s.Files++
			_, name, _ := strings.Cut(f.Name, "/")
			switch {
			case strings.HasPrefix(name, "lists/"):
				if lists[strings.TrimSuffix(filepath.Base(name), ".csv")], err = rowsIn(b); err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
			case strings.HasPrefix(name, "files/sent/"):
				sums[fmt.Sprintf("sent|%s|%x", id, sha256.Sum256(b))] = name
			case strings.HasPrefix(name, "files/received/"):
				sums[fmt.Sprintf("received|%s|%x", id, sha256.Sum256(b))] = name
			case strings.HasPrefix(name, "files/letters/"):
				for _, w := range bytes.FieldsFunc(b, func(r rune) bool { return !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') }) {
					if t := codes[string(w)]; t != "" {
						wrong.add("a code that opens a patient's bill is in a letter", t)
					}
				}
			}
			for _, o := range j.r.Agencies {
				if o != id && strange == "" && bytes.Contains(b, []byte(o+"-"+j.r.From[2:4]+"-")) {
					strange = name + " names a trip of " + o
				}
			}
		}
		z.Close()
		is("something of another agency is in the package", strange, strange == "")
		for sum, name := range j.passed {
			if p := strings.SplitN(sum, "|", 3); p[1] == id {
				is("a file "+p[0]+" is missing", name, sums[sum] != "")
			}
		}
		for sum, name := range sums {
			if !strings.Contains(name, "paper") { // what a clerk typed from a paper notice came another way
				is("a file nobody sent", name, j.passed[sum] != "")
			}
		}

		trips := map[string]map[string]string{}
		for _, r := range lists["trips"] {
			trips[r["trip_number"]] = r
		}
		type both struct {
			trip                     string
			books, payers, own, paid int64
		}
		same, order := map[string]*both{}, []string{}
		for _, t := range j.trips {
			if t.Agency.AgencyID != id {
				continue
			}
			r := trips[t.TripID]
			is("a trip is missing", t.TripID, r != nil)
			if r == nil {
				continue
			}
			delete(trips, t.TripID)
			is("another patient or day", t.TripID+": "+r["patient_last_name"]+", "+r["service_date"], r["service_date"] == t.Date && (t.Kind == world.Cancelled && r["patient_last_name"] == "" || strings.EqualFold(r["patient_last_name"], t.Patient.Last) && r["patient_birth_date"] == t.Patient.Birth)) // the crew of a cancelled call saw nobody
			key := t.Date + "|" + t.Patient.Last + "|" + t.Patient.First + "|" + t.Patient.Birth                                                                                                                                                                                                             // two rides of one day can look the same to a payer
			if same[key] == nil {
				same[key] = &both{trip: t.TripID}
				order = append(order, key)
			}
			x := same[key]
			x.books += centsOf(r["insurance_paid"])
			x.own += centsOf(r["patient_paid"])
			x.paid += j.paid[t.TripID] + j.back[t.TripID] - j.refunded(t)
			for _, c := range t.Covers {
				x.payers += j.houses[id].Got[t.TripID+"|"+c.Payer.PayerID]
			}
		}
		for t := range trips {
			is("a trip nobody made", t, false)
		}
		for _, key := range order {
			x := same[key]
			is("insurers paid another amount", fmt.Sprintf("%s: package %s, truth %s", x.trip, dollars(x.books), dollars(x.payers)), x.books == x.payers)
			is("the patient paid another amount", fmt.Sprintf("%s: package %s, truth %s", x.trip, dollars(x.own), dollars(x.paid)), x.own == x.paid)
		}
		var bank, truth int64
		for _, r := range lists["deposits"] {
			bank += centsOf(r["amount"])
		}
		once := map[string]bool{}
		for _, d := range j.deposits[id] {
			if k := d["deposit_id"].(string); !once[k] { // one that was looked up is told twice
				once[k] = true
				truth += d["amount_cents"].(int64)
			}
		}
		is("the bank's money differs", fmt.Sprintf("%s: package %s, truth %s", id, dollars(bank), dollars(truth)), bank == truth)
		os.Remove(file)
	}
	s.Wrong = wrong.list()
	return nil
}

// rowsIn reads a list with a heading.
func rowsIn(b []byte) ([]map[string]string, error) {
	all, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(b, []byte("\ufeff")))).ReadAll()
	if err != nil || len(all) == 0 {
		return nil, err
	}
	var out []map[string]string
	for _, r := range all[1:] {
		m := map[string]string{}
		for i, v := range r {
			m[all[0][i]] = v
		}
		out = append(out, m)
	}
	return out, nil
}

// centsOf reads an amount such as -12.30.
func centsOf(s string) int64 {
	n, _ := strconv.ParseInt(strings.Replace(s, ".", "", 1), 10, 64)
	return n
}
