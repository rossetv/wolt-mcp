package shop

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// ProblemKind is what stands between a dish's choices and a price.
type ProblemKind string

// The problems. MixedFreePicks and ByWeight leave valid choices without a known price; the rest make the choices
// invalid.
const (
	BadChoices     ProblemKind = "bad_choices"
	ItemUnreadable ProblemKind = "item_options_unreadable"
	UnknownGroup   ProblemKind = "unknown_group"
	UnknownOption  ProblemKind = "unknown_option"
	NotApplicable  ProblemKind = "group_not_applicable"
	TooFew         ProblemKind = "too_few"
	TooMany        ProblemKind = "too_many"
	TooOften       ProblemKind = "option_too_often"
	MixedFreePicks ProblemKind = "free_pick_of_different_prices"
	ByWeight       ProblemKind = "options_on_weighed_item"
	// JoinOverLimit: two lines that come out equal would together pass Problem.Limit.
	JoinOverLimit ProblemKind = "join_over_limit"
)

// Problem names what is wrong and where. The names are Wolt's text, empty for what the dish does not have.
type Problem struct {
	Kind       ProblemKind `json:"kind"`
	Group      string      `json:"group,omitempty"`
	GroupName  string      `json:"group_name,omitempty"`
	Option     string      `json:"option,omitempty"`
	OptionName string      `json:"option_name,omitempty"`
	Limit      int         `json:"limit,omitempty"`
}

// PriceUnknown reports choices that keep the rules and still have no price.
func (p *Problem) PriceUnknown() bool {
	return p.Kind == MixedFreePicks || p.Kind == ByWeight
}

// Price checks the choices against the item and gives the price of one dish with them, in minor units. Wolt
// charges what it is sent, so a price that would have to be guessed is a Problem instead.
func Price(it wolt.Item, choices wolt.Choices) (int64, *Problem) {
	choices, err := choices.Normal()
	if err != nil {
		return 0, &Problem{Kind: BadChoices}
	}
	if it.OptionsUnreadable || it.NeedsOptions && len(it.Groups) == 0 {
		return 0, &Problem{Kind: ItemUnreadable}
	}
	picked := map[string][]wolt.Pick{}
	chosen := map[string]bool{}
	for _, g := range choices {
		picked[g.ID] = g.Picks
		for _, p := range g.Picks {
			chosen[p.ID] = true
		}
		if !slices.ContainsFunc(it.Groups, func(o wolt.OptionGroup) bool { return o.ID == g.ID }) {
			return 0, &Problem{Kind: UnknownGroup, Group: g.ID}
		}
	}

	price := it.Price.Amount
	var unknown *Problem
	for _, g := range it.Groups {
		at := Problem{Group: g.ID, GroupName: g.Name}
		picks := picked[g.ID]
		if len(g.Requires) > 0 && !slices.ContainsFunc(g.Requires, func(id string) bool { return chosen[id] }) {
			if len(picks) > 0 {
				at.Kind = NotApplicable
				return 0, &at
			}
			continue
		}
		total, paid := 0, 0
		var cost, unit int64
		mixed := false
		for _, p := range picks {
			i := slices.IndexFunc(g.Options, func(o wolt.DishOption) bool { return o.ID == p.ID })
			at.Option, at.OptionName = p.ID, ""
			if i < 0 {
				at.Kind = UnknownOption
				return 0, &at
			}
			o := g.Options[i]
			at.OptionName = o.Name
			if p.Count > g.MaxEach {
				at.Kind = TooOften
				return 0, &at
			}
			total += p.Count
			if o.Price.Amount > 0 {
				mixed = mixed || paid > 0 && o.Price.Amount != unit
				unit = o.Price.Amount
				paid += p.Count
				cost += o.Price.Amount * int64(p.Count)
			}
		}
		at.Option, at.OptionName = "", ""
		if total < g.Min {
			at.Kind = TooFew
			return 0, &at
		}
		if total > g.Max {
			at.Kind = TooMany
			return 0, &at
		}
		switch {
		case g.Free == 0:
			price += cost
		case paid <= g.Free:
		case !mixed:
			price += cost - int64(g.Free)*unit
		default:
			at.Kind = MixedFreePicks
			unknown = &at
		}
	}
	if it.ByWeight && len(it.Groups) > 0 {
		unknown = &Problem{Kind: ByWeight}
	}
	if unknown != nil {
		return 0, unknown
	}
	return price, nil
}

// pricedListed is a line's stored options with today's price on each one the dish still lists, and the rest as
// stored. With none of them listed, as for a dish that was not read, it is raw itself.
func pricedListed(raw json.RawMessage, groups []wolt.OptionGroup) json.RawMessage {
	var stored []struct {
		ID     string `json:"id"`
		Values []struct {
			ID    string `json:"id"`
			Count int    `json:"count"`
			Price *int64 `json:"price,omitempty"`
		} `json:"values"`
	}
	if json.Unmarshal(raw, &stored) != nil {
		return raw
	}
	listed := false
	for _, s := range stored {
		for _, g := range groups {
			if g.ID != s.ID {
				continue
			}
			for i, v := range s.Values {
				if at := slices.IndexFunc(g.Options, func(o wolt.DishOption) bool { return o.ID == v.ID }); at >= 0 {
					s.Values[i].Price, listed = &g.Options[at].Price.Amount, true
				}
			}
		}
	}
	if !listed {
		return raw
	}
	out, err := json.Marshal(stored)
	if err != nil {
		return raw
	}
	return out
}

// LineID names a basket line by its item and chosen options, so a change of menu or price does not rename it.
func LineID(itemID string, options json.RawMessage) string {
	if c, err := wolt.ParseChoices(options); err == nil {
		return choicesID(itemID, c)
	}
	return hashID(itemID, "unreadable:"+string(options))
}

func choicesID(itemID string, c wolt.Choices) string { return hashID(itemID, c.Key()) }

func hashID(itemID, key string) string {
	sum := sha256.Sum256([]byte(itemID + "\x00" + key))
	return hex.EncodeToString(sum[:6])
}

// LineState is how a stored basket line stands against today's item.
type LineState string

// The states of a stored line.
const (
	LineFine         LineState = "fine"
	LinePriceChanged LineState = "price_changed"
	LineInvalid      LineState = "choices_invalid"
	LinePriceUnknown LineState = "price_unknown"
	LineUnreadable   LineState = "options_unreadable"
)

// LineCheck is the verdict on a stored line. Problem is set for invalid choices and an unknown price; Today is
// the line's price now, set when it is fine or changed.
type LineCheck struct {
	State   LineState
	Problem *Problem
	Stored  int64
	Today   int64
}

// CheckLine compares a basket line with today's item. A line without options of an item without them is always
// fine: its price is not this check's business.
func CheckLine(l wolt.BasketItem, it wolt.Item) LineCheck {
	res := LineCheck{State: LineFine, Stored: l.Price}
	c, err := wolt.ParseChoices(l.Options)
	switch {
	case err != nil:
		res.State = LineUnreadable
	case len(c) == 0 && !it.NeedsOptions:
		res.Today = l.Price
	default:
		unit, p := Price(it, c)
		if p != nil {
			res.State, res.Problem = LineInvalid, p
			if p.PriceUnknown() {
				res.State = LinePriceUnknown
			}
			break
		}
		if res.Today = unit * int64(l.Count); res.Today != l.Price {
			res.State = LinePriceChanged
		}
	}
	return res
}
