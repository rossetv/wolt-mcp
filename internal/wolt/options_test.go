package wolt

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const saladID = "8d1a791cf21e2e59e70053d3"

func option(id, name string, price int64) DishOption {
	return DishOption{ID: id, Name: name, Price: Money{price, "EUR"}}
}

func saladGroups() []OptionGroup {
	quinoa := "7c544d067e580a156b71fdfa"
	return []OptionGroup{
		{ID: "c107a6a8aa2ef309a6548f1e", Name: "Base", Min: 1, Max: 1, MaxEach: 1, Requires: []string{}, Standard: "f55218d49072df6c6ccbfb02", Options: []DishOption{
			option("f55218d49072df6c6ccbfb02", "Mixed greens", 0), option(quinoa, "Quinoa", 100)}},
		{ID: "30168b23c6c0d7edf672bad2", Name: "Choose a side", Min: 1, Max: 1, MaxEach: 1, Requires: []string{}, Standard: "d30000000000000000000001", Options: []DishOption{
			option("d30000000000000000000001", "Rye bread", 0), option("d30000000000000000000002", "Potatoes", 260)}},
		{ID: "b20000000000000000000003", Name: "Choose a side", Min: 1, Max: 1, MaxEach: 1, Requires: []string{}, Standard: "d30000000000000000000003", Options: []DishOption{
			option("d30000000000000000000003", "Coleslaw", 0), option("d30000000000000000000004", "Soup", 200)}},
		{ID: "b20000000000000000000004", Name: "Extras", Max: 5, MaxEach: 3, Requires: []string{}, Options: []DishOption{
			option("730531f8cf5dc4722acf2c51", "Cherry tomatoes", 50), option("88c0a6ea5faa3d99797dc521", "Feta", 80), option("adf65d9f888c7c62a338fb3a", "Olives", 60)}},
		{ID: "b20000000000000000000005", Name: "Cooked how?", Min: 1, Max: 1, MaxEach: 1, Requires: []string{quinoa}, Standard: "d30000000000000000000005", Options: []DishOption{
			option("d30000000000000000000005", "Soft", 0), option("d30000000000000000000006", "Firm", 0)}},
		{ID: "b20000000000000000000006", Name: "Dressings", Max: 3, MaxEach: 1, Free: 1, Requires: []string{}, Options: []DishOption{
			option("d30000000000000000000007", "Vinaigrette", 100), option("d30000000000000000000008", "Yoghurt", 100), option("d30000000000000000000009", "No dressing", 0)}},
	}
}

func TestItemOptionGroupsComeFromBothItemCalls(t *testing.T) {
	c, _ := serve(t, "item_search.json")
	found, err := c.SearchItems(t.Context(), "t", "shop", "EUR", "salad")
	if err != nil {
		t.Fatal(err)
	}
	byID, err := c.ItemsByID(t.Context(), "t", "shop", "EUR", []string{saladID})
	if err != nil {
		t.Fatal(err)
	}
	for _, items := range [][]Item{found, byID} {
		n := 0
		for _, it := range items {
			if !it.NeedsOptions {
				continue
			}
			n++
			if it.OptionsUnreadable || !reflect.DeepEqual(it.Groups, saladGroups()) {
				t.Errorf("unreadable %v, groups %+v", it.OptionsUnreadable, it.Groups)
			}
		}
		if n != 1 {
			t.Errorf("%d dishes with options", n)
		}
	}
}

// answer is a dish with one group beside a plain item; old is replaced by new to spoil it.
func answer(t *testing.T, old, new string) []Item {
	t.Helper()
	body := `{"items":[{"id":"dish","price":500,"options":[{"id":"g","option_id":"o","prerequisite_values":[],"multi_choice_config":{"total_range":{"min":1,"max":1},"max_single_selections":1,"free_selections":0}}]},{"id":"plain","price":5,"options":[]}],
	 "options":[{"id":"o","type":"choice","default_value":"v","values":[{"id":"v","price":30,"deposit":null}]}]}`
	if !strings.Contains(body, old) {
		t.Fatalf("%q is not in the answer", old)
	}
	body = strings.Replace(body, old, new, 1)
	c := testClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
	items, err := c.SearchItems(t.Context(), "t", "shop", "EUR", "x")
	if err != nil || len(items) != 2 {
		t.Fatalf("%+v %v", items, err)
	}
	return items
}

