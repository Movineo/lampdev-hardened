# Durability and recovery

Appends hold the stable sidecar lock, write one newline-terminated JSON
record, and call `File.Sync` before reporting success. Replacement histories
are synced before rename and the containing directory is synced afterward.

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
