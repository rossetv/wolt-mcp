package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/rossetv/wolt-mcp/internal/shop"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// maxUpdateLines bounds one request, so one call cannot become a flood of work at Wolt.
const maxUpdateLines = 50

// UpdateLine is one change, to an item or to a basket line: set Quantity, or for an item sold by weight, Grams; one
// sold by weight but by the piece takes either. Quantity 0 removes.
type UpdateLine struct {
	ItemID   string `json:"item_id,omitempty" jsonschema:"the item id from a search of this store; not with line"`
	Line     string `json:"line,omitempty" jsonschema:"the line id of a line already in the basket; not with item_id"`
	Quantity *int   `json:"quantity,omitempty" jsonschema:"how many to have in the basket; 0 removes; a line keeps its own when left out"`
	Grams    int    `json:"grams,omitempty" jsonschema:"for items sold by weight: the weight to have in the basket, in grams, a multiple of the item's grams_per_step"`
	// Left out and empty differ: empty says none wanted.
	Options []UpdateGroup `json:"options,omitempty" jsonschema:"all the chosen options of the dish, group by group; [] for none wanted; leave out to say nothing of them"`
}

// UpdateGroup is the picks made in one group of a dish.
type UpdateGroup struct {
	Group string       `json:"group" jsonschema:"the group id from item_options"`
	Picks []UpdatePick `json:"picks"`
}

// UpdatePick is one option taken.
type UpdatePick struct {
	Option string `json:"option" jsonschema:"the option id from item_options"`
	Count  *int   `json:"count,omitempty" jsonschema:"how many times it is taken, 1 when left out"`
}

func (l UpdateLine) choices() *wolt.Choices {
	if l.Options == nil {
		return nil
	}
	c := wolt.Choices{}
	for _, g := range l.Options {
		cg := wolt.ChosenGroup{ID: g.Group}
		for _, p := range g.Picks {
			n := 1
			if p.Count != nil {
				n = *p.Count
			}
			cg.Picks = append(cg.Picks, wolt.Pick{ID: p.Option, Count: n})
		}
		c = append(c, cg)
	}
	return &c
}

// UpdateIn is the input of update_basket.
type UpdateIn struct {
	Store string       `json:"store" jsonschema:"the store's slug, exactly as find_stores gave it in its store field"`
	Lines []UpdateLine `json:"lines" jsonschema:"the changes; lines not named stay as they are"`
}

type lineResult struct {
	ItemID string `json:"item_id,omitempty"`
	Line   string `json:"line,omitempty"`
	Result string `json:"result"`
	// Lines are the other lines of the dish this one was added beside, or those to choose from.
	Lines     []string      `json:"lines,omitempty"`
	Group     string        `json:"group,omitempty"`
	Option    string        `json:"option,omitempty"`
	OldPrice  *Money        `json:"old_price,omitempty"`
	NewPrice  *Money        `json:"new_price,omitempty"`
	Untrusted *problemNames `json:"untrusted,omitempty"`
}

type problemNames struct {
	Group  string `json:"group,omitempty"`
	Option string `json:"option,omitempty"`
}

type updateOut struct {
	Store   string       `json:"store"`
	Results []lineResult `json:"results"`
	Basket  basketView   `json:"basket"`
}

var resultWords = map[shop.Result]string{
	shop.Added:          "added",
	shop.Updated:        "updated",
	shop.Removed:        "removed",
	shop.Unavailable:    "unavailable",
	shop.Capped:         "capped at the maximum",
	shop.NotFound:       "not found",
	shop.NeedsOptions:   "needs options: read them with item_options, ask the person unless they have already answered that question, said the usual or asked for the same as in a past order whose options order_history shows, then send options (an empty list for none)",
	shop.NeedsGrams:     "this item is sold by weight; give grams",
	shop.Invalid:        "invalid amount",
	shop.HasOptions:     "not changed, the basket has this item with chosen options: change that line by its line id",
	shop.UnreadableLine: "not changed, the chosen options of this line cannot be read: it can only be removed, or changed in the Wolt app",
	shop.NoSuchLine:     "no such line: look at the basket again with view_baskets",
	shop.SeveralLines:   "not changed, several lines fit: name one by its line id",
	oneName:             "give either item_id or line, not both",
}

// oneName is for a request line that names both an item and a line, or neither.
const oneName shop.Result = "one_name"