func TestItemOptionsThatCannotBeReadAreMarkedAndNeverGuessed(t *testing.T) {
	for name, tc := range map[string][2]string{
		"no price":                 {`"price":30,`, ``},
		"null price":               {`"price":30`, `"price":null`},
		"price as text":            {`"price":30`, `"price":"30"`},
		"negative price":           {`"price":30`, `"price":-30`},
		"no list for the group":    {`"id":"o",`, `"id":"other",`},
		"no list at all":           {`"options":[{"id":"o",`, `"elsewhere":[{"id":"o",`},
		"lists not a list":         {`"options":[{"id":"o",`, `"options":7,"elsewhere":[{"id":"o",`},
		"list there twice":         {`"options":[{"id":"o",`, `"options":[{"id":"o"},{"id":"o",`},
		"no values":                {`[{"id":"v","price":30,"deposit":null}]`, `[]`},
		"value twice":              {`"deposit":null}`, `"deposit":null},{"id":"v","price":0}`},
		"value without id":         {`{"id":"v",`, `{`},
		"group without id":         {`"id":"g",`, ``},
		"no least":                 {`"min":1,`, ``},
		"no most":                  {`,"max":1`, ``},
		"least above most":         {`"min":1`, `"min":2`},
		"no most of one":           {`"max_single_selections":1,`, ``},
		"no free count":            {`,"free_selections":0`, ``},
		"negative free":            {`"free_selections":0`, `"free_selections":-1`},
		"prerequisites not a list": {`"prerequisite_values":[]`, `"prerequisite_values":"v"`},
		"prerequisites missing":    {`"prerequisite_values":[],`, ``},
		"prerequisites null":       {`"prerequisite_values":[]`, `"prerequisite_values":null`},
		"deposit without amount":   {`"deposit":null`, `"deposit":{"label":"x"}`},
		"deposit as text":          {`"deposit":null`, `"deposit":"15"`},
		"negative deposit":         {`"deposit":null`, `"deposit":{"amount":-15}`},
		"groups not a list":        {`"options":[{"id":"g"`, `"options":7,"elsewhere":[{"id":"g"`},
	} {
		t.Run(name, func(t *testing.T) {
			items := answer(t, tc[0], tc[1])
			if d := items[0]; !d.NeedsOptions || !d.OptionsUnreadable || d.Groups != nil {
				t.Errorf("dish %+v", d)
			}
			if p := items[1]; p.NeedsOptions || p.OptionsUnreadable {
				t.Errorf("plain item %+v", p)
			}
		})
	}
}

func TestAnOptionListThatComesTwiceTheSameIsStillRead(t *testing.T) {
	const list = `{"id":"o","type":"choice","values":[{"id":"v","price":30,"deposit":null}]}`
	for name, lists := range map[string]string{
		"twice the same":             list + "," + list,
		"twice the same, then other": list + "," + list + `,{"id":"o"}`,
	} {
		t.Run(name, func(t *testing.T) {
			m := valuesByID(json.RawMessage("[" + lists + "]"))
			if same := !strings.Contains(name, "other"); (m["o"] != nil) != same {
				t.Errorf("list %+v", m["o"])
			}
		})
	}
}

func TestItemStandardOptionNeedsAChoiceOfExactlyOne(t *testing.T) {
	for name, tc := range map[string]struct{ old, new, want string }{
		"choice":                        {`"type":"choice"`, `"type":"choice"`, "v"},
		"multi_choice with one pick":    {`"type":"choice"`, `"type":"multi_choice"`, ""},
		"default that is not offered":   {`"default_value":"v"`, `"default_value":"gone"`, ""},
		"default of an unexpected form": {`"default_value":"v"`, `"default_value":7`, ""},
		"a choice that may be skipped":  {`"min":1`, `"min":0`, ""},
		"a choice of exactly two":       {`"min":1,"max":1`, `"min":2,"max":2`, ""},
		"a choice of one to three":      {`"max":1`, `"max":3`, ""},
	} {
		d := answer(t, tc.old, tc.new)[0]
		if len(d.Groups) != 1 || d.Groups[0].Standard != tc.want {
			t.Errorf("%s: %+v", name, d)
		}
	}
}

func TestItemOptionDepositIsKeptAndSentOnlyWhereAsked(t *testing.T) {
	d := answer(t, `"deposit":null`, `"deposit":{"amount":15,"label":"x"}`)[0]
	if len(d.Groups) != 1 || d.Groups[0].Options[0].Deposit != 15 {
		t.Fatalf("%+v", d)
	}
	c := Choices{{ID: "g", Picks: []Pick{{"v", 1}}}}
	for want, priced := range map[string]func([]OptionGroup) (json.RawMessage, error){
		`[{"id":"g","values":[{"id":"v","count":1,"price":30}]}]`:              c.Priced,
		`[{"id":"g","values":[{"id":"v","count":1,"price":30,"deposit":15}]}]`: c.PricedWithDeposits,
	} {
		if got, err := priced(d.Groups); err != nil || string(got) != want {
			t.Errorf("%s %v, want %s", got, err, want)
		}
	}
}

