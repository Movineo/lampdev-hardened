# Security status

Branch names are restricted to ASCII letters, digits, underscore, and hyphen,
with a maximum length of 64 bytes. Log paths are made absolute and canonical
through existing directory/file symlinks before the event and lock paths are
used, preventing ordinary symlink aliases from selecting separate lock files.
Event records reject unknown JSON fields, event keys are capped at 64 KiB, and
individual records are capped at 4 MiB.

This is not yet a complete hostile-filesystem security boundary. Project-root
containment, symlink replacement races, import validation, configurable
resource limits, hardened permissions, and safe destructive lifecycle
operations remain release work. Do not expose a writable project directory to
untrusted users.

FORKSTATE does not roll back external side effects. Applications integrating
network calls, payments, or other effects must capture inputs as events and
make replay behavior explicitly idempotent.
