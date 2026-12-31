// Package pretend is a made-up state that speaks the NEMSIS web service on this
// computer. It checks what it gets with the official schemas and rules when they are
// here, answers as the NEMSIS guide says, and can be told to have bad days.
package pretend

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"loadedmile/state/nemsis"
	"loadedmile/state/official"
)

// Trouble is something that goes wrong with one request.
type Trouble int

// The kinds of trouble.
const (
	None       Trouble = iota
	LostBefore         // the connection drops before anything was read
	LostAfter          // the file is taken, and the answer is lost
	Busy               // the service says it had a problem
	WebError           // the web server answers 503 with a page of HTML
	Nonsense           // the answer is not SOAP
	FaultWords         // a SOAP fault
	Forgets            // RetrieveStatus no longer knows the receipt
)

// Kept is the newest accepted copy of one file.
type Kept struct {
	Kind    string    `json:"kind"` // agency or chart
	Key     string    `json:"key"`  // the agency number, or the care report's UUID
	Agency  string    `json:"agency"`
	Hash    string    `json:"hash"`
	At      time.Time `json:"at"`
	Copies  int       `json:"copies"` // how many different ones were taken
	Handle  string    `json:"handle"`
	Payload []byte    `json:"-"`
}

type job struct {
	handle, org, hash string
	code              int
	ready             time.Time
	reports           string
	keep              []Kept
}

// Server is the state.
type Server struct {
	Users       map[string]string // user name to password
	Orgs        map[string]string // user name to the one organization it may send for
	KB          int               // the largest message; 0 for no limit
	NeedsAgency bool              // care reports wait until the agency's own data has come
	Slow        func() time.Duration
	Trouble     func(kind string) Trouble // nil for none
	Checker     *official.Checker         // nil: only this program's own checks
	Now         func() time.Time

	mu    sync.Mutex
	jobs  map[string]*job
	kept  map[string]*Kept
	next  int
	Asked map[string]int // requests by kind, for tests
	Codes map[int]int    // answers by code
}

const wsNS = "http://ws.nemsis.org/"

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Kept lists what the state has, in order of key.
func (s *Server) Kept() []Kept {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settle()
	out := []Kept{}
	for _, k := range s.kept {
		out = append(out, *k)
	}
	slices.SortFunc(out, func(a, b Kept) int { return strings.Compare(a.Kind+a.Key, b.Kind+b.Key) })
	return out
}

