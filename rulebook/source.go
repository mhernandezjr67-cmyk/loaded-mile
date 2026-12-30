package rulebook

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/ledongthuc/pdf"
)

// Source is one official page or file the rules rest on.
type Source struct {
	SourceID  string `json:"source_id"`
	Title     string `json:"title"`
	Publisher string `json:"publisher"`
	Kind      string `json:"kind"` // text, pdf, cms_rates, cms_zips or texas_fees
	URL       string `json:"url"`
	Fetch     string `json:"fetch,omitempty"` // machine address, when it differs from URL
	Page      string `json:"page,omitempty"`  // page that links to the newest file
	Link      string `json:"link,omitempty"`  // pattern for that link
	From      string `json:"from,omitempty"`  // the watched part starts at these words
	To        string `json:"to,omitempty"`    // and stops before these
}

// Fetcher gets one address. Tests supply their own.
type Fetcher func(address string) ([]byte, error)

// officialHosts are the only places the watcher will read from, whatever a
// page links to.
var officialHosts = []string{"www.ecfr.gov", "www.cms.gov", "www.govinfo.gov", "www.archives.gov", "www.federalregister.gov",
	"www.tmhp.com", "public.tmhp.com", "pfd.hhs.texas.gov"}

const largestFile = 64 << 20

// HTTPFetch reads an official page over HTTPS.
func HTTPFetch(address string) ([]byte, error) {
	allowed := func(u *url.URL) error {
		if u.Scheme != "https" || !has(officialHosts, u.Hostname()) {
			return fmt.Errorf("%s is not one of the official sites", u.Host)
		}
		return nil
	}
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	if err := allowed(u); err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many redirects")
		}
		return allowed(r.URL)
	}}
	resp, err := client.Get(address)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", u.Host, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, largestFile+1))
	if err == nil && len(data) > largestFile {
		err = errors.New("the file is larger than expected")
	}
	return data, err
}

// passage is text with a second copy that has no spaces, dashes, quote marks or
// capitals. Matching uses the second copy, because PDF files break words and
// lines in different places from one edition to the next.
type passage struct {
	human string
	bare  string
	at    []int // where each byte of bare came from in human
}

func skipped(r rune) bool {
	return unicode.IsSpace(r) || unicode.Is(unicode.Pd, r) || strings.ContainsRune("*'\"`\u2018\u2019\u201c\u201d\u00ad\ufffd", r) || unicode.IsControl(r)
}

func bareText(s string) string { return newPassage(s).bare }

func newPassage(s string) *passage {
	p := &passage{human: s}
	var sb strings.Builder
	for i, r := range s {
		if skipped(r) {
			continue
		}
		n := sb.Len()
		sb.WriteRune(unicode.ToLower(r))
		for ; n < sb.Len(); n++ {
			p.at = append(p.at, i)
		}
	}
	p.bare = sb.String()
	return p
}

// Page numbers, running heads and edition dates change every month without
// changing any rule.
var pageNoise = regexp.MustCompile(`\d{0,3}cptonlycopyright\d{4}americanmedicalassociation\.allrightsreserved\.|` +
	`(ambulanceserviceshandbook|section\d+:(feeforservicepriorauthorizations|claimsfiling|appeals)|texasmedicaidproviderproceduresmanual:vol\.\d)(january|february|march|april|may|june|july|august|september|october|november|december)20\d\d|` +
	`\[revised\]|\.{3,}\d*`)

func (p *passage) without(re *regexp.Regexp) *passage {
	out := &passage{human: p.human}
	var sb strings.Builder
	last := 0
	for _, m := range append(re.FindAllStringIndex(p.bare, -1), []int{len(p.bare), len(p.bare)}) {
		sb.WriteString(p.bare[last:m[0]])
		out.at = append(out.at, p.at[last:m[0]]...)
		last = m[1]
	}
	out.bare = sb.String()
	return out
}

func (p *passage) cut(from, to string) (*passage, error) {
	i, j := 0, len(p.bare)
	if from != "" {
		if i = strings.Index(p.bare, bareText(from)); i < 0 {
			return nil, fmt.Errorf("the page no longer has the part that starts %q", from)
		}
	}
	if to != "" {
		n := strings.Index(p.bare[i:], bareText(to))
		if n < 0 {
			return nil, fmt.Errorf("the page no longer has the part that stops at %q", to)
		}
		j = i + n
	}
	return &passage{human: p.human, bare: p.bare[i:j], at: p.at[i:j]}, nil
}

type piece struct {
	Hash string
	Text string
}

