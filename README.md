# Blind Network (B.N.W)

Blind Network (B.N.W) is an experimental, Tor-like onion routing network written in Go.
It builds 3-hop circuits with real X25519 handshakes and layered AES-256-GCM encryption,
supports exit traffic (HTTP and a local SOCKS5 proxy), and hidden services addressed by
self-authenticating `.bnw` names derived from Ed25519 keys (similar to `.onion`).
Relay X25519 handshakes are signed by relay identity keys, hidden-service rendezvous
handshakes are signed by service identity keys, and AES-GCM layer keys are re-derived
with HKDF every 1,048,576 cells.

> ⚠️ Experimental prototype. It is not audited and does not provide Tor's anonymity or
> security guarantees. Do not rely on it for sensitive traffic.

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

Artifacts and SHA-256 checksums are written to `dist/` (ignored by Git so they
can be attached to a GitHub release separately).

BNW reads Torrc-style directives from `bnwrc` with `-config bnwrc`. The included
file sets the local directory, three-hop circuits, SOCKS port `5165`, and service
target port `1565`. Command-line options override config values.

`UseTor off` is the default. Set it to `on` to send BNW client and hidden-service
directory requests and first-relay connections through the local Tor SOCKS5 proxy
configured by `TorSocksPort` (sample: `127.0.0.1:9150`). This needs a running Tor
client and publicly reachable BNW relays; Tor cannot reach the local demo relays
bound to `127.0.0.1`.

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

## Single-VPS public beta

The `deploy/systemd/` units run one directory and three relays on a single VPS,
plus HTTP and HTTPS demo listeners and the hidden service. The HTTPS listener
uses `deploy/vps/https_server.py`, which works with Debian's Python versions and
loads its certificate and private key from `/var/lib/bnw/data/`. The units run
under the unprivileged `bnw` account and enable basic systemd sandboxing. See
`deploy/vps/README.md` for setup and restart steps.

Inbound TCP ports `7000` through `7003` must be reachable. The relays use
`-disable-exit`, so they serve BNW circuits and hidden-service rendezvous without
offering general-purpose internet exit traffic.

The client example `bnwrc-vps` uses the directory on `162.35.12.214`; copy that
VPS's `dir.key.pub` to `data/dir-vps.key.pub` before using the example. Run
`./bin/bnw proxy -config bnwrc-vps` to connect the local SOCKS5 port to the VPS
network. All three relay processes share one machine in this beta, so this setup
is useful for public testing but does not provide independent relay operators.

## Current beta boundary

- Relays and directory communicate over plain TCP/HTTP. Signatures protect the
  authenticity of relay consensus and service descriptors, but this does not
  provide link confidentiality or protect availability.
- No flow-control (SENDME) or traffic padding yet.
- The directory is centralized; relay registrations and service descriptors are
  stored in memory and expire on restart.
- Three relays on one VPS have one operator, network, and failure point. They do
  not provide meaningful multi-operator anonymity.
- Use only on trusted networks for experiments.

## Before inviting outside relay operators

- Keep `-disable-exit` enabled on public relays until exit policy and abuse
  handling have been reviewed.
- Keep private keys backed up offline with restrictive permissions. Losing the
  directory key breaks trust for clients; losing a service key changes its
  `.bnw` address.
- Do not put private material in GitHub issues, release artifacts, or the
  website directory.
- Treat traffic as observable by the VPS provider and by a single operator who
  controls all current relays. Do not send credentials or sensitive data.
- Use HTTPS for the demo site. Its current self-signed certificate is only for
  testing and browsers will not trust it automatically.
- Check service health and logs with `systemctl status bnw-*` and
  `journalctl -u bnw-directory -u bnw-relay1 -u bnw-relay2 -u bnw-relay3`.

## Contributing

This project is open for experimentation and community contributions. Start with
the local setup above, then see [CONTRIBUTING.md](CONTRIBUTING.md) for contribution
and security-reporting guidance.
