# Contributing to Blind_NetWork

Thanks for helping test BNW. This is an experimental networking project and is
not ready for sensitive traffic or production deployment.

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

The project needs independent security review before anyone relies on it for
privacy or security.
