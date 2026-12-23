// Package shop changes baskets and prices them: the merge of requested lines into a basket, the
// lock that keeps two changes to one basket from losing each other, and Wolt's exact bill.
package shop

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// The most one line may ask for. Anything above is refused, so no price can overflow.
const (
	MaxQuantity = 999
	MaxGrams    = 100_000
)

// Line is one requested change. It names an item by ItemID, or one basket line by LineID. Quantity is the count to
// set (0 removes). For an item sold by weight, Grams is the weight to set; a Quantity alone is the pieces of one
// bought by the piece, and gets NeedsGrams for any other.
//
// Options nil says nothing of the choices; an empty list says "none wanted". By item id it names the line with
// these choices; by line id it is the line's new choices, all of them.
type Line struct {
	ItemID   string
	LineID   string
	Quantity int
	Grams    int
	// KeepQuantity leaves a line named by LineID at its amount, unless Grams says another.
	KeepQuantity bool
	Options      *wolt.Choices
	// Refused marks an entry the caller has already turned down. It changes nothing and its outcome is Invalid, but
	// a line it names with other choices is still not one a request by item id means.
	Refused bool

	// written is set by Update once the request this line is part of has been written.
	written *written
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
	BetweenSteps Result = "between_steps"
	Invalid      Result = "invalid"
	HasOptions   Result = "has_options"
	// BadOptions: the choices are invalid; Outcome.Problem says why.
	BadOptions Result = "bad_options"
	// PriceUnknown: the choices are valid and their price cannot be told; Outcome.Problem says why.
	PriceUnknown Result = "price_unknown"
	// UnreadableLine: the line's stored options cannot be read, so it can only be removed.
	UnreadableLine Result = "unreadable_line"
	NoSuchLine     Result = "no_such_line"
	// SeveralLines: the name fits more than one line; Outcome.LineIDs has them.
	SeveralLines Result = "several_lines"
)

// Outcome pairs a requested item with what happened to it.
type Outcome struct {
	ItemID string `json:"item_id"`
	Result Result `json:"result"`
	// GramsPerStep is what the grams have to be a multiple of; set for BetweenSteps only.
	GramsPerStep int `json:"grams_per_step,omitempty"`
	// LineID is the line as it now is after a change, else the line id asked for.
	LineID string `json:"line_id,omitempty"`
	// LineIDs are the other lines of the dish a line was added beside, or those to choose from for SeveralLines.
	LineIDs []string `json:"line_ids,omitempty"`
	Problem *Problem `json:"problem,omitempty"`
	// OldPrice and NewPrice are the line's price before and after a change made by LineID. By item id they are set
	// when the price of one dish changed, and are for one dish, as PerDish says, if the line's quantity did too.
	OldPrice int64 `json:"old_price,omitempty"`
	NewPrice int64 `json:"new_price,omitempty"`
	PerDish  bool  `json:"per_dish,omitempty"`
	// Joined is the quantity of the line, set when it was made one with another line.
	Joined int `json:"joined,omitempty"`
}

// Changed reports whether the outcome changed the basket.
func (r Result) Changed() bool {
	return r == Added || r == Updated || r == Removed || r == Capped
}

// working is a basket line being merged. was is its id in the basket as read, empty for a line the request adds;
// by are the requests that set it.
type working struct {
	wolt.WriteLine
	was string
	by  []int
	// joined: join made this line of several.
	joined bool
}

func (w working) id() string { return LineID(w.ID, w.Options) }

// key is what a request finds the line by: its id as read, whatever an earlier request has since made of it.
func (w working) key() string {
	if w.was != "" {
		return w.was
	}
	return w.id()
}

