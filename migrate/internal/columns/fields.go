// Package columns works out which column of an old export is which, and keeps
// what a person approved so the same layout is never asked about twice.
package columns

import "strings"

// Kinds of record a table can hold, one for each row.
var Kinds = []string{"patients", "insurance", "trips", "claims", "lines", "payments", "balances", "notes"}

// Nothing is for a sheet a person says holds no records.
const Nothing = "nothing"

// Field is one place in our records that a column can feed.
type Field struct {
	Name, Type string
	Label      string
	words      []string // headings that mean it, in our own reduced words
}

// Fields in the order a person would look for them. In words, "a|b" is two
// headings. A leading "@kinds:" part limits it to those tables, where the bare
// word can only mean one thing. With "?kinds:" it may well mean something else
// there, so a person is always asked.
var Fields = []Field{
	{"agency", "word", "Which agency", []string{"agency|agency name|agency no|company|company name|billing agency|service name|division|agency code|provider|provider name"}},

	{"patient.no", "id", "Patient number", []string{"patient no|patient account no|account no|chart no|mrn|medical record no|client no|patient account|customer no", "@patients:no|record no|account"}},
	{"patient.last_name", "name", "Last name", []string{"patient last name|last name|surname|family name|patient last|customer last name|customer last|client last name|client last"}},
	{"patient.first_name", "name", "First name", []string{"patient first name|first name|given name|patient first|customer first name|customer first|client first name|client first"}},
	{"patient.middle_name", "name", "Middle name", []string{"patient middle name|middle name|middle initial|middle|patient middle"}},
	{"patient.suffix", "text", "Jr, Sr, III", []string{"suffix|name suffix|patient suffix|generation"}},
	{"patient.full_name", "fullname", "Full name in one column", []string{"patient name|patient full name|full name|patient", "@patients:name", "@claims,trips,payments,balances:name|client name|customer name"}},
	{"patient.birth_date", "date", "Birth date", []string{"birth date|patient birth date|birthday|born|patient birth"}},
	{"patient.death_date", "date", "Date of death", []string{"death date|deceased date|date deceased|patient death date", "?patients:expired|expired date|deceased"}},
	{"patient.sex", "sex", "Sex", []string{"sex|gender|patient sex|patient gender|sex code|gender code"}},
	{"patient.phone", "phone", "Phone", []string{"phone|patient phone|home phone|telephone|phone no|cell phone|mobile phone|primary phone|main phone|patient phone no|contact phone"}},
	{"patient.email", "email", "Email", []string{"email|patient email|email address|email mail"}},
	{"patient.street", "text", "Home street", []string{"patient address|patient street|home address|mailing address|patient address 1|patient address line 1|home street|residence address", "@patients,claims,balances,insurance:address|street|address 1|address line 1|street address|billing address", "?trips:address|street"}},
	{"patient.street2", "text", "Home street, second line", []string{"patient address 2|patient address line 2|apartment", "@patients,claims,balances:address 2|address line 2|unit|suite"}},
	{"patient.city", "text", "Home city", []string{"patient city|home city|mailing city", "@patients,claims,balances,insurance:city|town", "?trips:city|town"}},
	{"patient.state", "state", "Home state", []string{"patient state|home state|mailing state", "@patients,claims,balances,insurance:state|province", "?trips:state"}},
	{"patient.zip", "zip", "Home ZIP", []string{"patient zip|home zip|mailing zip", "@patients,claims,balances,insurance:zip", "?trips:zip"}},

	{"insurance.order", "order", "Billing order of this insurance", []string{"payer order|payer priority|payer sequence|coverage order|coverage priority|coordination benefits|payer rank|payer level", "@insurance:order|priority|sequence|rank|level|cob"}},
	{"insurance.payer_name", "payer", "Insurance name", []string{"primary payer|primary payer name|payer|payer name|payer company|payer company name|primary payer company|coverage name|bill payer"}},
	{"insurance.payer_no", "id", "Insurance's own number", []string{"primary payer no|payer no|payer code|payer edi no|primary payer code|electronic payer no"}},
	{"insurance.payer_kind", "word", "Kind of insurance", []string{"payer type|payer kind|payer class|payer category|financial class|primary payer type|coverage type|primary payer class|payer group type"}},
	{"insurance.member_id", "member", "Member number", []string{"member no|policy no|subscriber no|insured no|primary policy no|primary member no|payer policy no|payer member no|primary payer policy no|primary payer member no|hicn|mbi|medicare no|medicaid no|certificate no|primary subscriber no|policy|primary policy|primary member|payer policy|payer member"}},
	{"insurance.group_no", "id", "Group number", []string{"group no|payer group no|primary group no|primary payer group no|policy group no|group|primary group"}},
	{"insurance2.payer_name", "payer", "Second insurance", []string{"secondary payer|secondary payer name|secondary payer company|secondary coverage"}},
	{"insurance2.payer_no", "id", "Second insurance's own number", []string{"secondary payer no|secondary payer code"}},
	{"insurance2.payer_kind", "word", "Kind of second insurance", []string{"secondary payer type|secondary payer class"}},
	{"insurance2.member_id", "member", "Second member number", []string{"secondary policy no|secondary member no|secondary payer policy no|secondary payer member no|secondary subscriber no|secondary policy"}},
	{"insurance2.group_no", "id", "Second group number", []string{"secondary group no|secondary payer group no|secondary group"}},
	{"insurance3.payer_name", "payer", "Third insurance", []string{"tertiary payer|tertiary payer name"}},
	{"insurance3.member_id", "member", "Third member number", []string{"tertiary policy no|tertiary member no|tertiary payer policy no|tertiary payer member no|tertiary policy"}},

	{"trip.no", "id", "Trip number", []string{"trip no|trip|run report no|ticket no|trip ticket no|trip record no|pcr no|epcr no|response no|leg no", "@trips:no|record no|call sign no"}},
	{"trip.incident_no", "id", "Incident number", []string{"incident no|cad no|incident|dispatch no|cad incident no|event no"}},
	{"trip.date", "date", "Date of the trip", []string{"service date|trip date|date service|pickup date|incident date|transport date|service from date|response date|trip service date", "@trips:date|date time"}},
	{"trip.pickup_time", "clock", "Pickup time", []string{"origin time|time origin|transport time|time left scene|depart scene time|left scene time"}},
	{"trip.dropoff_time", "clock", "Arrival time", []string{"destination time|time destination|arrive destination time|at destination time|destination arrival time"}},
	{"trip.status", "word", "How the trip ended", []string{"trip status|disposition|trip outcome|outcome|trip disposition|transport disposition|transport outcome", "@trips:status", "?trips:result|trip result|end|ending"}},
	{"trip.level", "text", "Level of care", []string{"service level|level|care level|level service|trip level|level care|service type|trip type|unit level"}},
	{"trip.miles", "miles", "Miles with the patient", []string{"miles|loaded miles|trip miles|transport miles|total miles|distance|patient miles|billable miles"}},
	{"trip.reason", "text", "Reason for the trip", []string{"chief complaint|reason|trip reason|reason transport|nature call|complaint|medical necessity|call nature|nature trip"}},
	{"trip.origin_name", "text", "Picked up at", []string{"origin|origin name|origin facility|origin location|origin facility name|origin location name"}},
	{"trip.origin_street", "text", "Pickup street", []string{"origin address|origin street|origin address 1"}},
	{"trip.origin_city", "text", "Pickup city", []string{"origin city"}},
	{"trip.origin_state", "state", "Pickup state", []string{"origin state"}},
	{"trip.origin_zip", "zip", "Pickup ZIP", []string{"origin zip"}},
	{"trip.dest_name", "text", "Taken to", []string{"destination|destination name|destination facility|destination location|destination facility name|destination location name|hospital"}},
	{"trip.dest_street", "text", "Destination street", []string{"destination address|destination street|destination address 1"}},
	{"trip.dest_city", "text", "Destination city", []string{"destination city"}},
	{"trip.dest_state", "state", "Destination state", []string{"destination state"}},
	{"trip.dest_zip", "zip", "Destination ZIP", []string{"destination zip"}},

	{"claim.no", "id", "Claim number", []string{"claim no|claim|invoice no|bill no|invoice|patient control no|claim control no|statement no", "@claims:no|reference no|account no"}},
	{"claim.order", "order", "First or second claim", []string{"invoice sequence|bill order|claim order|claim sequence|claim level|bill sequence|claim type order", "@claims:order|sequence|payer order"}},
	{"claim.charge", "money", "Amount billed", []string{"charge|total charge|charge amount|billed amount|amount billed|claim amount|claim total|billed|total billed|invoice amount|gross charge|claim charge|trip charge|charge total|invoice total|trip total", "@claims:amount|total|total amount"}},
	{"claim.paid", "money", "Paid so far, everyone", []string{"paid|total paid|amount paid|paid amount|payment|total payment|paid date total|payment total|receipts"}},
	{"claim.payer_paid", "money", "Paid so far by insurance", []string{"payer paid|payer payment|payer paid amount|payer payment amount|paid payer"}},
	{"claim.patient_paid", "money", "Paid so far by the patient", []string{"patient paid|patient payment|patient paid amount|paid patient|patient payment amount"}},
	{"claim.adjusted", "money", "Adjusted so far", []string{"adjustment|total adjustment|adjustment amount|contractual|contractual adjustment|allowance|adjusted|contractual allowance|adjusted amount|total adjusted"}},
	{"claim.written_off", "money", "Written off so far", []string{"write off|total write off|write off amount|bad debt|written off|bad debt write off"}},
	{"claim.balance", "money", "Still owed", []string{"balance|balance due|amount due|current balance|open balance|outstanding|outstanding balance|total balance|remaining balance|due|claim balance|open amount|trip balance|remaining|balance amount|total due"}},
	{"claim.payer_balance", "money", "Still owed by insurance", []string{"payer balance|payer due|payer balance due|payer responsibility|payer ar"}},
	{"claim.patient_balance", "money", "Still owed by the patient", []string{"patient balance|patient due|patient balance due|patient responsibility|patient ar|patient portion|self pay balance"}},
	{"claim.status", "word", "Where the claim stands", []string{"claim status|bill status|current status|invoice status|billing status|claim state|claim stage|billing stage", "@claims:status|state|stage"}},
	{"claim.billed_on", "date", "Date billed", []string{"bill date|billed date|date billed|claim date|submit date|submitted date|date submitted|filed date|date filed|sent date|first bill date|invoice date|last bill date|submission date|first billed|last billed|billed|submitted", "@claims:date"}},
	{"claim.payer_claim_no", "id", "Insurance's claim number", []string{"payer claim no|icn|dcn|payer control no|payer icn|payer claim control no|original reference no"}},
	{"claim.auth_no", "id", "Authorization number", []string{"authorization no|authorization|prior authorization no|pa no|prior authorization|pre authorization no"}},
	{"claim.diagnoses", "text", "Diagnosis codes", []string{"diagnosis|diagnosis code|icd 10|icd10|icd|icd code|dx|dx code|primary diagnosis|diagnosis codes|primary icd 10|primary dx"}},

	{"line.no", "id", "Line number", []string{"line no|line|charge line no|item no|charge no|item"}},
	{"line.code", "code", "Billing code", []string{"procedure code|hcpcs|hcpcs code|cpt|cpt code|service code|charge code|billing code|procedure|hcpcs cpt"}},
	{"line.modifiers", "text", "Modifiers", []string{"modifier|modifiers|mod|procedure modifier|modifier 1"}},
	{"line.units", "miles", "Units", []string{"units|quantity|unit count|service units|billed units"}},
	{"line.charge", "money", "Line amount", []string{"line charge|line amount|line total|extended amount|extended charge|item charge|extended price", "@lines:charge|amount|total|charge amount|total charge|price extended"}},
	{"line.date", "date", "Line's own date", []string{"line date|charge date|line service date"}},

	{"payment.no", "id", "Payment or transaction number", []string{"payment no|transaction no|receipt no|posting no|ledger no|payment record no|entry no|payment transaction no", "@payments:no|record no"}},
	{"payment.kind", "word", "Payment, adjustment, refund", []string{"transaction type|payment type|entry type|posting type|transaction kind|transaction category|transaction class|transaction code|activity type|ledger type", "@payments:type|kind|category|class|code|transaction|activity"}},
	{"payment.from", "word", "Who paid", []string{"received origin|payment origin|payment source|payer source|paid by|source|payment from|received from|payment payer type|responsible party|paid by type|origin whom", "?payments:origin|who|whom"}},
	{"payment.date", "date", "Date of the payment", []string{"payment date|post date|posted date|date posted|transaction date|deposit date|received date|check date|posting date|date paid|paid date|entry date|receipt date|date received", "@payments:date|posted|received"}},
	{"payment.amount", "money", "Amount", []string{"payment amount|transaction amount|amount received|posted amount|payment|check amount applied|applied amount|amount applied|credit amount", "@payments:amount|paid|paid amount|amount paid|credit|total|receipt amount"}},
	{"payment.adjusted", "money", "Adjustment in the same row", []string{"@payments:adjustment|adjustment amount|contractual|contractual adjustment|adjusted|allowance|adjusted amount"}},
	{"payment.write_off", "money", "Write-off in the same row", []string{"@payments:write off|write off amount|bad debt|written off"}},
	{"payment.check_no", "id", "Check or trace number", []string{"check no|check|eft no|trace no|check eft no|reference no|payment reference|check trace no|remit no|remittance no|deposit no|batch no|check reference no|reference"}},
	{"payment.payer_name", "payer", "Name of who paid", []string{"@payments:payer|payer name|paid by name|payer company|received from name"}},
	{"payment.reason", "text", "Reason or memo", []string{"adjustment reason|reason code|adjustment code|denial code|carc|remark code|transaction description|denial reason", "@payments:description|memo|comment|reason|note|remarks|remark"}},

	{"balance.as_of", "date", "Balance as of", []string{"as date|balance date|aging date|report date|as"}},
	{"balance.payer", "money", "Owed by insurance", []string{"@balances:payer balance|payer due|payer|payer ar|payer responsibility"}},
	{"balance.patient", "money", "Owed by the patient", []string{"@balances:patient balance|patient due|patient ar|patient responsibility|self pay|self payment balance|self payment"}},
	{"balance.total", "money", "Owed altogether", []string{"@balances:balance|total balance|balance due|total due|total|amount due|outstanding|ar balance|total ar|open balance|amount"}},

	{"note.no", "id", "Note number", []string{"note no|comment no", "@notes:no|record no"}},
	{"note.date", "date", "Date of the note", []string{"note date|comment date|date entered|created date|entry date|date created|activity date|entry date time|note date time|date time", "@notes:date|created|entered"}},
	{"note.author", "text", "Who wrote it", []string{"author|entered by|created by|user|note author|written by|staff|user name|note by|employee|biller", "@notes:by|initials|name|who"}},
	{"note.text", "text", "The note", []string{"note|notes|comment|comments|note text|memo|remarks|activity note|billing note|billing notes|account note|account notes|comment text|narrative", "@notes:text|description|detail|details|message|body"}},
}

