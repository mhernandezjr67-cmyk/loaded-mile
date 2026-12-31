package web

import (
	"cmp"
	"slices"

	"loadedmile/clients/internal/books"
)

// worst puts the agency that needs us most at the top.
func worst(l []*books.Overview) {
	slices.SortStableFunc(l, func(a, b *books.Overview) int {
		return cmp.Or(cmp.Compare(b.Missing, a.Missing), cmp.Compare(b.PapersSent, a.PapersSent), cmp.Compare(b.PapersLate, a.PapersLate), cmp.Compare(a.Agency.Name, b.Agency.Name))
	})
}
