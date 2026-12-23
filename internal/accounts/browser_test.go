package accounts

import (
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
