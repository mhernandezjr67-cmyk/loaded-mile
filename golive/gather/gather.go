// Package gather reads what every part says about itself in its README: what was never verified, what is not built, and
// what a person has to check before real use. It only reads.
package gather

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Point is one thing that a part says is still open.
type Point struct {
	ID    string `json:"id"`
	Part  string `json:"part"`
	Under string `json:"under"` // the heading it stands under
	Text  string `json:"text"`  // as written there, with its marks
	Until string `json:"until"` // what the program does until somebody knows
	Who   string `json:"who"`   // who can settle it
	Must  bool   `json:"must"`  // before the first real patient
	Print string `json:"print"` // changes when the words change
}

// headings under which parts write such things. Each chat has its own words for it.
var headings = regexp.MustCompile(`(?i)^(.*not verified|what is not confirmed|not confirmed.*|before real .*|what is not real yet|not here yet|not there yet|not done( yet)?|not built|not connected yet|what is not connected yet|limits|known limits|what it cannot tell|what it does not know|what to know before relying on it)$`)

var (
	heading = regexp.MustCompile(`^(#{1,4}) +(.*?)\s*$`)
	item    = regexp.MustCompile(`^([-*]|\d+\.) +(.*)$`)
	rule    = regexp.MustCompile(`^\|[\s:|-]+\|?$`)
	named   = regexp.MustCompile(`^U-?[a-z0-9-]+$|^U\d+$`)
)

// Book is one reading of all parts.
type Book struct {
	Points []Point
	Silent []string         // parts that name nothing open
	Parts  map[string]About // what each part is
}

// About is how a part introduces itself.
type About struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

// Read gathers the points of every folder below root that has a README.
func Read(root string) (*Book, error) {
	files, err := filepath.Glob(filepath.Join(root, "*", "README.md"))
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	b, seen := &Book{Parts: map[string]About{}, Silent: []string{}}, map[string]bool{}
	for _, f := range files {
		part := filepath.Base(filepath.Dir(f))
		text, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		list := Parse(part, string(text))
		if len(list) == 0 {
			if _, err := os.Stat(filepath.Join(filepath.Dir(f), "go.mod")); err != nil {
				continue // no program
			}
			b.Silent = append(b.Silent, part)
		}
		b.Parts[part] = introduce(part, string(text))
		for _, p := range list {
			first := p.ID
			for n := 2; seen[p.ID]; n++ { // the same words twice in one part
				p.ID = first + "~" + strconv.Itoa(n)
			}
			seen[p.ID] = true
			b.Points = append(b.Points, p)
		}
	}
	return b, nil
}

// introduce takes the title and the first paragraph.
func introduce(part, text string) About {
	a := About{Title: strings.ToUpper(part[:1]) + part[1:]}
	var words []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "# ") && len(words) == 0:
			a.Title = strings.TrimSpace(line[2:])
			continue
		case line == "" && len(words) == 0:
			continue
		case line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "```") || strings.HasPrefix(line, "|"):
			a.Text = Plain(strings.Join(words, " "))
			return a
		}
		words = append(words, line)
	}
	a.Text = Plain(strings.Join(words, " "))
	return a
}

var link = regexp.MustCompile(`\[([^\]]*)\]\(([^)\s]*)\)`)

// Plain takes the marks out of a text, for paper. Addresses on the web stay, those of our own files go.
func Plain(s string) string {
	s = link.ReplaceAllStringFunc(s, func(m string) string {
		x := link.FindStringSubmatch(m)
		if strings.HasPrefix(x[2], "http") {
			return x[1] + " (" + x[2] + ")"
		}
		return x[1]
	})
	return strings.NewReplacer("**", "", "`", "").Replace(s)
}

// Parse takes the points out of one README.
func Parse(part, text string) []Point {
	var out []Point
	in, level, under, code := false, 0, "", false
	var cur *Point     // the point whose lines go on
	var table []string // the heads of a table
	flush := func() {
		if cur != nil && strings.TrimSpace(cur.Text) != "" {
			cur.finish(part, under)
			out = append(out, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			code = !code
			flush()
			continue
		}
		if code {
			continue
		}
		if m := heading.FindStringSubmatch(line); m != nil {
			flush()
			table = nil
			if in && len(m[1]) <= level {
				in = false
			}
			if headings.MatchString(m[2]) {
				in, level, under = true, len(m[1]), m[2]
			}
			continue
		}
		if !in {
			continue
		}
		plain := strings.TrimSpace(line)
		switch {
		case plain == "":
			flush()
			table = nil
		case strings.HasPrefix(plain, "|"):
			flush()
			if rule.MatchString(plain) {
				continue
			}
			c := cells(plain)
			if table == nil {
				table = c
				continue
			}
			p := &Point{}
			if len(c) > 1 && named.MatchString(c[0]) {
				p.ID, c = part+"-"+c[0], c[1:]
			}
			p.Text = c[0]
			if len(c) > 1 {
				p.Until = strings.Join(c[1:], " ")
			}
			cur = p
			flush()
		case item.MatchString(plain) && len(line)-len(strings.TrimLeft(line, " ")) < 2:
			flush()
			cur = &Point{Text: item.FindStringSubmatch(plain)[2]}
		case cur != nil: // the next line of a point, or a point below it
			cur.Text += " " + strings.TrimPrefix(plain, "- ")
		default: // a sentence of its own. One that only leads to a list is dropped below
			if !strings.HasSuffix(plain, ":") {
				cur = &Point{Text: plain}
			}
		}
	}
	flush()
	// A sentence such as "These could not be confirmed" that stands before a list is no point.
	return slices.DeleteFunc(out, func(p Point) bool { return lead.MatchString(p.Text) })
}

var lead = regexp.MustCompile(`(?i)^(these (could not|are recorded|need|are not in)|no official page was found|the page \*\*settings\*\*|source: )`)

func cells(line string) []string {
	line = strings.Trim(line, "|")
	out := []string{}
	for _, c := range strings.Split(strings.ReplaceAll(line, `\|`, "\x00"), "|") {
		out = append(out, strings.TrimSpace(strings.ReplaceAll(c, "\x00", "|")))
	}
	return out
}

var letters = regexp.MustCompile(`[^a-z0-9]+`)

func short(s string, n int) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])[:n]
}

// finish names the point. The name comes from its first words, so that it lives on when the end is written anew.
func (p *Point) finish(part, under string) {
	p.Part, p.Under = part, under
	p.Text = strings.Join(strings.Fields(p.Text), " ")
	p.Until = strings.Join(strings.Fields(p.Until), " ")
	w := strings.Fields(letters.ReplaceAllString(strings.ToLower(p.Text), " "))
	if p.ID == "" {
		p.ID = part + "-" + short(strings.Join(w[:min(6, len(w))], " "), 8)
	}
	p.Print = short(p.Text+"|"+p.Until, 12)
	p.Who, p.Must = Sort(p)
}
