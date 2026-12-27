# MultiProtocol

[Русское руководство](README.ru.md) · [Releases](https://github.com/CShark-root/multiprotocol/releases) · [License](LICENSE)

MultiProtocol is a self-hosted VPN panel for **Xray, Hysteria 2 and sing-box**. Manage users, traffic limits and routing on one Linux server or across several VPSs.

Give each person one subscription link. When you add a server or change a port, they can refresh the subscription in their app. WireGuard devices get a separate QR code or configuration file.

![MultiProtocol dashboard with sample user counts, server load, daily traffic and core status](docs/dashboard-en.png)

[Install](#install) · [Connect a device](#connect-your-first-device) · [Manage servers](#day-to-day-use) · [Move to another VPS](docs/migration.md)

## Install

You need a Linux server with systemd and root access. The installer supports Ubuntu 22.04+ and Debian 12+ on x86-64 and ARM64.

```bash
curl -fsSL https://raw.githubusercontent.com/CShark-root/multiprotocol/main/install.sh | sudo bash
```

The [installer](install.sh) downloads the latest release, checks its SHA-256 checksum, installs the panel and all three cores, and configures BBR. It leaves existing Docker and Amnezia containers alone.

1. Copy the full HTTPS address printed at the end of the installation. Keep the port and secret path in your bookmark.
2. Open that address and compare the certificate fingerprint in your browser with the one printed in the terminal.
3. Create your administrator account or restore a MultiProtocol backup. For a first-run restore, use the setup code from the **new** server.
4. On a fresh setup, the wizard lets you keep the server IP, configure DuckDNS or enter your own domain. Review panel settings and enable two-factor authentication. Save each form separately. You can reopen the wizard from **Settings**.

If you lose the address, run this on the server. It also shows the setup code while the panel is waiting for its first administrator.

```bash
sudo -u panel panel show-url -data-dir /var/lib/panel
```

## Connect your first device

Create an inbound, open its port in your VPS firewall, then create a user. Open the user's connection list to copy a subscription link, scan a QR code or download a profile. Treat these as credentials.

| Connection | What to check |
| --- | --- |
| VLESS or Trojan with REALITY | Match the transport to the client. Xray supports TCP, gRPC and XHTTP. |
| Hysteria 2 | Allow UDP. A TCP listener on the same port number can coexist with it. |
| WireGuard | The suggested port is UDP 51820. Import the `.conf` file or scan the QR code. Use a separate user for each device that connects simultaneously. |
| MASQUE | Use UDP for HTTP/3 or TCP for HTTP/2. Pick a free port and use the dedicated Xray JSON profile or a compatible client. |
| TUIC, AnyTLS or ShadowTLS | These run on sing-box. Check that the client supports the chosen protocol. |

The panel also supports VMess, Shadowsocks 2022 and VLESS with REALITY on sing-box. Subscription formats include only the connections the target client can use. WireGuard profiles are distributed separately. Hiding a profile stops new downloads. Disable the user to revoke access with a previously issued key.

**MASQUE** requires a recent Xray build. We tested it with 26.11.9. Only share a MASQUE inbound with users who trust each other, since Xray can pass packets between tunnel addresses outside the usual routing rules.

## Day-to-day use

- Set traffic quotas, reset dates, speed limits and expiry dates per user. When a quota runs out, block access or reduce the connection speed.
- Route selected destinations through WARP, another server or a custom outbound. WARP supports WireGuard and MASQUE.
- Add a server from the **Servers** page using the generated join command. Keep the join code private.
- Enable two-factor authentication, configure Telegram alerts and schedule encrypted backups.

Changing the list of active users can restart Xray and interrupt existing connections. A client may need to reconnect. Editing a user's note alone does not restart the core.

## Update

Make a backup first. Use the update button in the panel or run the installation command again. Existing data stays in `/var/lib/panel`. The installer keeps the installed cores unless you request an update.

| Installer variable | Purpose |
| --- | --- |
| `MP_VERSION=v0.1.53` | Install a specific release. |
| `UPDATE_CORES=1` | Update the cores along with the panel. |
| `PUBLIC_HOST=vpn.example.org` | Override the address used in client links. |
| `NODE_JOIN` | Install an agent with a join code from the main panel. |

For example, to update the panel and cores together, run

```bash
curl -fsSL https://raw.githubusercontent.com/CShark-root/multiprotocol/main/install.sh | sudo env UPDATE_CORES=1 bash
```

**Upgrading from v0.1.52?** Update the main panel first, then its agents. Check the installed versions on the Servers page. Traffic deduplication and command acknowledgements require both ends to be updated.

If a node loses contact with the panel, running cores keep serving clients. Access changes take effect after the node reconnects. At startup, an offline agent can use a cached configuration up to 24 hours old if its connection settings and geo database checksums still match.

## Back up and restore

A CLI backup contains the database, settings and master key. The archive is **not encrypted**. Save a copy off the server and keep it private.

```bash
sudo -u panel panel backup -data-dir /var/lib/panel -out /var/lib/panel/backup.tar.gz
```

The command refuses to overwrite an existing file. Choose a new filename for each backup. To move to another server, install the panel there and choose the restore option on the first screen.

For a console restore, put the archive somewhere the `panel` user can read it. Stop the service and check that the restore succeeds before starting it again.

```bash
sudo systemctl stop panel
sudo -u panel panel restore -data-dir /var/lib/panel /var/lib/panel/backup.tar.gz
sudo systemctl start panel
```

For an encrypted Telegram backup, use the `.mpbk` file and enter the backup password when prompted. Sign in again after restoration. If the server address changed, update the host used for client links.

## Troubleshooting

```bash
panel version
sudo systemctl status panel
sudo journalctl -u panel -n 100 --no-pager
```

If the panel opens but a client cannot connect, check the selected server, the core status and the firewall rule for the correct transport. For REALITY connections, check the client core version too.

The main service starts the VPN cores. The `panel-net` helper handles port hopping and speed limits. The `panel-amnezia` helper manages existing Amnezia installations. Remote nodes use `panel-agent`.

## Build from source

Use Go 1.27.5+ and Node.js 22+. Build the web app first because Go embeds its output in the binary.

```bash
npm ci --prefix web
npm run build --prefix web
go test ./...
go build -o bin/panel ./cmd/panel
```

For local development, run the backend and frontend in separate terminals.

```bash
go run ./cmd/panel -dev -no-local-agent -data-dir data-dev
```

```bash
npm run dev --prefix web
```

Open [localhost:5173/dev/](http://localhost:5173/dev/). The development backend listens on loopback without TLS. Omit `-no-local-agent` to test with locally installed cores.

## License

[MIT](LICENSE)
