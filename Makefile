.PHONY: check secrets test build dev hooks

# The secret scan, formatting, vet, lint and tests. CI also runs the race detector and govulncheck,
# reviews dependency changes and builds the image.
check: secrets
	@test -z "$$(gofmt -l .)" || { echo "run gofmt on:"; gofmt -l .; exit 1; }
	go vet ./...
	golangci-lint run ./...
	go test -p 4 ./...

secrets:
	scripts/hooks/scan

test:
	go test -p 4 ./...

build:
	CGO_ENABLED=0 go build -trimpath -o bin/wolt-mcp ./cmd/wolt-mcp

dev:
	go run ./cmd/dev

# Installs the pre-push hook in this clone, unless a hook of that name is already there.
hooks:
	@hook="$$(git rev-parse --git-path hooks/pre-push)"; \
	if [ -e "$$hook" ] || [ -L "$$hook" ]; then \
		echo "$$hook exists; call $(CURDIR)/scripts/hooks/pre-push from it"; exit 1; \
	fi; \
	mkdir -p "$$(dirname "$$hook")" && ln -s "$(CURDIR)/scripts/hooks/pre-push" "$$hook" && echo "installed $$hook"
