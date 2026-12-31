package table

import (
	"bytes"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// decode turns the usual Windows encodings into UTF-8.
func decode(b []byte) (string, string, error) {
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		b = b[3:]
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}), bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		if len(b)%2 != 0 {
			return "", "", bad("its text is cut off in the middle of a letter")
		}
		little := b[0] == 0xFF
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			if little {
				u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
			} else {
				u = append(u, uint16(b[i+1])|uint16(b[i])<<8)
			}
		}
		return string(utf16.Decode(u)), "", nil
	}
	if bytes.IndexByte(b[:min(len(b), 65536)], 0) >= 0 {
		return "", "", bad("it is not text, Excel, NEMSIS, 837 or 835")
	}
	if utf8.Valid(b) {
		return string(b), "", nil
	}
	var s strings.Builder
	s.Grow(len(b) + len(b)/8)
	for _, c := range b {
		if c >= 0x80 && c < 0xA0 {
			s.WriteRune(windows[c-0x80])
		} else {
			s.WriteRune(rune(c))
		}
	}
	return s.String(), "The file is in an older Windows text format. It was converted; check names with accents.", nil
}

var windows = [32]rune{'€', '\uFFFD', '‚', 'ƒ', '„', '…', '†', '‡', 'ˆ', '‰', 'Š', '‹', 'Œ', '\uFFFD', 'Ž', '\uFFFD',
	'\uFFFD', '‘', '’', '“', '”', '•', '–', '—', '˜', '™', 'š', '›', 'œ', '\uFFFD', 'ž', 'Ÿ'}

func readCSV(s, name string) (*Table, error) {
	t := &Table{ID: name, File: name, Source: CSV}
	raw := splitCSV(s, separator(s))
	if len(raw) == 0 {
		return nil, bad("it has no rows")
	}
	if err := finish(t, raw); err != nil {
		return nil, err
	}
	return t, nil
}

// separator tries each usual one and keeps the one that gives the steadiest,
// widest rows.
func separator(s string) byte {
	head := s
	if len(head) > 1<<16 {
		head = head[:1<<16]
		if i := strings.LastIndexByte(head, '\n'); i > 0 {
			head = head[:i]
		}
	}
	best, score := byte(','), 0
	for _, c := range []byte{',', '\t', '|', ';'} {
		count := map[int]int{}
		for _, r := range splitCSV(head, c) {
			if len(r.Cells) > 1 {
				count[len(r.Cells)]++
			}
		}
		for w, n := range count {
			if v := n * min(w, 12); v > score {
				best, score = c, v
			}
		}
	}
	return best
}

// splitCSV is forgiving in the ways exports go wrong. A quote inside a word stays
// as it is. A quoted value that never closes ends at its own line, marked bad, so
// it can not swallow the rest of the file.
func splitCSV(s string, sep byte) []Row {
	rows := splitWide(s, sep, 0)
	// The usual width of a row shows when a stray quote has joined several.
	count := map[int]int{}
	usual := 0
	for _, r := range rows {
		count[len(r.Cells)]++
		if n := len(r.Cells); count[n] > count[usual] || count[n] == count[usual] && n > usual {
			usual = n
		}
	}
	if usual < 2 {
		return rows
	}
	return splitWide(s, sep, usual)
}

func splitWide(s string, sep byte, usual int) []Row {
	var rows []Row
	line, i := 1, 0
	for i < len(s) {
		start, at := i, line
		cells, next, lines, open, odd := oneRow(s, i, sep)
		if usual > 0 && lines > 1 && !open {
			if len(cells) != usual {
				open = true
			} else if odd {
				// It has the right width, but perhaps by swallowing whole rows. If the
				// next line is a full row by itself, it is one.
				j := i + strings.IndexByte(s[i:], '\n') + 1
				if c, _, _, o, _ := oneRow(s, j, sep); !o && len(c) == usual {
					open = true
				}
			}
		}
		r := Row{At: at}
		if open {
			// Read the line again as plain text.
			end := strings.IndexByte(s[start:], '\n')
			if end < 0 {
				end = len(s)
			} else {
				end += start
			}
			r.Cells = strings.Split(strings.TrimSuffix(s[start:end], "\r"), string(sep))
			r.Bad, r.Note = "bad_cell", "a quotation mark opens and never closes"
			next, lines = min(end+1, len(s)), 1
		} else {
			r.Cells = cells
			if odd {
				r.Odd = "a quotation mark stands inside a quoted value. Two rows may have run together"
			}
		}
		rows = append(rows, r)
		i = next
		line += lines
	}
	// A last line with no line end and too few values was cut off.
	if n := len(rows); n > 2 && !strings.HasSuffix(s, "\n") && len(rows[n-1].Cells) < len(rows[n-2].Cells) && rows[n-1].Bad == "" &&
		len(trimRight(rows[n-1].Cells)) > 1 && len(rows[n-2].Cells) == len(rows[n-3].Cells) {
		rows[n-1].Bad, rows[n-1].Note = "cut_off", "the file stops in the middle of this row"
	}
	return rows
}

// maxQuoted keeps one stray quotation mark from joining thousands of rows.
const maxQuoted = 200

func oneRow(s string, i int, sep byte) (cells []string, next, lines int, open, odd bool) {
	for {
		if i < len(s) && s[i] == '"' {
			var b strings.Builder
			i++
			inside := 0
			for {
				if i >= len(s) || inside > maxQuoted {
					return nil, 0, 0, true, false
				}
				c := s[i]
				if c == '"' {
					if i+1 < len(s) && s[i+1] == '"' {
						b.WriteByte('"')
						i += 2
						continue
					}
					if i+1 >= len(s) || s[i+1] == sep || s[i+1] == '\n' || s[i+1] == '\r' {
						i++
						break
					}
					// A quote in the middle, such as 5'10" tall.
					odd = true
					b.WriteByte('"')
					i++
					continue
				}
				if c == '\n' {
					inside++
				}
				b.WriteByte(c)
				i++
			}
			lines += inside
			cells = append(cells, b.String())
		} else {
			j := i
			for j < len(s) && s[j] != sep && s[j] != '\n' {
				j++
			}
			v := s[i:j]
			if j >= len(s) || s[j] == '\n' {
				v = strings.TrimSuffix(v, "\r")
			}
			cells = append(cells, v)
			i = j
		}
		if i < len(s) && s[i] == '\r' {
			i++
		}
		if i >= len(s) {
			return cells, i, lines + 1, false, odd
		}
		if s[i] == '\n' {
			return cells, i + 1, lines + 1, false, odd
		}
		i++ // the separator
		if i >= len(s) {
			return append(cells, ""), i, lines + 1, false, odd
		}
	}
}
