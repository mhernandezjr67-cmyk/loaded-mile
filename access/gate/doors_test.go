package gate

import (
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
