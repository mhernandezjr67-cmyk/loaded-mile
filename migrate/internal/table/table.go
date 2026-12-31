// Package table reads what an old billing system exports into plain rows.
//
// Every reader keeps one promise: each piece of the file ends up in exactly one
// place, a row or a named leftover, so later steps can prove nothing was lost.
package table

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Where a table came from.
const (
	CSV    = "csv"
	Excel  = "excel"
	Nemsis = "nemsis"
	X837   = "837"
	X835   = "835"
)

// Table is one sheet, or one kind of record from a standard file.
type Table struct {
	ID       string   `json:"table_id"` // file, or file#sheet
	File     string   `json:"file"`
	Sheet    string   `json:"sheet,omitempty"`
	Source   string   `json:"source"`
	Columns  []string `json:"columns"`
	HeaderAt int      `json:"header_row"`
	Rows     []Row    `json:"-"`
	Left     []Left   `json:"-"` // titles, repeated headings, totals and blanks
	Warnings []string `json:"warnings,omitempty"`
	// Fixed means the format itself says what each column is, so nobody has to
	// approve a guess. Column names are then our own field names.
	Fixed bool   `json:"fixed,omitempty"`
	Holds string `json:"holds,omitempty"` // only when Fixed
}

// Row is one record as text, exactly as the file had it.
type Row struct {
	At    int // line or row number in the file, from 1
	Cells []string
	Bad   string // why it can not be used: wrong_width, cut_off, bad_cell
	Note  string
	Odd   string // it was read, but something about it looks wrong
}

// Left is a piece of the file that is not a record.
type Left struct {
	At   int    `json:"row"`
	Why  string `json:"why"` // blank, title, heading, total
	Text string `json:"text,omitempty"`
	// Cells are kept for totals, so the file's own sums can be checked.
	Cells []string `json:"-"`
}

// ErrFile is a file that can not be read at all.
var ErrFile = errors.New("cannot read this file")

func bad(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrFile, fmt.Sprintf(format, a...))
}

const maxFile = 2 << 30

// ReadFile looks at what is inside, not at the name, and returns its tables.
func ReadFile(path, name string) (_ []*Table, err error) {
	// A damaged file may break a reader in a way nobody thought of. That is the file's
	// trouble and must not end the import of the others.
	defer func() {
		if r := recover(); r != nil {
			err = bad("it is damaged (%v)", r)
		}
	}()
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Size() == 0 {
		return nil, bad("it is empty")
	}
	if st.Size() > maxFile {
		return nil, bad("it is larger than 2 GB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	head := make([]byte, 4096)
	n, _ := f.Read(head)
	f.Close()
	head = head[:n]
	switch {
	case bytes.HasPrefix(head, []byte("PK\x03\x04")):
		return readExcel(path, name)
	case bytes.HasPrefix(head, []byte{0xD0, 0xCF, 0x11, 0xE0}):
		return readXLS(path, name)
	case bytes.HasPrefix(head, []byte("%PDF")):
		return nil, bad("it is a PDF. Ask the old system for CSV or Excel instead")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text, note, err := decode(b)
	if err != nil {
		return nil, err
	}
	t := strings.TrimSpace(text[:min(len(text), 4096)])
	switch {
	case strings.HasPrefix(t, "ISA"):
		return readX12(strings.TrimSpace(text), name)
	case strings.HasPrefix(t, "<"):
		if strings.Contains(t, "EMSDataSet") {
			return readNemsis(text, name)
		}
		if strings.Contains(strings.ToLower(t), "<html") || strings.Contains(strings.ToLower(t), "<table") {
			return nil, bad("it is a web page with a spreadsheet's name. Open it in Excel and save it as .xlsx")
		}
		return nil, bad("it is XML, but not a NEMSIS 3 EMSDataSet file")
	}
	tb, err := readCSV(text, name)
	if err != nil {
		return nil, err
	}
	if note != "" {
		tb.Warnings = append(tb.Warnings, note)
	}
	return []*Table{tb}, nil
}

// Files lists the files in a folder that hold data, in name order.
func Files(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(d.Name(), ".") && p != dir {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), "~$") {
			return nil
		}
		r, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(r))
		return nil
	})
	return out, err
}

