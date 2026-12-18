# Contract: Looks

Phase 4. A look is a file in `equipment/looks/` made only from the fields below.

**These are original approximations of each brand's general character.** They are not the manufacturers' profiles, contain none of their data and do not match their cameras exactly. Values are starting points. The owner approves the final set from a contact sheet of portraits, landscapes, night and high-contrast scenes.

## Fields

| Field | Range | Meaning |
|-------|-------|---------|
| `id`, `name`, `group`, `version`, `enabled` | | `group` is the heading in the UI |
| `default` | true, false | The group's standard look. Exactly one in each group |
| `contrast`, `highlights`, `shadows` | -100 to 100 | As in [edit-params.md](./edit-params.md), added by the look |
| `vibrance`, `saturation` | -100 to 100 | |
| `ranges` | -100 to 100 | Hue, saturation and luminance for red, orange, yellow, green, aqua, blue, purple and magenta. Positive hue moves toward the next color in this list |
| `mono_mix` | Sums to 100 | Red, green and blue weights. Makes the look monochrome |
| `highlight_tint`, `shadow_tint` | Hue 0 to 360, amount 0 to 100 | warm is 45, teal 185, cool 220 |

- The look is applied after the user's own adjustments and does not change their sliders.
- `strength` blends between the image without the look (0) and with it (100).
- Default: no look. Choosing one starts at strength 100.

## Standard looks

- Every brand has a look named Standard, marked `default`. Choosing a brand applies its Standard look, and it is listed first. Agents can give `group` instead of `id` with the same result.
- Standard looks share limits, so switching brands changes character and not brightness: contrast 0 to 12, highlights and shadows -10 to 10, saturation -5 to 5, no monochrome, and middle gray moves by at most 2 L*.
- The owner's own groups follow the same structure. A group with one look uses it as its default. A group with several and not exactly one `default` is reported as invalid.
- No brand is preselected for new photos.

## Built-in looks

Tone is contrast, highlights, shadows. Color is vibrance, saturation. H, S and L are hue, saturation and luminance. Tint is highlights / shadows.

| ID | Name | Tone | Color | Ranges or mono mix | Tint |
|----|------|------|-------|--------------------|------|
| `leica-standard` | Leica-style Standard | 8, -10, 5 | -4, 0 | orange S-5; green S-15 L-5; blue S-8 L-6 | warm 4 / none |
| `leica-vivid` | Leica-style Vivid | 18, -8, -6 | 8, 4 | red S8 L-4; green S-5 L-8; blue S8 L-10 | warm 3 / none |
| `leica-mono` | Leica-style Monochrome | 22, -10, -8 | mono | red 30, green 55, blue 15 | none |
| `canon-standard` | Canon-style Standard | 10, -5, 4 | 6, 2 | red H3 S4; orange H-2 L4; blue S4 | warm 2 / none |
| `canon-portrait` | Canon-style Portrait | 2, -10, 10 | 2, 0 | red S-4; orange H-3 S-4 L8; yellow S-5 | warm 3 / none |
| `canon-landscape` | Canon-style Landscape | 14, -10, 4 | 10, 4 | green H4 S10; aqua S6; blue S12 L-6 | none |
| `nikon-standard` | Nikon-style Standard | 10, -6, 4 | 4, 2 | yellow H3 S4; green S5; blue S3 | none |
| `nikon-vivid` | Nikon-style Vivid | 18, -8, 0 | 12, 6 | yellow S6; green S10; blue S10 L-5 | none |
| `fuji-standard` | Fujifilm-style Standard | 10, -6, 4 | 6, 3 | green H4 S4; blue H-3 S4 | none |
| `fuji-vivid` | Fujifilm-style Vivid Slide | 24, -8, -8 | 16, 10 | red S8; green S14 L-6; blue S12 L-10; magenta S8 | none |
| `fuji-soft` | Fujifilm-style Soft | -6, -14, 12 | 5, 0 | orange S-3 L6; blue S4 L4 | none |
| `fuji-chrome` | Fujifilm-style Muted Chrome | 14, -12, -4 | -12, -8 | red S-8 L-4; green H-6 S-18; blue H-8 S-14 L-8 | warm 4 / cool 3 |
| `fuji-negative` | Fujifilm-style Negative | 20, -10, -6 | -6, -4 | red H4 S4; green H8 S-16 L-6; blue H-10 S-8 | warm 5 / teal 6 |
| `fuji-mono` | Fujifilm-style Fine Monochrome | 16, -8, 0 | mono | red 25, green 60, blue 15 | none |
| `hasselblad-standard` | Hasselblad-style Standard | 4, -8, 8 | 2, 0 | orange H-1 L3; green S-4; blue S-3 | none |
| `ricoh-standard` | Ricoh-style Standard | 8, -5, 4 | 4, 1 | green H2 S2; blue H-2 S3 | none |
| `ricoh-positive` | Ricoh-style Positive | 20, -6, -6 | 6, -4 | yellow H-3 S4; green H6 S-6; blue H-6 S6 L-8 | warm 3 / cool 4 |
| `ricoh-mono` | Ricoh-style Hard Monochrome | 42, 4, -20 | mono | red 35, green 50, blue 15 | none |
| `olympus-standard` | Olympus-style Standard | 8, -6, 4 | 5, 2 | orange L3; green S4; blue H-4 S6 | warm 2 / none |
| `panasonic-standard` | Panasonic-style Standard | 8, -6, 5 | 4, 0 | orange L2; blue S2 | none |
| `panasonic-cinema` | Panasonic-style Cinema | -8, -14, 10 | -8, -4 | orange S-2; green S-10; blue H-4 S-8 | warm 4 / teal 4 |
