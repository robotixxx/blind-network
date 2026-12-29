#!/bin/sh
set -eu

version=v0.0.3
release="https://github.com/robotixxx/blind-network/releases/download/$version"
raw="https://raw.githubusercontent.com/robotixxx/blind-network/$version"
mode=${1:-}

case "$mode" in
  ''|--run|--service) ;;
  *) echo 'Usage: install-linux.sh [--run|--service]' >&2; exit 2 ;;
esac
if [ "$(id -u)" -eq 0 ]; then
  echo 'Run this installer as your normal user, without sudo.' >&2
  exit 1
fi

case "$(uname -m)" in
  x86_64|amd64) asset_arch=amd64 ;;
  i386|i486|i586|i686|x86) asset_arch=386 ;;
  aarch64|arm64) asset_arch=arm64 ;;
  armv5*) asset_arch=armv5 ;;
  armv6*) asset_arch=armv6 ;;
  armv7*|armv8l) asset_arch=armv7 ;;
  loongarch64|loong64) asset_arch=loong64 ;;
  mips) asset_arch=mips ;;
  mipsel) asset_arch=mipsle ;;
  mips64) asset_arch=mips64 ;;
  mips64el) asset_arch=mips64le ;;
  ppc64) asset_arch=ppc64 ;;
  ppc64le) asset_arch=ppc64le ;;
  riscv64) asset_arch=riscv64 ;;
  s390x) asset_arch=s390x ;;
  *) printf 'Unsupported Linux architecture: %s\n' "$(uname -m)" >&2; exit 1 ;;
esac

if command -v curl >/dev/null 2>&1; then
  download() { curl -fsSL --retry 3 "$1" -o "$2"; }
elif command -v wget >/dev/null 2>&1; then
  download() { wget -q "$1" -O "$2"; }
else
  echo 'Install curl or wget, then run this installer again.' >&2
  exit 1
fi

tmpdir=$(mktemp -d "${TMPDIR:-/tmp}/bnw-install.XXXXXX")
cleanup() {
  rm -f "$tmpdir"/bnw-linux-* "$tmpdir"/SHA256SUMS "$tmpdir"/bnwrc-vps "$tmpdir"/dir-vps.key.pub
  rmdir "$tmpdir" 2>/dev/null || true
}
trap cleanup EXIT HUP INT TERM

asset="bnw-linux-$asset_arch"
download "$release/$asset" "$tmpdir/$asset"
download "$release/SHA256SUMS" "$tmpdir/SHA256SUMS"
expected=$(awk -v name="dist/$asset" '$2 == name { print $1 }' "$tmpdir/SHA256SUMS")
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$tmpdir/$asset" | awk '{ print $1 }')
elif command -v shasum >/dev/null 2>&1; then
  actual=$(shasum -a 256 "$tmpdir/$asset" | awk '{ print $1 }')
else
  echo 'sha256sum or shasum is required to verify the download.' >&2
  exit 1
fi
if [ -z "$expected" ] || [ "$expected" != "$actual" ]; then
  echo 'Download checksum did not match; refusing to install.' >&2
  exit 1
fi

download "$raw/bnwrc-vps" "$tmpdir/bnwrc-vps"
download "$raw/deploy/vps/dir-vps.key.pub" "$tmpdir/dir-vps.key.pub"
if [ "$mode" = "--service" ]; then
  download "$release/bnw-proxy@.service" "$tmpdir/bnw-proxy@.service"
fi
if [ "$(wc -c < "$tmpdir/dir-vps.key.pub")" -ne 32 ]; then
  echo 'Downloaded directory public key has an invalid size.' >&2
  exit 1
fi

data_dir="$HOME/.local/share/bnw"
bin_dir="$HOME/.local/bin"
mkdir -p "$data_dir/data" "$bin_dir"
cp "$tmpdir/$asset" "$data_dir/bnw-bin.new"
chmod 0755 "$data_dir/bnw-bin.new"
mv "$data_dir/bnw-bin.new" "$data_dir/bnw-bin"
if [ ! -e "$data_dir/bnwrc-vps" ]; then
  cp "$tmpdir/bnwrc-vps" "$data_dir/bnwrc-vps"
  chmod 0644 "$data_dir/bnwrc-vps"
fi
if [ ! -e "$data_dir/data/dir-vps.key.pub" ]; then
  cp "$tmpdir/dir-vps.key.pub" "$data_dir/data/dir-vps.key.pub"
  chmod 0644 "$data_dir/data/dir-vps.key.pub"
fi

cat > "$bin_dir/bnw" <<'WRAPPER'
#!/bin/sh
bnw_home="$HOME/.local/share/bnw"
cd "$bnw_home" || exit 1
exec "$bnw_home/bnw-bin" "$@"
WRAPPER
chmod 0755 "$bin_dir/bnw"

echo "Installed BNW 0.0.3 ($asset_arch) under $data_dir."
case ":$PATH:" in
  *":$bin_dir:"*) ;;
  *) echo "Add $bin_dir to PATH to run 'bnw' by name." ;;
esac

if [ "${1:-}" = "--run" ]; then
  "$bin_dir/bnw" proxy -config bnwrc-vps
elif [ "$mode" = "--service" ]; then
  if ! command -v systemctl >/dev/null 2>&1 || ! command -v sudo >/dev/null 2>&1; then
    echo 'systemd and sudo are required for --service.' >&2
    echo 'Use --run to start the proxy in the current terminal instead.' >&2
    exit 1
  fi
  service_name="bnw-proxy@$(id -un).service"
  sudo -v
  sudo cp "$tmpdir/bnw-proxy@.service" /etc/systemd/system/bnw-proxy@.service
  sudo chmod 0644 /etc/systemd/system/bnw-proxy@.service
  sudo systemctl daemon-reload
  sudo systemctl enable --now "$service_name"
  echo "BNW proxy is running as a system service for $(id -un) and will start at boot."
  echo "Check it with: sudo systemctl status $service_name"
else
  echo 'Start the local proxy with: ~/.local/bin/bnw proxy -config bnwrc-vps'
  echo 'Or enable the optional systemd service with: install-linux.sh --service'
fi
