package leaks

import (
	"strings"
	"testing"
)

func TestCleanHides(t *testing.T) {
	cases := []struct {
		line string
		gone []string
	}{
		{`login failed user=dana password=hunter22 trip_id=T-1`, []string{"hunter22"}},
		{`{"level":"info","password":"p\"w 9","trip_id":"T-1"}`, []string{`p\"w 9`}},
		{`connect postgres://core:s3cr3tpw@db:5432/lm failed`, []string{"s3cr3tpw"}},
		{`Authorization: Bearer abcdefgh12345678`, []string{"abcdefgh12345678"}},
		{`AWS_SECRET_ACCESS_KEY... key AKIAABCDEFGHIJKLMNOP used`, []string{"AKIAABCDEFGHIJKLMNOP"}},
		{`patient="Pickering, Dale" trip_id=T-1`, []string{"Pickering", "Dale"}},
		{`patient=Dale Pickering trip_id=T-1`, []string{"Pickering", "Dale"}},
		{`Patient: Dale Pickering`, []string{"Dale"}},
		{`{"patientName":"Dale Pickering","dob":"1949-06-14"}`, []string{"Dale", "1949-06-14"}},
		{`{PatientName:Dale Pickering DOB:1949-06-14 TripID:T-1}`, []string{"Dale", "1949-06-14"}},
		{`msg="bad row" patient.last_name=Pickering`, []string{"Pickering"}},
		{`body: {\"first_name\":\"Dale\",\"ssn\":\"219-55-1234\"}`, []string{"Dale", "219-55-1234"}},
		{`member 1EG4-TE5-MK73 not found`, []string{"1EG4-TE5-MK73"}},
		{`member 0T52KN8PA16 not found`, []string{"0T52KN8PA16"}},
		{`NM1*IL*1*PICKERING*DALE****MI*0T52KN8PA16~DMG*D8*19490614*M~N3*2716 JUNIPER PASS~`, []string{"PICKERING", "19490614", "JUNIPER"}},
		{`<ePatient.02>Pickering</ePatient.02>`, []string{">Pickering<"}},
		{`call (555) 555-0142 or 555-555-0143 or dale@example.com`, []string{"555-0142", "555-0143", "dale@"}},
		{`narrative="Found patient seated in kitchen" step=code`, []string{"kitchen"}},
		{`password="never closes and runs on`, []string{"never", "runs on"}},
		{`address="2716 Juniper Pass" trip_id=T-1`, []string{"Juniper"}},
		{`one password=aaa111 two password=bbb222`, []string{"aaa111", "bbb222"}},
	}
	for _, c := range cases {
		got, kinds := Clean(c.line)
		if len(kinds) == 0 {
			t.Errorf("nothing found in %q", c.line)
		}
		for _, g := range c.gone {
			if strings.Contains(got, g) {
				t.Errorf("%q still shows %q: %q", c.line, g, got)
			}
		}
	}
}

func TestCleanKeepsUsefulLines(t *testing.T) {
	for _, l := range []string{
		`trip_id=T-126400 claim_id=LM126400 moved from coding to filing in 12ms`,
		`{"level":"error","msg":"payer answered 503","agency_id":"BAY","attempt":3,"amount_cents":115000}`,
		`listening on 127.0.0.1:8081`,
		`INFO listening address=127.0.0.1:8102 mode=test`,
		`{"msg":"listening","address":":8080","mode":"test"}`,
		`2026-12-18 14:03:11 service date 2026-12-17 filed`,
		`password reset page opened`, `token expired`, `patient balance worker started`, `patient_id=84412 opened`,
	} {
		if got, kinds := Clean(l); got != l {
			t.Errorf("changed %q to %q (%v)", l, got, kinds)
		}
	}
}

func FuzzClean(f *testing.F) {
	f.Add(`password="x`)
	f.Add(`patient: {`)
	f.Fuzz(func(t *testing.T, s string) {
		out, _ := Clean(s)
		again, _ := Clean(out)
		_ = again
		if strings.Contains(s, "password=zzyzx9 ") && strings.Contains(out, "zzyzx9 ") && !strings.Contains(strings.Replace(s, "password=zzyzx9 ", "", 1), "zzyzx9") {
			t.Fatalf("leaked: %q", out)
		}
	})
}
