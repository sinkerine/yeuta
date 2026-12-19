#!/usr/bin/env sh
set -eu

out=${1:?usage: build-web.sh OUT_DIR}
version=$(go list -m -f '{{.Version}}' github.com/egoist/mygo)
CGO_ENABLED=0 go run "github.com/egoist/mygo/cmd/mygo@${version}" build -platform web -o "${out}" ./cmd/yeuta
