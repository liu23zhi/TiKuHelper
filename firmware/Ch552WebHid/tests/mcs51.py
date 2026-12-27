#!/usr/bin/env python3
"""Optional uCsim CPU test. Emulates flash SFRs, not USB or real hardware."""
import argparse
import binascii
from pathlib import Path
import re
import shutil
import struct
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
SLOTS = (0x3000, 0x3400)


def test(simulator, build, work):
    commands, expected = [], []

    def load(space, address, data):
        commands.append(f'set memory {space} {address:#x} ' + ' '.join(map(str, data)))

    def call(address, argument):
        # Simulator-only trampoline above chip ROM: MOV DPTR,#arg ; LCALL addr.
        load('rom', 0x4000, struct.pack('>BHBH', 0x90, argument, 0x12, address))
        commands.append('run 0x4000 0x4006')

    def check(expr, value, label):
        commands.append(f'expr /x (0xcafe0000+({expr}))')
        expected.append((value, label))

    if build:
        output = build / 'board'
        shutil.copyfile(output / 'Ch552WebHid.ino.hex', work / 'resident.ihx')
        commands.append('file "resident.ihx"')
        symbols = {name: int(addr, 16) for addr, name in re.findall(
            r'^[CD]:\s+([0-9A-F]+)\s+_(\w+)\s+', (output / 'Ch552WebHid.ino.map').read_text(), re.M)}

    images = [(ROOT / f'apps/heartbeat-v{v}.bin').read_bytes() for v in (1, 2)]
    for v, (image, period) in enumerate(zip(images, (1000, 250)), 1):
        if not 0 < len(image) <= 128 or len(image) % 2:
            raise ValueError(f'v{v}: invalid demo program length')
        for base in SLOTS:
            load('rom', base, image)
            for arg, result in [(65535, v), (65534, period), (0, 0), (period - 1, 0),
                                (period, 1), (period + 1, 1), (65533, 1)]:
                call(base, arg)
                check('(dph<<8)+dpl', result, f'v{v} {base:#x} input {arg}')

    if build:
        # Feed a read-only INFO packet to the actual linked resident. The simulated
        # chip ID is an SFR fixture. Test slot and millisecond counter wraparound.
        load('sfr', 0x81, [0x60])  # upper stack, bypassing SDCC C startup
        load('sfr', 0xa1, [0x52])
        query = b'UR\x01\x01' + bytes(26)
        query += struct.pack('<H', binascii.crc_hqx(query, 0xffff))
        packet = symbols['packet']
        for v, base in enumerate(SLOTS, 1):
            load('rom', base, images[v - 1])
            gen = (v - 2) & 0xffff
            load('rom', base + 0x3f8, struct.pack('<HHBBH', gen, gen ^ 65535, v, v ^ 255, 0x51a5))
        for v, period in [(2, 250), (1, 1000), (0, 0)]:
            call(symbols['firmware_start'], 0xfff0)
            for count in range(3):
                now = (0xfff0 + period * (count + 1) - 1) & 65535
                call(symbols['firmware_tick'], now)
                load('xram', packet, query)
                call(symbols['firmware_command'], now)
                for offset, value in [(6, 0), (7, v), (8, v), (14, count if v else 0)]:
                    check(f'xram[{packet + offset}]', value, f'boot v{v} tick {count} INFO[{offset}]')
            if v:
                load('rom', SLOTS[v - 1], [images[v - 1][0] ^ 1])  # invalid slot must never run

        # Exercise the linked update path as well. s51 has no WCH flash controller:
        # trap the control-register write, inspect the actual word, then simulate
        # success and restore the read aliases for ROM_STATUS and CHIP_ID.
        commands.append('fill rom 0x3000 0x37ff 0xff')
        load('sfr', 0x86, [0x40])
        load('sfr', 0xb1, [0])
        load('sfr', 0xa8, [0x80])
        commands.extend(['break sfr w 0x86', 'break sfr w 0xb1 2'])
        call(symbols['firmware_start'], 0)

        def send(op, v, count=0, offset=0, chunk=b'', crc=0):
            frame = struct.pack('<2sBBHBBHH16sH', b'UR', 1, op, 0, v, count, offset, 1, chunk, crc)
            load('xram', packet, frame + struct.pack('<H', binascii.crc_hqx(frame, 65535)))
            call(symbols['firmware_command'], 0)
            if op != 4:
                check(f'xram[{packet + 6}]', 0, f'v{v} op {op}')

        for v, (base, image) in enumerate(zip(SLOTS, images), 1):
            send(2, v, 5, len(image), crc=binascii.crc_hqx(image, 65535))
            for i in range(0, len(image), 16):
                part = image[i:i + 16]
                send(3, v, len(part), i, part)
            send(4, v)
            words = [(i, word) for i, (word,) in enumerate(struct.iter_unpack('<H', image)) if word != 0xffff]
            writes = [(0x3fe, 0)] + [(i * 2, word) for i, word in words] + [
                (0x3f8, v), (0x3fa, v ^ 65535), (0x3fc, v | ((v ^ 255) << 8)), (0x3fe, 0x51a5)]
            for offset, word in writes:
                check('sfr[0x86]', 0x9a, 'write command')
                check('sfr[0x84]+256*sfr[0x85]', base + offset, 'destination')
                check('sfr[0x8e]+256*sfr[0x8f]', word, 'program word')
                check('(sfr[0xa8]&128)|(sfr[0xb1]&12)', 8, 'interrupts off, write enabled')
                commands.extend(['expr rom[sfr[0x84]+256*sfr[0x85]]=sfr[0x8e]',
                                 'expr rom[sfr[0x84]+256*sfr[0x85]+1]=sfr[0x8f]',
                                 'set memory sfr 0x86 0x40', 'run', 'step 1'])
                check('sfr[0xb1]&12', 0, 'write protection restored')
                commands.extend(['set memory sfr 0xa1 0x52', 'run'])
            check('sfr[0xa8]&128', 128, 'interrupts restored')
            for pos, value in [(6, 0), (7, v), (8, v), (22, len(words))]:
                check(f'xram[{packet + pos}]', value, f'v{v} commit reply')
            call(symbols['firmware_start'], 1)
            send(1, 0)
            check(f'xram[{packet + 7}]', v, 'version after restart')

    (work / 'test.cmd').write_text('\n'.join(commands + ['quit', '']), 'ascii')
    log = subprocess.check_output([simulator, '-q', '-b', '-C', 'test.cmd'], cwd=work,
                                  text=True, stderr=subprocess.STDOUT, timeout=10)
    actual = re.findall(r'^cafe([0-9a-f]{4})$', log, re.M | re.I)
    stops = re.findall(r'Stop at 0x0*4006:', log, re.I)
    if len(actual) != len(expected) or len(stops) != commands.count('run 0x4000 0x4006'):
        raise RuntimeError('Incomplete simulator run:\n' + log[-1000:])
    for (want, label), got in zip(expected, actual):
        if int(got, 16) != want:
            raise AssertionError(f'{label}: expected {want}, got 0x{got}')
    print(f'uCsim MCS-51: {len(actual)} checks passed')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--s51', default='s51', help='uCsim s51 executable')
    parser.add_argument('--build', type=Path, help='also check the resident from tools/build.py --keep DIR')
    args = parser.parse_args()
    simulator = shutil.which(args.s51)
    if not simulator:
        parser.error('Install sdcc-ucsim or set --s51 to the uCsim executable')
    with tempfile.TemporaryDirectory() as tmp:
        test(Path(simulator).resolve(), args.build, Path(tmp))
