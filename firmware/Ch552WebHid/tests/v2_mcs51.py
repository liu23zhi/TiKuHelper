"""Run the linked Boot0 and A programs on s51. Flash SFR responses are synthetic."""

import argparse
import binascii
import hashlib
from pathlib import Path
import re
import shutil
import struct
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "tools"))
from build import BASE, CFG, END, ISP, LAYOUT, ihex, unpack_hex

UID = bytes.fromhex("10203040")


def crc16(data):
    return struct.pack("<H", binascii.crc_hqx(data, 0xffff))


def exercise(work, simulator, build, role, image, record, release, hold=False):
    """Drive the reset vector up to the first poll, then query the running code."""
    boot = role == "boot0"
    start = 0 if boot else BASE
    symbols = {name: int(addr, 16) for filename in ("Runtime.rst", "Usb.rst")
               for addr, name in re.findall(r"^\s*([0-9a-fA-F]{6})\s+\d+ _(\w+):",
                                           (build / role / filename).read_text(), re.M)}
    poll = symbols["usb_poll"]
    (work / "fixture.ihx").write_bytes(ihex(image))
    commands = ['file "fixture.ihx"']
    expected, stops = [], []

    def load(space, address, data):
        commands.append(f"set memory {space} {address:#x} " + " ".join(map(str, data)))

    def check(expr, value, label):
        commands.append(f"expr /x (0xcafe0000+({expr}))")
        expected.append((value, label))

    def check_bytes(addr, data, name, space="iram"):
        for i, value in enumerate(data):
            check(f"{space}[{addr+i}]", value, f"{name} byte {i}")

    def call(name, arg=0, count=1):
        # SDCC small model. Place only the test trampoline outside the chip image.
        address = symbols[name]
        trampoline = struct.pack(">BH", 0x90, arg) + struct.pack(">BH", 0x12, address)*count
        for i in range(0, len(trampoline), 32):
            load("rom", 0x4000 + i, trampoline[i:i+32])
        end = 0x4000 + len(trampoline)
        commands.append(f"run 0x4000 {end:#x}")
        stops.append(end)

    def command(op, result):
        request = struct.pack("<2sBBHBBHH", b"TK", LAYOUT["PROTOCOL"], op, 203, 0, 0, 0, 7)
        request = (request + UID).ljust(30, b"\0")
        load("iram", symbols["pkt"], request + crc16(request))
        call("command")
        check_bytes(symbols["pkt"], request[:3] + bytes([op | 0x80, 203, 0, result]), "reply")

    # One breakpoint per actual ROM_CTRL write. No code or journal write is
    # allowed during startup. Verify every translated DataFlash address.
    load("rom", 0x3ffc, UID)
    load("sfr", 0x87, [0x10])  # power-up, no maintenance request
    load("sfr", 0xfe, [0])
    load("sfr", 0xb1, [0])
    commands.extend(["break sfr w 0x86", f"break {poll:#x}", f"run {start:#x}"])
    first, second = LAYOUT["RECORD0"], LAYOUT["RECORD1"]
    sequence = list(range(first, first + 10)) + list(range(second, second + 10))
    if record:
        sequence.extend(range(first, first + 10))
    if not boot:
        sequence.extend((1, 0, 2, 3))  # blank name and its checksum
    for offset in sequence:
        check("sfr[0x86]", 0x8e, "ROM_CMD_READ")
        check("sfr[0x85]*256+sfr[0x84]", 0xc000 + 2*offset, "DataFlash address")
        value = record[offset-first] if first <= offset < first+len(record) else 255
        load("sfr", 0x8e, [value])
        commands.append("run")
    stops.append(poll)
    commands.append(f"clear {poll:#x}")
    check("sfr[0xb9]", 0x86, "internal 24 MHz")
    check("sfr[0xa8]&128", 0, "no interrupts")
    check("sfr[0xb1]&13", 1, "watchdog enabled, Flash locked")
    check("sfr[0xe2]", 0x29, "USB pull-up, busy protection and DMA")
    check("sfr[0xd1]", 0x81, "USB port enabled")
    # SAFE_MOD shares a read-only CHIP_ID alias on the CH552, not on s51.
    load("sfr", 0xa1, [LAYOUT["BOARD"]])
    command(LAYOUT["INFO"], LAYOUT["OK"])
    info = symbols["pkt"]
    phase = record[2] if record and release else 0
    mode = LAYOUT["RECOVERY"] if boot else LAYOUT["NORMAL"] if phase == LAYOUT["CONFIRMED"] else LAYOUT["TRIAL"]
    check(f"iram[{info+7}]", mode, "role")
    check_bytes(info+12, UID + struct.pack("<HHBBB", BASE, END-BASE, phase, release, release * 20)
                + bytes([LAYOUT["BOARD"]]), "identity and partition")
    if boot:
        ticks = LAYOUT["WINDOW"]
        timed = phase == LAYOUT["CONFIRMED"]
        check_bytes(info+24, struct.pack("<H", ticks if timed else 0), "recovery window")
        if hold:
            command(LAYOUT["HOLD"], LAYOUT["OK"])
        call("tick", count=ticks-1)
        check(f"iram[{symbols['next']}]", 0, "no early handoff")
        call("tick")
        check(f"iram[{symbols['next']}]", int(timed and not hold), "handoff eligibility")
    else:
        name = "ChaoXing-Plus-Tools".encode("utf-16le")
        check_bytes(symbols["product"], bytes([2+len(name), 3]) + name, "name", "xram")
        call("tick", count=25)
        check(f"iram[{symbols['beats']}]", int(mode == LAYOUT["NORMAL"]), "trial suppresses heartbeat")
    # An out-of-range write must return false without reaching ROM_CTRL.
    for addr in (0, BASE-2, CFG if boot else BASE, ISP, 0x3ff8, (BASE if boot else CFG)+1):
        call("code_write", addr)
        check("dpl", 0, f"refuse {addr:#x}")
    check("sfr[0xb1]&12", 0, "Flash still locked")
    (work / "test.cmd").write_text("\n".join(commands + ["quit", ""]), encoding="ascii")
    log = subprocess.check_output([simulator, "-q", "-b", "-C", "test.cmd"], cwd=work,
                                  text=True, stderr=subprocess.STDOUT, timeout=45)
    hits = [int(i, 16) for i in re.findall(r"^Stop at 0x([\da-f]+): \(104\)", log, re.M | re.I)]
    values = re.findall(r"^cafe([\da-f]{4})$", log, re.M | re.I)
    if len(values) != len(expected) or hits != stops:
        raise RuntimeError(f"{role} unexpected simulator stops {hits} vs {stops}: {log[-700:]}")
    for (want, label), got in zip(expected, values):
        if want != int(got, 16):
            raise AssertionError(f"{role} {label}: expected {want:#x}, got 0x{got}")
    return len(values)


