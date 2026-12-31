#!/usr/bin/env python3
"""Build two independent CH552 binaries and a self-contained maintenance page."""
import argparse
import base64
import binascii
import hashlib
import json
import os
from pathlib import Path
import re
import struct
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
SRC = ROOT / 'v2'
WEB = ROOT.parents[1] / 'web/public/firmware/ch552-webhid'
PACKAGE = Path(os.environ.get('ARDUINO_DIRECTORIES_DATA', Path.home()/'.arduino15')) / 'packages/CH55xDuino'
SDCC = PACKAGE/'tools/sdcc/build.13407_4/bin/sdcc'
VARIANT = PACKAGE/'hardware/mcs51/0.0.26/variants/ch552'
LAYOUT = {k: int(n, 0) for k, n in re.findall(
    r'^#define (\w+) +(0x[\da-f]+|\d+)u?\b', (SRC/'Layout.h').read_text(), re.M)}
BASE, END, CFG, ISP = [LAYOUT[k] for k in ('SYSTEM_BASE', 'TRAILER', 'SETTINGS', 'FACTORY_ISP')]
CAPACITY = END - BASE
MARK = struct.pack('<H', LAYOUT['MARK'])
if (ISP, CFG, END, BASE % 64) != (0x3800, 0x2e00, 0x2de0, 0) or not 0 < BASE < END:
    raise ValueError('Unexpected partition or protected region')


def unpack_hex(path, lo, hi):
    memory = {}
    eof = False
    for line in path.read_text('ascii').splitlines():
        if eof or not line.startswith(':'):
            raise ValueError('Invalid HEX framing')
        blob = bytes.fromhex(line[1:])
        if len(blob) < 5 or blob[0] + 5 != len(blob) or sum(blob) % 256:
            raise ValueError('Invalid HEX record')
        if blob == bytes.fromhex('00000001ff'):
            eof = True
            continue
        if blob[3]:
            raise ValueError('Only flat HEX records supported')
        for addr, value in enumerate(blob[4:-1], int.from_bytes(blob[1:3], 'big')):
            if not lo <= addr < hi or addr in memory:
                raise ValueError(f'Overlap or out of range at {addr:#x}')
            memory[addr] = value
    if not eof or memory.get(lo) != 2 or not lo <= (memory[lo+1] << 8 | memory[lo+2]) < hi:
        raise ValueError('Missing EOF or invalid reset vector')
    return bytes(memory.get(addr, 0xff) for addr in range(lo, max(memory)+1))


def ihex(image):
    lines = []
    for addr in range(0, len(image), 16):
        chunk = image[addr:addr+16]
        row = struct.pack('>BHB', len(chunk), addr, 0) + chunk
        lines.append(':'+(row+bytes([-sum(row) % 256])).hex().upper())
    return ('\n'.join(lines)+'\n:00000001FF\n').encode('ascii')


def compile_role(work, version):
    boot = not version
    label = 'boot0' if boot else 'a'+str(version)
    dest = work/label
    dest.mkdir()
    lo, hi = (0, BASE) if boot else (BASE, END-16)
    flags = ['-mmcs51', '--model-small', '--opt-code-size', '--peep-return', '--no-xinit-opt']
    target = ['-DBOOT0', '-DDIGEST_POLL'] if boot else ['-DRELEASE='+str(version)]
    modules = ['Runtime', 'Usb'] + (['Digest'] if boot else [])
    for name in modules:
        subprocess.run([SDCC, *flags, '--Werror', '-DCH552', '-DF_CPU=24000000L', *target, '-I'+str(VARIANT),
                        '-c', SRC/(name+'.c'), '-o', name+'.rel'], cwd=dest, check=True)
    subprocess.run([SDCC, *flags, '--code-loc', hex(lo), '--code-size', hex(hi-lo),
                    '--xram-loc', '148', '--xram-size', '876', *[s+'.rel' for s in modules],
                    '-o', label+'.ihx'], cwd=dest, check=True)
    data = unpack_hex(dest/(label+'.ihx'), lo, hi)
    mem = (dest/(label+'.mem')).read_text()
    stack = int(re.search(r'with (\d+) bytes available', mem)[1])
    used = int(re.search(r'EXTERNAL RAM\s+\w+\s+\w+\s+(\d+)', mem)[1])
    if stack < 64 or used > 876 or 'ERROR' in mem:
        raise ValueError('RAM limit exceeded')
    print(f'{label} {lo:#06x}..{lo+len(data)-1:#06x}, {len(data)} B, free {hi-lo-len(data)} B, '
          f'xRAM {used} + DMA reserve 148 B, stack available {stack} B')
    if boot:
        return data.ljust(BASE, b'\xff')
    # Bind the chip, protocol, layout, release, component pair and length to the pin.
    header = struct.pack('<4sBBHHHBBBB', b'TK21', LAYOUT['BOARD'], LAYOUT['PROTOCOL'],
                         BASE, END, len(data), version, version, version, 2)
    return data.ljust(CAPACITY-16, b'\xff') + header


