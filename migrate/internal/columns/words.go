package columns

import (
	"sort"
	"strings"

	"loadedmile/migrate/internal/value"
)

// Choices are the only answers allowed for columns that hold a word.
var Choices = map[string][]string{
	"payment.kind":          {"payment", "adjustment", "write_off", "refund", "takeback", "charge", "provider_adjustment", "no_money"},
	"payment.from":          {"payer", "patient", "other"},
	"claim.status":          {"not_billed", "open", "paid", "denied", "patient_owes", "collections", "written_off", "closed", "void"},
	"trip.status":           {"transported", "no_transport", "cancelled", "void"},
	"insurance.payer_kind":  {"medicare", "medicare_advantage", "medicaid", "commercial", "auto", "workers_comp", "va", "supplement", "facility", "self_pay", "other"},
	"insurance2.payer_kind": {"medicare", "medicare_advantage", "medicaid", "commercial", "auto", "workers_comp", "va", "supplement", "facility", "self_pay", "other"},
}

var known = map[string]map[string]string{
	"payment.kind": {
		"payment": "payment", "pmt": "payment", "pay": "payment", "pymt": "payment", "paid": "payment", "check": "payment", "eft": "payment", "cash": "payment", "credit card": "payment", "card": "payment", "ins payment": "payment", "insurance payment": "payment", "patient payment": "payment", "payer payment": "payment", "p": "payment", "receipt": "payment", "money order": "payment", "copay": "payment", "pt payment": "payment", "pt pmt": "payment", "ins pmt": "payment", "payment insurance": "payment", "payment patient": "payment", "private pay payment": "payment",
		"adjustment": "adjustment", "adj": "adjustment", "contractual": "adjustment", "contractual adjustment": "adjustment", "contractual allowance": "adjustment", "allowance": "adjustment", "contract adj": "adjustment", "mandated writedown": "adjustment", "sequestration": "adjustment", "ins adjustment": "adjustment", "a": "adjustment", "contractual write off": "adjustment", "contractual writeoff": "adjustment", "contr adj": "adjustment", "disallowed": "adjustment",
		"write off": "write_off", "writeoff": "write_off", "w o": "write_off", "wo": "write_off", "bad debt": "write_off", "small balance": "write_off", "charity": "write_off", "hardship": "write_off", "bad debt write off": "write_off", "small balance write off": "write_off", "small bal wo": "write_off", "charity care": "write_off", "courtesy": "write_off", "timely filing write off": "write_off",
		"refund": "refund", "rfd": "refund", "payer refund": "refund", "patient refund": "refund", "insurance refund": "refund", "ref": "refund", "refund issued": "refund",
		"takeback": "takeback", "recoupment": "takeback", "reversal": "takeback", "recoup": "takeback", "take back": "takeback", "payment reversal": "takeback", "chargeback": "takeback", "nsf": "takeback", "returned check": "takeback", "offset": "takeback",
		"charge": "charge", "chg": "charge", "charges": "charge", "billed": "charge",
		"provider adjustment": "provider_adjustment", "provider level adjustment": "provider_adjustment", "plb": "provider_adjustment",
		"note": "no_money", "transfer": "no_money", "transfer to patient": "no_money", "billed to payer": "no_money", "denial": "no_money", "denied": "no_money", "zero pay": "no_money", "statement": "no_money", "statement sent": "no_money", "responsibility transfer": "no_money",
	},
	"payment.from": {
		"insurance": "payer", "ins": "payer", "payer": "payer", "payor": "payer", "i": "payer", "carrier": "payer", "primary": "payer", "secondary": "payer", "tertiary": "payer", "third party": "payer", "medicare": "payer", "medicaid": "payer", "commercial": "payer", "pri": "payer", "sec": "payer",
		"patient": "patient", "pt": "patient", "self": "patient", "self pay": "patient", "guarantor": "patient", "private": "patient", "private pay": "patient", "patient family": "patient",
		"facility": "other", "other": "other", "contract": "other", "collections": "other", "attorney": "other", "collection agency": "other", "hospital": "other",
	},
	"claim.status": {
		"not billed": "not_billed", "unbilled": "not_billed", "new": "not_billed", "ready": "not_billed", "ready bill": "not_billed", "ready to bill": "not_billed", "pending review": "not_billed", "coding": "not_billed", "hold": "not_billed", "on hold": "not_billed", "to be billed": "not_billed", "incomplete": "not_billed", "needs review": "not_billed",
		"open": "open", "billed": "open", "submitted": "open", "sent": "open", "pending": "open", "in process": "open", "active": "open", "waiting": "open", "filed": "open", "accepted": "open", "awaiting payment": "open", "o": "open", "billed primary": "open", "billed secondary": "open", "partially paid": "open", "partial": "open", "part paid": "open", "appealed": "open", "in appeal": "open", "outstanding": "open", "resubmitted": "open", "at payer": "open",
		"paid": "paid", "paid in full": "paid", "pif": "paid", "zero balance": "paid",
		"denied": "denied", "rejected": "denied", "denial": "denied", "d": "denied",
		"patient owes": "patient_owes", "patient": "patient_owes", "self pay": "patient_owes", "patient responsibility": "patient_owes", "statement": "patient_owes", "statements": "patient_owes", "private pay": "patient_owes", "patient balance": "patient_owes", "bill patient": "patient_owes", "pt resp": "patient_owes", "payment plan": "patient_owes",
		"collections": "collections", "collection": "collections", "in collections": "collections", "sent to collections": "collections", "agency": "collections",
		"written off": "written_off", "write off": "written_off", "bad debt": "written_off", "w o": "written_off", "charity": "written_off",
		"closed": "closed", "complete": "closed", "completed": "closed", "done": "closed", "archived": "closed", "finalized": "closed",
		"void": "void", "voided": "void", "cancelled": "void", "canceled": "void", "deleted": "void", "v": "void",
	},
	"trip.status": {
		"transported": "transported", "transport": "transported", "patient transported": "transported", "treated transported": "transported", "treated and transported": "transported", "als transport": "transported", "bls transport": "transported",
		"no transport": "no_transport", "refused": "no_transport", "refusal": "no_transport", "patient refusal": "no_transport", "no patient": "no_transport", "no patient found": "no_transport", "treated released": "no_transport", "treat and release": "no_transport", "treat no transport": "no_transport", "not transported": "no_transport", "dry run": "no_transport", "standby": "no_transport", "lift assist": "no_transport", "doa": "no_transport", "dead on scene": "no_transport", "ama": "no_transport",
		"cancelled": "cancelled", "canceled": "cancelled", "cancelled en route": "cancelled", "canceled enroute": "cancelled", "cancel": "cancelled", "cancelled enroute": "cancelled",
		"void": "void", "deleted": "void", "duplicate": "void", "voided": "void", "test": "void",
	},
	"insurance.payer_kind": {
		"medicare": "medicare", "mcr": "medicare", "medicare b": "medicare", "medicare part b": "medicare", "mb": "medicare", "medicare fee service": "medicare",
		"medicare advantage": "medicare_advantage", "ma": "medicare_advantage", "mcr adv": "medicare_advantage", "medicare hmo": "medicare_advantage", "medicare replacement": "medicare_advantage", "medicare adv": "medicare_advantage",
		"medicaid": "medicaid", "mcd": "medicaid", "medicaid hmo": "medicaid", "managed medicaid": "medicaid", "tmhp": "medicaid",
		"commercial": "commercial", "comm": "commercial", "com": "commercial", "ppo": "commercial", "hmo": "commercial", "blue cross": "commercial", "bcbs": "commercial", "private insurance": "commercial", "ci": "commercial", "group health": "commercial",
		"auto": "auto", "mva": "auto", "auto insurance": "auto", "no fault": "auto", "pip": "auto", "liability": "auto",
		"workers comp": "workers_comp", "wc": "workers_comp", "work comp": "workers_comp", "workers compensation": "workers_comp", "worker s comp": "workers_comp",
		"va": "va", "veterans": "va", "veterans affairs": "va", "tricare": "va",
		"supplement": "supplement", "medigap": "supplement", "medicare supplement": "supplement", "supp": "supplement",
		"facility": "facility", "contract": "facility", "hospital": "facility", "hospice": "facility", "nursing home": "facility",
		"self pay": "self_pay", "self": "self_pay", "private pay": "self_pay", "uninsured": "self_pay", "patient": "self_pay", "none": "self_pay", "sp": "self_pay",
		"other": "other",
	},
}

