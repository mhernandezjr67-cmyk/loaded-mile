package match

import (
	"testing"
	"time"

	"loadedmile/hospital/visit"
)

var texas, _ = time.LoadLocation("America/Chicago")

func trip(change func(*Trip)) *Trip {
	t := &Trip{AgencyID: "BAY", TripID: "T1", HospitalID: "STB", Way: "to", Date: "2026-12-20", At: "2026-12-20T14:20:00-06:00",
		Patient: Patient{Last: "Ravenel", First: "Minerva", DOB: "1943-06-19", Sex: "F", Phone: "(713) 555-0142", Address: &visit.Address{Street: "12 Oak St", City: "Houston", State: "TX", ZIP: "77002"}, Members: []string{"1EG4-TE5-MK73"}}}
	if change != nil {
		change(t)
	}
	return t
}

func stay(change func(*visit.Visit)) *visit.Visit {
	v := &visit.Visit{HospitalID: "STB", Number: "V100", MRN: "778812", Status: "here", Admit: "2026-12-20T14:28:00-06:00", First: time.Date(2026, 12, 20, 20, 30, 0, 0, time.UTC),
		Person: visit.Person{Last: "RAVENEL", First: "MINERVA", DOB: "1943-06-19", Sex: "F", Phone: "713-555-0142", Address: &visit.Address{Street: "12 OAK STREET", City: "HOUSTON", State: "TX", ZIP: "77002-1200"}},
		Cards:  []visit.Card{{Member: "1EG4TE5MK73"}}}
	if change != nil {
		change(v)
	}
	return v
}

func TestLook(t *testing.T) {
	bare := func(v *visit.Visit) { v.Person.Phone, v.Person.Address, v.Cards = "", nil, nil }
	for name, x := range map[string]struct {
		t    func(*Trip)
		v    func(*visit.Visit)
		want string
	}{
		"the same":                                        {nil, nil, Sure},
		"only name, birth date and time":                  {nil, bare, Sure},
		"another hospital":                                {func(t *Trip) { t.HospitalID = "HPH" }, nil, No},
		"taken back":                                      {nil, func(v *visit.Visit) { v.Status = "cancelled" }, No},
		"another day":                                     {func(t *Trip) { t.At, t.Date = "2026-12-18T14:20:00-06:00", "2026-12-18" }, nil, No},
		"a day later, after they went home":               {func(t *Trip) { t.At = "2026-12-22T14:20:00-06:00" }, func(v *visit.Visit) { v.Discharge = "2026-12-21T09:00:00-06:00" }, No},
		"brought back during the stay":                    {func(t *Trip) { t.At = "2026-12-22T14:20:00-06:00" }, nil, Sure},
		"only the day is known":                           {func(t *Trip) { t.At = "" }, nil, Sure},
		"a short name":                                    {func(t *Trip) { t.Patient.First = "Min" }, bare, Maybe},
		"Liz and Elizabeth":                               {func(t *Trip) { t.Patient.First = "Liz" }, func(v *visit.Visit) { v.Person.First = "ELIZABETH ANN" }, Sure},
		"a letter wrong in the first name":                {func(t *Trip) { t.Patient.First = "Minerwa" }, nil, Sure},
		"the same, nothing else to go by":                 {func(t *Trip) { t.Patient.First = "Minerwa" }, bare, Maybe},
		"two last names":                                  {func(t *Trip) { t.Patient.Last = "Ravenel Soto" }, nil, Sure},
		"junior":                                          {func(t *Trip) { t.Patient.Last = "Ravenel Jr." }, nil, Sure},
		"accents":                                         {func(t *Trip) { t.Patient.Last = "Rávenel" }, nil, Sure},
		"married name":                                    {func(t *Trip) { t.Patient.Last = "Thibodeaux" }, nil, Maybe},
		"day and month mixed up":                          {func(t *Trip) { t.Patient.DOB = "1943-06-18" }, bare, Maybe},
		"birth date off, insurance the same":              {func(t *Trip) { t.Patient.DOB = "1943-06-18" }, nil, Sure},
		"no birth date":                                   {func(t *Trip) { t.Patient.DOB = "" }, bare, Maybe},
		"another birth date":                              {func(t *Trip) { t.Patient.DOB = "1971-02-03" }, nil, No},
		"the other sex":                                   {func(t *Trip) { t.Patient.Sex = "M" }, nil, Maybe},
		"the hospital had no name":                        {nil, func(v *visit.Visit) { v.Person = visit.Person{Last: "TRAUMA", First: "ZULU"} }, No},
		"first and last the wrong way round":              {func(t *Trip) { t.Patient.First, t.Patient.Last = "Ravenel", "Minerva" }, nil, Sure},
		"the crew wrote the visit number, name a bit off": {func(t *Trip) { t.VisitNumber = "v-100"; t.Patient.First = "M"; t.Patient.DOB = "" }, bare, Sure},
		"the crew wrote the visit number of somebody else": {func(t *Trip) {
			t.VisitNumber = "V100"
			t.Patient.First = "Otis"
			t.Patient.Last = "Quill"
			t.Patient.DOB = "1950-01-01"
		}, nil, Maybe},
		"picked up as they left":                      {func(t *Trip) { t.Way = "from"; t.At = "2026-12-23T10:00:00-06:00" }, func(v *visit.Visit) { v.Discharge = "2026-12-23T09:10:00-06:00" }, Sure},
		"picked up after they had been gone for days": {func(t *Trip) { t.Way = "from"; t.At = "2026-12-26T10:00:00-06:00" }, func(v *visit.Visit) { v.Discharge = "2026-12-23T09:10:00-06:00" }, No},
		"picked up before they came":                  {func(t *Trip) { t.Way = "from"; t.At = "2026-12-20T08:00:00-06:00" }, nil, No},
	} {
		if f := Look(trip(x.t), stay(x.v), texas); f.Level != x.want {
			t.Errorf("%s: %s, want %s (agrees %v, differs %v)", name, f.Level, x.want, f.Agrees, f.Differs)
		}
	}
}

