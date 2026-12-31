package table

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"time"
)

const maxSheet = 300 << 20 // bytes once unpacked, about a million rows, so a trick file can not fill memory

func readExcel(file, name string) ([]*Table, error) {
	z, err := zip.OpenReader(file)
	if err != nil {
		return nil, bad("the workbook is damaged or cut off")
	}
	defer z.Close()
	parts := map[string]*zip.File{}
	for _, f := range z.File {
		parts[strings.TrimPrefix(f.Name, "/")] = f
	}
	get := func(n string) ([]byte, error) {
		f := parts[n]
		if f == nil {
			return nil, nil
		}
		if f.UncompressedSize64 > maxSheet {
			return nil, bad("%s inside it is too large", n)
		}
		r, err := f.Open()
		if err != nil {
			return nil, bad("%s inside it is damaged", n)
		}
		defer r.Close()
		b, err := io.ReadAll(io.LimitReader(r, maxSheet))
		if err != nil {
			return nil, bad("%s inside it is damaged", n)
		}
		return b, nil
	}
	var wb struct {
		Pr struct {
			D1904 string `xml:"date1904,attr"`
		} `xml:"workbookPr"`
		Sheets []struct {
			Name  string     `xml:"name,attr"`
			State string     `xml:"state,attr"`
			Attrs []xml.Attr `xml:",any,attr"`
		} `xml:"sheets>sheet"`
	}
	b, err := get("xl/workbook.xml")
	if err != nil {
		return nil, err
	}
	if b == nil && parts["content.xml"] != nil {
		return nil, bad("it is an OpenDocument sheet (.ods). Open it and save it as .xlsx or .csv")
	}
	if b == nil {
		return nil, bad("it is a zip file, not an Excel workbook. Unzip it first")
	}
	if err := xml.Unmarshal(b, &wb); err != nil {
		return nil, bad("the workbook is damaged")
	}
	var rels struct {
		R []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if b, err = get("xl/_rels/workbook.xml.rels"); err != nil {
		return nil, err
	}
	if err := xml.Unmarshal(b, &rels); err != nil {
		return nil, bad("the workbook is damaged")
	}
	target := map[string]string{}
	for _, r := range rels.R {
		if strings.HasPrefix(r.Target, "/") {
			target[r.ID] = strings.TrimPrefix(r.Target, "/")
		} else {
			target[r.ID] = path.Join("xl", r.Target)
		}
	}
	b, err = get("xl/sharedStrings.xml")
	if err != nil {
		return nil, err
	}
	shared, err := sharedStrings(b)
	if err != nil {
		return nil, err
	}
	if b, err = get("xl/styles.xml"); err != nil {
		return nil, err
	}
	dates := dateStyles(b)
	d1904 := wb.Pr.D1904 == "1" || wb.Pr.D1904 == "true"

	var out []*Table
	var empty []string
	for _, s := range wb.Sheets {
		var id string
		for _, a := range s.Attrs {
			if a.Name.Local == "id" {
				id = a.Value
			}
		}
		b, err := get(target[id])
		if err != nil {
			return nil, err
		}
		if b == nil {
			return nil, bad("sheet %q is missing from the workbook", s.Name)
		}
		raw, err := sheetRows(b, shared, dates, d1904)
		if err != nil {
			return nil, bad("sheet %q: %v", s.Name, err)
		}
		out, empty = sheetTable(out, empty, name, s.Name, s.State == "hidden" || s.State == "veryHidden", raw)
	}
	return booked(out, empty)
}

// sheetTable adds one sheet's rows as a table, or notes that it is empty.
func sheetTable(out []*Table, empty []string, name, sheet string, hidden bool, raw []Row) ([]*Table, []string) {
	has := false
	for _, r := range raw {
		has = has || len(trimRight(r.Cells)) > 0
	}
	if !has {
		return out, append(empty, sheet)
	}
	t := &Table{ID: name + "#" + sheet, File: name, Sheet: sheet, Source: Excel}
	if hidden {
		t.Warnings = append(t.Warnings, "This sheet is hidden in the workbook.")
	}
	if err := finish(t, raw); err != nil {
		// A cover sheet or a chart page. Keep it, so a person sees it was there.
		t.Columns = nil
		for _, r := range raw {
			if len(trimRight(r.Cells)) > 0 {
				t.Rows = append(t.Rows, Row{At: r.At, Cells: r.Cells, Bad: "no_headings", Note: "the sheet has no row of column headings"})
			}
		}
	}
	return append(out, t), empty
}

func booked(out []*Table, empty []string) ([]*Table, error) {
	if len(out) == 0 {
		return nil, bad("every sheet in the workbook is empty")
	}
	if len(empty) > 0 {
		out[0].Warnings = append(out[0].Warnings, "Empty sheets: "+strings.Join(empty, ", "))
	}
	return out, nil
}

// tags is a small, fast reader for the plain XML spreadsheets use.
type tags struct {
	b []byte
	i int
}

var errXML = errors.New("its XML is damaged")

// next returns the text before the next tag, the tag's name without its prefix,
// its attributes, and whether it opens, closes or both.
func (t *tags) next() (text []byte, name string, attrs []byte, open, shut bool, err error) {
	for {
		j := bytes.IndexByte(t.b[t.i:], '<')
		if j < 0 {
			if len(bytes.TrimSpace(t.b[t.i:])) > 0 {
				return nil, "", nil, false, false, errXML
			}
			return nil, "", nil, false, false, io.EOF
		}
		text = append(text, t.b[t.i:t.i+j]...)
		t.i += j
		rest := t.b[t.i:]
		if bytes.HasPrefix(rest, []byte("<!--")) {
			k := bytes.Index(rest, []byte("-->"))
			if k < 0 {
				return nil, "", nil, false, false, errXML
			}
			t.i += k + 3
			continue
		}
		if bytes.HasPrefix(rest, []byte("<![CDATA[")) {
			k := bytes.Index(rest, []byte("]]>"))
			if k < 0 {
				return nil, "", nil, false, false, errXML
			}
			text = append(text, html.EscapeString(string(rest[9:k]))...)
			t.i += k + 3
			continue
		}
		k := bytes.IndexByte(rest, '>')
		if k < 0 {
			return nil, "", nil, false, false, errXML
		}
		in := rest[1:k]
		t.i += k + 1
		if len(in) == 0 {
			return nil, "", nil, false, false, errXML
		}
		if in[0] == '?' || in[0] == '!' {
			continue
		}
		open, shut = true, false
		if in[0] == '/' {
			open, shut, in = false, true, in[1:]
		} else if in[len(in)-1] == '/' {
			shut, in = true, in[:len(in)-1]
		}
		e := bytes.IndexAny(in, " \t\r\n")
		if e < 0 {
			e = len(in)
		}
		nm := in[:e]
		if c := bytes.IndexByte(nm, ':'); c >= 0 {
			nm = nm[c+1:]
		}
		return text, string(nm), in[e:], open, shut, nil
	}
}

func attr(a []byte, name string) string {
	for i := 0; i < len(a); {
		j := bytes.Index(a[i:], []byte(name+"="))
		if j < 0 {
			return ""
		}
		j += i
		if j > 0 && a[j-1] != ' ' && a[j-1] != '\n' && a[j-1] != '\t' && a[j-1] != '\r' {
			i = j + 1
			continue
		}
		v := a[j+len(name)+1:]
		if len(v) < 2 {
			return ""
		}
		k := bytes.IndexByte(v[1:], v[0])
		if k < 0 {
			return ""
		}
		return html.UnescapeString(string(v[1 : k+1]))
	}
	return ""
}

func sharedStrings(b []byte) ([]string, error) {
	var out []string
	t := &tags{b: b}
	var cur strings.Builder
	phonetic := false
	for {
		text, name, _, open, shut, err := t.next()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, bad("the workbook's text is damaged")
		}
		switch name {
		case "si":
			if open {
				cur.Reset()
			}
			if shut {
				out = append(out, unescape(cur.String()))
			}
		case "rPh":
			phonetic = open && !shut
		case "t":
			if !open && !phonetic {
				cur.Write(text)
			}
		}
	}
}

