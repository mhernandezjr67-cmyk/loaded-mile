package engine

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
)

// Source is the official page behind a check, with the words it rests on.
type Source struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Section string `json:"section,omitempty"`
	URL     string `json:"url"`
	Quote   string `json:"quote"`
}

// SourcesReadOn is the day every page below was read.
const SourcesReadOn = Date("2026-12-30")

//go:embed sources.json
var sourcesJSON []byte

var sources = func() map[string]Source {
	var list []Source
	if err := json.Unmarshal(sourcesJSON, &list); err != nil {
		panic("sources.json could not be read: " + err.Error()) // it is built in, and a test reads it
	}
	m := map[string]Source{}
	for _, s := range list {
		m[s.ID] = s
	}
	return m
}()

// Unknown is something this program could not confirm on an official page. What
// it does instead is a house choice, and says so wherever it is used.
type Unknown struct {
	ID    string `json:"id"`
	What  string `json:"what"`
	Until string `json:"what_it_does_until_confirmed"`
}

// Unverified is the whole list of house choices and open questions.
var Unverified = []Unknown{
	{"U-map-limit", "How far the charted miles may be from the map before an auditor objects.", "Asks a person when the chart is over the map by more than the agency's own limit (15% if none is set) and by at least 3 miles."},
	{"U-words", "Which words in a chart make necessity weak or contradict it. No official list exists.", "Uses its own word list. A match only asks a person. It never proves anything."},
	{"U-scope", "Which procedures and drugs State law keeps for ALS staff.", "Uses the lists the agency supplies. If the lists do not settle it, a person decides."},
	{"U-emergency-equivalent", "Whether an immediate response to a direct call, not through 911, counts as an emergency where 911 exists.", "Asks a person."},
	{"U-codes", "How to check codes other than A0425 to A0429, A0433 and A0434, including air ambulance and paramedic intercept.", "Asks a person."},
	{"U-plan-rules", "What plans other than Original Medicare and Texas Medicaid ask for: covered places, certification, prior approval, rounding, and how they want the name written when their card and the chart differ.", "Uses the contract terms on the trip if there are any. If not, it adds an unverified note and still checks that the claim is true."},
	{"U-tx-after-medicare", "Whether Texas Medicaid wants its own prior authorization once Medicare or a Medicare Advantage plan has covered the trip. Its ambulance handbook, section 2.4.3, says to ask for one at the same time, in case Medicare denies.", "Lets the claim go with a note when the first payer covered every line. Asks for the authorization when it did not."},
	{"U-plan-signature", "Whether each other plan needs a patient signature.", "Asks a person when none is on file."},
	{"U-lifetime-signature", "Whether a form signed before the trip covers later trips.", "Asks a person."},
	{"U-two-trips", "How each payer wants two real trips on one day marked so they are not taken as copies.", "Asks a person when both trips have times that show two trips. Stops the claim when they do not."},
	{"U-corrected-claims", "How each payer wants a corrected claim marked.", "Asks a person to release a claim that replaces an earlier one."},
	{"U-snf", "The full list of nursing facility services that may be billed apart from a Part A stay.", "Accepts the exceptions named on the trip and asks for one when it is missing."},
	{"U-chart-gap", "How late a chart entry may be before it carries less weight.", "Any labelled change to a part of the chart that supports payment goes to a person."},
	{"U-patterns", "What size of change an auditor would notice in one agency.", "Flags a month more than 3 standard deviations above the agency's own months and above a smallest change. A person can change both."},
	{"U-pattern-data", "Three of the seven warning signs OIG used need Medicare's own data: no service at either end, stolen patient numbers, and partial hospitalization. A fourth, patients shared between suppliers, needs other companies' data.", "Not checked. The report says so each time."},
	{"U-sample-size", "How many claims to review each month. OIG says it cannot give a number.", "Takes 30, or all of them if there are fewer. A person can change it."},
	{"U-sample-errors", "How many errors in a sample mean that more claims must be looked at.", "Warns at 5% of the money. A person can change it."},
	{"U-pause-count", "How the days are counted when a pause starts or ends partway through a day.", "Follows CMS's example: the start day still counts, and the count goes on the day after the pause ends."},
	{"U-return-medicaid", "Whether the 180-day pause applies to Medicaid money. The federal rule with the pause covers Medicare Parts A and B only.", "Gives Medicaid money 60 days with no pause."},
	{"U-return-advantage", "How the 60 days work for money from a Medicare Advantage plan. The law covers the program, but the detailed rule does not cover these plans.", "Gives it 60 days with no pause."},
	{"U-return-plans", "Deadlines to return money to commercial and other plans, and to patients. They depend on contracts and State law.", "Shows 60 days as a target, marked unverified."},
	{"U-letter-due", "How long other senders give for an answer: Medicaid, commercial plans, and any sender not listed.", "Uses the date printed on the letter. If there is none, it gives no date and asks a person to get one."},
	{"U-letter-late", "Whether a sender counts from the letter's date or the day it arrived.", "Counts from the letter's date, which is the earlier one."},
	{"U-texas-exclusions", "The Texas HHSC exclusion list page refused to open, so its format and rules were not read. SAM.gov was not read either.", "Checks any list saved in the OIG file's columns. It does not say those lists were checked."},
	{"U-name-match", "How close two names must be to count as a possible match.", "The same NPI, the same name, or the same birth date with a close name goes to a person."},
	{"U-accounting", "Whether records sent to a payer's reviewer must be on the patient's list of disclosures, since payment disclosures are left out.", "Lists every one, which is the safer side."},
	{"U-self-disclosure", "What a self-disclosure must contain. The submission form was not read.", "Drafts the facts only and says a lawyer must finish it."},
	{"U-lawyer", "When a letter needs a lawyer. That is a legal judgment.", "Says to call one for any letter from OIG, the Justice Department or a prosecutor, and for any subpoena or demand."},
	{"U-balance-bill", "State and plan limits on billing a patient above the plan's figure, for commercial plans.", "Allows only the amount the plan says the patient owes. Anything above that goes to a person."},
	{"U-notice", "Exactly which Medicare notice makes a patient responsible for a refused trip, and when an ambulance may use one.", "Stops the bill if no signed notice is on file. With one, a person decides."},
}

var unverified = func() map[string]bool {
	m := map[string]bool{}
	for _, u := range Unverified {
		m[u.ID] = true
	}
	return m
}()

type SourcesOut struct {
	ReadOn     Date      `json:"read_on"`
	Sources    []Source  `json:"sources"`
	Unverified []Unknown `json:"unverified"`
}

// Sources lists every official page used, then everything not confirmed.
func Sources() SourcesOut {
	ids := make([]string, 0, len(sources))
	for id := range sources {
		ids = append(ids, id)
	}
	return SourcesOut{SourcesReadOn, cited(ids), Unverified}
}

// cited turns IDs into full sources, once each, in order.
func cited(ids []string) []Source {
	slices.Sort(ids)
	out := []Source{}
	for _, id := range slices.Compact(ids) {
		if s, ok := sources[id]; ok {
			out = append(out, s)
		}
	}
	return out
}

// split sorts mixed IDs into official sources and unverified items. An ID that is
// neither is a mistake in this program, so it stops at once.
func split(ids []string) (official, open []string) {
	official = []string{}
	for _, id := range ids {
		switch {
		case unverified[id]:
			open = append(open, id)
		case sources[id].ID != "":
			official = append(official, id)
		default:
			panic("no source is called " + strings.TrimSpace(id))
		}
	}
	return official, open
}