var byName = func() map[string]*Field {
	m := map[string]*Field{}
	for i := range Fields {
		m[Fields[i].Name] = &Fields[i]
	}
	return m
}()

// ByName finds a field, or nil.
func ByName(n string) *Field { return byName[n] }

// short forms, one word at a time. Everything that means "number" becomes "no",
// everything that means the insurance becomes "payer", and so on.
var same = map[string]string{
	"pt": "patient", "pat": "patient", "pnt": "patient", "ptnt": "patient", "patients": "patient",
	"dob": "birth date", "bday": "birth date", "birthdate": "birth date", "bdate": "birth date", "dod": "death date", "deathdate": "death date",
	"dt": "date", "dte": "date", "dates": "date",
	"num": "no", "nbr": "no", "nr": "no", "number": "no", "id": "no", "key": "no", "ident": "no", "identifier": "no", "ids": "no", "recid": "record no", "rec": "record", "nmbr": "no", "proc": "procedure", "fin": "financial", "contractuals": "contractual", "ext": "extended", "ldd": "loaded", "journal": "ledger", "cd": "code", "offs": "off", "rcpt": "receipt", "rcpts": "receipt", "receipts": "receipt", "notes": "note", "comments": "comment", "ptno": "patient no", "ptid": "patient no", "custno": "customer no", "cust": "customer", "itm": "item",
	"amt": "amount", "amnt": "amount", "ttl": "total", "tot": "total", "totals": "total",
	"chg": "charge", "chrg": "charge", "charges": "charge", "chgs": "charge", "charged": "charge", "fee": "charge", "fees": "charge",
	"pmt": "payment", "pymt": "payment", "paymt": "payment", "payments": "payment", "pmts": "payment", "pay": "payment", "remit": "remittance",
	"adj": "adjustment", "adjs": "adjustment", "adjustments": "adjustment", "adjust": "adjustment", "adjmt": "adjustment", "writeoff": "write off", "writeoffs": "write off", "wo": "write off",
	"bal": "balance", "balances": "balance",
	"ins": "payer", "insurance": "payer", "insurer": "payer", "payor": "payer", "carrier": "payer", "plan": "payer", "insco": "payer company", "co": "company",
	"pri": "primary", "prim": "primary", "1st": "primary", "first_payer": "primary", "sec": "secondary", "2nd": "secondary", "scnd": "secondary", "tert": "tertiary", "ter": "tertiary", "3rd": "tertiary",
	"mem": "member", "mbr": "member", "pol": "policy", "subs": "subscriber", "subscr": "subscriber", "grp": "group",
	"addr": "address", "addr1": "address 1", "addr2": "address 2", "address1": "address 1", "address2": "address 2", "str": "street", "street1": "street", "street2": "address 2", "adr": "address", "ln1": "line 1", "ln2": "line 2",
	"zipcode": "zip", "postal": "zip", "postcode": "zip", "zip5": "zip", "cty": "city", "st": "state",
	"fname": "first name", "firstname": "first name", "lname": "last name", "lastname": "last name", "lnm": "last name", "fnm": "first name", "nm": "name", "nme": "name", "mi": "middle initial", "mname": "middle name", "minit": "middle initial", "mid": "middle",
	"run": "trip", "call": "trip", "runs": "trip", "calls": "trip", "ride": "trip", "tickets": "ticket", "dos": "service date", "svc": "service", "serv": "service", "svcs": "service",
	"pickup": "origin", "pu": "origin", "from": "origin", "sending": "origin", "orig": "origin", "org": "origin", "pick": "origin",
	"dest": "destination", "dropoff": "destination", "receiving": "destination", "to": "destination", "drop": "destination", "dst": "destination", "rcv": "destination", "rcvg": "destination",
	"fac": "facility", "loc": "location", "tm": "time", "arrive": "arrive", "arrival": "arrival",
	"los": "service level", "lvl": "level", "mileage": "miles", "mls": "miles",
	"clm": "claim", "claims": "claim", "inv": "invoice", "stat": "status", "sts": "status", "auth": "authorization",
	"txn": "transaction", "trans": "transaction", "trx": "transaction", "tran": "transaction", "tx": "transaction", "chk": "check", "ck": "check", "cheque": "check", "ref": "reference", "refno": "reference no",
	"qty": "quantity", "mods": "modifier", "typ": "type", "desc": "description", "descr": "description", "cat": "category", "acct": "account", "acc": "account", "acctno": "account no",
	"ph": "phone", "ph1": "phone", "phone1": "phone", "tel1": "telephone", "tel": "telephone", "cell": "cell", "e": "email", "mail": "mail", "resp": "responsibility", "a/r": "ar", "seq": "sequence", "prio": "priority", "diag": "diagnosis", "dx1": "dx", "icd10": "icd 10", "sbmt": "submit", "subm": "submit", "pstd": "posted", "rcvd": "received", "recd": "received", "recvd": "received", "incid": "incident",
}

