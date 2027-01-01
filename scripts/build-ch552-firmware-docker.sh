#!/usr/bin/env bash
set -euo pipefail

# Build and verify firmware/Ch552WebHid from source inside Docker (amd64 stage).
# Downloads pinned CH55xDuino 0.0.26 headers and SDCC build.13407_4 with SHA-256 verification.
SDCC_URL="https://github.com/DeqingSun/ch55xduino/releases/download/0.0.20/sdcc-mcs51-amd64-ubuntu20.04-linux2.5-20220422-13407_4.tar.bz2"
SDCC_SHA256="d006621d0a55ec81e04bd3b8bbf6952f2cdd6e1f6400748eeea15ba11d613964"
CORE_URL="https://github.com/DeqingSun/ch55xduino/releases/download/0.0.26/ch55xduino-core-0.0.26.tar.bz2"
CORE_SHA256="435610ce367f6952f71beba25228d34b435dc15efe4d1dc46855a7f0034571b0"

TOOLS_DIR="/opt/ch552-toolchain"
mkdir -p "$TOOLS_DIR/sdcc" "$TOOLS_DIR/core" /build/web/public/firmware/ch552-webhid

curl -fsSL --retry 3 -o /tmp/sdcc.tar.bz2 "$SDCC_URL"
echo "$SDCC_SHA256  /tmp/sdcc.tar.bz2" | sha256sum --check -
tar -xjf /tmp/sdcc.tar.bz2 -C "$TOOLS_DIR/sdcc"
rm -f /tmp/sdcc.tar.bz2

curl -fsSL --retry 3 -o /tmp/core.tar.bz2 "$CORE_URL"
echo "$CORE_SHA256  /tmp/core.tar.bz2" | sha256sum --check -
tar -xjf /tmp/core.tar.bz2 -C "$TOOLS_DIR/core"
rm -f /tmp/core.tar.bz2

SDCC_EXE="$(find "$TOOLS_DIR/sdcc" -type f -path '*/bin/sdcc' | head -n 1)"
VARIANT_DIR="$(find "$TOOLS_DIR/core" -type d -path '*/variants/ch552' | head -n 1)"
test -x "$SDCC_EXE"
test -d "$VARIANT_DIR"

export CH552_SDCC_BIN="$(dirname "$SDCC_EXE")"
export CH552_VARIANT_DIR="$VARIANT_DIR"

cd /build/firmware/Ch552WebHid
python3 -B tools/build.py
python3 -B tools/verify.py

test "$(stat -c %s /build/web/public/firmware/ch552-webhid/Ch552WebHid.bin)" -eq 14336
test "$(stat -c %s /build/web/public/firmware/ch552-webhid/Boot0.bin)" -eq 6656
test "$(stat -c %s /build/web/public/firmware/ch552-webhid/OnlyA.bin)" -eq 5632
test "$(stat -c %s /build/web/public/firmware/ch552-webhid/Boot0Copier.bin)" -eq 1024
test -s /build/web/public/firmware/ch552-webhid/manifest.json
test -s /build/web/public/firmware/ch552-webhid/flash.html
test -s /build/web/public/firmware/ch552-webhid/recover.html
