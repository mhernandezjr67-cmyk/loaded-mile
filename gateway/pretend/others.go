package pretend

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Carrier is a made-up mail and fax service.
type Carrier struct {
	Now func() time.Time

	mu     sync.Mutex
	r      *rand.Rand
	Jobs   map[string]*Job // by key
	refs   map[string]*Job
	Faults float64
	Script map[string][]string // for one fax number or first address line: what happens on each try
	tries  map[string]int
}

type Job struct {
	Key, Ref, Channel, To, SHA string
	Pages                      int
	State                      string
	Arrived                    int // pages
	At                         time.Time
	Looks, Handed              int
}

func NewCarrier(seed uint64, now func() time.Time) *Carrier {
	return &Carrier{Now: now, r: rand.New(rand.NewPCG(seed, 9)), Jobs: map[string]*Job{}, refs: map[string]*Job{}, Script: map[string][]string{}, tries: map[string]int{}}
}

func (c *Carrier) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.Method == "POST" {
		var in struct {
			Key, Channel, To, PDF string
			Pages                 int
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			http.Error(w, "unreadable", 400)
			return
		}
		doc, err := base64.StdEncoding.DecodeString(in.PDF)
		if err != nil || !strings.HasPrefix(string(doc), "%PDF-") || strings.Count(string(doc), "/Type /Page ") != in.Pages {
			http.Error(w, "that is not a PDF with so many pages", 400)
			return
		}
		sum := sha256.Sum256(doc)
		j := c.Jobs[in.Key]
		if j == nil {
			j = &Job{Key: in.Key, Ref: fmt.Sprintf("JOB%06d", len(c.Jobs)+1), Channel: in.Channel, To: in.To, SHA: hex.EncodeToString(sum[:]), Pages: in.Pages}
			c.Jobs[in.Key], c.refs[j.Ref] = j, j
			to, _, _ := strings.Cut(in.To, "\n")
			end := "delivered"
			if s := c.Script[to]; len(s) > 0 {
				letter, _, _ := strings.Cut(in.Key, "/")
				end = s[min(c.tries[letter+to], len(s)-1)]
				c.tries[letter+to]++
			}
			j.State, j.Arrived, j.At = end, in.Pages, c.Now()
			if end == "partial" {
				j.State, j.Arrived = "delivered", in.Pages-1
			}
		} else if j.SHA != hex.EncodeToString(sum[:]) || j.To != in.To {
			http.Error(w, "this key was used for another letter", 409)
			return
		}
		j.Handed++
		if c.r.Float64() < c.Faults { // it took the letter, and its answer got lost
			if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
				conn.Close()
			}
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"ref": j.Ref})
		return
	}
	j := c.refs[strings.TrimPrefix(r.URL.Path, "/jobs/")]
	if j == nil {
		http.Error(w, "no such job", 404)
		return
	}
	j.Looks++
	if j.Looks == 1 && c.r.IntN(4) == 0 {
		json.NewEncoder(w).Encode(map[string]any{"state": "queued"})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"state": j.State, "pages": j.Arrived, "at": j.At, "why": map[string]string{"returned": "no such address"}[j.State]})
}

// Entry is one movement at the pretend bank. Money out is negative.
type Entry struct {
	Day   string
	Cents int64
	Type  string // BAI2 type code
	Trace string
	Check string
	Words string
	ID    string // for OFX
}

func (e Entry) text() string {
	t := e.Words
	if e.Trace != "" {
		t = strings.TrimSpace(t+" ") + " TRN*1*" + e.Trace + "*1999999999~"
	}
	return t
}

// BAI2 writes one previous-day file.
func BAI2(account, day string, list []Entry) []byte {
	yy := strings.ReplaceAll(day, "-", "")[2:]
	acct := []string{"03," + account + ",USD,010,500000,,Z/", "88,015,450000,,Z/"}
	sum, n := int64(950000), 2
	for i, e := range list {
		amount := e.Cents
		if amount < 0 {
			amount = -amount
		}
		sum += amount
		funds := []string{"Z", "", "0", "V," + yy + ",0000", "S," + fmt.Sprint(amount) + ",0,0", "D,1,1," + fmt.Sprint(amount)}[i%6]
		text := e.text()
		line := fmt.Sprintf("16,%s,%d,%s,%s,%s,", e.Type, amount, funds, "", e.Check)
		if len(text) > 30 { // long texts run on in 88 records, cut anywhere
			acct = append(acct, line+text[:22], "88,"+text[22:])
			n += 2
		} else {
			acct = append(acct, line+text)
			n++
		}
	}
	n++
	acct = append(acct, fmt.Sprintf("49,%d,%d/", sum, n))
	out := append([]string{"01,PRETENDBK,LOADEDMILE," + yy + ",0600,1,,,2/", "02,LOADEDMILE,PRETENDBK,1," + yy + ",,USD,2/"}, acct...)
	out = append(out, fmt.Sprintf("98,%d,1,%d/", sum, n+2), fmt.Sprintf("99,%d,1,%d/", sum, n+4))
	return []byte(strings.Join(out, "\r\n") + "\r\n")
}

// OFX writes the old kind, whose fields are never closed.
func OFX(account string, list []Entry) []byte {
	var b strings.Builder
	b.WriteString("OFXHEADER:100\r\nDATA:OFXSGML\r\nVERSION:102\r\n\r\n<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>000000000<ACCTID>" + account + "<ACCTTYPE>CHECKING</BANKACCTFROM><BANKTRANLIST><DTSTART>20260101<DTEND>20261231")
	for _, e := range list {
		sign := ""
		c := e.Cents
		if c < 0 {
			sign, c = "-", -c
		}
		fmt.Fprintf(&b, "\r\n<STMTTRN><TRNTYPE>%s<DTPOSTED>%s120000[-6:CST]<TRNAMT>%s%d.%02d<FITID>%s", map[bool]string{true: "DEBIT", false: "CREDIT"}[sign != ""], strings.ReplaceAll(e.Day, "-", ""), sign, c/100, c%100, e.ID)
		if e.Check != "" {
			b.WriteString("<CHECKNUM>" + e.Check)
		}
		b.WriteString("<NAME>PAYMENT &amp; CO<MEMO>" + e.text() + "</STMTTRN>")
	}
	b.WriteString("\r\n</BANKTRANLIST><LEDGERBAL><BALAMT>1.00<DTASOF>20261231</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>\r\n")
	return []byte(b.String())
}
