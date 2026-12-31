package desk

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/calls/books"
)

// Told is one ride as the desk may tell it.
type Told struct {
	TripID string      `json:"trip_id"`
	Day    string      `json:"service_date"`
	State  string      `json:"state"` // pay, plan, hold, wait, paid, nothing, agency
	Head   string      `json:"head"`  // the answer in one line
	Say    []string    `json:"say"`   // the reason, sentence by sentence
	Ask    []string    `json:"ask"`   // what we need from the caller, while they are on the line
	Money  books.Money `json:"money"`
	Owes   int64       `json:"owes_cents"`
	Rest   int64       `json:"rest_cents"` // open, but not for the patient: the insurance has to answer first
	Due    string      `json:"due_on"`
	From   string      `json:"from,omitempty"`
	To     string      `json:"to,omitempty"`
	Lines  []TellLine  `json:"lines,omitempty"`
	Claims []TellClaim `json:"claims,omitempty"`
	Code   bool        `json:"has_code"` // there is a bill with a code for the website
}

// TellLine is a charge in words.
type TellLine struct {
	What  string `json:"what"`
	Cents int64  `json:"cents"`
}

// TellClaim is a claim as an insurer or a hospital may hear it.
type TellClaim struct {
	Payer      string `json:"payer"`
	Number     string `json:"number"`
	SentOn     string `json:"sent_on"`
	AcceptedOn string `json:"accepted_on"`
	Result     string `json:"result"`
	AnsweredOn string `json:"answered_on"`
}

// words holds every sentence twice: said to the patient, and about the patient.
type words struct {
	pay, due, late, plan, paid, nothing, agency, waitChart, waitClaim, settling, second, held                          [2]string
	ride, charge, insurer, back, returned, off, deductible, coins, copay, notCovered, rest, forgiven, already, letters [2]string
	denied                                                                                                             [2]string
	holds                                                                                                              map[string][2]string
	months                                                                                                             []string
	date                                                                                                               func(t time.Time, m string) string
	codes                                                                                                              map[string]string
	mile                                                                                                               string
	estate                                                                                                             string
}

func same(s string) [2]string { return [2]string{s, s} }

