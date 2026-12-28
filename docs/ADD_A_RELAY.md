---
title: "Run a BNW Relay on Linux | systemd and Firewall Setup"
description: "Set up a reachable BNW non-exit relay on Linux with systemd, UFW, and your provider firewall."
permalink: /add-a-bnw-relay/
---

# Add a non-exit relay

This guide adds a relay to the shared BNW directory and keeps it running with
systemd. Use a Linux server with a stable public IP. The relay must be reachable
from the internet on its relay port. Keep `-disable-exit` enabled.

BNW currently uses three-hop circuits, so the directory needs at least three
reachable relays. Running them on separate servers and networks improves
availability; three relay processes on one server still share one failure point.

## Requirements

- A Linux server and the matching BNW binary from the
  [v0.0.1 release](https://github.com/robotixxx/blind-network/releases/tag/v0.0.1).
- The shared directory URL and its public verification key. The public key is
  `deploy/vps/dir-vps.key.pub` in this repository.
- One unused inbound TCP port, such as `7005`, allowed by both the server
  firewall and the hosting provider firewall.

## Install the relay files

Copy the release binary and directory public key onto the server. The example
below assumes the copied files are named `bnw-linux-amd64` and `dir.key.pub` in
your current directory. Choose the binary matching your server architecture.

Create a restricted service account and install the files:

```sh
sudo useradd --system --create-home --home-dir /var/lib/bnw --shell /usr/sbin/nologin bnw
sudo install -d -o bnw -g bnw -m 0750 /var/lib/bnw/data
sudo install -d -o root -g root -m 0755 /opt/bnw/bin
sudo install -o root -g root -m 0755 ./bnw-linux-amd64 /opt/bnw/bin/bnw
sudo install -o bnw -g bnw -m 0644 ./dir.key.pub /var/lib/bnw/data/dir.key.pub
```

If the `bnw` account already exists, skip the `useradd` command.

## Allow the relay port

With UFW, allow the relay's TCP port:

```sh
sudo ufw allow 7005/tcp
sudo ufw status
```

Also allow inbound TCP port `7005` in the server provider's firewall or network
security rules. Do not expose the directory key file or relay identity key.

## Create a systemd service

Create `/etc/systemd/system/bnw-relay-yourname.service`:

```ini
[Unit]
Description=Blind Network relay yourname
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
User=bnw
Group=bnw
WorkingDirectory=/var/lib/bnw
ExecStart=/opt/bnw/bin/bnw relay -nick relay-yourname -listen 0.0.0.0:7005 -advertise YOUR_PUBLIC_IP:7005 -dir YOUR_DIRECTORY_URL -dir-pub /var/lib/bnw/data/dir.key.pub -identity /var/lib/bnw/data/relay-yourname.key -disable-exit
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
UMask=0077
PrivateTmp=true
PrivateDevices=true
ProtectSystem=strict
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
ReadWritePaths=/var/lib/bnw/data

[Install]
WantedBy=multi-user.target
```

Replace `YOUR_PUBLIC_IP` with the server's public IP and `YOUR_DIRECTORY_URL`
with the directory base URL. Use a unique nickname and port for each relay.
Then enable and start it:

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now bnw-relay-yourname.service
sudo systemctl status bnw-relay-yourname.service
```

Follow its logs with:

```sh
sudo journalctl -u bnw-relay-yourname.service -f
```

## Optional Tor transport for relay links

If a Tor client is running on the relay machine with a local SOCKS5 listener at
`127.0.0.1:9150`, add this option to the service's `ExecStart` line:

```text
-tor-socks 127.0.0.1:9150
```

Add `After=tor@default.service` under `[Unit]` so the relay starts after Tor.
Keep the SOCKS port bound to localhost; do not open it in the firewall. Tor
routes the relay's outbound links, but the advertised BNW address remains
public. Some Tor exits may refuse the relay port, so check the BNW relay logs
and test circuit building after enabling this option.

The relay creates its identity key on first start. Keep
`/var/lib/bnw/data/relay-yourname.key` private and reuse it after restarts.
Check the directory's signed relay list to confirm that the new nickname
appears. Test reachability from a different network; a directory listing alone
does not prove that the relay's port is reachable.

Do not remove `-disable-exit`: an exit relay can carry other people's general
internet traffic and needs an explicit policy and operational review.

BNW 0.0.1 is experimental and has not had an independent security audit. The
shared directory remains centralized.
