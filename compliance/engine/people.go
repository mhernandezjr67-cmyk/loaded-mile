package engine

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// What a person may do. Only these people can release, approve or answer.
const (
	mayManage      = "manage"      // people, settings
	mayClaims      = "claims"      // release held claims, answer pattern flags
	mayRefunds     = "refunds"     // decide on overpayments, approve refunds
	mayPackets     = "packets"     // approve audit packets
	mayDisclose    = "disclosures" // approve disclosures
	maySamples     = "samples"     // review sampled claims
	mayScreens     = "screens"     // answer possible exclusion matches
	passMinLetters = 12
)

var allPowers = []string{mayManage, mayClaims, mayRefunds, mayPackets, mayDisclose, maySamples, mayScreens}

type Person struct {
	PersonID string   `json:"person_id"`
	Name     string   `json:"name"`
	May      []string `json:"may"`
	Active   bool     `json:"active"`
	Secret   string   `json:"secret_file"` // where the scrambled passphrase is kept, never in the log
}

type secret struct {
	Salt   []byte `json:"salt"`
	Rounds int    `json:"rounds"`
	Key    []byte `json:"key"`
}

// passRounds is the PBKDF2-SHA-256 work factor OWASP recommends.
var passRounds = 600_000

func scramble(pass string) (secret, error) {
	s := secret{Salt: make([]byte, 16), Rounds: passRounds}
	_, _ = rand.Read(s.Salt) // documented never to fail
	var err error
	s.Key, err = pbkdf2.Key(sha256.New, pass, s.Salt, s.Rounds, 32)
	return s, err
}

// Signer names the person behind a decision and proves it with their passphrase.
type Signer struct {
	By         string `json:"by"`
	Passphrase string `json:"passphrase"`
}

// sign returns the person when the passphrase is right and they hold the power.
// A refused try is written to the log before the error comes back.
func (b *Book) sign(s Signer, power string) (string, error) {
	refuse := func(why string) (string, error) {
		b.write(software, "signature_refused", ids{ref: s.By}, struct {
			Power string `json:"power"`
			Why   string `json:"why"`
		}{power, why})
		if err := b.commit(); err != nil {
			return "", err
		}
		return "", errors.New(why)
	}
	if blank(s.By) {
		return "", errors.New("a person must do this. Give their person_id in \"by\", and their passphrase")
	}
	p := b.s.people[s.By]
	if p == nil || !p.Active {
		return refuse(fmt.Sprintf("%q is not on the people list", s.By))
	}
	var want secret
	if err := b.fetch(p.Secret, &want); err != nil {
		return "", fmt.Errorf("the passphrase record for %s: %w", s.By, err)
	}
	got, err := pbkdf2.Key(sha256.New, s.Passphrase, want.Salt, want.Rounds, 32)
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare(got, want.Key) != 1 {
		return refuse("the passphrase for " + s.By + " is wrong")
	}
	if power != "" && !has(p.May, power) {
		return refuse(fmt.Sprintf("%s does not have the %q permission", s.By, power))
	}
	return "person:" + s.By, nil
}

type PersonIn struct {
	PersonID   string   `json:"person_id"`
	Name       string   `json:"name"`
	May        []string `json:"may"`
	Active     *bool    `json:"active,omitempty"`
	Passphrase string   `json:"new_passphrase,omitempty"`
}

type PeopleSetIn struct {
	Signer
	People []PersonIn `json:"people"`
}

type PeopleOut struct {
	People []PersonView `json:"people"`
}

type PersonView struct {
	PersonID string   `json:"person_id"`
	Name     string   `json:"name"`
	May      []string `json:"may"`
	Active   bool     `json:"active"`
}