// pieces splits at sentence ends, so that a change shows only what changed.
func (p *passage) pieces() []piece {
	var out []piece
	start := 0
	end := func(i int) {
		if i <= start {
			return
		}
		stop := len(p.human)
		if i < len(p.at) {
			stop = p.at[i]
		}
		sum := sha256.Sum256([]byte(p.bare[start:i]))
		out = append(out, piece{hex.EncodeToString(sum[:6]), strings.Join(strings.Fields(p.human[p.at[start]:stop]), " ")})
		start = i
	}
	for i := 0; i < len(p.bare); i++ {
		if c := p.bare[i]; (c == '.' || c == ';') && i+1 < len(p.bare) && (p.bare[i+1] < '0' || p.bare[i+1] > '9') {
			end(i + 1)
		}
	}
	end(len(p.bare))
	return out
}

func (p *passage) contains(quote string) bool { return strings.Contains(p.bare, bareText(quote)) }

func compileExtract(s string) (*regexp.Regexp, error) { return regexp.Compile(s) }

var (
	blocks = regexp.MustCompile(`(?is)<(script|style|head|nav)\b.*?</(script|style|head|nav)>`)
	tags   = regexp.MustCompile(`<[^>]*>`)
)

func markupText(data []byte) string {
	return html.UnescapeString(tags.ReplaceAllString(blocks.ReplaceAllString(string(data), " "), " "))
}

func pdfText(data []byte) (text string, err error) {
	defer func() { // the PDF reader panics on some damaged files
		if r := recover(); r != nil {
			err = fmt.Errorf("the PDF could not be read: %v", r)
		}
	}()
	if !bytes.HasPrefix(data, []byte("%PDF-")) {
		return "", errors.New("the address no longer gives a PDF file")
	}
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	plain, err := r.GetPlainText()
	if err != nil {
		return "", err
	}
	raw, err := io.ReadAll(plain)
	return string(raw), err
}

// links finds the newest file behind a source and returns full addresses.
func (s *Source) links(get Fetcher, page string) ([][]string, error) {
	re, err := regexp.Compile(s.Link)
	if err != nil {
		return nil, err
	}
	raw, err := get(page)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(page)
	if err != nil {
		return nil, err
	}
	found := re.FindAllStringSubmatch(string(raw), -1)
	if len(found) == 0 {
		return nil, errors.New("the page no longer links to the file")
	}
	for _, m := range found {
		u, err := base.Parse(html.UnescapeString(m[1]))
		if err != nil {
			return nil, err
		}
		m[1] = u.String()
	}
	return found, nil
}

// read gets the watched text of a source and the address it came from.
func (s *Source) read(get Fetcher) (*passage, string, error) {
	address := s.URL
	if s.Fetch != "" {
		address = s.Fetch
	}
	if strings.Contains(address, "{ecfr_date}") {
		date, err := ecfrDate(get)
		if err != nil {
			return nil, "", err
		}
		address = strings.ReplaceAll(address, "{ecfr_date}", date)
	}
	if s.Page != "" {
		found, err := s.links(get, s.Page)
		if err != nil {
			return nil, "", err
		}
		address = found[0][1]
	}
	raw, err := get(address)
	if err != nil {
		return nil, address, err
	}
	text := ""
	if s.Kind == "pdf" || s.Kind == "texas_fees" {
		if text, err = pdfText(raw); err != nil {
			return nil, address, err
		}
	} else {
		text = markupText(raw)
	}
	p := newPassage(text).without(pageNoise)
	if len(p.bare) < 200 {
		return nil, address, errors.New("the page has almost no text")
	}
	p, err = p.cut(s.From, s.To)
	return p, address, err
}

