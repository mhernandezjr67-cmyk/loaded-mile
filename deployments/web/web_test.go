package web

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/deployments/fake"
	"loadedmile/deployments/pass"
	"loadedmile/deployments/rules"
	"loadedmile/deployments/store"
)

func empty(t *testing.T) *store.Store {
	dsn := os.Getenv("DEPLOYMENTS_TEST_DB")
	if dsn == "" {
		t.Skip("DEPLOYMENTS_TEST_DB is not set")
	}
	ctx := context.Background()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	var name string
	if err := st.DB.QueryRow(ctx, "SELECT current_database()").Scan(&name); err != nil || !strings.HasSuffix(name, "test") {
		t.Fatalf("the test database has to end in test, not %s: %v", name, err)
	}
	if _, err := st.DB.Exec(ctx, "DROP SCHEMA deployments CASCADE"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if st, err = store.Open(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	return st
}

type asker struct {
	t   *testing.T
	do  func(who, method, at, body string) *httptest.ResponseRecorder
	may map[string]map[string][]string
}

func door(t *testing.T, st *store.Store) *asker {
	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "keys")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st, Keys: &pass.File{Part: "deployments", Path: file}}).Handler()
	a := &asker{t: t, may: map[string]map[string][]string{
		"manager": {"BAY": {"people.manage", "dispatch.work"}}, "CRW-02": {"BAY": {"dispatch.step"}}, "CRW-01": {"BAY": {"dispatch.step"}}, "biller": {"*": {"bills.look", "bills.work"}}, "other": {"CFA": {"people.manage"}},
	}}
	a.do = func(who, method, at, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, at, strings.NewReader(body))
		r.Host, r.RemoteAddr = "127.0.0.1", "127.0.0.1:5000"
		r.Header.Set("Content-Type", "application/json")
		if who != "" {
			r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "deployments", UserID: who, Name: who, May: a.may[who], Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(30 * time.Second).Unix()}, "K1", key))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	return a
}

func (a *asker) ok(who, method, at, body string, into any) {
	a.t.Helper()
	w := a.do(who, method, at, body)
	if w.Code != 200 {
		a.t.Fatalf("%s %s %s: %d %s", who, method, at, w.Code, w.Body)
	}
	if into != nil {
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			a.t.Fatal(err)
		}
	}
}

