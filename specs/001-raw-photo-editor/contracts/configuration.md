# Contract: Server Configuration and Equipment Profiles

TOML. Unknown keys are errors. `yeutad` reads the main file at startup. Equipment files are read at startup and on reload.

```toml
listen = "127.0.0.1:8484"
allowed_hosts = ["127.0.0.1:8484", "localhost:8484"]
allowed_origins = ["http://127.0.0.1:8484", "http://localhost:8484"]
database_url_file = "/run/secrets/yeuta-db"
cache_dir = "/var/cache/yeuta"
data_dir = "/var/lib/yeuta" # masks and denoised data; back this up
equipment_dir = "/etc/yeuta/equipment"

[[roots]]
name = "photos"
path = "/srv/photos"
read_only = true

[[roots]]
name = "uploads"
path = "/srv/uploads"
upload_target = true

[ingest] # optional; ranges in defaults.md
settle_seconds = 2
rescan_minutes = 15

[[export_destinations]]
name = "default"
path = "/srv/exports"
```

`read_only = true` suits Phases 1 and 2. Moving, deleting and restoring files in a root need it to be false.

Startup fails if roots, cache, data and export paths overlap, or if there is no upload target or more than one. All file access resolves symlinks and must stay inside its root.

## Desktop computers: `~/.config/yeuta/local.toml`

```toml
server = "http://yeuta.example:8484"
listen = "127.0.0.1:8485"
name = "travel-laptop"

[[roots]]
name = "laptop"
path = "/home/me/Pictures/yeuta"

[[export_destinations]]
name = "laptop-exports"
path = "/home/me/Pictures/exports"
```

- `listen` must be a loopback address. Startup fails otherwise.
- Roots must be on the laptop's own disks. `yeuta-local` refuses a root on a network mount, because the server's files would then be counted as a second copy on the laptop.
- Root and destination names must not be used by another computer. The cache and the buffer are kept in the user's XDG cache and state directories.
- Equipment profiles come from the server and are cached.

## Test configuration (development only)

Sample files, folders and hosts differ for each developer. They are described in `~/.config/yeuta/reference.toml`, or the file named by `YEUTA_REFERENCE`, which is never committed. The repository has `reference.example.toml` with placeholder values. The reference camera and lenses are public and listed in [research R14](../research.md#r14-reference-equipment).

```toml
samples_dir = "/path/to/copies"   # sets YEUTA_SAMPLES
source_folders = ["/path/to/originals"]   # read-only
test_host = "example-host"

[samples]
lossless_l = ["/path/to/copies/sample.arw"]
```

- Without this file, tests use synthetic files and report the checks that need real ones as not run. The full check fails instead.
- `just check` fails if a tracked file contains a path or the host name from this file.

## Camera profile: `equipment/cameras/*.toml`

```toml
id = "example-camera"
version = 1
enabled = true
raw_extensions = ["arw"]

[match]
make = "EXAMPLE"
model = "EXAMPLE-1"

# Optional
[assets]
color_profile = "example-camera.dcp"
noise_profile = "example-camera-noise.json"
looks = []
```

## Lens profile: `equipment/lenses/*.toml`

```toml
id = "example-35mm"
version = 1
enabled = true

[match]
lens_name = "Example 35mm F1.8"
camera = "example-camera" # optional

# Optional
[correction]
source = "lensfun" # or "metadata", "file"
```

## Look: `equipment/looks/*.toml`

Fields and built-in looks: [looks.md](./looks.md). Versions, validation and reloading work as for profiles.

## Rules

- `raw_extensions` limits what is ingested as a camera file. HDR photos merged by Yeuta are DNG files and are accepted without being listed.
- Matching ignores case and surrounding spaces. A lens profile that names a camera wins over one that does not. Two equally specific matches are an error on both files.
- An invalid file is reported by `list_equipment`. Other files load. If a reload breaks a profile that was valid, its last valid version stays active.
- Changed content needs a higher `version`. Versions used by edits are kept in `calibrations`.
- Reloading re-matches existing photos, which enables Develop for newly covered cameras.
- Asset paths are relative to the equipment directory and cannot leave it.