var english = words{
	pay:        [2]string{"You owe %s for this ride.", "%s is owed for this ride."},
	due:        same("It is due on %s."),
	late:       same("It was due on %s."),
	plan:       [2]string{"You pay this in parts. The next part is %[1]s, on %[2]s.", "This is paid in parts. The next part is %[1]s, on %[2]s."},
	paid:       same("This bill is paid. Nothing more is owed."),
	nothing:    [2]string{"You owe nothing for this ride.", "Nothing is owed for this ride."},
	agency:     same("This bill is with a collection agency now, with %s open."),
	waitChart:  [2]string{"There is nothing to pay now. We are still preparing the claim for your insurance.", "There is nothing to pay now. The claim is still being prepared."},
	waitClaim:  same("There is nothing to pay now. We are waiting for %s."),
	settling:   same("There is nothing to pay now. The insurance has answered, and we are working out what is left."),
	second:     same("%s has answered. Now we are waiting for %s."),
	held:       [2]string{"You do not have to pay anything just now.", "Nothing has to be paid just now."},
	ride:       [2]string{"On %[1]s an ambulance took you from %[2]s to %[3]s.", "On %[1]s an ambulance took the patient from %[2]s to %[3]s."},
	charge:     same("The full price was %s."),
	insurer:    same("%[1]s paid %[2]s on %[3]s."),
	back:       same("%[1]s took back %[2]s on %[3]s."),
	returned:   same("We gave %[2]s back to %[1]s on %[3]s."),
	off:        same("%s came off, because of the insurer's own prices. Nobody has to pay that."),
	deductible: [2]string{"%[1]s says that %[2]s is your deductible, the part you pay before the insurance starts.", "%[1]s says that %[2]s is the deductible, the part to pay before the insurance starts."},
	coins:      [2]string{"%[1]s says that %[2]s is your share of the price.", "%[1]s says that %[2]s is the patient's share of the price."},
	copay:      [2]string{"%[1]s says that %[2]s is your copay for an ambulance.", "%[1]s says that %[2]s is the copay for an ambulance."},
	notCovered: same("%[1]s says that it does not cover %[2]s."),
	rest:       [2]string{"Another %s is still between us and the insurance. You do not have to pay that now.", "Another %s is still between us and the insurance. Nobody has to pay that now."},
	forgiven:   same("%s of the bill was forgiven."),
	already:    [2]string{"You have paid %s. Thank you.", "%s has been paid by the patient."},
	letters:    same("We sent %d letters about it, the last on %s."),
	denied:     same("%[1]s said no on %[2]s."),
	estate:     "The bill is owed by the estate. Nobody in the family has to pay it from their own money because of this call.",
	holds: map[string][2]string{
		"payer_pending":   same("The insurance is still working on it."),
		"insurance_added": [2]string{"You gave us an insurance, and we are asking it to pay.", "Another insurance was given to us, and we are asking it to pay."},
		"dispute":         [2]string{"You told us that something is wrong with this bill, and somebody is looking into it.", "Something is said to be wrong with this bill, and somebody is looking into it."},
		"help_request":    [2]string{"You asked for help with this bill, and it is not decided yet.", "Help with this bill was asked for, and it is not decided yet."},
		"bankruptcy":      same("There is a bankruptcy case."),
		"death":           same("We were told that the patient died."),
		"needs_review":    same("Somebody here is checking it."),
		"card_photo":      [2]string{"You sent us a photo of an insurance card, and somebody has to read it first.", "We got a photo of an insurance card, and somebody has to read it first."},
		"bad_address":     same("A letter came back to us, so the address has to be put right first."),
	},
	months: []string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"},
	date:   func(t time.Time, m string) string { return fmt.Sprintf("%s %d, %d", m, t.Day(), t.Year()) },
	mile:   "%s miles with the patient on board",
	codes: map[string]string{"A0426": "Advanced life support, not an emergency", "A0427": "Advanced life support, emergency", "A0428": "Basic life support, not an emergency", "A0429": "Basic life support, emergency", "A0433": "Advanced life support, level 2",
		"A0434": "Specialty care transport", "A0998": "Care without a ride", "A0425": "Miles"},
}