func TestChoicesNothingChosen(t *testing.T) {
	for _, raw := range []string{``, `null`, `[]`, `[{"id":"g","values":[]}]`, `[{"id":"g","values":[{"id":"v","count":0}]}]`} {
		c, err := ParseChoices(json.RawMessage(raw))
		if err != nil || len(c) != 0 || c.Key() != "[]" {
			t.Errorf("%q: %v %v", raw, c, err)
		}
	}
}

func TestChoicesThatCannotBeReadAreAnError(t *testing.T) {
	for _, raw := range []string{
		`{}`, `7`, `[null]`, `["g"]`, `[{"values":[]}]`, `[{"id":"g"}]`, `[{"id":"g","values":null}]`,
		`[{"id":"g","values":[null]}]`, `[{"id":"g","values":[{"count":1}]}]`, `[{"id":"g","values":[{"id":"v"}]}]`,
		`[{"id":"g","values":[{"id":"v","count":-1}]}]`, `[{"id":"g","values":[{"id":"v","count":"1"}]}]`,
		`[{"id":"g","values":[{"id":"v","count":1.5}]}]`, `[{"id":"g","values":[{"id":"v","count":9000000000}]}]`,
		`[{"id":"g","values":[{"id":"v","count":1,"options":[]}]}]`, `[{"id":"g","picks":[],"values":[]}]`,
		`[] []`, `[`,
	} {
		if c, err := ParseChoices(json.RawMessage(raw)); err == nil {
			t.Errorf("%s: read as %v", raw, c)
		}
	}
}

func TestChoicesKeyIgnoresOrderPriceAndSplitPicks(t *testing.T) {
	key := func(raw string) string {
		c, err := ParseChoices(json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		return c.Key()
	}
	a := key(`[{"id":"h","values":[{"id":"z","count":1}]},{"id":"g","values":[{"id":"w","count":1},{"id":"v","count":2,"price":30}]}]`)
	b := key(`[{"id":"g","values":[{"id":"v","count":1},{"id":"w","count":1}]},{"id":"e","values":[]},{"id":"g","values":[{"id":"v","count":1}]},{"id":"h","values":[{"id":"z","count":1}]}]`)
	if a != b {
		t.Errorf("%s != %s", a, b)
	}
	if c := key(`[{"id":"g","values":[{"id":"v","count":1},{"id":"w","count":1}]},{"id":"h","values":[{"id":"z","count":1}]}]`); c == a {
		t.Errorf("another count gave the same key %s", c)
	}
}

func TestChoicesPricedSendsUnitPricesInMenuOrder(t *testing.T) {
	c := Choices{
		{ID: "b20000000000000000000006", Picks: []Pick{{"d30000000000000000000008", 1}, {"d30000000000000000000007", 1}}},
		{ID: "b20000000000000000000004", Picks: []Pick{{"88c0a6ea5faa3d99797dc521", 2}}},
	}
	got, err := c.Priced(saladGroups())
	want := `[{"id":"b20000000000000000000004","values":[{"id":"88c0a6ea5faa3d99797dc521","count":2,"price":80}]},` +
		`{"id":"b20000000000000000000006","values":[{"id":"d30000000000000000000007","count":1,"price":100},{"id":"d30000000000000000000008","count":1,"price":100}]}]`
	if err != nil || string(got) != want {
		t.Errorf("%s %v", got, err)
	}
	if got, err := (Choices{}).Priced(saladGroups()); err != nil || string(got) != `[]` {
		t.Errorf("nothing chosen: %s %v", got, err)
	}
}

func TestChoicesPricedRefusesWhatTheItemDoesNotHave(t *testing.T) {
	for name, c := range map[string]Choices{
		"unknown option":          {{ID: "b20000000000000000000004", Picks: []Pick{{"gone", 1}}}},
		"unknown group":           {{ID: "gone", Picks: []Pick{{"88c0a6ea5faa3d99797dc521", 1}}}},
		"option of another group": {{ID: "b20000000000000000000006", Picks: []Pick{{"88c0a6ea5faa3d99797dc521", 1}}}},
		"a count below nothing":   {{ID: "b20000000000000000000004", Picks: []Pick{{"88c0a6ea5faa3d99797dc521", -1}}}},
	} {
		if got, err := c.Priced(saladGroups()); err == nil {
			t.Errorf("%s: sent %s", name, got)
		}
	}
}
