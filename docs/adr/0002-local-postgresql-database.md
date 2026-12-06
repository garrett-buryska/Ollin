# Local PostgreSQL database

Ollin uses a local PostgreSQL instance on the Ubuntu server as its sole database, rather than an embedded database or external managed DB.

## Considered Options

- **SQLite (embedded in Go)**: Zero separate database daemon and single-file backups, but less suited for concurrent multi-user writes, full-text search indexing, and future homeserver modules.
- **External / managed database**: Violates the zero-external-dependencies, 100% offline requirement.

## Consequences

- Self-hosters must run PostgreSQL locally on their Ubuntu server (and configure its connection string in `.env`).
- Ollin gains native full-text search (`tsvector`), JSONB, strict relational constraints, and concurrent write safety without an external service.
