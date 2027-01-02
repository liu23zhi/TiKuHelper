#!/usr/bin/env python3
"""Build unified CH552 Boot0 + OnlyA + Boot0Copier firmware and admin maintenance console."""
import argparse
import base64
import hashlib
import io
import json
import os
from pathlib import Path
import re
import struct
import subprocess
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
SRC = ROOT / 'v2'
WEB = ROOT.parents[1] / 'web/public/firmware/ch552-webhid'
PACKAGE = Path(os.environ.get('ARDUINO_DIRECTORIES_DATA', Path.home() / '.arduino15')) / 'packages/CH55xDuino'
SDCC_BIN = Path(os.environ.get('CH552_SDCC_BIN', PACKAGE / 'tools/sdcc/build.13407_4/bin'))
SDCC = SDCC_BIN / 'sdcc'
SDAS = SDCC_BIN / 'sdas8051'
VARIANT = Path(os.environ.get('CH552_VARIANT_DIR', PACKAGE / 'hardware/mcs51/0.0.26/variants/ch552'))

LAYOUT = {
    k: int(n, 0)
    for k, n in re.findall(r'^#define (\w+) +(0x[\da-fA-F]+|\d+)u?\b', (SRC / 'Layout.h').read_text(), re.M)
}

BOOT0_BASE = LAYOUT['BOOT0_BASE']
BOOT0_HDR = LAYOUT['BOOT0_HDR_ADDR']
BOOT0_ABI_ADDR = LAYOUT['BOOT0_ABI_ADDR']
BOOT0_CODE = LAYOUT['BOOT0_CODE_BASE']
BOOT0_SIZE = LAYOUT['BOOT0_SIZE']
BOOT0_BODY_OFF = BOOT0_HDR + 32
BOOT0_BODY_LEN = BOOT0_SIZE - BOOT0_BODY_OFF
ONLYA_BASE = LAYOUT['ONLYA_BASE']
ONLYA_SIZE = LAYOUT['ONLYA_SIZE']
ONLYA_TRL = LAYOUT['ONLYA_TRL_ADDR']
ONLYA_BODY_LEN = ONLYA_TRL - ONLYA_BASE
CFG_BASE = LAYOUT['CFG_BASE']
CFG_SIZE = LAYOUT['CFG_SIZE']
CFG_HDR_SIZE = LAYOUT['CFG_HDR_SIZE']
CFG_MAX_CMD = CFG_SIZE - CFG_HDR_SIZE
COPIER_BASE = LAYOUT['COPIER_BASE']
COPIER_SIZE = LAYOUT['COPIER_SIZE']
COPIER_TRL = LAYOUT['COPIER_TRL_ADDR']
COPIER_BODY_LEN = COPIER_TRL - COPIER_BASE
FACTORY_ISP = LAYOUT['FACTORY_ISP']

assert (BOOT0_BASE, BOOT0_SIZE, ONLYA_BASE, ONLYA_SIZE, CFG_BASE, CFG_SIZE, COPIER_BASE, COPIER_SIZE, FACTORY_ISP) == (
    0x0000, 0x1A00, 0x1A00, 0x1600, 0x3000, 0x0800, 0x3400, 0x0400, 0x3800
), 'Unexpected CH552 partition table in Layout.h'

SDCC_FLAGS = ['-mmcs51', '--model-small', '--opt-code-size', '--peep-return', '--no-xinit-opt']
ZIP_EPOCH = (2026, 1, 1, 0, 0, 0)
VERSION_STATE_FILE = ROOT / 'version-state.json'
VERSION_MACRO_RE = re.compile(
    r'^(#define\s+(?:BOOT0_VERSION|BOOT1_VERSION|APP_VERSION|COPIER_VERSION)\s+)(0x[\da-fA-F]+|\d+)(u?)\b',
    re.M,
)


def _norm_layout_bytes() -> bytes:
    """Layout.h content with auto-managed version macro values stripped so bumping versions is idempotent."""
    text = (SRC / 'Layout.h').read_text('utf-8')
    normalized = VERSION_MACRO_RE.sub(r'\g<1>__VER__\g<3>', text)
    return normalized.encode('utf-8')


def _hash_sources(rel_paths, include_norm_layout: bool = False) -> str:
    h = hashlib.sha256()
    if include_norm_layout:
        h.update(b'v2/Layout.h\0')
        h.update(_norm_layout_bytes())
        h.update(b'\0')
    for rel in sorted(rel_paths):
        p = ROOT / rel
        if p.is_file():
            h.update(rel.encode('utf-8') + b'\0')
            h.update(p.read_bytes() + b'\0')
    return h.hexdigest()


