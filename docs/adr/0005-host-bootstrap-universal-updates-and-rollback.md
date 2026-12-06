# Host bootstrap, universal updates, and pre-update snapshot rollback

To make self-hosting **Ollin Core** and attached **Apps** reproducible and safe to upgrade on a fresh Ubuntu server, host operations are standardized around three scripts in the repository root (`setup.sh`, `update.sh`, and `rollback.sh`) operating on `/opt/ollin/`. `setup.sh` idempotently provisions Docker Engine, Caddy (with its Admin API bound to the Docker bridge gateway IP so **Ollin Core** can reach `http://host.docker.internal:2019`), optional `cloudflared`, and `/opt/ollin/.env` (`0600`). `update.sh` (targeting `all`, `core`, or `<slug>`) captures timestamped `pg_dump` backups (`ollin` and `ollin_app_<slug>`) alongside an immutable image ID/RepoDigest `manifest.json` under `/opt/ollin/backups/<timestamp>/` before pulling any image, retaining the last 5 snapshots. **Ollin Core** also captures each **App**'s `previous_image` before pulling so single-**App** updates can roll back from the **Admin** dashboard, while `rollback.sh <timestamp>` restores the PostgreSQL dump(s) and reverts **Ollin Core** and/or **App** containers from `manifest.json`.

## Considered Options

- **Watchtower or unattended background auto-updates**: Automatically pulls and restarts containers on a schedule, but risks silent schema migrations or breaking **App** updates without a pre-update database snapshot or **Admin** visibility.
- **Tag-only rollback (`docker compose pull` / `:latest`)**: Relies on mutable image tags, which cannot revert a broken `:latest` build once overwritten; recording immutable image IDs and RepoDigests in `installed_apps.previous_image` and `manifest.json` guarantees exact build restoration.
- **Filesystem/LVM volume snapshots instead of `pg_dump`**: Captures raw data-directory blocks, but requires stopping PostgreSQL or risking inconsistent WAL state; logical `pg_dump --clean --if-exists` dumps run online via `docker compose exec -T postgres` and restore cleanly per database.

## Consequences

- Updates remain on-demand (via `./update.sh` on the host or **Update All** in the **Admin** dashboard) and always create a recoverable snapshot in `/opt/ollin/backups/<timestamp>/` before pulling images.
- Partial failures during `ollin update-apps` preserve the pre-update snapshot intact and exit non-zero with explicit `rollback.sh <timestamp>` instructions.
- Local backups under `/opt/ollin/backups/` are pruned to the last 5 snapshots by default (`BACKUP_RETENTION=5`); off-site replication remains outside the scope of the host scripts.
