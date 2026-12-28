#!/bin/sh
set -eu

mkdir -p dist
rm -f dist/bnw-* dist/install-linux.sh dist/SHA256SUMS

build_target() {
	goos=$1
	goarch=$2
	filename=$3
	shift 3
	printf 'Building %s/%s -> dist/%s\n' "$goos" "$goarch" "$filename"
	env CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" "$@" \
		go build -trimpath -ldflags='-s -w' -o "dist/$filename" ./cmd/bnw
}

build_target windows 386 bnw-windows-386.exe
build_target windows amd64 bnw-windows-amd64.exe

for arch in 386 amd64 arm64 loong64 mips mips64 mips64le mipsle ppc64 ppc64le riscv64 s390x; do
	build_target linux "$arch" "bnw-linux-$arch"
done

build_target linux arm bnw-linux-armv5 GOARM=5
build_target linux arm bnw-linux-armv6 GOARM=6
build_target linux arm bnw-linux-armv7 GOARM=7

python3 scripts/package-windows.py
cp scripts/install-linux.sh dist/install-linux.sh
cp deploy/systemd/bnw-proxy@.service dist/bnw-proxy@.service
chmod 0755 dist/install-linux.sh
chmod 0644 dist/bnw-proxy@.service
sha256sum dist/bnw-* dist/install-linux.sh > dist/SHA256SUMS
printf '\nRelease binaries, Windows packages, and checksums are in dist/.\n'
