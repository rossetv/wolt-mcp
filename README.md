# wolt-mcp

An MCP server that lets Claude do your [Wolt](https://wolt.com) grocery shopping, on claude.ai or the Claude
iPhone app: it finds stores, fills the basket, and you pay in the Wolt app, or let Claude order within a limit.

<p align="center"><img src="docs/how-it-fits.svg" alt="Claude reaches wolt-mcp's /mcp through Cloudflare Access; each person links their Wolt account at the site; wolt-mcp talks to Wolt, and the Wolt app shows the same basket." width="830"></p>

> [!WARNING]
> **Unofficial.** It uses Wolt's private web API, which can change without notice, and Wolt's terms forbid
> automated use: your account could be suspended. **Orders charge real money.** Ordering is off unless the
> server turns it on and each person switches it on at the site with a per-order limit.

## Tools

| Tool | What it does |
|---|---|
| `find_stores` | Stores that deliver to your address, with fees, hours and ratings |
| `search_items` | A whole shopping list in one call: price, stock, weight |
| `get_item_images` | Up to 6 item pictures |
| `view_baskets` | Your baskets with Wolt's exact bill and the minimum-order gap |
| `update_basket` / `clear_baskets` | Set quantities or grams; empty a basket (Claude asks first) |
| `order_history` / `track_order` | Recent orders, live status and arrival time |
| `prepare_order` → `place_order` | Shows the final bill, then orders and pays once you approve that store and total |
| `resolve_order` | Settles an order whose outcome was unclear; until then that store stays blocked |
| `set_order_limit` | Your per-order spending limit |

The last four exist only when ordering is on.

## Quick start

You need a host on a domain behind [Cloudflare Access](https://developers.cloudflare.com/cloudflare-one/policies/access/),
which decides who may use it. There is no user list in wolt-mcp.

1. In Cloudflare Zero Trust, add two Access applications on that host, for the path `/` and for `/mcp`,
   both allowing the same people. On the `/mcp` one, turn on **Managed OAuth** (Advanced settings) so
   Claude's connector can sign in.
2. Make the key that seals the account records, and fill in the settings:

   ```sh
   openssl rand -hex 32 > deploy/wolt_mcp_key
   chmod 0400 deploy/wolt_mcp_key && sudo chown 65532 deploy/wolt_mcp_key
   cp deploy/.env.example deploy/.env   # then edit deploy/.env
   ```

   Keep the key out of backups of the data and don't lose it: without it, everyone links again,
   and nobody can turn ordering on until a day after the last save of the old records.
3. Start it, and point your tunnel or proxy at `127.0.0.1:8080`:

   ```sh
   docker compose -f deploy/docker-compose.example.yml up -d
   ```

4. Each person opens `https://wolt.example.com`, links their Wolt account (paste the sign-in link from
   Wolt's email **without opening it**), then adds `https://wolt.example.com/mcp` in Claude under
   Settings → Connectors → Add custom connector.

**Just for yourself, on Claude Desktop or Claude Code?** Skip Access and run it over stdio:

```sh
make build
bin/wolt-mcp link                     # paste the sign-in link on standard input
claude mcp add wolt -- "$PWD/bin/wolt-mcp" stdio
```

Choose the address and card with `bin/wolt-mcp set address`, `set card` and `set limit`.

## Configuration

Environment variables in `deploy/.env`. A missing or wrong one is named in the log and the server stops.

| Variable | Default | |
|---|---|---|
| `WOLT_MCP_SITE_URL` | required | Public address, lower case, no trailing slash |
| `WOLT_MCP_ACCESS_TEAM` | required | `your-team.cloudflareaccess.com` |
| `WOLT_MCP_ACCESS_AUD_SITE` | required | Audience tag of the `/` application |
| `WOLT_MCP_ACCESS_AUD_MCP` | required | Audience tag of the `/mcp` application (must differ) |
| `WOLT_MCP_ORDERING` | `off` | `on` offers the ordering tools; each person still opts in |
| `WOLT_MCP_QUOTE_SECONDS` | `300` | How long a prepared order stays valid (30–900) |
| `WOLT_MCP_LANGUAGE` | `en` | Language Wolt searches run in |
| `WOLT_MCP_MAX_ACCOUNTS` | `5` | Most accounts the server keeps |
| `WOLT_MCP_IDLE_DAYS` / `PURGE_DAYS` | `30` / `90` | Stop refreshing an unused account, then delete it |
| `WOLT_MCP_DATA_DIR` | `/data` | Sealed account records |
| `WOLT_MCP_KEY_FILE` | `/run/secrets/wolt_mcp_key` | The key; must be outside the data folder |
| `WOLT_MCP_LISTEN` / `HEALTH_LISTEN` | `:8080` / `127.0.0.1:8081` | Site and `/mcp`; health check |

A damaged record is set aside as `<id>.json.unreadable` when its owner next opens the site; a start removes it once it was last saved, and replaced by a record the key opens, over 120 days ago.
Records made with another key stay as `<id>.json`. If that key is gone for good, delete them, but only a day after their last save: until then they keep ordering off, because an order in them may have gone through. If you put an old key back and anything was ordered under the other one, check your Wolt order history before ordering again.

## Contributing

`make dev` runs the whole app locally against a fake Wolt and a fake Access; `make check` runs the tests, linters and secret scan; CI also runs the race detector, checks for vulnerabilities and builds the image.
See [CONTRIBUTING.md](CONTRIBUTING.md), and [SECURITY.md](SECURITY.md) to report a vulnerability.
Licensed under the GNU GPL ([LICENSE](LICENSE)).
