package wire

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/wolt-mcp/internal/access"
	"github.com/rossetv/wolt-mcp/internal/accounts"
	"github.com/rossetv/wolt-mcp/internal/devwolt"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

func TestADishIsOrderedWithTheChoicesAndTotalThatWereApprovedAndNotAfterItsPriceRose(t *testing.T) {
	app, pretendWolt := newOrderingApp(t, true)
	web, err := app.Web()
	if err != nil {
		t.Fatal(err)
	}
	id := app.Vault.AccountID("ann@example.test")
	if err := app.Store.Create(id, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := app.Sessions.LinkWithCookie(t.Context(), id, devwolt.DevRefreshToken, nil); err != nil {
		t.Fatal(err)
	}
	if err := app.Store.Update(id, func(r *accounts.Record) error {
		r.Settings.Ordering, r.Settings.AddressID = true, "927c76a4ada7c8ed0fa75d89"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ok := func(name, args string) string {
		t.Helper()
		out, failed := tool(t, web, name, args)
		data, _ := json.Marshal(out)
		if failed {
			t.Fatalf("%s: %s", name, data)
		}
		return string(data)
	}
	ok("set_order_limit", `{"amount":"10000","currency":"eur"}`)
	ok("item_options", `{"store":"northside-market","item_ids":["a4f1c92e7b0d4e6f8a315c07"]}`)
	pick := func(group, option string) string {
		return `{"group":"1d90f4a2c7e34b58a0c6d20` + group + `","picks":[{"option":"c0b1a2d3e4f5061728394a` + option + `"}]}`
	}
	// Country potatoes and extra cheese are paid; the sauce is the standard one.
	options := strings.Join([]string{pick("1", "01"), pick("2", "03"), pick("3", "05"), pick("4", "07"), pick("5", "09"), pick("6", "12")}, ",")
	// Through the tool's own decoding, an empty list of options stays apart from none given.
	for options, want := range map[string]string{``: "needs options", `,"options":[]`: "more picks"} {
		if said := ok("update_basket", `{"store":"northside-market","lines":[{"item_id":"a4f1c92e7b0d4e6f8a315c07","quantity":1`+options+`}]}`); !strings.Contains(said, want) {
			t.Errorf("options %q: %s", options, said)
		}
	}
	added := ok("update_basket", `{"store":"northside-market","lines":[{"item_id":"a4f1c92e7b0d4e6f8a315c07","quantity":1,"options":[`+options+`]}]}`)
	quoted, failed := tool(t, web, "prepare_order", `{"store":"northside-market"}`)
	if failed {
		t.Fatalf("prepare: %v", quoted)
	}
	data, _ := json.Marshal(quoted)
	quote := string(data)
	approved, _ := json.Marshal(map[string]any{"code": quoted["code"], "store_id": quoted["store_id"], "total": quoted["total"]})
	for _, want := range []string{`"4790.00"`, "Country potatoes", "Sprite", "Ketchup", "Extra cheese", "No onion", `"260.00"`, `"230.00"`} {
		if !strings.Contains(added, want) || !strings.Contains(quote, want) {
			t.Errorf("%s is not in both answers:\n%s\n%s", want, added, quote)
		}
	}

	pretendWolt.SetOptionPrice("c0b1a2d3e4f5061728394a09", 30000)
	// Neither the order already approved nor a new quote may go by the old price.
	for _, call := range [][2]string{{"place_order", string(approved)}, {"prepare_order", `{"store":"northside-market"}`}} {
		p := toolText(t, web, call[0], call[1])
		for _, want := range []string{`"isError":true`, "4790.00", "4860.00", "update_basket"} {
			if !strings.Contains(p, want) {
				t.Errorf("%s: %s is not told: %s", call[0], want, p)
			}
		}
	}
	if n := len(pretendWolt.Purchases()); n != 0 {
		t.Fatalf("%d purchases", n)
	}
}

func TestADishOfAPastOrderGoesInTheBasketAgainWithTheOptionsTheHistoryShows(t *testing.T) {
	r := newIdentityRig(t, "")
	ann := identityAnn()
	r.link(t, ann)
	pick := func(group, option, count string) string {
		return `{"group":"1d90f4a2c7e34b58a0c6d20` + group + `","picks":[{"option":"c0b1a2d3e4f5061728394a` + option + `","count":` + count + `}]}`
	}
	options := strings.Join([]string{pick("1", "01", "1"), pick("2", "03", "1"), pick("3", "05", "1"), pick("4", "07", "1"), pick("5", "09", "2")}, ",")
	r.update(t, ann, func(rec *accounts.Record) { rec.Settings.Limit = &wolt.Money{Amount: 1000000, Currency: "EUR"} })
	r.call(t, ann, "update_basket", `{"store":"northside-market","lines":[{"item_id":"a4f1c92e7b0d4e6f8a315c07","quantity":1,"options":[`+options+`]}]}`)
	if placed := r.order(t, ann); placed["status"] != "placed" {
		t.Fatalf("place: %v", placed)
	}

	type pickOut struct {
		Option string `json:"option"`
		Count  int    `json:"count"`
	}
	type groupOut struct {
		Group string    `json:"group"`
		Picks []pickOut `json:"picks"`
	}
	var history struct {
		Orders []struct {
			Store string `json:"store"`
			Items []struct {
				ItemID   string     `json:"item_id"`
				Quantity int        `json:"quantity"`
				Options  []groupOut `json:"options"`
			} `json:"items"`
		} `json:"orders"`
	}
	raw, _ := json.Marshal(r.call(t, ann, "order_history", `{}`))
	for _, want := range []string{"Country potatoes", "Sprite", "Extra cheese", `"230.00"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("%s is not in the history: %s", want, raw)
		}
	}
	// What this keeps of a line is what order_history says to pass on.
	if err := json.Unmarshal(raw, &history); err != nil {
		t.Fatal(err)
	}
	past := history.Orders[0]
	again, _ := json.Marshal(map[string]any{"store": past.Store, "lines": past.Items[:1]})
	answer, _ := json.Marshal(r.call(t, ann, "update_basket", string(again)))
	for _, want := range []string{`"result":"added"`, "Country potatoes", "Sprite", "Extra cheese", `"5020.00"`} {
		if !strings.Contains(string(answer), want) {
			t.Errorf("%s is not in the basket: %s\nsent %s", want, answer, again)
		}
	}
}

// toolText is the sentence of a tool's answer, which is all a failed one has.
func toolText(t *testing.T, web http.Handler, name, args string) string {
	t.Helper()
	p, err := pretend.Proof("ann@example.test", access.MCP)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
	return do(t, web, "POST", "/mcp", body, p).Body.String()
}
