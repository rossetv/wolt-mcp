package shop

import (
	"context"
	"errors"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// Venue names a store: its id, slug and currency, as the search gives them.
type Venue struct {
	ID       string
	Slug     string
	Currency string
}

// written is what a written request came to: the outcome of each of its lines, and whether it emptied the basket.
type written struct {
	outcome Outcome
	emptied bool
}

var errNoVenue = errors.New("shop: the store needs an id, a slug and a currency")

// ErrNotReadBack means lines were written but Wolt's next read did not list the basket.
var ErrNotReadBack = errors.New("shop: the basket could not be read back")

// FindBasket returns the basket at the venue, if there is one.
func FindBasket(baskets []wolt.Basket, venueID string) (wolt.Basket, bool) {
	for _, b := range baskets {
		if b.VenueID == venueID {
			return b, true
		}
	}
	return wolt.Basket{}, false
}

// Update sets the requested lines in the person's basket at the venue and returns the basket as
// Wolt then holds it, with one outcome per request. It reads, merges, writes and re-reads under
// the lock of (account, venue), so two changes at once keep each other's lines. When nothing
// changed, nothing is written. Without a basket yet, the returned one is empty but for its venue.
// An error that comes with outcomes means those changes are, or may be, already saved.
//
// Once written, req is marked, and Update with the same slice again only reads the basket: a caller that retries
// must pass that slice, as applying it twice could change other lines.
func Update(ctx context.Context, c *wolt.Client, tok, account string, v Venue, req []Line) (wolt.Basket, []Outcome, error) {
	if v.ID == "" || v.Slug == "" || v.Currency == "" {
		return wolt.Basket{}, nil, errNoVenue
	}
	unlock := Lock(account, v.ID)
	defer unlock()

	baskets, err := c.Baskets(ctx, tok)
	if err != nil {
		return wolt.Basket{}, nil, err
	}
	cur, _ := FindBasket(baskets, v.ID)

	if len(req) > 0 && req[0].written != nil {
		return afterWrite(baskets, cur, v, req)
	}

	named := map[string]bool{}
	var ids []string
	seen := map[string]bool{}
	read := func(id string) {
		if !seen[id] && wolt.CheckID(id) == nil {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, r := range req {
		removes := r.Quantity == 0 && r.Grams == 0 && !r.KeepQuantity
		switch {
		case removes:
		case r.LineID != "":
			named[r.LineID] = true
		default:
			read(r.ItemID)
		}
	}
	for _, l := range cur.Items {
		if named[LineID(l.ID, l.Options)] {
			read(l.ID)
		}
	}
	// Every other line with options is written with today's option prices, when its item can be read.
	needed := len(ids)
	for _, l := range cur.Items {
		if hasOptions(l.WriteLine()) {
			read(l.ID)
		}
	}
	items := map[string]wolt.Item{}
	found, err := c.ItemsByID(ctx, tok, v.Slug, v.Currency, ids)
	if err != nil && needed < len(ids) && !fatal(ctx, err) {
		// Without those the request asks about, it can still be done: the other lines are resent as read.
		found, err = c.ItemsByID(ctx, tok, v.Slug, v.Currency, ids[:needed])
	}
	if err != nil {
		return wolt.Basket{}, nil, err
	}
	for _, it := range found {
		items[it.ID] = it
	}

	lines, outcomes := Merge(cur.Items, items, req)
	changed := false
	for _, o := range outcomes {
		changed = changed || o.Result.Changed()
	}
	if !changed {
		return orEmpty(cur, v), outcomes, nil
	}
	mark := func() {
		for i := range req {
			req[i].written = &written{outcomes[i], len(lines) == 0}
		}
	}
	if err := c.WriteBasket(ctx, tok, v.ID, v.Currency, lines); err != nil {
		var unclear *wolt.TransientError
		if errors.As(err, &unclear) || ctx.Err() != nil {
			mark()
			return wolt.Basket{}, outcomes, err
		}
		return wolt.Basket{}, nil, err
	}
	mark()
	baskets, err = c.Baskets(ctx, tok)
	if err != nil {
		return wolt.Basket{}, outcomes, err
	}
	return afterWrite(baskets, cur, v, req)
}

// afterWrite is the answer to a written request, from the baskets as Wolt then lists them.
func afterWrite(baskets []wolt.Basket, before wolt.Basket, v Venue, req []Line) (wolt.Basket, []Outcome, error) {
	outcomes := make([]Outcome, len(req))
	for i, r := range req {
		outcomes[i] = r.written.outcome
	}
	after, ok := FindBasket(baskets, v.ID)
	if !ok {
		// Wolt drops an emptied basket; the store's name and link are known from before.
		before.ID, before.Total, before.Items = "", "", nil
		after = before
		if !req[0].written.emptied {
			return orEmpty(after, v), outcomes, ErrNotReadBack
		}
	}
	return orEmpty(after, v), outcomes, nil
}

func orEmpty(b wolt.Basket, v Venue) wolt.Basket {
	if b.VenueID == "" {
		return wolt.Basket{VenueID: v.ID, Slug: v.Slug, Currency: v.Currency}
	}
	return b
}
