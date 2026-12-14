# Database Migrations

## Rules

1. **Never modify or delete existing `.sql` files.**
   `krun_schema_migrations` records the SHA-256 checksum of every applied migration. Editing an already-merged migration breaks deployed databases with `database migration history does not match this binary`.
2. **Always add a new, strictly increasing migration file** (`NNNN_<name>.sql`, e.g. `0002_add_foo.sql`).

## Rollback-Safe (`online`) Migrations

Use `NNNN_online_from_MMMM_<name>.sql` (where `1 <= MMMM < NNNN`, e.g. `0002_online_from_0001_add_foo.sql`) when older binaries from version `MMMM` onward must remain able to start and roll back safely after the migration is applied.

Follow the **Expand-Contract** pattern:
- **Expand (`NNNN_online_from_MMMM_...sql`)**: Only make backward-compatible, additive changes so older binaries still work:
  - Add new tables or indexes.
  - Add new columns as nullable or with a `DEFAULT` (never bare `NOT NULL`).
  - Do **not** `DROP`, rename, or narrow/alter existing columns or tables still used by older binaries.
- **Contract (later migration `0003_...sql`)**: Once all instances are on the new version and rollback to `MMMM` is no longer needed, drop the obsolete tables or columns in a separate migration.