def compute_source_hashes() -> dict:
    inc_files = sorted(
        str(p.relative_to(ROOT)).replace('\\', '/')
        for p in (SRC / 'include').glob('*')
        if p.is_file()
    )
    return {
        'boot0': _hash_sources(
            ['v2/BiosTable.asm', 'v2/BiosServices.c', 'v2/UsbUnified.h', 'v2/UsbUnified.c', 'v2/Boot0Main.c', *inc_files],
            include_norm_layout=True,
        ),
        'onlyA': _hash_sources(['v2/OnlyAMain.c', *inc_files], include_norm_layout=True),
        'copier': _hash_sources(['v2/Boot0Copier.c', *inc_files], include_norm_layout=True),
        'ui': _hash_sources([
            'ui/maintenance.template.html', 'ui/client.js', 'ui/maintenance.js', 'tools/build.py',
        ]),
    }


def _bump_u8_ver(v: int) -> int:
    return (v % 255) + 1


def _sync_layout_versions(boot0_ver: int, boot1_ver: int, app_ver: int, copier_ver: int) -> bool:
    layout_path = SRC / 'Layout.h'
    orig = layout_path.read_text('utf-8')
    mapping = {
        'BOOT0_VERSION': boot0_ver,
        'BOOT1_VERSION': boot1_ver,
        'APP_VERSION': app_ver,
        'COPIER_VERSION': copier_ver,
    }

    def repl(m):
        macro_name = m.group(1).split()[1]
        val = mapping[macro_name]
        return f'{m.group(1)}0x{val:02X}{m.group(3)}'

    updated = VERSION_MACRO_RE.sub(repl, orig)
    if updated != orig:
        layout_path.write_text(updated, encoding='utf-8')
        return True
    return False