// Merge applies the requested lines to the basket's current lines and returns the lines to write
// and one outcome per request. A line nobody named keeps its dish, count, choices and price; its options are
// written with today's option prices, as Wolt's site does. Prices come only from items, Wolt's own data for the
// store. One bad request never stops the others, and leaves the lines it names as they were.
func Merge(current []wolt.BasketItem, items map[string]wolt.Item, req []Line) ([]wolt.WriteLine, []Outcome) {
	// A request whose line cannot be joined is refused and the rest applied afresh, which undoes all it did.
	refused := map[int]*Problem{}
	for {
		lines, outcomes := apply(current, items, req, refused)
		lines, bad := join(lines, items)
		if len(bad) > 0 {
			maps.Copy(refused, bad)
			continue
		}
		report(outcomes, req, current, lines)
		out := make([]wolt.WriteLine, len(lines))
		for i, l := range lines {
			out[i] = l.WriteLine
			if c, err := wolt.ParseChoices(l.Options); err == nil && len(c) > 0 {
				if priced, err := c.Priced(items[l.ID].Groups); err == nil {
					out[i].Options = priced
				} else {
					out[i].Options = pricedListed(l.Options, items[l.ID].Groups)
				}
			}
		}
		return out, outcomes
	}
}

// apply does each request that is not refused to its own line, leaving lines that come to be equal apart.
func apply(current []wolt.BasketItem, items map[string]wolt.Item, req []Line, refused map[int]*Problem) ([]working, []Outcome) {
	lines := make([]working, len(current))
	for i, c := range current {
		lines[i] = working{WriteLine: c.WriteLine(), was: LineID(c.ID, c.Options)}
	}
	rechosen := rechosen(current, req)
	outcomes := make([]Outcome, len(req))
	for i, r := range req {
		problem, no := refused[i]
		switch {
		case no, r.Refused:
			outcomes[i] = Outcome{ItemID: r.ItemID, LineID: r.LineID, Result: Invalid, Problem: problem}
		case r.LineID != "":
			lines, outcomes[i] = changeLine(lines, items, r, i)
		default:
			lines, outcomes[i] = setItem(lines, rechosen, items, r, i)
		}
	}
	return lines, outcomes
}

// rechosen are the ids of the lines a request by line id asks to give other choices. No request by item id
// finds those, by old choices or new, so that the order of the requests cannot lose a dish. It is so even when
// the change is then refused: whoever asked for it did not mean that line.
func rechosen(current []wolt.BasketItem, req []Line) map[string]bool {
	ids := map[string]bool{}
	for _, r := range req {
		if r.LineID == "" || r.Options == nil || (r.Quantity == 0 && r.Grams == 0 && !r.KeepQuantity) {
			continue
		}
		chosen, err := r.Options.Normal()
		if err != nil {
			continue
		}
		for _, c := range current {
			_, unread := wolt.ParseChoices(c.Options)
			if unread == nil && LineID(c.ID, c.Options) == r.LineID && choicesID(c.ID, chosen) != r.LineID {
				ids[r.LineID] = true
			}
		}
	}
	return ids
}

// join makes one line of equal lines of which a request set one. Those that cannot be one stay apart, and bad
// are the requests that made them equal, each with what to say of it.
func join(lines []working, items map[string]wolt.Item) (_ []working, bad map[int]*Problem) {
	bad = map[int]*Problem{}
	for i := 0; i < len(lines); i++ {
		id := lines[i].id()
		equal := func(l working) bool { return l.id() == id }
		var n, count int
		var set bool
		var moved []int
		for _, l := range lines[i:] {
			if !equal(l) {
				continue
			}
			n, count, set = n+1, count+l.Count, set || len(l.by) > 0
			if l.was != id {
				moved = append(moved, l.by...)
			}
		}
		// Two lines alike that nobody set are left as they are.
		if n < 2 || !set {
			continue
		}
		it := items[lines[i].ID]
		chosen, _ := wolt.ParseChoices(lines[i].Options)
		line, res, _ := build(it, Line{Quantity: count}, chosen)
		// Weights are not added up: two lines of a weighed item with options cannot be priced anyway.
		if it.ByWeight || res != Added {
			for _, j := range moved {
				bad[j] = nil
				if !it.ByWeight {
					bad[j] = overLimit(it, count)
				}
			}
			continue
		}
		lines = replace(lines, equal, line)
		lines[i].joined = true
	}
	return lines, bad
}

