---
title: "Get Started with BNW | Windows, Linux, and Firefox"
description: "Install the experimental BNW client on Windows or Linux, configure Firefox to use its SOCKS5 proxy, and troubleshoot .bnw website connections."
permalink: /getting-started/
---

# Getting started with BNW 0.0.1

BNW 0.0.1 is a command-line client. It runs a local SOCKS5 proxy that your
browser can use to open `.bnw` sites. The current shared network is set up for
`.bnw` sites; its relays do not provide general internet exits.

## Windows

1. Open the [v0.0.1 release](https://github.com/robotixxx/blind-network/releases/tag/v0.0.1).
2. Download `bnw-windows-amd64.zip` for 64-bit Windows or
   `bnw-windows-386.zip` for 32-bit Windows.
3. Extract the zip somewhere you can write, such as `C:\BNW`.
4. Double-click `start-proxy.bat`. Keep the black command window open.
5. Configure Firefox as described below.

The package includes the Windows client, the public directory verification key,
and the matching network config. No installer or admin rights are needed.

## Linux

The installer works across Linux distributions and does not call `apt`, `dnf`,
`pacman`, or another package manager. It selects a matching BNW build, verifies
its SHA-256 checksum, and installs it for your user. Start the proxy in the
current terminal with:

```sh
curl -fsSL https://github.com/robotixxx/blind-network/releases/download/v0.0.1/install-linux.sh | sh -s -- --run
```

If `curl` is not installed but `wget` is, use:

```sh
wget -qO- https://github.com/robotixxx/blind-network/releases/download/v0.0.1/install-linux.sh | sh -s -- --run
```

The proxy listens at `127.0.0.1:5165`; leave the terminal open while browsing.
The `--run` option does not need systemd or sudo. To optionally install the
systemd service on a system that uses systemd, replace `--run` with `--service`.
That option needs sudo and starts BNW at boot.

For other supported Linux architectures, use the same command; the installer
selects the matching release build. To install without starting it, remove
`--run`.

## Configure Firefox

1. Open **Settings → General → Network Settings → Settings**.
2. Choose **Manual proxy configuration**.
3. Set **SOCKS Host** to `127.0.0.1`, port to `5165`, and select **SOCKS v5**.
4. Enable **Proxy DNS when using SOCKS v5**, then save.
5. Open the [first BNW website](http://aglisfx5b3kn6ajuk5foc3gyf6lvjmy3ypoetqqzk3zkif4fp6caf6xb.bnw/).

The `.bnw` address only resolves through a BNW-aware client. A normal browser
without the proxy will not be able to open it.

## Stop the proxy

Press `Ctrl+C` in the window running BNW. In Firefox, return to Network Settings
and switch back to **No proxy** if you want to browse the regular web directly.

## Troubleshooting

- **`gh` or the proxy command is not found:** open the extracted folder and run
  `start-proxy.bat`; on Linux run `./bnw proxy -config bnwrc-vps` from `~/bnw`.
- **Address already in use:** close the other program listening on port `5165`,
  or stop the other BNW proxy window first.
- **Firefox says it cannot find the site:** check that the proxy window is
  running, Firefox uses SOCKS v5 on `127.0.0.1:5165`, and proxy DNS is enabled.
- **Connection times out:** the shared network or the site may be offline. Try
  again later and check the project issues for updates.
- **HTTPS certificate warning:** the demo HTTPS certificate is self-signed.
  Use the HTTP link for the simple demo, or accept the warning only if you
  understand the risk.

## Verify a download

The release includes `SHA256SUMS`. On Linux, after downloading the checksum
file and binaries into the same directory, run:

```sh
sha256sum -c SHA256SUMS
```

On Windows PowerShell, compare a downloaded file's hash with its line in
`SHA256SUMS`:

```powershell
Get-FileHash .\bnw-windows-amd64.zip -Algorithm SHA256
```
