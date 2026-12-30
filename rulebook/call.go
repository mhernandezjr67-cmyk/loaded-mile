package rulebook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
)

// Call runs one action with JSON in and JSON out. The command line and any
// other program use the same actions.
func (s *Store) Call(action string, in []byte) ([]byte, error) {
	f, ok := actions[action]
	if !ok {
		return nil, fmt.Errorf("%q is not an action. Actions: %v", action, Actions())
	}
	if len(in) == 0 {
		in = []byte("{}")
	}
	v, err := f(s, in)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err = enc.Encode(v)
	return bytes.TrimSpace(out.Bytes()), err
}

// Actions lists every action by name.
func Actions() []string {
	var out []string
	for a := range actions {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

func action[T any](f func(*Store, T) (any, error)) func(*Store, []byte) (any, error) {
	return func(s *Store, raw []byte) (any, error) {
		var in T
		if err := strict(raw, &in); err != nil {
			return nil, fmt.Errorf("the input could not be read: %w", err)
		}
		return f(s, in)
	}
}

type decision struct {
	DraftID string `json:"draft_id"`
	Person  string `json:"person"`
	Note    string `json:"note"`
}

type contractRef struct {
	ContractID string `json:"contract_id"`
	AgencyID   string `json:"agency_id"`
	Person     string `json:"person"`
	EndDate    Date   `json:"end_date"`
}

var actions map[string]func(*Store, []byte) (any, error)

func init() {
	actions = map[string]func(*Store, []byte) (any, error){
		"ask": action(func(s *Store, q Request) (any, error) {
			b, err := s.Book()
			if err != nil {
				return nil, err
			}
			return b.Ask(q), nil
		}),
		"ask_many": action(func(s *Store, in struct {
			Requests []Request `json:"requests"`
		}) (any, error) {
			b, err := s.Book()
			if err != nil {
				return nil, err
			}
			out := []*Answer{}
			for _, q := range in.Requests {
				out = append(out, b.Ask(q))
			}
			return map[string]any{"answers": out}, nil
		}),
		"rules": action(func(s *Store, in struct {
			Payer string `json:"payer"`
			Topic string `json:"topic"`
			On    Date   `json:"on"`
		}) (any, error) {
			b, err := s.Book()
			if err != nil {
				return nil, err
			}
			list := b.Rules(in.Payer, in.Topic, in.On)
			if list == nil {
				list = []*Rule{}
			}
			return map[string]any{"book_version": b.version, "rules": list}, nil
		}),
		"sources": action(func(s *Store, _ struct{}) (any, error) {
			b, err := s.Book()
			if err != nil {
				return nil, err
			}
			list := []*Source{}
			for _, id := range sortedKeys(b.sources) {
				list = append(list, b.sources[id])
			}
			return map[string]any{"sources": list}, nil
		}),
		"check": action(func(s *Store, _ struct{}) (any, error) {
			b, err := s.Book()
			if err != nil {
				return nil, err
			}
			return b.Check(s.today()), nil
		}),
		"watch": action(func(s *Store, in struct {
			Sources []string `json:"sources"`
		}) (any, error) {
			r, err := s.Watch(in.Sources)
			return map[string]any{"results": r}, err
		}),
		"drafts": action(func(s *Store, in struct {
			Status string `json:"status"`
		}) (any, error) {
			list, err := s.Drafts(in.Status)
			return map[string]any{"drafts": list}, err
		}),
		"draft": action(func(s *Store, in decision) (any, error) { return s.Draft(in.DraftID) }),
		"propose": action(func(s *Store, in struct {
			Person string            `json:"person"`
			Reason string            `json:"reason"`
			Rules  []*Rule           `json:"rules"`
			Tables map[string]string `json:"tables"`
			Tests  []TestCase        `json:"tests"`
		}) (any, error) {
			return s.Propose(in.Person, in.Reason, in.Rules, in.Tables, in.Tests)
		}),
		"edit_draft": action(func(s *Store, in struct {
			DraftID string     `json:"draft_id"`
			Person  string     `json:"person"`
			Rules   []*Rule    `json:"rules"`
			Tests   []TestCase `json:"tests"`
		}) (any, error) {
			return s.EditDraft(in.DraftID, in.Person, in.Rules, in.Tests)
		}),
		"affected": action(func(s *Store, in struct {
			DraftID string    `json:"draft_id"`
			Claims  []Request `json:"claims"`
		}) (any, error) {
			return s.Affected(in.DraftID, in.Claims)
		}),
		"approve":      action(func(s *Store, in decision) (any, error) { return s.Approve(in.DraftID, in.Person, in.Note) }),
		"reject":       action(func(s *Store, in decision) (any, error) { return s.Reject(in.DraftID, in.Person, in.Note) }),
		"contract_add": func(s *Store, raw []byte) (any, error) { return s.AddContract(raw) },
		"contract_confirm": action(func(s *Store, in contractRef) (any, error) {
			return s.ConfirmContract(in.ContractID, in.AgencyID, in.Person)
		}),
		"contract_end": action(func(s *Store, in contractRef) (any, error) {
			return s.EndContract(in.ContractID, in.AgencyID, in.Person, in.EndDate)
		}),
		"contract_remove": action(func(s *Store, in contractRef) (any, error) {
			return map[string]any{"removed": in.ContractID}, s.RemoveContract(in.ContractID, in.AgencyID, in.Person)
		}),
		"contracts": action(func(s *Store, in struct {
			AgencyID string `json:"agency_id"`
		}) (any, error) {
			if in.AgencyID == "" {
				return nil, fmt.Errorf("agency_id is required")
			}
			var all []Contract
			if err := s.load("contracts.json", &all); err != nil {
				return nil, err
			}
			list := []Contract{}
			for _, c := range all {
				if c.AgencyID == in.AgencyID {
					list = append(list, c)
				}
			}
			return map[string]any{"contracts": list}, nil
		}),
	}
}