func unescape(s string) string {
	if strings.IndexByte(s, '&') >= 0 {
		s = html.UnescapeString(s)
	}
	// Excel writes some control letters as _x000D_.
	for strings.Contains(s, "_x000D_") {
		s = strings.ReplaceAll(s, "_x000D_", "")
	}
	return s
}

// dateStyles says which cell styles show a number as a date.
func dateStyles(b []byte) []bool {
	var st struct {
		Fmts []struct {
			ID   int    `xml:"numFmtId,attr"`
			Code string `xml:"formatCode,attr"`
		} `xml:"numFmts>numFmt"`
		Xfs []struct {
			ID int `xml:"numFmtId,attr"`
		} `xml:"cellXfs>xf"`
	}
	if b == nil || xml.Unmarshal(b, &st) != nil {
		return nil
	}
	own := map[int]bool{}
	for _, f := range st.Fmts {
		own[f.ID] = dateFormat(f.Code)
	}
	out := make([]bool, len(st.Xfs))
	for i, x := range st.Xfs {
		d, ok := own[x.ID]
		out[i] = ok && d || !ok && (x.ID >= 14 && x.ID <= 22 || x.ID >= 45 && x.ID <= 47)
	}
	return out
}

func dateFormat(c string) bool {
	quoted, bracket := false, false
	for i := 0; i < len(c); i++ {
		switch ch := c[i]; {
		case ch == '\\':
			i++
		case ch == '"':
			quoted = !quoted
		case quoted:
		case ch == '[':
			bracket = true
		case ch == ']':
			bracket = false
		case bracket:
		case strings.IndexByte("yYdDhH", ch) >= 0:
			return true
		case ch == 'm' || ch == 'M':
			return true
		}
	}
	return false
}

