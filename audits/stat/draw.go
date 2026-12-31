package stat

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"sort"
)

// Draw picks n of the units by chance, each with the same chance. The same seed and
// the same units always give the same picks, on any computer, so that somebody else
// can repeat it: the units are put in order by ID, and each gets the first 8 bytes
// of the SHA-256 of "seed|ID" as its random number. The n lowest are drawn.
func Draw(ids []string, n int, seed string) ([]Pick, error) {
	if n < 1 || n > len(ids) {
		return nil, fmt.Errorf("%w: %d can not be drawn from %d", ErrSample, n, len(ids))
	}
	if seed == "" {
		return nil, fmt.Errorf("%w: give a seed, and write it down before the draw", ErrSample)
	}
	all := make([]Pick, len(ids))
	for i, id := range ids {
		h := sha256.Sum256([]byte(seed + "|" + id))
		all[i] = Pick{ID: id, Number: binary.BigEndian.Uint64(h[:8])}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	for i := range all {
		if i > 0 && all[i].ID == all[i-1].ID {
			return nil, fmt.Errorf("%w: %s is in the list twice", ErrSample, all[i].ID)
		}
		all[i].Row = i + 1
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Number != all[j].Number {
			return all[i].Number < all[j].Number
		}
		return all[i].ID < all[j].ID
	})
	return all[:n], nil
}

// Pick is one unit that was drawn, with what proves that chance picked it.
type Pick struct {
	ID     string `json:"unit_id"`
	Row    int    `json:"row"` // its place in the ordered list
	Number uint64 `json:"random_number,string"`
}
