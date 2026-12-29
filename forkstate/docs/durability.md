# Durability and recovery

> **Legacy/dual-format notice:** this page describes branch JSONL behavior for
> the generic integer-map runtime. Payguard additionally uses per-payment
> `events.jsonl` streams and AES-GCM encrypted callback inbox files. The
> payment event stream remains source-of-truth and its `<events>.sha256`
> sidecar is required.

Appends hold the stable sidecar lock, write one newline-terminated JSON
record, and call `File.Sync` before reporting success. A successful append or
replacement also publishes a `<events.jsonl>.sha256` sidecar through a synced
temporary file and directory rename. Replacement histories are synced before
rename and the containing directory is synced afterward.

On open, FORKSTATE reloads the file while holding the same lock. It preserves
all newline-terminated records and truncates only an incomplete final record.
A complete malformed record is reported as corruption. If synchronization
fails, the handle enters a failed state and must be reopened; a later open
determines which newline-terminated records were present.

These guarantees are established by unit tests and injected write/sync
failures, not by power-loss testing. The supported behavior is currently
limited to local filesystems on the tested Linux environment. Network
filesystems, unsupported operating systems, and arbitrary external side
effects are not claimed to have the same semantics.

History integrity is opt-in for compatibility: `history verify` (or
`Branch.VerifyHistory`) checks the persisted sidecar against the ordered event
history. Logs created before sidecars were introduced remain readable, but
explicit verification reports a missing-integrity error until they are
rewritten by a successful append or replacement.