func TestChoose(t *testing.T) {
	twin := stay(func(v *visit.Visit) { v.Person.First, v.Number, v.MRN = "MINERVE", "V101", "778813" })
	if f, _ := Choose(trip(nil), []*visit.Visit{twin, stay(nil)}, texas); f == nil || f.Visit.Number != "V100" {
		t.Fatal("the twin", f)
	}
	if f, l := Choose(trip(func(t *Trip) { t.Patient.First = "Minervo" }), []*visit.Visit{twin, stay(nil)}, texas); f != nil || len(l) != 2 {
		t.Fatal("two names that are both close", f, l)
	}
	// Twice on one day.
	late := stay(func(v *visit.Visit) { v.Number, v.Admit = "V200", "2026-12-20T21:00:00-06:00" })
	if f, _ := Choose(trip(nil), []*visit.Visit{late, stay(nil)}, texas); f == nil || f.Visit.Number != "V100" {
		t.Fatal("twice", f)
	}
	soon := stay(func(v *visit.Visit) { v.Number, v.Admit = "V300", "2026-12-20T15:30:00-06:00" })
	if f, l := Choose(trip(nil), []*visit.Visit{soon, stay(nil)}, texas); f != nil || len(l) != 2 {
		t.Fatal("twice within the hour", f)
	}
	if f, _ := Choose(trip(func(t *Trip) { t.VisitNumber = "V300" }), []*visit.Visit{soon, stay(nil)}, texas); f == nil || f.Visit.Number != "V300" {
		t.Fatal("the number settles it", f)
	}
	if f, l := Choose(trip(nil), nil, texas); f != nil || len(l) != 0 {
		t.Fatal("nothing")
	}
}
