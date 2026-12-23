package order

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/wolt-mcp/internal/shop"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

const (
	combo      = "a4f1c92e7b0d4e6f8a315c07"
	sideGroup  = "1d90f4a2c7e34b58a0c6d202"
	drinkGroup = "1d90f4a2c7e34b58a0c6d203"
	extraGroup = "1d90f4a2c7e34b58a0c6d205"
	potatoes   = "c0b1a2d3e4f5061728394a03"
	cola       = "c0b1a2d3e4f5061728394a04"
	sprite     = "c0b1a2d3e4f5061728394a05"
	cheese     = "c0b1a2d3e4f5061728394a09"
	bacon      = "c0b1a2d3e4f5061728394a10"
)

// comboLine is a double burger combo with potatoes, cheese, two bacon and the drink, 530000 in all.
func comboLine(drink string) shop.Line {
	pick := func(group string, picks ...wolt.Pick) wolt.ChosenGroup {
		return wolt.ChosenGroup{ID: group, Picks: picks}
	}
	return shop.Line{ItemID: combo, Quantity: 1, Options: &wolt.Choices{
		pick("1d90f4a2c7e34b58a0c6d201", wolt.Pick{ID: "c0b1a2d3e4f5061728394a01", Count: 1}),
		pick(sideGroup, wolt.Pick{ID: potatoes, Count: 1}),
		pick(drinkGroup, wolt.Pick{ID: drink, Count: 1}),
		pick("1d90f4a2c7e34b58a0c6d204", wolt.Pick{ID: "c0b1a2d3e4f5061728394a07", Count: 1}),
		pick(extraGroup, wolt.Pick{ID: cheese, Count: 1}, wolt.Pick{ID: bacon, Count: 2}),
	}}
}

func comboWorld(t *testing.T, lines ...shop.Line) *world {
	t.Helper()
	w := newWorld(t)
	w.acc.rec.Settings.Limit = &wolt.Money{Amount: 5_000_000, Currency: "EUR"}
	w.fill(t, northside, lines...)
	return w
}

type sentLine struct {
	Options   any   `json:"options"`
	BasePrice int64 `json:"baseprice"`
	BillBase  int64 `json:"base_price"`
	EndAmount int64 `json:"end_amount"`
}

func (w *world) sentLines(t *testing.T) (ordered, billed []sentLine) {
	t.Helper()
	var p struct {
		Items []sentLine `json:"items"`
	}
	var c struct {
		Plan struct {
			Items []sentLine `json:"menu_items"`
		} `json:"purchase_plan"`
	}
	checkouts := w.fake.Checkouts()
	if len(w.fake.Purchases()) != 1 {
		t.Fatalf("%d purchases", len(w.fake.Purchases()))
	}
	if err := errors.Join(json.Unmarshal(w.fake.Purchases()[0], &p), json.Unmarshal(checkouts[len(checkouts)-1], &c)); err != nil {
		t.Fatal(err)
	}
	return p.Items, c.Plan.Items
}

func TestADishWithOptionsIsOrderedExactlyAsItWasBilled(t *testing.T) {
	t.Parallel()
	w := comboWorld(t, comboLine(cola), comboLine(sprite))
	q := w.prepare(t, northside)
	if res, err := w.place(q); err != nil || res.Status != StatusPlaced || res.BasketLeft {
		t.Fatalf("result = %+v, %v", res, err)
	}
	ordered, billed := w.sentLines(t)
	if len(ordered) != 2 || len(billed) != 2 {
		t.Fatalf("%d lines ordered, %d billed", len(ordered), len(billed))
	}
	for i, l := range ordered {
		if !reflect.DeepEqual(l.Options, billed[i].Options) || l.BasePrice != billed[i].BillBase || l.EndAmount != billed[i].EndAmount {
			t.Errorf("ordered %+v, billed %+v", l, billed[i])
		}
		// 430000 + 26000 + 23000 + 2x39000
		if l.BasePrice != 430000 || l.EndAmount != 557000 {
			t.Errorf("base %d, with options %d", l.BasePrice, l.EndAmount)
		}
		sent, _ := json.Marshal(l.Options)
		for _, want := range []string{`"count":1,"id":"` + potatoes + `","price":26000`, `"count":2,"id":"` + bacon + `","price":39000`} {
			if !strings.Contains(string(sent), want) {
				t.Errorf("options %s lack %s", sent, want)
			}
		}
	}
	a, _ := json.Marshal(ordered[0].Options)
	b, _ := json.Marshal(ordered[1].Options)
	if string(a) == string(b) || !strings.Contains(string(a)+string(b), cola) || !strings.Contains(string(a)+string(b), sprite) {
		t.Errorf("the two lines: %s and %s", a, b)
	}
}

