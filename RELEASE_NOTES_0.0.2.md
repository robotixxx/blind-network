# BNW 0.0.2

This release adds optional Tor SOCKS transport for BNW relay-to-relay links.

## Changes

- `bnw relay` accepts `-tor-socks 127.0.0.1:9150` to route outbound relay links
  through a local Tor SOCKS5 client.
- Client-side `UseTor` remains optional and off by default.
- Includes Windows 32-bit and 64-bit packages, Linux builds for supported
  architectures, and SHA-256 checksums.

Tor must already be installed and running locally for Tor transport. Some Tor
exits may refuse a target relay port. The relay's advertised BNW address remains
public while its outbound links use Tor SOCKS transport.
