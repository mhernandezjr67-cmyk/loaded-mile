package table

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strings"
	"unicode/utf16"
)

// readXLS reads the workbooks Excel 97 to 2003 wrote (BIFF8 inside an OLE file).
func readXLS(path, name string) ([]*Table, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	book, err := oleStream(b, "Workbook")
	if err != nil {
		return nil, err
	}
	return biff(book, name)
}

var le = binary.LittleEndian

// oleStream takes one named stream out of an OLE file.
func oleStream(b []byte, want string) ([]byte, error) {
	broken := bad("the workbook is damaged or cut off")
	if len(b) < 512 {
		return nil, broken
	}
	shift := le.Uint16(b[30:])
	if shift != 9 && shift != 12 {
		return nil, broken
	}
	size := 1 << shift
	sector := func(n uint32) []byte {
		at := (int64(n) + 1) << shift
		if n >= 0xFFFFFFFA || at+int64(size) > int64(len(b)) {
			// The last sector may be short.
			if n < 0xFFFFFFFA && at < int64(len(b)) {
				x := make([]byte, size)
				copy(x, b[at:])
				return x
			}
			return nil
		}
		return b[at : at+int64(size)]
	}
	// The list of sectors that hold the allocation table.
	var fats []uint32
	for i := 0; i < 109; i++ {
		fats = append(fats, le.Uint32(b[76+4*i:]))
	}
	next, left := le.Uint32(b[68:]), le.Uint32(b[72:])
	for ; left > 0 && next < 0xFFFFFFFA; left-- {
		s := sector(next)
		if s == nil || len(fats) > 1<<20 {
			return nil, broken
		}
		for i := 0; i < size/4-1; i++ {
			fats = append(fats, le.Uint32(s[4*i:]))
		}
		next = le.Uint32(s[size-4:])
	}
	var fat []uint32
	for _, f := range fats {
		if f >= 0xFFFFFFFA {
			continue
		}
		s := sector(f)
		if s == nil {
			return nil, broken
		}
		for i := 0; i < size/4; i++ {
			fat = append(fat, le.Uint32(s[4*i:]))
		}
	}
	chain := func(n uint32) ([]byte, bool) {
		var out []byte
		for i := 0; n < 0xFFFFFFFA; i++ {
			s := sector(n)
			if s == nil || int(n) >= len(fat) || i > len(fat) {
				return nil, false
			}
			out = append(out, s...)
			n = fat[n]
		}
		return out, true
	}
	dir, ok := chain(le.Uint32(b[48:]))
	if !ok || len(dir) < 128 {
		return nil, broken
	}
	mini, _ := chain(le.Uint32(dir[116:]))
	minifat, _ := chain(le.Uint32(b[60:]))
	encrypted, older := false, false
	for at := 0; at+128 <= len(dir); at += 128 {
		e := dir[at : at+128]
		n := int(le.Uint16(e[64:]))
		if n < 2 || n > 64 {
			continue
		}
		u := make([]uint16, n/2-1)
		for i := range u {
			u[i] = le.Uint16(e[2*i:])
		}
		nm := string(utf16.Decode(u))
		encrypted = encrypted || nm == "EncryptedPackage"
		older = older || nm == "Book"
		if !strings.EqualFold(nm, want) {
			continue
		}
		start, length := le.Uint32(e[116:]), int(le.Uint32(e[120:]))
		if length >= int(le.Uint32(b[56:])) {
			s, ok := chain(start)
			if !ok || len(s) < length {
				return nil, broken
			}
			return s[:length], nil
		}
		var s []byte
		for i := 0; start < 0xFFFFFFFA; i++ {
			at := int(start) * 64
			if at+64 > len(mini) || int(start)*4+4 > len(minifat) || i > len(minifat) {
				return nil, broken
			}
			s = append(s, mini[at:at+64]...)
			start = le.Uint32(minifat[start*4:])
		}
		if len(s) < length {
			return nil, broken
		}
		return s[:length], nil
	}
	switch {
	case encrypted:
		return nil, bad("the workbook is locked with a password. Save it again without one")
	case older:
		return nil, bad("it is an Excel 5 or 95 workbook. Open it in Excel and save it as .xlsx")
	}
	return nil, bad("it is an old Office file, but not an Excel workbook")
}

