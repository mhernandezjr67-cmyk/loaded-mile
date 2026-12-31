package work

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"loadedmile/golive/gather"
)

// Group is what one part wants to know from somebody.
type Group struct {
	Part   string       `json:"part"`
	About  gather.About `json:"about"`
	Points []Item       `json:"points"`
}

// Sheet is what we would like to know from one person. all adds what can wait.
func (v View) Sheet(role string, all bool, parts map[string]gather.About) []Group {
	out := []Group{}
	for _, it := range v.Items {
		if it.Who != role || !it.Open || !it.Must && !all || it.State == "change" { // that one was answered
			continue
		}
		i := slices.IndexFunc(out, func(g Group) bool { return g.Part == it.Part })
		if i < 0 {
			a, ok := parts[it.Part]
			if !ok {
				a = gather.About{Title: "Our own questions"}
			}
			i = len(out)
			out = append(out, Group{Part: it.Part, About: a, Points: []Item{}})
		}
		out[i].Points = append(out[i].Points, it)
	}
	return out
}

// Text is a sheet for a mail.
func Text(r gather.Role, reach Event, groups []Group, today string) string {
	var b strings.Builder
	n := 0
	for _, g := range groups {
		n += len(g.Points)
	}
	fmt.Fprintf(&b, "Questions about ambulance billing software\n%s, %s\n", r.Name, today)
	if reach.Name != "" {
		fmt.Fprintf(&b, "For %s\n", reach.Name)
	}
	b.WriteString("\n" + wrap(fmt.Sprintf("We build software that bills for ambulance services. It is not in use with real patients yet. "+
		"Below %s that we could not settle ourselves. "+
		"For each, please tell us what is right, and where we can read it. The number in front helps us to file your answer.", map[bool]string{true: "is one point", false: fmt.Sprintf("are %d points", n)}[n == 1]), "") + "\n")
	i := 0
	for _, g := range groups {
		fmt.Fprintf(&b, "\n\n%s\n", strings.ToUpper(g.About.Title))
		if g.About.Text != "" {
			b.WriteString(wrap(g.About.Text, "") + "\n")
		}
		for _, p := range g.Points {
			i++
			b.WriteString("\n" + wrap(fmt.Sprintf("%d. %s", i, gather.Plain(p.Text)), "   ") + "\n")
			if p.Until != "" {
				b.WriteString(wrap("   Until we know: "+gather.Plain(p.Until), "   ") + "\n")
			}
			fmt.Fprintf(&b, "   Our number: %s\n   Answer:\n", p.ID)
		}
	}
	return b.String()
}

func wrap(s, in string) string {
	var b strings.Builder
	at := 0
	lead := s[:len(s)-len(strings.TrimLeft(s, " "))]
	b.WriteString(lead)
	at = len(lead)
	for i, w := range strings.Fields(s) {
		n := utf8.RuneCountInString(w)
		if i > 0 && at+1+n > 78 {
			b.WriteString("\n" + in)
			at = len(in)
		} else if i > 0 {
			b.WriteString(" ")
			at++
		}
		b.WriteString(w)
		at += n
	}
	return b.String()
}
