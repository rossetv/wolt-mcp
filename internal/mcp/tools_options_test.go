package mcp

import (
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/wolt-mcp/internal/devwolt"
	"github.com/rossetv/wolt-mcp/internal/order"
	"github.com/rossetv/wolt-mcp/internal/shop"
)

const (
	comboID  = "a4f1c92e7b0d4e6f8a315c07"
	bundleID = "b27d0a5c9e1f4836b5c4d918"

	comboGroup  = "1d90f4a2c7e34b58a0c6d20"
	comboOption = "c0b1a2d3e4f5061728394a"
	drinkSprite = comboOption + "05"
	drinkFanta  = comboOption + "06"
)

// comboPicks takes the burger and ketchup, the given side and drink, and any extras.
func comboPicks(side, drink string, extras ...string) []UpdateGroup {
	one := func(group, option string) UpdateGroup {
		return UpdateGroup{Group: comboGroup + group, Picks: []UpdatePick{{Option: option}}}
	}
	g := []UpdateGroup{one("1", comboOption+"01"), one("2", side), one("3", drink), one("4", comboOption+"07")}
	for _, e := range extras {
		group := "5"
		if e >= comboOption+"12" {
			group = "6"
		}
		g = append(g, one(group, e))
	}
	return g
}

// picked reports whether the line shows the option as taken.
func picked(l lineView, option string) bool {
	return slices.ContainsFunc(l.Options, func(g chosenGroup) bool {
		return slices.ContainsFunc(g.Picks, func(p chosenPick) bool { return p.Option == option })
	})
}

func TestItemOptionsGivesAStandardOnlyWhereOneIsPickedAndSaysWhatBringsAGroupUp(t *testing.T) {
	t.Parallel()
	c := updEnv(t, &updAccounts{})
	out, _, err := itemOptions(t.Context(), c, itemOptionsIn{Store: updStore, ItemIDs: []string{comboID, bundleID, updMilk, comboID}})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(out.(itemOptionsOut).Dishes); n != 3 {
		t.Errorf("%d dishes for 3 ids, one asked twice", n)
	}
	dishes := map[string]dishOut{}
	for _, d := range out.(itemOptionsOut).Dishes {
		dishes[d.ID] = d
	}
	combo := dishes[comboID]
	if combo.Price.Amount != "4300.00" || len(combo.Groups) != 6 {
		t.Fatalf("combo = %+v", combo)
	}
	// The menu names a default on the extras and leave-out groups too, the extras' being a paid patty.
	if side, extras, without := combo.Groups[1], combo.Groups[4], combo.Groups[5]; side.Standard != comboOption+"02" ||
		extras.Standard != "" || without.Standard != "" || side.Options[1].Adds.Amount != "260.00" || extras.Needs != 0 || extras.Allows != 7 {
		t.Errorf("side %+v extras %+v without %+v", side, extras, without)
	}
	bundle := dishes[bundleID]
	if spicy, sauces := bundle.Groups[1], bundle.Groups[2]; !slices.Equal(spicy.OnlyWith, []string{"d1c2b3a4f5e6071829304b02"}) || sauces.FreePicks != 1 {
		t.Errorf("spicy %+v sauces %+v", spicy, sauces)
	}
	if milk := dishes[updMilk]; milk.Note != hasNoOptions || len(milk.Groups) != 0 {
		t.Errorf("milk = %+v", milk)
	}
}

func TestUpdateAddsADishWithPaidChoicesAtTheirPriceAndShowsThem(t *testing.T) {
	t.Parallel()
	c := updEnv(t, &updAccounts{})
	o := runUpdate(t, c, UpdateLine{ItemID: comboID, Quantity: qty(1),
		Options: comboPicks(comboOption+"03", drinkSprite, comboOption+"09", comboOption+"12")})
	if o.Results[0].Result != "added" || len(o.Basket.Lines) != 1 {
		t.Fatalf("results %+v lines %+v", o.Results, o.Basket.Lines)
	}
	l := o.Basket.Lines[0]
	if l.Price.Amount != "4790.00" || l.Line != o.Results[0].Line || l.Line == "" || len(l.Options) != 6 {
		t.Fatalf("line = %+v", l)
	}
	side := l.Options[1].Picks[0]
	if side.Price == nil || side.Price.Amount != "260.00" || side.Count != 1 || side.Untrusted.Name != "Country potatoes" || side.Note != "" {
		t.Errorf("side = %+v", side)
	}
}