var filler = map[string]bool{"the": true, "of": true, "a": true, "an": true, "and": true, "is": true, "on": true, "in": true, "at": true, "for": true, "amb": true, "ems": true, "code/": true}

// strong words change what a heading is about. A heading with one the field does
// not expect is a different field.
var strong = map[string]bool{"primary": true, "secondary": true, "tertiary": true, "origin": true, "destination": true, "guarantor": true, "subscriber": true, "insured": true, "employer": true, "emergency": true, "crew": true,
	"driver": true, "physician": true, "doctor": true, "vehicle": true, "unit": true, "odometer": true, "ssn": true, "patient": true, "payer": true, "facility": true, "check": true, "reason": true, "count": true, "days": true, "last": true, "first": true, "middle": true, "group": true,
	"type": true, "code": true, "phone": true, "fax": true, "time": true, "date": true, "by": true, "name": true, "relationship": true, "holder": true, "old": true, "previous": true, "estimated": true, "expected": true, "allowed": true, "rate": true, "percent": true, "aging": true, "30": true, "60": true, "90": true, "120": true, "2": true, "3": true, "balance": true, "paid": true, "death": true, "birth": true, "npi": true, "status": true}

// spelled puts letters with dots between them together again: D.O.B. is dob.
func spelled(ws []string) []string {
	var out []string
	for i := 0; i < len(ws); {
		j := i
		for j < len(ws) && len(ws[j]) == 1 && ws[j][0] >= 'a' && ws[j][0] <= 'z' {
			j++
		}
		if j-i >= 2 {
			out = append(out, strings.Join(ws[i:j], ""))
			i = j
			continue
		}
		out = append(out, ws[i])
		i++
	}
	return out
}