type record struct {
	id   uint16
	at   int
	data []byte
	// cuts are the places where a CONTINUE record was joined on.
	cuts []int
}

const (
	rFormula  = 0x0006
	rEOF      = 0x000A
	rContinue = 0x003C
	rDate1904 = 0x0022
	rFilePass = 0x002F
	rBound    = 0x0085
	rMulRK    = 0x00BD
	rXF       = 0x00E0
	rSST      = 0x00FC
	rLabelSST = 0x00FD
	rNumber   = 0x0203
	rLabel    = 0x0204
	rBoolErr  = 0x0205
	rString   = 0x0207
	rRK       = 0x027E
	rFormat   = 0x041E
	rBOF      = 0x0809
)

func biff(b []byte, name string) ([]*Table, error) {
	broken := bad("the workbook is damaged or cut off")
	var recs []record
	ended := false
	for i := 0; i+4 <= len(b); {
		id, n := le.Uint16(b[i:]), int(le.Uint16(b[i+2:]))
		if id == 0 && n == 0 {
			break // padding at the end
		}
		if i+4+n > len(b) {
			return nil, broken
		}
		d := b[i+4 : i+4+n]
		if id == rContinue && len(recs) > 0 {
			l := &recs[len(recs)-1]
			l.cuts = append(l.cuts, len(l.data))
			l.data = append(append([]byte(nil), l.data...), d...)
		} else {
			recs = append(recs, record{id: id, at: i, data: d})
		}
		ended = id == rEOF
		i += 4 + n
	}
	if len(recs) == 0 || recs[0].id != rBOF || len(recs[0].data) < 4 {
		return nil, broken
	}
	if le.Uint16(recs[0].data) != 0x0600 {
		return nil, bad("it is an Excel 5 or 95 workbook. Open it in Excel and save it as .xlsx")
	}
	if !ended {
		return nil, broken
	}
	type sheetAt struct {
		name   string
		at     int
		hidden bool
		data   bool
	}
	var sheets []sheetAt
	var shared []string
	var dates []bool
	own := map[uint16]bool{}
	var xfs []uint16
	d1904 := false
	index := map[int]int{}
	for i, r := range recs {
		index[r.at] = i
	}
	for _, r := range recs[1:] {
		d := r.data
		switch r.id {
		case rFilePass:
			return nil, bad("the workbook is locked with a password. Save it again without one")
		case rDate1904:
			d1904 = len(d) >= 2 && le.Uint16(d) == 1
		case rBound:
			if len(d) < 8 {
				return nil, broken
			}
			s, _, ok := text8(d[6:], int(d[6]), 1)
			if !ok {
				return nil, broken
			}
			sheets = append(sheets, sheetAt{s, int(le.Uint32(d)), d[4]&3 != 0, d[5] == 0})
		case rFormat:
			if len(d) >= 5 {
				if s, _, ok := text8(d[2:], int(le.Uint16(d[2:])), 2); ok {
					own[le.Uint16(d)] = dateFormat(s)
				}
			}
		case rXF:
			if len(d) >= 4 {
				xfs = append(xfs, le.Uint16(d[2:]))
			}
		case rSST:
			var ok bool
			if shared, ok = sst(r); !ok {
				return nil, broken
			}
		}
		if r.id == rEOF {
			break
		}
	}
	for _, x := range xfs {
		d, ok := own[x]
		dates = append(dates, ok && d || !ok && (x >= 14 && x <= 22 || x >= 45 && x <= 47))
	}
	var out []*Table
	var empty []string
	for _, s := range sheets {
		if !s.data {
			continue // a chart or a macro page
		}
		at, ok := index[s.at]
		if !ok {
			return nil, broken
		}
		raw, ok := xlsRows(recs[at:], shared, dates, d1904)
		if !ok {
			return nil, bad("sheet %q is damaged", s.name)
		}
		out, empty = sheetTable(out, empty, name, s.name, s.hidden, raw)
	}
	return booked(out, empty)
}