var problemWords = map[shop.ProblemKind]string{
	shop.BadChoices:     "the options sent are not usable: each needs a group id, an option id and a count of 0 or more",
	shop.ItemUnreadable: "the options of this dish could not be read, so it cannot be added or changed now",
	shop.UnknownGroup:   "the dish has no such group",
	shop.UnknownOption:  "the group has no such option",
	shop.NotApplicable:  "this group does not apply with the other choices; leave it out",
	shop.TooFew:         "the group needs more picks",
	shop.TooMany:        "the group has too many picks",
	shop.TooOften:       "the option is taken more often than the group allows",
	shop.MixedFreePicks: "which of these picks the store gives free cannot be known, so neither can the price: " +
		"pick options of one price, or add this dish in the Wolt app",
	shop.ByWeight: "the price of an item sold by weight with options cannot be known: add it in the Wolt app",
	shop.JoinOverLimit: "this dish is already in the basket with the same choices, and as one line the two would pass " +
		"the limit of %d; the lines in the basket stay as they were",
}

func registerUpdate(r *registry) {
	writeTool(r, "update_basket",
		"Set lines in the person's basket at one store. Each names an item_id or a basket line (line), never both. "+
			"By item_id: give its quantity (0 removes it) or, for items sold by weight, grams; an item with sold_by_piece takes a quantity of pieces. "+
			"An item with needs_options takes options too: read them with item_options and ask the person first, unless they have already answered that question or said to take the usual; [] is none wanted. "+
			"Only when they ask for the same as in a past order, send the options order_history shows instead of asking, and say which you sent. "+
			"The same options again set that line's quantity, others add a line. "+
			"By line: change its quantity or its options (the full new set); without a quantity it keeps its own, and the line alone takes today's price. "+
			"Lines not named stay. Prices come only from Wolt. The answer says what happened to each line and shows the basket with Wolt's bill; "+
			"tell the person when a line has price_changed. "+
			"It changes the basket only; the person reviews and pays in the Wolt app.",
		true, updateBasket)
}

func updateBasket(ctx context.Context, c *Call, in UpdateIn) (any, string, error) {
	if len(in.Lines) == 0 {
		return nil, "", refuse("Say which items to change.")
	}
	if len(in.Lines) > maxUpdateLines {
		return nil, "", refuse("That is too many lines at once; send at most %d.", maxUpdateLines)
	}
	d := c.Deps()
	addr, ok, err := deliveryAddress(ctx, c)
	if err != nil {
		return nil, "", atStep("the delivery addresses", err)
	}
	if !ok {
		return nil, "", refuse("There is no delivery address on the Wolt account yet. Add one in the Wolt app.")
	}

	// A line that cannot be sent as it is stays out of the request and is reported as an invalid amount.
	var req []shop.Line
	asked := make([]shop.Outcome, len(in.Lines))
	sent := make([]int, 0, len(in.Lines))
	for i, l := range in.Lines {
		asked[i] = shop.Outcome{ItemID: l.ItemID, LineID: l.Line, Result: shop.Invalid}
		bare := l.Quantity == nil && l.Grams == 0
		refused := l.Line == "" && bare || l.Quantity != nil && l.Grams != 0
		if (l.ItemID == "") == (l.Line == "") {
			asked[i].Result, refused = oneName, true
		}
		// One that names a line still goes on: it says that line was not meant by an entry with an item id.
		if refused && l.Line == "" {
			continue
		}
		q := 0
		if l.Quantity != nil {
			q = *l.Quantity
		}
		req = append(req, shop.Line{ItemID: l.ItemID, LineID: l.Line, Quantity: q, Grams: l.Grams,
			KeepQuantity: l.Line != "" && bare, Options: l.choices(), Refused: refused})
		sent = append(sent, i)
	}

	var bill shop.Bill
	var outcomes []shop.Outcome
	wrote, unread := false, false
	err = c.Session(ctx, func(ctx context.Context, tok string) error {
		info, err := d.Wolt.VenueDynamic(ctx, tok, in.Store, addr.Lat, addr.Lon)
		if err != nil {
			return noSuchStore(atStep("the store page", err))
		}
		// A basket cannot be written without one.
		if info.Currency == "" {
			said := "The currency of this store is not known, so the basket was not changed. Change it in the Wolt app."
			// A retry can get here after the first attempt wrote.
			if wrote {
				said = "The currency of this store is not known. Change the basket in the Wolt app."
			}
			return errors.Join(refuse("%s", said), noCurrency{})
		}
		v := shop.Venue{ID: info.ID, Slug: in.Store, Currency: info.Currency}
		basket, outs, err := d.Shop.Update(ctx, tok, c.ID, v, req)
		// An attempt that stopped before writing gives no outcomes and must not lose the earlier ones.
		if outs != nil {
			outcomes = outs
		}
		wrote = wrote || slices.ContainsFunc(outs, func(o shop.Outcome) bool { return o.Result.Changed() })
		if unread = errors.Is(err, shop.ErrNotReadBack); unread {
			bill = shop.Bill{Basket: basket, Subtotal: wolt.Money{Currency: basket.Currency}}
			return nil
		}
		if err != nil {
			return atStep("the basket change", err)
		}
		if basket.Currency == "" {
			basket.Currency = info.Currency
		}
		// Quote fails only for a refused token or a stopped call; the session refreshes and Update, given the same
		// slice, only reads what it wrote.
		if bill, err = d.Shop.Quote(shop.WithStorePage(ctx, info), tok, basket, addr); err != nil {
			return atStep("the bill", err)
		}
		return nil
	})
	if err != nil {
		if wrote {
			err = maybeSaved(err, d.Site)
		}
		return nil, "", err
	}
	for i, o := range outcomes {
		// A refused entry keeps the words it was refused with.
		if i < len(sent) && !req[i].Refused {
			asked[sent[i]] = o
		}
	}
	logUnpriced(d, bill)
	return updateAnswer(ctx, c, in.Store, asked, bill, unread)
}

