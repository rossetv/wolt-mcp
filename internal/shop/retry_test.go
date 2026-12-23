package shop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

const comboID = "a4f1c92e7b0d4e6f8a315c07"

// devMeal is the stand-in's combo with this drink.
func devMeal(drink string) *wolt.Choices {
	const g = "1d90f4a2c7e34b58a0c6d20"
	const v = "c0b1a2d3e4f5061728394a"
	c := choose(in(g+"1", v+"01"), in(g+"2", v+"02"), in(g+"3", drink), in(g+"4", v+"07"))
	return &c
}

const (
	cola   = "c0b1a2d3e4f5061728394a04"
	sprite = "c0b1a2d3e4f5061728394a05"
	fanta  = "c0b1a2d3e4f5061728394a06"
)

// held is each basket line's id and count, sorted.
func held(b wolt.Basket) []string {
	var out []string
	for _, l := range b.Items {
		out = append(out, LineID(l.ID, l.Options)+" "+string(rune('0'+l.Count)))
	}
	slices.Sort(out)
	return out
}

func TestUpdateRetriedAfterItsWriteDoesNotApplyTheChangeAgain(t *testing.T) {
	t.Parallel()
	refuseNextRead, writes := false, 0
	var e env
	e = newEnvVia(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r)
			if r.URL.Path == "/order-xp/v1/baskets" {
				writes++
				if refuseNextRead {
					refuseNextRead = false
					e.fake.FailNext("/order-xp/web/v1/pages/baskets", http.StatusUnauthorized)
				}
			}
		})
	})
	ctx := context.Background()
	b, _, err := Update(ctx, e.c, e.tok, "a", venue, []Line{
		{ItemID: comboID, Quantity: 1, Options: devMeal(sprite)}, {ItemID: comboID, Quantity: 2, Options: devMeal(cola)}})
	if err != nil || len(b.Items) != 2 {
		t.Fatalf("%v %+v", err, b)
	}
	spriteID, colaID := LineID(comboID, b.Items[0].Options), LineID(comboID, b.Items[1].Options)
	req := []Line{
		{LineID: spriteID, KeepQuantity: true, Options: devMeal(cola)},
		{LineID: colaID, KeepQuantity: true, Options: devMeal(fanta)},
	}
	refuseNextRead = true
	_, first, err := Update(ctx, e.c, e.tok, "a", venue, req)
	if !errors.Is(err, wolt.ErrUnauthorized) || len(first) != 2 {
		t.Fatalf("first attempt: %v %+v", err, first)
	}
	after := held(e.basket(t))
	b, again, err := Update(ctx, e.c, e.tok, "a", venue, req)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{LineID(comboID, mustJSON(t, devMeal(cola))) + " 1", LineID(comboID, mustJSON(t, devMeal(fanta))) + " 2"}
	slices.Sort(want)
	if got := held(b); !slices.Equal(got, want) || !slices.Equal(after, want) || writes != 2 {
		t.Errorf("basket %v after %v, want %v, %d writes", got, after, want, writes)
	}
	if again[0].Result != Updated || again[1].Result != Updated || again[1].LineID != first[1].LineID {
		t.Errorf("outcomes of the retry: %+v", again)
	}
}

func TestUpdateJoinsOptionPricesIntoLinesNobodyNamed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := Update(ctx, e.c, e.tok, "a", venue, []Line{{ItemID: comboID, Quantity: 1, Options: devMeal(sprite)}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Update(ctx, e.c, e.tok, "a", venue, []Line{{ItemID: milkID, Quantity: 1}}); err != nil {
		t.Fatal(err)
	}
	writes := e.fake.BasketWrites()
	if last := string(writes[len(writes)-1]); !strings.Contains(last, `"id":"`+sprite+`","count":1,"price":0`) {
		t.Errorf("written: %s", last)
	}
}

func mustJSON(t *testing.T, c *wolt.Choices) []byte {
	t.Helper()
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Wolt stops answering for the combo, which is in the basket with its options.
func TestUpdateNeedsOnlyTheItemsItsOwnEntriesAskAbout(t *testing.T) {
	t.Parallel()
	broken := false
	e := newEnvVia(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if broken && strings.HasSuffix(r.URL.Path, "/assortment/items") {
				body, _ := io.ReadAll(r.Body)
				if bytes.Contains(body, []byte(comboID)) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(body))
			}
			next.ServeHTTP(w, r)
		})
	})
	ctx := context.Background()
	b, _, err := Update(ctx, e.c, e.tok, "a", venue, []Line{{ItemID: comboID, Quantity: 1, Options: devMeal(sprite)}, {ItemID: ryeID, Quantity: 1}})
	if err != nil {
		t.Fatal(err)
	}
	meal := LineID(comboID, b.Items[0].Options)
	broken = true
	for name, req := range map[string]Line{
		"adding another dish": {ItemID: milkID, Quantity: 1},
		"removing one":        {ItemID: ryeID},
	} {
		_, out, err := Update(ctx, e.c, e.tok, "a", venue, []Line{req})
		if err != nil || !out[0].Result.Changed() {
			t.Fatalf("%s: %v %+v", name, err, out)
		}
		writes := e.fake.BasketWrites()
		if last := string(writes[len(writes)-1]); !strings.Contains(last, `"id":"`+sprite+`"`) || strings.Contains(last, `"price":0`) {
			t.Errorf("%s: the combo was not resent as read: %s", name, last)
		}
	}
	if _, _, err := Update(ctx, e.c, e.tok, "a", venue, []Line{{LineID: meal, Quantity: 2}}); err == nil {
		t.Error("a change of the combo went ahead without the combo")
	}
	if _, out, err := Update(ctx, e.c, e.tok, "a", venue, []Line{{LineID: meal}}); err != nil || out[0].Result != Removed {
		t.Errorf("removing the combo: %v %+v", err, out)
	}
}
