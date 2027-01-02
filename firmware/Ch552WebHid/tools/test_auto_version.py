#!/usr/bin/env python3
"""Verify that modifying firmware/Ch552WebHid sources fails --check and auto-bumps versions on build.py."""
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]


def run_build(cwd: Path, *args, check: bool = True):
    return subprocess.run(
        [sys.executable, '-B', 'tools/build.py', *args],
        cwd=cwd,
        capture_output=True,
        text=True,
        check=check,
    )


def main() -> int:
    with tempfile.TemporaryDirectory(prefix='ch552-autover-') as td:
        tmp_repo = Path(td) / 'repo'
        fw = tmp_repo / 'firmware' / 'Ch552WebHid'
        pub = tmp_repo / 'web' / 'public' / 'firmware' / 'ch552-webhid'
        src_pub = ROOT.parents[1] / 'web' / 'public' / 'firmware' / 'ch552-webhid'
        shutil.copytree(ROOT, fw)
        shutil.copytree(src_pub, pub)

        # 1. Baseline --check passes cleanly
        run_build(fw, '--check')
        m0 = json.loads((fw / 'manifest.json').read_text('utf-8'))

        # 2. Mutate Boot0Main.c without running build.py -> --check MUST fail!
        b0_src = fw / 'v2' / 'Boot0Main.c'
        b0_src.write_text(b0_src.read_text('utf-8') + '\n/* auto-version ci probe */\n', encoding='utf-8')
        bad = run_build(fw, '--check', check=False)
        assert bad.returncode != 0, 'Expected build.py --check to fail after un-rebuilt Boot0Main.c edit'
        assert 'boot0' in (bad.stderr + bad.stdout).lower(), bad.stderr + bad.stdout

        # 3. Running build.py auto-bumps BOOT0_VERSION by +1, leaves APP_VERSION untouched, and syncs artifacts!
        run_build(fw)
        m1 = json.loads((fw / 'manifest.json').read_text('utf-8'))
        expect_b0 = (m0['boot0Version'] % 255) + 1
        assert m1['boot0Version'] == expect_b0, f"expected boot0Version={expect_b0}, got {m1['boot0Version']}"
        assert m1['appVersion'] == m0['appVersion'], 'OnlyA version must not bump when only Boot0 changed'
        assert m1['boot0DigestHex'] != m0['boot0DigestHex'], 'Boot0 identity digest must update after version bump'

        # 4. Second build.py run on unchanged sources is 100% idempotent (no version bump) & --check passes!
        run_build(fw)
        m1b = json.loads((fw / 'manifest.json').read_text('utf-8'))
        assert m1b == m1, 'Repeated build.py on unchanged sources must be idempotent'
        run_build(fw, '--check')

        # 5. Mutate OnlyAMain.c -> auto-bumps ONLY APP_VERSION by +1!
        oa_src = fw / 'v2' / 'OnlyAMain.c'
        oa_src.write_text(oa_src.read_text('utf-8') + '\n/* auto-version onlya probe */\n', encoding='utf-8')
        bad2 = run_build(fw, '--check', check=False)
        assert bad2.returncode != 0, 'Expected build.py --check to fail after un-rebuilt OnlyAMain.c edit'
        run_build(fw)
        m2 = json.loads((fw / 'manifest.json').read_text('utf-8'))
        expect_app = (m1['appVersion'] % 255) + 1
        assert m2['boot0Version'] == m1['boot0Version'], 'Boot0 version must not bump when only OnlyA changed'
        assert m2['appVersion'] == expect_app, f"expected appVersion={expect_app}, got {m2['appVersion']}"
        assert m2['onlyADigestHex'] != m1['onlyADigestHex'], 'OnlyA identity digest must update after version bump'
        run_build(fw, '--check')

    print('CH552 auto-version bump & --check drift detection PASSED')
    return 0


if __name__ == '__main__':
    sys.exit(main())
