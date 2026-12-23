package shop

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

var dishes = map[string]wolt.Item{
	"combo": combo, "bundle": bundle, "milk": catalogue["milk"],
	"wrap": dish("wrap", 500, group("extras", 0, 3, 1, 0, opt("cheese", 100))),
}

// meal is a combo's choices with this drink.
func meal(drink string) *wolt.Choices {
	c := choose(in("side", "fries"), in("drink", drink))
	return &c
}

// stored is a basket line of the dish as Wolt gives it back: without option prices.
func stored(t *testing.T, item string, count int, price int64, c *wolt.Choices) wolt.BasketItem {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return wolt.BasketItem{ID: item, Name: item, Count: count, Price: price, Options: raw}
}

func idOf(l wolt.BasketItem) string { return LineID(l.ID, l.Options) }

// drinks says what the lines hold: each as drink x count at price.
func drinks(t *testing.T, lines []wolt.WriteLine) []string {
	t.Helper()
	var out []string
	for _, l := range lines {
		c, err := wolt.ParseChoices(l.Options)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range c {
			if g.ID == "drink" {
				out = append(out, g.Picks[0].ID+" x"+strconv.Itoa(l.Count)+" "+strconv.FormatInt(l.Price, 10))
			}
		}
	}
	return out
}

func same(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("lines = %v, want %v", got, want)
	}
}

func TestMergeAddsADishWithItsChoicesAsALineOfItsOwn(t *testing.T) {
	t.Parallel()
	sprite := stored(t, "combo", 1, 430000, meal("sprite"))
	lines, out := Merge([]wolt.BasketItem{sprite}, dishes, []Line{{ItemID: "combo", Quantity: 2, Options: meal("fanta")}})
	same(t, drinks(t, lines), []string{"sprite x1 430000", "fanta x2 860000"})
	if o := out[0]; o.Result != Added || !slices.Equal(o.LineIDs, []string{idOf(sprite)}) || o.LineID != LineID("combo", lines[1].Options) {
		t.Errorf("%+v", o)
	}
	loaded := choose(in("side", "potatoes"), in("drink", "cola"), in("extras", "cheese", "patty"))
	lines, _ = Merge(nil, dishes, []Line{{ItemID: "combo", Quantity: 2, Options: &loaded}})
	same(t, drinks(t, lines), []string{"cola x2 1008000"})
	// The same choices again set the line's quantity; they do not add to it.
	cur := []wolt.BasketItem{sprite}
	lines, out = Merge(cur, dishes, []Line{{ItemID: "combo", Quantity: 3, Options: meal("sprite")}})
	same(t, drinks(t, lines), []string{"sprite x3 1290000"})
	if out[0].Result != Updated {
		t.Errorf("%+v", out[0])
	}
}

func TestMergeAsksForChoicesUnlessToldNoneAreWanted(t *testing.T) {
	t.Parallel()
	lines, out := Merge(nil, dishes, []Line{{ItemID: "wrap", Quantity: 1}})
	if out[0].Result != NeedsOptions || len(lines) != 0 {
		t.Errorf("%+v %+v", out, lines)
	}
	lines, out = Merge(nil, dishes, []Line{{ItemID: "wrap", Quantity: 1, Options: &wolt.Choices{}}})
	if out[0].Result != Added || len(lines) != 1 || lines[0].Price != 500 || string(lines[0].Options) != `[]` {
		t.Errorf("%+v %+v", out, lines)
	}
}

func TestMergeChangesOnlyTheLineNamed(t *testing.T) {
	t.Parallel()
	sprite, fanta := stored(t, "combo", 2, 800000, meal("sprite")), stored(t, "combo", 1, 400000, meal("fanta"))
	lines, out := Merge([]wolt.BasketItem{sprite, fanta}, dishes, []Line{{LineID: idOf(sprite), KeepQuantity: true, Options: meal("cola")}})
	same(t, drinks(t, lines), []string{"cola x2 860000", "fanta x1 400000"})
	if o := out[0]; o.Result != Updated || o.OldPrice != 800000 || o.NewPrice != 860000 || o.ItemID != "combo" {
		t.Errorf("%+v", o)
	}
}

func TestMergeNamingALineAsItIsPutsItAtTodaysPrice(t *testing.T) {
	t.Parallel()
	sprite := stored(t, "combo", 2, 800000, meal("sprite"))
	lines, out := Merge([]wolt.BasketItem{sprite}, dishes, []Line{{LineID: idOf(sprite), KeepQuantity: true}})
	same(t, drinks(t, lines), []string{"sprite x2 860000"})
	if out[0].Result != Updated || out[0].OldPrice != 800000 || out[0].NewPrice != 860000 {
		t.Errorf("%+v", out[0])
	}
}