// overLimit is the problem of a line of this many, nil when that is within what one line may have.
func overLimit(it wolt.Item, count int) *Problem {
	limit := MaxQuantity
	if it.MaxQuantity > 0 {
		limit = min(limit, it.MaxQuantity)
	}
	if count <= limit {
		return nil
	}
	return &Problem{Kind: JoinOverLimit, Limit: limit}
}

// report puts on the outcome of each change the line as the basket ends with it.
func report(outcomes []Outcome, req []Line, current []wolt.BasketItem, lines []working) {
	for i := range outcomes {
		o := &outcomes[i]
		if !o.Result.Changed() || o.Result == Removed {
			continue
		}
		at := slices.IndexFunc(lines, func(l working) bool { return slices.Contains(l.by, i) })
		if at < 0 { // a later request removed it
			*o = Outcome{ItemID: o.ItemID, LineID: cmp.Or(req[i].LineID, o.LineID), Result: Removed}
			continue
		}
		l := lines[at]
		o.LineID = l.id()
		if o.LineIDs != nil {
			o.LineIDs = distinct(lines, func(x working) bool { return x.ID == l.ID && x.id() != o.LineID }, working.id)
		}
		// The prices of a joined line are for another quantity than those it had before.
		if l.joined {
			o.Joined = l.Count
		} else if req[i].LineID != "" {
			o.NewPrice = l.Price
			for _, c := range current {
				if LineID(c.ID, c.Options) == req[i].LineID {
					o.OldPrice += c.Price
				}
			}
		} else {
			o.OldPrice, o.NewPrice, o.PerDish = repriced(current, l)
		}
	}
}

// repriced is what one dish of a line set by item id cost and costs, when that differs: as the line's price if its
// quantity stayed, else for one dish. A weighed line is compared only at the same weight.
func repriced(current []wolt.BasketItem, l working) (old, now int64, perDish bool) {
	if l.was != l.id() { // a line the request added
		return 0, 0, false
	}
	var count, grams int
	for _, c := range current {
		if LineID(c.ID, c.Options) == l.was {
			old, count = old+c.Price, count+c.Count
			if c.Weighted != nil {
				grams += c.Weighted.PurchasedGrams
			}
		}
	}
	switch {
	case l.Weighted != nil:
		if grams == l.Weighted.PurchasedGrams {
			return old, l.Price, false
		}
	case count > 0 && old*int64(l.Count) != l.Price*int64(count):
		if count == l.Count {
			return old, l.Price, false
		}
		return old / int64(count), l.Price / int64(l.Count), true
	}
	return 0, 0, false
}

// distinct is what name says of the lines that match, each once.
func distinct(lines []working, match func(working) bool, name func(working) string) []string {
	var ids []string
	for _, l := range lines {
		if match(l) && !slices.Contains(ids, name(l)) {
			ids = append(ids, name(l))
		}
	}
	return ids
}

// replace puts line where the first of the matched lines is, or at the end, and drops the other matched ones.
func replace(lines []working, match func(working) bool, line wolt.WriteLine, by ...int) []working {
	at := slices.IndexFunc(lines, match)
	if at < 0 {
		return append(lines, working{WriteLine: line, by: by})
	}
	for _, l := range lines[at:] {
		if match(l) {
			by = append(by, l.by...)
		}
	}
	line.Substitution = lines[at].Substitution
	was := lines[at].was
	rest := slices.DeleteFunc(lines[at+1:], match)
	lines[at] = working{WriteLine: line, was: was, by: by}
	return append(lines[:at+1], rest...)
}