func TestChangingOneDishByItsLineLeavesTheOtherAlone(t *testing.T) {
	t.Parallel()
	c := updEnv(t, &updAccounts{})
	sprite := runUpdate(t, c, UpdateLine{ItemID: comboID, Quantity: qty(2), Options: comboPicks(comboOption+"02", drinkSprite)}).Results[0].Line
	both := runUpdate(t, c, UpdateLine{ItemID: comboID, Quantity: qty(1), Options: comboPicks(comboOption+"02", drinkFanta)})
	fanta := both.Results[0].Line
	if !slices.Equal(both.Results[0].Lines, []string{sprite}) || !strings.Contains(both.Results[0].Result, sprite) {
		t.Errorf("added beside: %+v", both.Results[0])
	}

	// The line keeps its two, as no quantity is given.
	o := runUpdate(t, c, UpdateLine{Line: sprite, Options: comboPicks(comboOption+"02", comboOption+"04")})
	if len(o.Basket.Lines) != 2 {
		t.Fatalf("lines = %+v", o.Basket.Lines)
	}
	cola, other := o.Basket.Lines[0], o.Basket.Lines[1]
	if cola.Line != o.Results[0].Line || cola.Quantity != 2 || !picked(cola, comboOption+"04") {
		t.Errorf("changed line = %+v", cola)
	}
	if other.Line != fanta || other.Quantity != 1 || !picked(other, drinkFanta) {
		t.Errorf("other line = %+v", other)
	}

	o = runUpdate(t, c, UpdateLine{Line: fanta, Quantity: qty(0)}, UpdateLine{Line: fanta + "0", Quantity: qty(1)})
	if len(o.Basket.Lines) != 1 || o.Results[0].Result != "removed" || o.Results[1].Result != resultWords[shop.NoSuchLine] {
		t.Errorf("results %+v lines %+v", o.Results, o.Basket.Lines)
	}
}

// A session runs its work again after a refused token; swapping drinks a second time would undo the first.
func TestARetriedSessionDoesNotApplyTheChangeTwice(t *testing.T) {
	t.Parallel()
	acc := &updAccounts{}
	c := updEnv(t, acc)
	a := runUpdate(t, c, UpdateLine{ItemID: comboID, Quantity: qty(1), Options: comboPicks(comboOption+"02", drinkSprite)}).Results[0].Line
	b := runUpdate(t, c, UpdateLine{ItemID: comboID, Quantity: qty(2), Options: comboPicks(comboOption+"02", drinkFanta)}).Results[0].Line
	acc.twice = true
	o := runUpdate(t, c,
		UpdateLine{Line: a, Options: comboPicks(comboOption+"02", drinkFanta)},
		UpdateLine{Line: b, Options: comboPicks(comboOption+"02", drinkSprite)})
	if len(o.Basket.Lines) != 2 {
		t.Fatalf("lines = %+v", o.Basket.Lines)
	}
	if first, second := o.Basket.Lines[0], o.Basket.Lines[1]; first.Quantity != 1 || !picked(first, drinkFanta) ||
		second.Quantity != 2 || !picked(second, drinkSprite) {
		t.Errorf("lines = %+v", o.Basket.Lines)
	}
}