def resolve_versions(args):
    """Auto-bump Boot0 / OnlyA / Copier / UI versions whenever their sources change.

    - In normal build mode (without explicit --boot0-ver/--app-ver/--copier-ver/--out-dir),
      compares current source hashes against version-state.json, increments any modified
      component's version, and updates Layout.h + version-state.json idempotently.
    - In --check mode, fails immediately if any source changed without running build.py.
    """
    hashes = compute_source_hashes()
    explicit = any(
        getattr(args, attr) is not None
        for attr in ('boot0_ver', 'boot1_ver', 'app_ver', 'copier_ver')
    )
    if args.out_dir or explicit:
        return {
            'boot0Version': args.boot0_ver if args.boot0_ver is not None else LAYOUT['BOOT0_VERSION'],
            'boot1Version': args.boot1_ver if args.boot1_ver is not None else LAYOUT['BOOT1_VERSION'],
            'appVersion': args.app_ver if args.app_ver is not None else LAYOUT['APP_VERSION'],
            'copierVersion': args.copier_ver if args.copier_ver is not None else LAYOUT['COPIER_VERSION'],
            'uiRevision': 0,
            'sourceHashes': hashes,
            'stateChanged': False,
        }

    prev = None
    if VERSION_STATE_FILE.is_file():
        prev = json.loads(VERSION_STATE_FILE.read_text('utf-8'))

    if args.check:
        if not prev:
            raise ValueError(f'Missing {VERSION_STATE_FILE.name}; run `python3 tools/build.py` first')
        if prev.get('sourceHashes') != hashes:
            changed = [k for k, v in hashes.items() if prev.get('sourceHashes', {}).get(k) != v]
            raise ValueError(
                f'firmware/Ch552WebHid sources changed ({", ".join(changed)}) without running `python3 tools/build.py` to auto-bump versions & rebuild artifacts'
            )
        for key, macro in (
            ('boot0Version', 'BOOT0_VERSION'),
            ('boot1Version', 'BOOT1_VERSION'),
            ('appVersion', 'APP_VERSION'),
            ('copierVersion', 'COPIER_VERSION'),
        ):
            if int(prev.get(key, -1)) != LAYOUT[macro]:
                raise ValueError(f'{VERSION_STATE_FILE.name} {key}={prev.get(key)} does not match Layout.h {macro}={LAYOUT[macro]}')
        return {
            'boot0Version': LAYOUT['BOOT0_VERSION'],
            'boot1Version': LAYOUT['BOOT1_VERSION'],
            'appVersion': LAYOUT['APP_VERSION'],
            'copierVersion': LAYOUT['COPIER_VERSION'],
            'uiRevision': int(prev.get('uiRevision', 0)),
            'sourceHashes': hashes,
            'stateChanged': False,
        }

    if not prev:
        boot0_ver = LAYOUT['BOOT0_VERSION']
        boot1_ver = LAYOUT['BOOT1_VERSION']
        app_ver = LAYOUT['APP_VERSION']
        copier_ver = LAYOUT['COPIER_VERSION']
        ui_rev = 0
        state_changed = True
    else:
        prev_hashes = prev.get('sourceHashes') or {}
        boot0_ver = int(prev.get('boot0Version', LAYOUT['BOOT0_VERSION']))
        boot1_ver = int(prev.get('boot1Version', LAYOUT['BOOT1_VERSION']))
        app_ver = int(prev.get('appVersion', LAYOUT['APP_VERSION']))
        copier_ver = int(prev.get('copierVersion', LAYOUT['COPIER_VERSION']))
        ui_rev = int(prev.get('uiRevision', 0))
        fw_bumped = False
        if prev_hashes.get('boot0') != hashes['boot0']:
            boot0_ver = _bump_u8_ver(boot0_ver)
            fw_bumped = True
            print(f'Auto-bumped BOOT0_VERSION -> {boot0_ver} (Boot0 source changed)')
        if prev_hashes.get('onlyA') != hashes['onlyA']:
            app_ver = _bump_u8_ver(app_ver)
            fw_bumped = True
            print(f'Auto-bumped APP_VERSION -> {app_ver} (OnlyA source changed)')
        if prev_hashes.get('copier') != hashes['copier']:
            copier_ver = _bump_u8_ver(copier_ver)
            fw_bumped = True
            print(f'Auto-bumped COPIER_VERSION -> {copier_ver} (Boot0Copier source changed)')
        if fw_bumped:
            ui_rev = 0
        elif prev_hashes.get('ui') != hashes['ui']:
            ui_rev += 1
            print(f'Auto-bumped UI revision -> r{ui_rev} (UI/build script changed)')
        state_changed = (
            fw_bumped
            or prev_hashes != hashes
            or boot0_ver != LAYOUT['BOOT0_VERSION']
            or boot1_ver != LAYOUT['BOOT1_VERSION']
            or app_ver != LAYOUT['APP_VERSION']
            or copier_ver != LAYOUT['COPIER_VERSION']
            or ui_rev != int(prev.get('uiRevision', 0))
        )

    if state_changed:
        _sync_layout_versions(boot0_ver, boot1_ver, app_ver, copier_ver)
        LAYOUT['BOOT0_VERSION'] = boot0_ver
        LAYOUT['BOOT1_VERSION'] = boot1_ver
        LAYOUT['APP_VERSION'] = app_ver
        LAYOUT['COPIER_VERSION'] = copier_ver
        # Recompute hashes (Layout.h normalization ignores version lines, so hashes remain identical)
        hashes = compute_source_hashes()
        state_doc = {
            'boot0Version': boot0_ver,
            'boot1Version': boot1_ver,
            'appVersion': app_ver,
            'copierVersion': copier_ver,
            'uiRevision': ui_rev,
            'sourceHashes': hashes,
        }
        VERSION_STATE_FILE.write_text(json.dumps(state_doc, indent=2, ensure_ascii=False) + '\n', encoding='utf-8')

    return {
        'boot0Version': boot0_ver,
        'boot1Version': boot1_ver,
        'appVersion': app_ver,
        'copierVersion': copier_ver,
        'uiRevision': ui_rev,
        'sourceHashes': hashes,
        'stateChanged': state_changed,
    }


def crc16_ccitt(data: bytes) -> int:
    c = 0xFFFF
    for b in data:
        c ^= b << 8
        for _ in range(8):
            c = ((c << 1) ^ (0x1021 if (c & 0x8000) else 0)) & 0xFFFF
    return c


def fletcher16(data: bytes) -> int:
    s1 = 0xFF
    s2 = 0xFF
    for b in data:
        s1 = (s1 + b) & 0xFF
        s2 = (s2 + s1) & 0xFF
    return s1 | (s2 << 8)


def dual_digest(data: bytes):
    return crc16_ccitt(data), fletcher16(data)


def make_header(magic: bytes, version: int, abi: int, subver: int, code_bytes: int,
                seg_base: int, seg_size: int, body: bytes) -> bytes:
    assert len(magic) == 4
    body_crc, body_flet = dual_digest(body)
    prefix = struct.pack(
        '<4sBBBBBBHHHHH',
        magic,
        LAYOUT['BOARD_CH552'],
        LAYOUT['PROTOCOL_V3'],
        LAYOUT['LAYOUT_ID'],
        version,
        abi,
        subver,
        code_bytes,
        seg_base,
        seg_size,
        body_crc,
        body_flet,
    )
    assert len(prefix) == 20
    hdr_crc, hdr_flet = dual_digest(prefix)
    hdr = prefix + struct.pack('<HH6sH', hdr_crc, hdr_flet, b'\xff' * 6, LAYOUT['COMMIT_MARK'])
    assert len(hdr) == 32
    return hdr


