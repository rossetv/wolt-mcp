package accounts

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/wolt-mcp/internal/vault"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

const madeUpAgent = "Mozilla/5.0 (X11; Linux x86_64) Example/1.0"

func madeUpBrowser() Browser {
	return Browser{UserAgent: madeUpAgent, Language: "en-GB", ScreenWidth: 1000, ScreenHeight: 700, ColorDepth: 24,
		TimeZoneOffset: -60, Brands: `"Example";v="1"`, Mobile: "?0", Platform: `"Linux"`}
}

func TestCleanBrowserKeepsAGoodBrowser(t *testing.T) {
	got, ok := CleanBrowser(madeUpBrowser())
	if !ok || got != madeUpBrowser() {
		t.Fatalf("ok=%v got %+v", ok, got)
	}
}

func TestCleanBrowserRefusesWhatIsNotABrowsersUserAgent(t *testing.T) {
	for _, ua := range []string{"", "curl/8.0", "Mozilla/5.0 a\r\nX-Injected: 1", "Mozilla/5.0 é", "Mozilla/5.0 " + strings.Repeat("a", 512)} {
		b := madeUpBrowser()
		b.UserAgent = ua
		if _, ok := CleanBrowser(b); ok {
			t.Errorf("%q was accepted", ua)
		}
	}
}

func TestCleanBrowserReplacesWhatCannotBeSent(t *testing.T) {
	std := wolt.Standard(time.Now()).Browser
	for name, spoil := range map[string]func(*Browser){
		"no width":    func(b *Browser) { b.ScreenWidth = 0 },
		"huge height": func(b *Browser) { b.ScreenHeight = 16385 },
		"deep colour": func(b *Browser) { b.ColorDepth = 65 },
		"far zone":    func(b *Browser) { b.TimeZoneOffset = -841 },
	} {
		b := madeUpBrowser()
		spoil(&b)
		got, ok := CleanBrowser(b)
		if !ok || got.ScreenWidth != std.ScreenWidth || got.ScreenHeight != std.ScreenHeight ||
			got.ColorDepth != std.ColorDepth || got.TimeZoneOffset != std.TimeZoneOffset {
			t.Errorf("%s: ok=%v got %+v, want the standard browser's four numbers", name, ok, got)
		}
	}
	b := madeUpBrowser()
	b.Language, b.Platform = "en\nx", "\"a\"\n"
	got, ok := CleanBrowser(b)
	if !ok || got.Language != "" || got.Brands != "" || got.Mobile != "" || got.Platform != "" {
		t.Errorf("ok=%v got %+v, want the language and the three hints emptied", ok, got)
	}
}

func TestDeviceIDIsThePastedOneWhenThereIsOne(t *testing.T) {
	rec := Record{}
	own := DeviceID(&rec, "login")
	rec.Pasted = &PastedDevice{ID: "rjs-00000000-1111-4222-8333-444444444444"}
	if got := DeviceID(&rec, "login"); got != rec.Pasted.ID {
		t.Fatalf("got %q, want the pasted id", got)
	}
	rec.Pasted = nil
	if got := DeviceID(&rec, "login"); got != own {
		t.Fatalf("got %q, want the login's own id again", got)
	}
}

func TestARecordSavedWithoutTheBrowserFieldsStillLoads(t *testing.T) {
	s, _ := newStore(t)
	const id = "aa11bb22cc33dd44"
	sealed, err := s.v.Seal([]byte(`{"id":"`+id+`","state":"not_linked","settings":{}}`), []byte(id))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Create(id, noon); err != nil {
		t.Fatal(err)
	}
	if err := vault.WriteFileAtomic(s.path(id), sealed); err != nil {
		t.Fatal(err)
	}
	rec, err := s.Get(id)
	if err != nil || rec.Browser != nil || rec.ClientID != "" || rec.Pasted != nil {
		t.Fatalf("err=%v rec=%+v", err, rec)
	}
}

// What the client cuts from an answer is what the identity names, so echoed ids show what it named.
func TestAPersonsIdentityNamesTheirDeviceIdsAndNobodyElses(t *testing.T) {
	const (
		pasted = "rjs-00000000-0000-4000-8000-00000000000a"
		first  = "rjs-00000000-0000-4000-8000-00000000000b"
		second = "rjs-00000000-0000-4000-8000-00000000000c"
		theirs = "rjs-00000000-0000-4000-8000-00000000000d"
	)
	e := newEnv(t).linked(t)
	e.edit(t, e.id, func(r *Record) {
		r.Pasted = &PastedDevice{ID: pasted}
		r.Devices = map[string]string{"one login": first, "another": second}
	})
	const other = "bb22cc33dd44ee55"
	if err := e.store.Create(other, noon); err != nil {
		t.Fatal(err)
	}
	e.edit(t, other, func(r *Record) { r.Devices = map[string]string{"one login": theirs} })

	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"message": "` + pasted + " " + first + " " + second + " " + theirs + `"}`))
	}))
	t.Cleanup(echo.Close)
	client := wolt.New(wolt.WithBaseURL(wolt.HostRestaurant, echo.URL), wolt.WithClock(e.clk.Now))
	sess := NewSessions(e.store, client, Config{IdleAfter: time.Hour, PurgeAfter: 2 * time.Hour, Now: e.clk.Now})
	var out struct{ Message string }
	err := sess.WithSession(context.Background(), e.id, func(ctx context.Context, tok string) error {
		return client.Do(ctx, wolt.Request{Method: http.MethodGet, Host: wolt.HostRestaurant, Path: "/v2/delivery/info", Token: tok}, &out)
	})
	if err != nil || strings.TrimSpace(out.Message) != theirs {
		t.Fatalf("err=%v, the answer kept %q, want only the other person's id", err, out.Message)
	}
}
