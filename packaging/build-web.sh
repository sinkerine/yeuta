#!/usr/bin/env sh
set -eu

out=${1:?usage: build-web.sh OUT_DIR}
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "${script_dir}/.." && pwd)
version=$(go list -m -f '{{.Version}}' github.com/egoist/mygo)
CGO_ENABLED=0 go run "github.com/egoist/mygo/cmd/mygo@${version}" build -platform web -o "${out}" ./cmd/yeuta
cp "${repo_root}/LICENSE" "${repo_root}/THIRD_PARTY_NOTICES.txt" "${out}/web/"
