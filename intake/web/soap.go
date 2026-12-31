package web

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"loadedmile/intake/desk"
	"loadedmile/intake/nemsis"
)

// The codes of the NEMSIS web service.
const (
	codeOK         = 1
	codeWarning    = 5
	codeSomeTaken  = 101 // our own: some reports were taken and others not
	codeSignIn     = -1
	codeOperation  = -2
	codeAgency     = -3
	codeValue      = -4
	codeMismatch   = -5
	codeSameFile   = -11
	codeStructure  = -12
	codeContent    = -16
	codeServer     = -20
	codeTooLarge   = -30
	codeLimitOK    = 51
	codeNoHandle   = -42
	codeNeverKnown = -43
)

const maxEnvelope = desk.MaxFile + 1<<20

type request struct {
	Operation string
	Fields    map[string]string
	Payload   []byte
}

var errEnvelope = errors.New("this is not a SOAP request")

// readEnvelope takes a SOAP 1.1 or 1.2 request apart. The file inside is cut out
// byte for byte, so that line numbers in our answer fit what was sent.
func readEnvelope(b []byte) (*request, error) {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Entity = map[string]string{}
	d.CharsetReader = func(charset string, in io.Reader) (io.Reader, error) {
		if c := strings.ToLower(charset); c == "utf-8" || c == "us-ascii" {
			return in, nil
		}
		return nil, fmt.Errorf("the letters are written as %q; send UTF-8", charset)
	}
	q := &request{Fields: map[string]string{}}
	var path []string
	var text strings.Builder
	for {
		start := d.InputOffset()
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errEnvelope, err)
		}
		switch e := tok.(type) {
		case xml.Directive:
			return nil, fmt.Errorf("%w: a DOCTYPE is not allowed", errEnvelope)
		case xml.StartElement:
			n := e.Name.Local
			if len(path) == 0 && n != "Envelope" || len(path) > 12 {
				return nil, errEnvelope
			}
			if len(path) == 2 && path[1] == "Body" {
				q.Operation = strings.TrimSuffix(n, "Request")
			}
			if len(path) > 0 && path[len(path)-1] == "payloadOfXmlElement" {
				if q.Payload != nil {
					return nil, fmt.Errorf("%w: more than one file in the payload", errEnvelope)
				}
				if err := d.Skip(); err != nil {
					return nil, fmt.Errorf("%w: %v", errEnvelope, err)
				}
				q.Payload = b[start:d.InputOffset()]
				continue
			}
			path = append(path, n)
			text.Reset()
		case xml.CharData:
			text.Write(e)
		case xml.EndElement:
			n := path[len(path)-1]
			if s := strings.TrimSpace(text.String()); n == "payloadOfXmlElement" && q.Payload == nil && strings.HasPrefix(s, "<") {
				q.Payload = []byte(s) // some programs send the file as text
			} else if len(path) == 4 && path[1] == "Body" {
				q.Fields[n] = s
			}
			path = path[:len(path)-1]
			text.Reset()
		}
	}
	if q.Operation == "" {
		return nil, errEnvelope
	}
	return q, nil
}

func esc(s string) string {
	var w strings.Builder
	xml.EscapeText(&w, []byte(s)) //nolint:errcheck // a builder does not fail
	return w.String()
}

const envelope = `<?xml version="1.0" encoding="UTF-8"?>
<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"><soapenv:Body>%s</soapenv:Body></soapenv:Envelope>
`

func soapAnswer(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, envelope, body) //nolint:errcheck // the caller has gone
}

func soapFault(w http.ResponseWriter, status int, who, text string) {
	soapAnswer(w, status, "<soapenv:Fault><faultcode>soapenv:"+who+"</faultcode><faultstring>"+esc(text)+"</faultstring></soapenv:Fault>")
}