def make_default_config_v2() -> bytes:
    head12 = struct.pack('<4sBBBBHH', b'TKHW', LAYOUT['CFG_VERSION'], LAYOUT['CFG_ACTION_URL'],
                         LAYOUT['CFG_FMT_URL'], 0, 0, 0)
    c = crc16_ccitt(head12)
    return head12 + struct.pack('<HH', c, LAYOUT['COMMIT_MARK'])


def unpack_hex(path: Path, allowed_ranges):
    memory = {}
    eof = False
    for line in path.read_text('ascii').splitlines():
        if eof or not line.startswith(':'):
            raise ValueError(f'Invalid HEX framing in {path.name}')
        blob = bytes.fromhex(line[1:])
        if len(blob) < 5 or blob[0] + 5 != len(blob) or sum(blob) % 256:
            raise ValueError(f'Invalid HEX record in {path.name}')
        if blob == bytes.fromhex('00000001ff'):
            eof = True
            continue
        if blob[3]:
            raise ValueError(f'Only flat HEX records supported in {path.name}')
        for addr, value in enumerate(blob[4:-1], int.from_bytes(blob[1:3], 'big')):
            if addr in memory:
                raise ValueError(f'Duplicate address {addr:#06x} in {path.name}')
            if not any(lo <= addr < hi for lo, hi in allowed_ranges):
                raise ValueError(f'Address {addr:#06x} out of allowed ranges {allowed_ranges} in {path.name}')
            memory[addr] = value
    if not eof:
        raise ValueError(f'Missing EOF in {path.name}')
    return memory


def ihex(image: bytes) -> bytes:
    lines = []
    for addr in range(0, len(image), 16):
        chunk = image[addr:addr + 16]
        row = struct.pack('>BHB', len(chunk), addr, 0) + chunk
        lines.append(':' + (row + bytes([-sum(row) % 256])).hex().upper())
    return ('\n'.join(lines) + '\n:00000001FF\n').encode('ascii')


def parse_mem_stack(mem_text: str):
    if 'ERROR' in mem_text:
        raise ValueError('SDCC linker reported memory ERROR:\n' + mem_text)
    m_stack = re.search(r'Stack starts at: (0x[0-9a-fA-F]+).*with (\d+) bytes available', mem_text)
    if not m_stack:
        raise ValueError('Cannot parse stack info from .mem')
    m_xram = re.search(r'EXTERNAL RAM\s+(?:0x[0-9a-fA-F]+\s+0x[0-9a-fA-F]+\s+)?(\d+)\s+(\d+)', mem_text)
    xram_used = int(m_xram.group(1)) if m_xram else 0
    return int(m_stack.group(1), 16), int(m_stack.group(2)), xram_used


def parse_area(map_text: str, area_name: str):
    m = re.search(rf'^{re.escape(area_name)}\s+([0-9A-Fa-f]+)\s+([0-9A-Fa-f]+)\s+=', map_text, re.M)
    if not m:
        return None
    return int(m.group(1), 16), int(m.group(2), 16)


def parse_module_dseg_bounds(map_text: str, modules):
    in_dseg = False
    max_addr = 0
    for line in map_text.splitlines():
        if line.startswith('DSEG '):
            in_dseg = True
            continue
        if in_dseg and re.match(r'^[A-Z_]+\s+[0-9A-F]{8}', line):
            in_dseg = False
        if not in_dseg:
            continue
        m = re.match(r'^\s+([0-9A-Fa-f]{8})\s+\S+\s+(\S+)\s*$', line)
        if m and m.group(2) in modules:
            max_addr = max(max_addr, int(m.group(1), 16))
    return max_addr