var (
	idShape  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$`)
	machines = regexp.MustCompile(`(?i)\b(software|system|robot|chatbot|auto(mated|matic)|program|script|chatgpt|copilot|admin(istrator)?|shared|everyone)\b`)
)

// PeopleSet adds or changes people. The first call sets up the first manager;
// after that only a manager can do it.
func (b *Book) PeopleSet(in PeopleSetIn) (PeopleOut, error) {
	return do(b, func() (PeopleOut, error) {
		who := software
		if len(b.s.people) > 0 {
			var err error
			if who, err = b.sign(in.Signer, mayManage); err != nil {
				return PeopleOut{}, err
			}
		}
		if len(in.People) == 0 {
			return PeopleOut{}, errors.New("no people were given")
		}
		for _, p := range in.People {
			switch {
			case !idShape.MatchString(p.PersonID):
				return PeopleOut{}, fmt.Errorf("%q cannot be a person_id. Use letters, digits, dot, dash or underscore", p.PersonID)
			case !strings.Contains(strings.TrimSpace(p.Name), " "):
				return PeopleOut{}, fmt.Errorf("%s needs a first and last name", p.PersonID)
			case machines.MatchString(p.PersonID) || machines.MatchString(p.Name):
				return PeopleOut{}, fmt.Errorf("%q looks like a program or a shared account. Only a named person may be on this list", p.Name)
			}
			for _, m := range p.May {
				if !has(allPowers, m) {
					return PeopleOut{}, fmt.Errorf("%q is not a permission. Use any of: %s", m, strings.Join(allPowers, ", "))
				}
			}
			rec := Person{PersonID: p.PersonID, Name: strings.TrimSpace(p.Name), May: append([]string{}, p.May...), Active: p.Active == nil || *p.Active}
			if old := b.s.people[p.PersonID]; old != nil {
				rec.Secret = old.Secret
			}
			if p.Passphrase != "" || rec.Secret == "" {
				var err error
				if rec.Secret, err = b.keepPass(p.Passphrase); err != nil {
					return PeopleOut{}, fmt.Errorf("%s: %w", p.PersonID, err)
				}
			}
			b.write(who, "person_set", ids{ref: p.PersonID}, rec)
		}
		if !b.anyManager() {
			return PeopleOut{}, errors.New("at least one active person must have the \"manage\" permission")
		}
		return b.people(), nil
	})
}

func (b *Book) anyManager() bool {
	for _, p := range b.s.people {
		if p.Active && has(p.May, mayManage) {
			return true
		}
	}
	return false
}

func (b *Book) people() PeopleOut {
	out := PeopleOut{[]PersonView{}}
	for _, p := range b.s.people {
		out.People = append(out.People, PersonView{p.PersonID, p.Name, p.May, p.Active})
	}
	slices.SortFunc(out.People, func(x, y PersonView) int { return strings.Compare(x.PersonID, y.PersonID) })
	return out
}

// People lists everyone who may decide something.
func (b *Book) People(struct{}) (PeopleOut, error) { return b.people(), nil }

func (b *Book) keepPass(pass string) (string, error) {
	if len([]rune(pass)) < passMinLetters {
		return "", fmt.Errorf("the passphrase needs at least %d characters", passMinLetters)
	}
	s, err := scramble(pass)
	if err != nil {
		return "", err
	}
	return b.store(s)
}

type PassphraseIn struct {
	Signer
	New string `json:"new_passphrase"`
}

// PassphraseChange lets a person replace the passphrase a manager gave them.
func (b *Book) PassphraseChange(in PassphraseIn) (PersonView, error) {
	return do(b, func() (PersonView, error) {
		who, err := b.sign(in.Signer, "")
		if err != nil {
			return PersonView{}, err
		}
		p := *b.s.people[in.By]
		if p.Secret, err = b.keepPass(in.New); err != nil {
			return PersonView{}, err
		}
		b.write(who, "person_set", ids{ref: p.PersonID}, p)
		return PersonView{p.PersonID, p.Name, p.May, p.Active}, nil
	})
}

// Approval is one thing waiting for a person. SHA256 is the exact content they
// are approving, so a later change needs a new approval.
type Approval struct {
	ApprovalID  string   `json:"approval_id"`
	Kind        string   `json:"kind"` // packet, refund or disclosure
	AgencyID    string   `json:"agency_id"`
	Ref         string   `json:"ref"`
	SHA256      string   `json:"sha256"`
	Summary     string   `json:"summary"`
	Acknowledge []string `json:"must_acknowledge"`
	Status      string   `json:"status"` // waiting, approved, rejected or replaced
	AskedOn     Date     `json:"asked_on"`
	By          string   `json:"by,omitempty"`
	On          Date     `json:"on,omitempty"`
	Reason      string   `json:"reason,omitempty"`
}

const (
	waiting  = "waiting"
	approved = "approved"
	rejected = "rejected"
	replaced = "replaced"
)

var approvalPower = map[string]string{"packet": mayPackets, "refund": mayRefunds, "disclosure": mayDisclose}

// ask puts something in front of a person. An older request for the same thing
// is marked replaced, even when it was already approved.
func (b *Book) ask(kind, agency, ref, hash, summary string, acknowledge []string, on Date) *Approval {
	for _, a := range b.s.approvals {
		if a.Kind == kind && a.Ref == ref && (a.Status == waiting || a.Status == approved) {
			old := *a
			old.Status = replaced
			b.write(software, "approval_replaced", ids{agency: agency, ref: old.ApprovalID}, old)
		}
	}
	a := Approval{ApprovalID: b.next("AP"), Kind: kind, AgencyID: agency, Ref: ref, SHA256: hash, Summary: summary, Acknowledge: append([]string{}, acknowledge...), Status: waiting, AskedOn: on}
	b.write(software, "approval_asked", ids{agency: agency, ref: a.ApprovalID}, a)
	return b.s.approvals[a.ApprovalID]
}

func (b *Book) isApproved(id, hash string) bool {
	a := b.s.approvals[id]
	return a != nil && a.Status == approved && a.SHA256 == hash
}

type ApprovalsIn struct {
	AgencyID string `json:"agency_id,omitempty"`
	All      bool   `json:"all,omitempty"`
}

type ApprovalsOut struct {
	Approvals []Approval `json:"approvals"`
}

// Approvals lists what is waiting, oldest first.
func (b *Book) Approvals(in ApprovalsIn) (ApprovalsOut, error) {
	out := ApprovalsOut{[]Approval{}}
	for i := 1; i <= b.s.count["AP"]; i++ {
		a := b.s.approvals[fmt.Sprintf("AP-%d", i)]
		if (in.All || a.Status == waiting) && (in.AgencyID == "" || in.AgencyID == a.AgencyID) {
			out.Approvals = append(out.Approvals, *a)
		}
	}
	return out, nil
}

type ApproveIn struct {
	Signer
	AsOf        Date     `json:"as_of,omitempty"`
	ApprovalID  string   `json:"approval_id"`
	SHA256      string   `json:"sha256"`
	Acknowledge []string `json:"acknowledge,omitempty"`
}

// Approve records a person's yes to the exact content they were shown.
func (b *Book) Approve(in ApproveIn) (Approval, error) {
	return do(b, func() (Approval, error) {
		a, who, err := b.decide(in.Signer, in.ApprovalID)
		if err != nil {
			return Approval{}, err
		}
		if in.SHA256 != a.SHA256 {
			return Approval{}, fmt.Errorf("the sha256 does not match %s. Look at the current version, then approve that one", a.ApprovalID)
		}
		for _, m := range a.Acknowledge {
			if !has(in.Acknowledge, m) {
				return Approval{}, fmt.Errorf("copy this into \"acknowledge\" to show you saw it: %q", m)
			}
		}
		a.Status, a.By, a.On = approved, in.By, b.day(in.AsOf)
		b.write(who, "approval_given", ids{agency: a.AgencyID, ref: a.ApprovalID}, a)
		return a, nil
	})
}

type RejectIn struct {
	Signer
	AsOf       Date   `json:"as_of,omitempty"`
	ApprovalID string `json:"approval_id"`
	Reason     string `json:"reason"`
}

// Reject records a person's no, and why.
func (b *Book) Reject(in RejectIn) (Approval, error) {
	return do(b, func() (Approval, error) {
		a, who, err := b.decide(in.Signer, in.ApprovalID)
		if err != nil {
			return Approval{}, err
		}
		if blank(in.Reason) {
			return Approval{}, errors.New("say why in \"reason\"")
		}
		a.Status, a.By, a.On, a.Reason = rejected, in.By, b.day(in.AsOf), in.Reason
		b.write(who, "approval_rejected", ids{agency: a.AgencyID, ref: a.ApprovalID}, a)
		return a, nil
	})
}

func (b *Book) decide(s Signer, id string) (Approval, string, error) {
	a := b.s.approvals[id]
	if a == nil {
		return Approval{}, "", fmt.Errorf("there is no approval %q", id)
	}
	who, err := b.sign(s, approvalPower[a.Kind])
	if err != nil {
		return Approval{}, "", err
	}
	if a.Status != waiting {
		return Approval{}, "", fmt.Errorf("%s is already %s", id, a.Status)
	}
	return *a, who, nil
}

// day is the date an action counts from: the one given, or today.
func (b *Book) day(d Date) Date {
	if d != "" {
		return d
	}
	return Date(b.clock().Format(dayFormat))
}
