---
title: "BNW 0.0.3 Release Notes | Persistent Directory State"
description: "BNW 0.0.3 adds persistent signed directory records, versioned CLI builds, and refreshed Windows and Linux client packages."
permalink: /release-notes/0.0.3/
---

# BNW 0.0.3

BNW 0.0.3 updates the network client and directory for regular use.

## Changes

- The directory saves relay registrations and signed `.bnw` service descriptors
  to an owner-only state file and restores them at startup.
- State updates use an atomic file replacement; saved relay and service
  signatures are checked again when the directory starts.
- `bnw version` reports the installed client version.
- Windows 32-bit and 64-bit packages and supported Linux builds have been
  rebuilt. `dist/SHA256SUMS` contains their SHA-256 hashes.
- The BNW Browser bundle now includes the BNW 0.0.3 Linux network client.

The directory state path defaults to `data/directory-state.json` and can be
changed with `bnw dir -state <path>` or the `DirectoryState` config directive.
