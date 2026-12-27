#!/usr/bin/env python3
"""Convert an Intel HEX file to a flat binary image."""

from __future__ import annotations

import argparse
from pathlib import Path


class IntelHexError(ValueError):
    """Raised when an Intel HEX file is malformed or inconsistent."""


def parse_intel_hex(path: Path, fill: int = 0xFF) -> bytes:
    if not 0 <= fill <= 0xFF:
        raise ValueError("fill must be between 0 and 255")

    memory: dict[int, int] = {}
    base_address = 0
    maximum_address = 0
    saw_eof = False

    with path.open("r", encoding="ascii") as stream:
        for line_number, raw_line in enumerate(stream, 1):
            line = raw_line.strip()
            if not line:
                continue
            if not line.startswith(":"):
                raise IntelHexError(f"line {line_number}: missing ':' prefix")

            try:
                record = bytes.fromhex(line[1:])
            except ValueError as exc:
                raise IntelHexError(f"line {line_number}: non-hex characters") from exc

            if len(record) < 5:
                raise IntelHexError(f"line {line_number}: record is too short")

            byte_count = record[0]
            if len(record) != byte_count + 5:
                raise IntelHexError(
                    f"line {line_number}: byte count does not match record length"
                )
            if sum(record) & 0xFF:
                raise IntelHexError(f"line {line_number}: checksum mismatch")

            address = (record[1] << 8) | record[2]
            record_type = record[3]
            data = record[4 : 4 + byte_count]

            if record_type == 0x00:
                absolute_address = base_address + address
                for offset, value in enumerate(data):
                    target = absolute_address + offset
                    previous = memory.get(target)
                    if previous is not None and previous != value:
                        raise IntelHexError(
                            f"line {line_number}: conflicting data at 0x{target:X}"
                        )
                    memory[target] = value
                maximum_address = max(maximum_address, absolute_address + byte_count)
            elif record_type == 0x01:
                if byte_count != 0:
                    raise IntelHexError(f"line {line_number}: invalid EOF record")
                saw_eof = True
                break
            elif record_type == 0x02:
                if byte_count != 2:
                    raise IntelHexError(f"line {line_number}: invalid segment address record")
                base_address = int.from_bytes(data, "big") << 4
            elif record_type == 0x04:
                if byte_count != 2:
                    raise IntelHexError(f"line {line_number}: invalid linear address record")
                base_address = int.from_bytes(data, "big") << 16
            elif record_type in (0x03, 0x05):
                if byte_count != 4:
                    raise IntelHexError(f"line {line_number}: invalid start address record")
            else:
                raise IntelHexError(
                    f"line {line_number}: unsupported record type 0x{record_type:02X}"
                )

    if not saw_eof:
        raise IntelHexError("missing EOF record")

    image = bytearray([fill]) * maximum_address
    for address, value in memory.items():
        image[address] = value
    return bytes(image)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("input", type=Path, help="Intel HEX input file")
    parser.add_argument(
        "output",
        type=Path,
        nargs="?",
        help="binary output file; defaults to input name with .bin suffix",
    )
    parser.add_argument(
        "--fill",
        default="0xFF",
        help="byte value used for gaps, accepted as decimal or 0x-prefixed hex",
    )
    args = parser.parse_args()

    try:
        fill = int(args.fill, 0)
        output = args.output or args.input.with_suffix(".bin")
        image = parse_intel_hex(args.input, fill)
        output.write_bytes(image)
    except (OSError, ValueError, IntelHexError) as exc:
        parser.error(str(exc))

    print(f"Wrote {len(image)} bytes: {output}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