// setItem applies a request that names an item.
func setItem(lines []working, rechosen map[string]bool, items map[string]wolt.Item, r Line, i int) ([]working, Outcome) {
	o := Outcome{ItemID: r.ItemID, Result: Invalid}
	if r.Quantity < 0 || r.Grams < 0 || r.KeepQuantity {
		return lines, o
	}
	var chosen wolt.Choices
	if r.Options != nil {
		var err error
		if chosen, err = r.Options.Normal(); err != nil {
			o.Result, o.Problem = BadOptions, &Problem{Kind: BadChoices}
			return lines, o
		}
	}
	ofItem := func(l working) bool { return l.ID == r.ItemID }
	named := choicesID(r.ItemID, chosen)
	changing := func(l working) bool { return ofItem(l) && rechosen[l.was] }
	same := func(l working) bool { return ofItem(l) && !rechosen[l.was] && l.key() == named }
	if r.Quantity == 0 && r.Grams == 0 {
		// Removing needs no catalogue entry: a line Wolt no longer sells can still go.
		match := ofItem
		if r.Options != nil {
			match = same
		}
		switch ids := distinct(lines, match, working.key); {
		case r.Options == nil && slices.ContainsFunc(lines, changing):
			// Which dish was meant is as unclear as with several lines.
			o.Result, o.LineIDs = SeveralLines, ids
		case len(ids) == 0:
			o.Result = NotFound
		case len(ids) == 1:
			o.Result, o.LineID = Removed, ids[0]
			lines = slices.DeleteFunc(lines, match)
		default:
			o.Result, o.LineIDs = SeveralLines, ids
		}
		return lines, o
	}
	it, known := items[r.ItemID]
	switch {
	case !known:
		o.Result = NotFound
		return lines, o
	case !it.InStock:
		o.Result = Unavailable
		return lines, o
	case it.NeedsOptions && r.Options == nil:
		o.Result = NeedsOptions
		return lines, o
	}
	line, res, problem := build(it, r, chosen)
	if !res.Changed() {
		o.Result, o.Problem = res, problem
		if res == BetweenSteps {
			o.GramsPerStep = it.GramsPerStep
		}
		return lines, o
	}
	// A plain line beside one with options would add to the count, and nobody said which was meant.
	if r.Options == nil && slices.ContainsFunc(lines, func(l working) bool { return changing(l) || ofItem(l) && hasOptions(l.WriteLine) }) {
		o.Result = HasOptions
		return lines, o
	}
	o.Result, o.LineID = res, named
	switch {
	case !slices.ContainsFunc(lines, same):
		o.LineIDs = distinct(lines, ofItem, working.id)
	case res != Capped:
		o.Result = Updated
	}
	return replace(lines, same, line, i), o
}

// changeLine applies a request that names a basket line.
func changeLine(lines []working, items map[string]wolt.Item, r Line, i int) ([]working, Outcome) {
	o := Outcome{ItemID: r.ItemID, LineID: r.LineID, Result: Invalid}
	named := func(l working) bool { return l.was == r.LineID }
	at := slices.IndexFunc(lines, named)
	if at < 0 {
		o.Result = NoSuchLine
		return lines, o
	}
	old := lines[at].WriteLine
	for _, l := range lines {
		if named(l) && l.ID != old.ID {
			o.Result = SeveralLines
			return lines, o
		}
	}
	o.ItemID = old.ID
	if r.ItemID != "" && r.ItemID != old.ID || r.Quantity < 0 || r.Grams < 0 || r.Quantity > MaxQuantity {
		return lines, o
	}
	if r.Quantity == 0 && r.Grams == 0 && !r.KeepQuantity {
		o.Result = Removed
		return slices.DeleteFunc(lines, named), o
	}
	chosen, err := wolt.ParseChoices(old.Options)
	if err != nil {
		o.Result = UnreadableLine
		return lines, o
	}
	if r.Options != nil {
		if chosen, err = r.Options.Normal(); err != nil {
			o.Result, o.Problem = BadOptions, &Problem{Kind: BadChoices}
			return lines, o
		}
	}
	it, known := items[old.ID]
	switch {
	case !known:
		o.Result = NotFound
		return lines, o
	case !it.InStock:
		o.Result = Unavailable
		return lines, o
	}

	var n, count, grams int
	for _, l := range lines {
		if named(l) {
			n++
			count += l.Count
			if l.Weighted != nil {
				grams += l.Weighted.PurchasedGrams
			}
		}
	}
	amount := Line{Quantity: r.Quantity, Grams: r.Grams}
	if r.KeepQuantity && r.Grams == 0 {
		amount.Quantity = count
		if it.ByWeight {
			amount = Line{Grams: grams}
		}
	}
	line, res, problem := build(it, amount, chosen)
	// Cutting the sum of lines alike would lose dishes nobody asked to.
	if n > 1 && r.KeepQuantity && !it.ByWeight {
		if p := overLimit(it, count); p != nil {
			o.Problem = p
			return lines, o
		}
	}
	if !res.Changed() {
		o.Result, o.Problem = res, problem
		if res == BetweenSteps {
			o.GramsPerStep = it.GramsPerStep
		}
		return lines, o
	}
	switch {
	case res != Capped:
		res = Updated
	case n > 1 && r.KeepQuantity: // lines alike of a weighed item: their weights cannot be cut either
		return lines, o
	}
	o.Result = res
	return replace(lines, named, line, i), o
}

