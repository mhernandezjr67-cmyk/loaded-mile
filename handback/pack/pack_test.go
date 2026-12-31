package pack_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loadedmile/handback/books"
	"loadedmile/handback/fake"
	"loadedmile/handback/pack"
)

func made(t *testing.T) (*pack.Result, map[string][]byte, string, *books.Books) {
	t.Helper()
	b := fake.Books(t)
	p := filepath.Join(t.TempDir(), "x.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := pack.Make(context.Background(), b, "BAY", "a test", f)
	if err != nil {
		t.Fatal(err)
	}
	return r, open(t, p), p, b
}

func open(t *testing.T, path string) map[string][]byte {
	t.Helper()
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	out := map[string][]byte{}
	for _, f := range z.File {
		r, _ := f.Open()
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		_, n, _ := strings.Cut(f.Name, "/")
		out[n] = b
	}
	return out
}

func TestMake(t *testing.T) {
	r, files, _, _ := made(t)
	for _, c := range r.Checks {
		if !c.OK {
			t.Errorf("%s: %s", c.What, c.Why)
		}
	}
	if !r.OK() || r.Manifest.Totals != (pack.Totals{Trips: 3, Patients: 1, Claims: 2, ChargeCents: 236520, OwedCents: 118260, InsurersCents: 46608, BankCents: 46608}) {
		t.Errorf("%+v", r.Manifest.Totals)
	}
	list := func(n string) []map[string]string {
		rows, err := csv.NewReader(bytes.NewReader(files["lists/"+n+".csv"])).ReadAll()
		if err != nil {
			t.Fatal(n, err)
		}
		var out []map[string]string
		for _, r := range rows[1:] {
			m := map[string]string{}
			for i, c := range rows[0] {
				m[c] = r[i]
			}
			out = append(out, m)
		}
		return out
	}
	x := list("trips")[0]
	if x["charge"] != "1182.60" || x["insurance_paid"] != "466.08" || x["patient_paid"] != "116.52" || x["contractual_adjustment"] != "600.00" || x["balance"] != "0.00" || x["miles"] != "8.3" || x["procedure_code"] != "A0429" || x["reason"] != "'=1+1" || x["emergency"] != "yes" {
		t.Errorf("%v", x)
	}
	if p := list("patients"); len(p) != 1 || p[0]["last_name"] != "Stroud-Hill" || p[0]["phone"] != "+1 281-555-0100" || p[0]["insurance_2_member_number"] != "U77" || p[0]["trips"] != "2" || p[0]["address"] != `1 Oak St, "rear"` {
		t.Errorf("%v", p)
	}
	var open []string
	for _, o := range list("still_open") {
		open = append(open, o["trip_number"]+" "+o["what"]+" "+o["with"]+" "+o["amount"])
	}
	if s := strings.Join(open, ", "); s != "BAY-2 claim Medicare Part B 1182.60, BAY-2 patient bill patient 40.00, BAY-2 question the billing office 0.00, BAY-3 trip the billing office 0.00" {
		t.Error(s)
	}
	if string(files["files/sent/OA_1_BAY.837"]) != "ISA*...~CLM*FBAY-1*1182.6~\x00\xff" {
		t.Errorf("a claim file is not byte for byte: %q", files["files/sent/OA_1_BAY.837"])
	}
	low := map[string]bool{}
	for n := range files {
		if strings.HasPrefix(n, "files/received/") {
			low[strings.ToLower(n)] = true
		}
	}
	if len(low) != 3 {
		t.Error("two names that differ only in their capitals became one")
	}
	if l := string(files["files/letters/mBAY.html"]); strings.Contains(l, "ABCDE") || !strings.Contains(l, "(taken out)") {
		t.Errorf("%q", l)
	}
	for n, b := range files {
		if strings.Contains(string(b), "CFA") {
			t.Errorf("%s holds something of another agency", n)
		}
	}
}

// Whatever is changed in a package, the proof notices. Here it is changed well: the list of
// files is made to fit.
func TestProofBites(t *testing.T) {
	_, files, path, b := made(t)
	for _, x := range []struct{ name, file, from, to string }{
		{"a payment is larger", "lists/trips.csv", "466.08", "476.08"},
		{"a trip is gone", "lists/trips.csv", "BAY-3,", "\x00"},
		{"an entry is off by a cent", "lists/money.csv", "charges,-1182.60", "charges,-1182.61"},
		{"the bank is off", "lists/money.csv", "bank,466.08", "bank,400.00"},
		{"a claim has another number", "lists/claims.csv", "FBAY-2,", "FBAY-9,"},
		{"a payment has another check", "lists/payer_payments.csv", ",10000001,", ",10000002,"},
		{"a payment line is less", "lists/payer_payments.csv", ",466.08,", ",366.08,"},
		{"a bill is less", "lists/patient_bills.csv", "40.00", "30.00"},
		{"a patient is gone", "lists/trips.csv", ",p1,", ",p9,"},
		{"a claim file is damaged", "files/sent/OA_1_BAY.837", "CLM", "CLX"},
	} {
		if !strings.Contains(string(files[x.file]), x.from) {
			t.Fatalf("%s: %q is not in %s", x.name, x.from, x.file)
		}
		var m pack.Manifest
		if err := json.Unmarshal(files["manifest.json"], &m); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		z := zip.NewWriter(&out)
		put := func(n string, b []byte) {
			w, _ := z.Create("BAY/" + n)
			w.Write(b) //nolint:errcheck // a buffer
		}
		for i := range m.Files {
			f := &m.Files[i]
			d := files[f.Name]
			if f.Name == x.file {
				if x.to == "\x00" { // the whole line
					var keep []string
					for _, l := range strings.SplitAfter(string(d), "\n") {
						if !strings.HasPrefix(l, x.from) {
							keep = append(keep, l)
						}
					}
					d = []byte(strings.Join(keep, ""))
					*f.Rows--
				} else {
					d = []byte(strings.ReplaceAll(string(d), x.from, x.to))
				}
				h := sha256.Sum256(d)
				f.Bytes, f.SHA256 = int64(len(d)), hex.EncodeToString(h[:])
			}
			put(f.Name, d)
		}
		j, _ := json.Marshal(m)
		put("manifest.json", j)
		z.Close()
		c, err := pack.Again(context.Background(), b, "BAY", bytes.NewReader(out.Bytes()), int64(out.Len()))
		if err != nil {
			t.Fatal(err)
		}
		if c.OK() {
			t.Errorf("%s, and nobody noticed", x.name)
		}
	}
	f, _ := os.Open(path)
	defer f.Close()
	i, _ := f.Stat()
	if c, err := pack.Again(context.Background(), b, "BAY", f, i.Size()); err != nil || !c.OK() {
		t.Errorf("the untouched package: %+v %v", c, err)
	}
}