def test(simulator, build, work):
    release = (ROOT / "Ch552WebHid.bin").read_bytes()
    empty = (build / "empty-a.bin").read_bytes()
    original = (build / "factory-v1.bin").read_bytes()
    first_record = (build / "factory-v1-record0.bin").read_bytes()
    for name, lo, hi in (("boot0", 0, BASE), ("a1", BASE, END), ("a2", BASE, END)):
        code = unpack_hex(build / name / (name+".ihx"), lo, hi)
        if (original if name == "a1" else release)[lo:lo+len(code)] != code:
            raise ValueError("Mismatched linked binary: " + name)
    if not (len(release) == len(original) == len(empty) == ISP and
            release[:BASE] == original[:BASE] == empty[:BASE] and
            empty[BASE:] == b"\xff" * (ISP-BASE)):
        raise ValueError("Unexpected factory or empty image")
    corrupt = bytearray(release)
    # A matching, self-reported checksum is not sufficient. Keep the commit
    # marker and update the trailer too, so only the fixed trust pins reject it.
    corrupt[BASE + 64] ^= 1
    corrupt[END:CFG - 2] = hashlib.sha256(corrupt[BASE:END]).digest()[:30]

    def v2_record(state):
        body = struct.pack("<BBBHH", BASE >> 6, state, 2, 10, 123)
        return b"\xa5" + body + crc16(body)

    confirmed, tried = v2_record(LAYOUT["CONFIRMED"]), v2_record(LAYOUT["TRIED"])
    checks = sum(exercise(work, simulator, build, *case) for case in (
        ("boot0", empty, b"", 0),
        ("boot0", original, first_record, 1),
        ("boot0", release, confirmed, 2, True),
        ("boot0", corrupt, confirmed, 0),
        ("boot0", release, tried, 2),
        ("a2", release, confirmed, 2),
        ("a2", release, tried, 2),
    ))
    print(f"s51: {checks} linked Boot0 and A assertions passed")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--build", required=True, type=Path)
    parser.add_argument("--s51", default=shutil.which("s51") or str(Path.home()/".cache/ch552-webhid/ucsim/usr/bin/s51"))
    args = parser.parse_args()
    if not shutil.which(args.s51):
        parser.error("Install uCsim or specify --s51")
    with tempfile.TemporaryDirectory(prefix="ch552-linked-") as tmp:
        test(Path(shutil.which(args.s51)).resolve(), args.build.resolve(), Path(tmp))
