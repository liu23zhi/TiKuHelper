#!/usr/bin/env bash
# Build tools/userexam-crypto/dist/userexam-crypto.exe inside the Linux
# Dockerfile userexam-builder stage. PyInstaller does not cross-compile: this
# runs the real 64-bit Windows CPython and PyInstaller under Wine, then runs
# the packaged exe with --selftest in an isolated directory.
#
# The official Python installer is a 32-bit bootstrapper that installs a
# 64-bit runtime. Debian/Ubuntu's "wine" metapackage is not enough by itself:
# both wine64 and wine32 must be installed. Pair the real 64-bit loader with
# its matching wineserver for Ubuntu 26.04 or the older Ubuntu 24.04 layout.
set -euo pipefail

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
PROJECT_DIR="${SCRIPT_DIR}/../tools/userexam-crypto"
cd "${PROJECT_DIR}"

export WINEPREFIX="${WINEPREFIX:-/opt/wineprefix}"
export WINEARCH=win64
export WINEDEBUG="${WINEDEBUG:--all}"
export WINEDLLOVERRIDES="${WINEDLLOVERRIDES:-mscoree,mshtml=}"
export PYTHONUTF8=1
export PIP_DISABLE_PIP_VERSION_CHECK=1

if [[ -x /usr/lib/x86_64-linux-gnu/wine/wine && -x /usr/lib/x86_64-linux-gnu/wine/wineserver ]]; then
    WINE64=/usr/lib/x86_64-linux-gnu/wine/wine
    WINESERVER=/usr/lib/x86_64-linux-gnu/wine/wineserver
else
    WINE64=/usr/lib/wine/wine64
    WINESERVER=/usr/lib/wine/wineserver64
fi
PYTHON_VERSION=3.11.9
PYTHON_HOME='C:\Python311'
PYTHON_EXE="${PYTHON_HOME}\\python.exe"
PYTHON_INSTALLER="/tmp/python-${PYTHON_VERSION}-amd64.exe"
PYTHON_INSTALLER_URL="https://www.python.org/ftp/python/${PYTHON_VERSION}/python-${PYTHON_VERSION}-amd64.exe"
PYTHON_INSTALLER_SHA256=5ee42c4eee1e6b4464bb23722f90b45303f79442df63083f05322f1785f5fdde

test -x "${WINE64}"
test -x "${WINESERVER}"
command -v xvfb-run >/dev/null
command -v curl >/dev/null

run_pip() {
    local attempt
    for attempt in 1 2 3; do
        # PyPI occasionally drops a connection mid-resolution; retry the same
        # hash-checked install rather than weakening or caching the result.
        if timeout 300s xvfb-run -a "${WINE64}" "${PYTHON_EXE}" -m pip install \
            --no-cache-dir --retries 5 --timeout 60 "$@"; then
            return 0
        fi
        echo "[userexam] pip attempt ${attempt}/3 failed; retrying" >&2
        "${WINESERVER}" -w || true
        sleep 3
    done
    return 1
}

echo "[userexam] [1/6] Installing CPython ${PYTHON_VERSION} x64 in Wine"
if [ ! -f "${WINEPREFIX}/system.reg" ]; then
    timeout 90s xvfb-run -a "${WINE64}" wineboot --init
    "${WINESERVER}" -w
fi
if [ ! -x "${WINEPREFIX}/drive_c/Python311/python.exe" ]; then
    curl -fsSLo "${PYTHON_INSTALLER}" "${PYTHON_INSTALLER_URL}"
    printf '%s  %s\n' "${PYTHON_INSTALLER_SHA256}" "${PYTHON_INSTALLER}" | sha256sum -c -
    timeout 240s xvfb-run -a "${WINE64}" "${PYTHON_INSTALLER}" /quiet \
        InstallAllUsers=0 "TargetDir=${PYTHON_HOME}" Include_test=0 Include_launcher=0 \
        Include_doc=0 Include_tcltk=1 Include_pip=1 Shortcuts=0 AssociateFiles=0 PrependPath=0
    "${WINESERVER}" -w
    rm -f "${PYTHON_INSTALLER}"
fi
test -x "${WINEPREFIX}/drive_c/Python311/python.exe"
timeout 60s xvfb-run -a "${WINE64}" "${PYTHON_EXE}" -c \
    'import struct, sys, tkinter, _sqlite3; assert sys.version_info[:2] == (3, 11) and struct.calcsize("P") == 8 and tkinter.TkVersion >= 8.6; print("Python", sys.version.split()[0], "x64 / Tk", tkinter.TkVersion)'
"${WINESERVER}" -w

echo "[userexam] [2/6] Installing hash-pinned PyInstaller toolchain"
run_pip --only-binary=:all: --require-hashes -r requirements-build.txt
"${WINESERVER}" -w

echo "[userexam] [3/6] Installing hash-pinned SQLite3MC runtime into _vendor"
rm -rf -- _vendor build dist
run_pip --only-binary=:all: --require-hashes --no-deps --target _vendor -r requirements.txt
"${WINESERVER}" -w
test -s _vendor/apsw/__init__.cp311-win_amd64.pyd

echo "[userexam] [4/6] Building the single-file Windows PE"
timeout 300s xvfb-run -a "${WINE64}" "${PYTHON_EXE}" -m PyInstaller \
    --noconfirm --clean userexam_crypto.spec
"${WINESERVER}" -w

EXE=dist/userexam-crypto.exe
test -s "${EXE}"
UNEXPECTED="$(find dist -mindepth 1 -maxdepth 1 ! -name userexam-crypto.exe -print -quit)"
if [ -n "${UNEXPECTED}" ]; then
    echo "dist contains more than the single-file exe: ${UNEXPECTED}" >&2
    exit 1
fi
EXE_SIZE="$(wc -c < "${EXE}")"
if [ "${EXE_SIZE}" -lt 5000000 ]; then
    echo "built exe is too small (${EXE_SIZE} bytes); refusing a folder-style build" >&2
    exit 1
fi
MAGIC="$(od -An -tx1 -N2 "${EXE}" | tr -d ' \n')"
if [ "${MAGIC}" != "4d5a" ]; then
    echo "built file is not a Windows PE (expected MZ header, got ${MAGIC})" >&2
    exit 1
fi
echo "[userexam] size=${EXE_SIZE} sha256=$(sha256sum "${EXE}" | awk '{print $1}')"

echo "[userexam] [5/6] Running --selftest from an isolated directory"
SELFTEST_DIR="$(mktemp -d /tmp/userexam-selftest.XXXXXX)"
trap 'rm -rf -- "${SELFTEST_DIR}"' EXIT
cp "${EXE}" "${SELFTEST_DIR}/userexam-crypto.exe"
set +e
SELFTEST_OUTPUT="$(cd "${SELFTEST_DIR}" && USEREXAM_PASSWORD=userexam-build-selftest \
    timeout 180s xvfb-run -a "${WINE64}" ./userexam-crypto.exe --selftest)"
SELFTEST_STATUS=$?
set -e
"${WINESERVER}" -w || true
printf '%s\n' "${SELFTEST_OUTPUT}"
if [ "${SELFTEST_STATUS}" -ne 0 ]; then
    echo "isolated --selftest failed with exit code ${SELFTEST_STATUS}" >&2
    exit 1
fi
printf '%s\n' "${SELFTEST_OUTPUT}" | grep -Fq '"roundtrip": "encrypt->decrypt OK"'
printf '%s\n' "${SELFTEST_OUTPUT}" | grep -Fq '"frozen": true'

echo "[userexam] [6/6] Verified: one Windows PE, no sibling runtime, self-test passed"
