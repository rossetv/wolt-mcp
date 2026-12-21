package devwolt

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func orderBody() string {
	return `{"venue_id":"` + northside + `","currency":"EUR","end_amount":1234,"client_pre_estimate":"20-30","items":[{"id":"` + milk + `","count":2}]}`
}

func TestPurchaseConfirmsAndEntersTheHistory(t *testing.T) {
	e := newEnv(t)
	code, out := e.authed("POST", "/v2/purchases", orderBody())
	res, _ := out["results"].(map[string]any)
	if code != 200 || res["status"] != "received" || res["amount"] != float64(1234) {
		t.Fatalf("answer = %d %v", code, out)
	}
	if len(e.s.Purchases()) != 1 || len(e.s.orders) != 1 {
		t.Fatalf("%d purchases, %d orders", len(e.s.Purchases()), len(e.s.orders))
	}
}

func TestPurchaseModesAnswerWithoutAnOrder(t *testing.T) {
	for mode, want := range map[PurchaseMode]int{PurchaseCardConfirmation: 200, PurchaseRefused: 422} {
		e := newEnv(t)
		e.s.SetPurchaseMode(mode)
		code, out := e.authed("POST", "/v2/purchases", orderBody())
		if code != want || out["results"] != nil || len(e.s.orders) != 0 {
			t.Fatalf("mode %d: %d %v, %d orders", mode, code, out, len(e.s.orders))
		}
	}
}

func TestPurchaseTimeoutModeNeverAnswers(t *testing.T) {
	e := newEnv(t)
	e.s.SetPurchaseMode(PurchaseTimeout)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", e.url+"/v2/purchases", strings.NewReader(orderBody()))
	req.Header.Set("Authorization", "Bearer "+e.tok)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatal("answered")
	}
	if len(e.s.Purchases()) != 1 {
		t.Fatal("the request did not arrive")
	}
}

func TestConsentCheckAsksForTheWordsSet(t *testing.T) {
	e := newEnv(t)
	e.s.RequireConsent("Accept the terms")
	_, out := e.authed("POST", "/v1/post-checkout-config", `{"venue_id":"`+northside+`"}`)
	if got, _ := out["required_consents"].([]any); len(got) != 1 {
		t.Fatalf("answer = %v", out)
	}
}

func TestOrdersAndPurchasesKeepOnlyTheNewest(t *testing.T) {
	e := newEnv(t)
	var last string
	for i := 0; i < maxKept+20; i++ {
		last = e.s.AddOrder(northside, map[string]int{milk: 1}, "", time.Now())
		e.s.desk.mu.Lock()
		e.s.desk.received = append(e.s.desk.received, []byte("x"))
		e.s.desk.mu.Unlock()
	}
	if code, _ := e.authed("POST", "/v2/purchases", orderBody()); code != 200 {
		t.Fatalf("purchase answered %d", code)
	}
	if n := len(e.s.Purchases()); n != maxKept {
		t.Fatalf("kept %d purchases, want %d", n, maxKept)
	}
	if n := len(e.s.orders); n != maxKept {
		t.Fatalf("kept %d orders, want %d", n, maxKept)
	}
	if e.s.orders[len(e.s.orders)-2].id != last {
		t.Fatalf("the newest orders were not the ones kept")
	}
}
