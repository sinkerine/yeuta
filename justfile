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
test-parity:
    go test -count=1 ./tests/parity/...

# Go and shader comparison.
test-render: (_unavailable "M2.1")

# Opt-in benchmarks. Large data and results stay outside the repository.
bench name="all":
    #!/usr/bin/env bash
    set -euo pipefail
    run=$(mktemp -d "${YEUTA_SCRATCH:?run inside nix develop}/bench-run.XXXXXXXX")
    trap 'rm -rf -- "$run"' EXIT
    export YEUTA_BENCH_REPORT_DIR="$YEUTA_SCRATCH/bench-results"
    export TMPDIR="$run" YEUTA_SCRATCH="$run" YEUTA_BENCH_SERVER="$run/yeutad"
    CGO_ENABLED=0 go build -o "$YEUTA_BENCH_SERVER" ./cmd/yeutad
    go test -c -tags ingestbench -o "$run/ingest.test" ./tests/bench
    case "{{name}}" in
        all) tests=(TestIngestSC001 TestCatalogSC002 TestLibrarySC005 TestCatalogSC013 TestLibrarySC013 TestLibrarySC015) ;;
        SC-001) tests=(TestIngestSC001) ;;
        SC-002) tests=(TestCatalogSC002) ;;
        SC-005) tests=(TestLibrarySC005) ;;
        SC-013) tests=(TestCatalogSC013 TestLibrarySC013) ;;
        SC-015) tests=(TestLibrarySC015) ;;
        *) echo 'usage: just bench [all|SC-001|SC-002|SC-005|SC-013|SC-015]' >&2; exit 2 ;;
    esac
    interrupt() {
        trap '' INT TERM
        kill -TERM "$benchmark_pid" 2>/dev/null || true
        wait "$benchmark_pid" || true
        exit "$1"
    }
    trap 'interrupt 130' INT
    trap 'interrupt 143' TERM
    status=0
    for test in "${tests[@]}"; do
        "$run/ingest.test" -test.count=1 -test.v -test.run "^$test$" &
        benchmark_pid=$!
        wait "$benchmark_pid" || status=1
    done
    exit "$status"

# Full-stack Phase 1 E2E journey (one worker, real server, desktop, browsers, MCP).
e2e: build-server
    #!/usr/bin/env bash
    set -euo pipefail
    run=$(mktemp -d "${YEUTA_SCRATCH:?run inside nix develop}/e2e-run.XXXXXXXX")
    trap 'rm -rf -- "$run"' EXIT
    export YEUTA_E2E_SERVER="$YEUTA_SCRATCH/web-build/yeutad"
    export YEUTA_E2E_DESKTOP="$run/yeuta"
    export YEUTA_E2E_ARTIFACT_DIR="$YEUTA_SCRATCH/e2e-artifacts"
    export TMPDIR="$run"
    CGO_ENABLED=0 go build -o "$YEUTA_E2E_DESKTOP" ./cmd/yeuta
    go test -c -tags e2e -o "$run/e2e.test" ./tests/e2e
    e2e_pid=''
    interrupt() {
        trap '' INT TERM
        if [[ -n "$e2e_pid" ]]; then
            kill -TERM "$e2e_pid" 2>/dev/null || true
            wait "$e2e_pid" || true
        fi
        exit "$1"
    }
    trap 'interrupt 130' INT
    trap 'interrupt 143' TERM
    status=0
    "$run/e2e.test" -test.count=1 -test.v -test.parallel=1 -test.timeout=50m -test.run '^TestPhase1LibraryJourney$' &
    e2e_pid=$!
    wait "$e2e_pid" || status=1
    "$run/e2e.test" -test.count=1 -test.v -test.parallel=1 -test.timeout=5m -test.run '^TestUploadBrowserInterruptions$' &
    e2e_pid=$!
    wait "$e2e_pid" || status=1
    exit "$status"

# Build the pinned mygo web client under the workspace scratch directory.
build-web:
    version=$(go list -m -f '{{{{.Version}}' github.com/egoist/mygo); CGO_ENABLED=0 go run "github.com/egoist/mygo/cmd/mygo@$version" build -platform web -o "${YEUTA_SCRATCH:?run inside nix develop}/web-build" ./cmd/yeuta

# Build yeutad with the web client bundled. Plain go build needs no assets.
build-server: build-web
    go run ./packaging/webbundle "$YEUTA_SCRATCH/web-build/web" "$YEUTA_SCRATCH/web-build"
    CGO_ENABLED=0 go build -overlay "$YEUTA_SCRATCH/web-build/overlay.json" -o "$YEUTA_SCRATCH/web-build/yeutad" ./cmd/yeutad

# Temporary database, generated library, server and desktop client.
dev:
    bash packaging/dev.sh

[private]
_unavailable milestone:
    @echo 'not available until {{milestone}}' >&2; exit 1
