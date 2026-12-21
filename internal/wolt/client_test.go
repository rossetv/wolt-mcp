package wolt

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func testClient(t *testing.T, h http.HandlerFunc, opts ...Option) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	all := []Option{WithLimiter(NewLimiter(1000, 1000, time.Now))}
	for _, h := range []Host{HostRestaurant, HostConsumer, HostAuth, HostPayment} {
		all = append(all, WithBaseURL(h, srv.URL))
	}
	return New(append(all, opts...)...)
}

func get(c *Client) error {
	var out struct{ A int }
	return c.Do(context.Background(), Request{
		Method: "GET", Host: HostRestaurant, Path: "/v2/delivery/info",
		Query: url.Values{"lat": {"12.34567"}}, Token: "secret-token-value",
	}, &out)
}

func TestDoSendsTokenAndDecodes(t *testing.T) {
	var auth, lang string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		auth, lang = r.Header.Get("Authorization"), r.Header.Get("Accept-Language")
		_, _ = w.Write([]byte(`{"A":7}`))
	}, WithLanguage("fi"))
	var out struct{ A int }
	err := c.Do(context.Background(), Request{Method: "GET", Host: HostRestaurant, Path: "/v2/delivery/info", Token: "tok"}, &out)
	if err != nil || out.A != 7 || auth != "Bearer tok" || lang != "fi" {
		t.Fatalf("err=%v out=%v auth=%q lang=%q", err, out, auth, lang)
	}
}

func TestDoErrors(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		check   func(error) bool
	}{
		{"401", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }, func(e error) bool { return errors.Is(e, ErrUnauthorized) }},
		{"500", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(502) }, isTransient},
		{"403 firewall", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }, isTransient},
		{"html body", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>blocked</html>")) }, isTransient},
		{"redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://elsewhere.test/x", http.StatusFound)
		}, isTransient},
		{"404", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }, func(e error) bool { var s *StatusError; return errors.As(e, &s) }},
		{"too large", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"A":"` + strings.Repeat("x", answerLimit) + `"}`))
		}, isTransient},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := get(testClient(t, tc.handler))
			if err == nil || !tc.check(err) {
				t.Fatalf("unexpected error %v", err)
			}
			for _, bad := range []string{"secret-token-value", "12.34567", "http", "blocked", "elsewhere"} {
				if strings.Contains(err.Error(), bad) {
					t.Fatalf("error leaks %q: %v", bad, err)
				}
			}
		})
	}
}

func isTransient(e error) bool { var t *TransientError; return errors.As(e, &t) }

func TestDoConnectionErrorHoldsNoURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL
	srv.Close()
	c := New(WithBaseURL(HostRestaurant, base), WithLimiter(NewLimiter(100, 100, time.Now)))
	err := get(c)
	if !isTransient(err) || strings.Contains(err.Error(), "12.34567") || strings.Contains(err.Error(), "http://") {
		t.Fatalf("got %v", err)
	}
}

func TestDoRefusesOutsideAllowlist(t *testing.T) {
	hit := false
	c := testClient(t, func(http.ResponseWriter, *http.Request) { hit = true })
	err := c.Do(context.Background(), Request{Method: "POST", Host: HostRestaurant, Path: "/v2/purchases"}, nil)
	var refused *RefusedError
	if !errors.As(err, &refused) || hit {
		t.Fatalf("err=%v hit=%v", err, hit)
	}
	err = testClient(t, func(http.ResponseWriter, *http.Request) { hit = true }, WithOrdering()).
		Do(context.Background(), Request{Method: "POST", Host: HostRestaurant, Path: "/v2/purchases"}, nil)
	if err != nil || !hit {
		t.Fatalf("ordering client should send: %v", err)
	}
}

func TestDoDecodeFailures(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		transient bool
	}{
		{"truncated body is transient", `{"A":`, true},
		{"wrong type is definite", `{"A":"seven"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := get(testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			if err == nil || isTransient(err) != tc.transient {
				t.Fatalf("transient=%v, got %v", tc.transient, err)
			}
		})
	}
}

func TestStatusErrorKeepsACappedBodyAndWords(t *testing.T) {
	err := get(testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(422)
		_, _ = w.Write([]byte(`{"message":"Card declined","pad":"` + strings.Repeat("x", 9000) + `"}`))
	}))
	var se *StatusError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v", err)
	}
	if len(se.Body) != errorBodyLimit {
		t.Fatalf("body kept %d bytes, want %d", len(se.Body), errorBodyLimit)
	}
	if strings.Contains(err.Error(), "declined") {
		t.Fatalf("Error leaks the body: %v", err)
	}
	if se.Words() != "" {
		t.Fatalf("a cut body is not JSON, words = %q", se.Words())
	}
	if w := (&StatusError{Body: []byte(`{"msg":"Card declined"}`)}).Words(); w != "Card declined" {
		t.Fatalf("words = %q", w)
	}
}
