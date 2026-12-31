// Command build-tables turns the official files from CMS and CDC into the small
// tables in codes/data. It reads the files as downloaded and unpacked:
//
//	build-tables -in DIR -out codes/data
//
// DIR/icd/<start date>/     icd10cm_order_*.txt of each edition
// DIR/icd/<newest>/         icd10cm_tabular_*.xml and icd10cm_index_*.xml
// DIR/zip/<start date>/     ZIP5_*.txt
// DIR/hcpcs/<start date>/   HCPC*_ANWEB*.txt
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/xml"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func find(dir, pattern string) string {
	var out string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if ok, _ := filepath.Match(pattern, strings.ToLower(filepath.Base(p))); err == nil && ok && !strings.Contains(strings.ToLower(p), "addenda") {
			out = p
		}
		return nil
	})
	return out
}

func editions(dir string) []string {
	list, err := os.ReadDir(dir)
	must(err)
	var out []string
	for _, d := range list {
		if _, err := time.Parse(time.DateOnly, d.Name()); err == nil {
			out = append(out, d.Name())
		}
	}
	slices.Sort(out)
	return out
}

func save(path string, b []byte) {
	var z bytes.Buffer
	w, _ := gzip.NewWriterLevel(&z, 9)
	w.Write(b)
	w.Close()
	must(os.WriteFile(path, z.Bytes(), 0o644))
	fmt.Printf("%s: %d bytes, %d zipped\n", path, len(b), z.Len())
}

// span follows one code through the editions: in force from the first edition
// that has it with the same meaning until the day before the first one without.
type span struct{ from, to, value string }

func follow(days []string, sets []map[string]string) map[string][]span {
	out := map[string][]span{}
	for i, set := range sets {
		for code, v := range set {
			l := out[code]
			if n := len(l); n > 0 && l[n-1].to == "" && l[n-1].value == v {
				continue
			} else if n > 0 && l[n-1].to == "" {
				l[n-1].to = dayBefore(days[i])
			}
			out[code] = append(l, span{days[i], "", v})
		}
		for code, l := range out {
			if _, ok := set[code]; !ok && l[len(l)-1].to == "" {
				l[len(l)-1].to = dayBefore(days[i])
			}
		}
	}
	return out
}

func dayBefore(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	must(err)
	return t.AddDate(0, 0, -1).Format(time.DateOnly)
}