func TestMergeMakesOneLineOfTwoThatComeToBeEqual(t *testing.T) {
	t.Parallel()
	sprite, cola := stored(t, "combo", 2, 860000, meal("sprite")), stored(t, "combo", 3, 1290000, meal("cola"))
	cur := []wolt.BasketItem{sprite, cola}
	lines, out := Merge(cur, dishes, []Line{{LineID: idOf(sprite), Quantity: 1, Options: meal("cola")}})
	same(t, drinks(t, lines), []string{"cola x4 1720000"})
	if out[0].Result != Updated || out[0].LineID != idOf(cola) {
		t.Errorf("%+v", out[0])
	}

	limited := map[string]wolt.Item{"combo": combo}
	it := combo
	it.MaxQuantity = 4
	limited["combo"] = it
	// A joined line past a limit would lose dishes, so the two stay two and the rest goes in.
	for name, tc := range map[string]struct {
		items map[string]wolt.Item
		ask   Line
	}{
		"the dish's own limit": {limited, Line{LineID: idOf(sprite), KeepQuantity: true, Options: meal("cola")}},
		"the line limit":       {dishes, Line{LineID: idOf(sprite), Quantity: MaxQuantity, Options: meal("cola")}},
	} {
		lines, out = Merge(cur, tc.items, []Line{tc.ask, {ItemID: "combo", Quantity: 1, Options: meal("fanta")}})
		same(t, drinks(t, lines), []string{"sprite x2 860000", "cola x3 1290000", "fanta x1 430000"})
		if out[0].Result != Invalid || out[0].LineID != idOf(sprite) || out[1].Result != Added {
			t.Errorf("%s: %+v", name, out)
		}
	}
}