// nemsisService is the web service every certified charting product knows how to
// send to, as the NEMSIS project describes it.
func (s *Server) nemsisService(w http.ResponseWriter, r *http.Request) {
	if !s.Private(r) {
		soapFault(w, http.StatusForbidden, "Client", "Passwords and patient records are only taken over HTTPS.")
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEnvelope))
	if err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			soapAnswer(w, http.StatusOK, submitAnswer("", codeTooLarge, ""))
			return
		}
		soapFault(w, http.StatusBadRequest, "Client", "The request was cut off.")
		return
	}
	q, err := readEnvelope(b)
	if err != nil {
		soapFault(w, http.StatusInternalServerError, "Client", err.Error())
		return
	}
	answer := map[string]func(string, int, string) string{"SubmitData": submitAnswer, "RetrieveStatus": statusAnswer, "QueryLimit": limitAnswer}[q.Operation]
	if answer == nil {
		soapFault(w, http.StatusInternalServerError, "Client", "There is no operation "+q.Operation+" here.")
		return
	}
	if q.Fields["requestType"] != "" && q.Fields["requestType"] != q.Operation {
		soapAnswer(w, http.StatusOK, answer("", codeMismatch, ""))
		return
	}
	who, err := s.Door.SignIn(r.Context(), "sender", q.Fields["username"], q.Fields["password"])
	if errors.Is(err, desk.ErrSignIn) {
		soapAnswer(w, http.StatusOK, answer("", codeSignIn, ""))
		return
	}
	if err != nil {
		slog.Error("the web service could not check a sign-in", "error", err)
		soapAnswer(w, http.StatusOK, answer("", codeServer, ""))
		return
	}
	switch q.Operation {
	case "QueryLimit":
		soapAnswer(w, http.StatusOK, limitAnswer("", codeLimitOK, ""))
	case "RetrieveStatus":
		s.soapStatus(w, r, q, who)
	case "SubmitData":
		s.soapSubmit(w, r, q, who)
	}
}

func (s *Server) soapSubmit(w http.ResponseWriter, r *http.Request, q *request, who *desk.Program) {
	schema, version := q.Fields["requestDataSchema"], q.Fields["schemaVersion"]
	if schema != "61" && schema != "62" || !slices.Contains([]string{"3.4", "3.4.0", "3.5", "3.5.0", "3.5.1"}, version) {
		soapAnswer(w, http.StatusOK, submitAnswer("", codeValue, serverReport("Send requestDataSchema 61 (EMSDataSet) or 62 (DEMDataSet) with schemaVersion 3.4.0, 3.5.0 or 3.5.1.")))
		return
	}
	if q.Payload == nil {
		soapAnswer(w, http.StatusOK, submitAnswer("", codeValue, serverReport("There is no file in submitPayload.")))
		return
	}
	in := desk.Incoming{Channel: "web_service", Sender: who.Username, Name: "web service", Allowed: who.Agencies, Body: q.Payload}
	if slices.Contains(who.Agencies, q.Fields["organization"]) {
		in.Agency = q.Fields["organization"]
	}
	got, err := s.Desk.Receive(r.Context(), in)
	if err != nil {
		slog.Error("the web service could not take a file", "sender", who.Username, "error", err)
		soapAnswer(w, http.StatusOK, submitAnswer("", codeServer, serverReport("The file could not be kept. Send it again later.")))
		return
	}
	if got.Kind == "EMSDataSet" && schema == "62" || got.Kind == "DEMDataSet" && schema == "61" {
		// The file is what it is; the number beside it was wrong. It has been taken.
		slog.Warn("a sender names the wrong schema", "sender", who.Username, "schema", schema, "kind", got.Kind)
	}
	handle := ""
	if got.Handle != 0 {
		handle = strconv.FormatInt(got.Handle, 10)
	}
	soapAnswer(w, http.StatusOK, submitAnswer(handle, soapCode(got), reports(got)))
}

func (s *Server) soapStatus(w http.ResponseWriter, r *http.Request, q *request, who *desk.Program) {
	handle := q.Fields["requestHandle"]
	n, err := strconv.ParseInt(handle, 10, 64)
	if err != nil {
		soapAnswer(w, http.StatusOK, statusAnswer(handle, codeNoHandle, ""))
		return
	}
	got, agency, err := s.Desk.Result(r.Context(), n)
	var p desk.Problem
	switch {
	case errors.As(err, &p), err == nil && !slices.Contains(who.Agencies, agency):
		soapAnswer(w, http.StatusOK, statusAnswer(handle, codeNeverKnown, ""))
	case err != nil:
		slog.Error("the web service could not find a result", "error", err)
		soapAnswer(w, http.StatusOK, statusAnswer(handle, codeServer, ""))
	default:
		soapAnswer(w, http.StatusOK, statusAnswer(handle, soapCode(got), reports(got)))
	}
}

