# Security Policy

## Reporting a vulnerability

Do **not** report security problems in a public pull request or issue. Report them privately through GitHub's [private vulnerability reporting](https://github.com/rossetv/wolt-mcp/security/advisories/new), or contact the repository owner privately through GitHub. Include what the issue is and its impact, steps to reproduce with any relevant configuration, and the commit or image tag (`sha-<commit>`) you ran.

We aim to acknowledge reports within five working days and to agree a fix and disclosure timeline with you. Please give us time to ship a fix before talking about it publicly.

## Supported versions

There are no versioned releases. Fixes land on `main`, and CI publishes each build as `ghcr.io/rossetv/wolt-mcp:latest`. Only the latest image is supported.

## Scope

In scope: Cloudflare Access token checks and the separation of the site from `/mcp` (`internal/access/`); encryption of stored Wolt sessions and the key file (`internal/vault/`, `internal/accounts/`); isolation between people; the ordering safeguards (limit, confirmation of store and total, no repeat orders); the list of Wolt requests the server may make (`internal/wolt/`); tool input handling (`internal/mcp/`); and secrets, sign-in links or email addresses in logs, errors, health output or pages.

Out of scope: self-inflicted misconfiguration (exposing the app without Cloudflare Access or a proxy in front, or a key file readable by other users); the operator reading or using the sessions of the people on their own server, which the design allows; changes in Wolt's unofficial API, or Wolt suspending an account that uses automation; and third-party services we integrate with (Wolt, Cloudflare, Claude).