func ecfrDate(get Fetcher) (string, error) {
	raw, err := get("https://www.ecfr.gov/api/versioner/v1/titles.json")
	if err != nil {
		return "", err
	}
	var v struct {
		Titles []struct {
			Number int    `json:"number"`
			Date   string `json:"up_to_date_as_of"`
		} `json:"titles"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", err
	}
	for _, t := range v.Titles {
		if t.Number == 42 {
			_, err := ParseDate(t.Date)
			return t.Date, err
		}
	}
	return "", errors.New("eCFR did not say how current title 42 is")
}

const texasCarrier = "04412"

// parseRateFile reads a CMS ambulance fee schedule file and keeps Texas.
func parseRateFile(data []byte) (*table, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if ext := strings.ToLower(path.Ext(f.Name)); ext != ".csv" && ext != ".txt" {
			continue
		}
		raw, err := unzip(f)
		if err != nil {
			return nil, err
		}
		text := strings.TrimPrefix(string(raw), "\ufeff")
		first, _, _ := strings.Cut(text, "\n")
		if !strings.Contains(first, "HCPCS") || !strings.Contains(first, "RVU") {
			continue
		}
		r := csv.NewReader(strings.NewReader(text))
		r.FieldsPerRecord = -1
		if strings.Contains(first, "\t") {
			r.Comma = '\t'
		}
		rows, err := r.ReadAll()
		if err != nil {
			return nil, err
		}
		return rateTable(rows)
	}
	return nil, errors.New("the file has no fee schedule in it")
}

func unzip(f *zip.File) ([]byte, error) {
	if f.UncompressedSize64 > largestFile {
		return nil, fmt.Errorf("%s is larger than expected", f.Name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, largestFile))
}

func rateTable(rows [][]string) (*table, error) {
	want := []string{"CONTRACTOR/CARRIER", "LOCALITY", "HCPCS", "RVU", "GPCI", "BASE RATE", "URBAN BASE RATE / URBAN MILEAGE",
		"RURAL BASE RATE / RURAL MILEAGE", "RURAL BASE RATE / LOWEST QUARTILE", "RURAL GROUND MILES 1-17*"}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[strings.Join(strings.Fields(h), " ")] = i
	}
	for _, h := range want {
		if _, ok := col[h]; !ok {
			return nil, fmt.Errorf("the fee schedule has no column %q", h)
		}
	}
	t := &table{rates: map[string]rateRow{}}
	for n, r := range rows[1:] {
		if len(r) < len(want) || strings.TrimSpace(r[col[want[0]]]) != texasCarrier {
			continue
		}
		cell := func(i int) string { return strings.TrimSpace(r[col[want[i]]]) }
		row := rateRow{Locality: texasCarrier + cell(1), HCPCS: cell(2), RVU: cell(3), GPCI: cell(4)}
		for i, to := range []*int64{&row.Base, &row.Urban, &row.Rural, &row.SuperRural, &row.RuralFirst17} {
			c, _, err := dollars(cell(5 + i))
			if err != nil {
				return nil, fmt.Errorf("row %d: %w", n+2, err)
			}
			*to = c
		}
		t.rates[row.Locality+row.HCPCS] = row
	}
	if len(t.rates) < 12 {
		return nil, errors.New("the fee schedule has no Texas rates")
	}
	return t, nil
}

// parseZipFile reads the CMS five-digit ZIP Code file and keeps Texas. It also
// returns the quarter the file is for, such as 20271.
func parseZipFile(data []byte) (*table, string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, "", err
	}
	for _, f := range zr.File {
		if name := strings.ToUpper(path.Base(f.Name)); !strings.HasPrefix(name, "ZIP5_") || !strings.HasSuffix(name, ".TXT") {
			continue
		}
		raw, err := unzip(f)
		if err != nil {
			return nil, "", err
		}
		t, quarter := &table{zips: map[string]zipRow{}}, ""
		for i, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimRight(line, "\r\x1a")
			if !strings.HasPrefix(line, "TX") {
				continue
			}
			if len(line) < 80 {
				return nil, "", fmt.Errorf("line %d is too short", i+1)
			}
			area := map[byte]string{' ': "urban", 'R': "rural", 'B': "super_rural"}[line[14]]
			if area == "" {
				return nil, "", fmt.Errorf("line %d has an unknown rural indicator", i+1)
			}
			if quarter == "" {
				quarter = line[75:80]
			} else if quarter != line[75:80] {
				return nil, "", errors.New("the file mixes quarters")
			}
			t.zips[line[2:7]] = zipRow{Zip: line[2:7], Locality: line[7:14], Area: area}
		}
		if len(t.zips) < 2000 {
			return nil, "", errors.New("the file has too few Texas ZIP Codes")
		}
		return t, quarter, nil
	}
	return nil, "", errors.New("the file has no five-digit ZIP Code list")
}

type texasFee struct {
	Cents int64
	From  Date
}

var texasFeeRow = regexp.MustCompile(`(a0\d{3})(?:et)?0999years0\.00\$0\.0000\$([\d,]+\.\d\d)(\d{1,2}/\d{1,2}/\d{4})`)

// parseTexasFees reads the fee and its effective date for each code.
func parseTexasFees(p *passage) (map[string]texasFee, error) {
	out := map[string]texasFee{}
	for _, m := range texasFeeRow.FindAllStringSubmatch(p.bare, -1) {
		c, ok, err := dollars(m[2])
		if err != nil || !ok {
			return nil, fmt.Errorf("the fee for %s could not be read", m[1])
		}
		day, err := time.Parse("1/2/2006", m[3])
		if err != nil {
			return nil, err
		}
		d := Date(day.Format(time.DateOnly))
		code := strings.ToUpper(m[1])
		if old, seen := out[code]; seen && old != (texasFee{c, d}) {
			return nil, fmt.Errorf("%s has two different fees", code)
		}
		out[code] = texasFee{c, d}
	}
	if len(out) < 15 {
		return nil, fmt.Errorf("only %d fees could be read from the schedule", len(out))
	}
	return out, nil
}
