package mcp

import (
	"strings"
	"testing"

	"github.com/rossetv/wolt-mcp/internal/shop"
)

// says checks that the words for an outcome hold each of the facts.
func says(t *testing.T, o shop.Outcome, facts ...string) string {
	t.Helper()
	got := lineResultOf(o, "EUR").Result
	for _, f := range facts {
		if !strings.Contains(got, f) {
			t.Errorf("%q does not say %q", got, f)
		}
	}
	return got
}

func TestUpdateSaysAChangedDishJoinedAnotherLine(t *testing.T) {
	t.Parallel()
	says(t, shop.Outcome{Result: shop.Updated, Joined: 4}, "updated", "joined with a line already in the basket", "of 4")
	says(t, shop.Outcome{Result: shop.Added, Joined: 2}, "added", "joined with a line already in the basket", "of 2")
}

func TestUpdateSaysWhichLimitKeptTwoLinesApart(t *testing.T) {
	t.Parallel()
	o := shop.Outcome{Result: shop.Invalid, Problem: &shop.Problem{Kind: shop.JoinOverLimit, Limit: 4}}
	says(t, o, "not changed", "already in the basket", "limit of 4")
}

func TestUpdateSaysWhetherAChangedPriceIsForOneDishOrTheLine(t *testing.T) {
	t.Parallel()
	o := shop.Outcome{Result: shop.Updated, OldPrice: 400, NewPrice: 430}
	says(t, o, "the line's price was EUR 4.00", "is now EUR 4.30")
	o.PerDish = true
	says(t, o, "one of this dish was EUR 4.00", "is now EUR 4.30")
}
