package wolt

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
)

// rawBinding is a group as an item names it; its options are in the answer's own list, under OptionID.
type rawBinding struct {
	ID       string   `json:"id"`
	OptionID string   `json:"option_id"`
	Name     string   `json:"name"`
	Requires []string `json:"prerequisite_values"`
	Config   struct {
		Total struct {
			Min *int `json:"min"`
			Max *int `json:"max"`
		} `json:"total_range"`
		MaxEach *int `json:"max_single_selections"`
		Free    *int `json:"free_selections"`
	} `json:"multi_choice_config"`
}

// rawValues leaves out each value's own multi_choice_config: Wolt's numbers there do not limit what can be picked.
type rawValues struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Default json.RawMessage `json:"default_value"`
	Values  []struct {
		ID      string          `json:"id"`
		Name    string          `json:"name"`
		Price   *int64          `json:"price"`
		Deposit json.RawMessage `json:"deposit"`
	} `json:"values"`
}

// valuesByID indexes the answer's option lists. An id whose list cannot be read, or is there twice with different
// content, maps to nil.
func valuesByID(list json.RawMessage) map[string]*rawValues {
	var raws []json.RawMessage
	if json.Unmarshal(list, &raws) != nil {
		return nil
	}
	m := map[string]*rawValues{}
	first := map[string]json.RawMessage{}
	for _, raw := range raws {
		v := &rawValues{}
		err := json.Unmarshal(raw, v) // fills the id even when another field is of the wrong type
		id := v.ID
		if was, twice := first[id]; twice {
			if !bytes.Equal(was, raw) {
				m[id] = nil
			}
			continue
		}
		first[id] = raw
		if err != nil {
			v = nil
		}
		m[id] = v
	}
	return m
}

// optionGroups joins an item's bindings with their values. Any doubt about any group fails them all.
func optionGroups(bindings []json.RawMessage, values map[string]*rawValues, cur string) ([]OptionGroup, bool) {
	var groups []OptionGroup
	seen := map[string]bool{}
	for _, raw := range bindings {
		var b rawBinding
		if json.Unmarshal(raw, &b) != nil || b.ID == "" || seen[b.ID] {
			return nil, false
		}
		seen[b.ID] = true
		c, v := b.Config, values[b.OptionID]
		if c.Total.Min == nil || c.Total.Max == nil || c.MaxEach == nil || c.Free == nil || v == nil || b.OptionID == "" || len(v.Values) == 0 {
			return nil, false
		}
		g := OptionGroup{ID: b.ID, Name: b.Name, Min: *c.Total.Min, Max: *c.Total.Max, MaxEach: *c.MaxEach, Free: *c.Free, Requires: b.Requires}
		// Without the list, a group shown only after another pick would read as always applying.
		if b.Requires == nil || g.Min < 0 || g.Max < 1 || g.Max < g.Min || g.MaxEach < 1 || g.Free < 0 {
			return nil, false
		}
		var standard string
		// Outside a pick of exactly one, a default could add a paid option nobody asked for.
		if v.Type != "choice" || g.Min != 1 || g.Max != 1 || json.Unmarshal(v.Default, &standard) != nil {
			standard = ""
		}
		ids := map[string]bool{}
		for _, o := range v.Values {
			if o.ID == "" || ids[o.ID] || o.Price == nil || *o.Price < 0 {
				return nil, false
			}
			ids[o.ID] = true
			deposit, ok := depositAmount(o.Deposit)
			if !ok {
				return nil, false
			}
			if o.ID == standard {
				g.Standard = standard
			}
			g.Options = append(g.Options, DishOption{ID: o.ID, Name: o.Name, Price: Money{*o.Price, cur}, Deposit: deposit})
		}
		groups = append(groups, g)
	}
	return groups, true
}

// depositAmount is the deposit an option's price includes, 0 for none.
func depositAmount(raw json.RawMessage) (int64, bool) {
	if jsonEmpty(raw) {
		return 0, true
	}
	var d struct {
		Amount *int64 `json:"amount"`
	}
	if json.Unmarshal(raw, &d) != nil || d.Amount == nil || *d.Amount < 0 {
		return 0, false
	}
	return *d.Amount, true
}

// Choices are the options chosen on one basket line, group by group; none chosen has length 0.
type Choices []ChosenGroup

// ChosenGroup is the picks made in the group with this id.
type ChosenGroup struct {
	ID    string `json:"id"`
	Picks []Pick `json:"values"`
}

// Pick is an option and how many times it is taken.
type Pick struct {
	ID    string `json:"id"`
	Count int    `json:"count"`
}

