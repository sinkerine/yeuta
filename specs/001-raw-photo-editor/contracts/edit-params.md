# Contract: EditParams

Versioned JSON, defined in `develop/` and shared by server, desktop and web. Unknown fields and out-of-range values are rejected on write.

| Group | Field | Range | Default | P |
|-------|-------|-------|---------|---|
| | `schema_version`, `engine_version` | | Current | 2 |
| | `calibration` | Profile IDs and versions | From photo | 2 |
| `white_balance` | `temperature` (K) | 2000 to 50000 | As shot | 2 |
| | `tint` | -150 to 150 | As shot | 2 |
| `tone` | `exposure` (EV) | -5 to 5 | 0 | 2 |
| | `contrast`, `highlights`, `shadows`, `whites`, `blacks` | -100 to 100 | 0 | 2 |
| `detail` | `sharpen_amount` | 0 to 150 | 40 | 2 |
| | `sharpen_radius` (px) | 0.5 to 3 | 1 | 2 |
| | `sharpen_threshold` | 0 to 100 | 10 | 2 |
| | `noise_luminance`, `noise_color` | 0 to 100 | 0, 25 | 2 |
| `geometry` | `crop` {x, y, width, height} | 0 to 1, after rotation | Full | 2 |
| | `aspect` | `free`, `original` or "W:H" | `free` | 2 |
| | `straighten` (degrees) | -45 to 45 | 0 | 2 |
| | `rotate` | 0, 90, 180, 270 | 0 | 2 |
| | `flip_h`, `flip_v` | Boolean | false | 2 |
| `lens` | `distortion`, `vignetting`, `chromatic_aberration` | Boolean | true | 4 |
| `color` | `vibrance`, `saturation` | -100 to 100 | 0 | 4 |
| | `ranges`: hue, saturation, luminance for 8 colors | -100 to 100 | 0 | 4 |
| `curve` | `rgb`, `red`, `green`, `blue`: 2 to 16 points | 0 to 1, x increasing | Identity | 4 |
| `look` | `id` (or a `group`, stored as the `id` of its Standard look), `strength` | 0 to 100 | None, 100 | 4 |
| `denoise` | `mode`, `asset_id`, `strength`, `detail`, `color_noise`, `decided_by` ([denoise.md](./denoise.md)) | `mode`: `auto`, `on`, `off` | `auto` for photos without saved edits; `off` for edits from before Phase 6 | 6 |
| `masks` | List of `asset_id`, `feather`, `invert` and local `tone`, `white_balance`, `color` | `derived_assets` of this photo; at most 4 in the viewport | None | 6 |

- Rotation and flip are applied on top of the photo's EXIF orientation.
- Defaults for features outside this table are in [defaults.md](./defaults.md). Built-in looks are in [looks.md](./looks.md).
- Copying replaces whole groups. `geometry` is left out unless chosen. Copying `denoise` starts a job that denoises each target with the same settings. `masks` cannot be copied, because they belong to one image.
- Saved edits store all fields explicitly, so a changed default does not change them.
- A change to pixel output needs a new `engine_version`. Old versions stay in both the Go engine and the shader, with their reference images.
- Edits from before Phase 4 keep their engine version and have no lens correction until upgraded.

## Proxy format

`application/vnd.yeuta.proxy`, little-endian.

| Bytes | Content |
|-------|---------|
| 0 to 3 | `YPX1` |
| 4 to 11 | Width, height (`uint32` each) |
| 12 to 15 | Scale (`float32`): linear value of the largest code |
| 16 to 51 | Camera to linear working RGB, 3x3 `float32`, row-major |
| 52 to 63 | As-shot white balance multipliers, 3 `float32` |
| 64 on | High bytes of all RGB samples, then low bytes |

`linear = scale * (code / 65535)^2`.
