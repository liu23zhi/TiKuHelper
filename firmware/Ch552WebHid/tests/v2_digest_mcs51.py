"""Verify linked CH552 SHA-256 instructions with uCsim, not physical Flash or USB timing."""

import argparse
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
LENGTHS = (0, 1, 3, 54, 55, 56, 63, 64, 65, 119, 120, 127, 128, 129,
           255, 256, 257, 512, 2048, 0x15e0, 0x1660, 0x17e0, 0x3000)


def test(sdcc, s51, work):
    (work / "probe.c").write_text(
        '#include "Digest.h"\n'
        'volatile __xdata uint8_t polls;\n'
        'void digest_poll(void) { ++polls; }\n'
        'void main(void) { for (;;) {} }\n', encoding="ascii")
    compiler = [sdcc, "-mmcs51", "--model-small", "--opt-code-size",
                "-DDIGEST_POLL", "-I" + str(ROOT / "v2")]
    subprocess.run([*compiler, "-c", ROOT / "v2" / "Digest.c", "-o", "Digest.rel"],
                   cwd=work, check=True)
    subprocess.run([*compiler, "--xram-loc", "0x94", "--xram-size", "876",
                    "--code-size", "14336", "probe.c", "Digest.rel"], cwd=work, check=True)
    symbols = dict((key, int(address, 16)) for address, key in re.findall(
        r"\b([0-9A-F]{8})\s+_(\w+)\s+", (work / "probe.map").read_text()))
    entry = symbols["image_digest"]
    param = symbols["image_digest_PARM_2"]
    # Emulator-only data and trampoline sit outside the physical user image.
    data = bytes((i + 97) & 255 for i in range(max(LENGTHS)))
    commands = ['file "probe.ihx"']
    expected = []

    def write_rom(address, values):
        commands.append(f"set memory rom {address:#x} " + " ".join(map(str, values)))

    for i in range(0, len(data), 32):
        write_rom(0x4000 + i, data[i:i + 32])
    for length in LENGTHS:
        # SDCC small model: pointer in DPTR, second argument little-endian in data.
        code = [0x75, 0x81, 0x60, 0x90, 0x40, 0, 0x75, param, length & 255,
                0x75, param + 1, length >> 8, 0x12, entry >> 8, entry & 255]
        write_rom(0x8000, code + [0x80, 0xfe])
        commands.append(f"set memory xram {symbols['polls']:#x} 0")
        commands.append(f"run 0x8000 {0x8000 + len(code):#x}")
        answer = hashlib.sha256(data[:length]).digest() + bytes([(length + 72) // 64])
        for i, byte in enumerate(answer):
            address = symbols["polls"] if i == 32 else symbols["digest"] + i
            commands.append(f"expr /x (0xcafe0000+xram[{address}])")
            expected.append((length, i, byte))
    (work / "test.cmd").write_text("\n".join(commands + ["quit", ""]), encoding="ascii")
    log = subprocess.check_output([s51, "-q", "-b", "-C", "test.cmd"], cwd=work,
                                  text=True, stderr=subprocess.STDOUT, timeout=120)
    results = re.findall(r"^cafe([0-9a-f]{4})$", log, re.M | re.I)
    if len(results) != len(expected):
        raise RuntimeError("Incomplete CPU run:\n" + log[-800:])
    for (length, i, want), got in zip(expected, results):
        if int(got, 16) != want:
            raise AssertionError(f"length {length}, digest/poll byte {i}: expected {want}, got 0x{got}")
    print(f"s51: {len(LENGTHS)} SHA-256 lengths, {len(results)} byte/poll checks passed")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    data = Path(os.getenv("ARDUINO_DIRECTORIES_DATA", Path.home() / ".arduino15"))
    parser.add_argument("--sdcc", default=str(data / "packages/CH55xDuino/tools/sdcc/build.13407_4/bin/sdcc"))
    parser.add_argument("--s51", default="s51")
    args = parser.parse_args()
    if not shutil.which(args.sdcc) or not shutil.which(args.s51):
        parser.error("Specify --sdcc and --s51 or install the project compiler and uCsim")
    with tempfile.TemporaryDirectory(prefix="ch552-digest-") as temp:
        test(Path(shutil.which(args.sdcc)).resolve(), Path(shutil.which(args.s51)).resolve(), Path(temp))
