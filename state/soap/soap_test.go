package soap_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/state/official"
	"loadedmile/state/pretend"
	"loadedmile/state/soap"
)

const pre = "../tools/nemsis-files/Compliance/Pre-Testing/xml/"

// wire keeps every message in both directions.
type wire struct {
	mu   sync.Mutex
	msgs [][]byte
}

func (w *wire) RoundTrip(r *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(b))
	res, err := http.DefaultTransport.RoundTrip(r)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.msgs = append(w.msgs, b)
	if err == nil {
		b, _ := io.ReadAll(res.Body)
		res.Body = io.NopCloser(bytes.NewReader(b))
		w.msgs = append(w.msgs, b)
	}
	return res, err
}

func setUp(t *testing.T) (*pretend.Server, *soap.Client, *wire) {
	t.Helper()
	c := official.Find("../tools")
	if c == nil {
		if os.Getenv("NEMSIS_REQUIRED") != "" {
			t.Fatal("the official files are not here; run tools/fetch_nemsis.sh")
		}
		t.Skip("the official files are not here; run tools/fetch_nemsis.sh")
	}
	t.Cleanup(c.Close)
	s := &pretend.Server{Users: map[string]string{"bay": `p<&">w`}, Orgs: map[string]string{"bay": "000101"}, Checker: c}
	web := httptest.NewServer(s)
	t.Cleanup(web.Close)
	w := &wire{}
	return s, &soap.Client{URL: web.URL, Username: "bay", Password: `p<&">w`, Organization: "000101", Version: "3.5.1", HTTP: &http.Client{Transport: w, Timeout: time.Minute}}, w
}

