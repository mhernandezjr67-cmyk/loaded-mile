// Package soap talks to a state's NEMSIS web service, as the NEMSIS V3 Web Services
// Guide and its public WSDL describe: SubmitData, RetrieveStatus and QueryLimit.
package soap

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/state/nemsis"
)

// The kinds of file, as the web service numbers them.
const (
	CareReports = 61 // EMSDataSet
	AgencyData  = 62 // DEMDataSet
	StateSetup  = 65 // StateDataSet
)

// Where a request failed decides what may be done next.
var (
	// ErrNotSent: the request never left, so the state has nothing.
	ErrNotSent = errors.New("the state's service could not be reached")
	// ErrUnsure: it may have arrived. The answer was lost or made no sense.
	ErrUnsure = errors.New("the state's answer did not arrive")
)

// Fault is a SOAP fault or an answer that is not SOAP at all.
type Fault struct {
	Status int    // of the web server
	Client bool   // it says our request was at fault
	Words  string // what it said
}

func (f *Fault) Error() string {
	if f.Words == "" {
		return fmt.Sprintf("the state's service answered with error %d", f.Status)
	}
	return "the state's service answered: " + f.Words
}

// Message is one thing the state said about a file.
type Message struct {
	Level    string   `json:"level"` // error, warning or note
	Rule     string   `json:"rule"`  // the rule's name, when it gave one
	Text     string   `json:"text"`
	Fields   []string `json:"fields"`   // like eVitals.06
	Location string   `json:"location"` // where in the file
}

// Answer is what came back for a file.
type Answer struct {
	Code     int
	Handle   string
	Messages []Message
	More     int // messages left out because there were too many
}

// Client is one agency's sign-in at one state's service.
type Client struct {
	URL, Username, Password, Organization string
	Version                               string // the schema version to name, like 3.5.1
	Extra                                 string // additionalInfo, which some states use
	HTTP                                  *http.Client
}

// Home says whether an address is on this computer.
func Home(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	h := u.Hostname()
	ip := net.ParseIP(h)
	return h == "localhost" || ip != nil && ip.IsLoopback()
}

// Allowed says why an address cannot be used, or "". Charts hold patients' names, so
// they only travel over HTTPS, except to a pretend state on this computer.
func Allowed(address string) string {
	u, err := url.Parse(address)
	switch {
	case err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http":
		return "The address should start with https://"
	case u.User != nil:
		return "The address should not have a password in it."
	case u.Scheme == "http" && !Home(address):
		return "The address must start with https://, so that nobody on the way can read a chart."
	}
	return ""
}

// NewHTTP makes a connection that refuses old encryption and never follows the
// service to another address, which could hand a chart to someone else.
func NewHTTP(limit time.Duration) *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return &http.Client{Transport: t, Timeout: limit, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s)) //nolint:errcheck // a Builder never fails
	return b.String()
}

const (
	head = `<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/" xmlns:ws="http://ws.nemsis.org/"><soapenv:Header/><soapenv:Body>`
	foot = `</soapenv:Body></soapenv:Envelope>`
)

func (c *Client) who(kind string) string {
	return "<ws:username>" + esc(c.Username) + "</ws:username><ws:password>" + esc(c.Password) + "</ws:password><ws:organization>" + esc(c.Organization) + "</ws:organization><ws:requestType>" + kind + "</ws:requestType>"
}

// Envelope wraps a file in a SubmitData request.
func (c *Client) Envelope(schema int, file []byte) ([]byte, error) {
	inside, err := bare(file)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.Grow(len(inside) + 1500)
	b.WriteString(head + "<ws:SubmitDataRequest>" + c.who("SubmitData") + "<ws:submitPayload><ws:payloadOfXmlElement>")
	b.Write(inside)
	fmt.Fprintf(&b, "</ws:payloadOfXmlElement></ws:submitPayload><ws:requestDataSchema>%d</ws:requestDataSchema><ws:schemaVersion>%s</ws:schemaVersion><ws:additionalInfo>%s</ws:additionalInfo></ws:SubmitDataRequest>", schema, esc(c.Version), esc(c.Extra))
	b.WriteString(foot)
	return b.Bytes(), nil
}

// bare is the file from its first element on, without the lines that may only stand
// at the top of a file.
func bare(file []byte) ([]byte, error) {
	d := xml.NewDecoder(bytes.NewReader(file))
	for {
		at := d.InputOffset()
		t, err := d.Token()
		if err != nil {
			return nil, fmt.Errorf("the file is not XML: %w", err)
		}
		switch t.(type) {
		case xml.StartElement:
			return bytes.TrimSpace(file[at:]), nil
		case xml.Directive:
			return nil, errors.New("the file has a document type")
		}
	}
}