// text8 reads one string: its length was given in w bytes, then a flag, then the
// letters in one or two bytes each.
func text8(d []byte, n, w int) (string, int, bool) {
	if len(d) < w+1 {
		return "", 0, false
	}
	at := w + 1
	if d[w]&1 == 0 {
		if at+n > len(d) {
			return "", 0, false
		}
		r := make([]rune, n)
		for i := range r {
			r[i] = rune(d[at+i])
		}
		return string(r), at + n, true
	}
	if at+2*n > len(d) {
		return "", 0, false
	}
	u := make([]uint16, n)
	for i := range u {
		u[i] = le.Uint16(d[at+2*i:])
	}
	return string(utf16.Decode(u)), at + 2*n, true
}

// sst reads the shared strings. A string may break over two records, and the
// second part starts with a new flag that says how wide its letters are.
func sst(r record) ([]string, bool) {
	d := r.data
	if len(d) < 8 {
		return nil, false
	}
	total := int(le.Uint32(d[4:]))
	cut := map[int]bool{}
	for _, c := range r.cuts {
		cut[c] = true
	}
	at := 8
	out := make([]string, 0, min(total, len(d)/3))
	for range total {
		if at+3 > len(d) {
			return nil, false
		}
		n, flag := int(le.Uint16(d[at:])), d[at+2]
		at += 3
		rich, ext := 0, 0
		if flag&8 != 0 {
			if at+2 > len(d) {
				return nil, false
			}
			rich = int(le.Uint16(d[at:]))
			at += 2
		}
		if flag&4 != 0 {
			if at+4 > len(d) {
				return nil, false
			}
			ext = int(le.Uint32(d[at:]))
			at += 4
		}
		u := make([]uint16, 0, n)
		wide := flag&1 != 0
		for len(u) < n {
			if cut[at] && len(u) > 0 {
				if at >= len(d) {
					return nil, false
				}
				wide = d[at]&1 != 0
				at++
				// The place after the flag is never a cut of its own.
			}
			if wide {
				if at+2 > len(d) {
					return nil, false
				}
				u = append(u, le.Uint16(d[at:]))
				at += 2
			} else {
				if at+1 > len(d) {
					return nil, false
				}
				u = append(u, uint16(d[at]))
				at++
			}
		}
		at += 4*rich + ext
		if at > len(d) {
			return nil, false
		}
		out = append(out, string(utf16.Decode(u)))
	}
	return out, true
}

func rk(v uint32) float64 {
	var f float64
	if v&2 != 0 {
		f = float64(int32(v) >> 2)
	} else {
		f = math.Float64frombits(uint64(v&^3) << 32)
	}
	if v&1 != 0 {
		f /= 100
	}
	return f
}

var xlsErrors = map[byte]string{0: "#NULL!", 7: "#DIV/0!", 0x0F: "#VALUE!", 0x17: "#REF!", 0x1D: "#NAME?", 0x24: "#NUM!", 0x2A: "#N/A"}

