#!/usr/bin/env python3
"""Build self-contained Windows client zip files for GitHub releases."""

from pathlib import Path
import shutil
import sys
import zipfile


root = Path(__file__).resolve().parent.parent
dist = root / "dist"
pubkey = root / "deploy/vps/dir-vps.key.pub"
config = root / "bnwrc-vps"
starter = root / "windows/start-proxy.bat"
readme = root / "windows/README.txt"

if not pubkey.is_file():
    sys.exit(f"missing directory public key: {pubkey}")

for arch in ("amd64", "386"):
    exe = dist / f"bnw-windows-{arch}.exe"
    if not exe.is_file():
        sys.exit(f"missing Windows build: {exe}")
    archive = dist / f"bnw-windows-{arch}.zip"
    with zipfile.ZipFile(archive, "w", compression=zipfile.ZIP_DEFLATED) as bundle:
        bundle.write(exe, "bnw.exe")
        bundle.write(config, "bnwrc-vps")
        bundle.write(pubkey, "data/dir-vps.key.pub")
        bundle.write(starter, "start-proxy.bat")
        bundle.write(readme, "README.txt")
    print(f"Created {archive.relative_to(root)}")
