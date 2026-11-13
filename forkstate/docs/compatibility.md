# Compatibility and transfer

Branch archives use a versioned JSON document containing branch metadata,
base state, and ordered events. Import rejects unknown fields, unsupported
versions, invalid names, invalid event sequences, invalid event operations,
and archives larger than 64 MiB. Imported events are validated before the
destination history is atomically published.

Existing JSONL projects remain readable. The current storage format has no
automatic migration mechanism; future format changes must add an explicit
versioned migration rather than silently reinterpret existing data.

Export/import preserves the archived parent name and fork sequence. Import
does not automatically recreate missing parent branches or merge histories.
Applications should import lineage in dependency order when parent branches
are required.
