package mcp

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/wolt-mcp/internal/accounts"
	"github.com/rossetv/wolt-mcp/internal/devwolt"
	"github.com/rossetv/wolt-mcp/internal/shop"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

const (
	updStore = "northside-market"
	updMilk  = "8d3adf81d8bd50a1bfaf646f"
	updRye   = "5e7d0e5b5d71701d3c17a4ee"
	updApple = "975728d07beab410c9a8a69b"
	updJuice = "38c97565b7f874e87725a726"
	updSalad = "8d1a791cf21e2e59e70053d3"
)

// updAccounts gives a real dev token and one address; err makes every call refuse.
type updAccounts struct {
	accountsFake
	tok   string
	twice bool // run the callback a second time, as a session does after Wolt refuses the token
}

func (a *updAccounts) WithSession(ctx context.Context, _ string, fn func(context.Context, string) error) error {
	if a.err != nil {
		return a.err
	}
	if a.twice {
		if err := fn(ctx, a.tok); err != nil {
			return err
		}
	}
	return fn(ctx, a.tok)
}

func (a *updAccounts) Addresses(context.Context, string) (accounts.AddressChoices, error) {
	if a.err != nil {
		return accounts.AddressChoices{}, a.err
	}
	return accounts.AddressChoices{Addresses: []wolt.Address{{ID: "927c76a4ada7c8ed0fa75d89", Lat: 60.17, Lon: 24.94}}}, nil
}

type realShop struct{ c *wolt.Client }

func (s realShop) Update(ctx context.Context, tok, acct string, v shop.Venue, req []shop.Line) (wolt.Basket, []shop.Outcome, error) {
	return shop.Update(ctx, s.c, tok, acct, v, req)
}

func (s realShop) Quote(ctx context.Context, tok string, b wolt.Basket, a wolt.Address) (shop.Bill, error) {
	return shop.Quote(ctx, s.c, tok, b, a)
}