func file(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(pre + p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestOfficialFilesOverTheWire(t *testing.T) {
	s, c, w := setUp(t)
	ctx := context.Background()
	kb, code, err := c.Limit(ctx)
	if err != nil || code != 51 || kb != 102400 {
		t.Fatal(kb, code, err)
	}
	for _, x := range []struct {
		schema  int
		name    string
		outcome soap.Outcome
	}{
		{62, "full/2026-DEM-1_v351.xml", soap.Accepted},
		{61, "full/2026-EMS-1-RespiratoryTransfer_v351.xml", soap.Accepted},
		{61, "national/2026-EMS-3-Fire_v351.xml", soap.Accepted},
		{61, "national/2026-EMS-3-Fire_v351.xml", soap.Already},
		{62, "fail/2026-DEM-FailXsd_v351.xml", soap.Refused},
		{62, "fail/2026-DEM-FailSchematron_v351.xml", soap.Refused},
		{61, "fail/2026-EMS-FailXsd.xml", soap.Refused},
		{61, "fail/2026-EMS-FailSchematron_v351.xml", soap.Refused},
		{62, "full/2026-EMS-1-RespiratoryTransfer_v351.xml", soap.Setup},
	} {
		a, err := c.Submit(ctx, x.schema, file(t, x.name))
		if err != nil {
			t.Fatalf("%s: %v", x.name, err)
		}
		got, say := soap.Meaning(a.Code)
		if got != x.outcome || a.Handle == "" {
			t.Errorf("%s: %d %s %+v", x.name, a.Code, say, a)
		}
		if got == soap.Refused {
			m := a.Messages
			if len(m) == 0 || !slices.ContainsFunc(m, func(m soap.Message) bool { return m.Level == "error" && len(m.Fields) > 0 && m.Text != "" }) {
				t.Errorf("%s: messages %+v", x.name, m)
			}
			t.Logf("%s: %d %+v", x.name, a.Code, m[0])
		}
		if got != soap.Setup && got != soap.Already {
			again, err := c.Retrieve(ctx, a.Handle)
			if err != nil || again.Code != a.Code || len(again.Messages) != len(a.Messages) {
				t.Errorf("%s: asked again: %+v %v", x.name, again, err)
			}
		}
	}
	if k := s.Kept(); len(k) != 3 {
		t.Errorf("the state kept %d", len(k))
	}
	// Every message that went over the wire has to fit the official definition.
	dir := t.TempDir()
	args := []string{"-I", "../tools/check_soap.py", "../tools/nemsis-files/WSDL/NEMSIS_V3_core.wsdl"}
	for i, m := range w.msgs {
		p := filepath.Join(dir, fmt.Sprintf("%03d.xml", i))
		if err := os.WriteFile(p, m, 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, p)
	}
	if out, err := exec.Command("python3", args...).CombinedOutput(); err != nil {
		t.Errorf("messages that do not fit the WSDL: %v\n%s", err, out)
	}
	t.Logf("%d messages checked with the official WSDL", len(w.msgs))
}

func TestSignInAndSettings(t *testing.T) {
	_, c, _ := setUp(t)
	ctx := context.Background()
	dem := file(t, "national/2026-DEM-1_v351.xml")
	for name, change := range map[string]func(*soap.Client){
		"password": func(c *soap.Client) { c.Password = "x" },
		"agency":   func(c *soap.Client) { c.Organization = "x" },
		"version":  func(c *soap.Client) { c.Version = "2.5.6" },
	} {
		x := *c
		change(&x)
		a, err := x.Submit(ctx, 62, dem)
		if err != nil {
			t.Fatal(err)
		}
		if o, _ := soap.Meaning(a.Code); o != soap.Setup {
			t.Errorf("wrong %s: %d", name, a.Code)
		}
	}
}

func TestSlowState(t *testing.T) {
	s, c, _ := setUp(t)
	now := time.Now()
	s.Now = func() time.Time { return now }
	s.Slow = func() time.Duration { return time.Minute }
	a, err := c.Submit(context.Background(), 62, file(t, "national/2026-DEM-1_v351.xml"))
	if err != nil || a.Code != 0 {
		t.Fatal(a, err)
	}
	if b, err := c.Retrieve(context.Background(), a.Handle); err != nil || b.Code != 0 {
		t.Fatal(b, err)
	}
	now = now.Add(2 * time.Minute)
	if b, err := c.Retrieve(context.Background(), a.Handle); err != nil || b.Code < 1 || len(s.Kept()) != 1 {
		t.Fatal(b, err)
	}
	if b, err := c.Retrieve(context.Background(), "PS99999999"); err != nil || b.Code != -43 {
		t.Fatal(b, err)
	}
}

// What went wrong decides whether a file may already be there, so it has to be right.
func TestWhatWentWrong(t *testing.T) {
	s, c, _ := setUp(t)
	ctx := context.Background()
	dem := file(t, "national/2026-DEM-1_v351.xml")
	var now pretend.Trouble
	s.Trouble = func(string) pretend.Trouble { return now }
	for _, x := range []struct {
		trouble pretend.Trouble
		unsure  bool
		status  int
	}{{pretend.LostAfter, true, 0}, {pretend.LostBefore, true, 0}, {pretend.Nonsense, true, 0}, {pretend.WebError, false, 503}, {pretend.FaultWords, false, 500}} {
		now = x.trouble
		a, err := c.Submit(ctx, 62, dem)
		var f *soap.Fault
		if a != nil || errors.Is(err, soap.ErrUnsure) != x.unsure || errors.As(err, &f) != (x.status > 0) || f != nil && f.Status != x.status {
			t.Errorf("trouble %d: %+v %v", x.trouble, a, err)
		}
	}
	now = pretend.None
	if a, err := c.Submit(ctx, 62, dem); err != nil || a.Code != -11 {
		t.Errorf("after a lost answer the state should say it has the file: %+v %v", a, err)
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	x := *c
	x.URL = "http://" + l.Addr().String()
	l.Close()
	if _, err := x.Submit(ctx, 62, dem); !errors.Is(err, soap.ErrNotSent) {
		t.Errorf("nobody there: %v", err)
	}
	x.URL = "https://no-such-place.invalid/"
	x.HTTP = nil
	if _, err := x.Submit(ctx, 62, dem); err == nil || strings.Contains(err.Error(), "p<&") {
		t.Errorf("no such place: %v", err)
	}
	for _, bad := range []string{"http://state.example.gov/ws", "ftp://x/", "", "https://a:b@state.example.gov/", "state.example.gov"} {
		x.URL = bad
		if _, err := x.Submit(ctx, 62, dem); !errors.Is(err, soap.ErrNotSent) {
			t.Errorf("%q was used: %v", bad, err)
		}
	}
	if _, err := c.Submit(ctx, 62, []byte("not xml")); err == nil {
		t.Error("sent something that is not XML")
	}

	// A service that moves must not get the chart at its new address.
	got := 0
	there := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { got++ }))
	defer there.Close()
	moved := httptest.NewServer(http.RedirectHandler(there.URL, http.StatusTemporaryRedirect))
	defer moved.Close()
	x.URL, x.HTTP = moved.URL, soap.NewHTTP(time.Minute)
	if _, err := x.Submit(ctx, 62, dem); err == nil || got != 0 {
		t.Errorf("followed to another address: %v, %d requests", err, got)
	}
}

// Other states' programs write the same answer in other ways.
func TestOtherWaysToAnswer(t *testing.T) {
	const svrl = `<svrl:schematron-output xmlns:svrl="http://purl.oclc.org/dsdl/svrl"><svrl:failed-assert id="tx_1" role="[WARNING]" location="/*:EMSDataSet[1]/*:Header[1]/*:PatientCareReport[1]/*:eVitals[1]/*:eVitals.VitalGroup[2]/*:eVitals.06[1]"><svrl:text>Say the pressure.</svrl:text></svrl:failed-assert></svrl:schematron-output>`
	esc := strings.NewReplacer("<", "&lt;", ">", "&gt;", "&", "&amp;").Replace(svrl)
	for name, in := range map[string]string{
		"prefixes":     `<ns2:SubmitDataResponse xmlns:ns2="http://ws.nemsis.org/"><ns2:requestType>SubmitData</ns2:requestType><ns2:requestHandle> 77 </ns2:requestHandle><ns2:statusCode> 3 </ns2:statusCode><ns2:reports><ns2:xmlValidationErrorReport><ns2:totalErrorCount>0</ns2:totalErrorCount></ns2:xmlValidationErrorReport><ns2:schematronReport><ns2:completeSchematronReport><ns2:completeReport><ns2:payloadOfXmlElement>` + svrl + `</ns2:payloadOfXmlElement></ns2:completeReport></ns2:completeSchematronReport></ns2:schematronReport></ns2:reports></ns2:SubmitDataResponse>`,
		"text":         `<SubmitDataResponse xmlns="http://ws.nemsis.org/"><requestHandle>77</requestHandle><statusCode>3</statusCode><reports><schematronReport><completeSchematronReport><completeReport>` + esc + `</completeReport></completeSchematronReport></schematronReport></reports></SubmitDataResponse>`,
		"no namespace": `<SubmitDataResponse><statusCode>3</statusCode><requestHandle>77</requestHandle>` + svrl + `</SubmitDataResponse>`,
	} {
		web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `<x:Envelope xmlns:x="http://schemas.xmlsoap.org/soap/envelope/"><x:Body>`+in+`</x:Body></x:Envelope>`)
		}))
		c := &soap.Client{URL: web.URL}
		a, err := c.Submit(context.Background(), 61, []byte("<EMSDataSet/>"))
		web.Close()
		if err != nil || a.Code != 3 || a.Handle != "77" || len(a.Messages) != 1 || a.Messages[0].Text != "Say the pressure." || a.Messages[0].Level != "warning" || !slices.Equal(a.Messages[0].Fields, []string{"eVitals.06"}) {
			t.Errorf("%s: %+v %v", name, a, err)
		}
	}
}
