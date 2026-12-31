# Changelog

## v0.2.3

- Run `sudo panel uninstall` to remove MultiProtocol from a panel or agent host while keeping data, keys and backups. For a full removal, move backups off the host first, run `sudo panel uninstall --purge` and confirm with `PURGE`.
- Fixed an Ubuntu 24.04 issue in the previous manual instructions. A missing agent unit could leave the panel running after its files were deleted. The uninstaller stops and checks each service individually and cleans up the panel's nftables tables.
- Both READMEs now include a [standalone script](cmd/panel/uninstall.sh) for older versions and incomplete removals. Tested on Ubuntu 22.04 and 24.04.

## v0.2.2

### User management

- The Users page now searches, filters and paginates on the server. You can still select matching users across pages for bulk actions.
- The dashboard requests counts and alerts instead of downloading every user record. Routing and Amnezia use smaller lists. Existing calls to `GET /api/users` without query parameters still return the full list.
- The Servers page displays a short message when no remote servers are connected.

### Connections and storage

- Adding a user to an unrelated access group or changing their speed limit no longer forces Xray or sing-box to reload an unchanged configuration. Xray checks all listeners before applying live additions. Revoking access or rotating a key still requires a restart to close existing sessions.
- SQLite migrations process existing records in batches. Log and statistics cleanup uses shorter transactions. Administrator audit history is preserved.
- API request logs record route templates instead of raw paths. Configuration files and TLS keys are written through fresh owner-only temporary files.

### Upgrading from v0.2.1

Use the panel updater or rerun the installer. Back up the panel first. A normal upgrade preserves subscription links and API tokens. **Restoring a panel backup** clears sessions, API tokens and webhooks. Recreate integrations after a restore. The console backup format is unchanged. Keep the archive private because it contains both the database and its key.

[Test report in Russian](docs/audit-0.2.2.md) · [Earlier releases](https://github.com/CShark-root/multiprotocol/releases)