// Submit sends one file.
func (c *Client) Submit(ctx context.Context, schema int, file []byte) (*Answer, error) {
	body, err := c.Envelope(schema, file)
	if err != nil {
		return nil, err
	}
	n, err := c.call(ctx, "SubmitData", body)
	if err != nil {
		return nil, err
	}
	return answer(n)
}

// Retrieve asks what became of a file sent earlier.
func (c *Client) Retrieve(ctx context.Context, handle string) (*Answer, error) {
	n, err := c.call(ctx, "RetrieveStatus", []byte(head+"<ws:RetrieveStatusRequest>"+c.who("RetrieveStatus")+"<ws:requestHandle>"+esc(handle)+"</ws:requestHandle><ws:originalRequestType>SubmitData</ws:originalRequestType><ws:additionalInfo>"+esc(c.Extra)+"</ws:additionalInfo></ws:RetrieveStatusRequest>"+foot))
	if err != nil {
		return nil, err
	}
	return answer(n)
}

// Limit asks for the largest message the service takes, in KB, and the status code.
func (c *Client) Limit(ctx context.Context) (kb, code int, err error) {
	n, err := c.call(ctx, "QueryLimit", []byte(head+"<ws:QueryLimitRequest>"+c.who("QueryLimit")+"</ws:QueryLimitRequest>"+foot))
	if err != nil {
		return 0, 0, err
	}
	code, ok := number(n, "statusCode")
	if !ok {
		return 0, 0, fmt.Errorf("%w: it had no status code", ErrUnsure)
	}
	kb, _ = number(n, "limit")
	return kb, code, nil
}

const mostAnswer = 32 << 20

func (c *Client) call(ctx context.Context, kind string, body []byte) (*nemsis.Node, error) {
	if why := Allowed(c.URL); why != "" {
		return nil, fmt.Errorf("%w: %s", ErrNotSent, why)
	}
	r, err := http.NewRequestWithContext(ctx, "POST", c.URL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotSent, err)
	}
	r.Header.Set("Content-Type", "text/xml; charset=utf-8")
	r.Header.Set("SOAPAction", `"http://ws.nemsis.org/`+kind+`"`)
	r.Header.Set("Accept", "text/xml, application/soap+xml")
	h := c.HTTP
	if h == nil {
		h = NewHTTP(5 * time.Minute)
	}
	res, err := h.Do(r)
	if err != nil {
		var op *net.OpError
		var cert *tls.CertificateVerificationError
		var dns *net.DNSError
		if errors.As(err, &op) && op.Op == "dial" || errors.As(err, &cert) || errors.As(err, &dns) {
			return nil, fmt.Errorf("%w: %v", ErrNotSent, short(err))
		}
		return nil, fmt.Errorf("%w: %v", ErrUnsure, short(err))
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, mostAnswer+1))
	if err != nil || len(b) > mostAnswer {
		return nil, fmt.Errorf("%w: it was cut off or too long", ErrUnsure)
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return nil, &Fault{Status: res.StatusCode, Client: true, Words: "the service has moved to another address (" + res.Header.Get("Location") + "). Nothing was sent there"}
	}
	n, err := nemsis.Read(bytes.NewReader(b))
	if err != nil {
		if res.StatusCode != 200 {
			return nil, &Fault{Status: res.StatusCode}
		}
		return nil, fmt.Errorf("%w: it was not SOAP", ErrUnsure)
	}
	if f := find(n, "Fault"); f != nil {
		out := &Fault{Status: res.StatusCode}
		code := textOf(f, "faultcode") + textOf(f, "Code") // SOAP 1.1 and 1.2
		out.Client = strings.Contains(code, "Client") || strings.Contains(code, "Sender")
		out.Words = clip(first(textOf(f, "faultstring"), textOf(f, "Reason"), "a fault with no words"), 500)
		return nil, out
	}
	body2 := find(n, kind+"Response")
	if body2 == nil {
		if res.StatusCode != 200 {
			return nil, &Fault{Status: res.StatusCode}
		}
		return nil, fmt.Errorf("%w: there was no %sResponse in it", ErrUnsure, kind)
	}
	return body2, nil
}

func short(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err // without the address
	}
	return err
}

func first(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return strings.TrimSpace(x)
		}
	}
	return ""
}

// find gives the first element with a name, whatever its namespace.
func find(n *nemsis.Node, name string) *nemsis.Node {
	if n.Name == name {
		return n
	}
	for _, k := range n.Kids {
		if f := find(k, name); f != nil {
			return f
		}
	}
	return nil
}

func all(n *nemsis.Node, names ...string) []*nemsis.Node {
	var out []*nemsis.Node
	n.Walk(func(x *nemsis.Node) {
		if slices.Contains(names, x.Name) {
			out = append(out, x)
		}
	})
	return out
}

