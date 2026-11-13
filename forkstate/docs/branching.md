# Branch lifecycle

Branches are independent local event histories with immutable recorded
lineage metadata. A branch may be forked from the current head or from a
historical sequence. Promotion remains conservative: only an unchanged
head-forked child can be promoted into its parent.

## Archive

Archiving preserves metadata, state, and history but makes the branch
read-only. Appends fail with an explicit error. Archive publication is synced
and coordinated with append, read, and promotion operations through a stable
per-branch lifecycle lock.

## Delete

The `branch delete` command removes only non-main leaf branches. Deletion is
rejected while child branches exist. The lifecycle lock prevents active
runtime operations from overlapping deletion. Deleted branch data is not
recoverable through FORKSTATE; applications should back up or export data
before deletion.

Rename, export, and import are not yet implemented. Destructive operations
currently have no interactive confirmation because the CLI is non-interactive;
callers should provide their own confirmation before invoking deletion.