// noCurrency gives the log its cause for a store whose currency Wolt does not say.
type noCurrency struct{}

func (noCurrency) Error() string { return "mcp: the store gave no currency" }

func (noCurrency) Cause() string { return "the store gave no currency" }

// maybeSaved adds to a failure after the write that the change may already be in the basket.
func maybeSaved(err error, site string) error {
	return maybeDone(err, site, "The change may already be saved; look with view_baskets before changing anything again.")
}

// maybeDone adds to a failure that what was sent may have taken effect all the same.
func maybeDone(err error, site, may string) error {
	if errors.Is(err, context.DeadlineExceeded) {
		err = errTimeout
	}
	return errors.Join(refuse("%s %s", problemText(err, site), may), err)
}

func updateAnswer(ctx context.Context, c *Call, store string, asked []shop.Outcome, b shop.Bill, unread bool) (any, string, error) {
	view, err := renderBill(c.Deps().Language, b)
	if err != nil {
		return nil, "", err
	}
	if unread {
		// No lines and no amounts would read as an empty basket, which invites sending the change again.
		view.Subtotal = Money{}
		view.Message = "The change was sent, but the basket could not be read back. Look with view_baskets before changing it again."
	}
	marked := []basketView{view}
	warning := markUnclear(ctx, c, marked)
	warning += markHeld(ctx, c, marked)
	view = marked[0]
	out := updateOut{Store: store, Results: make([]lineResult, len(asked)), Basket: view}
	said := "Basket at " + store + "."
	for i, o := range asked {
		r := lineResultOf(o, b.Basket.Currency)
		out.Results[i] = r
		name := r.ItemID
		if r.Line != "" {
			name = strings.TrimSpace(name + " line " + r.Line)
		}
		said += " " + name + ": " + r.Result + "."
	}
	if view.Total != nil {
		said += " Total " + view.Total.String() + "."
	}
	if view.Message != "" {
		said += " " + view.Message
	}
	return out, said + warning, nil
}

// lineResultOf words one outcome. The ids of a request are the caller's text, and the names are Wolt's.
func lineResultOf(o shop.Outcome, currency string) lineResult {
	r := lineResult{ItemID: shortened(o.ItemID), Line: shortened(o.LineID), Result: resultWords[o.Result], Lines: o.LineIDs}
	switch o.Result {
	case shop.BetweenSteps:
		r.Result = fmt.Sprintf("not changed: it is sold in steps of %d g; give a multiple of that in grams", o.GramsPerStep)
	case shop.SeveralLines:
		r.Result += " (" + strings.Join(o.LineIDs, ", ") + ")"
	case shop.Added, shop.Capped:
		if len(o.LineIDs) > 0 {
			r.Result += ", beside other lines of the same dish (" + strings.Join(o.LineIDs, ", ") + ")"
		}
	}
	if p := o.Problem; p != nil {
		r.Result = "not changed: " + problemWords[p.Kind]
		if p.Limit > 0 {
			r.Result = fmt.Sprintf(r.Result, p.Limit)
		}
		r.Group, r.Option = shortened(p.Group), shortened(p.Option)
		// Ids only: the names are the store's text, and an option that is gone has none.
		if r.Group != "" {
			at := "group " + r.Group
			if r.Option != "" {
				at += ", option " + r.Option
			}
			r.Result += " (" + at + ")"
		}
		if p.GroupName != "" || p.OptionName != "" {
			r.Untrusted = &problemNames{Group: shortened(p.GroupName), Option: shortened(p.OptionName)}
		}
	}
	if o.OldPrice == 0 || o.OldPrice == o.NewPrice {
		return r
	}
	old, err := money(wolt.Money{Amount: o.OldPrice, Currency: currency})
	now, errNow := money(wolt.Money{Amount: o.NewPrice, Currency: currency})
	if err == nil && errNow == nil {
		r.OldPrice, r.NewPrice = &old, &now
		what := "the line's price"
		if o.PerDish {
			what = "one of this dish"
		}
		r.Result += "; " + what + " was " + old.String() + " and is now " + now.String()
	}
	return r
}