func init() { known["insurance2.payer_kind"] = known["insurance.payer_kind"] }

func plainWord(s string) string {
	s = strings.ToLower(s)
	s = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return ' '
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// Meaning is what a word most likely stands for, or "" when a person must say.
func Meaning(field, word string) string {
	if value.Blank(word) && !strings.EqualFold(strings.TrimSpace(word), "none") {
		return ""
	}
	p := plainWord(word)
	if m := known[field][p]; m != "" {
		return m
	}
	for _, c := range Choices[field] {
		if plainWord(c) == p {
			return c
		}
	}
	return ""
}

// maxWords: a column with more different values than this does not hold a word
// from a list.
const maxWords = 80

// Words lists the different values of a column, most common first, with what each
// seems to mean.
func Words(field string, vals []string, old map[string]string) map[string]string {
	out := map[string]string{}
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if value.Blank(v) && Meaning(field, v) == "" {
			continue
		}
		if _, ok := out[v]; ok {
			continue
		}
		if m, ok := old[v]; ok && m != "" {
			out[v] = m
		} else {
			out[v] = Meaning(field, v)
		}
	}
	return out
}

// Unknown lists the words nobody has explained yet.
func Unknown(m map[string]string) []string {
	var out []string
	for w, x := range m {
		if x == "" {
			out = append(out, w)
		}
	}
	sort.Strings(out)
	return out
}

// Order reads primary, 1, P and so on.
func Order(s string) (int, bool) {
	switch plainWord(s) {
	case "1", "p", "pri", "primary", "first", "1st", "prim":
		return 1, true
	case "2", "s", "sec", "secondary", "second", "2nd":
		return 2, true
	case "3", "t", "ter", "tert", "tertiary", "third", "3rd":
		return 3, true
	case "4", "quaternary", "4th":
		return 4, true
	}
	return 0, false
}
