// Package engine protects an ambulance billing company from audits and fraud
// claims. It checks each claim against its chart before the claim goes out,
// watches for patterns, tracks money that must go back, and builds audit
// packets. Everything it or a person decides goes into a log that shows changes.
package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Date is a day written YYYY-MM-DD. Empty means nobody recorded it.
type Date string

const dayFormat = "2006-01-02"

func (d Date) Valid() bool {
	t, err := time.Parse(dayFormat, string(d))
	return err == nil && t.Year() >= 1900 && t.Format(dayFormat) == string(d)
}

func (d Date) time() time.Time {
	t, _ := time.Parse(dayFormat, string(d))
	return t
}

func (d Date) Add(days int) Date { return Date(d.time().AddDate(0, 0, days).Format(dayFormat)) }

func (d Date) month() string {
	if len(d) < 7 {
		return ""
	}
	return string(d[:7])
}

func (d *Date) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errors.New("a date must be text like 2026-12-30")
	}
	if s != "" && !Date(s).Valid() {
		return fmt.Errorf("%q is not a real date written YYYY-MM-DD", s)
	}
	*d = Date(s)
	return nil
}

// Days counts from a to b. It is negative when b comes first.
func Days(a, b Date) int { return int(b.time().Sub(a.time()).Hours() / 24) }

// Quantity holds miles or units in thousandths, so no floating point is used.
type Quantity int64

func (q Quantity) String() string {
	sign, v := "", int64(q)
	if v < 0 {
		sign, v = "-", -v
	}
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%s%d.%03d", sign, v/1000, v%1000), "0"), ".")
}

func (q Quantity) MarshalJSON() ([]byte, error) { return []byte(q.String()), nil }

func (q *Quantity) UnmarshalJSON(b []byte) error {
	whole, frac, _ := strings.Cut(string(b), ".")
	n, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || n < 0 || n > 9_999_999 || len(frac) > 3 || strings.HasPrefix(whole, "-") {
		return fmt.Errorf("%s is not a number of miles or units with up to three decimals", b)
	}
	f, err := strconv.ParseUint((frac + "000")[:3], 10, 16)
	if err != nil {
		return fmt.Errorf("%s is not a number of miles or units with up to three decimals", b)
	}
	*q = Quantity(n*1000 + int64(f)) //nolint:gosec // f is under 1000
	return nil
}

func dollars(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return fmt.Sprintf("%s$%d.%02d", sign, cents/100, cents%100)
}

// Read decodes one JSON value. A field name it does not know is an error, so a
// typing mistake can never pass for a missing record. The records shared with the
// claims engine are the exception: that program learns new fields, and one of them
// must not stop a day's work here. Such a name is skipped, and the answer lists it.
func Read(r io.Reader, into any) error {
	raw, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("the input could not be read: %w", err)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("the input is empty")
		}
		s, ok := into.(skipper)
		if !ok || !strings.HasPrefix(err.Error(), "json: unknown field") {
			return fmt.Errorf("the input could not be read: %w", err)
		}
		skipped := map[string]bool{}
		if err := strange(raw, reflect.TypeOf(into).Elem(), "", false, skipped); err != nil {
			return fmt.Errorf("the input could not be read: %w", err)
		}
		v := reflect.ValueOf(into).Elem()
		v.Set(reflect.Zero(v.Type()))
		d = json.NewDecoder(bytes.NewReader(raw))
		if err := d.Decode(into); err != nil {
			return fmt.Errorf("the input could not be read: %w", err)
		}
		s.skip(slices.Sorted(maps.Keys(skipped)))
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("the input has more than one JSON value")
	}
	return nil
}

// skipper is an input that holds records shared with the claims engine.
type skipper interface{ skip(names []string) }

var shared = []reflect.Type{reflect.TypeFor[Agency](), reflect.TypeFor[Trip](), reflect.TypeFor[Claim](), reflect.TypeFor[PriorClaim]()}

// strange walks the JSON beside the type it is read into. It gathers the names
// nobody here knows inside a shared record, and refuses one anywhere else.
func strange(raw []byte, ty reflect.Type, path string, inShared bool, skipped map[string]bool) error {
	for ty.Kind() == reflect.Pointer {
		ty = ty.Elem()
	}
	if reflect.PointerTo(ty).Implements(reflect.TypeFor[json.Unmarshaler]()) {
		return nil
	}
	switch ty.Kind() {
	case reflect.Slice:
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil {
			return nil // the wrong kind of value: the decoder itself says so better
		}
		for _, x := range list {
			if err := strange(x, ty.Elem(), path, inShared, skipped); err != nil {
				return err
			}
		}
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil {
			return nil
		}
		inShared = inShared || slices.Contains(shared, ty)
		known := map[string]reflect.Type{}
		for i := range ty.NumField() {
			name, _, _ := strings.Cut(ty.Field(i).Tag.Get("json"), ",")
			known[strings.ToLower(name)] = ty.Field(i).Type
		}
		for name, x := range fields {
			at := strings.TrimPrefix(path+"."+name, ".")
			next, ok := known[strings.ToLower(name)]
			if !ok && !inShared {
				return fmt.Errorf("json: unknown field %q", name)
			}
			if !ok {
				skipped[at] = true
				continue
			}
			if err := strange(x, next, at, inShared, skipped); err != nil {
				return err
			}
		}
	}
	return nil
}

func toJSON(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		panic("this value cannot be written as JSON: " + err.Error()) // only our own types come here
	}
	return bytes.TrimRight(b.Bytes(), "\n")
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func yes(b *bool) bool      { return b != nil && *b }
func no(b *bool) bool       { return b != nil && !*b }
func blank(s string) bool   { return strings.TrimSpace(s) == "" }
func words(s string) string { return strings.ReplaceAll(s, "_", " ") }

func has[T comparable](list []T, v T) bool { return slices.Contains(list, v) }

// plain keeps only letters and digits, in lower case, so "O'Neil" and "ONEIL"
// or two ways of writing a member ID compare as the same.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

func count(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + one + "s"
}

// each runs f for 0 to n-1, several at a time.
func each(n int, f func(int)) {
	var wg sync.WaitGroup
	next := make(chan int)
	for range min(n, 16) {
		wg.Go(func() {
			for i := range next {
				f(i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}

func moment(d Date, clock string) (time.Time, bool) {
	t, err := time.Parse(dayFormat+" 15:04", string(d)+" "+clock)
	return t, err == nil
}

func jsonInto(raw []byte, v any) error { return json.Unmarshal(raw, v) }