def verify_ram_disjointness(boot0_dir: Path, onlya_dir: Path, copier_dir: Path):
    b0_mem = (boot0_dir / 'boot0.mem').read_text()
    oa_mem = (onlya_dir / 'onlya.mem').read_text()
    cp_mem = (copier_dir / 'copier.mem').read_text()
    b0_map = (boot0_dir / 'boot0.map').read_text()
    oa_map = (onlya_dir / 'onlya.map').read_text()

    _, b0_stack, b0_xram = parse_mem_stack(b0_mem)
    _, oa_stack, oa_xram = parse_mem_stack(oa_mem)
    _, cp_stack, cp_xram = parse_mem_stack(cp_mem)
    if b0_stack < 96 or oa_stack < 80 or cp_stack < 128:
        raise ValueError(f'Stack too small: boot0={b0_stack}, onlya={oa_stack}, copier={cp_stack}')
    if b0_xram > 0 or cp_xram > 0 or oa_xram > 640:
        raise ValueError(f'Unexpected relocatable XRAM: boot0={b0_xram}, onlya={oa_xram}, copier={cp_xram}')

    # Verify Boot0 BIOS DSEG (UsbUnified + BiosServices) stays strictly inside 0x08..0x1F
    bios_max_sym = parse_module_dseg_bounds(b0_map, {'UsbUnified', 'BiosServices'})
    if bios_max_sym >= 0x1F:
        raise ValueError(f'Boot0 BIOS DSEG symbol overflow into >=0x1F: {bios_max_sym:#04x}')

    # Verify Boot0 BSEG_BYTES fits strictly inside 0x20..0x21 (<= 2 bytes)
    b0_bseg = parse_area(b0_map, 'BSEG_BYTES')
    if not b0_bseg or b0_bseg[0] != 0x20 or b0_bseg[1] > 2:
        raise ValueError(f'Boot0 BSEG_BYTES must stay in 0x20..0x21, got {b0_bseg}')

    # Verify OnlyA BSEG starts at bit 0x10 (byte 0x22) and BSEG_BYTES <= 3 (0x20..0x22) or <= 4 (0x20..0x23)
    oa_bseg = parse_area(oa_map, 'BSEG_BYTES')
    if not oa_bseg or oa_bseg[0] != 0x20 or oa_bseg[1] > 4:
        raise ValueError(f'OnlyA BSEG_BYTES exceeds 0x20..0x23: {oa_bseg}')
    if 'BSEG=0x10' not in oa_map:
        raise ValueError('OnlyA linker map missing BSEG=0x10 relocation')

    # Verify OnlyA DSEG starts at 0x24 and leaves 0x08..0x23 untouched
    if 'DSEG = 0x0024' not in oa_map:
        raise ValueError('OnlyA DSEG must start at 0x0024')
    if '0x00:|0|0|0|0|0|0|0|0| | | | | | | | |' not in oa_mem or '0x10:| | | | | | | | | | | | | | | | |' not in oa_mem:
        raise ValueError('OnlyA internal RAM 0x08..0x1F must remain empty for Boot0 BIOS')

    # Verify OnlyA XSEG starts at >= 0x0180
    oa_xseg = parse_area(oa_map, 'XSEG')
    if oa_xseg and (oa_xseg[0] < 0x0180 or oa_xseg[0] + oa_xseg[1] > 0x0400):
        raise ValueError(f'OnlyA XSEG out of 0x0180..0x03FF: {oa_xseg}')

    return b0_stack, oa_stack, cp_stack


def compile_boot0(work: Path, boot0_ver: int, boot0_abi: int) -> bytes:
    dest = work / 'boot0'
    dest.mkdir()
    subprocess.run([SDAS, '-plosgff', str(dest / 'BiosTable.rel'), str(SRC / 'BiosTable.asm')], check=True)
    for mod in ('UsbUnified', 'BiosServices'):
        subprocess.run([
            SDCC, *SDCC_FLAGS, '--nooverlay', '--Werror', '-DCH552', '-DF_CPU=24000000L',
            f'-I{VARIANT}', '-c', str(SRC / f'{mod}.c'), '-o', str(dest / f'{mod}.rel'),
        ], cwd=dest, check=True)
    subprocess.run([
        SDCC, *SDCC_FLAGS, '--Werror', '-DBOOT0', '-DCH552', '-DF_CPU=24000000L',
        f'-I{VARIANT}', '-c', str(SRC / 'Boot0Main.c'), '-o', str(dest / 'Boot0Main.rel'),
    ], cwd=dest, check=True)
    subprocess.run([
        SDCC, *SDCC_FLAGS, '--code-loc', hex(BOOT0_CODE), '--code-size', hex(BOOT0_SIZE),
        '--xram-loc', '0x0180', '--xram-size', '0x0280',
        'BiosTable.rel', 'UsbUnified.rel', 'BiosServices.rel', 'Boot0Main.rel',
        '-o', 'boot0.ihx',
    ], cwd=dest, check=True)
    mem = unpack_hex(dest / 'boot0.ihx', [(BOOT0_ABI_ADDR, 0x00A0), (BOOT0_CODE, BOOT0_SIZE)])
    if mem.get(BOOT0_CODE) != 0x02:
        raise ValueError('Boot0 entry at 0x0100 does not start with LJMP')
    code_end = max(a for a in mem if a >= BOOT0_CODE) + 1
    code_bytes = code_end - BOOT0_CODE
    buf = bytearray(b'\xff' * BOOT0_SIZE)
    buf[0:4] = bytes([0x02, 0x01, 0x00, 0x00])  # LJMP 0x0100; NOP
    for addr, val in mem.items():
        buf[addr] = val
    hdr = make_header(b'CXB0', boot0_ver, boot0_abi, 0, code_bytes, BOOT0_BASE, BOOT0_SIZE,
                      bytes(buf[BOOT0_BODY_OFF:BOOT0_SIZE]))
    buf[BOOT0_HDR:BOOT0_HDR + 32] = hdr
    print(f'Boot0  0x0100..{code_end - 1:#06x} ({code_bytes} B / {BOOT0_SIZE - BOOT0_CODE} B, free {BOOT0_SIZE - code_end} B)')
    return bytes(buf)