var errBadChoices = errors.New("wolt: unreadable chosen options")

// ParseChoices reads a line's options as a basket gives them; prices there are dropped. Anything it does not
// understand is an error, never "nothing chosen".
func ParseChoices(raw json.RawMessage) (Choices, error) {
	if len(raw) == 0 {
		return Choices{}, nil
	}
	return parseChoices(raw, true)
}

// parseChoices is ParseChoices for a list that is there; strict refuses fields it does not know.
func parseChoices(raw json.RawMessage, strict bool) (Choices, error) {
	var in []struct {
		ID     string `json:"id"`
		Values []struct {
			ID    string `json:"id"`
			Count *int   `json:"count"`
			Price *int64 `json:"price"`
		} `json:"values"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if strict {
		d.DisallowUnknownFields()
	}
	if err := d.Decode(&in); err != nil {
		return nil, fmt.Errorf("%w: %w", errBadChoices, err)
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errBadChoices
	}
	var c Choices
	for _, g := range in {
		if g.Values == nil {
			return nil, errBadChoices
		}
		cg := ChosenGroup{ID: g.ID}
		for _, v := range g.Values {
			if v.Count == nil {
				return nil, errBadChoices
			}
			cg.Picks = append(cg.Picks, Pick{v.ID, *v.Count})
		}
		if g.ID == "" { // Normal checks ids only where there are picks
			return nil, errBadChoices
		}
		c = append(c, cg)
	}
	return c.Normal()
}

// Normal is the choices with repeats summed, nothing-picked dropped, and groups and options sorted by id.
// A missing id or an impossible count is an error.
func (c Choices) Normal() (Choices, error) {
	for _, g := range c {
		for _, p := range g.Picks {
			if g.ID == "" || p.ID == "" || p.Count < 0 || p.Count > math.MaxInt32 {
				return nil, errBadChoices
			}
		}
	}
	return c.merged(), nil
}

func (c Choices) merged() Choices {
	sums := map[string]map[string]int{}
	for _, g := range c {
		for _, p := range g.Picks {
			if sums[g.ID] == nil {
				sums[g.ID] = map[string]int{}
			}
			sums[g.ID][p.ID] += p.Count
		}
	}
	out := Choices{}
	for id, picks := range sums {
		g := ChosenGroup{ID: id}
		for pick, n := range picks {
			if n != 0 {
				g.Picks = append(g.Picks, Pick{pick, n})
			}
		}
		if len(g.Picks) == 0 {
			continue
		}
		slices.SortFunc(g.Picks, func(a, b Pick) int { return cmp.Compare(a.ID, b.ID) })
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b ChosenGroup) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// Key is the same for two lines exactly when they have the same options the same number of times.
func (c Choices) Key() string {
	b, _ := json.Marshal(c.merged()) // strings and ints cannot fail
	return string(b)
}

// Priced is the options as a basket write takes them: each with its full unit price from the item's groups, in
// the menu's order. A group or option the item does not have is an error.
func (c Choices) Priced(groups []OptionGroup) (json.RawMessage, error) {
	return c.priced(groups, false)
}

// PricedWithDeposits is Priced as a bill request and an order take it: an option with a deposit names it too.
func (c Choices) PricedWithDeposits(groups []OptionGroup) (json.RawMessage, error) {
	return c.priced(groups, true)
}

func (c Choices) priced(groups []OptionGroup, deposits bool) (json.RawMessage, error) {
	n, err := c.Normal()
	if err != nil {
		return nil, err
	}
	left := map[[2]string]int{}
	for _, g := range n {
		for _, p := range g.Picks {
			left[[2]string{g.ID, p.ID}] = p.Count
		}
	}
	type value struct {
		ID      string `json:"id"`
		Count   int    `json:"count"`
		Price   int64  `json:"price"`
		Deposit int64  `json:"deposit,omitempty"`
	}
	type group struct {
		ID     string  `json:"id"`
		Values []value `json:"values"`
	}
	out := []group{}
	for _, g := range groups {
		w := group{ID: g.ID}
		for _, o := range g.Options {
			k := [2]string{g.ID, o.ID}
			if count, ok := left[k]; ok {
				v := value{ID: o.ID, Count: count, Price: o.Price.Amount}
				if deposits {
					v.Deposit = o.Deposit
				}
				w.Values = append(w.Values, v)
				delete(left, k)
			}
		}
		if len(w.Values) > 0 {
			out = append(out, w)
		}
	}
	if len(left) > 0 {
		return nil, errors.New("wolt: a chosen option is not on the item")
	}
	return json.Marshal(out)
}
