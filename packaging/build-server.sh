#!/usr/bin/env sh
set -eu

out=${1:?usage: build-server.sh OUT_DIR}
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
"${script_dir}/build-web.sh" "${out}"
go run ./packaging/webbundle "${out}/web" "${out}"
if [ -n "${YEUTA_GO_LDFLAGS:-}" ]; then
    CGO_ENABLED=0 go build -trimpath -ldflags="${YEUTA_GO_LDFLAGS}" -overlay "${out}/overlay.json" -o "${out}/yeutad" ./cmd/yeutad
else
    CGO_ENABLED=0 go build -trimpath -overlay "${out}/overlay.json" -o "${out}/yeutad" ./cmd/yeutad
fi
