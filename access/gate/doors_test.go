package gate

import (
	"encoding/json"
	"net/url"
	"testing"
)

// A link from one part to another leads to that part's door, and nothing else on a page is touched.
func TestLinksBetweenParts(t *testing.T) {
	d := Doors{}
	for at, site := range map[string]string{"http://127.0.0.1:8134": "https://dispatch.example.com", "http://127.0.0.1": "http://127.0.0.1:9"} {
		to, err := url.Parse(at)
		if err != nil {
			t.Fatal(err)
		}
		d.Add(to, site)
	}
	for in, out := range map[string]string{
		`<a href="http://127.0.0.1:8134">x</a>`:               `<a href="https://dispatch.example.com">x</a>`,
		`<a class=x HREF='HTTP://127.0.0.1:8134/a?b=c#d'>`:    `<a class=x HREF='https://dispatch.example.com/a?b=c#d'>`,
		`<a href="http://127.0.0.1/x">`:                       `<a href="http://127.0.0.1:9/x">`,
		`<a href="http://127.0.0.1:81340/">`:                  `<a href="http://127.0.0.1:81340/">`,
		`<a href="http://127.0.0.1:8134.evil.example/">`:      `<a href="http://127.0.0.1:8134.evil.example/">`,
		`<a href="http://127.0.0.1:8134@evil.example/">`:      `<a href="http://127.0.0.1:8134@evil.example/">`,
		`<a href="/a">http://127.0.0.1:8134</a>`:              `<a href="/a">http://127.0.0.1:8134</a>`,
		`<input data-href="http://127.0.0.1:8134" value="x">`: `<input data-href="http://127.0.0.1:8134" value="x">`,
	} {
		if got := string(d.in([]byte(in))); got != out {
			t.Errorf("%s\n gives %s\n  want %s", in, got, out)
		}
	}
}

func TestNumber(t *testing.T) {
	for at, want := range map[string]int{"list[]": 5, "list[] without closed": 3, "none[]": 0, "a.b": 7, "list": -1, "a": -1, "a.c": -1, "a.b.c": -1, "odd[] without closed": -1, "word[]": -1} {
		n, err := number(map[string]any{"list": []any{map[string]any{"closed": ""}, map[string]any{}, map[string]any{"closed": false}, map[string]any{"closed": "2026-12-31"}, map[string]any{"closed": true}}, "none": nil, "odd": []any{1}, "word": "x", "a": map[string]any{"b": json.Number("7")}}, at)
		if want < 0 && err == nil || want >= 0 && (err != nil || n != want) {
			t.Errorf("%s gives %d, %v", at, n, err)
		}
	}
}
