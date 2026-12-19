# Yeuta

## Running `yeutad` in Docker

The `Dockerfile` builds `yeutad` with the bundled `js/wasm` web client from the local checkout (`CGO_ENABLED=0`). No configuration or credentials are baked into the image; mount your configuration, database URL file, and storage directories at runtime.

### Build

```sh
just build-docker
# or directly:
docker build -t yeuta:local .
```

### Configuration

Create a `server.toml` and a separate file containing the PostgreSQL connection string (referenced by `database_url_file`):

```toml
listen = "0.0.0.0:8484"
allowed_hosts = ["localhost:8484", "yeuta.example:8484"]
allowed_origins = ["http://localhost:8484", "http://yeuta.example:8484"]
database_url_file = "/run/secrets/yeuta-db"
cache_dir = "/var/cache/yeuta"
data_dir = "/var/lib/yeuta"
equipment_dir = "/etc/yeuta/equipment"

[[roots]]
name = "photos"
path = "/srv/photos"
read_only = true

[[roots]]
name = "uploads"
path = "/srv/uploads"
upload_target = true

[[export_destinations]]
name = "default"
path = "/srv/exports"
```

- `allowed_hosts` must list every `Host` header value clients will use to reach `yeutad` (including non-default ports). Requests with any other `Host` receive `403`.
- `allowed_origins` must list every browser `Origin` allowed to call the API or `/mcp`.
- Put the PostgreSQL DSN (for example `postgres://yeuta:CHANGE_ME@postgres:5432/yeuta?sslmode=disable`) in a mode-`0600` file mounted at `/run/secrets/yeuta-db`.
- Roots, `cache_dir`, `data_dir`, and `export_destinations` must not overlap, and exactly one root must set `upload_target = true`.

### Run

The container runs as a non-root user (`65532:65532`) by default. Pass `--user "$(id -u):$(id -g)"` so mounted photo, upload, cache, and data directories keep their host owner:

```sh
docker run --rm --name yeutad \
  --user "$(id -u):$(id -g)" \
  -p 127.0.0.1:8484:8484 \
  -v /path/to/config/server.toml:/etc/yeuta/server.toml:ro \
  -v /path/to/secrets/yeuta-db:/run/secrets/yeuta-db:ro \
  -v /path/to/equipment:/etc/yeuta/equipment:ro \
  -v /path/to/photos:/srv/photos:ro \
  -v /path/to/uploads:/srv/uploads \
  -v /path/to/cache:/var/cache/yeuta \
  -v /path/to/data:/var/lib/yeuta \
  -v /path/to/exports:/srv/exports \
  yeuta:local
```

Keep port publishing bound to `127.0.0.1` or your private network/reverse proxy interface, because `yeutad` relies on network isolation rather than in-app logins.
