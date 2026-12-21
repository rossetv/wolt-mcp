// Package mcp lets each person's Claude search Wolt stores and build baskets in that person's own Wolt
// account, and, only where ordering is on, place an order they agreed to. Each call runs as the account of
// whoever the Access proof (or, in local mode, the one local account) names.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/wolt-mcp/internal/access"
	"github.com/rossetv/wolt-mcp/internal/accounts"
	"github.com/rossetv/wolt-mcp/internal/images"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

const (
	// maxBody is far more than any call to these tools needs.
	maxBody = 64 << 10
	// callTimeout bounds one tool call.
	callTimeout = 30 * time.Second
)

var errTimeout = errors.New("mcp: the call took too long")

// Deps is what the server needs; main wires the real ones.
// Pictures downloads and shrinks item pictures, one at a time; *images.Fetcher is it.
type Pictures interface {
	Allowed(rawURL string) error
	Fetch(ctx context.Context, rawURL string) (images.Image, error)
}

type Deps struct {
	Accounts Accounts
	Wolt     *wolt.Client // search, baskets and history
	Shop     Shop
	Orders   Orders // used only when Ordering is on
	IDs      AccountIDs
	Pictures Pictures        // the one shared picture fetcher
	Check    *access.Checker // web mode
	Site     string          // the site's address, told to people who must link
	Language string          // Wolt's language for links
	Ordering bool            // the ordering tools exist only when this is on
	Log      *slog.Logger
}

// registry is what a tools_*.go file registers into.
type registry struct {
	s *sdk.Server
	d *Deps
}

type callerKey struct{}

// groups lists the register functions of the tools that exist: the ordering ones only when ordering is on.
func groups(ordering bool, order func(*registry)) []func(*registry) {
	g := []func(*registry){registerCatalog, registerBasket, registerUpdate, registerHistory}
	if ordering {
		g = append(g, order)
	}
	return g
}

func newServer(d *Deps, cache *sdk.SchemaCache, gs []func(*registry)) *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "wolt", Title: "Wolt", Version: "1"},
		&sdk.ServerOptions{Instructions: instructions, SchemaCache: cache})
	r := &registry{s: s, d: d}
	for _, g := range gs {
		g(r)
	}
	s.AddReceivingMiddleware(logged(d.Log))
	return s
}

// Handler gives the handler for /mcp. Every request needs an Access proof for the mcp part with an email;
// anything else gets a 403 with an empty body. It never creates an account record.
func Handler(d *Deps) http.Handler { return handler(d, groups(d.Ordering, registerOrder)) }

func handler(d *Deps, gs []func(*registry)) http.Handler {
	cache := sdk.NewSchemaCache()
	served := sdk.NewStreamableHTTPHandler(func(r *http.Request) *sdk.Server {
		if _, ok := r.Context().Value(callerKey{}).(string); !ok {
			return nil
		}
		return newServer(d, cache, gs)
	}, &sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: maxBody})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		defer func() {
			if p := recover(); p != nil {
				d.Log.Error("mcp panic", "method", r.Method, "panic", fmt.Sprintf("%T", p))
				w.WriteHeader(http.StatusInternalServerError)
			}
		}()
		email, err := d.Check.Email(r.Header, access.MCP)
		if err != nil {
			d.Log.Warn("mcp refused", "method", r.Method, "status", http.StatusForbidden, "reason", err.Error())
			w.WriteHeader(http.StatusForbidden)
			return
		}
		ctx := context.WithValue(r.Context(), callerKey{}, d.IDs.AccountID(email))
		served.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RunStdio serves the one local account over standard input and output until it ends.
func RunStdio(ctx context.Context, d *Deps) error {
	s := newServer(d, sdk.NewSchemaCache(), groups(d.Ordering, registerOrder))
	return s.Run(context.WithValue(ctx, callerKey{}, accounts.LocalID), &sdk.StdioTransport{})
}

// Call is what a tool gets: who is asking, and the way to reach Wolt for them.
type Call struct {
	ID string
	d  *Deps
}

// Session runs fn with the caller's Wolt access token.
func (c *Call) Session(ctx context.Context, fn func(ctx context.Context, token string) error) error {
	return c.d.Accounts.WithSession(ctx, c.ID, fn)
}

// Settings gives the caller's saved choices.
func (c *Call) Settings(ctx context.Context) (accounts.Settings, error) {
	return c.d.Accounts.Settings(ctx, c.ID)
}

// Deps gives the wired services.
func (c *Call) Deps() *Deps { return c.d }

// readTool registers a tool that only reads. Its answer is a sentence, then the same as JSON.
func readTool[In any](r *registry, name, description string, run func(context.Context, *Call, In) (any, string, error)) {
	no := false
	add(r, &sdk.Tool{Name: name, Description: description, Annotations: &sdk.ToolAnnotations{
		ReadOnlyHint: true, IdempotentHint: true, DestructiveHint: &no, OpenWorldHint: &no,
	}}, run)
}

// writeTool registers a tool that changes something. destructive marks one that is hard to put back.
func writeTool[In any](r *registry, name, description string, destructive bool, run func(context.Context, *Call, In) (any, string, error)) {
	no := false
	add(r, &sdk.Tool{Name: name, Description: description, Annotations: &sdk.ToolAnnotations{
		ReadOnlyHint: false, DestructiveHint: &destructive, OpenWorldHint: &no,
	}}, run)
}

func add[In any](r *registry, tool *sdk.Tool, run func(context.Context, *Call, In) (any, string, error)) {
	d := r.d
	sdk.AddTool(r.s, tool, func(ctx context.Context, _ *sdk.CallToolRequest, in In) (*sdk.CallToolResult, any, error) {
		id, ok := ctx.Value(callerKey{}).(string)
		if !ok {
			return answer(problemText(errors.New("no caller"), d.Site), nil, true), nil, nil
		}
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		out, said, err := run(ctx, &Call{ID: id, d: d}, in)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				err = errTimeout
			}
			text := problemText(err, d.Site)
			return answer(text, map[string]string{"error": text}, true), nil, nil
		}
		return answer(said, out, false), out, nil
	})
}

func answer(said string, out any, failed bool) *sdk.CallToolResult {
	content := []sdk.Content{&sdk.TextContent{Text: said}}
	res := &sdk.CallToolResult{IsError: failed}
	if out != nil {
		data, err := json.Marshal(out)
		if err != nil {
			data = []byte(`{"error":"internal"}`)
		}
		res.StructuredContent = json.RawMessage(data)
		content = append(content, &sdk.TextContent{Text: string(data)})
	}
	res.Content = content
	return res
}

// logged writes one line for each call, with nothing that came from the person or Wolt.
func logged(log *slog.Logger) sdk.Middleware {
	return func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (res sdk.Result, err error) {
			start := time.Now()
			defer func() {
				if p := recover(); p != nil {
					log.Error("mcp panic", "method", method, "panic", fmt.Sprintf("%T", p))
					res, err = nil, errors.New("internal error")
				}
			}()
			res, err = next(ctx, method, req)
			attrs := []any{"method", method}
			if call, ok := req.(*sdk.CallToolRequest); ok {
				attrs = append(attrs, "tool", call.Params.Name)
			}
			status := "ok"
			if r, ok := res.(*sdk.CallToolResult); ok && r != nil && r.IsError {
				status = "tool-error"
			}
			if err != nil {
				status = "error"
			}
			log.Info("mcp", append(attrs, "status", status, "duration", time.Since(start).Round(time.Microsecond))...)
			return res, err
		}
	}
}