func table(path, head string, all map[string][]span) {
	var keys []string
	for k := range all {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b bytes.Buffer
	b.WriteString(head + "\n")
	for _, k := range keys {
		for _, s := range all[k] {
			fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", k, s.from, s.to, s.value)
		}
	}
	save(path, b.Bytes())
}

func dot(c string) string {
	if len(c) > 3 {
		return c[:3] + "." + c[3:]
	}
	return c
}

func main() {
	in, out := flag.String("in", "", "folder with the official files"), flag.String("out", "codes/data", "where the tables go")
	flag.Parse()

	// Diagnosis codes. Column 15 is 1 for a code that can be billed and 0 for a heading.
	days := editions(*in + "/icd")
	var sets []map[string]string
	for _, d := range days {
		p := find(*in+"/icd/"+d, "icd10cm*order*.txt")
		raw, err := os.ReadFile(p)
		must(err)
		set := map[string]string{}
		for _, l := range strings.Split(strings.ReplaceAll(string(raw), "\r", ""), "\n") {
			if len(l) > 77 {
				set[dot(strings.TrimSpace(l[6:13]))] = l[14:15] + "\t" + strings.TrimSpace(l[77:])
			}
		}
		if len(set) < 90000 {
			log.Fatalf("%s: only %d codes", p, len(set))
		}
		fmt.Println(d, len(set), "diagnosis codes")
		sets = append(sets, set)
	}
	table(*out+"/icd10cm.tsv.gz", "code\tfrom\tto\tbillable\ttitle\tfirst edition "+days[0], follow(days, sets))
	newest := *in + "/icd/" + days[len(days)-1]
	notes(find(newest, "icd10cm_tabular_*.xml"), *out+"/notes.tsv.gz")
	index(find(newest, "icd10cm_index_*.xml"), *out+"/index.tsv.gz")

	// ZIP codes, with the rural mark Medicare pays by.
	days, sets = editions(*in+"/zip"), nil
	for _, d := range days {
		raw, err := os.ReadFile(find(*in+"/zip/"+d, "zip5_*.txt"))
		must(err)
		set := map[string]string{}
		for _, l := range strings.Split(string(raw), "\n") {
			if len(l) > 16 {
				set[l[2:7]] = l[:2] + "\t" + map[string]string{" ": "urban", "R": "rural", "B": "super_rural"}[l[14:15]]
			}
		}
		fmt.Println(d, len(set), "ZIP codes")
		sets = append(sets, set)
	}
	table(*out+"/zip.tsv.gz", "zip\tfrom\tto\tstate\tarea\tfirst edition "+days[0], follow(days, sets))

	// HCPCS codes and modifiers.
	days, sets = editions(*in+"/hcpcs"), nil
	for _, d := range days {
		raw, err := os.ReadFile(find(*in+"/hcpcs/"+d, "hcpc*anweb*.txt"))
		must(err)
		set := map[string]string{}
		last := ""
		for _, l := range strings.Split(strings.ReplaceAll(string(raw), "\r", ""), "\n") {
			if len(l) < 91 {
				if len(l) > 11 && last != "" {
					set[last] += " " + strings.TrimSpace(l[11:])
				}
				continue
			}
			code, kind := strings.TrimSpace(l[:5]), l[10:11]
			if kind == "3" || kind == "7" {
				last = code
				set[code] = strings.TrimSpace(l[11:91])
			} else if code == last {
				set[code] += " " + strings.TrimSpace(l[11:91])
			}
		}
		if len(set) < 7000 {
			log.Fatalf("%s: only %d HCPCS codes", d, len(set))
		}
		fmt.Println(d, len(set), "HCPCS codes")
		sets = append(sets, set)
	}
	table(*out+"/hcpcs.tsv.gz", "code\tfrom\tto\ttitle\tfirst edition "+days[0], follow(days, sets))
}

type note struct {
	Notes []string `xml:"note"`
}

type diag struct {
	Name       string   `xml:"name"`
	Includes   note     `xml:"includes"`
	Terms      note     `xml:"inclusionTerm"`
	Excludes1  note     `xml:"excludes1"`
	Excludes2  note     `xml:"excludes2"`
	CodeFirst  note     `xml:"codeFirst"`
	UseMore    note     `xml:"useAdditionalCode"`
	CodeAlso   note     `xml:"codeAlso"`
	SeventhNow struct{} `xml:"sevenChrNote"`
	Kids       []diag   `xml:"diag"`
}

// notes keeps the instructions printed under each code: what may not be coded
// together, what comes first, and other names for the same thing.
func notes(path, out string) {
	raw, err := os.ReadFile(path)
	must(err)
	var doc struct {
		Chapters []struct {
			Name     string `xml:"name"`
			Sections []struct {
				ID        string `xml:"id,attr"`
				Excludes1 note   `xml:"excludes1"`
				CodeFirst note   `xml:"codeFirst"`
				Diags     []diag `xml:"diag"`
			} `xml:"section"`
		} `xml:"chapter"`
	}
	must(xml.Unmarshal(raw, &doc))
	var b bytes.Buffer
	b.WriteString("code\tkind\twords\n")
	line := func(code, kind string, n note) {
		for _, w := range n.Notes {
			fmt.Fprintf(&b, "%s\t%s\t%s\n", code, kind, strings.Join(strings.Fields(w), " "))
		}
	}
	var walk func(diag)
	walk = func(d diag) {
		line(d.Name, "also_called", d.Includes)
		line(d.Name, "also_called", d.Terms)
		line(d.Name, "never_with", d.Excludes1)
		line(d.Name, "separate", d.Excludes2)
		line(d.Name, "code_first", d.CodeFirst)
		line(d.Name, "add_code", d.UseMore)
		line(d.Name, "code_also", d.CodeAlso)
		for _, k := range d.Kids {
			walk(k)
		}
	}
	for _, c := range doc.Chapters {
		for _, s := range c.Sections {
			line(s.ID, "never_with", s.Excludes1)
			line(s.ID, "code_first", s.CodeFirst)
			for _, d := range s.Diags {
				walk(d)
			}
		}
	}
	save(out, b.Bytes())
}

type term struct {
	Title title  `xml:"title"`
	Code  string `xml:"code"`
	See   string `xml:"see"`
	Kids  []term `xml:"term"`
}

// title is an index entry's words, with the ones in brackets (which do not change the code) kept in brackets.
type title string

func (t *title) UnmarshalXML(d *xml.Decoder, s xml.StartElement) error {
	var b strings.Builder
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch x := tok.(type) {
		case xml.CharData:
			b.Write(x)
		case xml.EndElement:
			if x.Name == s.Name {
				*t = title(strings.Join(strings.Fields(b.String()), " "))
				return nil
			}
		}
	}
}

