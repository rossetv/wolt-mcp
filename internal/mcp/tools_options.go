package mcp

import (
	"context"
	"fmt"
	"slices"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// maxDishes is how many dishes one item_options call reads.
const maxDishes = 5

type itemOptionsIn struct {
	Store   string   `json:"store" jsonschema:"the store field from find_stores"`
	ItemIDs []string `json:"item_ids" jsonschema:"up to 5 item ids from search_items"`
}

type optionOut struct {
	Option    string    `json:"option"`
	Adds      Money     `json:"adds"`
	Deposit   *Money    `json:"deposit_included,omitempty"` // a part of adds, not on top of it
	Untrusted Untrusted `json:"untrusted"`
}

type groupOut struct {
	Group     string      `json:"group"`
	Needs     int         `json:"needs"`
	Allows    int         `json:"allows"`
	MostOfOne int         `json:"most_of_one_option"`
	FreePicks int         `json:"free_picks,omitempty"`
	OnlyWith  []string    `json:"only_with,omitempty"` // option ids of other groups, any one of which brings this one up
	Standard  string      `json:"standard,omitempty"`
	Options   []optionOut `json:"options"`
	Untrusted Untrusted   `json:"untrusted"`
}

type dishOut struct {
	ID        string     `json:"id"`
	Price     Money      `json:"price"`
	InStock   bool       `json:"in_stock"`
	Groups    []groupOut `json:"groups,omitempty"`
	Note      string     `json:"note,omitempty"`
	Untrusted Untrusted  `json:"untrusted"`
}

type itemOptionsOut struct {
	Store     string    `json:"store"`
	Dishes    []dishOut `json:"dishes"`
	NotFound  []string  `json:"not_found,omitempty"`
	Malformed []string  `json:"malformed,omitempty"`
}

const (
	hasNoOptions   = "This item has no options."
	optionsNotRead = "The options of this dish could not be read, so it cannot be added."
)

func registerOptions(r *registry) {
	readTool(r, "item_options",
		"Read the choices on up to 5 dishes of one store: price and each group in menu order, with how many picks it needs and allows, "+
			"how often one option may be taken, how many picks are free, the option ids that bring it up when it applies only then, "+
			"the standard option where there is one, and each option's id, name and what it adds (a deposit is included in that). "+
			"Use it before adding an item with needs_options.",
		itemOptions)
}

func itemOptions(ctx context.Context, c *Call, in itemOptionsIn) (any, string, error) {
	if err := wolt.CheckSlug(in.Store); err != nil {
		return nil, "", err
	}
	if len(in.ItemIDs) == 0 || len(in.ItemIDs) > maxDishes {
		return nil, "", refuse("Give between 1 and %d item ids.", maxDishes)
	}
	out := itemOptionsOut{Store: in.Store, Dishes: []dishOut{}}
	var ids []string
	for _, id := range in.ItemIDs {
		if wolt.CheckID(id) != nil {
			out.Malformed = append(out.Malformed, shortened(id))
		} else if !slices.Contains(ids, id) { // an id asked twice is unreadable if its copies differ
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return out, "None of those is an item id; search again.", nil
	}
	addr, err := address(ctx, c)
	if err != nil {
		return nil, "", err
	}
	err = c.Session(ctx, func(ctx context.Context, tok string) error {
		out.Dishes, out.NotFound = []dishOut{}, nil
		cur, err := currency(ctx, c, tok, in.Store, addr)
		if err != nil {
			return err
		}
		items, err := c.d.Wolt.ItemsByID(ctx, tok, in.Store, cur, ids)
		if err != nil {
			return err
		}
		for _, it := range items {
			d, err := dishView(it)
			if err != nil {
				return err
			}
			out.Dishes = append(out.Dishes, d)
		}
		for _, id := range ids {
			if !slices.ContainsFunc(items, func(it wolt.Item) bool { return it.ID == id }) {
				out.NotFound = append(out.NotFound, id)
			}
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return out, fmt.Sprintf("Options of %d item(s), groups in menu order; the names are in the untrusted parts.", len(out.Dishes)), nil
}

func dishView(it wolt.Item) (dishOut, error) {
	price, err := money(it.Price)
	if err != nil {
		return dishOut{}, err
	}
	d := dishOut{ID: it.ID, Price: price, InStock: it.InStock, Untrusted: Untrusted{Name: shortened(it.Name)}}
	switch {
	case it.OptionsUnreadable || it.NeedsOptions && len(it.Groups) == 0:
		d.Note = optionsNotRead
		return d, nil
	case len(it.Groups) == 0:
		d.Note = hasNoOptions
		return d, nil
	}
	for _, g := range it.Groups {
		gv := groupOut{Group: g.ID, Needs: g.Min, Allows: g.Max, MostOfOne: g.MaxEach, FreePicks: g.Free,
			OnlyWith: g.Requires, Standard: g.Standard, Options: []optionOut{}, Untrusted: Untrusted{Name: shortened(g.Name)}}
		for _, o := range g.Options {
			ov := optionOut{Option: o.ID, Untrusted: Untrusted{Name: shortened(o.Name)}}
			if ov.Adds, err = money(o.Price); err != nil {
				return dishOut{}, err
			}
			if o.Deposit > 0 {
				dep, err := money(wolt.Money{Amount: o.Deposit, Currency: o.Price.Currency})
				if err != nil {
					return dishOut{}, err
				}
				ov.Deposit = &dep
			}
			gv.Options = append(gv.Options, ov)
		}
		d.Groups = append(d.Groups, gv)
	}
	return d, nil
}

type chosenPick struct {
	Option    string     `json:"option"`
	Count     int        `json:"count"`
	Price     *Money     `json:"price,omitempty"` // what one adds, before the group's free picks; in a past order, what one added there
	Note      string     `json:"note,omitempty"`
	Untrusted *Untrusted `json:"untrusted,omitempty"`
}

type chosenGroup struct {
	Group     string       `json:"group"`
	FreePicks int          `json:"free_picks,omitempty"`
	Picks     []chosenPick `json:"picks"`
	Untrusted *Untrusted   `json:"untrusted,omitempty"`
}

const (
	notListed   = "no longer listed"
	nameNotRead = "name not read"
)

// chosenView is a basket line's options, named from the item as the store has it today. item is nil when it was
// not read; no option is ever left out.
func chosenView(chosen wolt.Choices, item *wolt.Item) []chosenGroup {
	var out []chosenGroup
	for _, c := range chosen {
		gv := chosenGroup{Group: shortened(c.ID)}
		var group *wolt.OptionGroup
		if item != nil {
			if i := slices.IndexFunc(item.Groups, func(g wolt.OptionGroup) bool { return g.ID == c.ID }); i >= 0 {
				group = &item.Groups[i]
				gv.FreePicks, gv.Untrusted = group.Free, &Untrusted{Name: shortened(group.Name)}
			}
		}
		for _, p := range c.Picks {
			pv := chosenPick{Option: shortened(p.ID), Count: p.Count, Note: notListed}
			if item == nil || item.OptionsUnreadable {
				pv.Note = nameNotRead
			} else if group != nil {
				if i := slices.IndexFunc(group.Options, func(o wolt.DishOption) bool { return o.ID == p.ID }); i >= 0 {
					o := group.Options[i]
					pv.Note, pv.Untrusted = "", &Untrusted{Name: shortened(o.Name)}
					// An unknown currency leaves the amount out, as everywhere in the basket view.
					if m, err := money(o.Price); err == nil {
						pv.Price = &m
					}
				}
			}
			gv.Picks = append(gv.Picks, pv)
		}
		out = append(out, gv)
	}
	return out
}