def approvals(images):
    out = ['// Factory trust policy. Never update these pins automatically or from a device request.']
    for v, name in [(1, 'factory_hash'), (2, 'approved_hash')]:
        out.append(f'static const __code uint8_t {name}[32] = {{')
        digest = hashlib.sha256(images[v]).digest()
        for n in range(0, 32, 8):
            out.append('    ' + ', '.join(f'0x{x:02x}' for x in digest[n:n+8]) + ',')
        out.append('};')
    return ('\n'.join(out)+'\n').encode('ascii')


def factory(boot, body):
    # Empty, valid v2 diagnostic configuration. Never include DataFlash or ISP.
    record = b'TKHW'+struct.pack('<HHH', 2, 0, 0xffff) + bytes(4) + MARK
    image = boot + body + hashlib.sha256(body).digest()[:30] + MARK + record
    if len(image) != CFG+16:
        raise ValueError('Invalid factory image')
    return image.ljust(ISP, b'\xff')


def main(work, args):
    images = {v:compile_role(work, v) for v in (1, 2)}
    pins = approvals(images)
    if args.candidates:
        (work/'proposed.h').write_bytes(pins)
        print('Candidate approval material only. Verify builds before provisioning a new Boot0 generation.')
        return
    if pins != (SRC/'Approved.h').read_bytes():
        raise ValueError('Unapproved application. Use --candidates --keep NEW_DIR for independent review.')
    boot = compile_role(work, 0)
    body = images[2]
    image = factory(boot, body)
    (work/'factory-v1.bin').write_bytes(factory(boot, images[1]))
    # Separate factory test fixture for the initial 1 Hz release.
    seed = struct.pack('<BBBHH', BASE >> 6, 3, 1, 1, 1)
    (work/'factory-v1-record0.bin').write_bytes(b'\xa5'+seed+struct.pack('<H',binascii.crc_hqx(seed,0xffff)))
    (work/'empty-a.bin').write_bytes(boot.ljust(ISP,b'\xff'))
    results = {'system.bin':body,'Ch552WebHid.bin':image,'Ch552WebHid.hex':ihex(image)}
    release = dict(board='CH552', protocol=LAYOUT['PROTOCOL'], layout=f'CH552-OnlyA-{BASE:04X}-2E00',
                   base=BASE, bytes=len(body), boot1=2, app=2, version=2, configVersion=2,
                   maxConfig=ISP-CFG-16, defaultName='ChaoXing-Plus-Tools', windowMs=10*LAYOUT['WINDOW'],
                   sha256=hashlib.sha256(body).hexdigest(), authentication='boot0-pinned-sha256',
                   imageFile='system.bin', vid=0x1209, pid=0xc55d, usagePage=0xff52, usage=2)
    single = dict(manifest=release, image=base64.b64encode(body).decode())
    results['manifest.json'] = (json.dumps(release,indent=2)+'\n').encode()
    results['recovery.json'] = (json.dumps(single,separators=(',',':'))+'\n').encode()
    if not args.firmware_only:
        page = (ROOT/'ui/maintenance.template.html').read_text()
        client = (ROOT/'ui/client.js').read_text()
        if client.count('/*__PACKAGE__*/{}') != 1:
            raise ValueError('Unexpected package marker')
        client = client.replace('/*__PACKAGE__*/{}',json.dumps(single,separators=(',',':')))
        for mark, value in [('/*__CLIENT__*/',client),('/*__UI__*/',(ROOT/'ui/maintenance.js').read_text())]:
            if page.count(mark)!=1:
                raise ValueError('Unexpected marker: '+mark)
            page = page.replace(mark,value)
        results['flash.html'] = page.encode()
        results['recover.html'] = page.replace('<body data-state="offline">','<body data-state="offline" data-repair="true">',1).encode()
    for file, data in results.items():
        paths = [ROOT / file]
        if WEB.parent.is_dir() and file in ('flash.html','recover.html','system.bin','recovery.json','manifest.json'):
            paths.append(WEB/file)
        for p in paths:
            if args.check:
                if not p.is_file() or p.read_bytes()!=data:
                    raise ValueError(f'Out of date: {p.name}')
            else:
                p.parent.mkdir(parents=True,exist_ok=True)
                p.write_bytes(data)
        print(file, len(data), hashlib.sha256(data).hexdigest())


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--keep',type=Path,help='new directory for map files and factory fixtures')
    group = parser.add_mutually_exclusive_group()
    group.add_argument('--check',action='store_true')
    group.add_argument('--candidates',action='store_true',help='produce proposed pins only, never modify trust or ship an image')
    group.add_argument('--firmware-only',action='store_true')
    args = parser.parse_args()
    if args.candidates and not args.keep:
        parser.error('--candidates requires --keep')
    if args.keep:
        args.keep.mkdir(parents=True)
        main(args.keep.resolve(),args)
    else:
        with tempfile.TemporaryDirectory(prefix='ch552-v21-') as temp:
            main(Path(temp),args)