func TestAChangedDishIsRefusedBeforePrepareAndBeforePlace(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change        func(*world)
		state         shop.LineState
		stored, today int64
	}{
		"an option's price": {func(w *world) { w.fake.SetOptionPrice(cheese, 30000) }, shop.LinePriceChanged, 557000, 564000},
		"the dish's price":  {func(w *world) { w.fake.SetItemPrice(combo, 440000) }, shop.LinePriceChanged, 557000, 567000},
		"an option gone":    {func(w *world) { w.fake.RemoveOption(cheese) }, shop.LineInvalid, 557000, 0},
	} {
		check := func(t *testing.T, err error) {
			t.Helper()
			var changed *LinesChanged
			if !errors.As(err, &changed) || len(changed.Lines) != 2 {
				t.Fatalf("error = %v", err)
			}
			for _, l := range changed.Lines {
				c := l.Check
				if l.LineID == "" || l.Name != "Double burger combo" || c.State != tc.state || c.Stored != tc.stored || c.Today != tc.today {
					t.Errorf("line = %+v", l)
				}
			}
			if strings.Contains(err.Error(), "burger") {
				t.Errorf("the message holds Wolt's text: %v", err)
			}
		}
		t.Run(name+" before prepare", func(t *testing.T) {
			t.Parallel()
			w := comboWorld(t, comboLine(cola), comboLine(sprite))
			tc.change(w)
			_, err := w.p.Prepare(context.Background(), "acct", shop.Venue{ID: northside})
			check(t, err)
		})
		t.Run(name+" before place", func(t *testing.T) {
			t.Parallel()
			w := comboWorld(t, comboLine(cola), comboLine(sprite))
			q := w.prepare(t, northside)
			tc.change(w)
			_, err := w.place(q)
			check(t, err)
			if n := len(w.fake.Purchases()); n != 0 {
				t.Errorf("%d purchases", n)
			}
		})
	}
}

// reorder writes the basket's lines back with their groups and options the other way round.
func (w *world) reorder(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	bs, err := w.c.Baskets(ctx, w.acc.tok)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := shop.FindBasket(bs, northside)
	var lines []wolt.WriteLine
	for _, l := range b.Items {
		var groups []wolt.ChosenGroup
		if err := json.Unmarshal(l.Options, &groups); err != nil {
			t.Fatal(err)
		}
		slices.Reverse(groups)
		for _, g := range groups {
			slices.Reverse(g.Picks)
		}
		wl := l.WriteLine()
		wl.Options, _ = json.Marshal(groups)
		if string(wl.Options) == string(l.Options) {
			t.Fatal("nothing was reordered")
		}
		lines = append(lines, wl)
	}
	if err := w.c.WriteBasket(ctx, w.acc.tok, northside, "EUR", lines); err != nil {
		t.Fatal(err)
	}
}