def compile_onlya(work: Path, app_ver: int, boot0_abi: int, boot1_ver: int) -> bytes:
    dest = work / 'onlya'
    dest.mkdir()
    subprocess.run([
        SDCC, *SDCC_FLAGS, '--Werror', '-DCH552', '-DF_CPU=24000000L',
        f'-I{VARIANT}', '-c', str(SRC / 'OnlyAMain.c'), '-o', str(dest / 'OnlyAMain.rel'),
    ], cwd=dest, check=True)
    subprocess.run([
        SDCC, *SDCC_FLAGS, '--code-loc', hex(ONLYA_BASE), '--code-size', hex(ONLYA_BODY_LEN),
        '--data-loc', '0x24', '-Wl-bBSEG=0x10', '--xram-loc', '0x0180', '--xram-size', '0x0280',
        'OnlyAMain.rel', '-o', 'onlya.ihx',
    ], cwd=dest, check=True)
    mem = unpack_hex(dest / 'onlya.ihx', [(ONLYA_BASE, ONLYA_TRL)])
    if mem.get(ONLYA_BASE) != 0x02:
        raise ValueError('OnlyA entry at 0x1A00 does not start with LJMP')
    code_end = max(mem) + 1
    code_bytes = code_end - ONLYA_BASE
    body = bytearray(b'\xff' * ONLYA_BODY_LEN)
    for addr, val in mem.items():
        body[addr - ONLYA_BASE] = val
    trl = make_header(b'CXA1', app_ver, boot0_abi, boot1_ver, code_bytes, ONLYA_BASE, ONLYA_SIZE, bytes(body))
    print(f'OnlyA  0x1A00..{code_end - 1:#06x} ({code_bytes} B / {ONLYA_BODY_LEN} B, free {ONLYA_TRL - code_end} B)')
    return bytes(body) + trl


def compile_copier(work: Path, copier_ver: int, boot0_abi: int) -> bytes:
    dest = work / 'copier'
    dest.mkdir()
    subprocess.run([
        SDCC, *SDCC_FLAGS, '--Werror', '-DCH552', '-DF_CPU=24000000L',
        f'-I{VARIANT}', '-c', str(SRC / 'Boot0Copier.c'), '-o', str(dest / 'Boot0Copier.rel'),
    ], cwd=dest, check=True)
    subprocess.run([
        SDCC, *SDCC_FLAGS, '--code-loc', hex(COPIER_BASE), '--code-size', hex(COPIER_BODY_LEN),
        '--xram-loc', '0x0180', '--xram-size', '0x0280',
        'Boot0Copier.rel', '-o', 'copier.ihx',
    ], cwd=dest, check=True)
    mem = unpack_hex(dest / 'copier.ihx', [(COPIER_BASE, COPIER_TRL)])
    if mem.get(COPIER_BASE) != 0x02:
        raise ValueError('Boot0Copier entry at 0x3400 does not start with LJMP')
    code_end = max(mem) + 1
    code_bytes = code_end - COPIER_BASE
    body = bytearray(b'\xff' * COPIER_BODY_LEN)
    for addr, val in mem.items():
        body[addr - COPIER_BASE] = val
    trl = make_header(b'CXCP', copier_ver, boot0_abi, 0, code_bytes, COPIER_BASE, COPIER_SIZE, bytes(body))
    print(f'Copier 0x3400..{code_end - 1:#06x} ({code_bytes} B / {COPIER_BODY_LEN} B, free {COPIER_TRL - code_end} B)')
    return bytes(body) + trl