// soapCode puts a receipt into the service's codes. "Taken" is what counts for the
// sender: a question for our own people is a warning, not a failure.
func soapCode(r *desk.Receipt) int {
	switch r.Code {
	case "broken":
		return codeStructure
	case "refused":
		return codeContent
	case "no_agency", "not_allowed":
		return codeAgency
	case "repeated":
		return codeSameFile
	}
	asks := false
	for _, o := range r.Reports {
		if o.Result == "refused" {
			return codeSomeTaken
		}
		asks = asks || o.Status == desk.Waiting
	}
	if asks {
		return codeWarning
	}
	return codeOK
}

func submitAnswer(handle string, code int, reports string) string {
	return fmt.Sprintf(`<SubmitDataResponse xmlns="http://ws.nemsis.org/"><requestType>SubmitData</requestType><requestHandle>%s</requestHandle><statusCode>%d</statusCode>%s</SubmitDataResponse>`, esc(handle), code, wrap("reports", reports))
}

func statusAnswer(handle string, code int, reports string) string {
	result := ""
	if reports != "" {
		result = "<retrieveResult>" + wrap("retrieveSubmitStatus", reports) + "</retrieveResult>"
	}
	return fmt.Sprintf(`<RetrieveStatusResponse xmlns="http://ws.nemsis.org/"><requestType>RetrieveStatus</requestType><statusCode>%d</statusCode><requestHandle>%s</requestHandle><originalRequestType>SubmitData</originalRequestType>%s</RetrieveStatusResponse>`, code, esc(handle), result)
}

func limitAnswer(_ string, code int, _ string) string {
	limit := desk.MaxFile / 1024
	if code < 0 {
		limit = code
	}
	return fmt.Sprintf(`<QueryLimitResponse xmlns="http://ws.nemsis.org/"><requestType>QueryLimit</requestType><limit>%d</limit><statusCode>%d</statusCode></QueryLimitResponse>`, limit, code)
}

func wrap(name, inside string) string {
	if inside == "" {
		return ""
	}
	return "<" + name + ">" + inside + "</" + name + ">"
}

func serverReport(text string) string {
	return "<serverErrorReport><serverErrorMessage>" + esc(text) + "</serverErrorMessage></serverErrorReport><xmlValidationErrorReport><totalErrorCount>0</totalErrorCount></xmlValidationErrorReport>"
}

// reports writes what is wrong with a file the way the service's description asks.
func reports(r *desk.Receipt) string {
	var w strings.Builder
	if r.Reason != "" && len(r.Faults) == 0 && r.Code != "ok" {
		w.WriteString("<serverErrorReport><serverErrorMessage>" + esc(r.Reason) + "</serverErrorMessage></serverErrorReport>")
	}
	faults := slices.Clone(r.Faults)
	for _, o := range r.Reports {
		faults = append(faults, o.Faults...)
	}
	fmt.Fprintf(&w, "<xmlValidationErrorReport><totalErrorCount>%d</totalErrorCount>", len(faults))
	for _, f := range faults[:min(len(faults), 100)] {
		w.WriteString(fault(f))
	}
	w.WriteString("</xmlValidationErrorReport>")
	return w.String()
}

func fault(f nemsis.Fault) string {
	if f.Element == "" {
		return fmt.Sprintf("<xmlError><desc>%s</desc><xmlGeneralErrorList><errorMessage>line %d</errorMessage></xmlGeneralErrorList></xmlError>", esc(f.Text), f.Line)
	}
	return fmt.Sprintf("<xmlError><desc>%s</desc><failedElementList><xmlElementInfo><elementName>%s</elementName><elementLocation><line>%d</line></elementLocation></xmlElementInfo></failedElementList></xmlError>", esc(f.Text), esc(f.Element), f.Line)
}

// Private says whether a request came in a way nobody else can read: over HTTPS, from this
// machine, or through a door in front of us that says it was HTTPS.
func (s *Server) Private(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	if s.BehindHTTPS {
		return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