func sheetRows(b []byte, shared []string, dates []bool, d1904 bool) ([]Row, error) {
	var rows []Row
	t := &tags{b: b}
	var row Row
	var value, inline strings.Builder
	var kind string
	var col, style int
	formula, hasV := false, false
	inData := false
	last := 0
	for {
		text, name, attrs, open, shut, err := t.next()
		if err == io.EOF {
			return rows, nil
		}
		if err != nil {
			return nil, err
		}
		switch name {
		case "sheetData":
			inData = open && !shut
		case "row":
			if open {
				at, err := strconv.Atoi(attr(attrs, "r"))
				if err != nil {
					at = last + 1
				}
				for g := last + 1; g < at && g-last < 1000; g++ {
					rows = append(rows, Row{At: g})
				}
				last = at
				row = Row{At: at}
				col = -1
			}
			if shut {
				rows = append(rows, row)
			}
		case "c":
			if !inData {
				continue
			}
			if open {
				col++
				if r := attr(attrs, "r"); r != "" {
					if c := column(r); c >= 0 {
						col = c
					}
				}
				if col > 16383 {
					return nil, errXML
				}
				kind = attr(attrs, "t")
				style, _ = strconv.Atoi(attr(attrs, "s"))
				value.Reset()
				inline.Reset()
				formula, hasV = false, false
			}
			if shut {
				if col < 0 { // the cell ends in another row than it began in
					return nil, errXML
				}
				v, why := cell(kind, value.String(), inline.String(), style, shared, dates, d1904)
				if formula && !hasV {
					why = "a formula has no saved answer. Open the file in Excel, save it, and export again"
				}
				for len(row.Cells) < col {
					row.Cells = append(row.Cells, "")
				}
				if len(row.Cells) == col {
					row.Cells = append(row.Cells, v)
				} else {
					row.Cells[col] = v
				}
				if why != "" && row.Bad == "" {
					row.Bad, row.Note = "bad_cell", fmt.Sprintf("column %d: %s", col+1, why)
				}
			}
		case "f":
			formula = true
		case "v":
			if !open {
				value.Write(text)
				hasV = true
			}
		case "t":
			if !open {
				inline.Write(text)
			}
		}
	}
}

func column(ref string) int {
	n := 0
	for i := 0; i < len(ref); i++ {
		c := ref[i]
		if c >= 'a' && c <= 'z' {
			c -= 32
		}
		if c < 'A' || c > 'Z' {
			break
		}
		n = n*26 + int(c-'A'+1)
	}
	return n - 1
}

func cell(kind, v, inline string, style int, shared []string, dates []bool, d1904 bool) (string, string) {
	switch kind {
	case "s":
		i, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || i < 0 || i >= len(shared) {
			if v == "" {
				return "", ""
			}
			return "", "the workbook lost this cell's text"
		}
		return shared[i], ""
	case "inlineStr":
		return unescape(inline), ""
	case "str":
		return unescape(v), ""
	case "b":
		if v == "1" {
			return "TRUE", ""
		} else if v == "" {
			return "", ""
		}
		return "FALSE", ""
	case "e":
		return v, "Excel shows an error here (" + v + ")"
	case "d":
		return v, ""
	}
	v = strings.TrimSpace(v)
	if v == "" {
		return "", ""
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return v, "a number that can not be read"
	}
	if style >= 0 && style < len(dates) && dates[style] {
		return serial(f, d1904), ""
	}
	return number(v, f), ""
}

// number writes 1234.5600000000001 the way a person sees it in Excel, which
// keeps 15 digits.
func number(v string, f float64) string {
	if !strings.ContainsAny(v, ".eE") {
		return v
	}
	s := strconv.FormatFloat(f, 'g', 15, 64)
	g, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return v
	}
	return strconv.FormatFloat(g, 'f', -1, 64)
}

func serial(f float64, d1904 bool) string {
	base := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	if d1904 {
		base = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	} else if f < 61 {
		// Excel believes 1900 was a leap year.
		base = base.AddDate(0, 0, 1)
	}
	day := math.Floor(f)
	sec := math.Round((f - day) * 86400)
	t := base.AddDate(0, 0, int(day)).Add(time.Duration(sec) * time.Second)
	if day == 0 && f > 0 {
		return t.Format("15:04")
	}
	if sec == 0 {
		return t.Format("2006-01-02")
	}
	return t.Format("2006-01-02 15:04")
}
