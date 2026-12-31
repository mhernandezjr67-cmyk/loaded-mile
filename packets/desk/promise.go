package desk

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Promise is one paper that a letter says is enclosed.
type Promise struct {
	Kind       string   `json:"kind"`
	Date       string   `json:"date"`
	DocumentID string   `json:"document_id"`
	TripID     string   `json:"trip_id"` // empty when the paper is not about one trip, such as a contract
	Quotes     []string `json:"quotes,omitempty"`
}

var (
	// "- Run report of 2026-03-02 (TRP-1-run_report-1)", as the payments part writes it
	promised = regexp.MustCompile(`(?m)^- ([A-Z][a-z]*(?: [a-z]+)*) of (\d{4}-\d{2}-\d{2})? ?\(([^()\n]+)\)(: ")?`)
	// A letter that speaks of papers without that list. "Enclosed" in any form is taken seriously.
	speaks = regexp.MustCompile(`(?i)\b(enclos\w*|attach(ed|ment|ments)|(is|are) with this letter|comes? with this letter|see the (record|report)s? (here|with))\b`)
	tail   = regexp.MustCompile(`-([a-z_]+?)(?:-\d+)?$`)
	names  = regexp.MustCompile(`(?m)^Patient: (.+?), member `)
)

// Promises reads which papers a letter says are with it. vague is true when it speaks of papers and does not list them.
func Promises(text string) (list []Promise, vague bool) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	at := promised.FindAllStringSubmatchIndex(text, -1)
	sub := func(m []int, n int) string {
		if m[2*n] < 0 {
			return ""
		}
		return text[m[2*n]:m[2*n+1]]
	}
	for i, m := range at {
		p := Promise{Kind: strings.ReplaceAll(strings.ToLower(sub(m, 1)), " ", "_"), Date: sub(m, 2), DocumentID: sub(m, 3)}
		if t := tail.FindStringSubmatchIndex(p.DocumentID); t != nil && p.DocumentID[t[2]:t[3]] == p.Kind {
			p.TripID = p.DocumentID[:t[0]]
		}
		if m[8] >= 0 { // the record's own words, over as many lines as they need
			end := len(text)
			if i+1 < len(at) {
				end = at[i+1][0]
			}
			body := text[m[1]:end]
			if e := strings.Index(body, "\"\n\nPlease correct the payment."); e >= 0 {
				body = body[:e] // what follows are the approver's own words
			} else if e := strings.LastIndex(body, "\"\n"); e >= 0 {
				body = body[:e]
			} else {
				body = strings.TrimSuffix(strings.TrimSpace(body), `"`)
			}
			p.Quotes = strings.Split(body, `"; "`)
		}
		if !slices.ContainsFunc(list, func(x Promise) bool { return x.DocumentID == p.DocumentID }) {
			list = append(list, p)
		}
	}
	return list, len(list) == 0 && speaks.MatchString(text)
}

// otherPerson tells whether a letter's patient and a record's patient can be the same.
// Payers and crews write names differently, so a middle name, capitals and accents do not count. An empty name proves nothing.
func otherPerson(letter, record string) bool {
	cut := func(s string) []string {
		return strings.FieldsFunc(strings.ToUpper(plain.Replace(s)), func(r rune) bool { return !unicode.IsLetter(r) })
	}
	a, b := cut(letter), cut(record)
	if len(a) == 0 {
		return false
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(a) == 0 {
		return true
	}
	for _, x := range a {
		if !slices.Contains(b, x) {
			return strings.Join(cut(letter), "") != strings.Join(cut(record), "") // "Mc Donald" and "McDonald"
		}
	}
	return false
}

var plain = strings.NewReplacer("'", "", "’", "", "á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n", "Á", "A", "É", "E", "Í", "I", "Ó", "O", "Ú", "U", "Ü", "U", "Ñ", "N")

// flat makes two texts comparable: only the way of writing quotes, dashes and spaces may differ.
func flat(s string) string {
	s = strings.NewReplacer("’", "'", "‘", "'", "“", `"`, "”", `"`, "–", "-", "—", "-").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}
