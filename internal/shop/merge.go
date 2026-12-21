// Package shop changes baskets and prices them: the merge of requested lines into a basket, the
// lock that keeps two changes to one basket from losing each other, and Wolt's exact bill.
package shop

import (
	"encoding/json"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// The most one line may ask for. Anything above is refused, so no price can overflow.
const (
	MaxQuantity = 999
	MaxGrams    = 100_000
)

// Line is one requested change. Quantity is the count to set (0 removes the line). For an item sold
// by weight, Grams is the weight to set; when it is 0, Quantity counts steps of the item's weight step.
type Line struct {
	ItemID   string
	Quantity int
	Grams    int
}

// Result is what happened to one requested line.
type Result string

// The outcomes of a requested line.
const (
	Added        Result = "added"
	Updated      Result = "updated"
	Removed      Result = "removed"
	Unavailable  Result = "unavailable"
	Capped       Result = "capped"
	NotFound     Result = "not_found"
	NeedsOptions Result = "needs_options"
	Invalid      Result = "invalid"
)

// Outcome pairs a requested item with what happened to it.
type Outcome struct {
	ItemID string `json:"item_id"`
	Result Result `json:"result"`
}

// Changed reports whether the outcome changed the basket.
func (r Result) Changed() bool {
	return r == Added || r == Updated || r == Removed || r == Capped
}

// Merge applies the requested lines to the basket's current lines and returns the lines to write
// and one outcome per request. Lines not named are returned exactly as they are. Prices come only
// from items, Wolt's own data for the store. One bad request never stops the others.
func Merge(current []wolt.BasketItem, items map[string]wolt.Item, req []Line) ([]wolt.WriteLine, []Outcome) {
	lines := make([]wolt.WriteLine, len(current))
	for i, c := range current {
		lines[i] = c.WriteLine()
	}
	find := func(id string) int {
		for i, l := range lines {
			if l.ID == id {
				return i
			}
		}
		return -1
	}
	outcomes := make([]Outcome, 0, len(req))
	for _, r := range req {
		res := Invalid
		at := find(r.ItemID)
		it, known := items[r.ItemID]
		switch {
		case r.Quantity < 0 || r.Grams < 0:
		case r.Quantity == 0 && r.Grams == 0:
			// Removing needs no catalogue entry: a line Wolt no longer sells can still go.
			if at >= 0 {
				res = Removed
				lines = append(lines[:at], lines[at+1:]...)
			} else {
				res = NotFound
			}
		case !known:
			res = NotFound
		case !it.InStock:
			res = Unavailable
		case it.NeedsOptions:
			res = NeedsOptions
		default:
			var line wolt.WriteLine
			line, res = build(it, r)
			if res == Invalid {
				break
			}
			if at >= 0 {
				line.Substitution = lines[at].Substitution
				lines[at] = line
				if res != Capped {
					res = Updated
				}
			} else {
				lines = append(lines, line)
				if res != Capped {
					res = Added
				}
			}
		}
		outcomes = append(outcomes, Outcome{ItemID: r.ItemID, Result: res})
	}
	return lines, outcomes
}

// build makes the line for an item at the requested amount. The result is Capped when the amount
// was cut to the item's maximum, Invalid when the request does not fit the item, else Added.
func build(it wolt.Item, r Line) (wolt.WriteLine, Result) {
	w := wolt.WriteLine{ID: it.ID, Name: it.Name, Options: json.RawMessage("[]")}
	if r.Quantity > MaxQuantity || r.Grams > MaxGrams {
		return w, Invalid
	}
	if it.ByWeight {
		grams := r.Grams
		if grams == 0 {
			grams = r.Quantity * it.GramsPerStep
		}
		if grams <= 0 || grams > MaxGrams || it.PricePerKg == nil {
			return w, Invalid
		}
		w.Count = 1
		w.Price = wolt.WeightedPrice(it.PricePerKg.Amount, grams)
		w.Weighted = &wolt.WeightedInfo{Count: 1, PurchasedGrams: grams}
		return w, Added
	}
	if r.Grams != 0 {
		return w, Invalid
	}
	res := Added
	count := r.Quantity
	if it.MaxQuantity > 0 && count > it.MaxQuantity {
		count, res = it.MaxQuantity, Capped
	}
	w.Count = count
	w.Price = it.Price.Amount * int64(count)
	return w, res
}
