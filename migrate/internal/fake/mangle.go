package fake

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
)

// Mangle damages one place in an export the way real files get damaged, and says
// what it did. The same seed does the same damage.
func Mangle(dir string, seed int64) (string, error) {
	r := rand.New(rand.NewPCG(uint64(seed), 5))
	var files []string
	ds, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, d := range ds {
		if strings.HasSuffix(d.Name(), ".csv") || strings.HasSuffix(d.Name(), ".txt") {
			files = append(files, d.Name())
		}
	}
	name := files[r.IntN(len(files))]
	p := filepath.Join(dir, name)
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	eol := "\r\n"
	ls := strings.SplitAfter(string(b), eol)
	sep := ","
	if strings.HasSuffix(name, ".txt") {
		sep = "\t"
	}
	if len(ls) < 20 {
		return Mangle(dir, seed+1<<40) // too short a file, take another
	}
	// Any row well below the heading.
	at := 6 + r.IntN(len(ls)-8)
	row := strings.TrimSuffix(ls[at], eol)
	cells := strings.Split(row, sep)
	i := r.IntN(len(cells))
	what := ""
	switch k := r.IntN(12); k {
	case 0:
		what = "a row is gone"
		ls[at] = ""
	case 1:
		what = "the file is cut off"
		ls = ls[:at+1]
		ls[at] = row[:len(row)/2]
	case 2:
		what = "a quotation mark opens and never closes"
		cells[i] = `"` + cells[i]
		ls[at] = strings.Join(cells, sep) + eol
	case 3:
		what = "a value too many"
		cells = append(cells[:i], append([]string{"x"}, cells[i:]...)...)
		ls[at] = strings.Join(cells, sep) + eol
	case 4:
		what = "a value is missing and the rest moved left"
		cells = append(cells[:i], cells[i+1:]...)
		ls[at] = strings.Join(cells, sep) + eol
	case 5:
		what = "a line break in the middle of a row"
		cells[i] = "half" + eol + "other half"
		ls[at] = strings.Join(cells, sep) + eol
	case 6:
		what = "a digit is different"
		j := strings.IndexAny(cells[i], "0123456789")
		if j < 0 {
			what = "nothing"
			break
		}
		cells[i] = cells[i][:j] + string('0'+(cells[i][j]-'0'+1+byte(r.IntN(8)))%10) + cells[i][j+1:]
		ls[at] = strings.Join(cells, sep) + eol
	case 7:
		what = "a value is empty"
		cells[i] = ""
		ls[at] = strings.Join(cells, sep) + eol
	case 8:
		what = "a value is garbage"
		cells[i] = "#REF!"
		ls[at] = strings.Join(cells, sep) + eol
	case 9:
		what = "a row is there twice"
		ls[at] += ls[at]
	case 10:
		what = "two rows run together"
		ls[at] = row
	case 11:
		what = "two values changed places"
		j := (i + 1) % len(cells)
		cells[i], cells[j] = cells[j], cells[i]
		ls[at] = strings.Join(cells, sep) + eol
	}
	return fmt.Sprintf("%s, line %d, value %d: %s", name, at+1, i+1, what), os.WriteFile(p, []byte(strings.Join(ls, "")), 0o644)
}