func TestARefusedDishSaysWhyAndTheRestGoesIn(t *testing.T) {
	t.Parallel()
	c := updEnv(t, &updAccounts{})
	bowl := func(sauce string, dips ...string) []UpdateGroup {
		g := []UpdateGroup{
			{Group: "2e81a5b3d6f04c97b1d7e401", Picks: []UpdatePick{{Option: "d1c2b3a4f5e6071829304b01"}}},
			{Group: "2e81a5b3d6f04c97b1d7e403", Picks: []UpdatePick{{Option: sauce}}},
		}
		d := UpdateGroup{Group: "2e81a5b3d6f04c97b1d7e404"}
		for _, id := range dips {
			d.Picks = append(d.Picks, UpdatePick{Option: id})
		}
		return append(g, d)
	}
	o := runUpdate(t, c,
		UpdateLine{ItemID: comboID, Quantity: qty(1), Options: comboPicks(comboOption+"02", drinkSprite)[1:]},
		UpdateLine{ItemID: bundleID, Quantity: qty(1), Options: bowl("d1c2b3a4f5e6071829304b05", "d1c2b3a4f5e6071829304b08", "d1c2b3a4f5e6071829304b09")},
		UpdateLine{ItemID: updSalad, Quantity: qty(1)},
		UpdateLine{ItemID: updRye, Line: "abc", Quantity: qty(1)},
		UpdateLine{Quantity: qty(1)},
		UpdateLine{ItemID: updMilk, Quantity: qty(1)},
	)
	if len(o.Basket.Lines) != 1 || o.Basket.Lines[0].ID != updMilk {
		t.Fatalf("lines = %+v", o.Basket.Lines)
	}
	missing, mixed := o.Results[0], o.Results[1]
	if missing.Group != comboGroup+"1" || missing.Untrusted.Group != "Choose your burger" || !strings.Contains(missing.Result, "more picks") ||
		strings.Contains(missing.Result, "Choose your burger") || strings.Contains(missing.Result, "Wolt app") {
		t.Errorf("missing group = %+v", missing)
	}
	if mixed.Group != "2e81a5b3d6f04c97b1d7e404" || !strings.Contains(mixed.Result, "one price") || !strings.Contains(mixed.Result, "Wolt app") {
		t.Errorf("mixed free picks = %+v", mixed)
	}
	if o.Results[2].Result != resultWords[shop.NeedsOptions] || strings.Contains(o.Results[2].Result, "Wolt app") {
		t.Errorf("options not said = %+v", o.Results[2])
	}
	if o.Results[3].Result != resultWords[oneName] || o.Results[4].Result != resultWords[oneName] {
		t.Errorf("both or neither = %+v %+v", o.Results[3], o.Results[4])
	}
}

func TestARepricedLineIsToldWithBothAmounts(t *testing.T) {
	t.Parallel()
	fake := devwolt.New(devwolt.Options{})
	c := updEnvVia(t, &updAccounts{}, fake)
	line := runUpdate(t, c, UpdateLine{ItemID: comboID, Quantity: qty(1), Options: comboPicks(comboOption+"02", drinkSprite, comboOption+"09")}).Results[0].Line
	fake.SetOptionPrice(comboOption+"09", 30000)
	o := runUpdate(t, c, UpdateLine{Line: line})
	r := o.Results[0]
	if r.OldPrice == nil || r.OldPrice.Amount != "4530.00" || r.NewPrice.Amount != "4600.00" ||
		!strings.Contains(r.Result, "4530.00") || !strings.Contains(r.Result, "4600.00") {
		t.Errorf("result = %+v", r)
	}
}

// viewed is the one basket at the test store as view_baskets shows it.
func viewed(t *testing.T, c *Call) basketView {
	t.Helper()
	out, _, err := viewBaskets(t.Context(), c, viewIn{Store: updStore})
	if err != nil {
		t.Fatal(err)
	}
	return out.(viewOut).Baskets[0]
}

func TestALineWhoseOptionPriceRoseSaysBothAmountsUntilItTakesTodaysPrice(t *testing.T) {
	t.Parallel()
	fake := devwolt.New(devwolt.Options{})
	c := updEnvVia(t, &updAccounts{}, fake)
	line := runUpdate(t, c, UpdateLine{ItemID: comboID, Quantity: qty(1), Options: comboPicks(comboOption+"02", drinkSprite, comboOption+"09")}).Results[0].Line
	if b := viewed(t, c); b.Lines[0].PriceChanged != "" || b.Message != "" {
		t.Errorf("unchanged line: %q, basket %q", b.Lines[0].PriceChanged, b.Message)
	}
	fake.SetOptionPrice(comboOption+"09", 30000)
	b := viewed(t, c)
	if said := b.Lines[0].PriceChanged; !strings.Contains(said, "it was EUR 4530.00 and is EUR 4600.00 today") || !strings.Contains(said, "update_basket") {
		t.Errorf("line: %q", said)
	}
	if !strings.Contains(b.Message, "old price") || b.Lines[0].Price.Amount != "4530.00" || !b.Priced {
		t.Errorf("basket: %q, line price %v, priced %v", b.Message, b.Lines[0].Price, b.Priced)
	}

	// A change to another line still quotes a total, so its text must say that the total is old.
	out, said, err := updateBasket(t.Context(), c, UpdateIn{Store: updStore, Lines: []UpdateLine{{ItemID: updMilk, Quantity: qty(1)}}})
	if err != nil {
		t.Fatal(err)
	}
	if msg := out.(updateOut).Basket.Message; !strings.Contains(said, "Total ") || msg == "" || !strings.Contains(said, msg) {
		t.Errorf("said %q, message %q", said, msg)
	}

	after := runUpdate(t, c, UpdateLine{Line: line}).Basket
	if slices.ContainsFunc(after.Lines, func(l lineView) bool { return l.PriceChanged != "" }) || after.Message != "" {
		t.Errorf("still warned: %+v", after)
	}
}

