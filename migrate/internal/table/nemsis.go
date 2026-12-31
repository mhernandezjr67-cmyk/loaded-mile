package table

import (
	"encoding/xml"
	"io"
	"strconv"
	"strings"
)

// readNemsis reads the billing parts of NEMSIS 3 patient care reports. The
// clinical parts stay in the file; each trip keeps the report's own number.
func readNemsis(s, name string) ([]*Table, error) {
	t := fixed(name, "trips", Nemsis, "trips", "trip.no", "trip.incident_no", "trip.date", "trip.pickup_time", "trip.dropoff_time", "trip.status", "trip.miles",
		"patient.last_name", "patient.first_name", "patient.middle_name", "patient.birth_date", "patient.sex", "patient.street", "patient.state", "patient.zip", "patient.phone",
		"insurance.payer_name", "insurance.member_id", "insurance.group_no", "insurance2.payer_name", "insurance2.member_id", "insurance2.group_no",
		"trip.origin_name", "trip.origin_street", "trip.origin_state", "trip.origin_zip",
		"trip.dest_name", "trip.dest_street", "trip.dest_state", "trip.dest_zip", "Report UUID", "Report number", "Agency number", "Unit")
	notes := fixed(name, "narratives", Nemsis, "notes", "trip.no", "note.date", "note.text")
	d := xml.NewDecoder(strings.NewReader(s))
	d.Entity = map[string]string{} // no outside or made-up entities
	n := 0
	var v map[string][]string
	var uuid string
	var text strings.Builder
	var cut error
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			cut = err
			break
		}
		switch e := tok.(type) {
		case xml.StartElement:
			text.Reset()
			if e.Name.Local == "PatientCareReport" {
				n++
				v, uuid = map[string][]string{}, ""
				for _, a := range e.Attr {
					if a.Name.Local == "UUID" {
						uuid = a.Value
					}
				}
			}
		case xml.CharData:
			text.Write(e)
		case xml.EndElement:
			if v != nil && strings.Contains(e.Name.Local, ".") {
				if x := strings.TrimSpace(text.String()); x != "" {
					v[e.Name.Local] = append(v[e.Name.Local], x)
				}
			}
			text.Reset()
			if e.Name.Local == "PatientCareReport" && v != nil {
				r, note := report(v, uuid)
				t.add(n, r)
				if note != "" {
					notes.add(n, map[string]string{"trip.no": r2(v), "note.date": r["trip.date"], "note.text": note})
				}
				v = nil
			}
		}
	}
	if cut != nil || v != nil {
		t.Warnings = append(t.Warnings, "Cut off: the file has no proper end.")
		if v != nil {
			r, _ := report(v, uuid)
			r["bad"] = "the file stops in the middle of this report"
			t.add(n, r)
		}
	}
	if len(t.Rows) == 0 {
		return nil, bad("it holds no patient care reports")
	}
	out := []*Table{t}
	if len(notes.Rows) > 0 {
		out = append(out, notes)
	}
	return out, nil
}

func r2(v map[string][]string) string {
	for _, k := range []string{"eResponse.04", "eRecord.01", "eResponse.03"} {
		if len(v[k]) > 0 {
			return v[k][0]
		}
	}
	return ""
}