// settle files what has been worked on long enough. The caller holds the lock.
func (s *Server) settle() {
	if s.kept == nil {
		s.jobs, s.kept, s.Asked, s.Codes = map[string]*job{}, map[string]*Kept{}, map[string]int{}, map[int]int{}
	}
	handles := []string{}
	for h, j := range s.jobs {
		if j.keep != nil && !s.now().Before(j.ready) {
			handles = append(handles, h)
		}
	}
	slices.Sort(handles)
	for _, h := range handles {
		j := s.jobs[h]
		for _, k := range j.keep {
			id := k.Kind + " " + k.Key
			k.Copies = 1
			if was := s.kept[id]; was != nil {
				k.Copies = was.Copies + 1
				if was.Handle > k.Handle { // an older one finished later
					was.Copies++
					continue
				}
			}
			s.kept[id] = &k
		}
		j.keep = nil
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == "GET" && r.URL.Path == "/healthz":
		fmt.Fprintln(w, `{"ok": true, "part": "pretend-state"}`)
		return
	case r.Method == "GET" && r.URL.Path == "/received":
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"received": s.Kept()}) //nolint:errcheck // the reader has gone away
		return
	case r.Method != "POST":
		http.Error(w, "This is a pretend state. Send SOAP to it, or open /received.", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 256<<20))
	if err != nil {
		return
	}
	n, err := nemsis.Read(bytes.NewReader(body))
	var q *nemsis.Node
	if err == nil && n.Name == "Envelope" && n.One("Body") != nil && len(n.One("Body").Kids) == 1 {
		q = n.One("Body").Kids[0]
	}
	if q == nil || q.Space != wsNS {
		fault(w, "soapenv:Client", "This is not a NEMSIS web service request.")
		return
	}
	kind := strings.TrimSuffix(q.Name, "Request")
	trouble := None
	if s.Trouble != nil {
		trouble = s.Trouble(kind)
	}
	switch trouble {
	case LostBefore:
		panic(http.ErrAbortHandler)
	case WebError:
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, "<html><body><h1>503 Service Unavailable</h1><br></body></html>")
		return
	case FaultWords:
		fault(w, "soapenv:Server", "Object reference not set to an instance of an object.")
		return
	}
	s.mu.Lock()
	s.settle()
	s.Asked[kind]++
	s.mu.Unlock()
	code := s.privilege(q, kind)
	var out string
	switch kind {
	case "SubmitData":
		out = s.submit(r.Context(), q, body, code, trouble)
	case "RetrieveStatus":
		out = s.retrieve(q, code, trouble)
	case "QueryLimit":
		kb := s.KB
		if kb == 0 {
			kb = 102400
		}
		if code == 0 {
			code = 51
		}
		if trouble == Busy {
			code = -50
		}
		if code < 0 {
			kb = -1
		}
		out = fmt.Sprintf(`<QueryLimitResponse xmlns="%s"><requestType>QueryLimit</requestType><limit>%d</limit><statusCode>%d</statusCode></QueryLimitResponse>`, wsNS, kb, code)
		s.count(code)
	default:
		fault(w, "soapenv:Client", "There is no operation "+q.Name)
		return
	}
	switch trouble {
	case LostAfter:
		panic(http.ErrAbortHandler)
	case Nonsense:
		fmt.Fprint(w, "OK")
		return
	}
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><S:Envelope xmlns:S="http://schemas.xmlsoap.org/soap/envelope/"><S:Body>%s</S:Body></S:Envelope>`, out)
}

func (s *Server) count(code int) {
	s.mu.Lock()
	s.Codes[code]++
	s.mu.Unlock()
}

func fault(w http.ResponseWriter, code, words string) {
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	fmt.Fprintf(w, `<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"><soapenv:Body><soapenv:Fault><faultcode>%s</faultcode><faultstring>%s</faultstring></soapenv:Fault></soapenv:Body></soapenv:Envelope>`, code, esc(words))
}

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s)) //nolint:errcheck // a Builder never fails
	return b.String()
}

func (s *Server) privilege(q *nemsis.Node, kind string) int {
	user := q.Value("username")
	if p, ok := s.Users[user]; !ok || p != q.Value("password") {
		return -1
	}
	if o, ok := s.Orgs[user]; ok && o != q.Value("organization") {
		return -3
	}
	if q.Value("requestType") != kind {
		return -4
	}
	return 0
}

func response(kind, handle string, code int, inside string) string {
	switch kind {
	case "RetrieveStatus":
		if inside != "" {
			inside = "<retrieveResult><retrieveSubmitStatus>" + inside + "</retrieveSubmitStatus></retrieveResult>"
		}
		return fmt.Sprintf(`<RetrieveStatusResponse xmlns="%s"><requestType>RetrieveStatus</requestType><statusCode>%d</statusCode><requestHandle>%s</requestHandle><originalRequestType>SubmitData</originalRequestType>%s</RetrieveStatusResponse>`, wsNS, code, esc(handle), inside)
	}
	if inside != "" {
		inside = "<reports>" + inside + "</reports>"
	}
	return fmt.Sprintf(`<SubmitDataResponse xmlns="%s"><requestType>SubmitData</requestType><requestHandle>%s</requestHandle><statusCode>%d</statusCode>%s</SubmitDataResponse>`, wsNS, esc(handle), code, inside)
}

