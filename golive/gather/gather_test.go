package gather

import (
	"os"
	"strings"
	"testing"
)

func read(t *testing.T, root string) *Book {
	t.Helper()
	b, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRead(t *testing.T) {
	b := read(t, "../testdata/parts")
	want := []struct{ id, who, text, until string }{
		{"alpha-U01", "medicaid", "Whether Texas Medicaid wants a | in the note", "Leaves it out."},
		{"alpha-U02", "medicare", "Whether Novitas, Medicare's contractor, wants part miles", "Sends them."},
		{"alpha-", "coder", "How far `charted` miles may differ from **the map**. It is a second line.", ""},
		{"beta-", "lawyer", "**It is not legal advice.** A lawyer should read [the rule](https://example.org/rule) first.", ""},
		{"beta-", "build", "Letters are not sent yet. `gamma` could take them.", ""},
		{"beta-", "know", "**It is one minute behind.** The page says so.", ""},
		{"beta-", "clearing", "**Office Ally** and its hours were never asked.", ""},
		{"beta-", "testers", "The Spanish was not read by a translator.", ""},
		{"beta-", "owner", "The disk has to be encrypted.", ""},
		{"gamma-", "owner", "Everything is kept forever.", ""},
		{"gamma-", "owner", "Everything is kept forever.", ""},
	}
	if len(b.Points) != len(want) {
		t.Fatalf("%d points, not %d: %+v", len(b.Points), len(want), b.Points)
	}
	ids := map[string]bool{}
	for i, w := range want {
		p := b.Points[i]
		if !strings.HasPrefix(p.ID, w.id) || p.Who != w.who || p.Text != w.text || p.Until != w.until || p.Print == "" || p.Part == "" {
			t.Errorf("point %d: %+v, not %+v", i, p, w)
		}
		if ids[p.ID] {
			t.Errorf("%s is there twice", p.ID)
		}
		ids[p.ID] = true
	}
	if b.Points[2].Under != "What is not confirmed" || b.Points[7].Under != "Before real use, still to do" {
		t.Error("the headings are wrong", b.Points[2].Under, b.Points[7].Under)
	}
	for i, must := range []bool{true, true, true, true, false, false, true, true, true, false, false} {
		if b.Points[i].Must != must {
			t.Errorf("%s: before the first patient %v", b.Points[i].Text, !must)
		}
	}
	if len(b.Silent) != 1 || b.Silent[0] != "quiet" {
		t.Error("silent", b.Silent)
	}
	if a := b.Parts["alpha"]; a.Title != "Alpha engine" || a.Text != "Checks trips against the rules, one by one." {
		t.Errorf("%+v", a)
	}
	if a := b.Parts["gamma"]; a.Title != "Gamma" || a.Text != "" {
		t.Errorf("%+v", a)
	}
}

// The name of a point outlives a change at its end, and its print tells of any change.
func TestNames(t *testing.T) {
	one := func(s string) Point { return Parse("x", "## Not verified\n- "+s+"\n")[0] }
	a, b, c := one("Whether the plan wants a letter first."), one("Whether **the plan** wants a letter first, or a call."), one("Nobody asked whether the plan wants it.")
	if a.ID != b.ID || a.Print == b.Print || a.ID == c.ID {
		t.Error(a, b, c)
	}
	if u := Parse("x", "## Not verified\n| ID | a | b |\n|--|--|--|\n| U-far-miles | How far? | Asks. |\n")[0]; u.ID != "x-U-far-miles" || u.Text != "How far?" {
		t.Error(u)
	}
	if u := Parse("x", "## Limits\n| What | Then |\n|--|--|\n| No map | A line. |\n")[0]; u.Text != "No map" || u.Until != "A line." || u.Who != "know" {
		t.Error(u)
	}
}

func TestPlain(t *testing.T) {
	if s := Plain("**A** [b](../c) and `d` at [e](https://e.org/x)"); s != "A b and d at e (https://e.org/x)" {
		t.Error(s)
	}
}

func TestByHand(t *testing.T) {
	for id, who := range byHand {
		if RoleOf(strings.TrimSuffix(who, "!")) == nil {
			t.Errorf("%s: there is no %q", id, who)
		}
	}
	for _, r := range Roles {
		if r.Name == "" || r.Ask == "" || RoleOf(r.ID).Name != r.Name {
			t.Error(r)
		}
	}
	p := Parse("compliance", "## Not verified\n| ID | a | b |\n|--|--|--|\n| U-scope | State law | x |\n")[0]
	if p.Who != "doctor" || !p.Must {
		t.Errorf("a point sorted by hand went to %s", p.Who)
	}
}

// The real folders change every day. Nothing here fails because of that: it only has to find a good part of them.
func TestRealParts(t *testing.T) {
	if _, err := os.Stat("../../claims/README.md"); err != nil {
		t.Skip("the other folders are not here")
	}
	b := read(t, "../..")
	if len(b.Points) < 200 {
		t.Errorf("only %d points were found", len(b.Points))
	}
	here := map[string]bool{}
	for _, p := range b.Points {
		here[p.ID] = true
		if RoleOf(p.Who) == nil || strings.TrimSpace(Plain(p.Text)) == "" {
			t.Errorf("%+v", p)
		}
	}
	for id := range byHand {
		if !here[id] {
			t.Logf("::warning::golive/gather/by-hand.json names %s, which no part says any more", id)
		}
	}
}
