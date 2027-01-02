#!/usr/bin/env python3
"""Verify CH552 v3 build reproducibility, Composite USB HID, Boot0Copier power-loss,
OnlyA WDT trial, CapsLock+Shift 95-ASCII keyboard injection, and usage-limit wipe."""
from pathlib import Path
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]


def run(*args):
    subprocess.run(args, cwd=ROOT, check=True)


def main():
    flags = ['cc', '-std=c11', '-O2', '-Wall', '-Wextra', '-Werror']
    with tempfile.TemporaryDirectory(prefix='ch552-v3-verify-') as td:
        work = Path(td)
        # 1. Reproducibility + RAM/BSEG disjointness check against checked-in artifacts
        run(sys.executable, '-B', 'tools/build.py', '--check')

        # 2. Build a Boot0 next-version candidate for testing Boot0 self-upgrade via staging + Boot0Copier
        import json
        manifest = json.loads((ROOT / 'manifest.json').read_text('utf-8'))
        next_boot0_ver = (int(manifest['boot0Version']) % 255) + 1
        v2_dir = work / 'v2-out'
        run(sys.executable, '-B', 'tools/build.py', '--firmware-only', '--boot0-ver', str(next_boot0_ver), '--out-dir', str(v2_dir))

        # 3. Compile & run unified 2-interface Composite USB HID host tests
        usb_bin = work / 'v3_usb'
        run(*flags, '-Itests', '-I.', 'tests/v3_usb.c', '-o', str(usb_bin))
        run(str(usb_bin))

        # 4. Compile Boot0, OnlyA, Boot0Copier as isolated host roles & run end-to-end tests
        objs = []
        for name, define in (('boot0', '-DBUILD_ROLE_BOOT0'), ('onlya', '-DBUILD_ROLE_ONLYA'), ('copier', '-DBUILD_ROLE_COPIER')):
            obj = work / f'{name}.o'
            objs.append(str(obj))
            run(*flags, '-DHOST_TEST', define, '-c', 'tests/v3_roles.c', '-o', str(obj))

        dev_bin = work / 'v3_device'
        run(*flags, '-DHOST_TEST', 'tests/v3_device.c', *objs, '-o', str(dev_bin))
        run(str(dev_bin), 'Boot0.bin', 'OnlyA.bin', 'Boot0Copier.bin', 'Ch552WebHid.bin', str(v2_dir / 'Boot0.bin'))

        # 5. Syntax-check embedded JS in flash.html and recover.html via Node
        run('node', '-e', """
const fs = require('fs');
for (const f of ['flash.html', 'recover.html']) {
  const html = fs.readFileSync(f, 'utf8');
  const m = html.match(/<script>([\\s\\S]*)<\\/script>/);
  if (!m) throw new Error('Missing script in ' + f);
  new Function(m[1]);
}
console.log('CH552 v3 flash.html & recover.html embedded JS syntax verified');
""")


if __name__ == '__main__':
    main()
