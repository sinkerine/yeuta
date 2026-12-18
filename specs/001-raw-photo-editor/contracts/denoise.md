# Contract: AI Denoise Rules

Phase 6. Rules decide which photos AI denoise is worth running on, so nothing has to be chosen photo by photo.

## When the rules run

| Action | What happens |
|--------|--------------|
| A photo without saved edits stays open in Develop for 2 seconds | Its rule is applied. The photo can be edited at once and updates when denoise finishes |
| A photo without a denoise decision is exported | Its rule is applied first, then the export runs |
| `denoise` is called on a [target](./targets.md) | Photos the rules select are denoised; the others are reported as skipped with the reason |
| Browsing, culling, importing, agent previews | Nothing |

Leaving the photo cancels denoise if it has not finished. Rules never run through a folder or the library by themselves.

## Default rules

```json
{
  "automatic": true,
  "rules": [
    {"name": "High ISO", "when": {"version": 1, "iso": {"min": 3200}}, "action": "denoise"}
  ]
}
```

A photo that matches no rule is not denoised. ISO 3200 is a starting point chosen by judgment. Phase 6 checks it on public and generated test files with the camera's noise profile before release.

| Setting | Range | Default |
|---------|-------|---------|
| `automatic` | true, false | true. When false, rules apply only to `denoise` requests |
| `when` | A [filter](./filter.md), for example on ISO, camera, lens, folder or tag | ISO 3200 and above |
| `action` | `denoise`, `skip` | `denoise` |
| `strength` | 0 to 100, or `by_iso` | `by_iso` |
| `detail`: how much fine texture is kept | 0 to 100 | 50 |
| `color_noise` | 0 to 100 | 100 |

Rules are checked in order and the first match wins. This example raises the limit for one folder and never denoises photos tagged "film look":

```json
[
  {"name": "Film look", "when": {"version": 1, "tag": ["film look"]}, "action": "skip"},
  {"name": "Concerts", "when": {"version": 1, "source": {"folder": {"root": "photos", "path": "concerts", "recursive": true}}, "iso": {"min": 6400}}, "action": "denoise", "strength": 70},
  {"name": "Concerts, lower ISO", "when": {"version": 1, "source": {"folder": {"root": "photos", "path": "concerts", "recursive": true}}}, "action": "skip"},
  {"name": "High ISO", "when": {"version": 1, "iso": {"min": 3200}}, "action": "denoise"}
]
```

## Strength by ISO

| ISO | Strength |
|-----|----------|
| Below 800 | 20 |
| 800 to 1599 | 30 |
| 1600 to 6399 | 45 |
| 6400 to 25599 | 60 |
| 25600 and above | 75 |

The rows below the default limit apply when denoise is forced or a rule sets a lower limit.

## Overrides

The most specific choice wins:

1. **One photo**: `on` or `off` in Develop, or through `apply_edit`.
2. **One request**: `denoise` accepts its own `rules`, or `force: true` to denoise every photo in the target with the given or by-ISO strength. `export_photos` accepts `denoise: "rules"` (default), `"skip"` or `"force"`. Neither changes a photo set to `on` or `off` by hand, nor the saved rules.
3. **Saved rules**, shared by all clients.

## Keeping edits stable

- `mode` starts as `auto`. The first save or export stores the decision: the denoised asset and its settings, or that it was not needed. `decided_by` records the rule name and rules version, `user` or `request`.
- Later changes to the rules do not touch photos with a stored decision. Running `denoise` on them applies the current rules.
- Edits from before Phase 6 stay as they are until `denoise` is run on them.
- If an edit is saved while denoise is still running, the decision is stored and the finished asset is attached to that edit without a separate history entry. A failure is shown and the photo stays undenoised.
- Applying denoise sets the ordinary `noise_luminance` and `noise_color` to 0 if they still have their default values. Values the user changed are kept. Both changes form one history entry and revert together.

## When it cannot run

The photo is left as it is, with the reason shown and returned to agents:

- The camera has no noise profile, or the photo is a merged HDR file.
- The file is only on a laptop. AI features need a server copy. The stored decision is "needs a server copy", and running `denoise` on the folder after copying it applies the rules.