def build_zip(files: dict) -> bytes:
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, 'w', compression=zipfile.ZIP_DEFLATED, compresslevel=9) as zf:
        for name in sorted(files):
            zi = zipfile.ZipInfo(name, date_time=ZIP_EPOCH)
            zi.compress_type = zipfile.ZIP_DEFLATED
            zi.external_attr = 0o644 << 16
            zf.writestr(zi, files[name])
    return buf.getvalue()


def main(work: Path, args):
    ver = resolve_versions(args)
    boot0_ver = ver['boot0Version']
    boot1_ver = ver['boot1Version']
    app_ver = ver['appVersion']
    copier_ver = ver['copierVersion']
    ui_rev = ver['uiRevision']

    boot0 = compile_boot0(work, boot0_ver, LAYOUT['BOOT0_ABI'])
    onlya = compile_onlya(work, app_ver, LAYOUT['BOOT0_ABI'], boot1_ver)
    copier = compile_copier(work, copier_ver, LAYOUT['BOOT0_ABI'])
    b0_s, oa_s, cp_s = verify_ram_disjointness(work / 'boot0', work / 'onlya', work / 'copier')
    print(f'RAM disjointness verified: stack free boot0={b0_s} B, onlya={oa_s} B, copier={cp_s} B')

    default_cfg = make_default_config_v2().ljust(CFG_SIZE, b'\xff')
    full_bin = boot0 + onlya + default_cfg
    assert len(full_bin) == FACTORY_ISP == 14336
    full_hex = ihex(full_bin)

    b0_c, b0_f = dual_digest(boot0)
    oa_c, oa_f = dual_digest(onlya)
    cp_c, cp_f = dual_digest(copier)
    # Exact 64-bit hardware identity digests exposed by OP_READ(OBJ_IDENTITY):
    # CXB0[16..23] and CXA1[16..23] (body CRC16 + body Fletcher16 + hdr CRC16 + hdr Fletcher16).
    boot0_digest_hex = boot0[BOOT0_HDR + 16:BOOT0_HDR + 24].hex().upper()
    onlya_digest_hex = onlya[ONLYA_BODY_LEN + 16:ONLYA_BODY_LEN + 24].hex().upper()

    version_str = f'3.{boot0_ver}.{app_ver}' + (f'-r{ui_rev}' if ui_rev else '')
    manifest = {
        'schemaVersion': 3,
        'board': 'CH552',
        'protocol': LAYOUT['PROTOCOL_V3'],
        'layoutId': LAYOUT['LAYOUT_ID'],
        'layout': 'CH552-Boot0-OnlyA-v3',
        'version': version_str,
        'boot0Version': boot0_ver,
        'boot0Abi': LAYOUT['BOOT0_ABI'],
        'boot1Version': boot1_ver,
        'appVersion': app_ver,
        'copierVersion': copier_ver,
        'uiRevision': ui_rev,
        'boot0DigestHex': boot0_digest_hex,
        'onlyADigestHex': onlya_digest_hex,
        'configVersion': LAYOUT['CFG_VERSION'],
        'vid': 0x1209,
        'pid': 0xC55D,
        'bcdDevice': 0x0300,
        'usagePage': 0xFF52,
        'usage': 2,
        'defaultName': 'ChaoXing-Plus-Tools',
        'defaultUrl': 'https://tiku.zelly.cn',
        'windowMs': 10 * LAYOUT['BOOT0_WINDOW_TICKS'],
        'trialTimeoutMs': 10 * LAYOUT['TRIAL_LIMIT_TICKS'],
        'flashSize': FACTORY_ISP,
        'partitions': {
            'boot0': {
                'base': BOOT0_BASE,
                'size': BOOT0_SIZE,
                'headerAddr': BOOT0_HDR,
                'file': 'Boot0.bin',
                'sha256': hashlib.sha256(boot0).hexdigest(),
                'crc16': b0_c,
                'fletcher16': b0_f,
                'digestHex': boot0_digest_hex,
            },
            'onlyA': {
                'base': ONLYA_BASE,
                'size': ONLYA_SIZE,
                'trailerAddr': ONLYA_TRL,
                'file': 'OnlyA.bin',
                'sha256': hashlib.sha256(onlya).hexdigest(),
                'crc16': oa_c,
                'fletcher16': oa_f,
                'digestHex': onlya_digest_hex,
            },
            'config': {
                'base': CFG_BASE,
                'size': CFG_SIZE,
                'headerSize': CFG_HDR_SIZE,
                'maxCommandBytes': CFG_MAX_CMD,
            },
            'copier': {
                'base': COPIER_BASE,
                'size': COPIER_SIZE,
                'trailerAddr': COPIER_TRL,
                'file': 'Boot0Copier.bin',
                'sha256': hashlib.sha256(copier).hexdigest(),
                'crc16': cp_c,
                'fletcher16': cp_f,
            },
        },
        'fullImage': {
            'file': 'Ch552WebHid.bin',
            'hexFile': 'Ch552WebHid.hex',
            'size': len(full_bin),
            'sha256': hashlib.sha256(full_bin).hexdigest(),
        },
        'zipFile': 'Ch552WebHid.zip',
    }
    manifest_bytes = (json.dumps(manifest, indent=2, ensure_ascii=False) + '\n').encode('utf-8')

    results = {
        'Boot0.bin': boot0,
        'OnlyA.bin': onlya,
        'Boot0Copier.bin': copier,
        'Ch552WebHid.bin': full_bin,
        'Ch552WebHid.hex': full_hex,
        'manifest.json': manifest_bytes,
    }

    if not args.firmware_only:
        embedded_bundle = {
            'manifest': manifest,
            'boot0': base64.b64encode(boot0).decode('ascii'),
            'onlyA': base64.b64encode(onlya).decode('ascii'),
            'copier': base64.b64encode(copier).decode('ascii'),
            'fullImage': base64.b64encode(full_bin).decode('ascii'),
        }
        page = (ROOT / 'ui/maintenance.template.html').read_text('utf-8')
        client = (ROOT / 'ui/client.js').read_text('utf-8')
        ui_js = (ROOT / 'ui/maintenance.js').read_text('utf-8')
        if client.count('/*__PACKAGE__*/{}') != 1:
            raise ValueError('Unexpected /*__PACKAGE__*/{} marker in ui/client.js')
        client = client.replace('/*__PACKAGE__*/{}', json.dumps(embedded_bundle, separators=(',', ':'), ensure_ascii=False))
        for mark, value in [('/*__CLIENT__*/', client), ('/*__UI__*/', ui_js)]:
            if page.count(mark) != 1:
                raise ValueError(f'Unexpected marker {mark} in ui/maintenance.template.html')
            page = page.replace(mark, value)
        flash_html = page.encode('utf-8')
        recover_html = page.replace(
            '<body data-state="offline">',
            '<body data-state="offline" data-repair="true">',
            1,
        ).encode('utf-8')
        results['flash.html'] = flash_html
        results['recover.html'] = recover_html

    results['Ch552WebHid.zip'] = build_zip(results)

    if args.out_dir:
        args.out_dir.mkdir(parents=True, exist_ok=True)
        for name, data in results.items():
            (args.out_dir / name).write_bytes(data)
            print(f'{name:18s} {len(data):7d} B  {hashlib.sha256(data).hexdigest()}')
        return

    web_files = {
        'Boot0.bin', 'OnlyA.bin', 'Boot0Copier.bin', 'Ch552WebHid.bin',
        'Ch552WebHid.hex', 'manifest.json', 'Ch552WebHid.zip', 'flash.html', 'recover.html',
    }
    for name, data in results.items():
        targets = []
        if not (args.check and name == 'Ch552WebHid.zip'):
            targets.append(ROOT / name)
        if WEB.parent.is_dir() and name in web_files:
            targets.append(WEB / name)
        for target in targets:
            if args.check:
                if not target.is_file() or target.read_bytes() != data:
                    raise ValueError(f'Out of date artifact: {target}')
            else:
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(data)
        print(f'{name:18s} {len(data):7d} B  {hashlib.sha256(data).hexdigest()}')


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--keep', type=Path, help='retain intermediate build artifacts and map files')
    parser.add_argument('--check', action='store_true', help='verify generated files match fresh build')
    parser.add_argument('--firmware-only', action='store_true', help='skip generating flash.html/recover.html')
    parser.add_argument('--out-dir', type=Path, help='write artifacts to custom directory instead of repo')
    parser.add_argument('--boot0-ver', type=int, default=None)
    parser.add_argument('--boot1-ver', type=int, default=None)
    parser.add_argument('--app-ver', type=int, default=None)
    parser.add_argument('--copier-ver', type=int, default=None)
    parsed = parser.parse_args()
    if parsed.keep:
        parsed.keep.mkdir(parents=True, exist_ok=True)
        main(parsed.keep.resolve(), parsed)
    else:
        with tempfile.TemporaryDirectory(prefix='ch552-v3-') as td:
            main(Path(td), parsed)
