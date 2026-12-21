package order

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/rossetv/wolt-mcp/internal/accounts"
	"github.com/rossetv/wolt-mcp/internal/shop"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// Refusal is a reason an order is not prepared. The person finishes it in the Wolt app.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string {
	return "not prepared: " + r.Reason + ". Finish this order in the Wolt app."
}

func refuse(format string, a ...any) error { return &Refusal{Reason: fmt.Sprintf(format, a...)} }

// Accounts is what Prepare needs of the account store.
type Accounts interface {
	WithSession(ctx context.Context, id string, fn func(ctx context.Context, token string) error) error
	Settings(ctx context.Context, id string) (accounts.Settings, error)
}

// Wolt is what Prepare reads from Wolt; *wolt.Client gives all of it.
type Wolt interface {
	Baskets(ctx context.Context, tok string) ([]wolt.Basket, error)
	DeliveryInfo(ctx context.Context, tok string) ([]wolt.Address, error)
	VenueDynamic(ctx context.Context, tok, slug string, lat, lon float64) (wolt.VenueInfo, error)
	PaymentMethods(ctx context.Context, tok, venueID, country string) ([]wolt.Card, error)
}

// Pricer prices a basket for an address; shop.Quote over the Wolt client does.
type Pricer interface {
	Quote(ctx context.Context, tok string, b wolt.Basket, addr wolt.Address) (shop.Bill, error)
}

// Preparer makes quotes.
type Preparer struct {
	Accounts Accounts
	Wolt     Wolt
	Shop     Pricer
	Quotes   *Quotes
}

// Prepare prices the person's basket at the store and, when the order can be placed safely, keeps
// a quote under a new single-use code. Otherwise it returns a *Refusal.
func (p *Preparer) Prepare(ctx context.Context, account string, v shop.Venue) (Quote, error) {
	set, err := p.Accounts.Settings(ctx, account)
	if err != nil {
		return Quote{}, err
	}
	if !set.Ordering {
		return Quote{}, refuse("ordering is turned off for this person")
	}
	if set.Limit == nil || set.Limit.Amount <= 0 {
		return Quote{}, refuse("no spending limit is set")
	}

	var q Quote
	err = p.Accounts.WithSession(ctx, account, func(ctx context.Context, tok string) error {
		var err error
		q, err = p.build(ctx, tok, account, v, set)
		return err
	})
	if err != nil {
		return Quote{}, err
	}
	return p.Quotes.Add(q)
}

func (p *Preparer) build(ctx context.Context, tok, account string, v shop.Venue, set accounts.Settings) (Quote, error) {
	baskets, err := p.Wolt.Baskets(ctx, tok)
	if err != nil {
		return Quote{}, err
	}
	b, ok := shop.FindBasket(baskets, v.ID)
	if !ok || len(b.Items) == 0 {
		return Quote{}, refuse("there is no basket at this store")
	}
	for _, l := range b.Items {
		if !l.Available {
			return Quote{}, refuse("%q is not available", l.Name)
		}
	}

	addrs, err := p.Wolt.DeliveryInfo(ctx, tok)
	if err != nil {
		return Quote{}, err
	}
	addr, ok := findAddress(addrs, set.AddressID)
	if !ok {
		return Quote{}, refuse("no delivery address is chosen, or it is no longer saved")
	}
	cards, err := p.Wolt.PaymentMethods(ctx, tok, b.VenueID, b.Country)
	if err != nil {
		return Quote{}, err
	}
	card, ok := pickCard(cards, set.CardID)
	if !ok {
		return Quote{}, refuse("no usable saved card")
	}

	info, err := p.Wolt.VenueDynamic(ctx, tok, b.Slug, addr.Lat, addr.Lon)
	if err != nil {
		return Quote{}, err
	}
	if !info.Open {
		return Quote{}, refuse("the store is closed")
	}

	bill, err := p.Shop.Quote(ctx, tok, b, addr)
	if err != nil {
		return Quote{}, err
	}
	if !bill.Priced {
		return Quote{}, refuse("Wolt did not give a bill for this basket")
	}
	if bill.MinKnown && bill.Short.Amount > 0 {
		return Quote{}, refuse("the basket is below the store's minimum order")
	}
	co := bill.Checkout
	switch {
	case co.PurchasingDisabled:
		return Quote{}, refuse("Wolt will not take this order now")
	case co.ScheduledOnly:
		return Quote{}, refuse("the order needs a scheduled delivery")
	case co.CreditsApplied || co.Payable.Amount != co.Total.Amount:
		return Quote{}, refuse("the order would use Wolt credits or a promo")
	case co.ContinueDisabled:
		return Quote{}, refuse("Wolt asks for something more before this order can be placed")
	}
	for _, part := range co.Parts {
		if part.Type != "" && part.Type != "card" {
			return Quote{}, refuse("the order would be paid another way than by card")
		}
	}
	if err := withinLimit(co.Total, *set.Limit); err != nil {
		return Quote{}, err
	}

	var acks []string
	for _, t := range co.Toasts {
		if s := strings.TrimSpace(t.Text); s != "" {
			acks = append(acks, s)
		}
	}
	expected := info.EstimateLabel
	if expected == "" && info.EstimateMinutes > 0 {
		expected = fmt.Sprintf("about %d minutes", info.EstimateMinutes)
	}
	return Quote{
		Account: account, StoreID: v.ID, Bill: bill, Total: co.Total,
		Card: card, CardLabel: card.Label(), Address: addr, AddressName: addr.Name,
		Expected: expected, Acknowledgments: acks,
		Fingerprint: Fingerprint(bill, card.ID, addr.ID),
	}, nil
}

func withinLimit(total, limit wolt.Money) error {
	if total.Currency != limit.Currency {
		return refuse("the limit is in %s but the order is in %s", limit.Currency, total.Currency)
	}
	if total.Amount > limit.Amount {
		return refuse("the total is above the spending limit")
	}
	return nil
}

func findAddress(addrs []wolt.Address, id string) (wolt.Address, bool) {
	for _, a := range addrs {
		if id != "" && a.ID == id {
			return a, true
		}
	}
	return wolt.Address{}, false
}

// pickCard is the chosen card, or Wolt's default when none is chosen. It must be enabled.
func pickCard(cards []wolt.Card, id string) (wolt.Card, bool) {
	for _, c := range cards {
		if c.Enabled && ((id != "" && c.ID == id) || (id == "" && c.Default)) {
			return c, true
		}
	}
	return wolt.Card{}, false
}

// IsRefusal reports whether err is a refusal and gives it.
func IsRefusal(err error) (*Refusal, bool) {
	var r *Refusal
	ok := errors.As(err, &r)
	return r, ok
}
