package gather

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"
)

// by-hand.json holds the points whose words mislead the guess. "!" means: before the first real patient.
//
//go:embed by-hand.json
var byHandJSON []byte

var byHand = func() map[string]string {
	m := map[string]string{}
	if err := json.Unmarshal(byHandJSON, &m); err != nil {
		panic("by-hand.json: " + err.Error())
	}
	return m
}()

// Role is somebody who can settle a point.
type Role struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Ask  string `json:"ask"` // what they are good for, in a sentence
}

// Roles in the order in which to call on them.
var Roles = []Role{
	{"lawyer", "Health care lawyer", "Reads the rules that this program holds to, and says which of them are wrong or missing."},
	{"coder", "Certified ambulance coder", "Knows how ambulance claims are written and what an auditor would object to."},
	{"medicare", "Medicare", "Novitas is Medicare's contractor for Texas. Its provider line answers questions about ambulance claims."},
	{"medicaid", "Texas Medicaid", "TMHP answers for claims. The state's HHSC answers for the programs behind them."},
	{"payers", "Each health plan", "Its provider contract or its provider line. Every plan has its own terms, so ask each one that is billed."},
	{"clearing", "Office Ally", "The clearinghouse that would carry the claims. Its support answers questions about files."},
	{"guides", "Guides to buy", "Books of rules that are sold. Somebody has to buy and read them."},
	{"accountant", "Accountant", "Taxes, books and what the numbers mean."},
	{"doctor", "Medical director", "What the crews may do, and what a chart has to show."},
	{"security", "Outside security firm", "Tries to break in, and looks at how the server is run."},
	{"testers", "People who try it", "On real devices, with real mail, with a screen reader, in Spanish."},
	{"owner", "You decide", "A choice of the billing company that nobody else can make."},
	{"build", "Still to be built", "Work for a programmer."},
	{"know", "Good to know", "Nothing to ask. It says how the program behaves, so that nobody is surprised."},
}

// RoleOf finds one.
func RoleOf(id string) *Role {
	for i := range Roles {
		if Roles[i].ID == id {
			return &Roles[i]
		}
	}
	return nil
}

type guess struct {
	who string
	re  *regexp.Regexp
}

func g(who, re string) guess { return guess{who, regexp.MustCompile(`(?i)` + re)} }

// Under a heading such as "Not verified", each point is a question. The first line that fits says whom to ask.
var questions = []guess{
	g("security", `security firm|security expert`),
	g("testers", `translator|spanish|screen reader|real mail|not tried|never tried`),
	g("guides", `(x12|hl7|nubc|code book|guides?).*(sold|cost money|not read)|licensed guides`),
	g("clearing", `office ally|clearinghouse|\bsftp\b`),
	g("lawyer", `lawyer|legal|privacy|45 cfr|state law|texas law|law (speaks|says|covers|gives|leaves)|enrolled text|s\.b\. |28 tac|1301\.137|exclusion|self-disclosure|disclosures|federal rules|bankruptc|probate|liens?\b`),
	g("doctor", `als staff|procedures and drugs|medical necessity|direct medical care`),
	g("medicaid", `texas medicaid|tmhp|hhsc|the state has|federal protocol|due date.*march`),
	g("payers", `\bplans?\b|payer|insurer|insurance|\bcontracts?\b|tricare|\bva\b|veteran`),
	g("medicare", `medicare|novitas|cms|oig|424\.`),
	g("build", `could (ask|take|send|call|do|read)|by itself yet|does not yet|nobody (runs|asks)|not fetched|cannot .* yet|not sent by the program`),
	g("owner", `kept forever|how long|our choice|a choice made here`),
}

// Under a heading such as "Limits", most points only say how the program behaves. Some name somebody all the same.
var remarks = []guess{
	g("security", `security firm|security test|legal and security experts`),
	g("testers", `not tried|never tried|tried on|tested only|only typed facts|real ipad|no phone, no safari|screen reader|translator|spanish speaker|real vendor|real bank|invented here|every (day|person)|nobody has run it|pdfs are not checked`),
	g("lawyer", `lawyer|legal advice|privacy law|refuses? .*law|other states|texas only|only texas`),
	g("accountant", `accountant|sales tax|no estimate of balances`),
	g("coder", `billing (compliance|experts?|person)|coding rules|abn is taken|who knows each payer`),
	g("clearing", `real (payer|clearinghouse)|office ally|esmd`),
	g("payers", `with any plan|each payer's real|contract is not on file|accepts these printouts`),
	g("doctor", `medical director|full protocol dose`),
	g("build", `not (built|wired|connected|here|yet|fetched|made)|cannot (yet|be sent|send)|does not (fetch|know|have|hear|say|ask) |do not (hear|know)|no live connection|stand-?ins?|nobody (asks|runs|fetches|is told)|could (ask|take|send|call|do|read|join|point)|by itself yet|has to be connected|real (payments|text or push|clearinghouse)|not tested yet|are being built|for now|names only the trip`),
	g("owner", `kept forever|never deleted|how long|encrypted|decide|set how long|keep them yourself|until someone decides`),
}

// Sort guesses who can settle a point and whether it has to be settled before the first real patient. People can say otherwise.
func Sort(p *Point) (who string, must bool) {
	t := p.Text + " " + p.Until
	asks := questioning.MatchString(p.Under) && !mixed.MatchString(p.Under)
	list, rest := remarks, "know"
	if asks {
		list, rest = questions, "coder"
	}
	who = rest
	for _, x := range list {
		on := p.Text // what the program does until then names no one to ask
		if x.who == "build" {
			on = t
		}
		if x.re.MatchString(on) {
			who = x.who
			break
		}
	}
	if v, ok := byHand[p.ID]; ok {
		who = strings.TrimSuffix(v, "!")
		if who != v {
			return who, true
		}
	}
	return who, who != "know" && (asks || early.MatchString(p.Under) || who == "lawyer" || who == "security" || who == "coder" || who == "clearing")
}

var (
	questioning = regexp.MustCompile(`(?i)^(.*not verified|.*not confirmed.*)$`)
	mixed       = regexp.MustCompile(`(?i)not done`)
	early       = regexp.MustCompile(`(?i)before real|not real`)
)
