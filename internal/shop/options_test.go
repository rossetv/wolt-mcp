package shop

import (
	"testing"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

func opt(id string, price int64) wolt.DishOption {
	return wolt.DishOption{ID: id, Name: id, Price: eur(price)}
}

func group(id string, min, max, each, free int, opts ...wolt.DishOption) wolt.OptionGroup {
	return wolt.OptionGroup{ID: id, Name: id, Min: min, Max: max, MaxEach: each, Free: free, Options: opts}
}

func dish(id string, price int64, groups ...wolt.OptionGroup) wolt.Item {
	return wolt.Item{ID: id, Name: id, Price: eur(price), InStock: true, NeedsOptions: true, Groups: groups}
}

var combo = dish("combo", 430000,
	group("side", 1, 1, 1, 0, opt("fries", 0), opt("potatoes", 26000)),
	group("drink", 1, 1, 1, 0, opt("cola", 0), opt("sprite", 0), opt("fanta", 0)),
	group("extras", 0, 7, 7, 0, opt("cheese", 23000), opt("bacon", 39000), opt("patty", 25000)),
)

var bundle = func() wolt.Item {
	heat := group("heat", 1, 1, 1, 0, opt("mild", 0), opt("spicy", 0))
	heat.Requires = []string{"curry"}
	return dish("bundle", 329000,
		group("bowl", 1, 1, 1, 0, opt("teriyaki", 0), opt("curry", 0)),
		heat,
		group("sauces", 1, 3, 2, 1, opt("garlic", 10000), opt("chilli", 10000), opt("none", 0), opt("truffle", 15000)),
	)
}()

// choose takes "group", "option", "option"... lists, one per group; a repeated option is taken twice.
func choose(groups ...[]string) wolt.Choices {
	c := wolt.Choices{}
	for _, g := range groups {
		cg := wolt.ChosenGroup{ID: g[0]}
		for _, o := range g[1:] {
			cg.Picks = append(cg.Picks, wolt.Pick{ID: o, Count: 1})
		}
		c = append(c, cg)
	}
	return c
}

func in(group string, options ...string) []string { return append([]string{group}, options...) }

func TestPriceOfADishIsTheItemPlusItsPaidPicksLessTheFreeOnes(t *testing.T) {
	t.Parallel()
	side, cola := in("side", "potatoes"), in("drink", "cola")
	bowl := in("bowl", "teriyaki")
	for name, tc := range map[string]struct {
		item wolt.Item
		c    wolt.Choices
		want int64
	}{
		"side and two extras":           {combo, choose(side, cola, in("extras", "cheese", "patty")), 504000},
		"the same extra twice":          {combo, choose(in("side", "fries"), cola, in("extras", "bacon", "bacon")), 508000},
		"two sauces, one free":          {bundle, choose(bowl, in("sauces", "garlic", "chilli")), 339000},
		"no sauce and one paid":         {bundle, choose(bowl, in("sauces", "none", "garlic")), 329000},
		"as many paid picks as free":    {dish("two", 100, group("s", 0, 2, 1, 2, opt("a", 10), opt("b", 20))), choose(in("s", "a", "b")), 100},
		"one paid pick is all free":     {bundle, choose(bowl, in("sauces", "truffle")), 329000},
		"a group that does not apply":   {bundle, choose(bowl, in("sauces", "none")), 329000},
		"a group another pick brings":   {bundle, choose(in("bowl", "curry"), in("heat", "spicy"), in("sauces", "none")), 329000},
		"an option at most twice, paid": {bundle, choose(bowl, in("sauces", "garlic", "garlic")), 339000},
	} {
		if got, p := Price(tc.item, tc.c); p != nil || got != tc.want {
			t.Errorf("%s: %d %+v, want %d", name, got, p, tc.want)
		}
	}
}

func TestPriceRefusesChoicesThatBreakTheDishsRulesAndSaysWhere(t *testing.T) {
	t.Parallel()
	side, cola := in("side", "fries"), in("drink", "cola")
	bowl, none := in("bowl", "teriyaki"), in("sauces", "none")
	unreadable := dish("x", 1)
	unreadable.OptionsUnreadable = true
	for name, tc := range map[string]struct {
		item  wolt.Item
		c     wolt.Choices
		kind  ProblemKind
		group string
	}{
		"required group left out":   {combo, choose(cola), TooFew, "side"},
		"too many picks":            {combo, choose(in("side", "fries", "potatoes"), cola), TooMany, "side"},
		"option over its most":      {bundle, choose(bowl, in("sauces", "garlic", "garlic", "garlic")), TooOften, "sauces"},
		"group not on the dish":     {combo, choose(side, cola, in("dip", "mayo")), UnknownGroup, "dip"},
		"option not on the group":   {combo, choose(side, in("drink", "tea")), UnknownOption, "drink"},
		"group nothing brings up":   {bundle, choose(bowl, in("heat", "mild"), none), NotApplicable, "heat"},
		"brought up and left out":   {bundle, choose(in("bowl", "curry"), none), TooFew, "heat"},
		"the item's groups unknown": {unreadable, choose(), ItemUnreadable, ""},
	} {
		_, p := Price(tc.item, tc.c)
		if p == nil || p.Kind != tc.kind || p.Group != tc.group || p.PriceUnknown() {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

func TestPriceDoesNotGuessWhichOfTwoPricesIsFree(t *testing.T) {
	t.Parallel()
	got, p := Price(bundle, choose(in("bowl", "teriyaki"), in("sauces", "garlic", "truffle")))
	if p == nil || p.Kind != MixedFreePicks || !p.PriceUnknown() || got != 0 {
		t.Errorf("%d %+v", got, p)
	}
}

func TestPriceOfAnOptionWithADepositIsItsMenuPrice(t *testing.T) {
	t.Parallel()
	bottle := opt("bottle", 390)
	bottle.Deposit = 15
	got, p := Price(dish("d", 645, group("drink", 0, 1, 1, 0, bottle)), choose(in("drink", "bottle")))
	if p != nil || got != 1035 {
		t.Errorf("%d %+v", got, p)
	}
}

func TestLineIDComesFromTheDishAndItsChoicesOnly(t *testing.T) {
	t.Parallel()
	a := LineID("combo", []byte(`[{"id":"side","values":[{"id":"fries","count":1,"price":0}]},{"id":"dip","values":[]}]`))
	if a != LineID("combo", []byte(`[{"id":"side","values":[{"id":"fries","count":1}]}]`)) {
		t.Error("prices or empty groups changed the id")
	}
	if a == LineID("combo", []byte(`[]`)) || a == LineID("other", []byte(`[{"id":"side","values":[{"id":"fries","count":1}]}]`)) {
		t.Error("different lines share an id")
	}
	if LineID("combo", []byte(`[{"x":1}]`)) == LineID("combo", []byte(`[{"x":2}]`)) || LineID("combo", []byte(`[{"x":1}]`)) == LineID("combo", nil) {
		t.Error("unreadable lines share an id")
	}
}

func TestCheckLineTellsAChangedPriceFromChoicesThatNoLongerFit(t *testing.T) {
	t.Parallel()
	line := func(item, options string, count int, price int64) wolt.BasketItem {
		return wolt.BasketItem{ID: item, Count: count, Price: price, Options: []byte(options)}
	}
	potatoes := `[{"id":"side","values":[{"id":"potatoes","count":1}]},{"id":"drink","values":[{"id":"cola","count":1}]}]`
	for name, tc := range map[string]struct {
		l     wolt.BasketItem
		it    wolt.Item
		state LineState
		today int64
	}{
		"fine":          {line("combo", potatoes, 2, 912000), combo, LineFine, 912000},
		"price differs": {line("combo", potatoes, 1, 430000), combo, LinePriceChanged, 456000},
		"option gone":   {line("combo", `[{"id":"side","values":[{"id":"rice","count":1}]}]`, 1, 1), combo, LineInvalid, 0},
		"price unknown": {line("bundle", `[{"id":"bowl","values":[{"id":"teriyaki","count":1}]},{"id":"sauces","values":[{"id":"garlic","count":1},{"id":"truffle","count":1}]}]`, 1, 1), bundle, LinePriceUnknown, 0},
		"unreadable":    {line("combo", `[{"x":1}]`, 1, 1), combo, LineUnreadable, 0},
		"a plain line":  {line("milk", `[]`, 1, 99), catalogue["milk"], LineFine, 99},
	} {
		if got := CheckLine(tc.l, tc.it); got.State != tc.state || got.Today != tc.today || got.Stored != tc.l.Price {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// weighed is an item sold by weight that also has options.
func weighed() wolt.Item {
	it := dish("loaf", 500, group("cut", 0, 1, 1, 0, opt("sliced", 0)))
	it.ByWeight, it.WeightInput, it.GramsPerStep = true, wolt.ByPiece, 100
	it.PricePerKg = &wolt.Money{Amount: 1000, Currency: "EUR"}
	return it
}

func TestNoPriceIsGivenForOptionsOnAnItemSoldByWeight(t *testing.T) {
	t.Parallel()
	got, p := Price(weighed(), choose(in("cut", "sliced")))
	if p == nil || p.Kind != ByWeight || !p.PriceUnknown() || got != 0 {
		t.Errorf("%d %+v", got, p)
	}
}

func TestMergeLeavesAWeighedLineWithOptionsAsItWas(t *testing.T) {
	t.Parallel()
	sliced := choose(in("cut", "sliced"))
	line := stored(t, "loaf", 1, 321, &sliced)
	line.Weighted = &wolt.WeightedInfo{Count: 3, PurchasedGrams: 300}
	lines, out := Merge([]wolt.BasketItem{line}, map[string]wolt.Item{"loaf": weighed()}, []Line{{LineID: idOf(line), Quantity: 5}})
	if out[0].Result != PriceUnknown || out[0].Problem == nil || out[0].Problem.Kind != ByWeight {
		t.Errorf("%+v", out[0])
	}
	if len(lines) != 1 || lines[0].Price != 321 || lines[0].Weighted.PurchasedGrams != 300 {
		t.Errorf("%+v", lines)
	}
}

func TestAnOptionOffTheMenuIsNotGivenTheNameOfThePickBeforeIt(t *testing.T) {
	t.Parallel()
	_, p := Price(combo, choose(in("side", "fries"), in("drink", "cola"), in("extras", "cheese", "gone")))
	if p == nil || p.Kind != UnknownOption || p.Option != "gone" || p.OptionName != "" || p.GroupName == "" {
		t.Errorf("problem = %+v", p)
	}
}