var codeOnly = regexp.MustCompile(`^[A-Z][0-9A][0-9A-Z](\.[0-9A-Z]{1,4})?$`)

// index keeps the alphabetic index: words a person would look up, and where they lead.
func index(path, out string) {
	raw, err := os.ReadFile(path)
	must(err)
	var doc struct {
		Letters []struct {
			Main []term `xml:"mainTerm"`
		} `xml:"letter"`
	}
	must(xml.Unmarshal(raw, &doc))
	var b bytes.Buffer
	b.WriteString("words\tcode\n")
	n := 0
	plain := func(s string) string { // the words that count: no brackets, no order, no capitals
		s = regexp.MustCompile(`\([^)]*\)`).ReplaceAllString(strings.ToLower(s), " ")
		f := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
		f = slices.DeleteFunc(f, func(w string) bool { return w == "traumatic" }) // the index leaves it out when it points to a fracture
		slices.Sort(f)
		return strings.Join(slices.Compact(f), " ")
	}
	where := map[string]string{}
	type pointer struct{ words, to string }
	var see []pointer
	var walk func(string, term)
	walk = func(before string, t term) {
		words := strings.TrimPrefix(before+", "+string(t.Title), ", ")
		if c := strings.TrimSuffix(strings.TrimSpace(t.Code), ".-"); codeOnly.MatchString(strings.TrimSuffix(c, "-")) {
			n++
			fmt.Fprintf(&b, "%s\t%s\n", words, strings.TrimSuffix(c, "-"))
			if k := plain(words); where[k] == "" {
				where[k] = strings.TrimSuffix(c, "-")
			}
		} else if t.See != "" {
			see = append(see, pointer{words, t.See})
		}
		for _, k := range t.Kids {
			walk(words, k)
		}
	}
	for _, l := range doc.Letters {
		for _, m := range l.Main {
			walk("", m)
		}
	}
	led := 0
	for range 4 { // a pointer can lead to another pointer
		var left []pointer
		for _, x := range see { // "Fracture, hip: see Fracture, femur, neck" leads to the code found there
			c := where[plain(x.to)]
			if c == "" {
				left = append(left, x)
				continue
			}
			led++
			fmt.Fprintf(&b, "%s\t%s\n", x.words, c)
			if k := plain(x.words); where[k] == "" {
				where[k] = c
			}
		}
		see = left
	}
	fmt.Println(n, "index entries,", led, "that point to another, and", len(see), "that lead nowhere here")
	save(out, b.Bytes())
}
