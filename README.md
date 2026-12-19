# Yeuta

Yeuta is a self-hosted RAW photo catalog and editor consisting of a PostgreSQL-backed server (`yeutad`), a native desktop client (`yeuta`), and a bundled browser client. In Phase 1, Yeuta supports watching photo folders, cataloging Sony ARW metadata and embedded previews, fast keyboard culling, filtering and faceted search, manual and smart collections, drag-and-drop uploads, batch operations with undo/redo, equipment profile inspection, and a shared HTTP + MCP API. Non-destructive RAW development and export arrive in later phases.

## Watching folders before photos appear

Configured roots are not scanned automatically: photos appear in the catalog only after their folder is watched.

1. Open the Yeuta web or desktop client and look under **Folders** in the left sidebar.
2. Click the root or subfolder that holds your photos.
3. Click **Watch** under that selected folder.
4. `yeutad` starts a scan job (visible under **Browse jobs**); once it finishes, the folder's photos appear in **All photos** and in that folder view.

Watching a folder covers its subfolders automatically; covered subfolders show **Rescan** instead of **Watch**.

## Running without Docker

Enter the pinned toolchain shell first:

```sh
nix develop
```

### Quick demo (`just dev`)

To try Yeuta immediately with a temporary local PostgreSQL instance, generated sample ARW photos, `yeutad` (with the bundled web client), and the desktop client:

```sh
just dev
```

Set `YEUTA_DEV_PORT` to use a port other than `8484`. After the window opens, watch the `generated` folder in the sidebar to catalog the sample photos.

### Real server and desktop client

1. Build `yeutad` (with the bundled web client) and the desktop client `yeuta`:

```sh
just build-server
CGO_ENABLED=0 go build -o "$YEUTA_SCRATCH/web-build/yeuta" ./cmd/yeuta
```

2. Prepare a PostgreSQL database, a mode-`0600` file containing its connection string (for example `postgres://yeuta:CHANGE_ME@127.0.0.1:5432/yeuta?sslmode=disable`), directories for photos, uploads, cache, data, and equipment, and a `server.toml` (see [Configuration](#configuration) below).

3. Start the server (stop cleanly with `Ctrl+C` or `SIGTERM`):

```sh
"$YEUTA_SCRATCH/web-build/yeutad" -config /path/to/server.toml
```

4. Open `http://127.0.0.1:8484` in a browser or launch the desktop client:

```sh
"$YEUTA_SCRATCH/web-build/yeuta" -server http://127.0.0.1:8484
```

## Running `yeutad` in Docker

The `Dockerfile` builds `yeutad` with the bundled `js/wasm` web client from the local checkout (`CGO_ENABLED=0`). No configuration or credentials are baked into the image; mount your configuration, database URL file, and storage directories at runtime. The image also includes `/usr/local/share/yeuta/LICENSE` and `/usr/local/share/yeuta/THIRD_PARTY_NOTICES.txt` (also served at `/LICENSE` and `/THIRD_PARTY_NOTICES.txt` alongside the web client).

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

Create a dedicated Docker network and run PostgreSQL alongside `yeutad` (or connect `yeutad` to your existing PostgreSQL network):

```sh
docker network create yeuta-net
docker run -d --name yeuta-postgres --network yeuta-net \
  -e POSTGRES_USER=yeuta -e POSTGRES_PASSWORD=CHANGE_ME -e POSTGRES_DB=yeuta \
  postgres:18
```

The `yeutad` container runs as a non-root user (`65532:65532`) by default. Pass `--user "$(id -u):$(id -g)"` so mounted photo, upload, cache, and data directories keep their host owner:

```sh
docker run --rm --name yeutad --network yeuta-net \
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