func words(n *nemsis.Node) string {
	var b strings.Builder
	n.Walk(func(x *nemsis.Node) { b.WriteString(x.Text + " ") })
	return strings.Join(strings.Fields(b.String()), " ")
}

func textOf(n *nemsis.Node, name string) string {
	if f := find(n, name); f != nil {
		return words(f)
	}
	return ""
}

func number(n *nemsis.Node, name string) (int, bool) {
	v, err := strconv.Atoi(strings.TrimSpace(textOf(n, name)))
	return v, err == nil
}

func clip(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most]) + "…"
	}
	return s
}

var fieldName = regexp.MustCompile(`\b[eds][A-Z][A-Za-z]+\.[0-9]{2,3}\b`)

const mostMessages = 300

func answer(n *nemsis.Node) (*Answer, error) {
	code, ok := number(n, "statusCode")
	if !ok {
		return nil, fmt.Errorf("%w: it had no status code", ErrUnsure)
	}
	a := &Answer{Code: code, Handle: strings.TrimSpace(textOf(n, "requestHandle"))}
	add := func(m Message) {
		if len(a.Messages) >= mostMessages {
			a.More++
			return
		}
		m.Text = clip(m.Text, 1000)
		m.Location = clip(m.Location, 500)
		if m.Fields == nil {
			m.Fields = []string{}
		}
		if slices.ContainsFunc(a.Messages, func(o Message) bool {
			return o.Text == m.Text && o.Location == m.Location && o.Rule == m.Rule
		}) {
			return
		}
		a.Messages = append(a.Messages, m)
	}
	for _, e := range all(n, "serverErrorMessage") {
		add(Message{Level: "error", Text: words(e)})
	}
	for _, e := range all(n, "xmlError") {
		m := Message{Level: "error", Rule: "structure", Text: first(textOf(e, "desc"), textOf(e, "errorMessage"))}
		for _, i := range all(e, "elementName") {
			m.Fields = uniq(append(m.Fields, fieldName.FindString(i.Text)))
		}
		if l := textOf(e, "line"); l != "" {
			m.Location = "line " + l
		}
		m.Location = first(textOf(e, "xpathLocation"), m.Location)
		m.Fields = uniq(append(m.Fields, fieldName.FindAllString(m.Text, -1)...))
		add(m)
	}
	reports := all(n, "schematron-output")
	for _, p := range all(n, "completeReport", "payloadOfXmlElement") { // some services send the report as text
		if t := strings.TrimSpace(p.Text); strings.HasPrefix(t, "<") {
			if r, err := nemsis.Read(strings.NewReader(t)); err == nil {
				reports = append(reports, all(r, "schematron-output")...)
			}
		}
	}
	for _, r := range reports {
		for _, f := range all(r, "failed-assert", "successful-report") {
			m := Message{Level: level(f.Attr("role")), Rule: f.Attr("id"), Text: textOf(f, "text"), Location: tidy(f.Attr("location"))}
			for _, e := range all(f, "element") {
				at := e.Attr("location") + " " + e.Attr("name")
				if x := fieldName.FindAllString(at, -1); len(x) > 0 {
					m.Fields = uniq(append(m.Fields, x[len(x)-1]))
				}
			}
			if len(m.Fields) == 0 {
				m.Fields = lastName(m.Location)
			}
			add(m)
		}
	}
	for _, r := range all(n, "customReport") {
		kind := find(r, "reportType")
		if kind == nil {
			continue // the inner element has the same name
		}
		said := []string{}
		for _, p := range r.Kids {
			if p != kind {
				said = append(said, words(p))
			}
		}
		add(Message{Level: "note", Rule: clip(words(kind), 80), Text: first(strings.Join(said, " "), words(kind))})
	}
	return a, nil
}

var (
	spaceTest = regexp.MustCompile(`\[namespace-uri\(\)=[^\]]*\]`)
	prefixes  = regexp.MustCompile(`(^|/)(\*|[A-Za-z][\w.-]*):`)
)

// tidy makes a rule report's location short enough to read.
func tidy(at string) string {
	return prefixes.ReplaceAllString(spaceTest.ReplaceAllString(at, ""), "$1")
}

func lastName(at string) []string {
	at = at[strings.LastIndex(at, "/")+1:]
	at, _, _ = strings.Cut(at, "[")
	if at == "" {
		return []string{}
	}
	return []string{at}
}

func uniq(s []string) []string {
	out := []string{}
	for _, x := range s {
		if x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func level(role string) string {
	if strings.Contains(strings.ToUpper(role), "WARN") {
		return "warning"
	}
	return "error" // the guide's levels are FATAL, ERROR and WARNING
}
