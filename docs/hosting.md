# Host it

For claude.ai, your phone, or several people. You need a machine with Docker, and a domain on Cloudflare.

<p align="center"><img src="hosting.svg" alt="Your browser and Claude both pass Cloudflare Access to reach wolt-mcp on your host: the browser at / to link Wolt, Claude at /mcp to shop." width="830"></p>

## Install

**1. Lock both doors.** In Cloudflare Zero Trust, make two [Access applications](https://developers.cloudflare.com/cloudflare-one/policies/access/) on your host, one for the path `/` and one for `/mcp`, that allow the same people. On the `/mcp` one, turn on **Managed OAuth** under Advanced settings, so Claude can sign in.

**2. Make the key and the settings.**

```sh
git clone https://github.com/rossetv/wolt-mcp.git && cd wolt-mcp
openssl rand -hex 32 > deploy/wolt_mcp_key
chmod 0400 deploy/wolt_mcp_key && sudo chown 65532 deploy/wolt_mcp_key
cp deploy/.env.example deploy/.env
```

Fill in the first four settings in `deploy/.env`. Keep a copy of the key, but never beside a backup of the data.

**3. Start it,** and point your tunnel or proxy at `127.0.0.1:8080`.

```sh
docker compose -f deploy/docker-compose.example.yml up -d
```

**4. Each person links Wolt.** Open your site and follow its three steps, then add `https://your-host/mcp` in Claude under Settings → Connectors → Add custom connector.

## Settings

All in `deploy/.env`. If one is wrong, the server stops and the log names it.

| `WOLT_MCP_…` | Default | |
|---|---|---|
| `SITE_URL` | required | Your public address, such as `https://wolt.example.com` |
| `ACCESS_TEAM` | required | `your-team.cloudflareaccess.com` |
| `ACCESS_AUD_SITE` | required | Audience tag of the `/` application |
| `ACCESS_AUD_MCP` | required | Audience tag of the `/mcp` application |
| `ORDERING` | `off` | `on` lets people [turn on ordering](ordering.md) |
| `QUOTE_SECONDS` | `300` | How long a prepared order stays good, 30 to 900 |
| `LANGUAGE` | `en` | Language to search Wolt in |
| `MAX_ACCOUNTS` | `5` | Most people it keeps |
| `IDLE_DAYS` | `30` | Days unused before a Wolt sign-in is left to expire |
| `PURGE_DAYS` | `90` | Days unused before an account is deleted |
| `DATA_DIR` | `/data` | Where the encrypted records are |
| `KEY_FILE` | `/run/secrets/wolt_mcp_key` | The key, outside the data folder |
| `LISTEN` | `:8080` | Site and `/mcp` |
| `HEALTH_LISTEN` | `127.0.0.1:8081` | Health check |

## If the key is lost or changed

| | Do this |
|---|---|
| You still have the old key | Put it back. If anyone ordered in the meantime, check the Wolt order history before ordering again. |
| It is gone for good | Everyone links Wolt again. Nobody can turn ordering on until a day after the old records were last saved, because one may hold an order that went through. After that day, delete the old records, which the log names when the server starts. |

A file named `<id>.json.unreadable` is a damaged record that was set aside. The server deletes it when it starts, 120 days or more after it was last saved.
