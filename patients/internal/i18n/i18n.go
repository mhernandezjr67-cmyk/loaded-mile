// Package i18n holds every word a patient sees, in English and Spanish.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"time"
)

//go:embed en.json es.json
var files embed.FS

// Words maps a language to its phrases.
var Words = map[string]map[string]string{"en": load("en"), "es": load("es")}

func load(lang string) map[string]string {
	b, err := files.ReadFile(lang + ".json")
	if err != nil {
		panic(err)
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		panic(lang + ".json: " + err.Error())
	}
	return m
}

// T gives a phrase in a language, with its blanks filled in.
func T(lang, key string, args ...any) string {
	s, ok := Words[lang][key]
	if !ok {
		if s, ok = Words["en"][key]; !ok {
			return "[" + key + "]"
		}
	}
	if len(args) > 0 {
		return fmt.Sprintf(s, args...)
	}
	return s
}

var meses = []string{"enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre"}

// Day writes a date the way people read it. JSON always uses YYYY-MM-DD.
func Day(lang string, v any) string {
	d, ok := v.(time.Time)
	if p, isPtr := v.(*time.Time); isPtr {
		if p == nil {
			return ""
		}
		d, ok = *p, true
	}
	if !ok {
		return ""
	}
	if lang == "es" {
		return fmt.Sprintf("%d de %s de %d", d.Day(), meses[d.Month()-1], d.Year())
	}
	return d.Format("January 2, 2006")
}