// hasOptions reports whether a line carries chosen options; a value that cannot be read counts as one.
func hasOptions(l wolt.WriteLine) bool {
	chosen, err := wolt.ParseChoices(l.Options)
	return err != nil || len(chosen) > 0
}

// build makes the line for an item with these choices at the requested amount. The result is Capped when the amount
// was cut to the item's maximum (for a weighed item, that many weight steps), Invalid when the request
// does not fit the item, NeedsGrams for an item bought in grams asked for by count, BetweenSteps for a weight that
// is not a whole number of steps, BadOptions or PriceUnknown with the problem, else Added.
func build(it wolt.Item, r Line, chosen wolt.Choices) (wolt.WriteLine, Result, *Problem) {
	w := wolt.WriteLine{ID: it.ID, Name: it.Name, Options: json.RawMessage("[]")}
	if r.Quantity > MaxQuantity || r.Grams > MaxGrams {
		return w, Invalid, nil
	}
	unit := it.Price.Amount
	if it.NeedsOptions || len(chosen) > 0 {
		price, problem := Price(it, chosen)
		if problem != nil {
			if problem.PriceUnknown() {
				return w, PriceUnknown, problem
			}
			return w, BadOptions, problem
		}
		priced, err := chosen.Priced(it.Groups)
		if err != nil {
			return w, BadOptions, &Problem{Kind: BadChoices}
		}
		unit, w.Options = price, priced
	}
	if it.ByWeight {
		grams, res := r.Grams, Added
		if grams == 0 {
			if it.WeightInput != wolt.ByPiece {
				return w, NeedsGrams, nil
			}
			grams = r.Quantity * it.GramsPerStep
		}
		if it.MaxQuantity > 0 && it.GramsPerStep > 0 && grams > it.MaxQuantity*it.GramsPerStep {
			grams, res = it.MaxQuantity*it.GramsPerStep, Capped
		}
		if grams <= 0 || grams > MaxGrams || it.PricePerKg == nil {
			return w, Invalid, nil
		}
		if it.GramsPerStep > 0 && grams%it.GramsPerStep != 0 {
			return w, BetweenSteps, nil
		}
		w.Count = 1
		w.Price = wolt.WeightedPrice(it.PricePerKg.Amount, grams)
		w.Weighted = &wolt.WeightedInfo{Count: it.WeightCount(grams), PurchasedGrams: grams}
		return w, res, nil
	}
	if r.Grams != 0 {
		return w, Invalid, nil
	}
	res := Added
	count := r.Quantity
	if it.MaxQuantity > 0 && count > it.MaxQuantity {
		count, res = it.MaxQuantity, Capped
	}
	w.Count = count
	w.Price = unit * int64(count)
	return w, res, nil
}