func TestOptionsGivenInAnotherOrderKeepTheApprovalAndShowTheOrderWentThrough(t *testing.T) {
	t.Parallel()
	for name, when := range map[string]func(*testing.T, *world){
		"after prepare":           func(t *testing.T, w *world) { w.reorder(t) },
		"while the order is sent": func(t *testing.T, w *world) { w.beforeSend = func() { w.reorder(t) } },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := comboWorld(t, comboLine(cola))
			q := w.prepare(t, northside)
			when(t, w)
			res, err := w.place(q)
			if err != nil || res.Status != StatusPlaced || res.BasketLeft || w.basketLeft(t, northside) {
				t.Fatalf("result = %+v, %v", res, err)
			}
		})
	}
}

func TestTheQuoteAndTheOrderedBasketTellOptionsApart(t *testing.T) {
	t.Parallel()
	line := func(options string) []wolt.BasketItem {
		return []wolt.BasketItem{{ID: combo, Count: 1, Options: json.RawMessage(options)}}
	}
	const two = `[{"id":"g","values":[{"id":"a","count":1},{"id":"b","count":1}]}]`
	for name, tc := range map[string]struct {
		a, b string
		same bool
	}{
		"another order":   {two, `[{"id":"g","values":[{"id":"b","count":1},{"id":"a","count":1}]}]`, true},
		"another option":  {two, `[{"id":"g","values":[{"id":"a","count":1},{"id":"c","count":1}]}]`, false},
		"another count":   {two, `[{"id":"g","values":[{"id":"a","count":1},{"id":"b","count":2}]}]`, false},
		"unreadable":      {`[{"id":"x"}]`, `[{"id":"y"}]`, false},
		"unread alike":    {`[{"id":"x"}]`, `[{"id":"x"}]`, true},
		"nothing chosen":  {`[]`, ``, true},
		"unread and none": {`[{"id":"x"}]`, `[]`, false},
	} {
		print := func(o string) string {
			return Fingerprint(shop.Bill{Basket: wolt.Basket{Items: line(o)}}, "c", wolt.Address{}, nil)
		}
		if got := print(tc.a) == print(tc.b); got != tc.same {
			t.Errorf("%s: fingerprints the same = %v", name, got)
		}
		if got := holdsLines(wolt.Basket{Items: line(tc.a)}, line(tc.b)); got != tc.same {
			t.Errorf("%s: holds the lines = %v", name, got)
		}
	}
}

func TestAnOptionsDepositTravelsWithTheOrderLine(t *testing.T) {
	t.Parallel()
	it := wolt.Item{ID: combo, Price: eur(645), NeedsOptions: true, Groups: []wolt.OptionGroup{{
		ID: "g", Max: 1, MaxEach: 1, Options: []wolt.DishOption{{ID: "a", Price: eur(390), Deposit: 15}},
	}}}
	l := wolt.BasketItem{ID: combo, Count: 1, Price: 1035, Options: json.RawMessage(`[{"id":"g","values":[{"id":"a","count":1}]}]`)}
	got, err := purchaseItems(wolt.Basket{Items: []wolt.BasketItem{l}}, []wolt.Item{it}, "en")
	if err != nil {
		t.Fatal(err)
	}
	sent, _ := json.Marshal(got[0].Options)
	if want := `[{"id":"g","values":[{"id":"a","count":1,"price":390,"deposit":15}]}]`; string(sent) != want {
		t.Errorf("options = %s", sent)
	}
}

func TestADishTakenWithNoOptionsIsCheckedForItsPrice(t *testing.T) {
	t.Parallel()
	it := wolt.Item{ID: combo, Price: eur(700), NeedsOptions: true, Groups: []wolt.OptionGroup{{ID: "g", Max: 1, MaxEach: 1}}}
	lines := []wolt.BasketItem{{ID: combo, Count: 1, Price: 645, Options: json.RawMessage(`[]`)}}
	var changed *LinesChanged
	if err := changedLines(lines, []wolt.Item{it}); !errors.As(err, &changed) || changed.Lines[0].Check.Today != 700 {
		t.Fatalf("error = %v", err)
	}
	if err := changedLines(lines, nil); err != nil {
		t.Fatalf("a line the store no longer lists is for its own refusal: %v", err)
	}
}
