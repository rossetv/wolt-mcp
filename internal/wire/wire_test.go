package wire

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/wolt-mcp/internal/access"
	"github.com/rossetv/wolt-mcp/internal/config"
	"github.com/rossetv/wolt-mcp/internal/devaccess"
	"github.com/rossetv/wolt-mcp/internal/devwolt"
	"github.com/rossetv/wolt-mcp/internal/vault"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

const team = "example.cloudflareaccess.com"

var (
	audiences = map[access.Part]string{access.Site: strings.Repeat("a", 64), access.MCP: strings.Repeat("c", 64)}
	pretend   *devaccess.Access
)

func TestMain(m *testing.M) {
	var err error
	if pretend, err = devaccess.New(team, audiences); err != nil {
		panic(err)
	}
	http.DefaultTransport = pretend
	os.Exit(m.Run())
}

func newApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	if err := vault.GenerateKeyFile(key); err != nil {
		t.Fatal(err)
	}
	fake := httptest.NewServer(devwolt.New(devwolt.Options{}))
	t.Cleanup(fake.Close)
	cfg := config.Config{Mode: config.Web, Site: "https://wolt.example.test", Team: team,
		AudienceSite: audiences[access.Site], AudienceMCP: audiences[access.MCP], Language: "en", MaxAccounts: 5,
		IdleAfter: time.Hour, PurgeAfter: 2 * time.Hour, DataDir: dir, KeyFile: key}
	var opts []wolt.Option
	for _, h := range []wolt.Host{wolt.HostRestaurant, wolt.HostConsumer, wolt.HostAuth, wolt.HostPayment} {
		opts = append(opts, wolt.WithBaseURL(h, fake.URL))
	}
	app, err := New(cfg, Options{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Wolt: opts})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func do(t *testing.T, h http.Handler, method, path, body, proof string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if proof != "" {
		req.Header.Set(access.Header, proof)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestHealthGivesCountsOnly(t *testing.T) {
	app := newApp(t)
	if err := app.Store.Create(app.Vault.AccountID("ann@example.test"), time.Now()); err != nil {
		t.Fatal(err)
	}
	w := do(t, app.Health(), "GET", "/health", "", "")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"accounts":1,"linked":0,"expired":0}` {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestMCPRefusesWithoutAProofAndServesToolsWithOne(t *testing.T) {
	app := newApp(t)
	web, err := app.Web()
	if err != nil {
		t.Fatal(err)
	}
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if w := do(t, web, "POST", "/mcp", list, ""); w.Code != http.StatusForbidden {
		t.Fatalf("no proof: got %d", w.Code)
	}
	p, err := pretend.Proof("ann@example.test", access.MCP)
	if err != nil {
		t.Fatal(err)
	}
	w := do(t, web, "POST", "/mcp", list, p)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "search") {
		t.Fatalf("with proof: got %d %.200s", w.Code, w.Body)
	}
}

func TestSiteRendersForASignedInPerson(t *testing.T) {
	app := newApp(t)
	web, err := app.Web()
	if err != nil {
		t.Fatal(err)
	}
	p, err := pretend.Proof("ann@example.test", access.Site)
	if err != nil {
		t.Fatal(err)
	}
	w := do(t, web, "GET", "/", "", p)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "<html") {
		t.Fatalf("got %d %.200s", w.Code, w.Body)
	}
	if n, _ := app.Store.Counts(); n.Accounts != 1 {
		t.Fatalf("the first visit should make the account: %+v", n)
	}
}

func TestSettingsAndLimitAreSavedAndChecked(t *testing.T) {
	app := newApp(t)
	id := app.Vault.AccountID("ann@example.test")
	if err := app.Store.Create(id, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := app.Deps.Accounts.SetLimit(t.Context(), id, wolt.Money{Amount: 0, Currency: "EUR"}); err == nil {
		t.Fatal("a zero limit must be refused")
	}
	if err := app.Deps.Accounts.SetLimit(t.Context(), id, wolt.Money{Amount: 2500, Currency: "EUR"}); err != nil {
		t.Fatal(err)
	}
	s, err := app.Deps.Accounts.Settings(t.Context(), id)
	if err != nil || s.Limit == nil || s.Limit.Amount != 2500 {
		t.Fatalf("got %+v %v", s, err)
	}
}

func TestAMissingKeyFileStopsTheStart(t *testing.T) {
	_, err := New(config.Config{Mode: config.Web, KeyFile: filepath.Join(t.TempDir(), "none")}, Options{})
	if err == nil {
		t.Fatal("expected an error")
	}
}
