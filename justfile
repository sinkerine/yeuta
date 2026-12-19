set shell := ["bash", "-eu", "-o", "pipefail", "-c"]

# Full check. Use `just check quick` when photos have not been fetched.
check mode="full":
    #!/usr/bin/env bash
    set -euo pipefail
    case "{{mode}}" in
        full) export YEUTA_CHECK_QUICK=0 ;;
        quick) export YEUTA_CHECK_QUICK=1 ;;
        *) echo 'usage: just check [full|quick]' >&2; exit 2 ;;
    esac
    unformatted=$(git ls-files -z --cached --others --exclude-standard --deduplicate -- '*.go' | xargs -0r gofmt -l)
    if [[ -n "$unformatted" ]]; then
        printf 'Run gofmt on:\n%s\n' "$unformatted" >&2
        exit 1
    fi
    go vet ./...
    GOLANGCI_LINT_CACHE="${YEUTA_SCRATCH:?run inside nix develop}/golangci-lint" golangci-lint run --config tests/golangci.yml
    go test -count=1 -v ./...
    CGO_ENABLED=0 go build ./cmd/yeutad ./cmd/yeuta ./cmd/yeuta-local
    CGO_ENABLED=0 GOOS=js GOARCH=wasm go build -o /dev/null ./cmd/yeuta
    CGO_ENABLED=1 go build -o /dev/null ./cmd/yeuta-worker

fixtures:
    git lfs pull --include='tests/fixtures/files/**' --exclude=''
    YEUTA_CHECK_QUICK=0 go test -count=1 -v ./tests -run '^TestFixtures$'

# Catalog and use-case tests on a temporary PostgreSQL.
test-db:
    go test -count=1 ./internal/catalog/... ./internal/app/...

# HTTP and MCP parity tests.
test-parity: (_unavailable "M1.3")

# Go and shader comparison.
test-render: (_unavailable "M2.1")

# Generated catalog benchmarks.
bench: (_unavailable "M1.1")

# Full-stack journey (Phase 1 is complete at M1.4).
e2e: (_unavailable "M1.4")

# Temporary database, server and desktop client.
dev: (_unavailable "M1.4")

[private]
_unavailable milestone:
    @echo 'not available until {{milestone}}' >&2; exit 1
