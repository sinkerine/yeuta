#!/usr/bin/env bash
set -euo pipefail

scratch=${YEUTA_SCRATCH:?run inside nix develop}
port=${YEUTA_DEV_PORT:-8484}
if [[ ! $port =~ ^[1-9][0-9]{0,4}$ ]] || (( port > 65535 )); then
    echo 'YEUTA_DEV_PORT must be a TCP port between 1 and 65535' >&2
    exit 2
fi
address="127.0.0.1:$port"
origin="http://$address"

just build-server
umask 077
run=$(mktemp -d "$scratch/dev.XXXXXXXX")
pg_socket=$(mktemp -d /tmp/ytpg.XXXXXX)
server_pid=''
desktop_pid=''
cleanup() {
    if [[ -n $desktop_pid ]]; then kill "$desktop_pid" 2>/dev/null || true; wait "$desktop_pid" 2>/dev/null || true; fi
    if [[ -n $server_pid ]]; then kill "$server_pid" 2>/dev/null || true; wait "$server_pid" 2>/dev/null || true; fi
    pg_ctl -D "$run/postgres" -m fast -w stop >/dev/null 2>&1 || true
    rm -rf -- "$run" "$pg_socket"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

mkdir "$run"/{photos,cache,data,equipment,config}
initdb -D "$run/postgres" -U postgres --auth-local=trust --auth-host=reject --locale=C --encoding=UTF8 --no-sync >/dev/null
# No TCP listener; the socket directory is short for AF_UNIX and private to this user.
cat >> "$run/postgres/postgresql.conf" <<CONF
listen_addresses = ''
unix_socket_directories = '$pg_socket'
CONF
pg_ctl -D "$run/postgres" -l "$run/postgres.log" -w start >/dev/null
printf 'host=%s user=postgres dbname=postgres\n' "$pg_socket" > "$run/db.url"
cat > "$run/server.toml" <<CONF
listen = "$address"
allowed_hosts = ["$address"]
allowed_origins = ["$origin"]
database_url_file = "$run/db.url"
cache_dir = "$run/cache"
data_dir = "$run/data"
equipment_dir = "$run/equipment"

[[roots]]
name = "generated"
path = "$run/photos"
upload_target = true
CONF

go run ./packaging/devphotos "$run/photos"
CGO_ENABLED=0 go build -o "$run/yeuta" ./cmd/yeuta
"$scratch/web-build/yeutad" -config "$run/server.toml" &
server_pid=$!
printf 'Watched folder: %s\nWeb client: %s\n' "$run/photos" "$origin"
XDG_CONFIG_HOME="$run/config" "$run/yeuta" -server "$origin" &
desktop_pid=$!
wait -n "$desktop_pid" "$server_pid"