var spanish = words{
	pay:        [2]string{"Usted debe %s por este viaje.", "Se deben %s por este viaje."},
	due:        same("Vence el %s."),
	late:       same("Venció el %s."),
	plan:       [2]string{"Usted paga esto en partes. La próxima parte es de %[1]s, el %[2]s.", "Esto se paga en partes. La próxima parte es de %[1]s, el %[2]s."},
	paid:       same("Esta factura está pagada. No se debe nada más."),
	nothing:    [2]string{"Usted no debe nada por este viaje.", "No se debe nada por este viaje."},
	agency:     same("Esta factura está ahora con una agencia de cobros, con %s pendientes."),
	waitChart:  [2]string{"Por ahora no hay nada que pagar. Todavía estamos preparando el reclamo para su seguro.", "Por ahora no hay nada que pagar. El reclamo todavía se está preparando."},
	waitClaim:  same("Por ahora no hay nada que pagar. Estamos esperando a %s."),
	settling:   same("Por ahora no hay nada que pagar. El seguro ya respondió, y estamos calculando lo que queda."),
	second:     same("%s ya respondió. Ahora esperamos a %s."),
	held:       [2]string{"Usted no tiene que pagar nada por el momento.", "No hay que pagar nada por el momento."},
	ride:       [2]string{"El %[1]s usted viajó en ambulancia de %[2]s a %[3]s.", "El %[1]s el paciente viajó en ambulancia de %[2]s a %[3]s."},
	charge:     same("El precio completo fue de %s."),
	insurer:    same("%[1]s pagó %[2]s el %[3]s."),
	back:       same("%[1]s retiró %[2]s el %[3]s."),
	returned:   same("Devolvimos %[2]s a %[1]s el %[3]s."),
	off:        same("Se descontaron %s por los precios del propio seguro. Nadie tiene que pagar eso."),
	deductible: [2]string{"%[1]s dice que %[2]s es su deducible, la parte que usted paga antes de que empiece el seguro.", "%[1]s dice que %[2]s es el deducible, la parte que se paga antes de que empiece el seguro."},
	coins:      [2]string{"%[1]s dice que %[2]s es su parte del precio.", "%[1]s dice que %[2]s es la parte del paciente."},
	copay:      [2]string{"%[1]s dice que %[2]s es su copago por una ambulancia.", "%[1]s dice que %[2]s es el copago por una ambulancia."},
	notCovered: same("%[1]s dice que no cubre %[2]s."),
	rest:       [2]string{"Otros %s todavía están entre nosotros y el seguro. Usted no tiene que pagar eso ahora.", "Otros %s todavía están entre nosotros y el seguro. Nadie tiene que pagar eso ahora."},
	forgiven:   same("Se perdonaron %s de la factura."),
	already:    [2]string{"Usted ha pagado %s. Gracias.", "El paciente ha pagado %s."},
	letters:    same("Enviamos %d cartas sobre esto, la última el %s."),
	denied:     same("%[1]s dijo que no el %[2]s."),
	estate:     "La factura la debe la sucesión. Nadie de la familia tiene que pagarla de su propio dinero por esta llamada.",
	holds: map[string][2]string{
		"payer_pending":   same("El seguro todavía lo está revisando."),
		"insurance_added": [2]string{"Usted nos dio un seguro, y le estamos pidiendo que pague.", "Nos dieron otro seguro, y le estamos pidiendo que pague."},
		"dispute":         [2]string{"Usted nos dijo que algo está mal en esta factura, y alguien lo está revisando.", "Se dijo que algo está mal en esta factura, y alguien lo está revisando."},
		"help_request":    [2]string{"Usted pidió ayuda con esta factura, y todavía no se ha decidido.", "Se pidió ayuda con esta factura, y todavía no se ha decidido."},
		"bankruptcy":      same("Hay un caso de bancarrota."),
		"death":           same("Nos dijeron que el paciente falleció."),
		"needs_review":    same("Alguien aquí lo está revisando."),
		"card_photo":      [2]string{"Usted nos envió una foto de una tarjeta de seguro, y alguien tiene que leerla primero.", "Recibimos una foto de una tarjeta de seguro, y alguien tiene que leerla primero."},
		"bad_address":     same("Una carta nos fue devuelta, así que primero hay que corregir la dirección."),
	},
	months: []string{"enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre"},
	date:   func(t time.Time, m string) string { return fmt.Sprintf("%d de %s de %d", t.Day(), m, t.Year()) },
	mile:   "%s millas con el paciente a bordo",
	codes: map[string]string{"A0426": "Soporte vital avanzado, no emergencia", "A0427": "Soporte vital avanzado, emergencia", "A0428": "Soporte vital básico, no emergencia", "A0429": "Soporte vital básico, emergencia", "A0433": "Soporte vital avanzado, nivel 2",
		"A0434": "Transporte de cuidado especializado", "A0998": "Atención sin viaje", "A0425": "Millas"},
}

// Dollars writes cents as people read them.
func Dollars(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	s := fmt.Sprint(c / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, s, c%100)
}

func (w *words) day(s string) string {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return s
	}
	return w.date(t, w.months[t.Month()-1])
}

var home = map[string][2]string{"residence": {"home", "su casa"}, "home": {"home", "su casa"}}

func (w *words) place(s string) string {
	if h, ok := home[strings.ToLower(s)]; ok {
		if w == &spanish {
			return h[1]
		}
		return h[0]
	}
	return s
}