func TestADishPriceRiseIsSaidForTheWholeLineAndAPlainItemsIsNot(t *testing.T) {
	t.Parallel()
	fake := devwolt.New(devwolt.Options{})
	c := updEnvVia(t, &updAccounts{}, fake)
	runUpdate(t, c, UpdateLine{ItemID: comboID, Quantity: qty(2), Options: comboPicks(comboOption+"02", drinkSprite, comboOption+"09")},
		UpdateLine{ItemID: updMilk, Quantity: qty(1)})
	fake.SetItemPrice(comboID, 440000)
	fake.SetItemPrice(updMilk, 999)
	for _, l := range viewed(t, c).Lines {
		switch {
		case l.ID == comboID && !strings.Contains(l.PriceChanged, "it was EUR 9060.00 and is EUR 9260.00 today"):
			t.Errorf("combo: %q", l.PriceChanged)
		case l.ID == updMilk && l.PriceChanged != "":
			t.Errorf("milk: %q", l.PriceChanged)
		}
	}
}

func TestAnOptionTheStoreDroppedIsShownAndItsLineExplained(t *testing.T) {
	t.Parallel()
	fake := devwolt.New(devwolt.Options{})
	c := updEnvVia(t, &updAccounts{}, fake)
	line := runUpdate(t, c, UpdateLine{ItemID: comboID, Quantity: qty(1), Options: comboPicks(comboOption+"02", drinkSprite, comboOption+"09")}).Results[0].Line
	fake.RemoveOption(comboOption + "09")
	out, _, err := viewBaskets(t.Context(), c, viewIn{Store: updStore})
	if err != nil {
		t.Fatal(err)
	}
	b := out.(viewOut).Baskets[0]
	extra := b.Lines[0].Options[len(b.Lines[0].Options)-1].Picks[0]
	if extra.Option != comboOption+"09" || extra.Note != notListed || extra.Price != nil {
		t.Errorf("extra = %+v", extra)
	}
	if b.Priced || !strings.Contains(b.Message, line) || !strings.Contains(b.Message, "choose again") {
		t.Errorf("priced %v, message %q", b.Priced, b.Message)
	}
}

func TestEachChangedLineOfARefusedOrderHasItsOwnReason(t *testing.T) {
	t.Parallel()
	err := changedRefusal(&order.LinesChanged{Lines: []order.ChangedLine{
		{LineID: "aaa", Check: shop.LineCheck{State: shop.LinePriceChanged, Stored: 1000, Today: 1250}},
		{LineID: "bbb", Check: shop.LineCheck{State: shop.LineInvalid, Problem: &shop.Problem{Kind: shop.UnknownOption}}},
		{LineID: "ccc", Check: shop.LineCheck{State: shop.LinePriceUnknown, Problem: &shop.Problem{Kind: shop.MixedFreePicks}}},
	}}, "EUR")
	said := problemText(err, "")
	_, rest, _ := strings.Cut(said, "Line aaa: ")
	price, rest, _ := strings.Cut(rest, "Line bbb: ")
	choices, unknown, ok := strings.Cut(rest, "Line ccc: ")
	if !ok || !strings.HasPrefix(said, "Nothing was ordered") {
		t.Fatalf("said %q", said)
	}
	if !strings.Contains(price, "EUR 10.00") || !strings.Contains(price, "EUR 12.50") || !strings.Contains(price, "update_basket") {
		t.Errorf("price: %q", price)
	}
	if !strings.Contains(choices, "choose again") || strings.Contains(choices, "price") {
		t.Errorf("choices: %q", choices)
	}
	if !strings.Contains(unknown, "Wolt app") || !strings.Contains(unknown, "remove the line") || strings.Contains(unknown, "differs") {
		t.Errorf("unknown: %q", unknown)
	}
}