func (s *Server) submit(ctx context.Context, q *nemsis.Node, body []byte, code int, trouble Trouble) string {
	s.mu.Lock()
	s.next++
	handle := fmt.Sprintf("PS%08d", s.next)
	s.mu.Unlock()
	refuse := func(code int, reports string) string {
		s.count(code)
		return response("SubmitData", handle, code, reports)
	}
	if code != 0 {
		return refuse(code, "")
	}
	if trouble == Busy {
		return refuse(-20, "")
	}
	if s.KB > 0 && len(body) > s.KB*1024 {
		return refuse(-30, "")
	}
	want := map[string]string{"61": "EMSDataSet", "62": "DEMDataSet", "65": "StateDataSet"}[q.Value("requestDataSchema")]
	if want == "" {
		return refuse(-4, "")
	}
	if v := q.Value("schemaVersion"); v != "3.5.1" {
		return refuse(-5, "")
	}
	payload, err := inside(body)
	inner := q.One("submitPayload", "payloadOfXmlElement")
	if err != nil || inner == nil || len(inner.Kids) != 1 {
		return refuse(-4, "")
	}
	file := inner.Kids[0]
	if file.Name != want {
		return refuse(-5, "")
	}
	sum := sha256.Sum256(payload)
	j := &job{handle: handle, org: q.Value("organization"), hash: hex.EncodeToString(sum[:])}
	s.mu.Lock()
	for _, o := range s.jobs {
		if o.hash == j.hash && o.org == j.org && (o.code > 0 || o.code == 0) {
			s.mu.Unlock()
			return refuse(-11, "")
		}
	}
	s.mu.Unlock()
	j.code, j.reports, err = s.judge(ctx, payload, file)
	if err != nil {
		return refuse(-20, "<serverErrorReport><serverErrorMessage>"+esc(err.Error())+"</serverErrorMessage></serverErrorReport><xmlValidationErrorReport><totalErrorCount>0</totalErrorCount></xmlValidationErrorReport>")
	}
	if j.code > 0 {
		j.keep = s.sort(file, payload, handle, j.hash)
	}
	j.ready = s.now()
	if s.Slow != nil {
		j.ready = j.ready.Add(s.Slow())
	}
	s.mu.Lock()
	s.jobs[handle] = j
	now := s.now()
	s.settle()
	s.mu.Unlock()
	if now.Before(j.ready) {
		s.count(0)
		return response("SubmitData", handle, 0, "")
	}
	s.count(j.code)
	return response("SubmitData", handle, j.code, j.reports)
}

func (s *Server) retrieve(q *nemsis.Node, code int, trouble Trouble) string {
	handle := q.Value("requestHandle")
	out := func(code int, reports string) string {
		s.count(code)
		return response("RetrieveStatus", handle, code, reports)
	}
	if code != 0 {
		return out(code, "")
	}
	if trouble == Busy {
		return out(-20, "")
	}
	if trouble == Forgets {
		return out(-41, "")
	}
	if !strings.HasPrefix(handle, "PS") {
		return out(-42, "")
	}
	s.mu.Lock()
	s.settle()
	j := s.jobs[handle]
	s.mu.Unlock()
	switch {
	case j == nil || j.org != q.Value("organization"):
		return out(-43, "")
	case s.now().Before(j.ready):
		return out(0, "")
	}
	return out(j.code, j.reports)
}

// inside cuts the sent file out of the message, as it was written.
func inside(body []byte) ([]byte, error) {
	d := xml.NewDecoder(bytes.NewReader(body))
	from := int64(-1)
	for {
		at := d.InputOffset()
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch t := t.(type) {
		case xml.StartElement:
			if t.Name.Local == "payloadOfXmlElement" && from < 0 {
				from = d.InputOffset()
			}
		case xml.EndElement:
			if t.Name.Local == "payloadOfXmlElement" {
				return bytes.TrimSpace(body[from:at]), nil
			}
		}
	}
}

// sort says what an accepted file replaces.
func (s *Server) sort(file *nemsis.Node, payload []byte, handle, hash string) []Kept {
	at := s.now()
	out := []Kept{}
	switch file.Name {
	case "DEMDataSet":
		for _, r := range file.All("DemographicReport", "dAgency") {
			out = append(out, Kept{Kind: "agency", Key: r.Value("dAgency.02"), Agency: r.Value("dAgency.02"), Hash: hash, At: at, Handle: handle, Payload: payload})
		}
	case "EMSDataSet":
		for _, h := range file.All("Header") {
			for _, p := range h.All("PatientCareReport") {
				out = append(out, Kept{Kind: "chart", Key: p.Attr("UUID"), Agency: h.Value("DemographicGroup", "dAgency.02"), Hash: hash, At: at, Handle: handle, Payload: payload})
			}
		}
	}
	return out
}

