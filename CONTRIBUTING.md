# Contributing to Blind_NetWork

Thanks for helping improve BNW. BNW 0.0.3 is ready to use for browsing `.bnw`
sites, running relays, and hosting hidden services.

## Local setup

1. Install a Go version compatible with `go.mod`.
2. Build with `go build -o bin/bnw ./cmd/bnw`.
3. Follow the local network instructions in `README.md`.
4. Keep relay, directory, service, and TLS private keys under `data/`; they are
   ignored by Git and must not be committed.

## Changes

- Keep protocol and cryptographic changes small and document wire-format effects.
- Include a clear description of how a change was checked.
- Do not publish keys, private certificates, user data, or live network secrets.
- Report suspected security problems privately to the repository maintainers
  instead of posting exploit details in a public issue.