func xlsRows(recs []record, shared []string, dates []bool, d1904 bool) ([]Row, bool) {
	var rows []Row
	at := map[int]int{} // row number to place in rows
	put := func(r, c int, v, why string) {
		i, ok := at[r]
		if !ok {
			i = len(rows)
			at[r] = i
			rows = append(rows, Row{At: r + 1})
		}
		for len(rows[i].Cells) <= c {
			rows[i].Cells = append(rows[i].Cells, "")
		}
		rows[i].Cells[c] = v
		if why != "" && rows[i].Bad == "" {
			rows[i].Bad, rows[i].Note = "bad_cell", fmt.Sprintf("column %d: %s", c+1, why)
		}
	}
	num := func(f float64, xf int) string {
		if xf < len(dates) && dates[xf] {
			return serial(f, d1904)
		}
		s := fmt.Sprint(f)
		if f == math.Trunc(f) && math.Abs(f) < 1e15 {
			return fmt.Sprintf("%.0f", f)
		}
		return number(s+"e0", f)
	}
	deep := 0
	wait := [2]int{-1, 0} // a formula whose text comes in the next record
	for _, r := range recs {
		d := r.data
		switch r.id {
		case rBOF:
			deep++
			continue
		case rEOF:
			if deep--; deep == 0 {
				return sorted(rows), true
			}
			continue
		}
		if deep > 1 {
			continue // a chart placed on the sheet
		}
		if r.id == rString {
			if wait[0] >= 0 && len(d) >= 3 {
				s, _, ok := text8(d, int(le.Uint16(d)), 2)
				if !ok {
					return nil, false
				}
				put(wait[0], wait[1], s, "")
			}
			wait[0] = -1
			continue
		}
		if r.id != rFormula && r.id != rMulRK && r.id != rLabelSST && r.id != rNumber && r.id != rLabel && r.id != rBoolErr && r.id != rRK {
			continue
		}
		if len(d) < 6 {
			return nil, false
		}
		row, col, xf := int(le.Uint16(d)), int(le.Uint16(d[2:])), int(le.Uint16(d[4:]))
		short := map[uint16]int{rFormula: 14, rLabelSST: 10, rNumber: 14, rLabel: 9, rBoolErr: 8, rRK: 10}[r.id]
		if len(d) < short {
			return nil, false
		}
		switch r.id {
		case rLabelSST:
			i := int(le.Uint32(d[6:]))
			if i >= len(shared) {
				return nil, false
			}
			put(row, col, shared[i], "")
		case rNumber:
			put(row, col, num(math.Float64frombits(le.Uint64(d[6:])), xf), "")
		case rRK:
			put(row, col, num(rk(le.Uint32(d[6:])), xf), "")
		case rMulRK:
			for i := 4; i+6 <= len(d)-2; i += 6 {
				put(row, col, num(rk(le.Uint32(d[i+2:])), int(le.Uint16(d[i:]))), "")
				col++
			}
		case rLabel:
			s, _, ok := text8(d[6:], int(le.Uint16(d[6:])), 2)
			if !ok {
				return nil, false
			}
			put(row, col, s, "")
		case rBoolErr:
			if d[7] == 0 {
				put(row, col, map[bool]string{true: "TRUE", false: "FALSE"}[d[6] != 0], "")
			} else {
				e := xlsErrors[d[6]]
				put(row, col, e, "Excel shows an error here ("+e+")")
			}
		case rFormula:
			if d[12] != 0xFF || d[13] != 0xFF {
				put(row, col, num(math.Float64frombits(le.Uint64(d[6:])), xf), "")
				break
			}
			switch d[6] {
			case 0:
				wait = [2]int{row, col}
			case 1:
				put(row, col, map[bool]string{true: "TRUE", false: "FALSE"}[d[8] != 0], "")
			case 2:
				e := xlsErrors[d[8]]
				put(row, col, e, "Excel shows an error here ("+e+")")
			}
		}
	}
	return nil, false // no end: the sheet is cut off
}

// sorted puts the rows in order and fills in the empty ones between them.
func sorted(rows []Row) []Row {
	top := 0
	by := map[int]Row{}
	for _, r := range rows {
		by[r.At] = r
		top = max(top, r.At)
	}
	out := make([]Row, 0, len(rows))
	gap := 0
	for i := 1; i <= top; i++ {
		if r, ok := by[i]; ok {
			out = append(out, r)
			gap = 0
		} else if gap++; gap <= 1000 {
			out = append(out, Row{At: i})
		}
	}
	return out
}
