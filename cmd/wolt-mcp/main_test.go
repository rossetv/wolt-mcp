package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rossetv/wolt-mcp/internal/accounts"
	"github.com/rossetv/wolt-mcp/internal/devwolt"
	"github.com/rossetv/wolt-mcp/internal/wire"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// localEnv points the local mode at a fresh folder and a pretend Wolt.
func localEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("WOLT_MCP_DATA_DIR", dir)
	t.Setenv("WOLT_MCP_KEY_FILE", filepath.Join(t.TempDir(), "key")) // beside the data, never inside it
	fake := httptest.NewServer(devwolt.New(devwolt.Options{}))
	t.Cleanup(fake.Close)
	var opts []wolt.Option
	for _, h := range []wolt.Host{wolt.HostRestaurant, wolt.HostConsumer, wolt.HostAuth, wolt.HostPayment} {
		opts = append(opts, wolt.WithBaseURL(h, fake.URL))
	}
	woltOptions = opts
	t.Cleanup(func() { woltOptions = nil })
	return dir
}

func TestLinkReadsStandardInputAndMakesTheKeyFile(t *testing.T) {
	localEnv(t)
	var out bytes.Buffer
	in := strings.NewReader("https://wolt.com/en/me/magic_login?token=" + devwolt.DevSignInToken + "\n")
	if err := run(t.Context(), []string{"link"}, in, &out, quiet); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "linked") {
		t.Fatalf("got %q", out.String())
	}
	st, err := os.Stat(os.Getenv("WOLT_MCP_KEY_FILE"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", st, err)
	}
	var lim bytes.Buffer
	if err := run(t.Context(), []string{"set", "limit", "25.50", "eur"}, nil, &lim, quiet); err != nil {
		t.Fatal(err)
	}
	var addrs bytes.Buffer
	if err := run(t.Context(), []string{"set", "address"}, nil, &addrs, quiet); err != nil || addrs.Len() == 0 {
		t.Fatalf("addresses: %q %v", addrs.String(), err)
	}
}

func TestLinkTakesNothingFromTheArguments(t *testing.T) {
	localEnv(t)
	err := run(t.Context(), []string{"link", "https://wolt.com/en/me/magic_login?token=" + devwolt.DevSignInToken}, strings.NewReader(""), io.Discard, quiet)
	if err == nil {
		t.Fatal("a link in the arguments must be refused")
	}
}

func TestLinkWithEmptyInputFailsBeforeAnythingIsCalled(t *testing.T) {
	localEnv(t)
	if err := run(t.Context(), []string{"link"}, strings.NewReader(" \n"), io.Discard, quiet); err == nil {
		t.Fatal("expected an error")
	}
}

func TestStdioRefusesWithoutAKeyFile(t *testing.T) {
	localEnv(t)
	if err := run(t.Context(), []string{"stdio"}, nil, io.Discard, quiet); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("got %v", err)
	}
}

func TestEveryProblemWithTheSettingsIsListed(t *testing.T) {
	for _, k := range []string{"SITE_URL", "ACCESS_TEAM", "ACCESS_AUD_SITE", "ACCESS_AUD_MCP"} {
		t.Setenv("WOLT_MCP_"+k, "")
	}
	err := run(t.Context(), nil, nil, io.Discard, quiet)
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, name := range []string{"SITE_URL", "ACCESS_TEAM", "ACCESS_AUD_SITE", "ACCESS_AUD_MCP"} {
		if !strings.Contains(err.Error(), "WOLT_MCP_"+name) {
			t.Errorf("missing %s in %v", name, err)
		}
	}
}

func TestUnknownCommandIsRefused(t *testing.T) {
	if err := run(t.Context(), []string{"frobnicate"}, nil, io.Discard, quiet); err == nil {
		t.Fatal("expected an error")
	}
}

func TestHealthIsWellOnlyOnAnOkAnswer(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer ok.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer bad.Close()
	if err := health(context.Background(), ok.URL); err != nil {
		t.Fatal(err)
	}
	if health(context.Background(), bad.URL) == nil {
		t.Fatal("503 must be unwell")
	}
}

func TestHealthURLReachesTheLoopbackWhateverTheListenerSays(t *testing.T) {
	for in, want := range map[string]string{
		"":               "http://127.0.0.1:8081/health",
		":9000":          "http://127.0.0.1:9000/health",
		"0.0.0.0:9000":   "http://127.0.0.1:9000/health",
		"127.0.0.1:8123": "http://127.0.0.1:8123/health",
	} {
		if got := healthURL(in); got != want {
			t.Errorf("%q: got %s", in, got)
		}
	}
}

func TestTheLocalOrderingSettingIsTheOnePersonsOptIn(t *testing.T) {
	for _, on := range []string{"on", "off"} {
		dir := localEnv(t)
		t.Setenv("WOLT_MCP_ORDERING", on)
		in := strings.NewReader("https://wolt.com/en/me/magic_login?token=" + devwolt.DevSignInToken + "\n")
		if err := run(t.Context(), []string{"link"}, in, io.Discard, quiet); err != nil {
			t.Fatal(err)
		}
		var got bool
		err := local(t.Context(), quiet, func(app *wire.App) error {
			s, err := app.Deps.Accounts.Settings(t.Context(), accounts.LocalID)
			got = s.Ordering
			if app.Deps.Ordering != (on == "on") || (app.Deps.Orders != nil) != (on == "on") {
				t.Errorf("%s: ordering %v, orders wired %v", on, app.Deps.Ordering, app.Deps.Orders != nil)
			}
			return err
		})
		if err != nil || got != (on == "on") {
			t.Errorf("%s in %s: person's ordering %v, err %v", on, dir, got, err)
		}
	}
}

func TestAKeyFileInsideTheDataFolderIsRefusedAndNoKeyIsMade(t *testing.T) {
	dir := localEnv(t)
	inside := filepath.Join(dir, "key")
	t.Setenv("WOLT_MCP_KEY_FILE", inside)
	in := strings.NewReader("https://wolt.com/en/me/magic_login?token=" + devwolt.DevSignInToken + "\n")
	if err := run(t.Context(), []string{"link"}, in, io.Discard, quiet); err == nil {
		t.Fatal("a key beside the accounts was accepted")
	}
	if _, err := os.Stat(inside); err == nil {
		t.Fatal("a key was made inside the data folder")
	}
}