// finish finds the heading row, then sorts the rest into rows and leftovers.
func finish(t *Table, raw []Row) error {
	h := heading(raw)
	if h < 0 {
		return bad("no row of column headings was found")
	}
	t.HeaderAt = raw[h].At
	cols := trimRight(raw[h].Cells)
	seen := map[string]int{}
	for i, c := range cols {
		c = strings.Join(strings.Fields(c), " ")
		if c == "" {
			c = fmt.Sprintf("Column %d", i+1)
		}
		seen[c]++
		if seen[c] > 1 {
			c = fmt.Sprintf("%s (%d)", c, seen[c])
		}
		t.Columns = append(t.Columns, c)
	}
	n := len(cols)
	for i, r := range raw {
		if i == h {
			t.Left = append(t.Left, Left{At: r.At, Why: "heading", Text: ""})
			continue
		}
		full := 0
		for _, c := range r.Cells {
			if strings.TrimSpace(c) != "" {
				full++
			}
		}
		switch {
		case full == 0 && r.Bad == "":
			t.Left = append(t.Left, Left{At: r.At, Why: "blank", Text: ""})
			continue
		case i < h:
			t.Left = append(t.Left, Left{At: r.At, Why: "title", Text: short(r.Cells)})
			continue
		case sameHeading(r.Cells, cols):
			t.Left = append(t.Left, Left{At: r.At, Why: "heading", Text: "repeated"})
			continue
		case totalRow(r.Cells, full, n):
			t.Left = append(t.Left, Left{At: r.At, Why: "total", Text: short(r.Cells), Cells: r.Cells})
			continue
		}
		cells := r.Cells
		if len(cells) > n {
			if x := trimRight(cells); len(x) <= n {
				cells = cells[:n]
			} else if r.Bad == "" {
				r.Bad, r.Note = "wrong_width", fmt.Sprintf("%d values under %d headings", len(x), n)
			}
		} else if len(cells) < n {
			// Spreadsheets drop empty cells at the end. In a CSV a short row
			// means something is missing.
			if t.Source == CSV && r.Bad == "" {
				r.Bad, r.Note = "wrong_width", fmt.Sprintf("%d values under %d headings", len(cells), n)
			}
			cells = append(append([]string(nil), cells...), make([]string, n-len(cells))...)
		}
		r.Cells = cells
		t.Rows = append(t.Rows, r)
	}
	return nil
}

// heading picks the first row, near the top, that looks like names of columns:
// mostly filled, all text, no repeats of data shapes.
func heading(raw []Row) int {
	wide := 0
	for i, r := range raw {
		if i > 200 {
			break
		}
		wide = max(wide, len(trimRight(r.Cells)))
	}
	for i, r := range raw {
		if i > 60 {
			break
		}
		cells := trimRight(r.Cells)
		full, words := 0, 0
		for _, c := range cells {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			full++
			if len(c) <= 60 && hasLetter(c) && !looksLikeData(c) {
				words++
			}
		}
		if full >= 2 && full*10 >= wide*6 && words*10 >= full*9 {
			return i
		}
	}
	return -1
}

func looksLikeData(s string) bool {
	d := 0
	for _, r := range s {
		if r >= '0' && r <= '9' {
			d++
		}
	}
	return d > 2 && d*2 >= len(s)
}

func hasLetter(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }) >= 0
}

func sameHeading(a, h []string) bool {
	if len(trimRight(a)) != len(h) {
		return false
	}
	for i := range h {
		if !strings.EqualFold(strings.TrimSpace(a[i]), strings.TrimSpace(h[i])) {
			return false
		}
	}
	return true
}

// totalRow spots "Total", "Grand total", "Record count: 900" and the like. Only a
// row that is mostly empty counts, so a patient named Total is still a patient.
func totalRow(c []string, full, n int) bool {
	if few := full*2 <= n || n <= 3; !few || full > 6 {
		// A wide total: the word first, then only amounts.
		word := false
		for _, x := range c {
			x = strings.ToLower(strings.Trim(strings.TrimSpace(x), ":*"))
			switch {
			case x == "":
			case !word:
				if x != "total" && x != "totals" && x != "grand total" && x != "grand totals" && x != "report total" && x != "report totals" && x != "subtotal" {
					return false
				}
				word = true
			case hasLetter(strings.TrimSuffix(strings.TrimSuffix(x, "cr"), "dr")):
				return false
			}
		}
		return word
	}
	for _, x := range c {
		x = strings.ToLower(strings.TrimSpace(x))
		if x == "" {
			continue
		}
		for _, w := range []string{"total", "totals", "grand total", "subtotal", "sum", "record count", "records", "count", "end of report", "page ", "*** end"} {
			if x == w || strings.HasPrefix(x, w+":") || strings.HasPrefix(x, w+" ") || (strings.HasSuffix(w, " ") && strings.HasPrefix(x, w)) {
				return true
			}
		}
		return false
	}
	return false
}

func trimRight(c []string) []string {
	n := len(c)
	for n > 0 && strings.TrimSpace(c[n-1]) == "" {
		n--
	}
	return c[:n]
}

func short(c []string) string {
	s := strings.Join(strings.Fields(strings.Join(c, " ")), " ")
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120]) + "..."
	}
	return s
}
