# Blind Network (BNW) 0.0.3

**Website:** [robotixxx.github.io/blind-network](https://robotixxx.github.io/blind-network/)

BNW is an onion-routing network. It lets a BNW client reach
sites with `.bnw` addresses through a local SOCKS5 proxy. This release includes
Windows and Linux command-line clients, a small demo site, and instructions for
hosting a site or operating a relay. The 0.0.3 client and directory include
authenticated X25519 handshakes, AES-256-GCM circuit layers, and persistent
directory records.

## Get BNW 0.0.3

Build the current network client locally with the steps below. Release packages
will be attached to the [BNW releases page](https://github.com/robotixxx/blind-network/releases).

- **Windows 64-bit:** download `bnw-windows-amd64.zip`, extract it, then double-click
  `start-proxy.bat`.
- **Windows 32-bit:** download `bnw-windows-386.zip` instead.
- **Linux (supported architectures):** run the installer in any distro with
  `sh`, `curl` or `wget`, and SHA-256 tools. It does not use a distro package
  manager:

  ```sh
  curl -fsSL https://github.com/robotixxx/blind-network/releases/latest/download/install-linux.sh | sh -s -- --run
  ```

  If your distro has `wget` instead of `curl`:

  ```sh
  wget -qO- https://github.com/robotixxx/blind-network/releases/latest/download/install-linux.sh | sh -s -- --run
  ```

- Other Linux builds and individual Windows executables are listed on the release page.

The Windows package contains the client, the directory's public verification key,
and a ready-to-run config. It starts a local SOCKS5 proxy on `127.0.0.1:5165`.
Keep the command window open while browsing. In Firefox, open **Settings → General
→ Network Settings → Settings**, choose **Manual proxy configuration**, set
**SOCKS Host** to `127.0.0.1`, port `5165`, choose **SOCKS v5**, and enable **Proxy
DNS when using SOCKS v5**.

Once the proxy is running, open the first BNW site:

**[http://aglisfx5b3kn6ajuk5foc3gyf6lvjmy3ypoetqqzk3zkif4fp6caf6xb.bnw/](http://aglisfx5b3kn6ajuk5foc3gyf6lvjmy3ypoetqqzk3zkif4fp6caf6xb.bnw/)**

More setup and troubleshooting steps are in [Getting started](docs/GETTING_STARTED.md).

The BNW Browser has its own version and release cycle in the
[BNW_BROWSER repository](https://github.com/robotixxx/BNW_BROWSER).

## Build

```sh
mkdir -p bin
go build -o bin/bnw ./cmd/bnw
```

Build release binaries for Windows 32/64-bit and every Linux architecture
supported by the installed Go toolchain, including ARMv5/6/7:

```sh
./scripts/build-release.sh
```

Artifacts, Windows zip packages, and SHA-256 checksums are written to `dist/`
(ignored by Git and attached to the GitHub release).

BNW reads Torrc-style directives from `bnwrc` with `-config bnwrc`. The included
file sets the local directory, three-hop circuits, SOCKS port `5165`, and service
target port `1565`. Command-line options override config values.

The directory writes signed relay registrations and service descriptors to
`data/directory-state.json` by default. The state file is created with owner-only
permissions and atomically replaced after each accepted update. Use `-state`
with `bnw dir` to choose another path. Keep the directory signing key and state
file on persistent storage when deploying the authority.

`UseTor off` is the default. For client and hidden-service commands, set it to
`on` to send directory requests and first-relay connections through the local Tor
SOCKS5 proxy configured by `TorSocksPort` (sample: `127.0.0.1:9150`). A relay can
also route its outbound relay-to-relay links through a local Tor SOCKS5 proxy by
passing `-tor-socks 127.0.0.1:9150` to `bnw relay`. Tor must be running on that
machine, and the target relay port must be allowed by the chosen Tor exit. This
does not turn Tor relays into BNW relays or hide the relay's advertised public
address. Keep Tor's SOCKS listener bound to localhost.

## Run a local network

Start the directory authority:

```sh
./bin/bnw dir -config bnwrc
```

Start three relays in separate terminals (different identity files and ports):

```sh
./bin/bnw relay -config bnwrc -nick relay1 -listen 127.0.0.1:7001 -advertise 127.0.0.1:7001 -identity data/relay1.key
./bin/bnw relay -config bnwrc -nick relay2 -listen 127.0.0.1:7002 -advertise 127.0.0.1:7002 -identity data/relay2.key
./bin/bnw relay -config bnwrc -nick relay3 -listen 127.0.0.1:7003 -advertise 127.0.0.1:7003 -identity data/relay3.key
```

### Exit traffic

Fetch a URL through a 3-hop circuit:

```sh
./bin/bnw fetch http://example.com/
```

Or run the local SOCKS5 proxy (works for normal hosts and `.bnw` names):

```sh
./bin/bnw proxy -config bnwrc
curl --socks5-hostname 127.0.0.1:5165 http://example.com/
```

Configure a browser to use SOCKS5 at `127.0.0.1:5165` (enable remote DNS resolution).
The proxy accepts SOCKS5 CONNECT requests and carries TCP traffic over BNW circuits.

### Hidden services (`.bnw` names)

A `.bnw` name is derived from the service's Ed25519 public key:
`base32(version || pubkey || checksum) + ".bnw"` (56 characters + `.bnw`).
The address is self-authenticating, so the directory cannot forge a service identity.

Start a local web server on `127.0.0.1:1565`, then:

```sh
./bin/bnw serve -config bnwrc
```

The command prints the service address (`<...>.bnw`). Fetch it from another terminal:

```sh
./bin/bnw fetch http://<...>.bnw/
```

The hidden service forwards its traffic to the configured local port `1565`.
Virtual service ports can map HTTP and HTTPS to different local listeners in
`bnwrc`:

```text
ServicePort 80 127.0.0.1:1565
ServicePort 443 127.0.0.1:8443
```

Run your HTTP site on port `1565` and a TLS-enabled copy on `8443`. With Python
3.14, for example, create a certificate for the printed `.bnw` name (replace the
placeholder and keep the private key outside the website directory):

```sh
BNW_HOST='your-service-address.bnw'
openssl req -x509 -newkey rsa:2048 -nodes -days 365 \
  -keyout data/site.key -out data/site.crt \
  -subj "/CN=$BNW_HOST" -addext "subjectAltName=DNS:$BNW_HOST"
chmod 600 data/site.key
python3 -m http.server 8443 --bind 127.0.0.1 --directory site \
  --tls-cert data/site.crt --tls-key data/site.key
```

Because the certificate is self-signed, browsers will show a trust warning until
you add an exception. For a quick command-line check, `curl -k --socks5-hostname
127.0.0.1:5165 https://your-service-address.bnw/` skips that certificate check.
For public websites, the exit proxy carries HTTPS as raw TCP and the destination
site uses its normal certificate.

or through the SOCKS5 proxy:

```sh
curl --socks5-hostname 127.0.0.1:5165 http://<...>.bnw/
```

How it works:

1. The service builds intro circuits to relays and registers as an introduction point
   (`ESTABLISH_INTRO`).
2. It publishes a signed descriptor (intro points + X25519 intro key) to the directory.
3. A client fetches/verifies the descriptor, picks a rendezvous relay, registers a cookie
   (`ESTABLISH_RENDEZVOUS`), and sends an encrypted introduce request via an intro point.
4. The service builds a circuit to the rendezvous relay and links both circuits.
5. Client and service derive end-to-end AES-256-GCM keys (X25519 handshake), and the
   service signs that handshake with its `.bnw` identity key, so the rendezvous relay
   only sees encrypted stream payloads.

Each relay also signs its X25519 handshake with its Ed25519 identity key from the
directory consensus. Clients verify every hop before accepting its encryption keys.
For ordinary exit traffic, use HTTPS: onion encryption ends at the exit relay, while
hidden-service streams have the additional end-to-end encryption described above.

## Architecture

| Path | Role |
| --- | --- |
| `cmd/bnw` | CLI: `dir`, `relay`, `fetch`, `proxy`, `serve` |
| `internal/protocol` | Cells, relay messages, layered AES-256-GCM onion encryption |
| `internal/cryptoutil` | X25519 handshake + HKDF-SHA256 session keys |
| `internal/directory` | Directory authority, signed consensus, `.bnw` descriptors |
| `internal/relay` | Relay node: CREATE/EXTEND, exit streams, intro & rendezvous points |
| `internal/client` | Circuit builder, stream multiplexing, HTTP client over circuit |
| `internal/bnwaddr` | `.bnw` address encoding/decoding and verification |
| `internal/hidden` | Hidden service host and client rendezvous dialer |

## Encryption

Each circuit hop uses a fresh X25519 handshake whose ephemeral keys are bound
to the relay identity with Ed25519 signatures. HKDF-SHA256 derives independent
forward and backward AES-256-GCM keys. Layer nonces use monotonically increasing
counters and rekey at fixed intervals. Hidden-service sessions add a separately
authenticated X25519 key exchange between the client and service.

## Guides

- [Getting started and browser proxy setup](docs/GETTING_STARTED.md)
- [Host and edit an HTML or PHP site](docs/HOST_A_SITE.md)
- [Add a non-exit relay](docs/ADD_A_RELAY.md)
- [Deploy the initial network to a Debian VPS](deploy/vps/README.md)

## Using the shared network

Open the [first BNW site](http://aglisfx5b3kn6ajuk5foc3gyf6lvjmy3ypoetqqzk3zkif4fp6caf6xb.bnw/)
with the BNW client and browser proxy described in [Getting started](docs/GETTING_STARTED.md).
BNW 0.0.3 is ready to use for browsing `.bnw` sites, running relays, and
hosting hidden services. Get the client from the
[BNW 0.0.3 release](https://github.com/robotixxx/blind-network/releases/tag/v0.0.3).

## Before inviting outside relay operators

- Keep `-disable-exit` enabled on public relays until exit policy and abuse
  handling have been reviewed.
- Keep private keys backed up offline with restrictive permissions. Losing the
  directory key breaks trust for clients; losing a service key changes its
  `.bnw` address.
- Do not put private material in GitHub issues, release artifacts, or the
  website directory.
- Check service health and logs with `systemctl status bnw-*` and
  `journalctl -u bnw-directory -u bnw-relay1 -u bnw-relay2 -u bnw-relay3`.

## Contributing

This project is open for experimentation and community contributions. Start with
the local setup above, then see [CONTRIBUTING.md](CONTRIBUTING.md) for contribution
and security-reporting guidance.
