# Feature Specification: Yeuta RAW Photo Library and Editor

**Feature Branch**: `001-raw-photo-editor`

**Created**: 2026-12-18

**Status**: Draft

**Input**: User description: "A Lightroom replacement: shared catalog that multiple clients use through one server, web and desktop apps, and both UI and MCP-based interaction, where the MCP is connected by an external agent."

**Architecture**: [design.md](./design.md) holds the technical decisions supplied with this request. This file defines behavior only.

## Scope

For one photographer working from several clients. Camera bodies and lenses are configurable through profiles. All tests and targets use one reference set: one camera and a few lenses, listed in [research R14](./research.md#r14-reference-equipment). Other equipment can be configured but is not tested.

### Phases

Each phase ends with a usable release on web, desktop and MCP. Phases 1 and 2 together are the MVP: the first point where a shoot can go from card to finished JPEG. Phases 4, 5 and 6 depend on Phase 2 but not on each other, so their order can change. Phase 5 also needs Phase 3, for stacking and for undoing automatic merges.

| Phase | Usable result | Delivers |
|-------|---------------|----------|
| 1. Library | Cull a shoot | Ingest, upload, grid, ratings, flags, labels, tags, collections, filters, sorting, multi-select, batch undo, live sync, camera and lens recognition |
| 2. Develop, export and travel | Finish and export photos, at home or away | Light controls, histogram, crop, sharpening, noise reduction, history, conflicts, copying edits, 1:1 view, jobs, JPEG export, photos kept on a laptop, agent on the laptop |
| 3. Organize and clean up | Keep a large library tidy | Stacks, drag and drop inside the app, custom order, similar photos, moving files between folders, catalog removal, file deletion and trash |
| 4. Color | Accurate, styled color | Camera calibration, lens correction, looks, color controls, tone curve |
| 5. HDR and formats | HDR photos | Bracket detection, HDR merge, gain-map JPEG, AVIF, JPEG XL, HDR viewport |
| 6. AI | Local and assisted edits | Masks, local adjustments, AI denoise with rules, search by description |

| Phase | Stories (scenarios) | Requirements | Targets |
|-------|---------------------|--------------|---------|
| 1 | 1 (1-4), 3 (1, 4), 4 (1, 9), 6, 7 (1-3, 7-9) | FR-001 to 003, 005, 006, 012, 013, 015 to 019, 035, 036, 039 to 045, 048, 061, 062, 077 (applies to every phase); file drop from FR-046 | SC-001, 002, 005, 012, 013, 015 |
| 2 | 2, 3 (2, 3), 4 (2-5), 11 | FR-007 to 011, 014, 021, 037, 049 to 051, 060, 067 to 074 | SC-003, 004, 006, 008, 009, 014, 017 to 019 |
| 3 | 1 (5-7), 4 (6, 7, 10), 5, 7 (4-6, 10, 11) | FR-026, 032 to 034, 038, 046, 047, 053 to 055, 063 to 066 | SC-011 |
| 4 | 8 | FR-022, 023, 052, 058 | SC-010 |
| 5 | 9 | FR-024, 025, 031, 056, 057 | |
| 6 | 10 | FR-027 to 030, 075, 076 | |
| Every phase | 4 (8) | FR-004, 020, 059 | SC-007, 016 |

A requirement that mentions a feature from a later phase applies to that feature once it ships. For example, filtering by stacked photos arrives with stacks in Phase 3.

**Out of scope**: testing or shipping profiles for equipment outside the reference set, sensors without a standard Bayer pattern, multi-user accounts and permissions, mobile apps, desktop apps for macOS or Windows, working for days without a connection, moving files between computers by Yeuta itself (the owner copies them with ordinary file tools), an agent or chat UI built into Yeuta, changing the contents of original files, cataloging camera JPEG or HEIF files, importing Lightroom catalogs.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Ingest and cull a shoot (Priority: P1)

The photographer adds a folder of ARW files to the library, sees thumbnails almost immediately, and rates, flags, tags and filters them from the keyboard.

**Why this priority**: Nothing else works without a catalog, and fast culling is useful even without editing.

**Independent Test**: Add a folder of 1,000 ARW files, cull it with the keyboard only, restart the server, and confirm that all ratings and flags remain.

**Acceptance Scenarios**:

1. **Given** a watched folder, **When** ARW files are copied into it, **Then** each appears in the grid with its embedded preview and capture metadata, without waiting for RAW decoding.
2. **Given** a file is still being copied, **When** the watcher sees it, **Then** it is ingested only once complete.
3. **Given** a client computer holds ARW files, **When** the user uploads them from web or desktop, **Then** they are stored in the server's library and cataloged.
4. **Given** a photo is selected in the grid, **When** the user presses a rating or flag key, **Then** the change shows at once and persists.
5. **Given** unwanted photos, **When** the user chooses "Remove from catalog", **Then** they leave all views, their files stay where they are and are not ingested again, and they can be restored with their ratings and edits.
6. **Given** unwanted photos, **When** the user chooses "Delete files" and confirms the number of photos, **Then** they leave all views and their files move to Yeuta's trash, from which both can be restored.
7. **Given** photos in the trash, **When** the user empties it and confirms, **Then** the files and their catalog data are permanently deleted.

---

### User Story 2 - Develop and export a photo (Priority: P1)

The photographer opens a photo, adjusts white balance, exposure and tone while watching the image and histogram, crops, sharpens, compares before and after, copies the edits to similar photos, and exports a JPEG.

**Why this priority**: This is the core replacement for Lightroom's Develop module.

**Independent Test**: Edit one ARW, export it, and compare the export with the viewport. Confirm the ARW's checksum has not changed.

**Acceptance Scenarios**:

1. **Given** an open photo, **When** the user drags a light slider, **Then** the image and RGB histogram follow the drag.
2. **Given** a completed drag, **When** it is released, **Then** exactly one history entry is recorded, not one per intermediate value.
3. **Given** an edited photo, **When** the user undoes, or reverts to an earlier history entry, **Then** that state is restored and later entries stay available in history.
4. **Given** an edited photo, **When** the user zooms to 1:1, **Then** full-resolution detail appears with the same edits applied.
5. **Given** an edited photo, **When** it is exported as JPEG, **Then** the export uses full-resolution data and the saved edits, and the original is unchanged.
6. **Given** an open photo, **When** the user crops, straightens, rotates or flips it, **Then** the result shows at once and can be changed or reset later without loss.
7. **Given** an open photo at 1:1, **When** the user changes sharpening or noise reduction, **Then** the view shows the same result the export will have.
8. **Given** an edited photo, **When** the user copies chosen groups of settings to other selected photos, **Then** only those groups change, and each photo gets its own history entry. Crop is not copied unless chosen.

---

### User Story 3 - Work on one library from web and desktop (Priority: P1)

The photographer uses the desktop app at a workstation and a browser elsewhere. Both connect to the same server and show the same library.

**Why this priority**: Shared access from several clients is an explicit requirement and shapes every other part of the system.

**Independent Test**: Open the same library in one desktop and one web client, change a photo in each, and confirm both converge without a reload.

**Acceptance Scenarios**:

1. **Given** two connected clients, **When** one changes a rating or edit, **Then** the other shows it without a manual refresh.
2. **Given** two clients editing the same photo from the same starting state, **When** both save, **Then** the second save is reported as a conflict and neither edit is silently lost.
3. **Given** the same photo and edits, **When** viewed on web and desktop, **Then** the rendered images match within the tolerance in SC-006.
4. **Given** a client loses its connection, **When** it reconnects, **Then** it shows current state, and any unsaved change is kept and offered for saving.

---

### User Story 4 - Let an external agent work on the library (Priority: P1)

The photographer connects their own AI agent to Yeuta over MCP. The agent finds photos, looks at rendered previews, rates and tags them, adjusts edits and starts exports. The photographer watches the results in the UI and can undo them.

**Why this priority**: MCP interaction is an explicit requirement, with the same standing as the UI.

**Independent Test**: Connect a standard MCP client. Ask it to find a photo, raise exposure, inspect the result and export it, with no UI open.

**Acceptance Scenarios**:

1. **Given** a connected agent, **When** it searches with the filters the UI offers, **Then** it gets the same photos the UI would show.
2. **Given** a photo, **When** the agent requests a preview, **Then** it receives an image rendered with the current or proposed edits. Previewing proposed edits saves nothing.
3. **Given** the photo is open in a UI, **When** the agent changes its edits, **Then** the UI shows the new result, and history shows that the change came from the agent.
4. **Given** the user changed a photo after the agent read it, **When** the agent saves edits based on the old state, **Then** the save is rejected with the current state so the agent can retry.
5. **Given** a long export, **When** the agent starts it, **Then** it gets a job reference immediately and can check progress or cancel.
6. **Given** photos the agent was asked to discard, **When** it removes them from the catalog or deletes their files, **Then** the result is the same as in the UI, and the UI can restore them.
7. **Given** a photo changed after the agent read it, **When** the agent asks to delete its file, **Then** that photo is skipped and reported, and the others are deleted.
8. **Given** any feature available in the UI, **When** the agent looks for it, **Then** a tool exists that achieves the same result.
9. **Given** a folder in the library, **When** the agent asks to process it, with or without its subfolders, **Then** only the photos in that folder are affected, and the agent can first see which photos those are without changing anything.
10. **Given** a folder or chosen photos, **When** the agent moves them into another library folder, **Then** the same files move as in the UI, with everything in the folder, whole stacks and companion files, the catalog shows the new location, and the result lists every photo that was moved or skipped with a reason.

---

### User Story 5 - Stack related shots (Priority: P2)

The photographer groups bursts, brackets and near-identical frames into stacks, as in Lightroom. A collapsed stack takes one place in the grid and shows its cover photo.

**Why this priority**: Bursts and brackets otherwise fill the grid and slow down culling.

**Independent Test**: Auto-stack a shoot containing bursts, change a cover, collapse and expand stacks, unstack one, and confirm no rating, edit or original changed.

**Acceptance Scenarios**:

1. **Given** several selected photos, **When** the user groups them, **Then** they form one stack with the active photo as its cover.
2. **Given** a stack, **When** it is collapsed, **Then** only the cover and a photo count show. Expanding it shows all members in order.
3. **Given** a stack, **When** the user reorders it, changes its cover, removes a photo, splits it or unstacks it, **Then** only the grouping changes.
4. **Given** a set of photos, **When** the user auto-stacks by a capture-time gap, **Then** the resulting stacks can be previewed before applying, and photos already in a stack are left alone.
5. **Given** a collapsed stack is selected, **When** the user rates, flags, tags, edits or exports it, **Then** only the cover is affected. When the stack is expanded, the selected members are affected. Moving files is the exception: it always takes the whole stack unless the user chooses otherwise.
6. **Given** an active filter, **When** any member of a collapsed stack matches, **Then** the stack shows its first matching member and the number of matches.
7. **Given** a connected agent, **When** it creates or changes a stack, **Then** connected UIs show the change.

---

### User Story 6 - Find photos with filters (Priority: P1)

The photographer narrows the grid with a filter bar like the one in Lightroom's Library, using text, attributes and metadata.

**Why this priority**: Culling and finding photos in a large library depend on it.

**Independent Test**: In a library with known contents, apply each filter alone and in combination, and compare the results with the expected photos.

**Acceptance Scenarios**:

1. **Given** a folder, collection or the whole library, **When** the user sets filters, **Then** only matching photos from that source show, with the number of matches.
2. **Given** several values chosen in one field, such as two lenses, **When** the filter applies, **Then** photos matching any of them show. Different fields must all match.
3. **Given** the metadata columns, **When** one is filtered, **Then** the others list only values that still occur, with counts.
4. **Given** an active filter, **When** the user turns it off and on, **Then** its settings are kept. One action clears everything.
5. **Given** an active filter, **When** the user saves it, **Then** it becomes a smart collection that stays up to date.

---

### User Story 7 - Select and organize many photos (Priority: P1)

The photographer selects many photos with mouse or keyboard, then acts on all of them or drags them where they belong.

**Why this priority**: Working on photos one at a time is too slow for a real shoot.

**Independent Test**: On web and desktop, select 500 photos in several ways, rate them, drag them to a collection, then undo both actions.

**Acceptance Scenarios**:

1. **Given** the grid, **When** the user clicks, Ctrl/Cmd-clicks, Shift-clicks, uses Shift with the arrow keys, or drags a box over empty space, **Then** the selection changes as in a desktop file manager, including photos scrolled out of view.
2. **Given** several selected photos, **When** one is made active, **Then** it is visibly distinct. It opens in Develop, becomes the cover when stacking, and is the source when copying edits.
3. **Given** several selected photos, **When** the user rates, flags, labels, tags, stacks, exports, removes or pastes edits, **Then** the action covers all of them and the number affected is shown.
4. **Given** several selected photos, **When** one of them is dragged, **Then** all of them move, with a count under the pointer. Dragging an unselected photo drags only that one. Dropping on a folder also takes the rest of each stack and the companion files, as in scenario 10.
5. **Given** a drag, **When** it passes over a folder, collection, tag, stack or photo, **Then** valid targets are highlighted and show what dropping will do. Escape cancels.
6. **Given** a manual collection or an expanded stack, **When** photos are dragged within it, **Then** they are reordered, and other clients show the new order.
7. **Given** RAW files in the operating system's file manager, **When** they are dropped on web or desktop, **Then** they upload and are cataloged. Dropping on a manual collection also adds them to it.
8. **Given** a completed batch or drop, **When** the user undoes it, **Then** every photo returns to its earlier state, except photos changed elsewhere since, which are listed.
9. **Given** a folder in the sidebar, **When** the user chooses an action for it, with or without its subfolders, **Then** the number of photos is shown and only those photos are affected.
10. **Given** selected photos, **When** the user drags them onto a folder in the sidebar, **Then** their whole stacks and companion files are included, the target says how many photos and files will move and where, the files move on disk when dropped, all clients show the new location, and ratings, edits, tags, stacks and collections are unchanged. Undo moves them back.
11. **Given** a folder in the sidebar, **When** the user drags it onto another folder or renames it, **Then** the folder moves with everything in it, including subfolders and files Yeuta does not catalog, and the catalog, watched folders and saved filters follow the new path.

---

### User Story 8 - Calibrated color, lens correction and looks (Priority: P2)

Photos open with color measured for their camera and with corrections for the attached lens. The photographer can apply built-in looks and fine-tune color.

**Why this priority**: It improves every photo, but the editor is usable with baseline color.

**Independent Test**: Develop a color-target shot and a straight-line grid shot per lens, and measure color error and residual distortion.

**Acceptance Scenarios**:

1. **Given** a photo from a calibrated lens, **When** it is opened, **Then** distortion, vignetting and lateral chromatic aberration are corrected, and each correction can be turned off.
2. **Given** a photo from an uncalibrated lens, **When** it is opened, **Then** it remains editable and the missing profile is shown.
3. **Given** an existing edit, **When** a new calibration version is installed, **Then** the edit keeps its original calibration until the user upgrades it.
4. **Given** an open photo, **When** the user changes vibrance, saturation, a color range or the tone curve, **Then** the image and histogram follow.
5. **Given** an open photo, **When** the user picks a built-in look such as a Leica-style or Canon-style one, **Then** the photo shows it at once, its strength can be changed, and it can be removed without affecting other adjustments. Picking only the brand applies that brand's Standard look.

---

### User Story 9 - Merge bracketed exposures to HDR (Priority: P3)

Within the photos or folders the photographer chooses, brackets are merged into one editable HDR photo: without confirmation when the camera marked them, otherwise after review. The photographer then exports a file that shows extended range on HDR displays and looks correct on others.

**Why this priority**: High value for some scenes, but not needed daily.

**Independent Test**: Merge a handheld bracket with a moving subject, then view the export on an SDR and an HDR display.

**Acceptance Scenarios**:

1. **Given** a selected bracket, **When** it is merged, **Then** a new photo linked to its sources appears, aligned and deghosted, and editable like any other. It is stacked with its sources and is at the top of the stack, as the cover. The user can turn stacking off for a merge they start.
2. **Given** frames that cannot be aligned, **When** the merge runs, **Then** it fails with a reason and creates no photo.
3. **Given** a set of photos containing brackets and ordinary bursts, **When** the user or agent runs bracket detection, **Then** the likely brackets are listed with the reason each was grouped, and groups identified from camera metadata are merged without confirmation, each stacked under its merged photo. Other groups wait for review unless automatic merging is set to cover them, and it can also be turned off.
4. **Given** detection settings such as the time gap, number of frames and exposure step, **When** the user or agent changes them, **Then** the next detection uses them. They can be saved as defaults for all clients or used for one run only.

---

### User Story 10 - AI masks, denoise and semantic search (Priority: P3)

The photographer selects a subject, sky or person for local adjustments, denoises high-ISO files, and searches by description.

**Why this priority**: Depends on the earlier pipeline and needs the most model work.

**Independent Test**: Mask and locally adjust a subject, denoise one high-ISO file, and find a photo by text description.

**Acceptance Scenarios**:

1. **Given** an open photo, **When** the user requests a subject mask, **Then** an editable mask appears and adjustments apply only inside it.
2. **Given** a high-ISO photo, **When** denoise finishes, **Then** the result can be compared with and reverted to the original.
3. **Given** an indexed folder, **When** the user or agent searches "red car at night", **Then** results are ordered by relevance.
4. **Given** the default rules, **When** an unedited photo at or above the ISO limit is opened in Develop or exported, **Then** it is denoised without asking, the photo can be edited meanwhile, and the app shows that a rule did it. A photo below the limit is left alone.
5. **Given** denoise rules, **When** the user or agent changes them, overrides them for one run, or turns denoise on or off for one photo, **Then** the most specific choice wins, and photos with saved edits keep their look.

### User Story 11 - Work from a laptop while traveling (Priority: P1)

The photographer copies a shoot to a Linux laptop and culls, edits and exports it there, over a slow connection to the server. The files stay on the laptop, and the catalog stays on the server. At home they copy the files to the server's folder, and everything done on the trip is already attached to them.

**Why this priority**: Travel is occasional, but it decides where files live and where work runs, which is hard to change later.

**Independent Test**: With the connection limited to 1 Mbit/s and cut several times, import, cull, edit and export a shoot on the laptop, once in the app and once with an agent. Then copy the folder to the server and confirm that every rating and edit is there.

**Acceptance Scenarios**:

1. **Given** a folder on the laptop that belongs to the library, **When** RAW files are copied into it, **Then** they appear in the catalog for all clients, and only metadata, a content fingerprint and a thumbnail are sent to the server.
2. **Given** a photo whose file is on the laptop, **When** it is opened, viewed at 1:1 or exported there, **Then** all of that happens on the laptop at full quality, and no original or editing proxy crosses the network.
3. **Given** a connection that is slow or drops, **When** the user rates or edits photos, **Then** each change shows at once, survives a restart, and reaches the server exactly once and in order when the connection allows. The app shows how many changes are waiting.
4. **Given** a waiting edit and a newer edit of the same photo on the server, **When** the waiting edit is sent, **Then** it is reported as a conflict, and the user or agent chooses which to keep.
5. **Given** files copied from the laptop to a watched server folder, **When** they are complete, **Then** the server attaches them to the existing photos with their ratings, edits, tags and collections, and shows that the photos are on the server.
6. **Given** a photo that is only on the server, **When** it is opened on the laptop, **Then** it can be edited from the first small version, sharpens in fixed steps, and stops loading when the user moves on. No mode or setting is needed.
7. **Given** an agent running on the laptop, **When** it connects to the laptop's own MCP address, **Then** it has the same tools as on the server and works on the laptop's files without sending them to the server.
8. **Given** photos selected or open in the desktop app, **When** the agent asks, **Then** it learns which they are, and it can open a photo or show a set of photos in the app.

### Edge Cases

- **Original moved, deleted or on an unmounted drive**: the photo is marked missing. Its ratings, edits and previews remain, and it relinks when the same content reappears.
- **Same content at two paths, or uploaded twice**: cataloged as one photo.
- **Corrupt or truncated ARW**: listed with an error; ingest of other files continues.
- **Camera without a profile, or a RAW variant without full Bayer data**: can be browsed, rated and stacked; Develop is disabled with a reason. HDR photos merged by Yeuta are the exception and can be edited. Adding a camera profile enables Develop for existing photos of that camera.
- **Invalid equipment profile**: rejected with the reason; other profiles keep working.
- **Selected photo leaves the view** because of a filter change: it is deselected, so no action affects photos the user cannot see. Scrolling does not deselect.
- **Photo stops matching the filter after an edit**: during culling it stays until the filter is reapplied or the user moves on, so the grid does not jump.
- **Batch action fails for some photos**: the others still complete, and failures are listed.
- **Photos dropped on a smart collection**: refused, because smart collections are defined by their filter. Dropping on a folder moves the files. Dropping on the folder they are already in does nothing.
- **Stack left with one photo**: the stack is dissolved.
- **Photo added to a second stack**: it moves, since a photo belongs to at most one stack. Grouping a collapsed stack with other photos brings all its members.
- **Stack member's original goes missing**: it keeps its place in the stack.
- **ARW without a usable embedded preview**: a placeholder shows until a preview is rendered.
- **Server restarts during a job**: the job resumes or restarts, with no partial output left at the destination.
- **Disk full during upload or export**: the operation fails with a clear reason and leaves no partial file in the library.
- **Export filename already exists**: the new file gets a distinct name; nothing is overwritten by default.
- **Agent request affecting many photos**: limited per request, with a result reported for each photo.
- **Agent supplies a file path outside the library**: refused.
- **Deleted photo has copies in several places**: the confirmation says so, and all reachable copies move to the trash.
- **File cannot be deleted** (missing, unreachable or on a read-only folder): that photo stays in the catalog and is reported.
- **Deleted file is copied back into a watched folder**: if the photo is still in the trash, it stays there, is marked as reappeared and is offered for restoring. Nothing is restored until the user or an agent asks. If the trash was emptied, the file is ingested as new.
- **Source frames of an HDR merge are deleted**: the merged photo is unaffected.
- **Source frames of an HDR merge are already stacked**: if they are all in one stack, the merged photo goes to the top of it. If they are in several stacks, they move to a new stack under the merged photo, and the other photos stay where they are.
- **File name already exists in the destination folder**: the moved file gets a distinct name, and nothing is overwritten.
- **Move interrupted, or the destination disk is full**: each file ends up complete in exactly one of the two folders, and the catalog matches.
- **File cannot be moved** (missing, changed on disk, or in or to a read-only library folder): that photo stays where it is and is reported.
- **Laptop files removed before the server has its copy**: the photo is marked missing and keeps its data. It is never treated as deleted.
- **Copy into a watched folder pauses or is interrupted**: the file is not cataloged or attached to a photo until its RAW data is complete. Until then it is listed as incomplete.
- **Photo on the laptop, seen from the web app or another computer**: it can be browsed, rated and organized. Develop and export are unavailable, with the name of the computer that has the file.
- **Laptop and server run different versions**: browsing continues, waiting changes are kept, and nothing is sent until the versions match.

## Requirements *(mandatory)*

### Functional Requirements

**Catalog, ingest and stacks**

- **FR-001**: System MUST keep one shared catalog of photos, metadata, ratings, flags, tags, collections, edits and edit history on the server.
- **FR-002**: System MUST ingest RAW files of configured cameras (tested with ARW only) from watched server folders and from client uploads.
- **FR-003**: System MUST show embedded previews before any RAW decoding.
- **FR-004**: System MUST never change the contents of original files. It MUST move or delete them only when a user or agent explicitly requests a move, file deletion, restore or emptying the trash, or undoes one of these.
- **FR-005**: Users MUST be able to rate, flag, color-label, tag, filter and group photos, including smart collections and keyboard-only culling.
- **FR-006**: System MUST identify photos by content, so that moved files relink and exact duplicates are not cataloged twice.
- **FR-038**: Users MUST be able to remove photos from the catalog without touching their files, and restore them.
- **FR-053**: Users MUST be able to delete photos together with their files. Deleted files go to a trash, can be restored to their original location, and stay there until the trash is emptied.
- **FR-054**: Removal, file deletion and emptying the trash MUST be separate actions. The UI MUST confirm the last two, and none of them may run automatically.
- **FR-063**: Users and agents MUST be able to move original files between library folders, by dragging onto a folder, from a menu and through MCP. A move MUST never overwrite a file, and MUST be undoable. Moving a photo that belongs to a stack MUST move the whole stack by default, with a choice to move only the selected photos.
- **FR-065**: Users and agents MUST be able to move or rename a whole folder. Everything in it MUST move, including subfolders and files Yeuta does not catalog, and either the whole folder moves or nothing does. Files that another program adds to the old folder after the switch stay there and are reported.
- **FR-066**: Companion files, meaning XMP, JPEG, HEIF and voice memo files beside an original with the same base name, MUST stay with it when it is moved, renamed, deleted or restored.
- **FR-064**: A move MUST update each photo's folder, path and file name in the catalog together with the file, so folder views, filters and search are correct at once. It MUST keep the photo's identity, capture metadata, ratings, edits, history, tags, stack and collections.
- **FR-055**: System MUST record every move, removal, deletion, restore and emptying with its time, source and affected files.
- **FR-032**: Users MUST be able to create, collapse, expand, reorder, split and remove stacks, choose a stack's cover, and auto-stack by capture-time gap.
- **FR-033**: Stacking MUST NOT change the ratings, tags, edits or originals of its photos.
- **FR-034**: A stack MAY contain photos from different folders, and its grouping MUST be shared by all clients. Whether it is collapsed is kept per client.

**Filtering and sorting**

- **FR-039**: Users MUST be able to filter by text in file name, folder, tags, camera and lens.
- **FR-040**: Users MUST be able to filter by rating (at least, exactly, at most), flag, color label, edited or unedited, and stacked or unstacked.
- **FR-041**: Users MUST be able to filter by capture date, camera, lens, ISO, aperture, shutter speed, focal length, orientation, tag and the computer that has the file, using ranges for numbers and dates.
- **FR-042**: Filters MUST combine as described in Story 6 and be available to agents.
- **FR-043**: Users MUST be able to sort by capture time, import time, edit time, rating or file name, in both directions, and by custom order in manual collections.

**Selection and drag and drop**

- **FR-044**: System MUST support single, toggled, range, box, select-all, invert and clear selection, by mouse and keyboard, across the whole filtered result.
- **FR-045**: Every action that makes sense for several photos MUST work on the whole selection, subject to the rules for collapsed stacks.
- **FR-046**: Users MUST be able to drag photos onto folders (to move the files), collections, tags, stacks and other photos (to stack them), reorder by dragging, and drop RAW files from the operating system to upload them.
- **FR-047**: Every drag action MUST also be possible from a menu or the keyboard.
- **FR-061**: System MUST process only the photos named in a request or inside a folder named in it. It MUST NOT widen that set, except for the rest of a stack when moving and for companion files, both of which are shown beforehand, and a request without a target MUST be refused rather than applied to the whole library. Background work on photos, such as bracket detection and description indexing, MUST run only for folders the user chose. Cataloging is limited to watched folders and uploads. Renaming, merging or deleting a named tag, collection or stack affects the photos that belong to it, and the number affected MUST be available first.
- **FR-062**: Users and agents MUST be able to choose a folder as the target of every batch processing action, with or without its subfolders and optionally narrowed by a filter, and see the affected photos before running it.
- **FR-048**: Users and agents MUST be able to undo and redo their own batch and drag actions, and any action the system took automatically. Emptying the trash cannot be undone.

**Equipment profiles**

- **FR-035**: The owner MUST be able to add, change or disable camera and lens profiles through configuration, without a new software release.
- **FR-036**: System MUST select profiles automatically from each photo's metadata and let the user override the lens profile.
- **FR-037**: A camera profile without calibration data MUST still allow editing, using baseline color. Missing calibration MUST be shown.

**Develop and export**

- **FR-007**: Users MUST be able to adjust temperature, tint, exposure, contrast, highlights, shadows, whites and blacks.
- **FR-049**: Users MUST be able to crop freely or to a fixed aspect ratio, straighten, rotate and flip.
- **FR-050**: Users MUST be able to adjust sharpening and luminance and color noise reduction. New photos get moderate default sharpening. The 1:1 view MUST show these exactly; the fit view may leave them out.
- **FR-051**: Users MUST be able to copy chosen groups of settings from one photo to many.
- **FR-008**: System MUST show a live RGB histogram, before/after comparison, fit view and 1:1 view.
- **FR-009**: System MUST store edits as parameters, with attributed, revertible history.
- **FR-010**: System MUST export full-resolution JPEG to a configured destination on the computer that has the original, from the saved edits as of the time the export was requested.
- **FR-060**: Exports MUST keep the original's metadata by default. Users and agents MUST be able to choose, for each export, which kinds of metadata to leave out.
- **FR-011**: A saved edit MUST keep rendering the same way after software or calibration updates unless the user upgrades it.

**Clients and shared access**

- **FR-012**: System MUST provide web and desktop clients with the same functions in every phase, except the HDR viewport (FR-031) and work on files that are only on a laptop (FR-068). The desktop client is for Linux only. Integration with the operating system, such as file dialogs, may differ.
- **FR-013**: System MUST support several clients connected to one server at once and propagate changes between them.
- **FR-014**: System MUST detect edits and stack changes based on outdated state and reject them without data loss.
- **FR-015**: System MUST accept any client or agent that can reach it, without credentials, and MUST refuse browser requests that originate from other websites.

**Agent access**

- **FR-016**: System MUST expose an MCP server that external agents connect to over the network.
- **FR-017**: Agents MUST be able to do everything users can do in the UI, including moving files, removing photos, deleting files, restoring and emptying the trash. Changing display state, such as zoom and collapsed stacks, is excluded, apart from FR-073.
- **FR-018**: UI and agent actions MUST follow the same validation, conflict and history rules.
- **FR-019**: No client or agent may read, write or delete files outside the library, trash and export destinations. Deletion requests MUST name the photos explicitly, not by filter, and MUST skip photos changed since the requester last read them.
- **FR-059**: Every adjustable setting in every feature MUST have a documented default that gives a usable result without further input. UI and agents MUST get the same defaults.
- **FR-020**: Every feature in any phase MUST ship with its agent equivalent at the same time.

**Files on a laptop**

- **FR-067**: A Linux desktop computer MUST be able to hold library folders of its own. Their originals MUST stay there, and only metadata, content fingerprints and thumbnails MUST be sent to the server.
- **FR-068**: Photos with a file on the computer in use MUST be opened, viewed at 1:1, rendered for agents and exported on that computer, using that file.
- **FR-069**: Changes made on a desktop computer MUST be stored there first, sent in order, survive restarts, and be applied exactly once. Waiting changes MUST be visible and follow the same conflict rules as any other change. They MUST be sent ahead of images.
- **FR-070**: When the same content appears in another library folder, on any computer, System MUST attach it to the existing photo after comparing the whole file. Users and agents MUST be able to see on which computers a photo's files are.
- **FR-071**: Photos that are only on the server MUST load on a desktop computer in fixed steps of increasing size and be editable from the first. System MUST NOT measure the connection or need a mode to do this, and MUST NOT transfer originals on its own.
- **FR-072**: A desktop computer MUST offer agents running on it an MCP address with the same tools as the server. It MUST accept connections from that computer only, and no request to the server may read, change, move or delete files on it.
- **FR-073**: Agents on a desktop computer MUST be able to see which photos are selected and open in the app, open a photo there, and show a set of photos.

- **FR-074**: GPU features MUST work on AMD and NVIDIA GPUs alike and MUST NOT require one vendor's hardware, driver or libraries. The GPU is found when the program runs. Where no usable GPU is found, or GPU work fails, System MUST use the CPU and show that it does.

**Background work**

- **FR-021**: Long operations MUST run as jobs with progress, cancellation and failure reasons, without blocking browsing or editing.

**Calibration, color, HDR and formats**

- **FR-022**: System MUST apply the color profile of the photo's camera, when it has one, and correct distortion, vignetting and lateral chromatic aberration for calibrated lenses. Calibration for the reference set is included where public data exists.
- **FR-023**: Users MUST be able to apply looks with adjustable strength.
- **FR-058**: System MUST ship a set of built-in looks styled after well-known camera brands, with a Standard look as the default of every brand, and let the owner add more through configuration. No look is applied by default.
- **FR-052**: Users MUST be able to adjust vibrance, saturation, hue, saturation and luminance per color range, and a tone curve for all channels or each one.
- **FR-024**: System MUST merge exposure brackets with alignment and deghosting into an editable photo, and by default stack it with its sources. The merged photo MUST be at the top of the stack, as its cover.
- **FR-056**: System MUST find likely exposure brackets in a chosen set of photos from capture time, exposure settings and, where available, the camera's bracketing metadata. Complete groups identified from camera metadata MUST be merged without confirmation by default, within the photos detection was run on. Detection MUST NOT run by itself, except on new photos in folders the user chose for it. No folder is chosen by default. Users and agents MUST be able to turn this off or extend it to all groups, and to review groups that were not merged. Automatic merging MUST stack each merged photo with its sources as in FR-024. It MUST NOT change the source files, ratings or edits, or merge the same group twice.
- **FR-057**: Users and agents MUST be able to configure bracket detection: the largest time gap, fewest and most frames, smallest exposure step and total range, which exposure settings may vary, and whether camera metadata is used. Every setting MUST have a default and a stated range.
- **FR-025**: System MUST export AVIF, JPEG XL and gain-map HDR JPEG.
- **FR-026**: System MUST identify visually similar photos for review, without deleting any.

**Test data**

- **FR-077**: Tests, benchmarks, spikes and calibration MUST NOT use the owner's own files, not even as copies. They MUST use generated files, or public files whose license allows it, stored in the repository with Git LFS and listed with source, license and checksum. The owner trying a release on their own photos is normal use, and nothing from it becomes test data.

**AI and display**

- **FR-027**: System MUST generate editable subject, sky and person masks for local adjustments.
- **FR-028**: System MUST denoise RAW data using the noise profile of the photo's camera. A profile MUST be able to describe a change in the camera's gain behavior at given ISO values. Denoise is unavailable for cameras without a noise profile.
- **FR-075**: System MUST decide by rules whether and how strongly to denoise a photo. By default it MUST denoise photos at or above a set ISO and leave others alone. Rules MUST run only for photos that are opened in Develop, exported or named in a denoise request, and MUST NOT change a photo whose edits are already saved.
- **FR-076**: Users and agents MUST be able to change the rules, including different rules for a camera, folder or other filter, turn automatic denoise off, override the rules for one request, and choose on or off for single photos.
- **FR-029**: System MUST support search by text description, within the photos or folders chosen for indexing.
- **FR-030**: Photo content MUST NOT leave the server for AI processing by Yeuta. Images returned to an agent the owner connected are the exception.
- **FR-031**: Desktop MUST show extended-range output on HDR displays where the platform supports it.

### Key Entities

- **Photo**: One image identified by content. Has capture metadata, rating, flag, color label, tags and availability. Is active, removed from the catalog, or in the trash. May be derived from other photos (HDR merge).
- **File location**: Where a photo's original is stored, and whether it is currently reachable.
- **Edit**: The current development parameters of a photo, with a revision and the rendering and calibration versions used.
- **Edit history entry**: One immutable past edit, with its time and source (web, desktop or agent).
- **Stack**: An ordered group of photos whose first member is the cover. A photo belongs to at most one stack.
- **Collection**: A manual group of photos with its own order, or a saved filter.
- **Camera profile**: How to recognize a camera body, which RAW files it produces, and its calibration assets.
- **Lens profile**: How to recognize a lens, and its correction data.
- **Target**: The photos a request works on: named photos, or a folder with or without its subfolders.
- **Companion file**: An XMP, JPEG, HEIF or voice memo file beside an original with the same base name. It is not cataloged and stays with its original.
- **HDR merge record**: Which source photos were merged, so automatic merging does not repeat it.
- **Computer**: The server or a desktop computer that holds library folders.
- **Waiting change**: A change stored on a desktop computer that the server has not confirmed yet.
- **Operation**: A recorded batch, move, removal or deletion, with its source, affected photos and what is needed to undo it.
- **Job**: A long operation with type, state, progress, result or error.
- **Calibration asset**: A versioned color profile, lens profile, look or noise profile.

## Success Criteria *(mandatory)*

Measured on the owner's server and workstation over a wired local network, unless stated. The reference hardware is recorded with the first measurement.

### Measurable Outcomes

- **SC-001**: 1,000 ARW files on local server storage are browsable within 60 seconds of being added.
- **SC-002**: In a library of 100,000 photos, 95% of filter changes show results within 500 ms.
- **SC-003**: 95% of light, color and crop adjustments in fit view show on screen within 33 ms on desktop and 100 ms on web.
- **SC-004**: An uncached photo shows its preview within 300 ms and is ready to edit within 2 seconds.
- **SC-005**: A change saved in one client shows in other connected clients within 1 second, 95% of the time.
- **SC-006**: For a set of reference edits, web, desktop and export renderings at the same size, without sharpening and noise reduction, differ by an average ΔE2000 of at most 1 and a 99th percentile of at most 2, before JPEG compression.
- **SC-007**: Original checksums are unchanged after the full test suite of ingest, edit, merge and export, and after moving, deleting and restoring files.
- **SC-008**: With no UI open, a standard MCP client completes search, edit, preview and export using only the tool descriptions.
- **SC-009**: Concurrent-edit tests with two clients and an agent lose no saved edit.
- **SC-011**: In a library of 100,000 photos, collapsing or expanding a stack shows within 100 ms, 95% of the time.
- **SC-012**: A test camera profile and a test lens profile can be added and take effect through configuration alone.
- **SC-013**: Rating or tagging 1,000 selected photos, or dropping them on a collection or tag, completes within 2 seconds. Moving files to a folder is excluded, because it depends on the disks.
- **SC-014**: At 1:1, 95% of sharpening and noise reduction changes show within 500 ms.
- **SC-015**: Selecting all photos in a library of 100,000 shows within 200 ms.
- **SC-016**: Every UI feature in a release has a passing test that achieves the same result through MCP alone.
- **SC-010**: The generated color target in `tests/fixtures/` renders with an average ΔE2000 of at most 2 under both of its lights, using the simulated camera's profile. The accuracy of a real camera is not measured.

- **SC-017**: On a laptop with a 1 Mbit/s connection to the server and 200 ms of delay, rating and slider changes on the laptop's own photos meet SC-003, and an uncached photo is ready to edit within 2 seconds.
- **SC-018**: Cataloging 1,000 laptop photos sends at most 100 MB to the server. Opening, editing and exporting one of them sends at most 100 KB.
- **SC-019**: With the connection cut at random points during 1,000 changes, every change reaches the server exactly once, or is reported as a conflict.

## Assumptions

- All clients and agents belong to one user. Access is controlled by network isolation, not by Yeuta: anything that can reach the server has full access, including permanent file deletion.
- The owner keeps backups of originals. The trash protects against mistakes, not against disk failure.
- The server runs on the owner's own hardware and can read the RAW and exported files stored there. Files on a laptop are read only by that laptop.
- Clients need a connection to the server. A desktop computer bridges slow connections and dropouts, but new searches wait while it is disconnected.
- The external agent and its AI model are supplied by the owner. Yeuta neither runs nor pays for them.
- The owner's laptop has one integrated AMD GPU and the other computers have NVIDIA GPUs. Targets are measured on NVIDIA only. AMD is supported by design and tried by the owner on the laptop.
- Interactive editing needs a GPU on the client. Without one, editing works at reduced preview size and outside the SC-003 target.
- Desktop targets Linux only. Web targets current Chrome, Firefox and Safari on desktop-size screens.
- Calibration comes from public data and generated images (FR-077). Where none exists for a camera or lens, that correction is documented as not calibrated. The owner can add their own profiles through configuration, but no test depends on them.
- A configured camera works only if the RAW decoder supports it.
- The numeric targets above are proposed defaults. Only viewport rendering has an early measurement, recorded in the design.