func structureReport(e []official.Finding) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<xmlValidationErrorReport><totalErrorCount>%d</totalErrorCount>", len(e))
	for _, f := range e {
		if f.Line > 0 {
			fmt.Fprintf(&b, "<xmlError><desc>%s</desc><failedElementList><xmlElementInfo><elementName>%s</elementName><elementLocation><line>%d</line></elementLocation></xmlElementInfo></failedElementList></xmlError>", esc(f.Message), esc(quotedName(f.Message)), f.Line)
		} else {
			fmt.Fprintf(&b, "<xmlError><desc>The file does not fit the schema.</desc><xmlGeneralErrorList><errorMessage>%s</errorMessage></xmlGeneralErrorList></xmlError>", esc(f.Message))
		}
	}
	b.WriteString("</xmlValidationErrorReport>")
	return b.String()
}

func quotedName(s string) string {
	if _, rest, ok := strings.Cut(s, "'"); ok {
		name, _, _ := strings.Cut(rest, "'")
		return name
	}
	return "unknown"
}

func (s *Server) judge(ctx context.Context, payload []byte, file *nemsis.Node) (int, string, error) {
	var structure []official.Finding
	var svrl []string
	fatal, errs, warns := 0, 0, 0
	r, err := s.Checker.Check(ctx, payload, true)
	switch {
	case errors.Is(err, official.ErrNotSetUp):
		for _, p := range nemsis.Structure(file) {
			structure = append(structure, official.Finding{Message: p.Path + ": " + p.Message})
		}
		if len(structure) > 0 {
			break
		}
		var b strings.Builder
		b.WriteString(`<svrl:schematron-output xmlns:svrl="http://purl.oclc.org/dsdl/svrl">`)
		for _, p := range nemsis.Rules(file, time.Now()) {
			role := "[WARNING]"
			if p.Level == "error" {
				role = "[ERROR]"
				errs++
			} else {
				warns++
			}
			fmt.Fprintf(&b, `<svrl:failed-assert id="%s" role="%s" location="/%s"><svrl:text>%s</svrl:text></svrl:failed-assert>`, esc(p.Rule), role, esc(p.Path), esc(p.Message))
		}
		b.WriteString(`</svrl:schematron-output>`)
		svrl = []string{b.String()}
	case err != nil:
		return 0, "", err
	default:
		structure, svrl, warns = r.Structure, r.SVRL, len(r.Warnings)
		for _, e := range r.Errors {
			if e.Level == "FATAL" {
				fatal++
			} else {
				errs++
			}
		}
	}
	reports := structureReport(structure)
	if len(structure) > 0 {
		return -12, reports, nil
	}
	reports += "<schematronReport>"
	for _, x := range svrl {
		reports += "<completeSchematronReport><completeReport><payloadOfXmlElement>" + x + "</payloadOfXmlElement></completeReport></completeSchematronReport>"
	}
	reports += "</schematronReport>"
	switch {
	case fatal > 0:
		return -13, reports, nil
	case errs > 0:
		return -14, reports, nil
	}
	if s.NeedsAgency && file.Name == "EMSDataSet" {
		s.mu.Lock()
		s.settle()
		number := file.Value("Header", "DemographicGroup", "dAgency.02")
		known := s.kept["agency "+number] != nil
		s.mu.Unlock()
		if !known {
			return -101, reports + "<customReport><reportType>Agency</reportType><customReport><payloadOfXmlElement><words>This agency has not sent its own data yet.</words></payloadOfXmlElement></customReport></customReport>", nil
		}
	}
	if warns > 0 {
		return 3, reports, nil
	}
	return 1, reports, nil
}