// What a caller can settle while on the line, by the question that is open about the trip.
var settle = map[string]string{
	"insurance_unknown": "Which insurance did they have on that day? Ask for the name on the card, the member number, and the phone number on its back.",
	"coverage_refused":  "Ask them to read the insurance card: the exact name on it, the member number and the birth date.",
	"bad_address":       "A letter came back. Ask for the address where letters arrive.",
	"insurance":         "The patient found an insurance. Ask for the name on the card and the member number.",
}

// Tell explains one ride to a caller. today decides what is late.
func Tell(p *books.Person, t *books.Trip, a *books.Agency, kind, level, lang, today string) Told {
	w := &english
	if lang == "es" {
		w = &spanish
	}
	who := 1
	if kind == "patient" {
		who = 0
	}
	payer := func(id string) string {
		for _, x := range a.Payers {
			if x.ID == id {
				return x.Name
			}
		}
		return id
	}
	out := Told{TripID: t.TripID, Day: t.Day, Money: t.Money, Say: []string{}, Ask: []string{}}
	say := func(s [2]string, v ...any) { out.Say = append(out.Say, fmt.Sprintf(s[who], v...)) }
	if level == Claims {
		out.From, out.To = t.From, t.To
		for _, c := range t.Claims {
			out.Claims = append(out.Claims, TellClaim{c.Payer, c.FilingID, c.SentOn, c.AcceptedOn, c.Result, c.AnsweredOn})
		}
		out.lines(w, t)
		out.Money = books.Money{Charged: t.Money.Charged, Insurers: t.Money.Insurers}
		out.State = "claim"
		if t.Day != "" && t.From != "" && t.To != "" {
			say([2]string{w.ride[1], w.ride[1]}, w.day(t.Day), w.place(t.From), w.place(t.To))
		}
		return out
	}

	b := t.Bill
	if b != nil {
		out.Code = b.Code != ""
	}
	waits := "" // the insurer whose answer is still to come
	answered := ""
	for _, c := range t.Claims {
		if c.Result == "" && c.SentOn != "" {
			waits = c.Payer
		} else if c.Result != "" {
			answered = c.Payer
		}
	}
	var holds []string
	if b != nil {
		for _, x := range b.Pauses {
			h, ok := w.holds[x.Reason]
			if !ok { // a new reason. The bill rests all the same
				h = w.holds["needs_review"]
			}
			if !slices.Contains(holds, h[who]) {
				holds = append(holds, h[who])
			}
		}
	}
	switch {
	case b != nil && b.Status == "collections":
		out.State, out.Head, out.Owes = "agency", fmt.Sprintf(w.agency[who], Dollars(max(b.Open, t.Money.Collections))), max(b.Open, t.Money.Collections)
	case t.Money.Collections > 0:
		out.State, out.Head, out.Owes = "agency", fmt.Sprintf(w.agency[who], Dollars(t.Money.Collections)), t.Money.Collections
	case b != nil && b.Status == "open" && b.Open > 0 && len(holds) > 0:
		out.State, out.Head, out.Owes = "hold", w.held[who], b.Open
		out.Say = append(out.Say, holds...)
	case b != nil && b.Status == "open" && b.Open > 0 && b.PlanNext != "":
		out.State, out.Head, out.Owes, out.Due = "plan", fmt.Sprintf(w.plan[who], Dollars(b.PlanAmount), w.day(b.PlanNext)), b.Open, b.PlanNext
	case b != nil && b.Status == "open" && b.Open > 0:
		out.State, out.Head, out.Owes, out.Due = "pay", fmt.Sprintf(w.pay[who], Dollars(b.Open)), b.Open, b.Due
		if b.Due != "" && b.Due < today {
			out.Head += " " + fmt.Sprintf(w.late[who], w.day(b.Due))
		} else if b.Due != "" {
			out.Head += " " + fmt.Sprintf(w.due[who], w.day(b.Due))
		}
	case t.Money.Open <= 0 && t.Money.Charged > 0 && t.Money.Patient > 0:
		out.State, out.Head = "paid", w.paid[who]
	case t.Money.Open <= 0 && t.Money.Charged > 0 || t.Stage == "closed" || b != nil && b.Status == "not_billable":
		out.State, out.Head = "nothing", w.nothing[who]
	case waits != "" && answered != "" && answered != waits:
		out.State, out.Head = "wait", fmt.Sprintf(w.waitClaim[who], waits)
		say(w.second, answered, waits)
	case waits != "":
		out.State, out.Head = "wait", fmt.Sprintf(w.waitClaim[who], waits)
	case answered != "":
		out.State, out.Head = "wait", w.settling[who]
	default:
		out.State, out.Head = "wait", w.waitChart[who]
	}

	if level == All {
		out.From, out.To = t.From, t.To
		if t.Day != "" && t.From != "" && t.To != "" {
			say(w.ride, w.day(t.Day), w.place(t.From), w.place(t.To))
		}
		out.lines(w, t)
	}
	if t.Money.Charged > 0 {
		say(w.charge, Dollars(t.Money.Charged))
	}
	for i, m := range t.Moves {
		name := payer(m.Payer)
		if m.GivenBack {
			say(w.returned, name, Dollars(-m.Cents), w.day(m.On))
			continue
		}
		if m.Cents > 0 {
			say(w.insurer, name, Dollars(m.Cents), w.day(m.On))
		} else if m.Cents < 0 {
			say(w.back, name, Dollars(-m.Cents), w.day(m.On))
		}
		if !newest(t.Moves, i) {
			continue
		}
		for _, x := range []struct {
			cents int64
			s     [2]string
		}{{m.Deductible, w.deductible}, {m.Coins, w.coins}, {m.Copay, w.copay}, {m.NotCovered, w.notCovered}} {
			if x.cents > 0 {
				say(x.s, name, Dollars(x.cents))
			}
		}
	}
	for _, c := range t.Claims {
		if c.Result == "denied" && c.AnsweredOn != "" {
			say(w.denied, c.Payer, w.day(c.AnsweredOn))
		}
	}
	if t.Money.Contract > 0 {
		say(w.off, Dollars(t.Money.Contract))
	}
	if t.Money.WrittenOff > 0 {
		say(w.forgiven, Dollars(t.Money.WrittenOff))
	}
	if t.Money.Patient > 0 {
		say(w.already, Dollars(t.Money.Patient))
	}
	if out.State == "pay" || out.State == "plan" || out.State == "hold" {
		if out.Rest = max(0, t.Money.Open-out.Owes); out.Rest > 0 {
			say(w.rest, Dollars(out.Rest))
		}
	}
	if b != nil && b.Sent > 1 && b.Last != "" && out.Owes > 0 {
		say(w.letters, b.Sent, w.day(b.Last))
	}
	if kind == "estate" {
		out.Say = append(out.Say, w.estate)
	}
	for _, q := range t.Asks {
		if s := settle[q.Code]; s != "" && !slices.Contains(out.Ask, s) {
			out.Ask = append(out.Ask, s)
		}
	}
	return out
}

// newest says whether this is the place to tell what an insurer leaves to the patient. When it said the same twice, the
// first time counts. When it changed its mind, the last time does.
func newest(list []books.Move, i int) bool {
	part := func(m books.Move) [4]int64 { return [4]int64{m.Deductible, m.Coins, m.Copay, m.NotCovered} }
	last := i
	for j, m := range list {
		if m.Payer == list[i].Payer && !m.GivenBack && j >= last {
			last = j
		}
	}
	for j, m := range list {
		if m.Payer == list[i].Payer && !m.GivenBack && part(m) == part(list[last]) {
			return i == j
		}
	}
	return false
}

func (o *Told) lines(w *words, t *books.Trip) {
	for _, l := range t.Lines {
		name := w.codes[l.Code]
		if name == "" {
			name = l.Code
		}
		if l.Code == "A0425" {
			name = fmt.Sprintf(w.mile, strings.TrimSuffix(fmt.Sprintf("%d.%d", l.Tenths/10, l.Tenths%10), ".0"))
		}
		o.Lines = append(o.Lines, TellLine{name, l.Cents})
	}
}
