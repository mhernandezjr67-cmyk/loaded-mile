// Package paper fills in the CMS-1500 (02/12) for payers that want a claim on
// paper. It prints only what goes in the boxes, onto the red form that the office
// buys, and lists what a person still has to write or attach.
package paper

import (
	"fmt"
	"strings"
)

// Print positions, ten characters to the inch and six lines to the inch. Line 1
// is the first print line of the sheet.
//
// Lines and columns come from the Medicare Claims Processing Manual, chapter 26,
// section 30. That table counts from the form's alignment mark, eight lines down
// (1.33 inches). The boxes the 2012 form added or moved (21 and 22, and the
// qualifiers of 14 and 15) follow the NUCC's instruction manual, version 12.0.
const (
	rows = 66
	cols = 80
	down = 8
)

// spot is a place on the form. line counts from the alignment mark.
type spot struct{ line, col, width int }

var spots = map[string]spot{
	"1 Medicare": {3, 1, 1}, "1 Medicaid": {3, 8, 1}, "1 TRICARE": {3, 15, 1}, "1 Group Health Plan": {3, 31, 1}, "1 Other": {3, 45, 1}, "1a": {3, 50, 29},
	"2": {5, 1, 28}, "3 month": {5, 31, 2}, "3 day": {5, 34, 2}, "3 year": {5, 37, 4}, "3 M": {5, 42, 1}, "3 F": {5, 47, 1}, "4": {5, 50, 29},
	"5": {7, 1, 28}, "6 Self": {7, 33, 1}, "6 Spouse": {7, 38, 1}, "6 Child": {7, 42, 1}, "6 Other": {7, 47, 1}, "7": {7, 50, 29},
	"5 city": {9, 1, 24}, "5 state": {9, 26, 3}, "7 city": {9, 50, 23}, "7 state": {9, 74, 4},
	"5 ZIP": {11, 1, 12}, "7 ZIP": {11, 50, 12},
	"9": {13, 1, 28}, "11": {13, 50, 29},
	"9a": {15, 1, 28}, "10a YES": {15, 35, 1}, "10a NO": {15, 41, 1}, "11a month": {15, 53, 2}, "11a day": {15, 56, 2}, "11a year": {15, 59, 4}, "11a M": {15, 68, 1}, "11a F": {15, 75, 1},
	"10b YES": {17, 35, 1}, "10b NO": {17, 41, 1}, "10b state": {17, 45, 2},
	"10c YES": {19, 35, 1}, "10c NO": {19, 41, 1}, "11b qualifier": {17, 50, 2}, "11b": {17, 53, 26}, "11c": {19, 50, 29},
	"9d": {21, 1, 28}, "11d YES": {21, 52, 1}, "11d NO": {21, 57, 1},
	"12": {25, 7, 24}, "13": {25, 56, 22},
	"14 month": {27, 2, 2}, "14 day": {27, 5, 2}, "14 year": {27, 8, 4}, "14 qualifier": {27, 17, 3},
	"15 qualifier": {27, 31, 3}, "15 month": {27, 37, 2}, "15 day": {27, 40, 2}, "15 year": {27, 43, 4}, "18 month": {29, 54, 2}, "18 day": {29, 57, 2}, "18 year": {29, 60, 4},
	"19 first line": {30, 26, 23}, "19": {31, 1, 48},
	"21 indicator": {32, 42, 1}, "22": {33, 50, 11}, "22 original number": {33, 61, 18}, "23": {35, 50, 29},
	"25": {51, 1, 15}, "25 EIN": {51, 19, 1}, "26": {51, 23, 14}, "27 YES": {51, 38, 1}, "27 NO": {51, 43, 1}, "28": {51, 51, 9}, "29": {51, 62, 8},
	"33 area code": {52, 66, 3}, "33 phone": {52, 70, 9},
	"32 name": {53, 23, 26}, "32 street": {54, 23, 26}, "32 city": {55, 23, 26}, "33 name": {53, 50, 29}, "33 street": {54, 50, 29}, "33 city": {55, 50, 29},
	"31": {55, 1, 21}, "31 date": {56, 13, 8}, "32a": {56, 24, 10}, "33a": {56, 51, 10}, "33b": {56, 62, 17},
	// The payer's address and the page number sit above the alignment mark.
	"payer name": {4 - down, 38, 41}, "payer street": {5 - down, 38, 41}, "payer second line": {6 - down, 38, 41}, "payer city": {7 - down, 38, 41}, "page": {8 - down, 32, 14},
}

func init() {
	for i, letter := range strings.Split("ABCDEFGHIJKL", "") {
		spots["21"+letter] = spot{33 + i/4, []int{3, 16, 29, 42}[i%4], 7}
	}
	for i := range linesOnPage {
		at := 39 + 2*i
		for name, s := range map[string]spot{"from month": {at, 1, 2}, "from day": {at, 4, 2}, "from year": {at, 7, 2}, "to month": {at, 10, 2}, "to day": {at, 13, 2}, "to year": {at, 16, 2},
			"B": {at, 19, 2}, "C": {at, 22, 1}, "D": {at, 25, 6}, "modifier 1": {at, 33, 2}, "modifier 2": {at, 36, 2}, "modifier 3": {at, 39, 2}, "modifier 4": {at, 42, 2}, "E": {at, 45, 4}, "F": {at, 50, 8}, "G": {at, 59, 4},
			"I": {at - 1, 65, 2}, "J": {at - 1, 68, 11}, "J NPI": {at, 68, 11}} {
			spots[fmt.Sprintf("24.%d %s", i+1, name)] = s
		}
	}
}

const linesOnPage = 6

// Box is one thing printed on the form.
type Box struct {
	Box   string `json:"box"` // the box number, and which part of it
	Value string `json:"value"`
	Line  int    `json:"line"`
	Col   int    `json:"column"`
}

// Page is one sheet.
type Page struct {
	Boxes []Box `json:"boxes"`
}

// put writes a value into a box. A value that does not fit is an error, because
// a cut number is a wrong number.
func (p *page) put(box, value string) {
	if value == "" {
		return
	}
	s, ok := spots[box]
	if !ok {
		panic("no box " + box)
	}
	if n := len(value); n > s.width {
		p.f.fail("Box %s has room for %d characters, and %q has %d.", strings.Fields(box)[0], s.width, value, n)
		return
	}
	p.Boxes = append(p.Boxes, Box{box, value, s.line + down, s.col})
}

// right writes a value against the right edge of its box.
func (p *page) right(box, value string) {
	if s := spots[box]; len(value) < s.width {
		value = strings.Repeat(" ", s.width-len(value)) + value
	}
	p.put(box, value)
}

// Text is the sheet as 66 lines of 80 characters.
func (p Page) Text() string {
	grid := make([][]byte, rows)
	for i := range grid {
		grid[i] = []byte(strings.Repeat(" ", cols))
	}
	for _, b := range p.Boxes {
		copy(grid[b.Line-1][b.Col-1:], b.Value)
	}
	var out strings.Builder
	for _, l := range grid {
		out.WriteString(strings.TrimRight(string(l), " ") + "\n")
	}
	return out.String()
}
