// Package shop changes baskets and prices them: the merge of requested lines into a basket, the
// lock that keeps two changes to one basket from losing each other, and Wolt's exact bill.
package shop

import (
	"encoding/json"
	"slices"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// The most one line may ask for. Anything above is refused, so no price can overflow.
const (
	MaxQuantity = 999
	MaxGrams    = 100_000
)

// Line is one requested change. Quantity is the count to set (0 removes every line of the item). For an item sold
// by weight, Grams is the weight to set; a Quantity alone is not read as a weight and gets NeedsGrams.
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
	NeedsGrams   Result = "needs_grams"
	Invalid      Result = "invalid"
)

// Outcome pairs a requested item with what happened to it.
type Outcome struct {
	ItemID string `json:"item_id"`
	Result Result `json:"result"`
	// OptionsKept is true when a set left a line of the item with chosen options as it was.
	OptionsKept bool `json:"options_kept,omitempty"`
}

// Changed reports whether the outcome changed the basket.
func (r Result) Changed() bool {
	return r == Added || r == Updated || r == Removed || r == Capped
}

// Merge applies the requested lines to the basket's current lines and returns the lines to write
// and one outcome per request. A set leaves one line of the item without chosen options; lines with
// chosen options, and lines not named, are returned exactly as they are. Prices come only
// from items, Wolt's own data for the store. One bad request never stops the others.
func Merge(current []wolt.BasketItem, items map[string]wolt.Item, req []Line) ([]wolt.WriteLine, []Outcome) {
	lines := make([]wolt.WriteLine, len(current))
	for i, c := range current {
		lines[i] = c.WriteLine()
	}
	outcomes := make([]Outcome, 0, len(req))
	for _, r := range req {
		res, kept := Invalid, false
		it, known := items[r.ItemID]
		switch {
		case r.Quantity < 0 || r.Grams < 0:
		case r.Quantity == 0 && r.Grams == 0:
			// Removing needs no catalogue entry: a line Wolt no longer sells can still go.
			before := len(lines)
			lines = slices.DeleteFunc(lines, func(l wolt.WriteLine) bool { return l.ID == r.ItemID })
			res = NotFound
			if len(lines) < before {
				res = Removed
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
			if res == Invalid || res == NeedsGrams {
				break
			}
			plain := func(l wolt.WriteLine) bool { return l.ID == r.ItemID && !hasOptions(l) }
			kept = slices.ContainsFunc(lines, func(l wolt.WriteLine) bool { return l.ID == r.ItemID && hasOptions(l) })
			if at := slices.IndexFunc(lines, plain); at >= 0 {
				line.Substitution = lines[at].Substitution
				lines[at] = line
				lines = append(lines[:at+1], slices.DeleteFunc(lines[at+1:], plain)...)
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
		outcomes = append(outcomes, Outcome{ItemID: r.ItemID, Result: res, OptionsKept: kept})
	}
	return lines, outcomes
}

// hasOptions reports whether a line carries chosen options; a value that cannot be read counts as one.
func hasOptions(l wolt.WriteLine) bool {
	var chosen []json.RawMessage
	return len(l.Options) > 0 && (json.Unmarshal(l.Options, &chosen) != nil || len(chosen) > 0)
}

// build makes the line for an item at the requested amount. The result is Capped when the amount
// was cut to the item's maximum (for a weighed item, that many weight steps), Invalid when the request
// does not fit the item, NeedsGrams for a weighed item asked for by count, else Added.
func build(it wolt.Item, r Line) (wolt.WriteLine, Result) {
	w := wolt.WriteLine{ID: it.ID, Name: it.Name, Options: json.RawMessage("[]")}
	if r.Quantity > MaxQuantity || r.Grams > MaxGrams {
		return w, Invalid
	}
	if it.ByWeight {
		if r.Grams == 0 {
			return w, NeedsGrams
		}
		grams, res := r.Grams, Added
		if it.MaxQuantity > 0 && it.GramsPerStep > 0 && grams > it.MaxQuantity*it.GramsPerStep {
			grams, res = it.MaxQuantity*it.GramsPerStep, Capped
		}
		if grams > MaxGrams || it.PricePerKg == nil {
			return w, Invalid
		}
		w.Count = 1
		w.Price = wolt.WeightedPrice(it.PricePerKg.Amount, grams)
		w.Weighted = &wolt.WeightedInfo{Count: 1, PurchasedGrams: grams}
		return w, res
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
