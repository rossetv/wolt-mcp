package shop

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

func TestQuoteSendsADishsOptionPricesBesideItsOwnPriceAndTheLines(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := Update(ctx, e.c, e.tok, "a", venue, []Line{{ItemID: comboID, Quantity: 2, Options: devMeal(sprite)}}); err != nil {
		t.Fatal(err)
	}
	basket := e.basket(t)
	asRead := string(basket.Items[0].Options)
	bill, err := Quote(ctx, e.c, e.tok, basket, home)
	if err != nil || !bill.Priced {
		t.Fatalf("%v %+v", err, bill)
	}
	asked := e.fake.Checkouts()
	got := string(asked[len(asked)-1])
	for _, want := range []string{`"id":"` + sprite + `","count":1,"price":0`, `"base_price":430000`, `"end_amount":860000`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
	// What the order later compares with Wolt's basket stays as Wolt gave it.
	if string(bill.Basket.Items[0].Options) != asRead {
		t.Errorf("basket options = %s", bill.Basket.Items[0].Options)
	}
}

func TestBillRequestNamesAnOptionsDeposit(t *testing.T) {
	t.Parallel()
	bottle := opt("bottle", 390)
	bottle.Deposit = 15
	it := dish("d", 645, group("drink", 0, 1, 1, 0, bottle))
	l := wolt.BasketItem{ID: "d", Count: 1, Price: 1035, Options: []byte(`[{"id":"drink","values":[{"id":"bottle","count":1}]}]`)}
	ci, ok := checkoutItem(l, it)
	want := `{"id":"drink","values":[{"id":"bottle","count":1,"price":390,"deposit":15}]}`
	if !ok || len(ci.Options) != 1 || string(ci.Options[0]) != want || ci.BasePrice != 645 || ci.EndAmount != 1035 {
		t.Errorf("%v %s %+v", ok, ci.Options, ci)
	}
}

func TestQuoteGivesNoBillForAnOptionThatCannotBePricedAndSaysWhich(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := Update(ctx, e.c, e.tok, "a", venue, []Line{{ItemID: comboID, Quantity: 1, Options: devMeal(sprite)}}); err != nil {
		t.Fatal(err)
	}
	asked := len(e.fake.Checkouts())
	e.fake.RemoveOption(sprite)
	bill, err := Quote(ctx, e.c, e.tok, e.basket(t), home)
	if err != nil || bill.Priced || bill.Unlisted || len(bill.UnpricedLines) != 1 || len(e.fake.Checkouts()) != asked {
		t.Fatalf("%v %+v", err, bill)
	}
	u := bill.UnpricedLines[0]
	if u.LineID != idOf(bill.Basket.Items[0]) || u.Check.State != LineInvalid || u.Check.Problem.Kind != UnknownOption || u.Check.Problem.Option != sprite {
		t.Errorf("%+v %+v", u, u.Check.Problem)
	}
}

func TestQuoteBillsTwoLinesOfOneDishWithDifferentChoices(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := Update(ctx, e.c, e.tok, "a", venue, []Line{
		{ItemID: comboID, Quantity: 1, Options: devMeal(sprite)}, {ItemID: comboID, Quantity: 2, Options: devMeal(cola)}}); err != nil {
		t.Fatal(err)
	}
	bill, err := Quote(ctx, e.c, e.tok, e.basket(t), home)
	if err != nil || !bill.Priced {
		t.Fatalf("%v %+v", err, bill)
	}
	asked := e.fake.Checkouts()
	got := string(asked[len(asked)-1])
	for _, want := range []string{`"id":"` + sprite + `","count":1,"price":0`, `"id":"` + cola + `","count":1,"price":0`,
		`"end_amount":430000`, `"end_amount":860000`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
}

// comboByWeight turns the stand-in's combo into an item sold by weight, which it has none of with options.
func comboByWeight(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		body := rec.Body.String()
		if strings.HasSuffix(r.URL.Path, "/assortment/items") {
			body = strings.Replace(body, `"sell_by_weight_config":null`,
				`"sell_by_weight_config":{"grams_per_step":100,"input_type":"weight","price_per_kg":1000}`, 1)
		}
		w.Header().Set("Content-Type", rec.Header().Get("Content-Type"))
		w.WriteHeader(rec.Code)
		_, _ = io.WriteString(w, body)
	})
}

func TestQuoteDoesNotRepriceAWeighedLineThatHasOptions(t *testing.T) {
	t.Parallel()
	e := newEnvVia(t, comboByWeight)
	ctx := context.Background()
	if err := e.c.WriteBasket(ctx, e.tok, northside, "EUR", []wolt.WriteLine{{ID: comboID, Name: "Combo", Count: 1, Price: 999,
		Options: mustJSON(t, devMeal(sprite)), Weighted: &wolt.WeightedInfo{Count: 1, PurchasedGrams: 500}}}); err != nil {
		t.Fatal(err)
	}
	bill, err := Quote(ctx, e.c, e.tok, e.basket(t), home)
	if err != nil || bill.Priced || len(bill.UnpricedLines) != 1 || len(e.fake.Checkouts()) != 0 {
		t.Fatalf("%v %+v", err, bill)
	}
	if u := bill.UnpricedLines[0]; u.Check.State != LinePriceUnknown || u.Line.Price != 999 || bill.Subtotal.Amount != 999 {
		t.Errorf("%+v, subtotal %d", u, bill.Subtotal.Amount)
	}
}

func TestQuotePricesAWeighedLineWithAnEmptyOptionGroupAtTodaysPrice(t *testing.T) {
	t.Parallel()
	e := newEnvVia(t, comboByWeight)
	ctx := context.Background()
	if err := e.c.WriteBasket(ctx, e.tok, northside, "EUR", []wolt.WriteLine{{ID: comboID, Name: "Combo", Count: 1, Price: 999,
		Options: []byte(`[{"id":"g","values":[]}]`), Weighted: &wolt.WeightedInfo{Count: 1, PurchasedGrams: 500}}}); err != nil {
		t.Fatal(err)
	}
	bill, err := Quote(ctx, e.c, e.tok, e.basket(t), home)
	if err != nil || len(bill.UnpricedLines) != 0 || bill.Basket.Items[0].Price != 500 || bill.Subtotal.Amount != 500 {
		t.Fatalf("%v %+v", err, bill)
	}
	asked := e.fake.Checkouts()
	if got := string(asked[len(asked)-1]); !strings.Contains(got, `"end_amount":500`) {
		t.Errorf("billed %s", got)
	}
}
