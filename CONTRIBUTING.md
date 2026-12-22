# Contributing to wolt-mcp

Pull requests are welcome. For a non-trivial change, open a draft pull request that describes the approach first, so we can agree on it before you code.

- Bugs: send a pull request with a fix or a failing test, and say which commit or image (`sha-<commit>`) you ran, with logs minus secrets.
- Security: report privately as [SECURITY.md](SECURITY.md) says, never in a public pull request.

## Setup

wolt-mcp needs Go 1.27.5.

```bash
git clone https://github.com/rossetv/wolt-mcp.git
cd wolt-mcp
go run ./cmd/dev   # the whole app on http://127.0.0.1:8080, against a fake Wolt and a fake Access
```

## Checks

`make check` runs the secret scan, formatting, vet, lint and tests. CI also runs the race detector and `govulncheck`, and builds the image. `gitleaks` and `golangci-lint` need to be on `PATH`.

```bash
make check      # secret scan, gofmt, go vet, golangci-lint and tests
make test       # go test
make hooks      # install a pre-push hook that runs make check and the secret scan
```

Changing a dependency needs `go mod tidy`, with `go.mod` and `go.sum` committed. CI also runs CodeQL weekly and reviews dependency changes on pull requests.

## Standards

Follow the conventions of the file you are editing. Prefer clear names over comments; comment only a why the code cannot show. New behaviour needs tests, and a bug fix a regression test. One logical change per commit and per pull request. Use [Conventional Commits](https://www.conventionalcommits.org/): imperative, lowercase, no trailing period.

Branch from `main` (`fix/…`, `feat/…`, `ci/…`), run `make check`, and keep the pull request description to what changed and why.
