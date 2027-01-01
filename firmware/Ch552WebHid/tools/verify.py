"""Check generated files, exercise both linked roles and optionally run s51 and Chromium."""
import argparse
from pathlib import Path
import subprocess
import sys
import tempfile

root = Path(__file__).resolve().parents[1]


def run(*args):
    subprocess.run(args, cwd=root, check=True)


def main(work, args):
    flags = ['cc', '-std=c11', '-O2', '-Wall', '-Wextra', '-Werror']
    boards = work/'images'
    run(sys.executable, '-B', 'tools/build.py', '--check', '--keep', boards)
    roles = []
    for name, define in (('boot', '-DBOOT0'), ('app','-DRELEASE=2')):
        obj = work/(name + '.o')
        roles.append(obj)
        run(*flags, '-DHOST_TEST', define, '-c', 'tests/v2_role.c', '-o', obj)
        run(*flags, '-Itests', '-I.', define, 'tests/v2_usb.c', '-o', work/'usb')
        run(work/'usb')
    run(*flags, 'tests/v2_digest.c', '-o', work/'digest')
    run(work/'digest')
    device = work/'device'
    run(*flags, '-DHOST_TEST', 'tests/v2_device.c', 'v2/Digest.c', *roles, '-o', device)
    run(device, 'system.bin', boards/'factory-v1.bin', boards/'factory-v1-record0.bin')
    if args.s51:
        for script, extra in (('v2_mcs51.py', ['--build', boards]), ('v2_digest_mcs51.py', [])):
            run(sys.executable, '-B', 'tests/'+script, '--s51', args.s51, *extra)
    if args.browser:
        run('node', 'tests/v2_browser.cjs', device)
        run('node', 'tests/v2_browser.cjs', device, '--recovery')


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--s51', nargs='?', const='s51', help='run SDCC output in uCsim')
    parser.add_argument('--browser', action='store_true', help='run both packaged pages with a virtual HID bus')
    with tempfile.TemporaryDirectory(prefix='ch552-verify-') as directory:
        main(Path(directory), parser.parse_args())