func updEnv(t *testing.T, acc *updAccounts) *Call {
	t.Helper()
	ts := httptest.NewServer(devwolt.New(devwolt.Options{}))
	t.Cleanup(ts.Close)
	var opts []wolt.Option
	for _, h := range []wolt.Host{wolt.HostRestaurant, wolt.HostConsumer, wolt.HostAuth, wolt.HostPayment} {
		opts = append(opts, wolt.WithBaseURL(h, ts.URL))
	}
	opts = append(opts, wolt.WithLimiter(wolt.NewLimiter(1000, 1000, time.Now)))
	c := wolt.New(opts...)
	tk, err := c.Refresh(t.Context(), devwolt.DevRefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	acc.tok = tk.Access
	d := newDeps(t, acc)
	d.Wolt, d.Shop = c, realShop{c}
	return &Call{ID: "acct", d: d}
}

func qty(n int) *int { return &n }

func runUpdate(t *testing.T, c *Call, lines ...UpdateLine) updateOut {
	t.Helper()
	out, said, err := updateBasket(t.Context(), c, UpdateIn{Store: updStore, Lines: lines})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if said == "" {
		t.Error("no sentence")
	}
	return out.(updateOut)
}

func words(o updateOut) map[string]string {
	m := map[string]string{}
	for _, r := range o.Results {
		m[r.ItemID] = r.Result
	}
	return m
}

func TestUpdateSaysOneWordForEachLineAndOneBadLineStopsNoOther(t *testing.T) {
	t.Parallel()
	c := updEnv(t, &updAccounts{})
	o := runUpdate(t, c,
		UpdateLine{ItemID: updMilk, Quantity: qty(2)},
		UpdateLine{ItemID: updJuice, Quantity: qty(1)},
		UpdateLine{ItemID: updSalad, Quantity: qty(1)},
		UpdateLine{ItemID: "ffffffffffffffffffffffff", Quantity: qty(1)},
		UpdateLine{ItemID: updRye, Quantity: qty(1), Grams: 100},
		UpdateLine{ItemID: updApple},
	)
	w := words(o)
	want := map[string]string{
		updMilk: "added", updJuice: "unavailable", updSalad: "needs options (add it in the Wolt app)",
		"ffffffffffffffffffffffff": "not found", updRye: "invalid amount", updApple: "invalid amount",
	}
	for id, x := range want {
		if w[id] != x {
			t.Errorf("%s: %q, want %q", id, w[id], x)
		}
	}
	if len(o.Basket.Lines) != 1 || o.Basket.Lines[0].ID != updMilk || o.Basket.Lines[0].Quantity != 2 {
		t.Errorf("basket = %+v, want only the milk", o.Basket.Lines)
	}
}

func TestUpdateSetsUpdatesCapsAndRemovesLines(t *testing.T) {
	t.Parallel()
	c := updEnv(t, &updAccounts{})
	runUpdate(t, c, UpdateLine{ItemID: updMilk, Quantity: qty(2)}, UpdateLine{ItemID: updRye, Quantity: qty(1)})
	o := runUpdate(t, c, UpdateLine{ItemID: updMilk, Quantity: qty(99)}, UpdateLine{ItemID: updRye, Quantity: qty(0)})
	if w := words(o); w[updMilk] != "capped at the maximum" || w[updRye] != "removed" {
		t.Errorf("words = %v", w)
	}
	o = runUpdate(t, c, UpdateLine{ItemID: updMilk, Quantity: qty(3)})
	if w := words(o); w[updMilk] != "updated" {
		t.Errorf("words = %v", w)
	}
}

func TestUpdateRemovingOneLineKeepsTheOthersAndBillsTheRest(t *testing.T) {
	t.Parallel()
	c := updEnv(t, &updAccounts{})
	before := runUpdate(t, c, UpdateLine{ItemID: updMilk, Quantity: qty(2)}, UpdateLine{ItemID: updRye, Quantity: qty(1)})
	after := runUpdate(t, c, UpdateLine{ItemID: updRye, Quantity: qty(0)})
	if len(after.Basket.Lines) != 1 || after.Basket.Lines[0].ID != updMilk || after.Basket.Lines[0].Quantity != 2 {
		t.Fatalf("basket = %+v, want the milk kept", after.Basket.Lines)
	}
	if !after.Basket.Priced || after.Basket.Total == nil || len(after.Basket.Bill) == 0 {
		t.Fatalf("no bill: %+v", after.Basket)
	}
	if before.Basket.Total == nil || before.Basket.Total.Amount == after.Basket.Total.Amount {
		t.Errorf("the bill did not change: %v then %v", before.Basket.Total, after.Basket.Total)
	}
	if after.Basket.Subtotal.Amount != "2.98" {
		t.Errorf("subtotal = %v, want 2.98", after.Basket.Subtotal)
	}
}

func TestUpdateSetsAnItemSoldByWeightInGrams(t *testing.T) {
	t.Parallel()
	c := updEnv(t, &updAccounts{})
	o := runUpdate(t, c, UpdateLine{ItemID: updApple, Grams: 700})
	if words(o)[updApple] != "added" || len(o.Basket.Lines) != 1 || o.Basket.Lines[0].Grams != 700 || o.Basket.Lines[0].Price.Amount != "2.30" {
		t.Errorf("answer = %+v", o)
	}
}

func TestUpdateAnswersALinkRequestWhenTheAccountIsNotLinked(t *testing.T) {
	t.Parallel()
	c := updEnv(t, &updAccounts{accountsFake: accountsFake{err: accounts.ErrNotLinked}})
	_, _, err := updateBasket(t.Context(), c, UpdateIn{Store: updStore, Lines: []UpdateLine{{ItemID: updMilk, Quantity: qty(1)}}})
	if got := problemText(err, site); !strings.Contains(got, site) {
		t.Errorf("answer %q does not name the site", got)
	}
}

func TestUpdateRefusesAnEmptyOrOversizeRequestBeforeTouchingWolt(t *testing.T) {
	t.Parallel()
	c := updEnv(t, &updAccounts{})
	big := make([]UpdateLine, maxUpdateLines+1)
	for i := range big {
		big[i] = UpdateLine{ItemID: updMilk, Quantity: qty(1)}
	}
	for name, lines := range map[string][]UpdateLine{"none": nil, "too many": big} {
		if _, _, err := updateBasket(t.Context(), c, UpdateIn{Store: updStore, Lines: lines}); err == nil {
			t.Errorf("%s: no refusal", name)
		}
	}
	if o := runUpdate(t, c, big[:maxUpdateLines]...); len(o.Basket.Lines) != 1 {
		t.Errorf("a request at the limit gave basket %+v", o.Basket.Lines)
	}
}

// refusedQuote is a shop whose quote is refused, as when the token has just expired.
type refusedQuote struct{ realShop }

func (refusedQuote) Quote(context.Context, string, wolt.Basket, wolt.Address) (shop.Bill, error) {
	return shop.Bill{}, wolt.ErrUnauthorized
}

func TestUpdateReturnsARefusedQuoteInsteadOfAFalseCurrencyRefusal(t *testing.T) {
	t.Parallel()
	c := updEnv(t, &updAccounts{})
	c.d.Shop = refusedQuote{c.d.Shop.(realShop)}
	_, _, err := updateBasket(t.Context(), c, UpdateIn{Store: updStore, Lines: []UpdateLine{{ItemID: updMilk, Quantity: qty(1)}}})
	if !errors.Is(err, wolt.ErrUnauthorized) {
		t.Fatalf("err = %v, want the refused token", err)
	}
}

func TestUpdateRetryStillSaysAddedForALineTheFirstAttemptAdded(t *testing.T) {
	t.Parallel()
	c := updEnv(t, &updAccounts{twice: true})
	o := runUpdate(t, c, UpdateLine{ItemID: updMilk, Quantity: qty(2)})
	if words(o)[updMilk] != "added" || len(o.Basket.Lines) != 1 {
		t.Errorf("words %v lines %d", words(o), len(o.Basket.Lines))
	}
}

func TestUpdateRefusesAQuantityForAnItemSoldByWeightAndAnUnknownStore(t *testing.T) {
	t.Parallel()
	c := updEnv(t, &updAccounts{})
	o := runUpdate(t, c, UpdateLine{ItemID: updApple, Quantity: qty(3)})
	if words(o)[updApple] != "this item is sold by weight; give grams" || len(o.Basket.Lines) != 0 {
		t.Errorf("words %v lines %d", words(o), len(o.Basket.Lines))
	}
	_, _, err := updateBasket(t.Context(), c, UpdateIn{Store: "no-such-store", Lines: []UpdateLine{{ItemID: updMilk, Quantity: qty(1)}}})
	if got := problemText(err, site); !strings.Contains(got, "find_stores") {
		t.Errorf("answer %q", got)
	}
}
