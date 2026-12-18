# Contract: Bracket Detection

Phase 5. Finds likely exposure brackets among given photo IDs and, by default, merges the ones the camera itself marked as brackets.

## Settings

| Field | Range | Default | Meaning |
|-------|-------|---------|---------|
| `max_gap_seconds` | 0.1 to 60 | 2 | Longest pause between the end of one exposure and the start of the next |
| `min_frames` | 2 to 9 | 3 | Fewest frames in a bracket |
| `max_frames` | 2 to 9, at least `min_frames` | 9 | Most frames in a bracket |
| `min_step_ev` | 0.3 to 5 | 0.7 | Smallest exposure difference between neighboring frames when sorted by exposure |
| `min_range_ev` | 0.3 to 20 | 1.3 | Smallest difference between the darkest and brightest frame |
| `vary` | `shutter`, `shutter_iso` | `shutter` | Exposure settings that may differ within a bracket |
| `use_camera_metadata` | Boolean | true | Prefer the camera's bracketing tags when present |
| `auto_merge` | `off`, `camera_metadata`, `all` | `camera_metadata` | Which groups merge without confirmation. `all` includes groups inferred from time and exposure |
| `run_after_import` | Boolean | true | Run detection on newly imported photos once an import has been quiet for 60 seconds |

The defaults are proposals, to be checked against real brackets.

A request may override any field for one run. Other fields use the saved defaults, which all clients share. Unknown fields and out-of-range values are rejected.

## Rules

- Frames in a group share camera, lens, focal length, aperture and orientation.
- Where valid bracketing tags exist and `use_camera_metadata` is on, they decide the group boundaries, and the gap and exposure step settings are not applied. Frame limits still apply. Otherwise time and exposure decide.
- Exposure difference is calculated from shutter speed, and from ISO with `shutter_iso`.
- A repeated exposure level starts a new group, so back-to-back brackets are separated.
- Capture times without fractions of a second are compared at one-second precision.
- A photo belongs to at most one group. Photos already used in an HDR merge are marked.

## Automatic merging

- Each merged group starts one background `merge_hdr` job with the defaults in [defaults.md](./defaults.md), recorded as an operation with source `system`.
- A group whose photos were already merged together is skipped, even if the merged photo was later removed.
- Photos already in the library when Phase 5 is installed are not merged unless detection is run on them.
- If a merge fails, the source photos stay as they are and the job shows the reason.
- A caller that wants only a list sends `auto_merge: "off"` for that run.

## Result

`{settings, groups: [{photo_ids, exposures_ev, basis, already_merged, job_id}]}`, where `basis` is `camera_metadata` or `exposure`. `job_id` is set when the group is being merged. For other groups, the caller may change the group, then passes its photo IDs to `merge_hdr`, one job per group.
