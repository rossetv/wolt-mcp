# wolt-mcp

An MCP server that lets Claude do your [Wolt](https://wolt.com) grocery shopping: find stores, search items,
look at pictures, fill baskets and read Wolt's exact bill. It can also place the order, but only if you turn
that on, and each person opts in.

```
You, in Claude:   "Milk, eggs, a loaf and a kilo of apples from a supermarket near home."
Claude:           find_stores -> search_items (all four at once) -> update_basket -> view_baskets
Claude replies:   the basket, Wolt's bill (items, bag, small order fee, delivery, total),
                  how far you are from the minimum order, and a link
You tap the link: the Wolt app opens on that store, basket waiting. You pay there.
```

Unofficial and not affiliated with Wolt. Wolt has no public consumer API: this talks to the same web API
wolt.com uses, which can change or break without notice. Wolt's terms may forbid automation and may suspend an
account that uses it. Use it at your own risk, on your own account.

## What it does not do

- It never pays unless ordering is switched on (see [Ordering](#ordering)). By default Claude stops at a
  ready basket and you pay in the Wolt app.
- No scheduled delivery, pickup, cash, credits or promo codes, no items that need options chosen (add those
  in the Wolt app), and no new Wolt accounts.
- Wolt's raw errors, sign-in links, cookies and tokens never go to Claude.
- Whoever runs the server can act as any person who linked an account to it. Run it for people you trust.

## Tools

| Tool | What it does |
|---|---|
| `find_stores` | Stores that deliver to your chosen address, open times, fee, rating, link to the store |
| `search_items` | A whole shopping list in one call; matches with price, stock and weight |
| `get_item_images` | Up to 6 item pictures Claude can see, with links |
| `view_baskets` | Your open baskets with Wolt's exact bill, notes and minimum-order gap |
| `update_basket` | Sets exact quantities (or grams); 0 removes a line; other lines stay |
| `clear_baskets` | Empties baskets; Claude asks first |
| `order_history` | Recent orders, with live status for those on their way |
| `track_order` | Live status, expected arrival, delivery code and a tracking link |
| `prepare_order` | Final bill and a short-lived single-use code (ordering on only) |
| `place_order` | Places and pays for the order (ordering on only) |
| `resolve_order` | Records whether an order of unclear outcome went through; never orders or pays (ordering on only) |
| `set_order_limit` | Sets your per-order spending limit (ordering on only) |

## Run it

Two ways. Both keep the encrypted sessions in a data folder and need a key file.

### On a server, for Claude on the web or phone

Claude's custom connector reaches `/mcp`; people link their Wolt account on the site at `/`. Both sit behind
[Cloudflare Access](https://developers.cloudflare.com/cloudflare-one/policies/access/), which decides who
may use it: the server keeps no list of users.

1. Make two Access applications on the same host, each with its own audience tag (the server refuses two the
   same, or a proof for one would open the other):

   | Application | Path | Who |
   |---|---|---|
   | site | `/` | everyone allowed to use it |
   | mcp | `/mcp` | the same people |

   Switch on **Managed OAuth** for the `/mcp` application (Zero Trust > Access controls > Applications >
   the `/mcp` application > Edit > Advanced settings), so Claude's connector can sign in.
2. Make the key (32 random bytes, as 64 hex characters or base64):
   ```
   openssl rand -hex 32 > deploy/wolt_mcp_key
   chmod 0400 deploy/wolt_mcp_key
   sudo chown 65532 deploy/wolt_mcp_key
   ```
   The container runs as user 65532 and Compose outside Swarm keeps the host file's owner and mode. Only
   where `chown` is not possible, use `chmod 0444`, which lets every user on the host read it. Keep the key
   out of backups of the data folder, and do not lose it: without it, every person must link again. If the
   key is not the one the accounts were made with, the log says how many records cannot be opened; each
   person starts again on their next visit. Those files are left out of the account cap and are never
   deleted for you: if the key was changed on purpose, delete them by hand; if not, put the right key back and
   they open again.
3. Fill in the settings:
   ```
   cp deploy/.env.example deploy/.env
   ```
4. Start it:
   ```
   docker compose -f deploy/docker-compose.example.yml up -d
   ```
   Use the image CI publishes, `ghcr.io/rossetv/wolt-mcp:latest`, or build your own with
   `docker build -t wolt-mcp .`. It serves plain HTTP on `127.0.0.1:8080`: point your proxy or tunnel there.
5. Each person opens the site, [links their Wolt account](#link-your-wolt-account), and adds
   `https://wolt.example.com/mcp` in Claude (Settings > Connectors > Add custom connector).

Settings, all with the prefix `WOLT_MCP_`. A missing or wrong one is named in the log (never its value) and
the server exits.

| Setting | Default | |
|---|---|---|
| `SITE_URL` | required | public address, lower case, no slash: `https://wolt.example.com` |
| `ACCESS_TEAM` | required | `your-team.cloudflareaccess.com` |
| `ACCESS_AUD_SITE` | required | audience tag of the site application (64 hex characters) |
| `ACCESS_AUD_MCP` | required | audience tag of the `/mcp` application |
| `LANGUAGE` | `en` | language code Wolt searches run in |
| `MAX_ACCOUNTS` | `5` | most accounts; stops a too-wide Access policy filling the server |
| `IDLE_DAYS` | `30` | an account unused this long stops being kept alive |
| `PURGE_DAYS` | `90` | and is deleted after this many days (more than `IDLE_DAYS`) |
| `DATA_DIR` | `/data` | where the encrypted accounts live |
| `KEY_FILE` | `/run/secrets/wolt_mcp_key` | the key file; must be outside `DATA_DIR` |
| `LISTEN` | `:8080` | site and `/mcp` |
| `HEALTH_LISTEN` | `127.0.0.1:8081` | health check; answers with counts only |
| `ORDERING` | `off` | `on` makes the ordering tools available |
| `QUOTE_SECONDS` | `300` | how long a prepared order's code stays valid (30 to 900) |

The image checks itself with `/wolt-mcp health`.

### On your own machine, for Claude Desktop or Claude Code

No site and no Access: one person, over stdio. Build it, link your account, then register it.

```
make build
bin/wolt-mcp link          # reads the sign-in link or cookie from stdin
claude mcp add wolt -- /full/path/to/bin/wolt-mcp stdio
```

For Claude Desktop, add the same command to `claude_desktop_config.json` under `mcpServers`. Data and the
key (created by `link`) live in two folders under your user config folder: `wolt-mcp` and, beside it,
`wolt-mcp-key`, so a copy of the data never carries the key. `WOLT_MCP_DATA_DIR` and `WOLT_MCP_KEY_FILE` move
them; the key file is refused inside the data folder. Pick the delivery address and card with `bin/wolt-mcp set address`,
`set card` and `set limit`. Ordering tools exist only if you start it with `WOLT_MCP_ORDERING=on`, which is
your opt-in; the limit is still required. Windows is not supported.

## Link your Wolt account

Wolt has no sign-in for third parties, so you give the server a session. Pasted values are treated like
passwords: never shown back, never logged, never cached by the browser.

On the site: ask wolt.com for a sign-in email, **copy the link from the email without opening it** (opening
it uses it up) and paste it into the page. Or paste the `__wrtoken` cookie from a browser that is signed in
to Wolt. In local mode, run `wolt-mcp link` and paste the same on standard input.

The server keeps the session fresh. If Wolt refuses it, the site shows "Sign-in expired" and every tool tells
you to link again. Unlinking deletes the stored session at once. On the site you also pick the delivery
address and the saved card, and copy the connector address.

## Ordering

Off unless the operator sets `WOLT_MCP_ORDERING=on`. Then each person must still switch it on for their own
account on the site and set a per-order limit; with no limit, ordering is refused.

1. `prepare_order` shows Wolt's final bill, the store, the card (label only), the address and the delivery
   time, and gives a single-use code. It refuses when the total is over your limit, the store is closed, a
   line is unavailable, or Wolt asks for anything beyond an acknowledgement.
2. Claude asks you to confirm that exact store and total. `place_order` takes the code, the store and the
   total, and refuses if any of them, or the basket, fees, card or address, changed since.
3. An order request is never sent twice. If its outcome is unknown, ordering at that store stays blocked, with
   no time limit, until it is settled: by the order's own details from Wolt, or by `resolve_order`, which
   Claude calls once it has found out from `order_history`, a Wolt email, a card transaction or what you saw in
   the Wolt app. Anything other than a clear success is reported as "finish this in the Wolt app".

Orders charge real money. You are responsible for what you let Claude do.

## Privacy

Each account is one file in the data folder, encrypted with the key (AES-256-GCM) and bound to its own name,
so it cannot be moved to another person's account. It holds the Wolt session, the chosen address and card
label, the ordering switch and limit, and recent order attempts. Logs identify a person only by a
short anonymous id, and carry no email, token, cookie or sign-in link. The data goes
nowhere but Wolt, Cloudflare's key endpoint, and Claude: what a tool returns (stores, baskets, orders) is held
by Anthropic under that person's Claude account and terms.

## Footprint

It is meant to idle at close to no CPU and a few tens of megabytes. The example Compose file caps the
container at 128 MB, half a CPU and 64 processes, and the image sets `GOMEMLIMIT=64MiB` so Go's garbage
collector works harder before the container limit is reached.

- Pictures are shrunk one at a time for the whole server, from sources of at most 4 megapixels and 2 MB.
- Wolt answers are read up to 8 MB, and connections to Wolt and its image servers keep at most 2 idle each.

Measured with `docker stats`: the production image is 23.9 MB on disk and used about 10 MiB when idle.
A scripted shopping session on the dev build peaked at about 13.5 MiB and 2.6% CPU.

## Work on it

```
go run ./cmd/dev
```

The whole app on `127.0.0.1` against a fake Wolt and a fake Access, so no real account, key or Cloudflare is
involved.

| | |
|---|---|
| `make dev` | the same as above |
| `make test` | go test |
| `make check` | secret scan, gofmt, vet, lint and tests |
| `make build` | builds `bin/wolt-mcp` |
| `make hooks` | runs `make check` before each push |

See [CONTRIBUTING.md](CONTRIBUTING.md), and [SECURITY.md](SECURITY.md) for reporting a vulnerability. Licensed
under the GNU GPL: see [LICENSE](LICENSE).
