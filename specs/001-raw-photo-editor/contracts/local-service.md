# Contract: Desktop Service (yeuta-local)

From M2.4, every Linux desktop computer runs `yeuta-local`. The desktop app and agents on that computer always use it, at home and away, so there is no mode to choose. The web app and other agents use `yeutad` directly.

```text
Desktop app ─┐
             ├─► yeuta-local ── metadata, edits, thumbnails ──► yeutad ──► PostgreSQL
Local agent ─┘       │
                     ├─ SQLite: cached rows, waiting changes
                     └─ yeuta-worker + this computer's photo folders
```

## Responsibilities

| Work | Where it runs |
|------|---------------|
| Catalog reads, search, filters | `yeutad`; recent results are cached |
| Catalog changes | Stored as waiting changes, then applied by `yeutad` |
| Scanning, fingerprints, thumbnails, decoding, 1:1 tiles, exports, file operations | The computer that has the file |

- `yeuta-local` never decides what the catalog contains. Validation, revisions and conflicts stay in `yeutad`.
- A request may cover photos on both computers. It is split, and the results are combined under one operation.
- If a photo has files on both computers, the local one is used.

## Address and safety

- HTTP and `/mcp` on a loopback address only, with the same `Host` and `Origin` checks as the server. It opens all connections itself; `yeutad` never connects to it.
- `yeutad` refuses file work on another computer's files with `unavailable` and names that computer. It keeps no queue of such requests.
- Both exchange their version, protocol and supported `engine_version` values when connecting. If the protocol differs, reading continues and changes wait until it matches. An edit with an unknown `engine_version` is not rendered, and the reason is shown.

## Waiting changes

- **IDs**: while connected, `yeuta-local` reserves blocks of 10,000 photo and 10,000 operation IDs from the server and refills a block when half is used. New photos and operations get their permanent ID on the laptop at once, so they can be rated, edited and undone before the server knows them. If the server already has a photo with the same content, it answers with that photo's ID, and the waiting changes are moved to it.
- A change is written to SQLite before it is shown as made. Each has a `change_id` and is sent in order. The next request is sent after the server confirms the last. One request carries up to 200 consecutive changes, such as the photos of an import, and each gets its own result.
- `yeutad` records the `change_id` with the result in the same transaction, so a repeated send has no second effect.
- No answer within 10 seconds counts as failed. Retries follow a fixed schedule and never give up.
- Changes and other metadata go ahead of images. Images, including thumbnails of new photos, are never part of a change. They use a separate connection, newest photos first, and pause while a change is being sent.
- **What the caller gets**: while connected, a request waits for the server's answer, so conflicts and errors are returned directly. After 10 seconds, or at once when disconnected, it returns `{status: "waiting", change_id}`. `list_waiting_changes` then shows the outcome.
- Consecutive edits of one photo are rebased on each other, so they do not conflict among themselves.
- Conflicts follow the normal rules: ratings, flags, labels and tags apply in the order they reach the server. A photo edit based on an old revision becomes `conflict`: later changes to that photo wait, and the rest continue. The user or agent keeps it on top of the current state or discards it. A stack change based on old state is rejected and reported.
- The app shows the number of waiting changes and conflicts.
- File moves, renames and deletions need a connection and are refused without one. Exports do not.

## Photos on this computer

- Folders work like server folders: they are inside a configured root and are watched on request.
- A new file appears in the app at once. Its metadata and `quick_key` are sent as a waiting change. Its 512 px thumbnail, at most 90 KB, follows as an image, and its `content_hash` when computed. Until the server has registered it, it is shown in an "Adding" group above the search results, because the server's search cannot find it yet. Other clients show a placeholder until the thumbnail arrives. Originals and proxies are never sent.
- Files on this computer are opened directly at the size the window needs.

## Photos only on the server

- They load in steps of 512, 1024 and 2048 px, and the sliders work from the first. Loading stops at the size the window needs and is canceled when another photo is opened. 1:1 tiles load on zoom.
- Finished steps are cached, with the least recently used removed first. The speed of the connection is never measured.
- Previews for agents are 1024 px by default for photos on this computer. For photos only on the server, the default is the largest step already loaded, at least 512 px. An agent can ask for a size in both cases, and the result states its resolution.

## Copying to the server over SMB

1. The user copies a folder from the laptop into a watched server folder, with any file manager.
2. `yeutad` compares each file with the fingerprints it has. An equal `content_hash` adds the file to the existing photo, which then shows "On server". Nothing else about the photo changes.
3. A file with the same name, size and capture time as one on another computer is held back until it matches or has not changed for 10 minutes, so an unfinished copy does not become a new photo.
4. If the laptop file is gone before its `content_hash` was sent, a file with the same `quick_key` is offered as a match for confirmation.
5. The user deletes the laptop files. `yeuta-local` reports them gone, and the photo is used from the server. If the server has no copy yet, the photo is missing, not deleted.

The server reads the capture time from the start of the file. If it cannot be read yet, name and size decide.

The app shows "Only on this laptop", "On both" or "On server" for each photo, and a summary for each laptop folder, such as "480 of 500 on the server". It recommends copying, waiting until the summary is complete, and then deleting. The `location` filter lists the photos that are still missing on the server.

## Starting

`yeuta-local` runs as a systemd user service, installed with the desktop package. Only one instance runs for each user. If it is not running, the desktop app starts the service, and shows the reason if that fails.

## Agents

- The local `/mcp` has every server tool and the extra tools in [use-cases.md](./use-cases.md#on-a-desktop-computer).
- `get_app_state` returns nothing selected when the app is closed, and `show_in_app` then fails with `unavailable`.
- Changes show in the app at once and are recorded with source `mcp`.

## Later phases

File work in later phases, such as moving, trash and HDR merging, also runs on the computer that has the files, and all sources must be there. Phase 6 AI features run on the server and need a server copy.
