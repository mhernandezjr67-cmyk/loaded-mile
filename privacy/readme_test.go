package main

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"loadedmile/privacy/book"
	"loadedmile/privacy/law"
	"loadedmile/privacy/letters"
	"loadedmile/privacy/web"
)

// Every field, kind and reason has to be in the README.
func TestReadmeNamesEverything(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, v := range []any{book.Request{}, book.Event{}, book.View{}, book.Due{}, book.Trip{}, book.Sent{}, book.Pause{}, book.Ask{}, book.Answer{}, book.Keeping{}, book.Hold{}, book.Kept{}, book.Batch{}, book.Person{}, book.Breach{}, book.BreachEvent{}, book.BreachView{}, book.Agency{}, letters.Letter{}, web.Work{}} {
		r := reflect.TypeOf(v)
		for i := range r.NumField() {
			n, _, _ := strings.Cut(r.Field(i).Tag.Get("json"), ",")
			if !strings.Contains(text, `"`+n+`"`) && !strings.Contains(text, "`"+n+"`") {
				t.Errorf("%s.%s is not in the README", r, n)
			}
		}
	}
	words := []string{}
	for k := range book.Types {
		words = append(words, k)
	}
	for k := range book.Kinds {
		words = append(words, k)
	}
	for _, g := range append(law.NoCopy, law.NoAmend...) {
		words = append(words, g.ID)
	}
	for _, x := range law.Bases {
		words = append(words, x.ID)
	}
	for k := range law.Exceptions {
		words = append(words, k)
	}
	for _, w := range words {
		if !strings.Contains(text, "`"+w+"`") {
			t.Errorf("%s is not in the README", w)
		}
	}
}
