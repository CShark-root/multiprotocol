<h1 align="center"><img src="web/src/logo.svg" width="46" alt=""> MultiProtocol</h1>

<p align="center">
  A self-hosted VPN panel for <strong>Xray, Hysteria 2 and sing-box</strong> across one or more Linux servers.
</p>

<p align="center">
  <strong><a href="#install">Install</a></strong> ·
  <a href="#inside-the-panel">Features</a> ·
  <a href="docs/migration.md">Migration</a> ·
  <a href="https://github.com/CShark-root/multiprotocol/releases/latest">Latest release</a> ·
  <a href="README.ru.md">По-русски</a>
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/dashboard-dark-en.png">
  <img src="docs/dashboard-en.png" width="100%" alt="MultiProtocol dashboard with sample server load, monthly traffic, active users and core status.">
</picture>

Give each person one subscription link. When you add a server or change a port, they can refresh the subscription in their app without signing in to the panel. WireGuard devices get a separate configuration file or QR code.

**[What's new in v0.2.3](CHANGELOG.md)** — [Uninstall](#uninstall) the panel or agent with one command. Data and backups are kept by default.

## Install

You need a Linux server with systemd and root access. The installer supports Ubuntu 22.04+ and Debian 12+ on x86-64 and ARM64.

```bash
curl -fsSL https://raw.githubusercontent.com/CShark-root/multiprotocol/main/install.sh | sudo bash
```

The [installer](install.sh) downloads the latest release, checks its SHA-256 checksum, installs the panel and all three cores, and configures BBR. It leaves existing Docker and Amnezia containers alone.

1. Copy the full HTTPS address printed at the end of the installation. Keep the port and secret path in your bookmark.
2. Open that address and compare the certificate fingerprint in your browser with the one printed in the terminal.
3. Create your administrator account or restore a MultiProtocol backup. For a first-run restore, use the setup code from the **new** server.
4. On a fresh setup, the wizard lets you keep the server IP, configure DuckDNS or Cloudflare, or enter your own domain. Review panel settings and enable two-factor authentication. Save each form separately. You can reopen the wizard from **Settings**.

If you lose the address, run this on the server. It also shows the setup code while the panel is waiting for its first administrator.

```bash
sudo -u panel panel show-url -data-dir /var/lib/panel
```

## Inside the panel

| Users | Local DNS |
| --- | --- |
| <picture>  <source media="(prefers-color-scheme: dark)" srcset="docs/users-dark-en.png">  <img src="docs/users-en.png" width="100%" alt="User quotas and live transfer rates"></picture> | <picture>  <source media="(prefers-color-scheme: dark)" srcset="docs/dns-dark-en.png">  <img src="docs/dns-en.png" width="100%" alt="Resolver selection and cache settings"></picture> |
| See who is online, how much data each user has left and whose access expires soon. | Query multiple resolvers in parallel, cache replies and set exceptions for ad and threat filters. |

- **Devices.** Get a Telegram alert when a client reports a new device ID. The optional device limit warns you without blocking access.
- **Routing.** Send selected sites through WARP or another server. Use the simulator to check which rule matches a domain.
- **Domains.** Use [Cloudflare](#cloudflare-dns-and-https) for IPv4 updates and certificate renewal. [Split-XHTTP](#split-xhttp) lets uploads and downloads take different paths.

[Connect a device](#connect-your-first-device) · [Update](#update) · [Back up and restore](#back-up-and-restore) · [Troubleshooting](#troubleshooting)

## Панель управления VPN на своём сервере

MultiProtocol — бесплатная панель для ВПН с открытым исходным кодом и русским интерфейсом. Установите её на VPS с Ubuntu или Debian, чтобы управлять Xray, Hysteria 2 и sing-box из браузера. Если у вас несколько серверов, подключите их к одной панели.

Например, можно выдать пользователю одну подписку с VLESS + REALITY и Hysteria 2, задать лимит трафика и получать уведомления о новых устройствах в Telegram. Для WireGuard доступны QR-код и файл конфигурации. Пользователю не нужен доступ к панели.

[Установка на VPS](README.ru.md#установка) · [Возможности панели](README.ru.md#возможности-панели) · [Переход с 3x-ui](docs/migration.md#с-3x-ui-на-multiprotocol) · [Перенос на другой сервер](docs/migration.md#перенос-при-первом-входе)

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

**sing-box 1.14.4** has a [known REALITY compatibility issue](https://github.com/SagerNet/sing-box/issues/4520). If the client explicitly reports this core version, the panel omits VLESS and Trojan REALITY on Xray 26.9.8 or later from the sing-box JSON when another eligible profile is available. If there is no replacement, the original profile stays in the subscription. Check the subscription preview or the user's update history. Updating the client to sing-box 1.14.10 resolved the issue in our tests.

**MASQUE** requires a recent Xray build. We tested it with 26.11.9. Only share a MASQUE inbound with users who trust each other, since Xray can pass packets between tunnel addresses outside the usual routing rules.

## Day-to-day use

- Set traffic quotas, reset dates, speed limits and expiry dates per user. When a quota runs out, block access or reduce the connection speed.
- Route selected destinations through WARP, another server or a custom outbound. WARP supports WireGuard and MASQUE.
- Add a server from the **Servers** page using the generated join command. Keep the join code private.
- Enable two-factor authentication, configure Telegram alerts and schedule encrypted backups.

On supported Xray versions, the panel can add users without interrupting existing connections. Removing access or changing an inbound can still restart the core. Editing a user's note alone does not restart it.

### Access groups and batch creation

In **Users → Access groups**, select the inbounds available to a group. A user's groups are combined, then individual denials are applied. A group with no inbounds grants nothing. **Removing the last group restores access to every inbound except individual denials**, including future inbounds. Existing users keep their current access on upgrade. Hiding an inbound in the subscription alone still allows a direct link. Separately managed Amnezia keys are outside these rules.

Update remote agents along with the panel. An older Hysteria 2 agent may withhold access on all of its ports for users who are only allowed on some of them. Changes reach offline servers once they reconnect.

Under **Users**, open the add user dialog and select batch creation. Generate numbered names or paste one per line, up to 200 at a time. Quotas, expiry, speed and groups apply to each account individually. A name conflict cancels the entire batch. The CSV export contains private subscription links.

### API tokens and webhooks

In **Settings → Integrations**, issue a scoped token or register an HTTPS receiver. Permissions cover the whole panel. Grant access to connection links only when the application needs to distribute credentials. After restoring a backup, recreate tokens and webhook registrations. See the [API and webhook guide](docs/integrations.md) for request examples, signature verification and delivery retries.

### Cloudflare DNS and HTTPS

In **Settings → Panel access**, choose Cloudflare and enter a full hostname such as `vpn.example.org`, your Zone ID and a [Cloudflare API token](https://developers.cloudflare.com/fundamentals/api/get-started/create-token/). Limit the token to that zone with Zone Read and DNS Edit permissions.

The panel manages one IPv4 A record. It asks before taking over an existing record and leaves names with multiple A records alone. Automatic mode checks the outgoing IPv4 address every five minutes. Set the address manually if incoming connections use a different IP. Leave proxying off for direct VPN traffic. Removing the domain from the panel leaves the A record in Cloudflare.

Save the settings and request the first certificate manually. The wildcard option covers both `vpn.example.org` and `*.vpn.example.org`. It does not create DNS records for subdomains. The panel uses [DNS-01](https://letsencrypt.org/docs/challenge-types/) and removes its temporary TXT records after validation. Renewal starts within 30 days of expiry. Wildcard private keys stay on the panel host and are not sent to remote agents.

### Split-XHTTP

On the panel host, open a VLESS + Reality connection, choose XHTTP, then open **Advanced**. Leave the Split-XHTTP domain empty for regular Reality. To split traffic, enter a proxied upload hostname covered by the panel certificate and a separate direct address for downloads. Use a different Reality SNI and the same TCP port on both paths. Port 443 is the simplest choice. See [Cloudflare HTTPS ports](https://developers.cloudflare.com/fundamentals/reference/network-ports/).

Use auto or packet-up. Xray clients must preserve `extra.downloadSettings` on import. The generated Mihomo profile uses direct Reality. The subscription contains the origin address. If the panel certificate is removed, refresh subscriptions to switch to direct Reality. A separate upload hostname avoids changing how you reach the admin panel.

### Local DNS

In **Routing → DNS**, select a built-in DNS over HTTPS provider and enable **Local DNS**. If you select more providers, each receives the same query. The first valid response wins, including NXDOMAIN.

You can combine an ad filter with [HaGeZi Threat Intelligence Feeds](https://github.com/hagezi/dns-blocklists#tif) or use either alone. Mini uses the least memory. Lists refresh daily and retain the last complete copy if an update fails. DNS exceptions take priority over both lists. Routing rules still apply.

Enter one domain per line. Each entry covers subdomains. If you allow `cdn.ads.example.org` under a blocked `ads.example.org`, DNS handles that pair. Blocks without nested exceptions also apply to routing when the core sees the hostname. To apply exceptions to the GeoSite ad preset, move it to DNS on the panel host. Traffic bypassing DNS will then lose that preset's protection.

Add up to three direct HTTPS URLs without query strings or redirects. The list host must have a public IPv4 address. Each file can contain up to 300,000 domain entries and 8 MiB. Supported formats include plain domains, `*.example.org`, `0.0.0.0 example.org` and `||example.org^`. Complex Adblock rules are unsupported.

The cache holds up to 10,000 responses and refreshes popular entries shortly before expiry. Optionally serve stale answers for up to 30 minutes when all resolvers fail. Query logging is off by default. When enabled, administrators can see the last 100 queries held in memory on the panel host until a DNS configuration change or restart.

Updated agents run their own resolver and download lists independently. Older agents, per-domain resolvers and devices using their own DNS can bypass the filters. For full-tunnel sing-box and Mihomo profiles, you can enable Fake IP and refresh the subscription. For WireGuard and MASQUE, Xray handles port 53 queries sent to the DNS addresses in generated profiles.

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

## Uninstall

Run this on the panel host or an agent:

```bash
sudo panel uninstall
```

This stops the local services and removes the program, cores, systemd units, panel nftables rules, and BBR and polkit configuration files. Running kernel settings may persist until reboot. Docker, Amnezia containers and other servers are unaffected.

By default the Linux account `panel`, database, keys, settings and backups stay on disk. Run the installer again to resume using them.

**For a clean removal**, run `sudo panel uninstall --purge` instead. Typing `PURGE` also deletes the `panel` account and both data directories. First move backups outside `/var/lib/panel` and `/var/lib/panel-amnezia`, preferably off the server.

**If the old instructions removed the database but the panel still responds**, check `systemctl show panel -p ActiveState -p FragmentPath`. On Ubuntu 24.04 a missing agent unit could prevent systemd from stopping any of the services. A running process can outlive the executable file. If you need the data and have no backup, attempt recovery of open files before stopping the process.

For older releases without the command or if the binary is already gone, run the same script directly. For a full purge append `--purge` after `bash -s --`.

```bash
curl -fsSL https://raw.githubusercontent.com/CShark-root/multiprotocol/main/cmd/panel/uninstall.sh | sudo bash -s --
```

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