func report(v map[string][]string, uuid string) (map[string]string, string) {
	one := func(k string) string { return nth(v[k], 0) }
	clock := func(k string) string {
		if s := one(k); len(s) >= 16 {
			return s[11:16]
		}
		return ""
	}
	date := ""
	// The day the unit was sent, in the local time the report carries.
	for _, k := range []string{"eTimes.03", "eTimes.01", "eTimes.07", "eTimes.11", "eTimes.13"} {
		if s := one(k); len(s) >= 10 {
			date = s[:10]
			break
		}
	}
	miles := ""
	a, e1 := strconv.ParseFloat(one("eResponse.20"), 64)
	b, e2 := strconv.ParseFloat(one("eResponse.21"), 64)
	if e1 == nil && e2 == nil && b >= a {
		miles = strconv.FormatFloat(b-a, 'f', 1, 64)
	}
	sex := map[string]string{"9919001": "F", "9919003": "M", "9906001": "F", "9906003": "M", "9919005": "U", "9906005": "U"}
	sx := sex[one("ePatient.25")]
	if sx == "" {
		sx = sex[one("ePatient.13")]
	}
	status := ""
	switch one("eDisposition.30") {
	case "4230001", "4230003":
		status = "transported"
	case "4230005", "4230007", "4230009", "4230011", "4230013":
		status = "no_transport"
	case "":
		switch one("eDisposition.12") {
		// NEMSIS 3.4. Two codes, a patient dead at the scene but transported, are left
		// for a person: billing treats them in a way of its own.
		case "4212033", "4212023":
			status = "transported"
		case "4212007", "4212009", "4212011":
			status = "cancelled"
		case "4212001", "4212003", "4212005", "4212015", "4212019", "4212021", "4212025", "4212027", "4212029", "4212031", "4212035", "4212037", "4212039", "4212041", "4212043":
			status = "no_transport"
		}
	}
	return map[string]string{
		"trip.no": r2(v), "trip.incident_no": one("eResponse.03"), "trip.date": date, "trip.pickup_time": clock("eTimes.09"), "trip.dropoff_time": clock("eTimes.11"), "trip.status": status, "trip.miles": miles,
		"patient.last_name": one("ePatient.02"), "patient.first_name": one("ePatient.03"), "patient.middle_name": one("ePatient.04"), "patient.birth_date": one("ePatient.17"), "patient.sex": sx,
		"patient.street": one("ePatient.05"), "patient.state": fips[one("ePatient.08")], "patient.zip": one("ePatient.09"), "patient.phone": one("ePatient.18"),
		"insurance.payer_name": one("ePayment.10"), "insurance.member_id": one("ePayment.18"), "insurance.group_no": one("ePayment.17"),
		"insurance2.payer_name": nth(v["ePayment.10"], 1), "insurance2.member_id": nthIf(v["ePayment.18"], 1, len(v["ePayment.10"])), "insurance2.group_no": nthIf(v["ePayment.17"], 1, len(v["ePayment.10"])),
		"trip.origin_name": one("eScene.13"), "trip.origin_street": one("eScene.15"), "trip.origin_state": fips[one("eScene.18")], "trip.origin_zip": one("eScene.19"),
		"trip.dest_name": one("eDisposition.01"), "trip.dest_street": one("eDisposition.03"), "trip.dest_state": fips[one("eDisposition.05")], "trip.dest_zip": one("eDisposition.07"),
		"Report UUID": uuid, "Report number": one("eRecord.01"), "Agency number": one("eResponse.01"), "Unit": one("eResponse.13"),
	}, one("eNarrative.01")
}

func nth(s []string, i int) string {
	if i < len(s) {
		return s[i]
	}
	return ""
}

// nthIf takes the second value only when every insurance has one, so a member
// number is never given to the wrong plan.
func nthIf(s []string, i, want int) string {
	if len(s) != want {
		return ""
	}
	return nth(s, i)
}

var fips = map[string]string{"01": "AL", "02": "AK", "04": "AZ", "05": "AR", "06": "CA", "08": "CO", "09": "CT", "10": "DE", "11": "DC", "12": "FL", "13": "GA", "15": "HI", "16": "ID", "17": "IL", "18": "IN", "19": "IA",
	"20": "KS", "21": "KY", "22": "LA", "23": "ME", "24": "MD", "25": "MA", "26": "MI", "27": "MN", "28": "MS", "29": "MO", "30": "MT", "31": "NE", "32": "NV", "33": "NH", "34": "NJ", "35": "NM", "36": "NY", "37": "NC", "38": "ND", "39": "OH",
	"40": "OK", "41": "OR", "42": "PA", "44": "RI", "45": "SC", "46": "SD", "47": "TN", "48": "TX", "49": "UT", "50": "VT", "51": "VA", "53": "WA", "54": "WV", "55": "WI", "56": "WY", "60": "AS", "66": "GU", "69": "MP", "72": "PR", "78": "VI"}
