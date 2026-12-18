# Contract: Filter

One JSON type for the filter bar, smart collections and `search_photos`. Unknown fields are rejected.

```json
{
  "version": 1,
  "source": {"folder": {"root": "photos", "path": "2026/12", "recursive": true}},
  "text": {"query": "harbor", "in": ["file_name", "folder", "tag", "camera", "lens"]},
  "rating": {"op": "gte", "value": 3},
  "flag": ["pick"],
  "color_label": ["red", "none"],
  "edited": true,
  "captured": {"from": "2026-12-01", "to": "2026-12-18"},
  "camera": ["EXAMPLE-1"],
  "lens": ["Example 35mm F1.8"],
  "iso": {"min": 100, "max": 800},
  "aperture": {"min": 1.8, "max": 4},
  "shutter_seconds": {"max": 0.004},
  "focal_mm": {"min": 24, "max": 70},
  "orientation": ["landscape"],
  "tag": ["family"],
  "location": {"on": ["travel-laptop"], "not_on": ["server"]}
}
```

- All fields except `version` are optional. Different fields must all match. Several values in one field match any of them.
- `source` is one of `folder`, `collection_id` or absent for the whole library. A smart collection's own filter is combined with the active one; smart collections cannot refer to other smart collections.
- `rating.op`: `gte`, `eq` or `lte`. Ranges are inclusive. Dates use camera-local time, and `to` includes the whole day.
- `location` uses computer names; `server` is the server. A photo must have a file on every computer in `on` and on none in `not_on`.
- The ordered ID list is sent in parts, and the first 500 can be shown before the rest arrive.
- Text matches substrings without regard to case. Several words must all match, each in any chosen field.
- Phase 3 adds `stacked` and the request option `collapse_stacks`. Phase 6 adds `description`, which orders by relevance.
- Only `active` photos match.

**Sort**: `{"by": "captured" | "imported" | "edited" | "rating" | "file_name" | "custom", "desc": false}`. `custom` needs a manual collection as source. Ties are broken by photo ID.

**Filter values**: counts for a field apply every other field's filter but not its own, so more values can be chosen.