func TestMergeReadsEveryLineIDAgainstTheBasketAsItWas(t *testing.T) {
	t.Parallel()
	sprite, cola := stored(t, "combo", 1, 430000, meal("sprite")), stored(t, "combo", 2, 860000, meal("cola"))
	cur := []wolt.BasketItem{sprite, cola}
	toCola := Line{LineID: idOf(sprite), KeepQuantity: true, Options: meal("cola")}
	for name, tc := range map[string]struct {
		req  []Line
		want []string
	}{
		"a chain":  {[]Line{toCola, {LineID: idOf(cola), KeepQuantity: true, Options: meal("fanta")}}, []string{"cola x1 430000", "fanta x2 860000"}},
		"a swap":   {[]Line{toCola, {LineID: idOf(cola), KeepQuantity: true, Options: meal("sprite")}}, []string{"cola x1 430000", "sprite x2 860000"}},
		"a remove": {[]Line{toCola, {LineID: idOf(cola)}}, []string{"cola x1 430000"}},
		"the other way round": {[]Line{{LineID: idOf(cola), KeepQuantity: true, Options: meal("fanta")}, toCola},
			[]string{"cola x1 430000", "fanta x2 860000"}},
		"a set and then a change of one line": {[]Line{{ItemID: "combo", Quantity: 1, Options: meal("cola")},
			{LineID: idOf(cola), KeepQuantity: true, Options: meal("fanta")}}, []string{"sprite x1 430000", "fanta x2 860000", "cola x1 430000"}},
		"a change and then a set of one line": {[]Line{{LineID: idOf(cola), KeepQuantity: true, Options: meal("fanta")},
			{ItemID: "combo", Quantity: 1, Options: meal("cola")}}, []string{"sprite x1 430000", "fanta x2 860000", "cola x1 430000"}},
	} {
		lines, _ := Merge(cur, dishes, tc.req)
		if got := drinks(t, lines); !slices.Equal(got, tc.want) && !slices.Equal(got, reversed(tc.want)) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

func reversed(s []string) []string {
	s = slices.Clone(s)
	slices.Reverse(s)
	return s
}

func TestMergeRemovesADishByItemIDOnlyWhenItHasOneLine(t *testing.T) {
	t.Parallel()
	sprite, fanta := stored(t, "combo", 1, 430000, meal("sprite")), stored(t, "combo", 1, 430000, meal("fanta"))
	cur := []wolt.BasketItem{sprite, fanta}
	lines, out := Merge(cur, dishes, []Line{{ItemID: "combo"}})
	if o := out[0]; o.Result != SeveralLines || !slices.Equal(o.LineIDs, []string{idOf(sprite), idOf(fanta)}) || len(lines) != 2 {
		t.Errorf("%+v %+v", o, lines)
	}
	for name, ask := range map[string]Line{"by line id": {LineID: idOf(sprite)}, "by choices": {ItemID: "combo", Options: meal("sprite")}} {
		lines, out = Merge(cur, dishes, []Line{ask})
		if out[0].Result != Removed || len(lines) != 1 {
			t.Errorf("%s: %+v %+v", name, out, lines)
		}
	}
	// Two lines alike are one by name, so there is nothing to choose between.
	lines, out = Merge([]wolt.BasketItem{sprite, sprite}, dishes, []Line{{ItemID: "combo"}})
	if out[0].Result != Removed || len(lines) != 0 {
		t.Errorf("%+v %+v", out, lines)
	}
}

func TestMergeLeavesTwoLinesAlikeUntilOneIsNamed(t *testing.T) {
	t.Parallel()
	sprite := stored(t, "combo", 1, 430000, meal("sprite"))
	cur := []wolt.BasketItem{sprite, sprite}
	lines, _ := Merge(cur, dishes, []Line{{ItemID: "milk", Quantity: 1}})
	same(t, drinks(t, lines), []string{"sprite x1 430000", "sprite x1 430000"})
	lines, _ = Merge(cur, dishes, []Line{{LineID: idOf(sprite), KeepQuantity: true}})
	same(t, drinks(t, lines), []string{"sprite x2 860000"})
}

func TestMergeARefusedLineStaysAsItWasAndTheRestGoIn(t *testing.T) {
	t.Parallel()
	sauces := choose(in("bowl", "teriyaki"), in("sauces", "none"))
	mixed := choose(in("bowl", "teriyaki"), in("sauces", "garlic", "truffle"))
	noDrink := choose(in("side", "fries"))
	kept := stored(t, "bundle", 1, 111, &sauces)
	gone := stored(t, "combo", 1, 222, meal("tea"))
	lines, out := Merge([]wolt.BasketItem{kept, gone}, dishes, []Line{
		{LineID: idOf(kept), KeepQuantity: true, Options: &mixed},
		{LineID: idOf(gone), Quantity: 5},
		{ItemID: "combo", Quantity: 1, Options: &noDrink},
		{LineID: "nosuchline"},
		{ItemID: "milk", Quantity: 1},
	})
	var got []Result
	for _, o := range out {
		got = append(got, o.Result)
	}
	if want := []Result{PriceUnknown, BadOptions, BadOptions, NoSuchLine, Added}; !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if p := out[2].Problem; p == nil || p.Kind != TooFew || p.Group != "drink" {
		t.Errorf("problem %+v", p)
	}
	if len(lines) != 3 || lines[0].Count != 1 || lines[0].Price != 111 || lines[1].Count != 1 || lines[1].Price != 222 || lines[2].ID != "milk" {
		t.Errorf("%+v", lines)
	}
}

func TestMergeOnlyRemovesALineItCannotRead(t *testing.T) {
	t.Parallel()
	odd := wolt.BasketItem{ID: "combo", Count: 1, Price: 100, Options: json.RawMessage(`[{"x":1}]`)}
	lines, out := Merge([]wolt.BasketItem{odd}, dishes, []Line{{LineID: idOf(odd), Quantity: 2, Options: meal("cola")}})
	if out[0].Result != UnreadableLine || len(lines) != 1 || string(lines[0].Options) != `[{"x":1}]` || lines[0].Price != 100 {
		t.Errorf("%+v %+v", out, lines)
	}
	lines, out = Merge([]wolt.BasketItem{odd}, dishes, []Line{{LineID: idOf(odd)}})
	if out[0].Result != Removed || len(lines) != 0 {
		t.Errorf("%+v %+v", out, lines)
	}
}

func TestMergeWritesUnnamedLinesWithTodaysOptionPricesAndTheirStoredPrice(t *testing.T) {
	t.Parallel()
	cheese := choose(in("side", "potatoes"), in("drink", "cola"))
	priced := stored(t, "combo", 2, 777, &cheese)
	// One drink has left the menu; the side chosen beside it has not.
	tea := choose(in("side", "potatoes"), in("drink", "tea"))
	gone := stored(t, "combo", 3, 222, &tea)
	unread := stored(t, "elsewhere", 1, 333, meal("cola"))
	lines, _ := Merge([]wolt.BasketItem{priced, gone, unread}, dishes, []Line{{ItemID: "milk", Quantity: 1}})
	want := `[{"id":"side","values":[{"id":"potatoes","count":1,"price":26000}]},{"id":"drink","values":[{"id":"cola","count":1,"price":0}]}]`
	if string(lines[0].Options) != want || lines[0].Count != 2 || lines[0].Price != 777 {
		t.Errorf("%s %+v", lines[0].Options, lines[0])
	}
	// The stored order stays, and only the gone drink has no price.
	want = `[{"id":"side","values":[{"id":"potatoes","count":1,"price":26000}]},{"id":"drink","values":[{"id":"tea","count":1}]}]`
	if string(lines[1].Options) != want || lines[1].Count != 3 || lines[1].Price != 222 {
		t.Errorf("%s %+v", lines[1].Options, lines[1])
	}
	if string(lines[2].Options) != string(unread.Options) || lines[2].Price != 333 {
		t.Errorf("not as read: %s", lines[2].Options)
	}
}

func TestMergeAppliesEveryEntryToItsOwnLineAndJoinsEqualOnesAfter(t *testing.T) {
	t.Parallel()
	sprite, cola := stored(t, "combo", 1, 430000, meal("sprite")), stored(t, "combo", 3, 1290000, meal("cola"))
	toCola := Line{LineID: idOf(sprite), KeepQuantity: true, Options: meal("cola")}
	oneCola := Line{LineID: idOf(sprite), Quantity: 1, Options: meal("cola")}
	for name, tc := range map[string]struct {
		req  []Line
		want []string
	}{
		"then another amount":  {[]Line{toCola, {LineID: idOf(sprite), Quantity: 2}}, []string{"cola x5 2150000"}},
		"then removed":         {[]Line{toCola, {LineID: idOf(sprite)}}, []string{"cola x3 1290000"}},
		"the same entry twice": {[]Line{oneCola, oneCola}, []string{"cola x4 1720000"}},
		"then another choice":  {[]Line{toCola, {LineID: idOf(sprite), KeepQuantity: true, Options: meal("fanta")}}, []string{"fanta x1 430000", "cola x3 1290000"}},
	} {
		lines, out := Merge([]wolt.BasketItem{sprite, cola}, dishes, tc.req)
		if got := drinks(t, lines); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
			continue
		}
		// Each outcome says what the basket ends with, not what it passed through.
		for _, o := range out {
			i := slices.IndexFunc(lines, func(l wolt.WriteLine) bool { return LineID(l.ID, l.Options) == o.LineID })
			// A joined line gives its quantity in place of prices.
			price := o.OldPrice == 430000 && i >= 0 && o.NewPrice == lines[i].Price
			joined := o.OldPrice == 0 && o.NewPrice == 0 && i >= 0 && o.Joined == lines[i].Count
			if o.Result == Updated && !price && !joined {
				t.Errorf("%s: %+v", name, o)
			}
		}
	}
}

func TestMergeRefusesToRemoveADishOfSeveralLinesWhateverTheyHaveBecome(t *testing.T) {
	t.Parallel()
	sprite, cola := stored(t, "combo", 1, 430000, meal("sprite")), stored(t, "combo", 3, 1290000, meal("cola"))
	lines, out := Merge([]wolt.BasketItem{sprite, cola}, dishes, []Line{
		{LineID: idOf(sprite), KeepQuantity: true, Options: meal("cola")}, {ItemID: "combo"}})
	same(t, drinks(t, lines), []string{"cola x4 1720000"})
	if o := out[1]; o.Result != SeveralLines || !slices.Equal(o.LineIDs, []string{idOf(sprite), idOf(cola)}) {
		t.Errorf("%+v", o)
	}
}

func TestMergeKeepsTwoLinesAlikeThatTogetherPassTheDishsLimit(t *testing.T) {
	t.Parallel()
	it := combo
	it.MaxQuantity = 4
	sprite := stored(t, "combo", 3, 1290000, meal("sprite"))
	lines, out := Merge([]wolt.BasketItem{sprite, sprite}, map[string]wolt.Item{"combo": it}, []Line{{LineID: idOf(sprite), KeepQuantity: true}})
	same(t, drinks(t, lines), []string{"sprite x3 1290000", "sprite x3 1290000"})
	if out[0].Result != Invalid {
		t.Errorf("%+v", out[0])
	}
}

func TestMergeAnItemIDDoesNotNameALineTheRequestGivesOtherChoices(t *testing.T) {
	t.Parallel()
	sprite, fanta := stored(t, "combo", 1, 430000, meal("sprite")), stored(t, "combo", 1, 430000, meal("fanta"))
	toCola := Line{LineID: idOf(sprite), KeepQuantity: true, Options: meal("cola")}
	toSprite := Line{LineID: idOf(fanta), KeepQuantity: true, Options: meal("sprite")}
	add := Line{ItemID: "combo", Quantity: 1, Options: meal("sprite")}
	drop := Line{ItemID: "combo", Options: meal("sprite")}
	dropAny := Line{ItemID: "combo"}
	for name, tc := range map[string]struct {
		cur   wolt.BasketItem
		req   []Line
		lines []string
		out   []Result
	}{
		"change, then add one like it was": {sprite, []Line{toCola, add}, []string{"cola x1 430000", "sprite x1 430000"}, []Result{Updated, Added}},
		"add one like it was, then change": {sprite, []Line{add, toCola}, []string{"cola x1 430000", "sprite x1 430000"}, []Result{Added, Updated}},
		"change, then remove the old":      {sprite, []Line{toCola, drop}, []string{"cola x1 430000"}, []Result{Updated, NotFound}},
		"remove the old, then change":      {sprite, []Line{drop, toCola}, []string{"cola x1 430000"}, []Result{NotFound, Updated}},
		"change, then remove the dish":     {sprite, []Line{toCola, dropAny}, []string{"cola x1 430000"}, []Result{Updated, SeveralLines}},
		"remove the dish, then change":     {sprite, []Line{dropAny, toCola}, []string{"cola x1 430000"}, []Result{SeveralLines, Updated}},
		"add one, then remove the dish":    {sprite, []Line{add, dropAny, toCola}, []string{"cola x1 430000", "sprite x1 430000"}, []Result{Added, SeveralLines, Updated}},
		"change into what is then added":   {fanta, []Line{toSprite, add}, []string{"sprite x2 860000"}, []Result{Updated, Added}},
		"add what the change then makes":   {fanta, []Line{add, toSprite}, []string{"sprite x2 860000"}, []Result{Added, Updated}},
		"the same choices are no change": {sprite, []Line{{LineID: idOf(sprite), KeepQuantity: true, Options: meal("sprite")}, {ItemID: "combo", Quantity: 3, Options: meal("sprite")}},
			[]string{"sprite x3 1290000"}, []Result{Updated, Updated}},
		"a refused change still keeps the line": {sprite, []Line{{LineID: idOf(sprite), Quantity: MaxQuantity + 1, Options: meal("cola")}, drop},
			[]string{"sprite x1 430000"}, []Result{Invalid, NotFound}},
		"a new amount is no change of choices": {sprite, []Line{{LineID: idOf(sprite), Quantity: 2}, drop}, nil, []Result{Removed, Removed}},
	} {
		lines, out := Merge([]wolt.BasketItem{tc.cur}, dishes, tc.req)
		var got []Result
		for _, o := range out {
			got = append(got, o.Result)
		}
		if d := drinks(t, lines); !slices.Equal(d, tc.lines) || !slices.Equal(got, tc.out) {
			t.Errorf("%s: %v %v, want %v %v", name, d, got, tc.lines, tc.out)
		}
	}
}

func TestMergeAsksWhichLineWhileAPlainOneIsBeingGivenOptions(t *testing.T) {
	t.Parallel()
	plain := stored(t, "wrap", 1, 500, &wolt.Choices{})
	cheese := choose(in("extras", "cheese"))
	optional := dishes["wrap"]
	optional.NeedsOptions = false
	change := Line{LineID: idOf(plain), KeepQuantity: true, Options: &cheese}
	add := Line{ItemID: "wrap", Quantity: 1}
	for name, req := range map[string][]Line{"change first": {change, add}, "add first": {add, change}} {
		lines, out := Merge([]wolt.BasketItem{plain}, map[string]wolt.Item{"wrap": optional}, req)
		refused := slices.IndexFunc(req, func(l Line) bool { return l.LineID == "" })
		if len(lines) != 1 || lines[0].Count != 1 || lines[0].Price != 600 || out[refused].Result != HasOptions || out[1-refused].Result != Updated {
			t.Errorf("%s: %+v %+v", name, out, lines)
		}
	}
}

func TestMergeSaysWhenALineWasJoinedWithAnother(t *testing.T) {
	t.Parallel()
	sprite, cola := stored(t, "combo", 1, 430000, meal("sprite")), stored(t, "combo", 3, 1290000, meal("cola"))
	add := Line{ItemID: "combo", Quantity: 1, Options: meal("sprite")}
	for name, tc := range map[string]struct {
		req    []Line
		joined []int
	}{
		"a change into another line":     {[]Line{{LineID: idOf(sprite), KeepQuantity: true, Options: meal("cola")}}, []int{4}},
		"an add of what a line becomes":  {[]Line{add, {LineID: idOf(cola), KeepQuantity: true, Options: meal("sprite")}}, []int{4, 4}},
		"an add beside a refused change": {[]Line{{LineID: idOf(sprite), Quantity: MaxQuantity + 1, Options: meal("cola")}, add}, []int{0, 2}},
		"a change into nothing there":    {[]Line{{LineID: idOf(sprite), KeepQuantity: true, Options: meal("fanta")}}, []int{0}},
	} {
		_, out := Merge([]wolt.BasketItem{sprite, cola}, dishes, tc.req)
		for i, o := range out {
			if o.Joined != tc.joined[i] || o.Joined > 0 && (o.OldPrice != 0 || o.NewPrice != 0) {
				t.Errorf("%s: %+v", name, o)
			}
		}
	}
}

func TestMergeSaysWhyTwoLinesCouldNotBeJoined(t *testing.T) {
	t.Parallel()
	limited := combo
	limited.MaxQuantity = 4
	items := map[string]wolt.Item{"combo": limited}
	sprite, cola := stored(t, "combo", 2, 860000, meal("sprite")), stored(t, "combo", 3, 1290000, meal("cola"))
	toCola := Line{LineID: idOf(sprite), KeepQuantity: true, Options: meal("cola")}
	for name, tc := range map[string]struct {
		items map[string]wolt.Item
		cur   []wolt.BasketItem
		req   []Line
		limit int
	}{
		"past the dish's limit": {items, []wolt.BasketItem{sprite, cola}, []Line{toCola}, 4},
		"past the line limit": {dishes, []wolt.BasketItem{sprite, cola},
			[]Line{{LineID: idOf(sprite), Quantity: MaxQuantity, Options: meal("cola")}}, MaxQuantity},
		"two lines alike named as one": {items, []wolt.BasketItem{cola, cola}, []Line{{LineID: idOf(cola), KeepQuantity: true}}, 4},
	} {
		_, out := Merge(tc.cur, tc.items, tc.req)
		if p := out[0].Problem; out[0].Result != Invalid || p == nil || p.Kind != JoinOverLimit || p.Limit != tc.limit {
			t.Errorf("%s: %+v %+v", name, out[0], p)
		}
	}
}

func TestMergeSettingALineByItemIDSaysWhatTodaysPriceChanged(t *testing.T) {
	t.Parallel()
	old, now := stored(t, "combo", 2, 800000, meal("sprite")), stored(t, "combo", 2, 860000, meal("sprite"))
	set := func(n int) Line { return Line{ItemID: "combo", Quantity: n, Options: meal("sprite")} }
	apples := func(price int64) wolt.BasketItem {
		return wolt.BasketItem{ID: "apple", Count: 1, Price: price, Weighted: &wolt.WeightedInfo{Count: 1, PurchasedGrams: 300}}
	}
	for name, tc := range map[string]struct {
		cur      wolt.BasketItem
		ask      Line
		old, now int64
		perDish  bool
	}{
		"the same quantity":                   {old, set(2), 800000, 860000, false},
		"another quantity":                    {old, set(3), 400000, 430000, true},
		"another quantity at the same price":  {now, set(3), 0, 0, false},
		"a line of its own":                   {old, Line{ItemID: "combo", Quantity: 1, Options: meal("cola")}, 0, 0, false},
		"the same weight at a new price":      {apples(90), Line{ItemID: "apple", Grams: 300}, 90, wolt.WeightedPrice(329, 300), false},
		"another weight, which says no price": {apples(90), Line{ItemID: "apple", Grams: 500}, 0, 0, false},
	} {
		items := map[string]wolt.Item{"combo": combo, "apple": catalogue["apple"]}
		_, out := Merge([]wolt.BasketItem{tc.cur}, items, []Line{tc.ask})
		o := out[0]
		// Amounts that are equal are not worded as a change.
		if o.OldPrice == o.NewPrice {
			o.OldPrice, o.NewPrice = 0, 0
		}
		if o.OldPrice != tc.old || o.NewPrice != tc.now || o.PerDish != tc.perDish {
			t.Errorf("%s: %+v", name, out[0])
		}
	}
}
