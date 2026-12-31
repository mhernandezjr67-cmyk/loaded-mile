package leaks

import (
	"strings"
	"testing"
)

func rules(name, body string) string {
	var out []string
	for _, f := range ScanFile(name, []byte(body), nil) {
		out = append(out, f.Rule)
		if strings.Contains(f.String(), "hunter") || strings.Contains(f.String(), "219-55") {
			panic("the report repeats the secret")
		}
	}
	return strings.Join(out, " ")
}

func TestScanFinds(t *testing.T) {
	aws := "AKIA" + "QWERTYUIOPASDFGH"
	for _, c := range []struct{ name, body, want string }{
		{"core/x.go", `package x; const dbPassword = "hunter22kilo9"`, "password"},
		{"core/x.go", "package x; const url = \"postgres://core:Zk39fjq0@db/lm\"", "password-in-address"},
		{"core/x.yaml", "key: " + aws, "aws-key"},
		{"core/x.txt", "-----BEGIN RSA PRIVATE KEY-----", "private-key"},
		{"core/x_test.go", `package x; var ssn = "219-55-1234"`, "ssn"},
		{"intake/a.json", `{"mbi":"2AC4-FG5-HJ67"}`, "medicare-number"},
		{"core/.env", "A=1", "secret-file"},
		{"payments/march.835", "ISA*00~NM1*QC*1*DOE*JANE~", "data-file"},
		{"core/export.pdf", "%PDF", "data-file"},
		{"core/a.go", "package a\nfunc f(){ log.Printf(\"bad %s\", trip.PatientName) }", "logs-private"},
		{"core/a.go", "package a\nfunc f(){ slog.Info(\"seen\", \"dob\", d) }", "logs-private"},
		{"core/a.go", "package a\nfunc f(){ s.logger.Error(\"x\", \"p\", req.Password) }", "logs-private"},
		{"core/a.go", "package a\nfunc f(){ fmt.Fprintln(os.Stderr, patient) }", "logs-private"},
	} {
		if got := rules(c.name, c.body); got != c.want {
			t.Errorf("%s %q: got %q, want %q", c.name, c.body, got, c.want)
		}
	}
}

func TestScanLeavesGoodCodeAlone(t *testing.T) {
	for _, c := range []struct{ name, body string }{
		{"core/x.go", `package x; var password = os.Getenv("DB_PASSWORD")`},
		{"core/x.go", `package x; const resetToken = "reset-token"; const passwordHelp = "At least 12 characters"`},
		{"core/x_test.go", `package x; const password = "correct-horse-9"`},
		{"core/README.md", "postgres://user:password@localhost/db and postgres://core:${DB_PASSWORD}@db/lm"},
		{"intake/a.json", `{"mbi":"0T52-KN8-PA16","ssn":"000-12-3456"}`},
		{"payments/samples/one.835", "NM1*QC*1*DOE*JANE~"},
		{"core/fees.csv", "code,rate\nA0428,28883\n"},
		{"core/a.go", "package a\nfunc f(){ log.Printf(\"%d patients\", len(patientName)); log.Println(\"trip\", trip.TripID, mask(p.LastName)) }"},
		{"core/a.go", "package a\nfunc f(){ dialog.Print(\"the patient name is required\") ; log.Print(\"wrong password\") }"},
	} {
		if got := rules(c.name, c.body); got != "" {
			t.Errorf("%s %q: %s", c.name, c.body, got)
		}
	}
}

func TestAllow(t *testing.T) {
	body := []byte(`{"mbi":"2AC4-FG5-HJ67"}` + "\n" + `{"mbi":"3AC4-FG5-HJ67"}`)
	f := ScanFile("a.json", body, nil)
	if len(f) != 2 {
		t.Fatal(f)
	}
	left := ScanFile("a.json", body, []Allowed{{File: "a.json", Print: f[0].Print, Why: "a number from a public guide"}})
	if len(left) != 1 || left[0] != f[1] {
		t.Error("allowing one finding must not allow the next")
	}
}

// Several made-up Medicare numbers of the right shape, without inviting real ones.
func TestSampleMedicareNumbers(t *testing.T) {
	for n, sample := range map[string]bool{"1EG4TE5MK73": true, "7EG4TE5MK73": true, "9EG4TE5MK72": true, "2EG4TE5MK74": false, "7EG5TE5MK73": false} {
		if sampleMBI.MatchString(n) != sample {
			t.Errorf("%s: %v", n, !sample)
		}
	}
}
