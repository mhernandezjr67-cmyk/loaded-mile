// Package letter prints a letter as a PDF, with the papers that go with it behind it.
package letter

import (
	"fmt"
	"strings"
	"time"

	"loadedmile/packets/bundle"
	"loadedmile/packets/paper"
)

type Sheet struct {
	From     []string    `json:"from"` // the sender's name, address and phone
	To       []string    `json:"to"`
	Date     string      `json:"date"`
	Subject  string      `json:"subject"`
	About    [][2]string `json:"about"` // reference lines such as claim numbers
	Text     string      `json:"text"`
	Fax      bool        `json:"fax"` // adds a cover page
	Enclosed []string    `json:"-"`   // names of the papers behind the letter
	Papers   []byte      `json:"-"`   // the papers, as one PDF
}

// Whole returns the document and its number of pages.
func (s Sheet) Whole() ([]byte, int, error) {
	more := 0
	if len(s.Papers) > 0 {
		var err error
		if more, err = bundle.Pages(s.Papers); err != nil {
			return nil, 0, fmt.Errorf("the papers cannot be opened: %w", err)
		}
	}
	// The cover page names the number of pages, which is known only after printing once.
	raw, n, err := s.pdf(0, more)
	if err == nil && s.Fax {
		raw, n, err = s.pdf(n+more, more)
	}
	if err != nil || more == 0 {
		return raw, n, err
	}
	if raw, err = bundle.Join(raw, s.Papers); err != nil {
		return nil, 0, err
	}
	if got, err := bundle.Pages(raw); err != nil || got != n+more {
		return nil, 0, fmt.Errorf("the letter has %d pages and should have %d", got, n+more)
	}
	return raw, n + more, nil
}

func (s Sheet) pdf(total, more int) ([]byte, int, error) {
	day, _ := time.Parse(time.DateOnly, s.Date)
	p := paper.Plain(s.Subject, day)
	block := func(lines []string) string { return strings.Join(lines, "\n") }
	if s.Fax {
		p.Lines("B", "FAX\n\n")
		p.Lines("", "To:\n"+block(s.To)+"\n\nFrom:\n"+block(s.From)+"\n\nDate: "+s.Date)
		p.Lines("", fmt.Sprintf("Pages, with this one: %d\n\n", total))
		p.Lines("", "Private health information. This fax is only for the person or office named above. If it reached you by mistake, call the sender at once, and destroy it. Do not read, copy or share it.")
		p.Next()
	}
	p.Lines("", block(s.From)+"\n\n"+s.Date+"\n\n"+block(s.To)+"\n\n")
	p.Lines("B", "Re: "+s.Subject)
	for _, a := range s.About {
		if a[1] != "" {
			p.Lines("", a[0]+": "+a[1])
		}
	}
	p.Lines("", "\n"+s.Text)
	if more > 0 {
		word := "pages"
		if more == 1 {
			word = "page"
		}
		p.Lines("", fmt.Sprintf("\nPapers behind this letter, %d %s:\n%s", more, word, block(s.Enclosed)))
	}
	return p.Done()
}