func TestDoor(t *testing.T) {
	st := empty(t)
	home, away, err := fake.Demo(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	a := door(t, st)
	at := "/v1/agencies/BAY/missions/" + home
	for _, x := range []struct {
		who, method, at, body string
		code                  int
	}{
		{"", "GET", at, "", 401}, {"biller", "GET", at, "", 403}, {"other", "GET", at, "", 403}, {"CRW-01", "GET", at, "", 403}, {"manager", "GET", at, "", 200},
		{"other", "GET", "/v1/agencies/CFA/missions/" + home, "", 404},
		{"CRW-02", "POST", "/v1/my/BAY/" + away + "/did", `{"did":[]}`, 200}, {"biller", "POST", "/v1/my/BAY/" + away + "/did", `{"did":[]}`, 404},
		{"CRW-01", "POST", "/v1/my/CFA/" + away + "/did", `{"did":[]}`, 404},
		{"manager", "POST", at + "/days/CRW-02", `{"did":[{"op_id":"x1","do":"sign","day":"2026-01-01","of":"x"}]}`, 403},
		{"manager", "PUT", at, `{"version":99,"mission":{"name":"X"}}`, 409}, {"manager", "PUT", at, `{"version":1,"mission":{"name":"X"}}`, 400}, // the people have written days
		{"manager", "POST", "/v1/agencies/BAY/files", `{"name":"a.html","body":"PGh0bWw+"}`, 415}, {"manager", "POST", at + "/receipts", `{"kind":"materials","file":"F-NONE"}`, 404},
		{"manager", "POST", at + "/receipts", `{"kind":"materials","vendor":"a\u0000b"}`, 400}, {"manager", "GET", at + "/days/CRW-01/2020-01-01", "", 404},
		{"manager", "GET", at + "/draft?from=2020-01-01&until=2020-01-02&kind=whole", "", 400}, {"manager", "POST", at + "/packets/9/news", `{"what":"paid","on":"2026-01-01"}`, 404},
	} {
		if w := a.do(x.who, x.method, x.at, x.body); w.Code != x.code {
			t.Errorf("%s %s %s: %d, not %d: %s", x.who, x.method, x.at, w.Code, x.code, w.Body)
		}
	}
	// What a crew member gets says nothing about pay, nor about anybody else.
	w := a.do("CRW-02", "GET", "/v1/my", "")
	if s := w.Body.String(); w.Code != 200 || strings.Contains(s, "hourly") || strings.Contains(s, "salary") || strings.Contains(s, "Avery") || !strings.Contains(s, "Jordan Example") {
		t.Errorf("%d %s", w.Code, s)
	}
}

// The whole way: the last day is signed on the phone, the packet goes out, comes back, goes out
// again and is paid. At each step the money in the packet is the money on the page.
func TestWay(t *testing.T) {
	st := empty(t)
	home, _, err := fake.Demo(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	a := door(t, st)
	at := "/v1/agencies/BAY/missions/" + home
	var m Mission
	a.ok("manager", "GET", at, "", &m)
	before := m.View.Ready

	var my struct{ Missions []*Mine }
	a.ok("CRW-02", "GET", "/v1/my", "", &my)
	i := slices.IndexFunc(my.Missions, func(m *Mine) bool { return m.ID == home })
	d := my.Missions[i].Days[0]
	if d.Signed != nil || d.Of == "" {
		t.Fatalf("%+v", d)
	}
	did := fmt.Sprintf(`{"did":[{"op_id":"phone1","do":"sign","day":%q,"of":%q}]}`, d.Day, d.Of)
	var got struct {
		In      int
		Refused string
		Mission *Mine
	}
	for range 2 { // the phone sends it twice, as it did not hear the first answer
		a.ok("CRW-02", "POST", "/v1/my/BAY/"+home+"/did", did, &got)
	}
	if got.In != 1 || got.Refused != "" || got.Mission.Days[0].Signed == nil {
		t.Errorf("%+v", got)
	}
	a.ok("manager", "GET", at, "", &m)
	if m.View.Ready <= before {
		t.Errorf("%d after %d", m.View.Ready, before)
	}
	part := m.View.Parts[0]
	draft := a.do("manager", "GET", fmt.Sprintf("%s/draft?from=%s&until=%s&kind=%s", at, part.From, part.Until, part.Kind), "")
	invoice(t, draft.Body.Bytes(), part.Cents)
	today := time.Now().In(time.FixedZone("", -6*3600)).Format(time.DateOnly)
	send := func(cents int64) *httptest.ResponseRecorder {
		return a.do("manager", "POST", at+"/packets", fmt.Sprintf(`{"from":%q,"until":%q,"kind":%q,"sent_on":%q,"cents":%d}`, part.From, part.Until, part.Kind, today, cents))
	}
	if w := send(part.Cents - 1); w.Code != 409 {
		t.Errorf("another amount: %d", w.Code)
	}
	if w := send(part.Cents); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := send(part.Cents); w.Code != 400 {
		t.Errorf("the same lines twice: %d %s", w.Code, w.Body)
	}
	news := func(what string, cents int64) Mission {
		var m Mission
		a.ok("manager", "POST", at+"/packets/1/news", fmt.Sprintf(`{"what":%q,"on":%q,"cents":%d,"text":"One hotel has no proof of payment"}`, what, today, cents), &m)
		return m
	}
	m = news("returned", 0)
	if m.View.Stands[0].Stage != "returned" {
		t.Errorf("%+v", m.View.Stands)
	}
	// The hotel of the fourth is put right, and is in the packet that goes back.
	k := slices.IndexFunc(m.Receipts, func(r rules.Receipt) bool { return r.Kind == "lodging" && !r.Paid })
	r := m.Receipts[k]
	r.Paid = true
	b, _ := json.Marshal(r)
	a.ok("manager", "PUT", at+"/receipts/"+r.ID, string(b), nil)
	m = news("sent_again", 0)
	if want := part.Cents + r.Cents; m.Packets[0].Cents != want {
		t.Errorf("%d, not %d", m.Packets[0].Cents, want)
	}
	file := a.do("manager", "GET", at+"/packets/1/file", "")
	invoice(t, file.Body.Bytes(), m.Packets[0].Cents)
	news("approved", m.Packets[0].Cents-5000)
	m = news("paid", m.Packets[0].Cents-5000)
	if m.View.Stands[0].Stage != "paid" || m.View.Stage != "done" || m.View.Paid != m.Packets[0].Cents-5000 {
		t.Errorf("%s %+v", m.View.Stage, m.View.Stands)
	}
	if _, err := st.DB.Exec(context.Background(), "UPDATE deployments.sent SET zip = ''"); err == nil {
		t.Error("a packet that went out could be changed")
	}
	if _, err := st.DB.Exec(context.Background(), "DELETE FROM deployments.log"); err == nil {
		t.Error("the log could be emptied")
	}
}

// invoice reads the packet as a stranger would: the lines on each tab add up to the tab's total,
// the tabs to the invoice, and every proof that is named is there.
func invoice(t *testing.T, body []byte, want int64) {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	have := map[string][]byte{}
	for _, f := range z.File {
		r, _ := f.Open()
		b, _ := io.ReadAll(r)
		if have[f.Name] != nil {
			t.Errorf("%s is there twice", f.Name)
		}
		have[f.Name] = b
	}
	x, err := zip.NewReader(bytes.NewReader(have["2-invoice/Reimbursement.xlsx"]), int64(len(have["2-invoice/Reimbursement.xlsx"])))
	if err != nil {
		t.Fatal(err)
	}
	row, cell := regexp.MustCompile(`<row [^>]*>(.*?)</row>`), regexp.MustCompile(`<c r="([A-Z])\d+"[^>]*>(?:<v>([^<]*)</v>|<is><t[^>]*>([^<]*)</t></is>)</c>`)
	var tabs, invoice int64
	number := func(s string) (n int64) {
		var d, c int64
		fmt.Sscanf(s, "%d.%d", &d, &c) //nolint:errcheck // zero shows
		return d*100 + c
	}
	for i := 1; ; i++ {
		f, err := x.Open(fmt.Sprintf("xl/worksheets/sheet%d.xml", i))
		if err != nil {
			break
		}
		b, _ := io.ReadAll(f)
		var sum, total int64
		column := ""
		for n, r := range row.FindAllStringSubmatch(string(b), -1) {
			cells := cell.FindAllStringSubmatch(r[1], -1)
			is := map[string]string{}
			for _, c := range cells {
				is[c[1]] = c[2] + c[3]
				if i > 1 && n == 0 && c[3] == "Amount" {
					column = c[1]
				}
				if i > 1 && n > 0 {
					for p := range strings.SplitSeq(c[3], ", ") {
						if regexp.MustCompile(`^\d-[a-z]+/`).MatchString(p) && have[p] == nil {
							t.Errorf("%s is named and not there", p)
						}
					}
				}
			}
			if i == 1 {
				if is["A"] == "Total" {
					invoice = number(is["C"])
				}
				continue
			}
			if is["A"] == "Total" {
				total = number(is[column])
			} else if n > 0 {
				sum += number(is[column])
			}
		}
		if sum != total {
			t.Errorf("tab %d: the lines are %d and the total %d", i, sum, total)
		}
		tabs += sum
	}
	if tabs != want || invoice != want {
		t.Errorf("the tabs say %d, the invoice %d, the page %d", tabs, invoice, want)
	}
	if len(have) < 50 || !strings.HasPrefix(string(have["3-logs/"+firstLog(have)]), "%PDF-") {
		t.Errorf("%d files", len(have))
	}
}

func firstLog(m map[string][]byte) string {
	for n := range m {
		if s, ok := strings.CutPrefix(n, "3-logs/"); ok {
			return s
		}
	}
	return ""
}

// A phone that was without a signal sends a day at once. What can not be is told and does not
// hold up the rest.
func TestQueue(t *testing.T) {
	st := empty(t)
	_, away, err := fake.Demo(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	a := door(t, st)
	w, _ := st.Mission(context.Background(), "BAY", away)
	now := w.Now(time.Now())
	body := func(from int) string {
		l := []string{fmt.Sprintf(`{"op_id":"q1","do":"note","at":%q,"text":"One"}`, now), `{"op_id":"q2","do":"note","at":"2099-01-01T10:00","text":"Two"}`, fmt.Sprintf(`{"op_id":"q3","do":"note","at":%q,"text":"Three"}`, now)}
		return `{"did":[` + strings.Join(l[from:], ",") + `]}`
	}
	var got struct {
		In      int
		Refused string
		Mission *Mine
	}
	a.ok("CRW-01", "POST", "/v1/my/BAY/"+away+"/did", body(0), &got)
	if got.In != 1 || got.Refused == "" {
		t.Fatalf("%+v", got)
	}
	got.Refused = ""
	a.ok("CRW-01", "POST", "/v1/my/BAY/"+away+"/did", body(2), &got)
	if n := len(got.Mission.Days[0].Acts); got.In != 1 || got.Refused != "" || n != 2 {
		t.Errorf("%+v", got)
	}
	photo := base64.StdEncoding.EncodeToString([]byte("\xff\xd8\xff\xe0 a photo"))
	r := `{"receipt_id":"abcdef0123","receipt":{"kind":"parking","vendor":"Lot","cents":500,"day":"` + now[:10] + `","file":"F-STOLEN"},"photo":{"name":"a.jpg","body":"` + photo + `"}}`
	for range 2 {
		a.ok("CRW-01", "POST", "/v1/my/BAY/"+away+"/receipts", r, &got)
	}
	if n := got.Mission.Receipts; len(n) != 1 || n[0].File == "F-STOLEN" || n[0].People[0] != "CRW-01" {
		t.Errorf("%+v", n)
	}
}