// Reduce turns a heading into our plain words: "PtLastNm" is "patient last name".
func Reduce(h string) []string {
	var b strings.Builder
	rs := []rune(h)
	for i, r := range rs {
		switch {
		case r == '#':
			b.WriteString(" no ")
			continue
		case r == '$':
			b.WriteString(" amount ")
			continue
		case r == '/' && i > 0 && i+1 < len(rs) && (rs[i-1] == 'A' || rs[i-1] == 'a') && (rs[i+1] == 'R' || rs[i+1] == 'r'):
			continue // A/R
		case !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'):
			b.WriteByte(' ')
			continue
		}
		up := func(r rune) bool { return r >= 'A' && r <= 'Z' }
		low := func(r rune) bool { return r >= 'a' && r <= 'z' }
		dig := func(r rune) bool { return r >= '0' && r <= '9' }
		if i > 0 && (up(r) && (low(rs[i-1]) || dig(rs[i-1])) || up(r) && up(rs[i-1]) && i+1 < len(rs) && low(rs[i+1]) && !(i+2 == len(rs) && rs[i+1] == 's') || dig(r) && low(rs[i-1])) {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	var out []string
	for _, w := range spelled(strings.Fields(strings.ToLower(b.String()))) {
		if x, ok := same[w]; ok {
			out = append(out, strings.Fields(x)...)
		} else if !filler[w] {
			out = append(out, w)
		}
	}
	// "Ins 2 Policy" and "Payer2Name" are about the second insurance.
	for i, w := range out {
		if i > 0 && out[i-1] == "payer" || i == 0 && len(out) > 1 && out[1] == "payer" {
			switch w {
			case "1":
				out[i] = "primary"
			case "2":
				out[i] = "secondary"
			case "3":
				out[i] = "tertiary"
			}
		}
	}
	// "Loaded Mi" is about miles, not a middle initial.
	for i := range out {
		if i > 0 && out[i] == "middle" && (out[0] == "loaded" || out[0] == "trip" || out[0] == "total") {
			out = append(append([]string{}, out[:i]...), "miles")
			break
		}
	}
	// "Zip code" is zip, and "phone 1" is phone.
	k := out[:0]
	for i, w := range out {
		if w == "code" && i > 0 && out[i-1] == "zip" || w == "1" && i > 0 && i == len(out)-1 && out[i-1] != "address" && out[i-1] != "line" {
			continue
		}
		k = append(k, w)
	}
	out = k
	// Said twice is said once.
	seen := map[string]bool{}
	k = out[:0]
	for _, w := range out {
		if !seen[w] {
			seen[w] = true
			k = append(k, w)
		}
	}
	return k
}
