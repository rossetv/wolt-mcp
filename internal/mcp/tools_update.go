package mcp

import (
	"context"

	"github.com/rossetv/wolt-mcp/internal/shop"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// maxUpdateLines bounds one request, so one call cannot become a flood of work at Wolt.
const maxUpdateLines = 50

// UpdateLine is one change: set Quantity, or for an item sold by weight, Grams. Quantity 0 removes the line.
type UpdateLine struct {
	ItemID   string `json:"item_id" jsonschema:"the item id from a search of this store"`
	Quantity *int   `json:"quantity,omitempty" jsonschema:"how many to have in the basket; 0 removes the line"`
	Grams    int    `json:"grams,omitempty" jsonschema:"for items sold by weight: the weight to have in the basket, in grams"`
}

// UpdateIn is the input of update_basket.
type UpdateIn struct {
	Store string       `json:"store" jsonschema:"the store's slug, exactly as search_stores gave it"`
	Lines []UpdateLine `json:"lines" jsonschema:"the changes; lines not named stay as they are"`
}

type lineResult struct {
	ItemID string `json:"item_id"`
	Result string `json:"result"`
}

type basketLine struct {
	ItemID    string    `json:"item_id"`
	Count     int       `json:"count"`
	Grams     int       `json:"grams,omitempty"`
	Price     Money     `json:"price"`
	Available bool      `json:"available"`
	Untrusted Untrusted `json:"untrusted"`
}

type billRow struct {
	Label  string `json:"label"`
	Amount Money  `json:"amount"`
}

type billView struct {
	// Priced is false when Wolt would not give the fees: the app shows them.
	Priced  bool      `json:"priced"`
	Rows    []billRow `json:"rows,omitempty"`
	Total   *Money    `json:"total,omitempty"`
	Minimum *Money    `json:"minimum_order,omitempty"`
	Short   *Money    `json:"short_of_minimum,omitempty"`
}

type updateOut struct {
	Store    string       `json:"store"`
	Results  []lineResult `json:"results"`
	Lines    []basketLine `json:"basket"`
	Subtotal Money        `json:"subtotal"`
	Bill     billView     `json:"bill"`
}

var resultWords = map[shop.Result]string{
	shop.Added:        "added",
	shop.Updated:      "updated",
	shop.Removed:      "removed",
	shop.Unavailable:  "unavailable",
	shop.Capped:       "capped at the maximum",
	shop.NotFound:     "not found",
	shop.NeedsOptions: "needs options (add it in the Wolt app)",
	shop.Invalid:      "invalid amount",
}

func registerUpdate(r *registry) {
	writeTool(r, "update_basket",
		"Set lines in the person's basket at one store: give each item's quantity (0 removes it) or, for items sold by weight, grams. "+
			"Lines not named stay. Prices come only from Wolt. The answer says what happened to each line and shows the basket with Wolt's bill. "+
			"It changes the basket only; the person reviews and pays in the Wolt app.",
		false, updateBasket)
}

func updateBasket(ctx context.Context, c *Call, in UpdateIn) (any, string, error) {
	if len(in.Lines) == 0 {
		return nil, "", refuse("Say which items to change.")
	}
	if len(in.Lines) > maxUpdateLines {
		return nil, "", refuse("That is too many lines at once; send at most %d.", maxUpdateLines)
	}
	d := c.Deps()
	choices, err := d.Accounts.Addresses(ctx, c.ID)
	if err != nil {
		return nil, "", err
	}
	addr, ok := pickAddress(choices.Addresses, choices.ChosenID)
	if !ok {
		return nil, "", refuse("There is no delivery address on the Wolt account yet. Add one in the Wolt app.")
	}

	// A line that cannot be sent as it is stays out of the request and is reported as an invalid amount.
	var req []shop.Line
	asked := make([]shop.Outcome, len(in.Lines))
	sent := make([]int, 0, len(in.Lines))
	for i, l := range in.Lines {
		asked[i] = shop.Outcome{ItemID: l.ItemID, Result: shop.Invalid}
		if l.Quantity == nil && l.Grams == 0 || l.Quantity != nil && l.Grams != 0 {
			continue
		}
		q := 0
		if l.Quantity != nil {
			q = *l.Quantity
		}
		req = append(req, shop.Line{ItemID: l.ItemID, Quantity: q, Grams: l.Grams})
		sent = append(sent, i)
	}

	var bill shop.Bill
	var outcomes []shop.Outcome
	err = c.Session(ctx, func(ctx context.Context, tok string) error {
		info, err := d.Wolt.VenueDynamic(ctx, tok, in.Store, addr.Lat, addr.Lon)
		if err != nil {
			return err
		}
		v := shop.Venue{ID: info.ID, Slug: in.Store, Currency: info.Currency}
		basket, outs, err := d.Shop.Update(ctx, tok, c.ID, v, req)
		if err != nil {
			return err
		}
		outcomes = outs
		if basket.Currency == "" {
			basket.Currency = info.Currency
		}
		bill = shop.Bill{Basket: basket}
		if b, err := d.Shop.Quote(ctx, tok, basket, addr); err == nil {
			bill = b
		} else if ctx.Err() != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	for i, o := range outcomes {
		if i < len(sent) {
			asked[sent[i]] = o
		}
	}
	return updateAnswer(in.Store, asked, bill)
}

func pickAddress(all []wolt.Address, chosen string) (wolt.Address, bool) {
	for _, a := range all {
		if a.ID == chosen {
			return a, true
		}
	}
	if len(all) > 0 {
		return all[0], true
	}
	return wolt.Address{}, false
}

func updateAnswer(store string, asked []shop.Outcome, b shop.Bill) (any, string, error) {
	out := updateOut{Store: store, Lines: []basketLine{}, Results: make([]lineResult, len(asked))}
	said := "Basket at " + store + "."
	for i, o := range asked {
		w := resultWords[o.Result]
		out.Results[i] = lineResult{ItemID: o.ItemID, Result: w}
		said += " " + shortened(o.ItemID) + ": " + w + "."
	}
	cur := b.Basket.Currency
	for _, l := range b.Basket.Items {
		p, err := money(wolt.Money{Amount: l.Price, Currency: cur})
		if err != nil {
			return nil, "", err
		}
		bl := basketLine{ItemID: l.ID, Count: l.Count, Price: p, Available: l.Available, Untrusted: Untrusted{Name: shortened(l.Name)}}
		if l.Weighted != nil {
			bl.Grams = l.Weighted.PurchasedGrams
		}
		out.Lines = append(out.Lines, bl)
	}
	sub, err := money(b.Subtotal)
	if err != nil {
		return nil, "", err
	}
	out.Subtotal = sub
	out.Bill.Priced = b.Priced
	if b.Priced {
		for _, r := range b.Checkout.Rows {
			a, err := money(r.Amount)
			if err != nil {
				return nil, "", err
			}
			out.Bill.Rows = append(out.Bill.Rows, billRow{Label: shortened(r.Label), Amount: a})
		}
		t, err := money(b.Checkout.Total)
		if err != nil {
			return nil, "", err
		}
		out.Bill.Total = &t
		said += " Total " + t.String() + "."
	} else {
		said += " Wolt would not give the fees just now; the Wolt app shows them."
	}
	if b.MinKnown {
		m, err := money(b.Minimum)
		if err != nil {
			return nil, "", err
		}
		s, err := money(b.Short)
		if err != nil {
			return nil, "", err
		}
		out.Bill.Minimum, out.Bill.Short = &m, &s
	}
	return out, said, nil
}
