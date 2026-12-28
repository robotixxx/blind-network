---
title: "BNW 0.0.2 Release Notes | Optional Tor Relay Transport"
description: "BNW 0.0.2 adds optional Tor SOCKS transport for outbound relay links and includes Windows and Linux downloads."
permalink: /release-notes/0.0.2/
---

# BNW 0.0.2

This release adds optional Tor SOCKS transport for BNW relay-to-relay links.

## Changes

- `bnw relay` accepts `-tor-socks 127.0.0.1:9150` to route outbound relay links
  through a local Tor SOCKS5 client.
- Client-side `UseTor` remains optional and off by default.
- Includes Windows 32-bit and 64-bit packages, Linux builds for supported
  architectures, and SHA-256 checksums.

Tor must already be installed and running locally for Tor transport. This does
not turn Tor relays into BNW relays, hide a relay's advertised address, or add
Tor anonymity guarantees to BNW. Some Tor exits may refuse a target relay port.
BNW remains experimental and unaudited; do not use it for sensitive traffic.
