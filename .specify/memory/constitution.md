# Yeuta Constitution

## Core Principles

### I. Non-Destructive Originals & Explicit File Lifecycle

- Original RAW and source files MUST never be modified in place.
- Catalog removal, file deletion to trash, restore, and emptying the trash MUST remain separate,
  explicit, audited actions; none of them MAY run automatically.
- Every edit MUST be stored as versioned parameters with optimistic concurrency (`base_revision`)
  and append-only edit history; reverting MUST append a new revision rather than rewriting history.

### II. Single Server Authority & UI-MCP Parity

- `yeutad` MUST be the sole owner of PostgreSQL and all catalog mutations, serving desktop, web,
  and external MCP agents through one shared application use-case layer (`internal/app`).
- On a desktop computer, `yeuta-local` MAY stand between its users and `yeutad`. It MUST forward every
  catalog change to `yeutad`, MUST NOT decide conflicts itself or act as a second catalog, and MUST do
  file work only on that computer's own files.
- Every UI feature shipped in a release MUST have equivalent capability through MCP, verified by a
  passing test that achieves the same result through MCP alone.

### III. Independent Roles (NON-NEGOTIABLE)

- The orchestrator MUST NOT edit product code, tests or harnesses.
- Every writing task MUST have exactly one executor. Executors MAY write at the same time only in
  separate worktrees, on lanes that the task graph in tasks.md marks as independent and whose paths
  do not overlap. At most three MAY run at once.
- One executor MUST integrate each wave, and only it MAY write files shared between lanes. Nothing is
  accepted until it is verified on the integrated source.
- Verification and review MUST use separate fresh-context agents that did not write the change.
- Source and HEAD MUST stay frozen while a verifier or reviewer reads them.

### IV. Evidence-Gated Acceptance

- Every acceptance criterion MUST map to a test or check in tasks.md.
- Behavior changes MUST have a test that fails before the change and passes after it.
- Each milestone in tasks.md MUST end with verification, and the feature MUST end with independent
  review.
- Each review scope MUST have at most three review rounds. Confirmed Critical or Important
  findings block acceptance.

### V. Human Approval

- Implementation MUST NOT start before a human approves the spec, plan and tasks.
- New E2E resource costs MUST be approved by a human before execution.

## Architectural & Technical Constraints

- **Go binaries without cgo**: `cmd/yeutad`, `cmd/yeuta-local` and `cmd/yeuta` MUST build without cgo. Native RAW
  decoding, HDR merging, ONNX inference, and native image encoding MUST run in the isolated
  `yeuta-worker` helper process over stdio/files. Pure-Go encoders MAY run in `yeutad` for
  thumbnails and previews; exports MUST be encoded by the worker.
- **Framework isolation**: Only `ui/` and `cmd/yeuta/` MAY import `mygo`. The `develop/` package
  MUST perform no I/O and MUST NOT import `mygo`, so server, desktop, and `js/wasm` share identical
  `EditParams`, constants, and shader sources.
- **Rendering & profile stability**: Any rendering change that alters pixel output MUST introduce a
  new `engine_version` while keeping prior versions available for existing edits. Camera and lens
  profiles MUST be configurable without a new software release.
- **Trust boundary**: Access is controlled by network isolation rather than in-app logins or
  per-client permission tiers. Because any reachable client or agent has full access, destructive
  file actions MUST remain explicit, confirmed in the UI, and recorded in `operations`.

## Development Workflow & Quality Gates

- Features MUST follow the Spec Kit flow: specification (`/speckit.specify`), architecture and
  implementation plan (`/speckit.plan`), task breakdown (`/speckit.tasks`), explicit human approval,
  and role-dispatched implementation (`/speckit.implement`).
- During `/speckit.implement`, work MUST execute through the `e2e-roles` preset roles (Executor,
  Verifier, Reviewer) with run-directory briefs and evidence recorded before marking tasks complete.
- Every milestone MUST pass verification on frozen source before moving on, and the completed
  feature MUST pass independent review and final verification before acceptance.
- The repository default branch is `main`.

## Governance

- This constitution supersedes all other repository practices and guides.
- Amendments require explicit human approval, documented rationale, and a semantic version bump:
  - **MAJOR**: Backward-incompatible governance or principle removals or redefinitions.
  - **MINOR**: New principles, sections, or materially expanded requirements.
  - **PATCH**: Clarifications, wording improvements, or non-semantic refinements.
- Every specification, plan, task list, and independent review MUST check compliance with this
  constitution; any exception MUST be justified in writing and approved by a human.

**Version**: 2.1.0 | **Ratified**: 2026-12-18 | **Last Amended**: 2026-12-18
